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

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const notionTestManifest = `{
  "schema": "kei.connector-manifest/v1",
  "contracts_version": "v0.21.1",
  "connectors": [
    {
      "id": "notion",
      "base_url": "https://api.notion.com",
      "connections": [
        {"name": "user_oauth", "kind": "http_bearer", "auth_method": "oauth", "account_model": "per_user", "scopes": [], "setup_fields": []},
        {"name": "integration_token", "kind": "http_bearer", "auth_method": "secret_ref", "account_model": "shared", "scopes": [],
         "setup_fields": [{"name": "token", "type": "string", "pattern": "^\\S+$", "secret": true}]}
      ],
      "capabilities": [{"id": "notion.pages.get", "class": "read"}]
    }
  ]
}`

// A page with exactly the modelled fields, so the strict check passes.
const notionPageBody = `{
  "id": "5f8b7e4a-0000-4000-8000-000000000001",
  "created_time": "2026-01-15T09:30:00.000Z",
  "last_edited_time": "2026-02-01T12:00:00.000Z",
  "archived": false,
  "url": "https://example.invalid/synthetic-page-1",
  "public_url": null
}`

// TestNotionAdapterUsesContractConnection: the notion adapter runs through
// the generated ops on the contract connection the credential belongs to,
// so its fixed headers (Notion-Version) go out with the integration token.
func TestNotionAdapterUsesContractConnection(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(notionTestManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	requestsDir := filepath.Join(dir, "drift")
	if err := os.MkdirAll(requestsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	reqs := `{"requests": [{"op": "notion.pages.get", "args": {"page_id": "${KEI_SANDBOX_NOTION_PAGE_ID}"}}]}`
	if err := os.WriteFile(filepath.Join(requestsDir, "notion.json"), []byte(reqs), 0o600); err != nil {
		t.Fatal(err)
	}

	var got http.Header
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, gotPath = r.Header.Clone(), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(notionPageBody))
	}))
	t.Cleanup(srv.Close)

	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: manifestPath,
		RequestsDir:  requestsDir,
		Env: map[string]string{
			"KEI_SANDBOX_NOTION_TOKEN":   testToken,
			"KEI_SANDBOX_NOTION_PAGE_ID": "5f8b7e4a-0000-4000-8000-000000000001",
		},
		BaseURLs: map[string]string{"notion": srv.URL},
		Out:      &out,
	})
	if code != 0 || !strings.Contains(out.String(), "PASS notion.pages.get") {
		t.Fatalf("exit = %d, want 0 with a PASS line; output:\n%s", code, out.String())
	}
	if v := got.Get("Notion-Version"); v != "2022-06-28" {
		t.Errorf("Notion-Version = %q, want 2022-06-28", v)
	}
	if a := got.Get("Authorization"); a != "Bearer "+testToken {
		t.Errorf("Authorization does not carry the integration token")
	}
	if gotPath != "/v1/pages/5f8b7e4a-0000-4000-8000-000000000001" {
		t.Errorf("path = %q", gotPath)
	}
	if strings.Contains(out.String(), testToken) {
		t.Errorf("output leaks the token")
	}
}
