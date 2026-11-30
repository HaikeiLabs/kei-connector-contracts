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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// multiManifest carries one github and one linear connector, both with a
// shared secret connection, plus a read op each.
const multiManifest = `{
  "schema": "kei.connector-manifest/v1",
  "connectors": [
    {
      "id": "github",
      "base_url": "https://api.github.com",
      "connections": [
        {"name": "pat", "kind": "http_bearer", "setup_fields": [{"name": "token", "secret": true}]}
      ],
      "capabilities": [
        {"id": "github.pulls.list", "class": "read"},
        {"id": "github.issues.get", "class": "read"}
      ]
    },
    {
      "id": "linear",
      "base_url": "https://api.linear.app",
      "connections": [
        {"name": "api_key", "kind": "http_header", "setup_fields": [{"name": "api_key", "secret": true}]}
      ],
      "capabilities": [
        {"id": "linear.teams.get", "class": "read"},
        {"id": "linear.issues.search", "class": "read"}
      ]
    }
  ]
}`

type files map[string]string

// writeMulti writes multiManifest and the given request files.
func writeMulti(t *testing.T, reqs files) (manifestPath, requestsDir string) {
	t.Helper()
	dir := t.TempDir()
	manifestPath = filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(multiManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	requestsDir = filepath.Join(dir, "drift")
	if err := os.MkdirAll(requestsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range reqs {
		if err := os.WriteFile(filepath.Join(requestsDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return manifestPath, requestsDir
}

const githubPullsReq = `{"requests": [
  {"op": "github.pulls.list", "args": {"owner": "${KEI_SANDBOX_GITHUB_OWNER}", "repository": "${KEI_SANDBOX_GITHUB_REPO}", "per_page": 5}}
]}`

const linearTeamReq = `{"requests": [
  {"op": "linear.teams.get", "args": {"team_id": "${KEI_SANDBOX_LINEAR_TEAM_ID}"}}
]}`

// --- 2. honest status ------------------------------------------------------

func TestRequiredConnectorWithoutCredsIsAnError(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq, "linear.json": linearTeamReq})
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Env: map[string]string{}, Out: &out,
		Require: []string{"github"},
	})
	if code != 1 {
		t.Fatalf("exit = %d, want 1; output:\n%s", code, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "ERROR github: no sandbox credentials (required)") {
		t.Fatalf("missing required-credential error:\n%s", got)
	}
	// linear is not required: still a skip, not an error.
	if !strings.Contains(got, "SKIP linear: no sandbox credentials") {
		t.Fatalf("missing linear skip:\n%s", got)
	}
}

func TestRequiredConnectorMissingFromManifestIsAnError(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq})
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Env: map[string]string{}, Out: &out,
		Require: []string{"nosuch"},
	})
	if code != 1 || !strings.Contains(out.String(), "ERROR nosuch: required connector not in manifest") {
		t.Fatalf("exit = %d; output:\n%s", code, out.String())
	}
}

func TestSummaryLinePerConnector(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq, "linear.json": linearTeamReq})
	var out strings.Builder
	Run(t.Context(), Options{ManifestPath: mp, RequestsDir: rd, Env: map[string]string{}, Out: &out})
	got := out.String()
	for _, want := range []string{
		"drift[github]: 0 pass, 0 drift, 0 error, 1 skip (skipped: no sandbox credentials)",
		"drift[linear]: 0 pass, 0 drift, 0 error, 1 skip (skipped: no sandbox credentials)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestParseRequire(t *testing.T) {
	cases := []struct {
		flag, env string
		want      []string
	}{
		{"", "", nil},
		{"github, linear", "", []string{"github", "linear"}},
		{"", "linear,github,", []string{"linear", "github"}},
		{"github", "linear", []string{"github"}}, // the flag wins over the env
	}
	for _, c := range cases {
		if got := parseRequire(c.flag, c.env); !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseRequire(%q, %q) = %v, want %v", c.flag, c.env, got, c.want)
		}
	}
}

// --- 1. request args from sandbox env --------------------------------------

func TestExpandArgs(t *testing.T) {
	env := map[string]string{
		"KEI_SANDBOX_GITHUB_OWNER": `sbx-"org`,
		"KEI_SANDBOX_GITHUB_TOKEN": "tok",
	}
	secrets := map[string]bool{"KEI_SANDBOX_GITHUB_TOKEN": true}

	got, err := expandArgs(json.RawMessage(`{"owner": "${KEI_SANDBOX_GITHUB_OWNER}", "ref": "heads/${KEI_SANDBOX_GITHUB_OWNER}", "per_page": 5}`), env, secrets)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatalf("expanded args are not JSON: %s", got)
	}
	if m["owner"] != `sbx-"org` || m["ref"] != `heads/sbx-"org` || m["per_page"] != float64(5) {
		t.Fatalf("expanded = %s", got)
	}

	if _, err := expandArgs(json.RawMessage(`{"owner": "${KEI_SANDBOX_GITHUB_REPO}"}`), env, secrets); err == nil || !strings.Contains(err.Error(), "KEI_SANDBOX_GITHUB_REPO") {
		t.Fatalf("missing resource env: err = %v", err)
	}
	// A credential must never be expandable into a URL or body.
	if _, err := expandArgs(json.RawMessage(`{"owner": "${KEI_SANDBOX_GITHUB_TOKEN}"}`), env, secrets); err == nil {
		t.Fatal("secret placeholder expanded")
	}
	// Only KEI_SANDBOX_* names are placeholders.
	if _, err := expandArgs(json.RawMessage(`{"owner": "${HOME}"}`), map[string]string{"HOME": "/x"}, secrets); err == nil {
		t.Fatal("non-sandbox placeholder expanded")
	}
}

func TestMissingResourceEnvIsAnOpError(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq})
	srv := newFixtureServer(t, `[]`)
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &out, Only: "github",
		Env:      map[string]string{"KEI_SANDBOX_GITHUB_TOKEN": testToken, "KEI_SANDBOX_GITHUB_OWNER": "sbx"},
		BaseURLs: map[string]string{"github": srv.URL},
	})
	if code != 1 || !strings.Contains(out.String(), "ERROR github.pulls.list: missing sandbox resource env KEI_SANDBOX_GITHUB_REPO") {
		t.Fatalf("exit = %d; output:\n%s", code, out.String())
	}
}

// Resource values are not secrets: redacting them would mangle the report
// ("1 pass" -> "[redacted] pass" when an issue number is 1).
func TestResourceValuesAreNotRedacted(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq})
	srv := newFixtureServer(t, `[{"number": 7, "title": "Synthetic"}]`)
	var out strings.Builder
	Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &out, Only: "github",
		Env: map[string]string{
			"KEI_SANDBOX_GITHUB_TOKEN": testToken,
			"KEI_SANDBOX_GITHUB_OWNER": "1",
			"KEI_SANDBOX_GITHUB_REPO":  "pass",
		},
		BaseURLs: map[string]string{"github": srv.URL},
	})
	if got := out.String(); !strings.Contains(got, "drift[github]: 1 pass, 0 drift, 0 error, 0 skip") {
		t.Fatalf("resource values redacted or op failed:\n%s", got)
	}
}

// --- strict check mirrors the generated decode -----------------------------

// GitHub list endpoints answer a top-level array; the generated ops wrap it
// into the response's sole list field before unmarshalling. The strict check
// must do the same or every list op reports false drift.
func TestTopLevelArrayIsWrappedBeforeStrictCheck(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq})
	srv := newFixtureServer(t, `[{"id": 1, "number": 7, "title": "Synthetic", "state": "open", "draft": false}]`)
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &out, Only: "github",
		Env:      map[string]string{"KEI_SANDBOX_GITHUB_TOKEN": testToken, "KEI_SANDBOX_GITHUB_OWNER": "o", "KEI_SANDBOX_GITHUB_REPO": "r"},
		BaseURLs: map[string]string{"github": srv.URL},
	})
	if code != 0 || !strings.Contains(out.String(), "PASS github.pulls.list") {
		t.Fatalf("exit = %d; output:\n%s", code, out.String())
	}
}

// Linear answers a GraphQL envelope {"data": {...}}; the generated ops
// unwrap it. The strict check must check the unwrapped payload.
func TestGraphQLEnvelopeIsUnwrappedBeforeStrictCheck(t *testing.T) {
	mp, rd := writeMulti(t, files{"linear.json": linearTeamReq})
	srv := newFixtureServer(t, `{"data": {"team": {"id": "t-1", "key": "SBX", "name": "Synthetic team"}}}`)
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &out, Only: "linear",
		Env:      map[string]string{"KEI_SANDBOX_LINEAR_API_KEY": testToken, "KEI_SANDBOX_LINEAR_TEAM_ID": "t-1"},
		BaseURLs: map[string]string{"linear": srv.URL},
	})
	if code != 0 || !strings.Contains(out.String(), "PASS linear.teams.get") {
		t.Fatalf("exit = %d; output:\n%s", code, out.String())
	}
}

// --- 3. reporting -----------------------------------------------------------

func TestDriftReportNamesPathTypeAndExpected(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq})
	// title has the wrong type, extra_key is unknown: both findings, no
	// provider values in the report.
	srv := newFixtureServer(t, `[{"number": 7, "title": 12345, "extra_key": "synthetic-secretish-value"}]`)
	reportDir := filepath.Join(t.TempDir(), "report")
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &out, Only: "github", ReportDir: reportDir,
		Env:      map[string]string{"KEI_SANDBOX_GITHUB_TOKEN": testToken, "KEI_SANDBOX_GITHUB_OWNER": "o", "KEI_SANDBOX_GITHUB_REPO": "r"},
		BaseURLs: map[string]string{"github": srv.URL},
	})
	if code != 1 {
		t.Fatalf("exit = %d; output:\n%s", code, out.String())
	}
	raw, err := os.ReadFile(filepath.Join(reportDir, "github.pulls.list.md"))
	if err != nil {
		t.Fatalf("no per-op report: %v; output:\n%s", err, out.String())
	}
	rep := string(raw)
	for _, want := range []string{
		"<!-- kei-drift op=github.pulls.list -->",
		"| Field path | Provider value type | Expected |",
		"| `$.pulls[0].title` | number | string |",
		"| `$.pulls[0].extra_key` | string | not in contract (unknown field) |",
	} {
		if !strings.Contains(rep, want) {
			t.Errorf("report missing %q:\n%s", want, rep)
		}
	}
	for _, leak := range []string{"12345", "synthetic-secretish-value", testToken} {
		if strings.Contains(rep, leak) || strings.Contains(out.String(), leak) {
			t.Errorf("provider value %q leaked into report or output", leak)
		}
	}
}

func TestErrorAndRequiredGetReports(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq, "linear.json": linearTeamReq})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message": "Not Found"}`))
	}))
	t.Cleanup(srv.Close)
	reportDir := filepath.Join(t.TempDir(), "report")
	var out strings.Builder
	Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &out, ReportDir: reportDir,
		Require:  []string{"linear"},
		Env:      map[string]string{"KEI_SANDBOX_GITHUB_TOKEN": testToken, "KEI_SANDBOX_GITHUB_OWNER": "o", "KEI_SANDBOX_GITHUB_REPO": "r"},
		BaseURLs: map[string]string{"github": srv.URL},
	})
	op, err := os.ReadFile(filepath.Join(reportDir, "github.pulls.list.md"))
	if err != nil || !strings.Contains(string(op), "not_found") {
		t.Fatalf("error report: %v\n%s\noutput:\n%s", err, op, out.String())
	}
	sbx, err := os.ReadFile(filepath.Join(reportDir, "linear.sandbox.md"))
	if err != nil || !strings.Contains(string(sbx), "no sandbox credentials") {
		t.Fatalf("required report: %v\n%s", err, sbx)
	}
}

func TestNoReportWhenGreen(t *testing.T) {
	mp, rd := writeMulti(t, files{"github.json": githubPullsReq})
	srv := newFixtureServer(t, `[]`)
	reportDir := filepath.Join(t.TempDir(), "report")
	code := Run(t.Context(), Options{
		ManifestPath: mp, RequestsDir: rd, Out: &strings.Builder{}, Only: "github", ReportDir: reportDir,
		Env:      map[string]string{"KEI_SANDBOX_GITHUB_TOKEN": testToken, "KEI_SANDBOX_GITHUB_OWNER": "o", "KEI_SANDBOX_GITHUB_REPO": "r"},
		BaseURLs: map[string]string{"github": srv.URL},
	})
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if entries, _ := os.ReadDir(reportDir); len(entries) != 0 {
		t.Fatalf("report written on a green run: %v", entries)
	}
}
