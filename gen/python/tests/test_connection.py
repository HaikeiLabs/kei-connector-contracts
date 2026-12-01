# Runtime tests for the hand-written kei.connection package: path rendering
# and error hygiene (no credential or response body ever reaches an error).
import pytest

from kei.connection import OperationError, map_error, render_path


def test_render_path_escapes_segments():
    assert (
        render_path("/repos/{owner}/{repository}", {"owner": "a/b", "repository": "x y"})
        == "/repos/a%2Fb/x%20y"
    )
    with pytest.raises(ValueError):
        render_path("/{missing}", {})


def test_render_path_matches_go_path_escape():
    # Go's url.PathEscape is the reference: keep $ & + : = @, escape ! ' ( ) * , ;
    assert (
        render_path("/x/{v}", {"v": "a!b'c(d)e*f,g;h$i&j+k:l=m@n"})
        == "/x/a%21b%27c%28d%29e%2Af%2Cg%3Bh$i&j+k:l=m@n"
    )
    assert render_path("/x/{v}", {"v": "d/a!b"}, multi_segment={"v"}) == "/x/d/a%21b"


def test_render_path_multi_segment():
    assert (
        render_path("/contents/{path}", {"path": "docs/notes.txt"}, multi_segment={"path"})
        == "/contents/docs/notes.txt"
    )
    with pytest.raises(ValueError):
        render_path("/contents/{path}", {"path": "docs/../etc"}, multi_segment={"path"})


def test_no_credential_in_errors():
    # The provider echoes the credential in its 401 body; the error must
    # carry only the op id, kind and status.
    body = '{"message": "denied for tok_SECRET"}'
    err = map_error("github.issues.get", 401, [], body)
    assert isinstance(err, OperationError)
    assert "tok_SECRET" not in str(err)
    assert "tok_SECRET" not in repr(err)


class _RecordingClient:
    """A fake httpx.AsyncClient that records the request headers."""

    def __init__(self):
        self.headers = None

    async def request(self, method, target, headers=None, content=None):
        self.headers = dict(headers)

        class _Resp:
            status_code = 204
            content = b""

            class headers:  # noqa: N801 - mirrors httpx.Response.headers
                @staticmethod
                def multi_items():
                    return []

        return _Resp()


def test_fixed_headers_go_on_every_request():
    import asyncio

    from kei.connection import http_connection

    client = _RecordingClient()
    conn = http_connection(
        "https://api.example.test",
        "bearer",
        "synthetic-credential",
        client,
        fixed_headers={"Example-Version": "2022-06-28"},
    )
    asyncio.run(conn.request("GET", "/x", {}, None))
    assert client.headers["example-version"] == "2022-06-28"
    assert client.headers["authorization"] == "Bearer synthetic-credential"


@pytest.mark.parametrize(
    "kind,header_name,fixed",
    [
        ("bearer", "", {"X Bad:": "v"}),
        ("bearer", "", {"Example-Version": ""}),
        ("bearer", "", {"Example-Version": "v\r\nX: y"}),
        ("bearer", "", {"authorization": "v"}),
        ("bearer", "", {"Proxy-Authorization": "v"}),
        ("bearer", "", {"Cookie": "v"}),
        ("bearer", "", {"Host": "v"}),
        ("bearer", "", {"Accept": "v"}),
        ("bearer", "", {"Content-Type": "v"}),
        ("bearer", "", {"Content-Length": "v"}),
        ("header", "X-Service-Token", {"x-service-token": "v"}),
        ("header", "", {"X-Api-Key": "v"}),
        ("bearer", "", {"Example-Version": "a", "example-version": "b"}),
    ],
)
def test_fixed_headers_rejected(kind, header_name, fixed):
    from kei.connection import http_connection

    with pytest.raises(ValueError):
        http_connection(
            "https://api.example.test",
            kind,
            "synthetic-credential",
            _RecordingClient(),
            header_name,
            fixed_headers=fixed,
        )
