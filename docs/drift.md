# Nightly drift check

The runtime unmarshals provider responses leniently: an unknown field is
dropped, so a provider adding a key does not break a release. The drift
check is the strict counterpart. Every night it calls each READ operation of
the covered connectors against a sandbox account, re-unmarshals the response
with unknown fields rejected, and reports every place where the payload no
longer fits the contract.

Code: `tools/drift`. Request files: `testenv/drift/<connector>.json`.
Workflow: `.github/workflows/drift.yaml` (04:23 UTC and on demand).

## What runs

For each connector in `manifest/connector-manifest.v1.json`:

1. **Request file.** `testenv/drift/<connector>.json` lists one request per
   read-class operation. A test (`TestEveryReadOpHasARequest`) fails when a
   read op of a connector that has a request file has no request, so a new
   read op cannot slip out of the nightly set. Write ops are never called.
2. **Credentials.** The first manifest connection whose secret setup fields
   are all set as `KEI_SANDBOX_<CONNECTOR>_<FIELD>` is used.
3. **Resource variables.** Request args name sandbox resources through
   `${KEI_SANDBOX_<CONNECTOR>_<FIELD>}` placeholders, so the repo hard-codes
   no org, repo or team. With credentials set, an unset resource variable is
   an `ERROR` for that op. A credential variable can never be a placeholder.
4. **Call and strict check.** The op runs through the generated Go ops. The
   captured body is normalized the way the generated decode does it (GraphQL
   `data` envelope unwrapped, a top-level JSON array wrapped into the
   response's list field), then unmarshalled strictly.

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
so a run without their sandbox secrets is red, not a green run that checked
nothing.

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

## Secrets and variables

Credentials are repository **secrets**. The sandbox resources are repository
**variables** (not secret, but kept out of the public files). The owner
creates the sandbox accounts on the Haikei test persona and sets the values.
Tokens are read-only.

### GitHub

| Name | Kind | Value |
|---|---|---|
| `KEI_SANDBOX_GITHUB_TOKEN` | secret | Fine-grained PAT on the test persona, limited to the sandbox repository, read-only: Metadata, Contents, Issues, Pull requests, Actions. Add Checks read-only if the token form offers it; otherwise `github.checks.runs.list` reports a 403 `ERROR`. |
| `KEI_SANDBOX_GITHUB_OWNER` | variable | Sandbox repository owner |
| `KEI_SANDBOX_GITHUB_REPO` | variable | Sandbox repository name |
| `KEI_SANDBOX_GITHUB_BRANCH` | variable | A branch, such as the default branch |
| `KEI_SANDBOX_GITHUB_COMMIT_SHA` | variable | A full commit sha on that branch that has check runs |
| `KEI_SANDBOX_GITHUB_FILE_PATH` | variable | A file path, such as `README.md` |
| `KEI_SANDBOX_GITHUB_DIR_PATH` | variable | A directory path, such as `docs` |
| `KEI_SANDBOX_GITHUB_ISSUE_NUMBER` | variable | An issue number |
| `KEI_SANDBOX_GITHUB_PULL_NUMBER` | variable | A pull request number that has at least one review |
| `KEI_SANDBOX_GITHUB_WORKFLOW_ID` | variable | A workflow file name, such as `ci.yaml` |
| `KEI_SANDBOX_GITHUB_RUN_ID` | variable | A workflow run id. Runs expire with the repository's log retention, so pick a run within that window or raise the retention, and refresh it when it expires. |

### Linear

| Name | Kind | Value |
|---|---|---|
| `KEI_SANDBOX_LINEAR_API_KEY` | secret | Personal API key on the test persona with Read permission only, restricted to the sandbox team |
| `KEI_SANDBOX_LINEAR_TEAM_ID` | variable | The sandbox team's id (the UUID, not the key: `linear.cycles.list` filters on the id) |
| `KEI_SANDBOX_LINEAR_ISSUE_ID` | variable | An issue identifier or id in that team |
| `KEI_SANDBOX_LINEAR_SEARCH_TERM` | variable | A word that matches at least one seeded issue |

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
3. Document the secret and the resource variables above, with read-only
   scopes.
4. Ask the owner to create the sandbox account and set the secrets and
   variables, then add the connector to `-require` in the workflow.
