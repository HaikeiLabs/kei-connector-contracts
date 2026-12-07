# Nightly drift check

The runtime unmarshals provider responses leniently: an unknown field is
dropped, so a provider adding a key does not break a release. The drift
check is the strict counterpart. Every night it calls each READ operation of
the covered connectors against a sandbox account, re-unmarshals the response
with unknown fields rejected, and reports every place where the payload no
longer fits the contract.

Code: `tools/drift`. Request files: `testenv/drift/<connector>.json`.
Workflow: `.github/workflows/drift.yaml`, on the self-hosted `kei-eks-deploy`
runner, 04:23 UTC and on manual dispatch only.

## What runs

For each connector in `manifest/connector-manifest.v1.json`:

1. **Request file.** `testenv/drift/<connector>.json` lists one request per
   read-class operation. A test (`TestEveryReadOpHasARequest`) fails when a
   read op of a connector that has a request file has no request, so a new
   read op cannot slip out of the nightly set. Write ops are never called.
2. **Credentials.** The first manifest connection whose secret setup fields
   are all set as `KEI_SANDBOX_<CONNECTOR>_<FIELD>` is used. A connection
   that names an `engine` uses the engine instead of the connector id: the
   `database` connector's `snowflake_key_pair` reads
   `KEI_SANDBOX_SNOWFLAKE_KEY_PAIR`.
3. **Resource variables.** Request args name sandbox resources through
   `${KEI_SANDBOX_<CONNECTOR>_<FIELD>}` placeholders, so the repo hard-codes
   no org, repo or team. With credentials set, an unset resource variable is
   an `ERROR` for that op. A credential variable can never be a placeholder.
4. **Call and strict check.** The op runs through the generated Go ops. The
   captured body is normalized the way the generated decode does it (GraphQL
   `data` envelope unwrapped, a top-level JSON array wrapped into the
   response's list field), then unmarshalled strictly. Snowflake is the
   exception: its body is the SQL API v2 result envelope, not the response
   message, so the check is the connection's own envelope decoding, and a
   `connection.ErrDecode` is reported as `DRIFT`.

Outcomes, one line each:

| Line | Meaning |
|---|---|
| `PASS <op>` | The payload fits the contract. |
| `DRIFT <op>: <path>: ...` | Unknown field or type mismatch, one line per finding. |
| `ERROR <op>: ...` | The call failed (auth, 404, rate limit) or a resource variable is unset. |
| `SKIP <connector>: ...` | No request file, adapter or credentials. |
| `drift[<connector>]: N pass, ...` | Per-connector summary, with `ok`, `drift`, `error` or `skipped: <why>`. |

The process exits 1 on any drift or error.

### Required connectors

`-require github,linear` (or `KEI_DRIFT_REQUIRE=github,linear`) turns a skip
of those connectors into an `ERROR`. A required connector missing from the
manifest is an error too. The nightly workflow requires github and linear,
so a run without their sandbox credentials is red, not a green run that
checked nothing. The workflow's first step also fails, with a message naming
the missing variable, when `KEI_SANDBOX_GITHUB_TOKEN` or
`KEI_SANDBOX_LINEAR_API_KEY` is absent from the runner environment.

### Reports and issues

With `-report-dir DIR`, every failing op gets `DIR/<op>.md`. A connector-level
failure (such as missing credentials for a required connector) is written as
`<connector>.sandbox.md`. A drift report is a table of field path, provider
JSON type and expected type. It never quotes a provider value or a
credential, because the issues are public.

The workflow opens one issue per file titled `drift: <op>`. If an open issue
with that title exists, it replaces that issue's body with the latest report
and a link to the run, so each op has a single issue. Close the issue once
the contract or the sandbox is fixed. The next failing run opens a new one.

## Credentials and sandbox resources

The workflow reads no repository secrets or variables. The `kei-eks-deploy`
runner pod gets every `KEI_SANDBOX_*` variable from AWS Secrets Manager
through External Secrets:

| Secrets Manager entry | Provides |
|---|---|
| `kei/ci/connector-sandbox/github-read-token` | `KEI_SANDBOX_GITHUB_TOKEN` |
| `kei/ci/connector-sandbox/linear-read-key` | `KEI_SANDBOX_LINEAR_API_KEY` |
| `kei/ci/connector-sandbox/snowflake-key-pair` | `KEI_SANDBOX_SNOWFLAKE_KEY_PAIR` |
| `kei/ci/connector-sandbox/notion-read-token` | `KEI_SANDBOX_NOTION_TOKEN` (not provisioned yet) |
| `kei/ci/connector-sandbox/resources` | A JSON object whose keys are the resource variable names below |

The owner creates the sandbox accounts on the Haikei test persona and
stores the values. Tokens are read-only. Because the runner holds these
credentials, the workflow triggers only on `schedule` and
`workflow_dispatch`. Never add `pull_request` or `pull_request_target`: a
pull request from a fork would run its code with the sandbox credentials.

The tool reads plain environment variables, so the variable names are the
contract. Where the values come from is the runner's concern.

### GitHub

| Variable | Kind | Value |
|---|---|---|
| `KEI_SANDBOX_GITHUB_TOKEN` | credential | Fine-grained PAT on the test persona, limited to the sandbox repository, read-only: Metadata, Contents, Issues, Pull requests, Actions. Add Checks read-only if the token form offers it; otherwise `github.checks.runs.list` reports a 403 `ERROR`. |
| `KEI_SANDBOX_GITHUB_OWNER` | resource | Sandbox repository owner |
| `KEI_SANDBOX_GITHUB_REPO` | resource | Sandbox repository name |
| `KEI_SANDBOX_GITHUB_BRANCH` | resource | A branch, such as the default branch |
| `KEI_SANDBOX_GITHUB_COMMIT_SHA` | resource | A full commit sha on that branch that has check runs |
| `KEI_SANDBOX_GITHUB_FILE_PATH` | resource | A file path, such as `README.md` |
| `KEI_SANDBOX_GITHUB_DIR_PATH` | resource | A directory path, such as `docs` |
| `KEI_SANDBOX_GITHUB_ISSUE_NUMBER` | resource | An issue number |
| `KEI_SANDBOX_GITHUB_PULL_NUMBER` | resource | A pull request number that has at least one review |
| `KEI_SANDBOX_GITHUB_WORKFLOW_ID` | resource | A workflow file name, such as `ci.yaml` |
| `KEI_SANDBOX_GITHUB_RUN_ID` | resource | A workflow run id. Runs expire with the sandbox repository's log retention, so pick a run within that window or raise the retention, and refresh it when it expires. |

### Linear

| Variable | Kind | Value |
|---|---|---|
| `KEI_SANDBOX_LINEAR_API_KEY` | credential | Personal API key on the test persona with Read permission only, restricted to the sandbox team |
| `KEI_SANDBOX_LINEAR_TEAM_ID` | resource | The sandbox team's id (the UUID, not the key: `linear.cycles.list` filters on the id) |
| `KEI_SANDBOX_LINEAR_ISSUE_ID` | resource | An issue identifier or id in that team |
| `KEI_SANDBOX_LINEAR_SEARCH_TERM` | resource | A word that matches at least one seeded issue |

### Snowflake (database connector)

| Variable | Kind | Value |
|---|---|---|
| `KEI_SANDBOX_SNOWFLAKE_KEY_PAIR` | credential | The `key_pair` JSON document of the read-only drift service user: `account`, `user`, `role`, `warehouse`, `database` and `private_key` (unencrypted PKCS#8 PEM). The tool mints the key-pair JWT from it; neither the key nor the JWT is ever printed. |

The request file needs no resource variables: the seeded table names are
synthetic and fixed (`testenv/seed/snowflake.sql`). Drift runs the
`database` connector over `snowflake_key_pair` only; the DSN engines are
proven by the `Database testenv` job.

### Notion

Not required yet: drift skips Notion until the owner provisions its
sandbox, then adds it to `-require`.

| Variable | Kind | Value |
|---|---|---|
| `KEI_SANDBOX_NOTION_TOKEN` | credential | Internal integration secret with the **Read content** capability only (no update, insert or user information), shared only with the `kei-sandbox` page. It is the `integration_token` connection's `token` field. |
| `KEI_SANDBOX_NOTION_PAGE_ID` | resource | The `kei-sandbox` page's id |
| `KEI_SANDBOX_NOTION_DATABASE_ID` | resource | The `kei-sandbox tasks` database's id |
| `KEI_SANDBOX_NOTION_SEARCH_TERM` | resource | `kei-sandbox` |

Drift builds each connection from the contract `Connection` its credential
belongs to, so a connection's header name and fixed headers go out as a
harness's would. For Notion that includes the `Notion-Version` pin.

Use synthetic seed data only. Payload values never reach the reports, but
the sandbox content should still contain nothing real.

## Run it locally

```sh
cd tools/drift
export KEI_SANDBOX_GITHUB_TOKEN=... KEI_SANDBOX_GITHUB_OWNER=... # and the rest
go run ./cmd/drift \
  -manifest ../../manifest/connector-manifest.v1.json \
  -requests-dir ../../testenv/drift \
  -connector github -require github -report-dir /tmp/drift-report
```

`-base-url github=http://127.0.0.1:8080` points a connector at a mock.

## Add a connector

1. Add an adapter in `tools/drift/cmd/drift/adapters.go`: an op table mapping
   every read op id to `opOf(q.<Method>)` over the generated ops, and an
   entry in `adapters` and `adapterOpIDs`. Set `env.graphql = true` when the
   connector answers GraphQL envelopes.
2. Add `testenv/drift/<connector>.json` with one request per read op. Use
   `${KEI_SANDBOX_<CONNECTOR>_<FIELD>}` placeholders for every resource
   name. `go test ./...` in `tools/drift` fails until every read op is
   covered and every identifying arg is a placeholder.
3. Document the credential and resource variables above, with read-only
   scopes.
4. Ask the owner to create the sandbox account and store its credential and
   resource ids in AWS Secrets Manager for the runner's External Secrets,
   then add the connector to `-require` and to the credential check in the
   workflow.
