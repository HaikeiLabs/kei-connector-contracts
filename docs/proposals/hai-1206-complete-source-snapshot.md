# HAI-1206 candidate: requester-governed complete source snapshot

**Status: proposal only.** This document does not add a released operation, protobuf message, capability ID, generated binding, or runtime behavior. It records the smallest contract gap found on `kei-connector-contracts origin/main` at `2d1c775` and a fake conformance seam for review.

## Finding

The current `github.repos.contents.get` reads one path and returns that one file. `github.repos.contents.list` reads one directory and models the provider response as a bare array with no continuation or completeness marker. Both accept `ref`, but neither returns a repository-wide snapshot or an independently checked resolved commit. Their current contract cannot prove that a worker got every source member at one exact commit. `github.pulls.create` already exists; source acquisition is the missing provider operation, not a missing PR-create operation.

The installed `haikeilabs-connector-contracts` SDK is pinned to **0.22.0** by the fresh harness `origin/main` lockfile. The GitHub contract in that package includes `github.repos.contents.get`, `github.repos.contents.list`, and `github.pulls.create`. Do not claim these operations are absent; the gap is complete-source semantics.

## Smallest candidate boundary

Add exactly one read-only operation to the GitHub connector only after the open decisions below are resolved. The operation must produce a complete, bounded source snapshot for one exact repository and immutable full commit SHA, or fail. It must not return a partial result that callers can mistake for source.

Candidate behavioral contract (names here are illustrative and **not API names**):

- Request identifies owner, repository, and a full commit SHA. No branch or tag input. Authorization resource remains the exact `repos/{owner}/{repository}` resource and the operation is separately policy-addressable.
- The operation is eligible only on the initiating user's linked `user_oauth`/`per_user` connection, with the initiating authenticated session. No shared `pat`, provider-wide credential fallback, cached credential, or other user's connection.
- A successful response identifies the same canonical repository and resolved full commit SHA; includes a cryptographic digest over the exact snapshot bytes or canonical tree representation; and has an explicit `complete=true` assertion backed by provider and client checks. Missing/unknown completeness, changed revision, wrong repository, or any truncation is an error, never a usable response.
- The result is bounded at each stage: response transfer, archive/member count, individual member, and total expanded bytes. Enforce transfer bounds while reading and expanded bounds while decoding—not after materializing unbounded data. Failure at any bound discards the whole result.
- Reject unsafe member paths (absolute paths, traversal, ambiguous normalization), symlinks, submodules, and unsupported entry types before worker handoff. Do not follow archive or API redirects to an unapproved host; never forward authorization to a redirect target. The chosen transport must avoid handing the worker a credential-bearing URL.
- Handoff carries repository, resolved commit, digest, and the independently verified complete snapshot. Worker and later base-revision checks must use that same commit. This operation is read-only and does not replace the independently governed `github.pulls.create` operation.

## Acquisition alternatives considered

| Candidate | Authorization / revision | Completeness and resource bounds | Assessment |
| --- | --- | --- | --- |
| Git fetch | Would need a new Git transport contract, exact repo host/ref pinning, and an authenticated per-user credential channel. | Git protocol pack size and object closure need strict limits; submodules are separate repositories and must not be followed. | Not expressible by current HTTP operation contracts or `OperationRunner`; not a safe shortcut. |
| Contents get/list | Existing operations are authorized individually for the repo and can take a `ref`. | Get is one file; list is one directory, with no completeness signal. A recursive caller must perform its own walk and still lacks a whole-snapshot provenance/bounds contract. | Existing operations are insufficient. Do not infer completeness from an empty page or successful call. |
| Archive/tarball | A pinned full SHA can identify an immutable revision. | Provider archive endpoints may redirect to a different host; current generated JSON operations do not define bounded binary streaming, redirect policy, archive verification, or extraction semantics. | Plausible candidate only if the connector owns safe bounded fetch and does not leak credentials across redirects. |
| Git tree/blob walk | Tree object IDs can anchor traversal and blobs can be individually fetched. | Current contract has tree creation but no blob-read operation; recursive tree responses may be truncated, and a multi-call walk needs explicit aggregate count/byte bounds and all-or-nothing provenance. | Potentially safer than archive redirects, but not currently complete or minimal without new operations and an aggregate snapshot contract. |

No provider call was made. No source or credential was fetched.

## Open decisions (must be resolved before protobuf/API design)

1. **Transport:** archive download handled entirely inside the connector, or a tree/blob walk handled entirely inside the connector? Reject any design that gives a worker an external temporary URL or credential.
2. **Canonical digest:** hash of exact compressed archive bytes, canonical ordered path/mode/content records, or both? Define canonicalization and digest algorithm/version; do not infer identity from an archive URL or ETag.
3. **Limits:** maximum wire bytes, expanded bytes, files, per-file bytes, and time budget. Owners must set values from actual worker limits and available headroom; this proposal deliberately sets no operational numbers.
4. **Entry policy:** whether executable regular files are allowed; symlinks and gitlinks/submodules are rejected by default. Define any future exception explicitly.
5. **Redirect/provider-host policy:** which hosts, if any, are permitted for an internal connector fetch; whether redirects are disabled or validated at every hop. Authorization must not cross origins.
6. **Connection selection:** confirm the operation contract and runtime credential-release path can require `user_oauth` with `account_model=per_user` and the authenticated requester's session, and fail closed if absent. Do not create a shared connection alternative.
7. **Failure contract:** stable error categories for revision mismatch, truncation, bounds, unsafe entry, redirect, missing requester connection, denied operation, and provider unavailability; confirm no partially accumulated bytes escape on failure.
8. **Worker boundary:** decide how snapshot bytes travel to the isolated worker and how digest/revision are verified there. Worker-session delegation is separately blocked by ADR-056; requester metadata alone is not proof of a delegated session.

## Fake conformance tests

`test_hai_1206_source_snapshot_contract.py` is deliberately a transport-neutral fake test, not a generated SDK test and not evidence of provider behavior. It locks the all-or-nothing semantics that a future provider adapter and generated contract must satisfy. Its small numeric limits are test parameters only, not proposed production limits.

Required follow-up when an operation is approved: replace this model-only check with generated-operation fixtures/replay tests and a fake transport at the connector boundary. Cover requester and connector mismatch, explicit denial/unavailable credential before transport, wrong revision, provider truncation/pagination, digest mismatch, transfer and expanded-byte limits, malformed or escaping paths, symlink/gitlink entries, cross-origin redirects, and success with one exact commit. Keep the harness integration unwired until then.
