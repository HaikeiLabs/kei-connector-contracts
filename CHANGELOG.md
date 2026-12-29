# Changelog

Notable changes to kei-connector-contracts. Go (`gen/go`), Python
(`haikeilabs-connector-contracts` on PyPI), TypeScript
(`@haikeilabs/connector-contracts` on npm), Rust
(`haikeilabs-connector-contracts`) and the connector manifest are released
together under one version.

## Unreleased

## v0.25.0

### Added

- **GitHub Git tree and blob reads (#181).** Adds `github.git.trees.get` for
  one non-recursive tree object and `github.git.blobs.get` for one blob by
  SHA. Both operations are limited to the per-user `user_oauth` connection.
  Tree responses preserve the presence-aware `truncated` field; these
  primitives do not establish complete source snapshots, aggregate bounds,
  or streaming.

### Changed

- **Credential-release failure reason.** Documents the catch-all
  `credential_release_failed` deny reason. Denials may carry a structured
  reason identifier, never the provider's raw error text.
- **Requester-governed source boundary (#180).** Documents the complete-source
  contract and explicitly forbids shared credentials for source staging. This
  is a boundary proposal, not an implemented snapshot or provider guarantee.

### Dependencies

- TypeScript lockfile: TypeScript 7.0.2 → 7.1.2.
- Rust lockfiles: `tokio` 1.54.2 → 1.55.0 and its Windows target dependency
  changes, including the addition of `windows-link`.

## v0.24.0

### Changed

- **Deny checks match the calling agent's groups (#174).** In v2 bundles,
  every decision path (`EvaluateV2HarnessTool`, `EvaluateV2Plan`,
  `EvaluateV2Shell`/`EvaluateV2ShellForKind` and `EvaluateV2MCP`) now also
  matches a deny whose source principal is `group:<name>` against the
  calling agent's groups from `agent_group_memberships`. The groups are used
  as listed (the issuer flattens nesting). They never satisfy a permit
  check, and precedence is unchanged: a deny on an agent group ranks
  exactly like a deny on one of the user's groups. When the bundle has no
  `agent_group_memberships`, or the agent has no entry, decisions are
  unchanged.

### Consumers

- The runtime moves its contracts pin to 0.24.0 to enforce a deny on an
  agent's group on every v2 path. This release has no wire or schema
  change: the field came in 0.23.0.

## v0.23.0

### Added

- **Agent group memberships in the v2 policy bundle (#172).** `bundle.Payload`
  gains the optional `agent_group_memberships` field
  (`AgentGroupMemberships []AgentGroupMembership`): for each agent assigned
  to the installation, its `agent_id` and its effective `groups` by name. A
  deny that targets one of these groups also applies to the agent; the
  groups never grant a permit. The field is optional, so a v2 bundle without
  it decodes exactly as before. Unknown fields inside an entry are still
  rejected. A runtime must take this release, and accept the field in its
  v2 bundle JSON Schema, before the catalog can emit it.

- **Connector fields in the audit record (#146).** `audit.Record` gains the
  optional `connector_id` and `connector_capability`, filled in by
  `BuildAuditRecord`. A caller that already named a harness tool keeps that
  name in `tool_name` and the connector goes in these fields, so the two no
  longer overwrite each other. `tool_name` keeps its
  `connector/<id>/<capability>` form when no harness tool name was given.
  Old records and old readers are unaffected.

- **Gmail in the legacy capability mapping (#148).** The manifest's
  `legacy_capabilities` table maps Gmail's `message.search` to
  `gmail.messages.list` and `message.get` to `gmail.messages.get`. The
  mapping check now counts the verbs `search` and `get` as reads, beside
  `read`, so such a capability maps only to read operations. No operation,
  message or generated client changes.

- **Nightly drift for Notion (#147).** The drift tool runs Notion's three
  reads (`search`, `pages.get`, `databases.query`) through the generated
  client. Drift now builds each connection from its contract `Connection`,
  so header names and fixed headers go out as a harness sends them
  (Notion's `Notion-Version` pin, Linear `api_key`'s bare `Authorization`
  header).

### Fixed

- **Pinned Python buf plugins (#170).** `buf.gen.yaml` pins the `python`
  and `pyi` plugins to v36.2, the version that produced the committed
  stubs; unpinned, they resolved to a newer protoc and drifted. Generated
  code is unchanged.

### Dependencies

- Rust: `pbjson` and `pbjson-types` 0.8 → 0.9, `base64` 0.22 → 0.23.
  Code that passes `pbjson_types` values to or from the generated types
  needs the matching 0.9 version.
- Go (`gen/go`): `google.golang.org/protobuf` 1.36.10 → 1.36.12.
- TypeScript: `lossless-json` 4.3.3 → 4.3.4 in the lockfile; dev-only
  `typescript` 7 and `vitest` 5.
- Python: lockfile-only updates (`protobuf`, `httpx`); the declared
  dependency ranges are unchanged.
- Weekly grouped Dependabot updates (#156, #171), and minor updates to
  CI actions and test-only modules.

### Consumers

- The runtime moves its contracts pin to 0.23.0 and adds
  `agent_group_memberships` to its embedded v2 bundle JSON Schema before
  the catalog emits the field.
- Rust consumers that use `pbjson-types` directly move to 0.9.

## v0.22.0

### Added

- **Snowflake over the SQL API v2 in every runtime (#142, #144).** The
  database connector's `snowflake_key_pair` connection now runs the generated
  `database.query.run` in Go, Python and TypeScript, each implementing that
  language's SQL connection interface:
  - Go: `connection.NewSnowflakeSQL`;
  - Python: `kei.connection.snowflake_connection`;
  - TypeScript: `newSnowflakeSQL`.

  How every runtime behaves:
  - Each takes a token function: the harness mints the key-pair JWT from
    the released key, and the private key never enters the contracts
    runtime.
  - Each sends `X-Snowflake-Authorization-Token-Type: KEYPAIR_JWT`, binds
    parameters positionally, polls 202 statements, and reads result
    partitions only until `max_rows` is exceeded.
  - A non-2xx status maps to the language's provider error, with no body
    and no token in it.
  - An envelope the runtime cannot read is `connection.ErrDecode` in Go and
    `SnowflakeDecodeError` in Python and TypeScript.
  - Cells keep their precision: NUMBER(38) and any integer beyond 2^53 stay
    strings, DATE and TIMESTAMP_* become RFC 3339 UTC with nanoseconds, and
    special floats are strings.
  - `fixtures/connection/snowflake.v1.json` holds the parity cases all
    three replay.
- **Fixed headers on connections (#143).** The new
  `Connection.fixed_headers` (`FixedHeader {name, value}`) declares
  constant, non-credential headers, and every runtime sends them on each
  request. Go `NewHTTP`, Python `http_connection(..., fixed_headers=)`,
  TypeScript `newHTTP(..., fixedHeaders)` and Rust `HttpConnection::new`
  refuse credential, reserved, repeated, empty or control-character
  headers. The generator checks the same rules (`invalid_fixed_header`).
  Both Notion connections pin `Notion-Version: 2022-06-28`, without which
  Notion refuses every request.
- **Nightly drift for Snowflake (#142).** The drift tool gets a `database`
  adapter that runs `database.query.run` against a Snowflake trial account,
  reading `KEI_SANDBOX_SNOWFLAKE_KEY_PAIR`. A connection that names an
  `engine` scopes its env names by that engine. New files:
  `testenv/drift/database.json` and the synthetic seed
  `testenv/seed/snowflake.sql`; `docs/sandboxes.md#snowflake` documents
  the setup.

### Changed

- **`snowflake_key_pair` setup fields (#142).** The connection now declares
  one secret setup field, `key_pair`: a JSON document with `account`,
  `user`, `role`, `warehouse`, `database` (optional) and `private_key`. It
  replaces the six separate fields, and matches the shape the catalog
  template and kei-cli already store. `scripts/manifest-diff.sh` reports no
  operation-breaking change. A manifest consumer that read the old fields
  must read `key_pair` instead.
- **Stricter Snowflake numeric cells (#144).** The Go Snowflake connection
  now checks integer and decimal cells with the same strict patterns as
  Python and TypeScript, so a form such as `1/2` is drift.

### Consumers

- Agentware's runners can build `key_pair_jwt` / engine `snowflake`
  connections on these runtimes. They move their pins to 0.22.0.
- The catalog's manifest ingest maps the database connector's Snowflake
  engine to its `snowflake` template.
