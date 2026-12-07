# Connector sandboxes

The nightly drift check (`tools/drift`, see `docs/drift.md`) runs safe READ
operations against real provider **sandboxes**: free or developer tier
accounts on the Haikei test persona that hold only synthetic data. This page
is the contract for those sandboxes: what each account is, the token scopes,
where the credentials and resource ids are stored, and how the data is
reseeded.

Rules that apply to every connector:

- **Only the owner creates sandbox accounts and tokens.** Workers and
  contributors name secret names, scopes and steps; they never hold values.
- **Credentials live only in AWS Secrets Manager.** External Secrets Operator
  (ESO) syncs them into the environment of the self-hosted EKS runners that
  run drift. They are never in files, commits, PR text, logs, shell history
  or command-line arguments: every value is entered through
  `--secret-string file:///dev/stdin`.
- **Drift tokens are read-only.** Seeding needs write access, so it uses a
  separate, short-lived seed token that is **never stored anywhere but the
  owner's password manager**: the owner exports it in their own shell only
  for the seed run and revokes it afterwards.
- **Synthetic data only.** Every seeded title contains `kei-sandbox`; nothing
  real is ever copied into a sandbox.

## Where values live

| AWS Secrets Manager secret | Content | Runner env (via ESO) |
| --- | --- | --- |
| `kei/ci/connector-sandbox/github-read-token` | the GitHub drift token, plain string | `KEI_SANDBOX_GITHUB_TOKEN` |
| `kei/ci/connector-sandbox/linear-read-key` | the Linear drift key, plain string | `KEI_SANDBOX_LINEAR_API_KEY` |
| `kei/ci/connector-sandbox/snowflake-key-pair` | the Snowflake `key_pair` JSON document (see [snowflake](#snowflake)) | `KEI_SANDBOX_SNOWFLAKE_KEY_PAIR` |
| `kei/ci/connector-sandbox/notion-read-token` | the Notion drift integration secret, plain string (not provisioned yet) | `KEI_SANDBOX_NOTION_TOKEN` |
| `kei/ci/connector-sandbox/resources` | one JSON object; its keys are exactly the resource names below, each key becomes one env var | `KEI_SANDBOX_GITHUB_*`, `KEI_SANDBOX_LINEAR_*`, `KEI_SANDBOX_NOTION_*` |

The env names follow drift's rule `KEI_SANDBOX_<CONNECTOR>_<FIELD>`
(credentials: manifest connector id and setup field, upper-cased). The
resource names are the ones drift's request files use
(`testenv/drift/*.json`):

| Key in `kei/ci/connector-sandbox/resources` | Value (written by the seed tool) |
| --- | --- |
| `KEI_SANDBOX_GITHUB_OWNER` | sandbox repository owner login |
| `KEI_SANDBOX_GITHUB_REPO` | sandbox repository name |
| `KEI_SANDBOX_GITHUB_BRANCH` | `kei-sandbox/seed-pr` |
| `KEI_SANDBOX_GITHUB_COMMIT_SHA` | head commit of that branch (has a workflow run, so it has check runs) |
| `KEI_SANDBOX_GITHUB_FILE_PATH` | `sandbox/seed-one.md` (on that branch) |
| `KEI_SANDBOX_GITHUB_DIR_PATH` | `sandbox` (on that branch) |
| `KEI_SANDBOX_GITHUB_ISSUE_NUMBER` | number of `[kei-sandbox] issue with null fields` |
| `KEI_SANDBOX_GITHUB_PULL_NUMBER` | number of `[kei-sandbox] seed pull request` (has one review) |
| `KEI_SANDBOX_GITHUB_WORKFLOW_ID` | `kei-sandbox.yaml` |
| `KEI_SANDBOX_GITHUB_RUN_ID` | newest `kei-sandbox.yaml` run on the branch head |
| `KEI_SANDBOX_LINEAR_TEAM_ID` | the sandbox team's id (the UUID, not the key) |
| `KEI_SANDBOX_LINEAR_ISSUE_ID` | identifier (`<TEAMKEY>-<n>`) of the searchable seeded issue |
| `KEI_SANDBOX_LINEAR_SEARCH_TERM` | `keiseedsearch` |
| `KEI_SANDBOX_NOTION_PAGE_ID` | id of the `kei-sandbox` page (by hand: no Notion seed tool) |
| `KEI_SANDBOX_NOTION_DATABASE_ID` | id of the `kei-sandbox tasks` database (by hand) |
| `KEI_SANDBOX_NOTION_SEARCH_TERM` | `kei-sandbox` |

Seed-only tokens use the `KEI_SEED_` prefix, outside the `KEI_SANDBOX_`
namespace, so drift can never pick one up: `KEI_SEED_GITHUB_TOKEN`,
`KEI_SEED_LINEAR_API_KEY`.

## Status

| Connector | Account | Status |
| --- | --- | --- |
| github | GitHub account on the test persona, sandbox repository exists | ready: seed tool built; owner reseeds and stores the secrets |
| linear | Linear workspace on the test persona, sandbox team exists | ready: seed tool built; owner reseeds and stores the secrets |
| notion | Notion Free workspace | drift adapter and request file built; needs owner (account, integration, secrets); seeded by hand, no seed tool |
| hubspot | HubSpot developer test account | needs owner; seed tool not built |
| atlassian | Atlassian Cloud Free site (Jira + Confluence) | needs owner; seed tool not built |
| sentry | Sentry Developer (free) plan | needs owner; seed tool not built |
| airtable | Airtable Free workspace | needs owner; seed tool not built |
| power_bi | Microsoft 365 developer tenant or Fabric trial | needs owner and design (see below) |
| omni | Omni trial or partner instance | needs owner and vendor access |
| snowflake | Snowflake trial account | ready: seed SQL and drift adapter built; owner provisions, seeds and stores the secret |

## Seed tools: reseed / fill missing data

`testenv/sandboxes` is its own Go module (stdlib only, like `tools/drift`),
with one command per connector. The sandbox repository and team already
exist; the tools **reseed** them:

- they fill in whatever is **missing** from a deterministic synthetic
  dataset and leave existing data alone. Titles, names, paths and comment
  bodies are the idempotency keys, so re-runs never duplicate, and a run
  after hand edits or deletions restores only what is gone;
- `--dry-run` reads the sandbox and prints the plan (`would create ...`)
  without writing;
- they refuse to run unless the target's name contains `sandbox` (the GitHub
  repository name, the Linear team name), so they cannot spam a real project;
- the last thing they print is the **resources JSON** (and, with
  `--resources-out FILE`, they also write it to a file). A value that does
  not exist yet (dry-run, or a workflow run Actions has not started) is left
  out of the JSON and printed as `# <NAME> not set: <reason>`, so a wrong
  value is never stored;
- they redact their own token from every line.

Unit tests run against in-memory fake HTTP servers; no test touches the
network:

```sh
go -C testenv/sandboxes test -count=1 -race ./...
```

## Storing the values

Run with the AWS profile and region that own the CI secrets. A value is
pasted at a hidden prompt and piped from a shell builtin, so it never
appears in argv, the process list or shell history. For a secret that
already exists, use `aws secretsmanager put-secret-value --secret-id <name>`
in place of `create-secret --name <name>`.

```sh
# a token: paste at the prompt, Enter
read -rs T && printf %s "$T" | aws secretsmanager create-secret \
  --name kei/ci/connector-sandbox/github-read-token --secret-string file:///dev/stdin; unset T

# the resources JSON: merge both seed outputs (ids, not credentials)
jq -s add "$D/github.json" "$D/linear.json" | aws secretsmanager create-secret \
  --name kei/ci/connector-sandbox/resources --secret-string file:///dev/stdin
```

## github

**Account.** The sandbox repository on the test persona (its name must
contain `sandbox`). The default branch needs at least one commit and Actions
must be enabled.

**Drift token** (`kei/ci/connector-sandbox/github-read-token` ->
`KEI_SANDBOX_GITHUB_TOKEN`, the `pat` connection's `token` field):
fine-grained personal access token, resource owner = the test persona,
**Only select repositories** = the sandbox repository, repository permissions
all **Read-only**:

| Permission | Access | Used by |
| --- | --- | --- |
| Metadata | Read-only (mandatory) | all |
| Contents | Read-only | `github.repos.*`, `github.git.*` |
| Issues | Read-only | `github.issues.list`, `github.issues.get` |
| Pull requests | Read-only | `github.pulls.*` |
| Actions | Read-only | `github.actions.*` |
| Checks | Read-only, if the token form offers it | `github.checks.runs.list` |

**Seed token** (`KEI_SEED_GITHUB_TOKEN`, never stored): fine-grained token on
the same single repository with Metadata and Actions read; Issues, Pull
requests and Contents **read and write**; Workflows **read and write** (to
commit the workflow file). Shortest expiry; revoke after seeding.

**Dataset** (`testenv/sandboxes/github/seed.go`):

- label `kei-sandbox-seed`;
- issues `[kei-sandbox] issue with labels`, `[kei-sandbox] issue with null
  fields` (no body, labels, assignees or milestone), `[kei-sandbox] unicode
  issue — ...` and `[kei-sandbox] closed issue` (closed after creation);
- workflow `.github/workflows/kei-sandbox.yaml` on the default branch, which
  runs on every push, so the seed's own commits produce workflow runs;
- branch `kei-sandbox/seed-pr` with two commits (`sandbox/seed-one.md`,
  `sandbox/seed-two.md`) and the pull request `[kei-sandbox] seed pull
  request` from it into the default branch, with one COMMENT review (an
  author cannot approve their own pull request). Never merge it.

The tool waits up to `--run-wait` (default 90s) for Actions to start a run on
the branch head. Runs expire with the repository's log retention: when
`KEI_SANDBOX_GITHUB_RUN_ID` goes stale, start a new run with
`gh workflow run kei-sandbox.yaml --ref kei-sandbox/seed-pr -R <owner>/<repo>`
(against the sandbox repository), re-run the seed and update the resources
secret.

**Reseed command.**

```sh
read -rs KEI_SEED_GITHUB_TOKEN && export KEI_SEED_GITHUB_TOKEN   # paste, Enter
go -C testenv/sandboxes run ./github --owner <login> --repo <sandbox-repo> --dry-run
go -C testenv/sandboxes run ./github --owner <login> --repo <sandbox-repo> --resources-out "$D/github.json"
unset KEI_SEED_GITHUB_TOKEN
```

## linear

**Account.** The sandbox team in the Linear workspace on the test persona
(its name must contain `sandbox`).

**Drift key** (`kei/ci/connector-sandbox/linear-read-key` ->
`KEI_SANDBOX_LINEAR_API_KEY`, the `api_key` connection's `api_key` field;
sent as the bare `Authorization` header, no `Bearer`): personal API key with
permission **Read** only, team access restricted to the sandbox team.

**Seed key** (`KEI_SEED_LINEAR_API_KEY`, never stored): personal API key with
**Write** permission (labels, issues and comments), restricted to the sandbox
team. Revoke after seeding.

**Dataset** (`testenv/sandboxes/linear/seed.go`): label `kei-sandbox-seed` in
the team; issues `[kei-sandbox] keiseedsearch issue with label and comments`
(label, priority 2, two comments; the search term is in its title and
description), `[kei-sandbox] issue with null fields` (no description, labels,
priority, assignee or comments) and `[kei-sandbox] unicode issue — ...`.
Missing comments are re-added; existing ones are left alone. Linear indexes
new issues for search asynchronously, so `linear.issues.search` may need a
few minutes after the first seed.

**Reseed command.**

```sh
read -rs KEI_SEED_LINEAR_API_KEY && export KEI_SEED_LINEAR_API_KEY   # paste, Enter
go -C testenv/sandboxes run ./linear --team-key <KEY> --dry-run
go -C testenv/sandboxes run ./linear --team-key <KEY> --resources-out "$D/linear.json"
unset KEI_SEED_LINEAR_API_KEY
```

## Owner checklists (not provisioned yet)

These connectors have no sandbox values stored yet, so drift skips them.
Notion already has its drift adapter and request file and is waiting only on
the owner; the others have neither. The env names below are proposed so future drift adapters and seed
tools agree on them. When one is provisioned, its read token goes in its own
`kei/ci/connector-sandbox/<connector>-read-token` secret (proposed) and its
resource ids become new keys in `kei/ci/connector-sandbox/resources`, both
wired through ESO like github and linear. Seed data is created by hand,
synthetic only, every title containing `kei-sandbox`.

### notion

- **Account:** Notion Free workspace on the test persona.
- **Create:** a page `kei-sandbox` holding a database `kei-sandbox tasks`
  with three rows (one with every property empty); an **internal
  integration** with capability **Read content** only (no update, insert or
  user information); share only the `kei-sandbox` page with it.
- **Drift token:** `kei/ci/connector-sandbox/notion-read-token` ->
  `KEI_SANDBOX_NOTION_TOKEN` (the integration secret, the
  `integration_token` connection's `token`). Stored in AWS Secrets Manager
  and synced by ESO like github and linear, never a GitHub secret.
- **Resources** (keys in `kei/ci/connector-sandbox/resources`):
  `KEI_SANDBOX_NOTION_PAGE_ID`, `KEI_SANDBOX_NOTION_DATABASE_ID`,
  `KEI_SANDBOX_NOTION_SEARCH_TERM` (`kei-sandbox`).
- **Drift:** `testenv/drift/notion.json` runs `notion.search`,
  `notion.pages.get` and `notion.databases.query`. Once the values are
  stored, add `notion` to the nightly workflow's `-require` list.

### hubspot

- **Account:** HubSpot developer account with a **developer test account**.
- **Create:** a few synthetic contacts, companies and deals named
  `kei-sandbox ...`; a **private app** in the test account with read scopes
  only for the objects the connector reads (for example
  `crm.objects.contacts.read`, `crm.objects.companies.read`,
  `crm.objects.deals.read`).
- **Env names:** `KEI_SANDBOX_HUBSPOT_TOKEN` (private app token, the
  `private_app` connection's `token`).

### atlassian

- **Account:** Atlassian Cloud Free site with Jira and Confluence.
- **Create:** a Jira project (key for example `KSB`) with a few synthetic
  issues and comments, a Confluence space with two pages; a dedicated test
  user with **browse/view only** permission on that project and space, and an
  API token for that user (a scoped token with read scopes only where
  available).
- **Env names:** `KEI_SANDBOX_ATLASSIAN_SITE_URL`, `KEI_SANDBOX_ATLASSIAN_EMAIL`,
  `KEI_SANDBOX_ATLASSIAN_TOKEN` (the `api_token` connection's fields),
  `KEI_SANDBOX_ATLASSIAN_PROJECT_KEY`, `KEI_SANDBOX_ATLASSIAN_SPACE_KEY`.

### sentry

- **Account:** Sentry Developer (free) plan organization on the test persona.
- **Create:** one project; send a few synthetic events to it (for example
  with `sentry-cli send-event`; the DSN is not stored); an auth token (or
  internal integration) with scopes `org:read`, `project:read`, `event:read`
  only.
- **Env names:** `KEI_SANDBOX_SENTRY_TOKEN`,
  `KEI_SANDBOX_SENTRY_ORGANIZATION_SLUG` (the `auth_token` connection's
  fields), `KEI_SANDBOX_SENTRY_PROJECT_SLUG`.

### airtable

- **Account:** Airtable Free workspace.
- **Create:** a base `kei-sandbox` with one table and a handful of synthetic
  records (one with empty fields); a personal access token with scopes
  `data.records:read` and `schema.bases:read`, access limited to that base.
- **Env names:** `KEI_SANDBOX_AIRTABLE_TOKEN` (the `pat` connection's `token`),
  `KEI_SANDBOX_AIRTABLE_BASE_ID`, `KEI_SANDBOX_AIRTABLE_TABLE_ID`.

### power_bi

- **Account:** a Microsoft 365 developer tenant or Fabric trial on the test
  persona.
- **Create:** a workspace with one synthetic dataset and report; an Entra app
  registration (service principal) added to the workspace as **Viewer**.
- **Env names (proposed):** `KEI_SANDBOX_POWER_BI_TENANT_ID`,
  `KEI_SANDBOX_POWER_BI_CLIENT_ID`, `KEI_SANDBOX_POWER_BI_CLIENT_SECRET`,
  `KEI_SANDBOX_POWER_BI_WORKSPACE_ID`.
- **Design gap:** the manifest's only Power BI connection is `user_obo`
  (`token_exchange`); drift cannot use a static credential for it, so it
  needs a client-credentials path in the drift adapter before these secrets
  are useful.

### omni

- **Account:** an Omni trial or partner instance (no self-serve free tier).
- **Create:** a synthetic model and one document; an API key that can only
  read.
- **Env names:** `KEI_SANDBOX_OMNI_BASE_URL`, `KEI_SANDBOX_OMNI_API_KEY` (the
  `api_key` connection's fields). Drift treats `*_BASE_URL` values as
  non-secret (they are not redacted).

### snowflake

- **Account:** a Snowflake trial account (time-limited: re-provision when it
  expires). Drift runs it in the nightly job only; nothing calls it on a pull
  request.
- **Connector:** the manifest connector `database`, connection
  `snowflake_key_pair` (kind `key_pair_jwt`, engine `snowflake`). Its one
  secret setup field is `key_pair`, so drift reads
  **`KEI_SANDBOX_SNOWFLAKE_KEY_PAIR`**: a connection that names an engine
  uses the engine, not the connector id, in its env names.
- **Secret:** `kei/ci/connector-sandbox/snowflake-key-pair`, a JSON object
  with the keys `account`, `user`, `role`, `warehouse`, `database` and
  `private_key` (the unencrypted PKCS#8 PEM). It is the same document an
  admin stores for a Kei Snowflake connector. ESO maps it, as one string, to
  `KEI_SANDBOX_SNOWFLAKE_KEY_PAIR`. No resource variables: the seeded table
  names are synthetic and fixed.
- **Create (owner, in a Snowflake worksheet as `ACCOUNTADMIN`):**

  ```sql
  CREATE WAREHOUSE KEI_DRIFT_WH WAREHOUSE_SIZE = XSMALL AUTO_SUSPEND = 60 AUTO_RESUME = TRUE INITIALLY_SUSPENDED = TRUE;
  CREATE DATABASE KEI_SANDBOX;
  CREATE ROLE KEI_DRIFT_READER;
  GRANT USAGE ON WAREHOUSE KEI_DRIFT_WH TO ROLE KEI_DRIFT_READER;
  GRANT USAGE ON DATABASE KEI_SANDBOX TO ROLE KEI_DRIFT_READER;
  GRANT USAGE ON SCHEMA KEI_SANDBOX.PUBLIC TO ROLE KEI_DRIFT_READER;
  GRANT SELECT ON ALL TABLES IN SCHEMA KEI_SANDBOX.PUBLIC TO ROLE KEI_DRIFT_READER;
  GRANT SELECT ON FUTURE TABLES IN SCHEMA KEI_SANDBOX.PUBLIC TO ROLE KEI_DRIFT_READER;
  CREATE USER KEI_DRIFT TYPE = SERVICE DEFAULT_ROLE = KEI_DRIFT_READER DEFAULT_WAREHOUSE = KEI_DRIFT_WH;
  GRANT ROLE KEI_DRIFT_READER TO USER KEI_DRIFT;
  ALTER USER KEI_DRIFT SET RSA_PUBLIC_KEY = '<public key body, generated locally>';
  ```

  Generate the key pair locally (`openssl genrsa 2048 | openssl pkcs8
  -topk8 -nocrypt`), set the public key on the user, write the JSON document
  and store it with `--secret-string file:///dev/stdin`; delete the local
  files afterwards. The role grants `SELECT` only: that role is the
  read-only guarantee.
- **Seed (owner):** run `testenv/seed/snowflake.sql` as `ACCOUNTADMIN` (or a
  role that owns `KEI_SANDBOX`). It is idempotent (`CREATE OR REPLACE`) and
  loads the same 101 accounts and 301 issues as the container seeds.
- **Request file:** `testenv/drift/database.json` runs `database.query.run`
  once, covering a bind parameter, a NULL, the id `9007199254740993`, a
  NUMBER(38), a NUMBER(38,18), a VARIANT, a TIMESTAMP_TZ and a DATE.
