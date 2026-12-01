# The Snowflake SQL API v2 connection: a SqlConnection that runs one
# statement over HTTP with a key-pair JWT. Mirrors
# gen/go/kei/connection/snowflake.go; fixtures/connection/snowflake.v1.json
# holds the parity cases every language replays. It takes a token function,
# never the private key (the harness mints the JWT), and no error, str or
# repr carries the token or a response body.
import asyncio
import json
import math
import re
from datetime import datetime, timezone
from typing import Any, Awaitable, Callable, Optional, Sequence
from urllib.parse import quote, urlencode

from .errors import map_error
from .http import MAX_RESPONSE_BYTES, TransportError, _g_format, _parse_base
from .sql import MAX_EXACT_INT, Column, QueryResult

DEFAULT_STATEMENT_TIMEOUT = 60
DEFAULT_POLL_INTERVAL = 0.5

_STATEMENTS_PATH = "/api/v2/statements"
_OP_ID = "snowflake"
_INTEGER = re.compile(r"-?[0-9]+")
_DECIMAL = re.compile(r"-?[0-9]+(\.[0-9]+)?")
_FLOAT = re.compile(r"[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?")
_SPECIAL_FLOATS = {
    "inf": math.inf, "+inf": math.inf, "infinity": math.inf, "+infinity": math.inf,
    "-inf": -math.inf, "-infinity": -math.inf, "nan": math.nan,
}
_TRUE = {"1", "t", "T", "TRUE", "true", "True"}
_FALSE = {"0", "f", "F", "FALSE", "false", "False"}
_NS = 1_000_000_000


class SnowflakeDecodeError(ValueError):
    """The SQL API answered an envelope the connection cannot read: drift.
    The message names the column and the expected shape, never a value."""

    def __init__(self, what: str):
        self.what = what
        super().__init__(f"connection: snowflake: response does not match the contract ({what})")


Token = Callable[[], Awaitable[str]]


def snowflake_connection(
    base_url: str,
    token: Token,
    client: Any,
    *,
    role: str = "",
    warehouse: str = "",
    database: str = "",
    schema: str = "",
    statement_timeout: int = DEFAULT_STATEMENT_TIMEOUT,
    poll_interval: float = DEFAULT_POLL_INTERVAL,
) -> "SnowflakeConnection":
    """Build a SqlConnection over the Snowflake SQL API v2.

    base_url is the account URL (https://<account>.snowflakecomputing.com).
    token is an async function returning a key-pair JWT; it is called once
    per HTTP request. client is an httpx.AsyncClient (or anything with the
    same async request(method, url, headers=, content=)); the connection
    makes no request except through it. Empty role, warehouse, database and
    schema are omitted, so the user's defaults apply.

    Cells keep their precision: a scale-0 FIXED value is an int (delivered
    as a string beyond 2^53), a scaled FIXED its decimal string, BOOLEAN a
    bool, REAL a float, DATE and TIMESTAMP_* an RFC 3339 UTC string, and
    every other type its string."""
    if not base_url:
        raise ValueError("connection: snowflake_connection: empty base URL")
    if token is None:
        raise ValueError("connection: snowflake_connection: token is required")
    if client is None:
        raise ValueError("connection: snowflake_connection: client is required")
    base = _parse_base(base_url)
    return SnowflakeConnection(
        base, token, client, role, warehouse, database, schema,
        statement_timeout if statement_timeout > 0 else DEFAULT_STATEMENT_TIMEOUT,
        poll_interval if poll_interval > 0 else DEFAULT_POLL_INTERVAL,
    )


class SnowflakeConnection:
    """A Snowflake SQL API v2 connection; str and repr never print state."""

    def __init__(self, base, token, client, role, warehouse, database, schema, statement_timeout, poll_interval):
        self._base = base
        self._token = token
        self._client = client
        self._context = {"database": database, "schema": schema, "warehouse": warehouse, "role": role}
        self._timeout = int(statement_timeout)
        self._poll = poll_interval

    def __str__(self) -> str:
        return "connection.Snowflake()"

    def __repr__(self) -> str:
        return str(self)

    async def query(self, sql: str, params: Sequence[Any], max_rows: int) -> QueryResult:
        if max_rows <= 0:
            raise ValueError(f"connection: query: max_rows must be positive, got {max_rows}")
        statement: dict = {
            "statement": sql,
            "timeout": self._timeout,
            "parameters": {"MULTI_STATEMENT_COUNT": "1"},
        }
        statement.update({k: v for k, v in self._context.items() if v})
        bindings = _bindings(params)
        if bindings:
            statement["bindings"] = bindings
        status, res = await self._do("POST", _STATEMENTS_PATH, None, json.dumps(statement).encode())
        while status == 202:
            handle = res.get("statementHandle")
            if not isinstance(handle, str) or not handle:
                raise SnowflakeDecodeError("asynchronous statement without a handle")
            await asyncio.sleep(self._poll)
            status, res = await self._do("GET", _STATEMENTS_PATH + "/" + quote(handle, safe=""), None, None)
        meta = res.get("resultSetMetaData")
        row_type = meta.get("rowType") if isinstance(meta, dict) else None
        if not isinstance(row_type, list) or not row_type or not all(isinstance(r, dict) for r in row_type):
            raise SnowflakeDecodeError("result has no rowType")
        columns = [Column(str(rt.get("name", "")), _type_name(rt)) for rt in row_type]

        raw = _data(res)
        partitions = meta.get("partitionInfo") or []
        p = 1
        while p < len(partitions) and len(raw) <= max_rows:
            handle = res.get("statementHandle")
            if not isinstance(handle, str) or not handle:
                raise SnowflakeDecodeError("partitioned result without a handle")
            _, part = await self._do("GET", _STATEMENTS_PATH + "/" + quote(handle, safe=""), {"partition": str(p)}, None)
            raw.extend(_data(part))
            p += 1
        truncated = len(raw) > max_rows
        rows = [_row(r, row_type, i) for i, r in enumerate(raw[:max_rows])]
        return QueryResult(columns, rows, truncated)

    async def _do(self, method: str, path: str, query: Optional[dict], body: Optional[bytes]):
        token = await self._token()
        if not token or any(c in token for c in "\r\n\x00"):
            raise ValueError("connection: snowflake: token is empty or has a control character")
        target = self._base.scheme + "://" + self._base.netloc + self._base.path.rstrip("/") + path
        if query:
            target += "?" + urlencode(query)
        headers = {
            "authorization": "Bearer " + token,
            "x-snowflake-authorization-token-type": "KEYPAIR_JWT",
            "accept": "application/json",
            "user-agent": "kei-connector-contracts",
        }
        if body is not None:
            headers["content-type"] = "application/json"
        try:
            resp = await self._client.request(method, target, headers=headers, content=body)
        except Exception as e:
            raise TransportError(f"connection: snowflake: {method} {path}: {type(e).__name__}") from None
        if len(resp.content) > MAX_RESPONSE_BYTES:
            raise TransportError(f"connection: snowflake: response larger than {MAX_RESPONSE_BYTES} bytes")
        err = map_error(_OP_ID, resp.status_code, [])
        if err is not None:
            raise err
        try:
            res = json.loads(resp.content)
        except ValueError:
            raise SnowflakeDecodeError("result envelope is not JSON") from None
        if not isinstance(res, dict):
            raise SnowflakeDecodeError("result envelope is not an object")
        return resp.status_code, res


def _data(res: dict) -> list:
    data = res.get("data", [])
    if data is None:
        return []
    if not isinstance(data, list):
        raise SnowflakeDecodeError("data is not a list")
    return list(data)


def _bindings(params: Sequence[Any]) -> dict:
    out = {}
    for i, a in enumerate(params, start=1):
        if a is None:
            b = {"type": "TEXT", "value": None}
        elif isinstance(a, bool):
            b = {"type": "BOOLEAN", "value": "true" if a else "false"}
        elif isinstance(a, str):
            b = {"type": "TEXT", "value": a}
        elif isinstance(a, int):
            b = {"type": "FIXED", "value": str(a)}
        elif isinstance(a, float):
            if math.isnan(a) or math.isinf(a):
                raise ValueError(f"connection: snowflake: parameter {i} is not a finite number")
            if a == math.trunc(a) and abs(a) <= MAX_EXACT_INT:
                b = {"type": "FIXED", "value": str(int(a))}
            else:
                b = {"type": "REAL", "value": _g_format(a)}
        else:
            raise ValueError(f"connection: snowflake: parameter {i} has unsupported type {type(a).__name__}")
        out[str(i)] = b
    return out


def _type_name(rt: dict) -> str:
    t = str(rt.get("type", "")).lower()
    if t == "fixed":
        p, s = rt.get("precision"), rt.get("scale")
        if isinstance(p, int) and isinstance(s, int):
            return f"NUMBER({p},{s})"
        return "NUMBER"
    if t == "text":
        return "VARCHAR"
    if t == "real":
        return "FLOAT"
    return t.upper()


def _row(raw: Any, row_type: list, i: int) -> list:
    if not isinstance(raw, list) or not all(c is None or isinstance(c, str) for c in raw):
        raise SnowflakeDecodeError(f"row {i}: cells are not strings or null")
    if len(raw) != len(row_type):
        raise SnowflakeDecodeError(f"row {i}: {len(raw)} cells for {len(row_type)} columns")
    out = []
    for cell, rt in zip(raw, row_type):
        if cell is None:
            out.append(None)
            continue
        try:
            out.append(_cell(cell, rt))
        except SnowflakeDecodeError as e:
            raise SnowflakeDecodeError(f"row {i}: column {rt.get('name', '')} ({rt.get('type', '')}): {e.what}") from None
    return out


def _cell(s: str, rt: dict) -> Any:
    t = str(rt.get("type", "")).lower()
    if t == "fixed":
        scale = rt.get("scale")
        if isinstance(scale, int) and scale > 0:
            if not _DECIMAL.fullmatch(s):
                raise SnowflakeDecodeError("not a decimal")
            return s
        if not _INTEGER.fullmatch(s):
            raise SnowflakeDecodeError("not an integer")
        return int(s)
    if t == "real":
        special = _SPECIAL_FLOATS.get(s.lower())
        if special is None and not _FLOAT.fullmatch(s):
            raise SnowflakeDecodeError("not a float")
        f = special if special is not None else float(s)
        return _g_format(f) if math.isnan(f) or math.isinf(f) else f
    if t == "boolean":
        if s in _TRUE:
            return True
        if s in _FALSE:
            return False
        raise SnowflakeDecodeError("not a boolean")
    if t == "date":
        if not _INTEGER.fullmatch(s):
            raise SnowflakeDecodeError("date is not days since the epoch")
        return _rfc3339_ns(int(s) * 86400 * _NS)
    if t in ("timestamp_ntz", "timestamp_ltz", "timestamp_tz"):
        return _rfc3339_ns(_epoch_ns(s.split(" ", 1)[0]))
    return s


def _epoch_ns(s: str) -> int:
    """'<seconds>.<fraction>' since the epoch, as nanoseconds (the sign
    applies to the fraction too)."""
    sec_str, dot, frac = s.partition(".")
    if not _INTEGER.fullmatch(sec_str):
        raise SnowflakeDecodeError("timestamp is not seconds since the epoch")
    ns = 0
    if dot:
        if not frac or len(frac) > 9 or not frac.isdigit():
            raise SnowflakeDecodeError("timestamp fraction")
        ns = int(frac.ljust(9, "0"))
        if sec_str.startswith("-"):
            ns = -ns
    return int(sec_str) * _NS + ns


def _rfc3339_ns(total_ns: int) -> str:
    """RFC 3339 in UTC with the fraction's trailing zeros trimmed: Go's
    time.RFC3339Nano."""
    sec, frac = divmod(total_ns, _NS)
    base = datetime.fromtimestamp(sec, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%S")
    if frac:
        base += "." + f"{frac:09d}".rstrip("0")
    return base + "Z"
