# Notion connector

## Connections

Source: [`connector.proto`](../../proto/kei/connectors/notion/v1/connector.proto).

| Name | Kind | Auth method | Account model | Setup fields | Fixed headers |
| --- | --- | --- | --- | --- | --- |
| `user_oauth` | `CONNECTION_KIND_HTTP_BEARER` | `oauth` | `ACCOUNT_MODEL_PER_USER` | — | `Notion-Version: 2022-06-28` |
| `integration_token` | `CONNECTION_KIND_HTTP_BEARER` | `secret_ref` | `ACCOUNT_MODEL_SHARED` | `token` (string, secret) | `Notion-Version: 2022-06-28` |

`integration_token` is a Notion internal integration secret. Share each page
or database the agent may read with the integration in Notion: the API
returns only what the integration was shared with.

### API version

Notion refuses a request without a `Notion-Version` header (`400
missing_version`). Both connections pin it as a fixed header
(`Connection.fixed_headers`), so the generated connection sends it on every
request in every language. A fixed header is never a credential, and the
generated connection refuses one that names `Authorization` or another
reserved header.

## Operations

| Id | Method | Path or GraphQL | Class | Destructive | Connections | Resource template |
| --- | --- | --- | --- | --- | --- | --- |
| `notion.databases.query` | `POST` | `/v1/databases/{database_id}/query` | `read` | false | `user_oauth`, `integration_token` | `databases/{database_id}` |
| `notion.pages.get` | `GET` | `/v1/pages/{page_id}` | `read` | false | `user_oauth`, `integration_token` | `pages/{page_id}` |
| `notion.search` | `POST` | `/v1/search` | `read` | false | `user_oauth`, `integration_token` | `search` |
| `notion.pages.create` | `POST` | `/v1/pages` | `write` | false | `user_oauth`, `integration_token` | `pages` |
| `notion.pages.update` | `PATCH` | `/v1/pages/{page_id}` | `write` | false | `user_oauth`, `integration_token` | `pages/{page_id}` |

## Follow-ups

- **API version 2025-09-03.** Notion's 2025-09-03 API splits databases into
  data sources: a database query becomes a data source query
  (`POST /v1/data_sources/{data_source_id}/query`), and search returns data
  sources instead of databases. Moving the pin is a contract change of its
  own: new operations and resource templates, with `notion.databases.query`
  deprecated through `replaced_by`, not an edit of the header value.
- **OAuth.** The contract declares `user_oauth`, but a Notion OAuth
  connection needs a public Notion integration and an OAuth broker for it.
  Until both exist, platforms offer only `integration_token`.
