# Copyright 2026 Haikei Labs
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
"""The Snowflake SQL API v2 connection (kei.connection.snowflake_connection).

Replays fixtures/connection/snowflake.v1.json, the cases the Go and
TypeScript connections replay too, plus the transport behaviour: headers,
partitions, asynchronous statements, error mapping and secret safety."""

import asyncio
import json
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

import pytest
from google.protobuf import json_format, struct_pb2

from kei.connection import (
    OperationError,
    SnowflakeDecodeError,
    snowflake_connection,
)
from kei.connectors.database.v1 import ops as database_ops
from kei.connectors.database.v1 import query_pb2

CASES = json.loads(
    (Path(__file__).resolve().parents[3] / "fixtures" / "connection" / "snowflake.v1.json").read_text()
)
JWT = "synthetic-keypair-jwt"


class _Response:
    def __init__(self, status_code, body):
        self.status_code = status_code
        self.content = body if isinstance(body, bytes) else json.dumps(body).encode()


class _Client:
    """An httpx.AsyncClient stand-in: answers from a handler and records
    every request."""

    def __init__(self, handler):
        self._handler = handler
        self.requests = []

    async def request(self, method, url, headers=None, content=None):
        req = {"method": method, "url": url, "headers": dict(headers or {}), "body": json.loads(content) if content else None}
        self.requests.append(req)
        status, body = self._handler(req)
        return _Response(status, body)


async def _token():
    return JWT


def _conn(client, token=_token):
    return snowflake_connection(
        "https://synthetic.example",
        token,
        client,
        role="SYNTHETIC_READER",
        warehouse="SYNTHETIC_WH",
        database="SYNTHETIC_DB",
        schema="PUBLIC",
        poll_interval=0.001,
    )


def _run_query(conn, params=(), max_rows=100):
    req = query_pb2.RunQueryRequest(dialect=query_pb2.DIALECT_SNOWFLAKE, sql="SELECT 1", max_rows=max_rows)
    for p in params:
        json_format.ParseDict(p, req.params.add())
    return asyncio.run(database_ops.DatabaseQueries(conn).run_query(req))


def test_parity_decode():
    client = _Client(lambda req: (200, CASES["decode"]["envelope"]))
    resp = _run_query(_conn(client), max_rows=CASES["decode"]["max_rows"])
    assert json_format.MessageToDict(resp) == CASES["decode"]["response"]


def test_parity_bindings():
    client = _Client(lambda req: (200, CASES["decode"]["envelope"]))
    _run_query(_conn(client), params=CASES["bindings"]["params"])
    assert client.requests[0]["body"]["bindings"] == CASES["bindings"]["expect"]


@pytest.mark.parametrize("case", CASES["drift"], ids=[c["name"] for c in CASES["drift"]])
def test_parity_drift(case):
    client = _Client(lambda req: (200, case["envelope"]))
    with pytest.raises(SnowflakeDecodeError):
        asyncio.run(_conn(client).query("SELECT 1", [], 5))


def test_statement_request_shape():
    client = _Client(lambda req: (200, CASES["decode"]["envelope"]))
    asyncio.run(_conn(client).query("SELECT 1", [], 5))
    req = client.requests[0]
    assert req["method"] == "POST"
    assert urlsplit(req["url"]).path == "/api/v2/statements"
    assert req["headers"]["authorization"] == "Bearer " + JWT
    assert req["headers"]["x-snowflake-authorization-token-type"] == "KEYPAIR_JWT"
    body = req["body"]
    assert body["statement"] == "SELECT 1"
    assert (body["role"], body["warehouse"], body["database"], body["schema"]) == (
        "SYNTHETIC_READER", "SYNTHETIC_WH", "SYNTHETIC_DB", "PUBLIC")
    assert body["timeout"] > 0
    assert body["parameters"] == {"MULTI_STATEMENT_COUNT": "1"}


def test_partitions_stop_once_max_rows_is_exceeded():
    def handler(req):
        if req["method"] == "POST":
            return 200, {"statementHandle": "h2", "resultSetMetaData": {
                "rowType": [{"name": "N", "type": "fixed", "precision": 38, "scale": 0}],
                "partitionInfo": [{"rowCount": 2}, {"rowCount": 2}, {"rowCount": 2}]}, "data": [["1"], ["2"]]}
        assert urlsplit(req["url"]).path == "/api/v2/statements/h2"
        assert req["headers"]["authorization"] == "Bearer " + JWT
        assert parse_qs(urlsplit(req["url"]).query) == {"partition": ["1"]}
        return 200, {"data": [["3"], ["4"]]}

    client = _Client(handler)
    result = asyncio.run(_conn(client).query("SELECT N", [], 3))
    assert [r[0] for r in result.rows] == [1, 2, 3]
    assert result.truncated is True
    assert len(client.requests) == 2


def test_polls_an_asynchronous_statement():
    polls = []

    def handler(req):
        if req["method"] == "POST":
            return 202, {"code": "333334", "statementHandle": "h3"}
        polls.append(req)
        if len(polls) < 2:
            return 202, {"code": "333334", "statementHandle": "h3"}
        return 200, {"statementHandle": "h3", "resultSetMetaData": {"rowType": [{"name": "N", "type": "text"}]}, "data": [["done"]]}

    result = asyncio.run(_conn(_Client(handler)).query("SELECT 'done'", [], 10))
    assert result.rows == [["done"]]
    assert all(urlsplit(p["url"]).path == "/api/v2/statements/h3" for p in polls)


@pytest.mark.parametrize(
    "status,kind,retryable",
    [(401, "unauthorized", False), (403, "forbidden", False), (422, "invalid", False),
     (429, "rate_limited", True), (503, "unavailable", True)],
)
def test_maps_provider_errors_without_body_or_token(status, kind, retryable):
    body = {"code": "002003", "message": "SQL compilation error: Object 'SECRET_TABLE_NAME' does not exist"}
    with pytest.raises(OperationError) as info:
        asyncio.run(_conn(_Client(lambda req: (status, body))).query("SELECT 1", [], 1))
    err = info.value
    assert (err.kind, err.status, err.retryable) == (kind, status, retryable)
    assert "SECRET_TABLE_NAME" not in str(err) and JWT not in str(err)


def test_token_error_stops_before_the_call():
    async def failing():
        raise RuntimeError("key unavailable")

    client = _Client(lambda req: (200, {}))
    with pytest.raises(Exception):
        asyncio.run(_conn(client, failing).query("SELECT 1", [], 1))
    assert client.requests == []


def test_rejects_bad_config_and_never_prints_state():
    for kwargs in (
        {"base_url": "", "token": _token, "client": _Client(None)},
        {"base_url": "https://x.example", "token": None, "client": _Client(None)},
        {"base_url": "https://x.example", "token": _token, "client": None},
        {"base_url": "https://x.example/?q=1", "token": _token, "client": _Client(None)},
    ):
        with pytest.raises(ValueError):
            snowflake_connection(**kwargs)
    conn = _conn(_Client(None))
    assert JWT not in repr(conn) and JWT not in str(conn)


def test_rejects_an_unsupported_binding_before_the_call():
    client = _Client(lambda req: (200, {}))
    with pytest.raises(ValueError):
        asyncio.run(_conn(client).query("SELECT ?", [["a"]], 1))
    assert client.requests == []


def test_struct_value_params_round_trip():
    # A google.protobuf.Value list param is refused like any list.
    v = struct_pb2.Value()
    v.list_value.values.add().string_value = "a"
    client = _Client(lambda req: (200, {}))
    with pytest.raises(ValueError):
        asyncio.run(_conn(client).query("SELECT ?", [json_format.MessageToDict(v)], 1))
