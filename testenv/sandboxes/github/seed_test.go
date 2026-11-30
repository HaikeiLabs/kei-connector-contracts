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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/HaikeiLabs/kei-connector-contracts/testenv/sandboxes/internal/seedkit"
)

const (
	testOwner = "test-persona"
	testRepo  = "kei-sandbox"
	testToken = "test-github-token"
)

// fakeGitHub is an in-memory GitHub REST API covering only the endpoints the
// seed tool calls. It records every write so tests can assert idempotency.
type fakeGitHub struct {
	mu     sync.Mutex
	writes []string
	labels map[string]bool
	issues []fakeIssue
	refs   map[string]string            // "heads/<branch>" -> sha
	files  map[string]map[string]string // branch -> path -> content
	pulls  []fakePull
}

type fakeIssue struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Body   *string  `json:"body"`
	State  string   `json:"state"`
	Labels []string `json:"-"`
	IsPR   bool     `json:"-"`
}

type fakePull struct {
	Number int
	Title  string
	Head   string
	Base   string
}

func newFakeGitHub() *fakeGitHub {
	return &fakeGitHub{
		labels: map[string]bool{},
		refs:   map[string]string{"heads/main": "sha-main-0"},
		files:  map[string]map[string]string{"main": {"README.md": "# sandbox"}},
	}
}

func (f *fakeGitHub) nextNumber() int { return len(f.issues) + 1 }

func (f *fakeGitHub) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	repo := "/repos/" + testOwner + "/" + testRepo
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	decode := func(r *http.Request, v any) {
		if err := json.NewDecoder(r.Body).Decode(v); err != nil {
			t.Errorf("%s %s: bad body: %v", r.Method, r.URL.Path, err)
		}
	}

	mux.HandleFunc("GET "+repo, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"default_branch": "main"})
	})
	mux.HandleFunc("GET "+repo+"/labels/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !f.labels[r.PathValue("name")] {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]string{"name": r.PathValue("name")})
	})
	mux.HandleFunc("POST "+repo+"/labels", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name, Color string }
		decode(r, &in)
		f.labels[in.Name] = true
		writeJSON(w, 201, in)
	})
	mux.HandleFunc("GET "+repo+"/issues", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != "all" {
			t.Errorf("issues listed without state=all: %s", r.URL.RawQuery)
		}
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if per == 0 {
			per = 30
		}
		if page == 0 {
			page = 1
		}
		var out []map[string]any
		for i := (page - 1) * per; i < len(f.issues) && i < page*per; i++ {
			is := f.issues[i]
			m := map[string]any{"number": is.Number, "title": is.Title, "state": is.State}
			if is.IsPR {
				m["pull_request"] = map[string]string{"url": "x"}
			}
			out = append(out, m)
		}
		if out == nil {
			out = []map[string]any{}
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("POST "+repo+"/issues", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Title  string   `json:"title"`
			Body   *string  `json:"body"`
			Labels []string `json:"labels"`
		}
		decode(r, &in)
		is := fakeIssue{Number: f.nextNumber(), Title: in.Title, Body: in.Body, State: "open", Labels: in.Labels}
		f.issues = append(f.issues, is)
		writeJSON(w, 201, is)
	})
	mux.HandleFunc("PATCH "+repo+"/issues/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		var in struct{ State string }
		decode(r, &in)
		f.issues[n-1].State = in.State
		writeJSON(w, 200, f.issues[n-1])
	})
	mux.HandleFunc("GET "+repo+"/git/ref/{ref...}", func(w http.ResponseWriter, r *http.Request) {
		sha, ok := f.refs[r.PathValue("ref")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]any{"object": map[string]string{"sha": sha}})
	})
	mux.HandleFunc("POST "+repo+"/git/refs", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Ref, Sha string }
		decode(r, &in)
		name := strings.TrimPrefix(in.Ref, "refs/")
		f.refs[name] = in.Sha
		f.files[strings.TrimPrefix(name, "heads/")] = map[string]string{}
		writeJSON(w, 201, in)
	})
	mux.HandleFunc("GET "+repo+"/contents/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.files[r.URL.Query().Get("ref")][r.PathValue("path")]; !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]string{"path": r.PathValue("path")})
	})
	mux.HandleFunc("PUT "+repo+"/contents/{path...}", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Message, Content, Branch string }
		decode(r, &in)
		if in.Branch == "" || in.Message == "" || in.Content == "" {
			t.Errorf("contents PUT missing branch/message/content: %+v", in)
		}
		f.files[in.Branch][r.PathValue("path")] = in.Content
		writeJSON(w, 201, map[string]any{})
	})
	mux.HandleFunc("GET "+repo+"/pulls", func(w http.ResponseWriter, r *http.Request) {
		head := r.URL.Query().Get("head")
		out := []map[string]any{}
		for _, p := range f.pulls {
			if testOwner+":"+p.Head == head {
				out = append(out, map[string]any{"number": p.Number, "title": p.Title})
			}
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("POST "+repo+"/pulls", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Title, Head, Base, Body string }
		decode(r, &in)
		p := fakePull{Number: f.nextNumber(), Title: in.Title, Head: in.Head, Base: in.Base}
		f.pulls = append(f.pulls, p)
		f.issues = append(f.issues, fakeIssue{Number: p.Number, Title: p.Title, State: "open", IsPR: true})
		writeJSON(w, 201, map[string]any{"number": p.Number})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("%s %s: Authorization %q", r.Method, r.URL.Path, got)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodGet {
			f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		}
		mux.ServeHTTP(w, r)
	})
}

func runSeed(t *testing.T, f *fakeGitHub, o Options) (string, error) {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	var out strings.Builder
	rep := seedkit.NewReport(&out, o.DryRun, testToken)
	err := Seed(context.Background(), newClient(srv.URL, testToken, srv.Client()), o, rep)
	return out.String(), err
}

func defaultOptions() Options { return Options{Owner: testOwner, Repo: testRepo} }

func (f *fakeGitHub) issueByTitle(title string) (fakeIssue, bool) {
	for _, is := range f.issues {
		if is.Title == title && !is.IsPR {
			return is, true
		}
	}
	return fakeIssue{}, false
}

func TestSeedCreatesDatasetOnFreshRepo(t *testing.T) {
	f := newFakeGitHub()
	out, err := runSeed(t, f, defaultOptions())
	if err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}

	if !f.labels[SeedLabel] {
		t.Errorf("label %q not created", SeedLabel)
	}
	for _, spec := range datasetIssues {
		is, ok := f.issueByTitle(spec.Title)
		if !ok {
			t.Errorf("issue %q not created", spec.Title)
			continue
		}
		if spec.Closed && is.State != "closed" {
			t.Errorf("issue %q state %q, want closed", spec.Title, is.State)
		}
	}

	null, ok := f.issueByTitle(NullFieldsIssueTitle)
	if !ok {
		t.Fatalf("null-fields issue missing")
	}
	if null.Body != nil || len(null.Labels) != 0 {
		t.Errorf("null-fields issue has body=%v labels=%v, want null body and no labels", null.Body, null.Labels)
	}

	if _, ok := f.refs["heads/"+SeedBranch]; !ok {
		t.Errorf("seed branch %q not created", SeedBranch)
	}
	if n := len(f.files[SeedBranch]); n != len(seedBranchFiles) {
		t.Errorf("seed branch has %d files (commits), want %d", n, len(seedBranchFiles))
	}
	if len(f.pulls) != 1 || f.pulls[0].Head != SeedBranch || f.pulls[0].Base != "main" {
		t.Errorf("pulls = %+v, want one from %s into main", f.pulls, SeedBranch)
	}
	if _, ok := f.files["main"][WorkflowPath]; !ok {
		t.Errorf("workflow %s not committed to main", WorkflowPath)
	}

	for _, want := range []string{
		"KEI_SANDBOX_GITHUB_OWNER=" + testOwner,
		"KEI_SANDBOX_GITHUB_REPO=" + testRepo,
		fmt.Sprintf("KEI_SANDBOX_GITHUB_ISSUE_NUMBER=%d", null.Number),
		fmt.Sprintf("KEI_SANDBOX_GITHUB_PULL_NUMBER=%d", f.pulls[0].Number),
		"KEI_SANDBOX_GITHUB_REF=heads/" + SeedBranch,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, testToken) {
		t.Errorf("token leaked into output")
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	f := newFakeGitHub()
	if out, err := runSeed(t, f, defaultOptions()); err != nil {
		t.Fatalf("first seed: %v\n%s", err, out)
	}
	issuesBefore, writesBefore := len(f.issues), len(f.writes)

	out, err := runSeed(t, f, defaultOptions())
	if err != nil {
		t.Fatalf("second seed: %v\n%s", err, out)
	}
	if extra := f.writes[writesBefore:]; len(extra) != 0 {
		t.Errorf("second run wrote %v, want no writes", extra)
	}
	if len(f.issues) != issuesBefore {
		t.Errorf("issues %d -> %d: re-run duplicated", issuesBefore, len(f.issues))
	}
	if !strings.Contains(out, "KEI_SANDBOX_GITHUB_PULL_NUMBER=") {
		t.Errorf("re-run did not report existing resource ids:\n%s", out)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	f := newFakeGitHub()
	o := defaultOptions()
	o.DryRun = true
	out, err := runSeed(t, f, o)
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	if len(f.writes) != 0 {
		t.Errorf("dry-run wrote %v", f.writes)
	}
	if !strings.Contains(out, "would create issue "+NullFieldsIssueTitle) {
		t.Errorf("dry-run plan missing null-fields issue:\n%s", out)
	}
	if !strings.Contains(out, "would create pull "+PullTitle) {
		t.Errorf("dry-run plan missing PR:\n%s", out)
	}
}

func TestSkipWorkflowLeavesWorkflowOut(t *testing.T) {
	f := newFakeGitHub()
	o := defaultOptions()
	o.SkipWorkflow = true
	if out, err := runSeed(t, f, o); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
	if _, ok := f.files["main"][WorkflowPath]; ok {
		t.Errorf("workflow committed despite SkipWorkflow")
	}
}

func TestPaginatesIssueLookup(t *testing.T) {
	f := newFakeGitHub()
	// 150 unrelated issues push the seeded titles past the first page.
	for i := range 150 {
		f.issues = append(f.issues, fakeIssue{Number: f.nextNumber(), Title: fmt.Sprintf("other %d", i), State: "open"})
	}
	if out, err := runSeed(t, f, defaultOptions()); err != nil {
		t.Fatalf("first seed: %v\n%s", err, out)
	}
	n := len(f.issues)
	if out, err := runSeed(t, f, defaultOptions()); err != nil {
		t.Fatalf("second seed: %v\n%s", err, out)
	}
	if len(f.issues) != n {
		t.Errorf("issues %d -> %d: lookup missed seeded issues beyond page 1", n, len(f.issues))
	}
}

func TestRefusesNonSandboxRepo(t *testing.T) {
	f := newFakeGitHub()
	o := defaultOptions()
	o.Repo = "kei-connector-contracts"
	if _, err := runSeed(t, f, o); err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("seed against a non-sandbox repo: err=%v, want refusal", err)
	}
	if len(f.writes) != 0 {
		t.Errorf("refused run still wrote %v", f.writes)
	}
}

func TestSendsSeedTokenAsBearerAuthorization(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		http.NotFound(w, r)
	}))
	defer srv.Close()
	var out strings.Builder
	Seed(context.Background(), newClient(srv.URL, "test-github-token", srv.Client()), defaultOptions(), seedkit.NewReport(&out, true))
	if got != "Bearer test-github-token" {
		t.Fatalf("Authorization = %q, want %q", got, "Bearer test-github-token")
	}
}
