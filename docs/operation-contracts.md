# Operation contracts

Accepted 2026-11-11 via
[proposal 0001](proposals/0001-operation-contracts.md) with the owner
amendment recorded there. This document is the rules an operation contract
follows. The contract stays metadata only: it describes API calls and never
carries provider payloads, results, customer content, or credential values,
and the root Go module stays stdlib-only.

## Operation ids

An operation id is a dotted name: `connector.resource.verb`, for example
`github.issues.get`.

- Segments are lowercase snake_case, and there are at least three segments.
- A tool discovered from a remote MCP server is `mcp.<server>.<tool>`, and a
  harness built-in is `builtin.<name>`.
- The `<server>` and `<tool>` segments of an MCP id are normalized: every
  character outside `[a-z0-9_]` becomes `_`, so an id always matches the
  dotted-id shape (for example server `my-server`, tool `Create Issue` is
  `mcp.my_server.create_issue`). An empty server or tool is an error — the
  harness must reject it rather than mint an id. Assignment happens in the
  harness when the tool is registered; kei-proxy stays decision-only
  (ADR-039) and does no routing. MCP payloads are typed in
  `proto/kei/connectors/mcp/v1/tool.proto` (`ToolCall`/`ToolResult`, free
  form `google.protobuf.Struct` arguments and content blocks).
- Ids are policy targets under the existing dot-segment matching, with `*`
  as a segment wildcard: `connector:github.*` matches `github.issues.get`.
  No policy schema change is needed.

## Layout

- `proto/kei/contracts/v1/options.proto` holds the operation message option
  (the id, scopes, and `read`/`write` class fields).
- Each connector is its own file:
  `proto/kei/connectors/<connector>/v1/<resource>.proto`, containing
  `<Op>Request` and `<Op>Response` message pairs for that resource.

buf generates plain Go structs, Python, TS and Rust types from the same
files. proto is the contract language only: there are no gRPC services, no
grpc-gateway, and no generated HTTP clients that relay calls. The harness
makes every call; kei-proxy stays decision-only (ADR-039).

## Connector pages

The generic contracts each have a page with their operation ids, messages,
unmarshal snippets, fixtures and tests:

- [http_api](connectors/http_api.md): generic REST records as
  `google.protobuf.Struct`.
- [database](connectors/database.md): read-only SQL with positional
  `ListValue` rows, proven against four databases in CI.
- [mcp](connectors/mcp.md): the `mcp.<server>.<tool>` id rule and the tool
  call payloads.

## json_name

Set `json_name` on every field whose provider JSON key differs from
protojson's lowerCamel default. One generated type then unmarshals the
provider's real payload without a second mapping layer.

## Value encoding

Fields typed `google.protobuf.Value` or `google.protobuf.ListValue` carry raw
JSON, so a fixture has to use a JSON form that survives the round trip:

- `NULL` is JSON `null`.
- A 64-bit integer above 2^53 is a JSON string (`"9007199254740993"`), never a
  JSON number: JSON numbers parse as `float64` and lose the low digits.
- A `NUMERIC`/`DECIMAL` value is a JSON string
  (`"12345678901234567890.123456789012345678"`) so its precision and scale are
  preserved.

`RunQueryResponse.rows` are positional: each row lists values in `columns`
order.

## Unknown fields

Runtime unmarshal discards unknown fields, so a provider adding a key does
not break a release. The nightly drift check runs the same unmarshal strict
instead, and files a ticket when a provider payload no longer fits the
declared shape.

## result_required

A write operation declares the response paths that prove the write
happened, so a 2xx answer that did not create or change the resource is a
failure, not a success:

```proto
option (kei.contracts.v1.operation) = {
  ...
  result_required: ["success", "issue.id", "issue.identifier"]
};
```

- Paths are dot paths in proto field names through the response message
  (`issue.id`), and every declared path must hold — the check is
  all-or-nothing.
- A path proves the write when its final field holds: a bool `true`, a
  non-empty string, a non-zero plain numeric scalar, or a set message.
- A plain numeric scalar is a non-optional int/float: proto3 plain scalars
  have no presence, so zero means absent. Optional numerics, enums, bytes,
  lists and maps cannot prove a write and are rejected at generation time.
- A write whose response message has no fields is exempt (nothing in the
  response could carry a proof), and SQL writes are exempt too (their
  responses carry row/column metadata, not the resource).
- A 2xx response missing a declared path fails with the
  `ERROR_KIND_CONTRACT_VIOLATION` error kind in every generated language
  (Go, TypeScript, Python, Rust), never mapped from a provider status.
  GraphQL operations check the unwrapped payload.

The cross-language parity test (`KEI_PARITY=1`) proves all four languages
reject the same broken responses and accept the same good one.

## Bundle connector descriptor

A v2 policy bundle's `policy_set.connectors[]` entry (`bundle.Connector`) is
the installed connector's non-secret descriptor. Two optional fields tie an
installation to its operation contract, so a harness can build its connector
config from the platform instead of from IDs and URLs in its own config:

| Field | Meaning |
| --- | --- |
| `connection` | The name of the contract `Connection` this installation uses (for example `pat` or `user_oauth`), taken from the auth method the admin chose at connector setup. Snake case, at most 64 characters. The harness looks up `kind`, `header_name`, `fixed_headers` and scopes on that contract `Connection`. |
| `base_url` | The provider origin resolved for this installation: the connection's fixed `base_url`, the connector default, or the setup field named by `base_url_field` (for example a self-hosted GitHub or an Atlassian site). An `https` URL with a host and no userinfo, query or fragment; link-local and unspecified addresses are refused. A path is allowed. |

Both are omitted when the catalog does not set them, and a bundle without
them validates as before. The catalog emits them only to runtimes that
accept them (a bundle feature gate), because older runtimes' closed parser
rejects unknown descriptor fields.

The descriptor never carries a credential value. The closed parser rejects
any field it does not declare, so keys such as `credential`, `token`,
`api_key`, `secret` or `password` fail validation; `credential_ref` is a
`kei://` reference resolved inside the runtime, never a value. A harness gets
credentials only from a credential release after an allow decision.

## Versioning

Within v1, changes are additive only, enforced mechanically by
`buf breaking`. A breaking change takes a v2, not an edit in place — the
same rule the frozen Go contract follows
([CONTRIBUTING.md](../CONTRIBUTING.md)).

## Fixtures

Fixtures are synthetic or sanitized only. Never check in real customer data,
and never a credential value — an API key, token, password, or connection
string is not a fixture. Fixtures exist so generated types can be proven to
unmarshal real provider shapes; the conformance gate is 10 pilot operations whose
fixtures unmarshal in Go, Python and Rust.

## Scope

Operation contracts are the only new surface in this repository. The legacy
packages are frozen and their deprecation is planned: the provider registry
in `contract`, `setup`, `access`, `capability`, `providers`, `calltemplate`,
the legacy v1 decide, invoke and audit path (`governance`, `invoke`,
`audit`), and the `kei.tool-definition/v1` schemas (including the call
template profile in `docs/tool-call-templates.md`). They keep working for their
current consumers, but they get no new providers or entries. See the
[2026-11-15 amendment](proposals/0001-operation-contracts.md#amendment-owner-2026-11-15-separation-of-concerns).

## Adding a connector

A new connector touches only these:

- [ ] Protos: `proto/kei/connectors/<connector>/v1/<resource>.proto`, with
      the operation option and `json_name` where needed.
- [ ] Fixtures: synthetic or sanitized request and response JSON under
      `fixtures/operations/<connector>/`.
- [ ] Unmarshal tests in all four languages: Go
      (`gen/go/conformance/`), Python (`gen/python/tests/`), Rust
      (`gen/rust/tests/`) and TypeScript (`gen/ts/tests/`).
- [ ] A page at `docs/connectors/<connector>.md`, linked from
      [Connector pages](#connector-pages).

Nothing goes in `contract`, `setup` or `access`: no new `contract.Provider`
value, no setup entry, no access entry.
