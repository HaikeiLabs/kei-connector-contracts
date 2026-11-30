# Connector sandboxes

The nightly drift check (`tools/drift`, `.github/workflows/drift.yaml`) runs
safe READ operations against real provider **sandboxes**: free or developer
tier accounts on the Haikei test persona that hold only synthetic data. This
page is the contract for those sandboxes: what each account is, what the owner
creates, the token scopes, the secret names and how the data is seeded.

Rules that apply to every connector:

- **Only the owner creates sandbox accounts and tokens.** Workers and
  contributors name secret names, scopes and steps; they never hold values.
- **Credentials live only in the secret store**: GitHub Actions repository
  secrets on `HaikeiLabs/kei-connector-contracts`, set with
  `gh secret set <NAME> -R HaikeiLabs/kei-connector-contracts`, which prompts
  for the value so it never lands in shell history. Never in files, commits,
  PR text or logs.
- **Drift tokens are read-only.** Seeding needs write access, so it uses a
  separate, short-lived seed token that is **never stored as a repository
  secret**: the owner exports it in their own shell (from the password
  manager) only for the seed run and revokes it afterwards.
- **Synthetic data only.** Every seeded title contains `kei-sandbox`; nothing
  real is ever copied into a sandbox.

## Secret naming

Drift resolves credentials as `KEI_SANDBOX_<CONNECTOR>_<FIELD>`: `CONNECTOR`
is the manifest connector id and `FIELD` the connection's setup field name,
both upper-cased (`tools/drift/cmd/drift/run.go`, `pickCredential`). Seeded
resource identifiers use the same prefix. All of them are stored as
repository **secrets**, including identifiers that are not sensitive, so the
workflow has one mechanism and every value is masked in logs.

Seed-only tokens use the `KEI_SEED_` prefix, outside the `KEI_SANDBOX_`
namespace, so drift can never pick one up.

| Variable | Kind | Stored as repo secret |
| --- | --- | --- |
| `KEI_SANDBOX_<CONNECTOR>_<FIELD>` | drift credential (read-only) | yes |
| `KEI_SANDBOX_<CONNECTOR>_<RESOURCE>` | seeded resource identifier | yes |
| `KEI_SEED_<CONNECTOR>_<FIELD>` | seed credential (write) | **no**, owner shell only |

## Status

| Connector | Account | Status |
| --- | --- | --- |
| github | GitHub Free personal account or free org | ready: seed tool built, needs owner provisioning |
| linear | Linear Free workspace | ready: seed tool built, needs owner provisioning |
| notion | Notion Free workspace | needs owner; seed tool not built |
| hubspot | HubSpot developer test account | needs owner; seed tool not built |
| atlassian | Atlassian Cloud Free site (Jira + Confluence) | needs owner; seed tool not built |
| sentry | Sentry Developer (free) plan | needs owner; seed tool not built |
| airtable | Airtable Free workspace | needs owner; seed tool not built |
| power_bi | Microsoft 365 developer tenant or Fabric trial | needs owner and design (see below) |
| omni | Omni trial or partner instance | needs owner and vendor access |
| snowflake | Snowflake trial account | needs owner and design (see below) |

## Seed tools

`testenv/sandboxes` is its own Go module (stdlib only, like `tools/drift`),
with one command per connector. Each tool:

- creates the deterministic synthetic dataset **only when missing**: titles,
  names and paths are the idempotency keys, so re-runs never duplicate;
- has `--dry-run`, which reads the sandbox and prints the plan
  (`would create ...`) without writing;
- refuses to run unless the target's name contains `sandbox` (the GitHub
  repository name, the Linear team name), so it cannot spam a real project;
- prints the resource identifiers to store as secrets as `KEY=value` lines,
  and redacts its own token from every line.

Unit tests run against in-memory fake HTTP servers; no test touches the
network:

```sh
go -C testenv/sandboxes test -count=1 -race ./...
```

## github

**Account.** A GitHub Free account (or a free organization) on the test
persona, with one **public or private repository whose name contains
`sandbox`** (for example `kei-sandbox`), created **with a README** so the
default branch has a commit. Actions must be enabled on it.

**Drift token** (`KEI_SANDBOX_GITHUB_TOKEN`, the `pat` connection's `token`
field): fine-grained personal access token, resource owner = the test persona,
**Only select repositories** = the sandbox repository, repository permissions
all **Read-only**:

| Permission | Access | Used by |
| --- | --- | --- |
| Metadata | Read-only (mandatory) | all |
| Issues | Read-only | `github.issues.list`, `github.issues.get` |
| Pull requests | Read-only | `github.pulls.list`, `github.pulls.get`, `github.pulls.reviews.list` |
| Contents | Read-only | `github.git.refs.get` |
| Actions | Read-only | `github.actions.runs.list` |

**Seed token** (`KEI_SEED_GITHUB_TOKEN`, never stored): fine-grained token on
the same single repository with Metadata read, Issues, Pull requests and
Contents **read and write**, plus Workflows **read and write** to commit the
workflow file (or run the seed with `--skip-workflow`). Shortest expiry;
revoke after seeding.

**Secrets.**

| Secret | Value |
| --- | --- |
| `KEI_SANDBOX_GITHUB_TOKEN` | drift token (read-only) |
| `KEI_SANDBOX_GITHUB_OWNER` | sandbox repository owner login |
| `KEI_SANDBOX_GITHUB_REPO` | sandbox repository name |
| `KEI_SANDBOX_GITHUB_ISSUE_NUMBER` | number of the issue with null fields (printed by the seed) |
| `KEI_SANDBOX_GITHUB_PULL_NUMBER` | number of the seed pull request (printed by the seed) |
| `KEI_SANDBOX_GITHUB_REF` | `heads/kei-sandbox/seed-pr` (fixed; printed by the seed) |

**Dataset** (`testenv/sandboxes/github/seed.go`):

- label `kei-sandbox-seed`;
- issues `[kei-sandbox] issue with labels`, `[kei-sandbox] issue with null
  fields` (no body, labels, assignees or milestone), `[kei-sandbox] unicode
  issue — ...` and `[kei-sandbox] closed issue` (closed after creation);
- workflow `.github/workflows/kei-sandbox.yaml` on the default branch, which
  runs on every push, so the seed's own commits produce workflow runs;
- branch `kei-sandbox/seed-pr` with two commits (`sandbox/seed-one.md`,
  `sandbox/seed-two.md`) and the pull request `[kei-sandbox] seed pull
  request` from it into the default branch. Never merge it.

**Seed command.**

```sh
export KEI_SEED_GITHUB_TOKEN=...   # from the password manager, this shell only
go -C testenv/sandboxes run ./github --owner <login> --repo <sandbox-repo> --dry-run
go -C testenv/sandboxes run ./github --owner <login> --repo <sandbox-repo>
unset KEI_SEED_GITHUB_TOKEN
```

## linear

**Account.** A Linear Free workspace on the test persona with one **team whose
name contains `sandbox`** (for example name `Kei Sandbox`, key `KSB`).

**Drift key** (`KEI_SANDBOX_LINEAR_API_KEY`, the `api_key` connection's
`api_key` field; sent as the bare `Authorization` header, no `Bearer`):
personal API key with permission **Read** only, team access restricted to the
sandbox team.

**Seed key** (`KEI_SEED_LINEAR_API_KEY`, never stored): personal API key with
**Write** permission (labels, issues and comments), restricted to the sandbox
team. Revoke after seeding.

**Secrets.**

| Secret | Value |
| --- | --- |
| `KEI_SANDBOX_LINEAR_API_KEY` | drift key (read-only) |
| `KEI_SANDBOX_LINEAR_TEAM_KEY` | sandbox team key |
| `KEI_SANDBOX_LINEAR_ISSUE_ID` | identifier (`<TEAMKEY>-<n>`) of `[kei-sandbox] issue with label and comments` (printed by the seed) |

Drift's `linear.issues.search` term is the literal `kei-sandbox`: every
seeded title contains it.

**Dataset** (`testenv/sandboxes/linear/seed.go`): label `kei-sandbox-seed` in
the team; issues `[kei-sandbox] issue with label and comments` (label,
priority 2, two comments), `[kei-sandbox] issue with null fields` (no
description, labels, priority, assignee or comments) and `[kei-sandbox]
unicode issue — ...`. Missing comments are re-added; existing ones are left
alone.

**Seed command.**

```sh
export KEI_SEED_LINEAR_API_KEY=...   # from the password manager, this shell only
go -C testenv/sandboxes run ./linear --team-key <KEY> --dry-run
go -C testenv/sandboxes run ./linear --team-key <KEY>
unset KEI_SEED_LINEAR_API_KEY
```

## Owner checklists (not provisioned yet)

These connectors have no seed tool yet; drift skips them until their secrets
exist. The secret names are fixed now so the drift job and future seed tools
agree on them. Seed data is created by hand, synthetic only, every title
containing `kei-sandbox`.

### notion

- **Account:** Notion Free workspace on the test persona.
- **Create:** a page `kei-sandbox` holding a database `kei-sandbox tasks`
  with three rows (one with every property empty); an **internal
  integration** with capability **Read content** only (no update, insert or
  user information); share only the `kei-sandbox` page with it.
- **Secrets:** `KEI_SANDBOX_NOTION_TOKEN` (integration secret, the
  `integration_token` connection's `token`), `KEI_SANDBOX_NOTION_DATABASE_ID`,
  `KEI_SANDBOX_NOTION_PAGE_ID`.

### hubspot

- **Account:** HubSpot developer account with a **developer test account**.
- **Create:** a few synthetic contacts, companies and deals named
  `kei-sandbox ...`; a **private app** in the test account with read scopes
  only for the objects the connector reads (for example
  `crm.objects.contacts.read`, `crm.objects.companies.read`,
  `crm.objects.deals.read`).
- **Secrets:** `KEI_SANDBOX_HUBSPOT_TOKEN` (private app token, the
  `private_app` connection's `token`).

### atlassian

- **Account:** Atlassian Cloud Free site with Jira and Confluence.
- **Create:** a Jira project (key for example `KSB`) with a few synthetic
  issues and comments, a Confluence space with two pages; a dedicated test
  user with **browse/view only** permission on that project and space, and an
  API token for that user (a scoped token with read scopes only where
  available).
- **Secrets:** `KEI_SANDBOX_ATLASSIAN_SITE_URL`, `KEI_SANDBOX_ATLASSIAN_EMAIL`,
  `KEI_SANDBOX_ATLASSIAN_TOKEN` (the `api_token` connection's fields),
  `KEI_SANDBOX_ATLASSIAN_PROJECT_KEY`, `KEI_SANDBOX_ATLASSIAN_SPACE_KEY`.

### sentry

- **Account:** Sentry Developer (free) plan organization on the test persona.
- **Create:** one project; send a few synthetic events to it (for example
  with `sentry-cli send-event`; the DSN is not stored); an auth token (or
  internal integration) with scopes `org:read`, `project:read`, `event:read`
  only.
- **Secrets:** `KEI_SANDBOX_SENTRY_TOKEN`,
  `KEI_SANDBOX_SENTRY_ORGANIZATION_SLUG` (the `auth_token` connection's
  fields), `KEI_SANDBOX_SENTRY_PROJECT_SLUG`.

### airtable

- **Account:** Airtable Free workspace.
- **Create:** a base `kei-sandbox` with one table and a handful of synthetic
  records (one with empty fields); a personal access token with scopes
  `data.records:read` and `schema.bases:read`, access limited to that base.
- **Secrets:** `KEI_SANDBOX_AIRTABLE_TOKEN` (the `pat` connection's `token`),
  `KEI_SANDBOX_AIRTABLE_BASE_ID`, `KEI_SANDBOX_AIRTABLE_TABLE_ID`.

### power_bi

- **Account:** a Microsoft 365 developer tenant or Fabric trial on the test
  persona.
- **Create:** a workspace with one synthetic dataset and report; an Entra app
  registration (service principal) added to the workspace as **Viewer**.
- **Secrets (planned):** `KEI_SANDBOX_POWER_BI_TENANT_ID`,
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
- **Secrets:** `KEI_SANDBOX_OMNI_BASE_URL`, `KEI_SANDBOX_OMNI_API_KEY` (the
  `api_key` connection's fields). Drift treats `*_BASE_URL` values as
  non-secret (they are not redacted).

### snowflake

- **Account:** a Snowflake trial account (time-limited: re-provision when it
  expires).
- **Create:** a database with the synthetic `accounts` / `issues` shape from
  `testenv/seed/`; a user with **key-pair** authentication and a role granted
  only `USAGE` on the warehouse, database and schema and `SELECT` on its
  tables.
- **Secrets (planned):** `KEI_SANDBOX_SNOWFLAKE_ACCOUNT`,
  `KEI_SANDBOX_SNOWFLAKE_USER`, `KEI_SANDBOX_SNOWFLAKE_ROLE`,
  `KEI_SANDBOX_SNOWFLAKE_WAREHOUSE`, `KEI_SANDBOX_SNOWFLAKE_DATABASE`,
  `KEI_SANDBOX_SNOWFLAKE_PRIVATE_KEY_PEM`.
- **Design gap:** Snowflake is the manifest connector `database`, connection
  `snowflake_key_pair`; the generic rule would give `KEI_SANDBOX_DATABASE_*`,
  so drift needs an explicit mapping to these names.
