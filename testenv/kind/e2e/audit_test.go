// Copyright 2026 Haikei Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadAuditFindsRowsAndLeaks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	lines := `{"tool_name":"pg_query","decision":"allow","invoking_subject":"user:u-member","credential_kind":"secret_store"}
{"event":{"tool_name":"pg_admin","decision":"deny","invoking_subject":"user:u-member","policy_reason":"no matching policy"}}
not json
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := ReadAudit(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.Rows) != 2 {
		t.Fatalf("rows = %d, want 2 (one top-level, one nested)", len(log.Rows))
	}
	if !log.Has("pg_query", "allow", "user:u-member") || !log.Has("pg_admin", "deny", "user:u-member") {
		t.Fatalf("rows = %+v", log.Rows)
	}
	if log.Has("pg_query", "deny", "user:u-member") {
		t.Fatal("Has matched the wrong decision")
	}
	if got := log.Rows[0].CredentialKind; got != "secret_store" {
		t.Fatalf("credential_kind = %q", got)
	}
	if n := log.Count("pg_admin", "deny", "user:u-member", "no matching"); n != 1 {
		t.Fatalf("Count(pg_admin deny, reason) = %d, want 1", n)
	}
	if n := log.Count("pg_admin", "deny", "user:u-member", "other reason"); n != 0 {
		t.Fatalf("Count with a non-matching reason = %d, want 0", n)
	}
	if got := ConnectorTarget("c-1", "query.run"); got != "connector:c-1/query.run" {
		t.Fatalf("ConnectorTarget = %q", got)
	}
	if !log.Contains("pg_admin") || log.Contains("testenv-password-canary") {
		t.Fatal("Contains does not search the raw spool")
	}
}

func TestReadAuditMissingFileIsEmpty(t *testing.T) {
	log, err := ReadAudit(filepath.Join(t.TempDir(), "absent.jsonl"))
	if err != nil || len(log.Rows) != 0 {
		t.Fatalf("ReadAudit(absent) = %+v, %v", log, err)
	}
}
