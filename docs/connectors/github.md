# github connector

## Connections

Source: [`connector.proto`](../../proto/kei/connectors/github/v1/connector.proto).

| Name | Kind | Auth method | Account model | Setup fields |
| --- | --- | --- | --- | --- |
| `user_oauth` | `CONNECTION_KIND_HTTP_BEARER` | `sso_reuse` | `ACCOUNT_MODEL_PER_USER` | — |
| `pat` | `CONNECTION_KIND_HTTP_BEARER` | `secret_ref` | `ACCOUNT_MODEL_SHARED` | `token` (string, secret) |

## Operations

| Id | Method | Path or GraphQL | Class | Destructive | Connections | Resource template |
| --- | --- | --- | --- | --- | --- | --- |
| `github.actions.runs.list` | `GET` | `/repos/{owner}/{repository}/actions/runs` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.actions.workflows.runs.list` | `GET` | `/repos/{owner}/{repository}/actions/workflows/{workflow_id}/runs` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.contents.put` | `PUT` | `/repos/{owner}/{repository}/contents/{path}` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.blobs.create` | `POST` | `/repos/{owner}/{repository}/git/blobs` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.blobs.get` | `GET` | `/repos/{owner}/{repository}/git/blobs/{blob_sha}` | `read` | false | `user_oauth` | `repos/{owner}/{repository}` |
| `github.git.commits.create` | `POST` | `/repos/{owner}/{repository}/git/commits` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.refs.create` | `POST` | `/repos/{owner}/{repository}/git/refs` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.refs.get` | `GET` | `/repos/{owner}/{repository}/git/ref/{ref}` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.refs.update` | `PATCH` | `/repos/{owner}/{repository}/git/refs/{ref}` | `write` | true | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.trees.create` | `POST` | `/repos/{owner}/{repository}/git/trees` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.git.trees.get` | `GET` | `/repos/{owner}/{repository}/git/trees/{tree_sha}` | `read` | false | `user_oauth` | `repos/{owner}/{repository}` |
| `github.issues.comments.create` | `POST` | `/repos/{owner}/{repository}/issues/{issue_number}/comments` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.issues.create` | `POST` | `/repos/{owner}/{repository}/issues` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.issues.get` | `GET` | `/repos/{owner}/{repository}/issues/{issue_number}` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.issues.list` | `GET` | `/repos/{owner}/{repository}/issues` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.pulls.create` | `POST` | `/repos/{owner}/{repository}/pulls` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.pulls.get` | `GET` | `/repos/{owner}/{repository}/pulls/{pull_number}` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.pulls.list` | `GET` | `/repos/{owner}/{repository}/pulls` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.pulls.reviews.create` | `POST` | `/repos/{owner}/{repository}/pulls/{pull_number}/reviews` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.pulls.reviews.list` | `GET` | `/repos/{owner}/{repository}/pulls/{pull_number}/reviews` | `read` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |
| `github.pulls.update` | `PATCH` | `/repos/{owner}/{repository}/pulls/{pull_number}` | `write` | false | `user_oauth`, `pat` | `repos/{owner}/{repository}` |

## Git object read limits

`github.git.trees.get` reads one non-recursive tree object. It does not send
GitHub's `recursive` query parameter: GitHub enables recursion when that
parameter is present, including when its value is `false`. The response keeps
GitHub's presence-aware `truncated` flag; `true` means that response is
incomplete, while a missing field is unknown and must not be treated as
`false`. The operation does not assert that a tree walk or source snapshot is
complete.

`github.git.blobs.get` calls GitHub's Git database [Get a blob endpoint](https://docs.github.com/en/rest/git/blobs#get-a-blob)
using its default JSON representation, where `content` is always base64
encoded. GitHub documents this endpoint for blobs up to 100 MB; the separate
Contents API's encoding behavior does not apply here. Blob `sha` and `size`,
tree `sha`, tree-entry `sha`, and the tree response's `truncated` flag preserve
field presence; missing provider fields remain unknown rather than becoming
valid zero/false values. The generated HTTP runtime rejects response bodies
larger than 32 MiB. Large JSON
base64 responses can therefore fail at a lower raw-content size. The operation
is not streaming and does not provide aggregate source-size or snapshot bounds.
Both operations accept only the `user_oauth` per-user connection; neither
accepts the shared `pat` connection.
