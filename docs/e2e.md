# Local connector e2e (kind)

A local end-to-end test of the governed connector path: one harness, the
normal `kei-proxy` binary in identity mode, a seeded Postgres, and the GitHub
sandbox. For each call the harness asks kei-proxy for a decision, asks it to
release the connector credential, calls the provider itself, unmarshals the
result into the generated contract type, and the test then checks the audit
row. It needs no live Kei workspace: a loopback fake control plane serves a
hand-built `kei.policy-bundle/v2` bundle with the grants.

It is **local development only**. Every credential in it is a fake or a
testenv placeholder. No CI workflow runs it yet.

## What runs where

| Piece | Where | Notes |
| ----- | ----- | ----- |
| Postgres 16.4, seeded with `testenv/seed/postgres.sql` | kind | NodePort, mapped to `127.0.0.1:15432`. A read-only role `kei_e2e_ro` is added by `testenv/kind/manifests/postgres-readonly.sql`. |
| LocalStack Secrets Manager | kind | NodePort, mapped to `127.0.0.1:14566`. The ready hook stores the read-only DSN as the customer-held secret `kei-e2e/connectors/postgres/dsn`. |
| Fake control plane and identity service | test process, `127.0.0.1` | `testenv/kind/e2e/controlplane.go`: whoami, heartbeat, the v2 bundle, the external credential ref list, an empty delivery queue, and the GitHub credential release. |
| `kei-proxy credential sync`, then `kei-proxy serve` | host process | Identity mode (`KEI_CREDENTIAL_RELEASE=identity`), `KEI_SECRETS_BACKEND=aws-secrets-manager` pointed at LocalStack, a Unix socket and audit spool in a temp directory. Its TCP listener is bound to `127.0.0.1:0`. |
| Harness | test process | `testenv/kind/e2e/harness.go`, a client for the owner-only Unix socket. |

kei-proxy and the harness run on the host because they share the daemon's
Unix socket, the same way a harness and its kei-proxy sidecar do in one pod.
kind holds the stateful data plane.

## The bundle

`testenv/kind/e2e/fixture.go` builds it. The installation's default agent is
bound to two connectors:

- **postgres**: `credential_source: opaque_ref`, `account_model: shared`, a
  `kei://connectors/<id>/dsn` reference on `aws-secrets-manager`. Its
  external `credential_ref` is the LocalStack secret, which `credential sync`
  resolves into the connector index.
- **github**: `credential_source: oauth`, `account_model: shared`. The fake
  identity service releases the sandbox token.

Two linked identities (source `e2e`): a member of the group
`kind-e2e-members`, and a non-member outside it. Four harness tools:

| Tool | Policy | Expected |
| ---- | ------ | -------- |
| `pg_query` | group permit that names the postgres connector | member: permit and DSN release; non-member: deny |
| `github_get_repo` | group permit that names the github connector | member: permit and token release; non-member: deny |
| `pg_peek` | group permit with no `connector_id` (tool-only) | member: permit on authorize, release denied `connector_not_named` |
| `pg_admin` | none | deny `no_matching_policy`, no credential |

## Cases

1. **Postgres, member allowed**: authorize, release the DSN, run
   `SELECT ... FROM accounts` through the generated `databaseops` client,
   then protojson round-trip to `RunQueryResponse`. Checks a NULL cell, the id
   above 2^53 as an exact string, and 101 seeded accounts.
2. **Postgres, non-member denied**: no permit, the release has a typed reason
   and no credential.
3. **Tool without a permit denied**: `pg_admin`, `no_matching_policy`.
4. **Tool-only permit**: `pg_peek` is permitted, its release denies
   `connector_not_named` with no credential.
5. **GitHub, non-member denied**.
6. **GitHub, member allowed**: authorize, release the token, then
   `GetRepository` on the sandbox repository through the generated
   `githubops` client and a protojson round-trip to `GetRepositoryResponse`.
   The sandbox call needs `KEI_SANDBOX_GITHUB_TOKEN`, `KEI_SANDBOX_GITHUB_OWNER`
   and `KEI_SANDBOX_GITHUB_REPO` (see [sandboxes.md](sandboxes.md)). When any
   of them is unset, the fake releases a placeholder, the authorize and
   release still run, and only the provider call **skips** with a `SKIP github
   sandbox call: ... unset` message.
7. **Audit rows**: the spool has one row per authorize and per release, with
   the decision, the `user:` subject and the policy reason; the allowed
   postgres release has `credential_kind: secret_store`, the GitHub one
   `oauth`. Neither the audit spool nor kei-proxy's output contains the DSN,
   the GitHub token or the runtime token.

An exact-target request (a tool plus `connector`) is audited with
`tool_name: connector:<connector_id>/<capability>`, not the harness tool name,
so `pg_query` and `pg_admin` rows differ only in decision and reason.

## Run it

Prerequisites: `kind`, `kubectl`, Go 1.27, podman (or docker), and a
`kei-proxy` build that has identity-mode release for `opaque_ref` connectors
(kei-connector-runtime `main`):

```sh
git -C ../kei-connector-runtime pull
go -C ../kei-connector-runtime build -o "$PWD/kei-proxy" ./cmd/kei-proxy

make -C testenv/kind e2e KEI_PROXY_PATH="$PWD/kei-proxy"
```

`make e2e` creates the cluster, runs the test, and always deletes the
cluster, even when the test fails. The steps on their own:

```sh
make -C testenv/kind up                                # cluster, seed, LocalStack secret
make -C testenv/kind test KEI_PROXY_PATH=/path/kei-proxy
make -C testenv/kind down                              # deletes the cluster and its volumes
```

With the GitHub sandbox, export its variables first (from the sandbox
secret, never a literal in a file):

```sh
export KEI_SANDBOX_GITHUB_TOKEN=... KEI_SANDBOX_GITHUB_OWNER=... KEI_SANDBOX_GITHUB_REPO=...
```

kind uses podman when it is installed (`KIND_EXPERIMENTAL_PROVIDER=podman`);
pass `KIND_EXPERIMENTAL_PROVIDER=` to use docker. `make -C testenv/kind unit`
runs only the module's unit tests (fixture decisions, fake control plane,
audit reader), which need no cluster; without `KIND_E2E=1` the live test
skips.

`KIND_E2E_SECRETS_ENDPOINT` overrides the LocalStack endpoint
(default `http://127.0.0.1:14566`).

## Cleanup

`make down` (and `make e2e`) runs `kind delete cluster`, which removes the
node container and everything in it; the Postgres and LocalStack data are
`emptyDir` volumes inside the node. The test removes its temp directory
(socket, state, audit spool) and stops kei-proxy. Afterwards `podman ps -a`
and `podman volume ls` show nothing from the e2e.
