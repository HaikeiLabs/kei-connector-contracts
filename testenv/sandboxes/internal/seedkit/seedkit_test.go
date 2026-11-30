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

package seedkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReportRedactsSecrets(t *testing.T) {
	var out strings.Builder
	r := NewReport(&out, false, "s3cr3t-value")
	r.Exists("issue", "title with s3cr3t-value inside")
	r.Resource("KEY", "s3cr3t-value")
	r.Summary("seed x")
	if strings.Contains(out.String(), "s3cr3t-value") {
		t.Fatalf("secret leaked into report:\n%s", out.String())
	}
}

func TestReportDryRunPlansInsteadOfCreating(t *testing.T) {
	var out strings.Builder
	r := NewReport(&out, true)
	if r.Create("issue", "x") {
		t.Fatal("Create returned true in dry-run: caller would write")
	}
	if !strings.Contains(out.String(), "would create issue x") {
		t.Fatalf("missing plan line:\n%s", out.String())
	}
	if r.Planned != 1 || r.Created != 0 {
		t.Fatalf("counts planned=%d created=%d", r.Planned, r.Created)
	}

	out.Reset()
	r = NewReport(&out, false)
	if !r.Create("issue", "x") {
		t.Fatal("Create returned false outside dry-run")
	}
	if !strings.Contains(out.String(), "create issue x") || r.Created != 1 {
		t.Fatalf("missing create line or count:\n%s", out.String())
	}
}

func TestClientReturns404WithoutErrorAndOtherFailuresAsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no auth", http.StatusUnauthorized)
			return
		}
		switch req.URL.Path {
		case "/missing":
			http.NotFound(w, req)
		case "/ok":
			w.Write([]byte(`{"n":7}`))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Header: http.Header{"Authorization": {"Bearer tok"}}}
	ctx := context.Background()

	status, err := c.Do(ctx, http.MethodGet, "/missing", nil, nil)
	if err != nil || status != http.StatusNotFound {
		t.Fatalf("404: status=%d err=%v", status, err)
	}
	var got struct{ N int }
	if _, err := c.Do(ctx, http.MethodGet, "/ok", nil, &got); err != nil || got.N != 7 {
		t.Fatalf("ok: n=%d err=%v", got.N, err)
	}
	if _, err := c.Do(ctx, http.MethodGet, "/fail", nil, nil); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500 not reported as error: %v", err)
	}
}

func TestSummaryPrintsResourcesJSONAndPendingIsAComment(t *testing.T) {
	var out strings.Builder
	r := NewReport(&out, false, "tok")
	r.Resource("KEI_SANDBOX_X_PATH", "dir/file name.md")
	r.Pending("KEI_SANDBOX_X_RUN_ID", "no run yet")
	r.Summary("seed x")
	if !strings.Contains(out.String(), "# KEI_SANDBOX_X_RUN_ID not set: no run yet") {
		t.Fatalf("pending value is not a comment note:\n%s", out.String())
	}
	got, err := ParseResources(out.String())
	if err != nil {
		t.Fatalf("ParseResources: %v\n%s", err, out.String())
	}
	if len(got) != 1 || got["KEI_SANDBOX_X_PATH"] != "dir/file name.md" {
		t.Fatalf("resources = %v, want only the set value", got)
	}
}
