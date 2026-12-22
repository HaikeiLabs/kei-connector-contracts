"""Model-only fake conformance checks for the HAI-1206 source contract proposal.

These tests define candidate semantics only. They do not implement or name a
released connector operation and make no provider or network calls.
"""

from __future__ import annotations

import hashlib
import re
import unittest
from dataclasses import dataclass


@dataclass(frozen=True)
class Entry:
    path: str
    kind: str
    mode: str
    content: bytes


@dataclass(frozen=True)
class Snapshot:
    repository: str
    requested_commit: str
    resolved_commit: str
    complete: bool
    entries: tuple[Entry, ...]
    digest: str
    transferred_bytes: int
    redirect_target: str | None = None


@dataclass(frozen=True)
class FakeRequest:
    repository: str
    commit: str
    requester: str
    connection_account_model: str
    connection_owner: str
    authorized: bool
    credential_available: bool


class ContractViolation(ValueError):
    pass


class FakeProviderBoundary:
    """A tiny bounded verifier used to exercise candidate all-or-nothing rules."""

    def __init__(self, *, max_transfer: int, max_expanded: int, max_members: int):
        self.max_transfer = max_transfer
        self.max_expanded = max_expanded
        self.max_members = max_members
        self.transport_calls = 0

    def fetch(self, request: FakeRequest, response: Snapshot) -> Snapshot:
        if not request.authorized:
            raise ContractViolation("denied")
        if not request.credential_available:
            raise ContractViolation("credential_unavailable")
        if request.connection_account_model != "per_user":
            raise ContractViolation("wrong_connection_model")
        if request.connection_owner != request.requester:
            raise ContractViolation("wrong_requester_connection")
        if request.repository != response.repository:
            raise ContractViolation("repository_mismatch")
        if not re.fullmatch(r"[0-9a-f]{40}", request.commit):
            raise ContractViolation("invalid_commit")

        self.transport_calls += 1
        if response.redirect_target is not None:
            raise ContractViolation("redirect_not_allowed")
        if response.requested_commit != request.commit:
            raise ContractViolation("requested_revision_mismatch")
        if not response.complete:
            raise ContractViolation("incomplete")
        if response.resolved_commit != request.commit:
            raise ContractViolation("revision_mismatch")
        if response.transferred_bytes > self.max_transfer:
            raise ContractViolation("transfer_limit")
        if len(response.entries) > self.max_members:
            raise ContractViolation("member_limit")

        expanded = 0
        canonical = bytearray()
        for entry in response.entries:
            path = entry.path
            parts = path.split("/")
            if (
                not path
                or path.startswith("/")
                or "\\" in path
                or any(part in {"", ".", ".."} for part in parts)
            ):
                raise ContractViolation("unsafe_path")
            if entry.kind != "file" or entry.mode not in {"100644", "100755"}:
                raise ContractViolation("unsupported_entry")
            expanded += len(entry.content)
            if expanded > self.max_expanded:
                raise ContractViolation("expanded_limit")
            canonical.extend(path.encode("utf-8"))
            canonical.extend(b"\0" + entry.mode.encode("ascii") + b"\0")
            canonical.extend(entry.content)
            canonical.extend(b"\0")

        expected = hashlib.sha256(canonical).hexdigest()
        if response.digest != expected:
            raise ContractViolation("digest_mismatch")
        return response


def _snapshot(**changes: object) -> Snapshot:
    entries = (Entry("src/main.py", "file", "100644", b"print('safe')\n"),)
    canonical = b"src/main.py\0" + b"100644\0" + entries[0].content + b"\0"
    values: dict[str, object] = {
        "repository": "HaikeiLabs/kei-console",
        "requested_commit": "a" * 40,
        "resolved_commit": "a" * 40,
        "complete": True,
        "entries": entries,
        "digest": hashlib.sha256(canonical).hexdigest(),
        "transferred_bytes": len(entries[0].content),
    }
    values.update(changes)
    return Snapshot(**values)  # type: ignore[arg-type]


def _request(**changes: object) -> FakeRequest:
    values: dict[str, object] = {
        "repository": "HaikeiLabs/kei-console",
        "commit": "a" * 40,
        "requester": "person-1",
        "connection_account_model": "per_user",
        "connection_owner": "person-1",
        "authorized": True,
        "credential_available": True,
    }
    values.update(changes)
    return FakeRequest(**values)  # type: ignore[arg-type]


class SourceSnapshotContractTests(unittest.TestCase):
    def setUp(self) -> None:
        self.boundary = FakeProviderBoundary(
            max_transfer=64, max_expanded=64, max_members=2
        )

    def test_accepts_complete_snapshot_at_the_exact_requester_commit(self) -> None:
        result = self.boundary.fetch(_request(), _snapshot())
        self.assertEqual(result.resolved_commit, "a" * 40)
        self.assertEqual(self.boundary.transport_calls, 1)

    def test_denial_and_missing_credential_stop_before_transport(self) -> None:
        for request, category in (
            (_request(authorized=False), "denied"),
            (_request(credential_available=False), "credential_unavailable"),
        ):
            with self.subTest(category=category), self.assertRaisesRegex(
                ContractViolation, category
            ):
                self.boundary.fetch(request, _snapshot())
        self.assertEqual(self.boundary.transport_calls, 0)

    def test_rejects_shared_or_other_requester_connection(self) -> None:
        for request, category in (
            (_request(connection_account_model="shared"), "wrong_connection_model"),
            (_request(connection_owner="person-2"), "wrong_requester_connection"),
        ):
            with self.subTest(category=category), self.assertRaisesRegex(
                ContractViolation, category
            ):
                self.boundary.fetch(request, _snapshot())
        self.assertEqual(self.boundary.transport_calls, 0)

    def test_rejects_wrong_repository_revision_and_incomplete_result(self) -> None:
        cases = (
            (_request(), _snapshot(repository="HaikeiLabs/other"), "repository_mismatch"),
            (_request(), _snapshot(resolved_commit="b" * 40), "revision_mismatch"),
            (_request(), _snapshot(requested_commit="b" * 40), "requested_revision_mismatch"),
            (_request(), _snapshot(complete=False), "incomplete"),
            (_request(), _snapshot(redirect_target="https://codeload.github.com/tmp"), "redirect_not_allowed"),
        )
        for request, response, category in cases:
            with self.subTest(category=category), self.assertRaisesRegex(
                ContractViolation, category
            ):
                self.boundary.fetch(request, response)

    def test_rejects_transfer_member_and_expanded_byte_overruns(self) -> None:
        cases = (
            (_snapshot(transferred_bytes=65), "transfer_limit"),
            (_snapshot(entries=(_snapshot().entries[0],) * 3), "member_limit"),
            (
                _snapshot(
                    entries=(Entry("large.bin", "file", "100644", b"x" * 65),)
                ),
                "expanded_limit",
            ),
        )
        for response, category in cases:
            with self.subTest(category=category), self.assertRaisesRegex(
                ContractViolation, category
            ):
                self.boundary.fetch(_request(), response)

    def test_rejects_path_escape_symlink_submodule_and_digest_mismatch(self) -> None:
        cases = (
            (_snapshot(entries=(Entry("../secret", "file", "100644", b"x"),)), "unsafe_path"),
            (_snapshot(entries=(Entry("/absolute", "file", "100644", b"x"),)), "unsafe_path"),
            (_snapshot(entries=(Entry("link", "symlink", "120000", b"target"),)), "unsupported_entry"),
            (_snapshot(entries=(Entry("module", "submodule", "160000", b"commit"),)), "unsupported_entry"),
            (_snapshot(digest="0" * 64), "digest_mismatch"),
        )
        for response, category in cases:
            with self.subTest(category=category), self.assertRaisesRegex(
                ContractViolation, category
            ):
                self.boundary.fetch(_request(), response)


if __name__ == "__main__":
    unittest.main()
