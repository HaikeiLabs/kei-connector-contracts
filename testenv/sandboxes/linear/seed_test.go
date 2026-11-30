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
	"strings"
	"sync"
	"testing"

	"github.com/HaikeiLabs/kei-connector-contracts/testenv/sandboxes/internal/seedkit"
)

const (
	testTeamKey = "KSB"
	testTeamID  = "team-1"
	testAPIKey  = "test-linear-key"
)

// fakeLinear is an in-memory Linear GraphQL API. It dispatches on the
// request's operationName, so the seed tool must name every operation.
type fakeLinear struct {
	mu        sync.Mutex
	teamName  string
	mutations []string
	labels    map[string]string // name -> id
	issues    []*fakeIssue
}

type fakeIssue struct {
	ID, Identifier, Title string
	Description           *string
	LabelIDs              []string
	Priority              int
	Comments              []string
}

func newFakeLinear() *fakeLinear {
	return &fakeLinear{teamName: "Kei Sandbox", labels: map[string]string{}}
}

func (f *fakeLinear) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != testAPIKey {
			t.Errorf("Authorization %q, want the bare API key", got)
		}
		var req struct {
			OperationName string          `json:"operationName"`
			Query         string          `json:"query"`
			Variables     json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("bad body: %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasPrefix(strings.TrimSpace(req.Query), "mutation") {
			f.mutations = append(f.mutations, req.OperationName)
		}
		data, err := f.resolve(req.OperationName, req.Variables)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"message": err.Error()}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
}

func (f *fakeLinear) resolve(op string, raw json.RawMessage) (any, error) {
	var v map[string]any
	json.Unmarshal(raw, &v)
	str := func(k string) string { s, _ := v[k].(string); return s }
	nodes := func(n any) map[string]any { return map[string]any{"nodes": n} }

	switch op {
	case "TeamByKey":
		if str("key") != testTeamKey {
			return map[string]any{"teams": nodes([]any{})}, nil
		}
		return map[string]any{"teams": nodes([]any{map[string]string{"id": testTeamID, "key": testTeamKey, "name": f.teamName}})}, nil
	case "LabelByName":
		id, ok := f.labels[str("name")]
		if !ok || str("teamId") != testTeamID {
			return map[string]any{"issueLabels": nodes([]any{})}, nil
		}
		return map[string]any{"issueLabels": nodes([]any{map[string]string{"id": id}})}, nil
	case "LabelCreate":
		id := fmt.Sprintf("label-%d", len(f.labels)+1)
		f.labels[str("name")] = id
		return map[string]any{"issueLabelCreate": map[string]any{"success": true, "issueLabel": map[string]string{"id": id}}}, nil
	case "IssueByTitle":
		var out []any
		for _, is := range f.issues {
			if is.Title == str("title") {
				var cs []any
				for _, c := range is.Comments {
					cs = append(cs, map[string]string{"body": c})
				}
				if cs == nil {
					cs = []any{}
				}
				out = append(out, map[string]any{"id": is.ID, "identifier": is.Identifier, "comments": nodes(cs)})
			}
		}
		if out == nil {
			out = []any{}
		}
		return map[string]any{"issues": nodes(out)}, nil
	case "IssueCreate":
		in, _ := v["input"].(map[string]any)
		if in["teamId"] != testTeamID {
			return nil, fmt.Errorf("issueCreate teamId %v", in["teamId"])
		}
		n := len(f.issues) + 1
		is := &fakeIssue{ID: fmt.Sprintf("issue-%d", n), Identifier: fmt.Sprintf("%s-%d", testTeamKey, n)}
		is.Title, _ = in["title"].(string)
		if d, ok := in["description"].(string); ok {
			is.Description = &d
		}
		if ls, ok := in["labelIds"].([]any); ok {
			for _, l := range ls {
				is.LabelIDs = append(is.LabelIDs, l.(string))
			}
		}
		if p, ok := in["priority"].(float64); ok {
			is.Priority = int(p)
		}
		f.issues = append(f.issues, is)
		return map[string]any{"issueCreate": map[string]any{"success": true, "issue": map[string]string{"id": is.ID, "identifier": is.Identifier}}}, nil
	case "CommentCreate":
		for _, is := range f.issues {
			if is.ID == str("issueId") {
				is.Comments = append(is.Comments, str("body"))
				return map[string]any{"commentCreate": map[string]any{"success": true}}, nil
			}
		}
		return nil, fmt.Errorf("no issue %s", str("issueId"))
	}
	return nil, fmt.Errorf("unknown operation %q", op)
}

func (f *fakeLinear) issueByTitle(title string) *fakeIssue {
	for _, is := range f.issues {
		if is.Title == title {
			return is
		}
	}
	return nil
}

func runSeed(t *testing.T, f *fakeLinear, o Options) (string, error) {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	var out strings.Builder
	rep := seedkit.NewReport(&out, o.DryRun, testAPIKey)
	err := Seed(context.Background(), newClient(srv.URL+"/graphql", testAPIKey, srv.Client()), o, rep)
	return out.String(), err
}

func TestSeedCreatesDatasetInTeam(t *testing.T) {
	f := newFakeLinear()
	out, err := runSeed(t, f, Options{TeamKey: testTeamKey})
	if err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
	labelID, ok := f.labels[SeedLabel]
	if !ok {
		t.Fatalf("label %q not created", SeedLabel)
	}
	for _, spec := range datasetIssues {
		is := f.issueByTitle(spec.Title)
		if is == nil {
			t.Errorf("issue %q not created", spec.Title)
			continue
		}
		if len(is.Comments) != len(spec.Comments) {
			t.Errorf("issue %q has %d comments, want %d", spec.Title, len(is.Comments), len(spec.Comments))
		}
	}
	null := f.issueByTitle(NullFieldsIssueTitle)
	if null == nil || null.Description != nil || len(null.LabelIDs) != 0 || null.Priority != 0 {
		t.Errorf("null-fields issue = %+v, want no description, labels or priority", null)
	}
	commented := f.issueByTitle(CommentedIssueTitle)
	if commented == nil || len(commented.LabelIDs) != 1 || commented.LabelIDs[0] != labelID {
		t.Fatalf("commented issue = %+v, want label %s", commented, labelID)
	}
	if !strings.Contains(commented.Title, SearchTerm) {
		t.Errorf("commented issue title %q lacks the search term %q", commented.Title, SearchTerm)
	}
	want := map[string]string{
		"KEI_SANDBOX_LINEAR_TEAM_ID":     testTeamID,
		"KEI_SANDBOX_LINEAR_ISSUE_ID":    commented.Identifier,
		"KEI_SANDBOX_LINEAR_SEARCH_TERM": SearchTerm,
	}
	got := mustResources(t, out)
	if len(got) != len(want) {
		t.Errorf("resources = %v, want %v\n%s", got, want, out)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if strings.Contains(out, "KEI_SANDBOX_LINEAR_TEAM_KEY") {
		t.Errorf("output still names the dropped KEI_SANDBOX_LINEAR_TEAM_KEY")
	}
	if strings.Contains(out, testAPIKey) {
		t.Errorf("API key leaked into output")
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	f := newFakeLinear()
	if out, err := runSeed(t, f, Options{TeamKey: testTeamKey}); err != nil {
		t.Fatalf("first seed: %v\n%s", err, out)
	}
	before := len(f.mutations)
	out, err := runSeed(t, f, Options{TeamKey: testTeamKey})
	if err != nil {
		t.Fatalf("second seed: %v\n%s", err, out)
	}
	if extra := f.mutations[before:]; len(extra) != 0 {
		t.Errorf("second run ran mutations %v, want none", extra)
	}
	if _, ok := mustResources(t, out)["KEI_SANDBOX_LINEAR_ISSUE_ID"]; !ok {
		t.Errorf("re-run did not report the existing issue id:\n%s", out)
	}
}

func TestSeedAddsOnlyMissingComments(t *testing.T) {
	f := newFakeLinear()
	if out, err := runSeed(t, f, Options{TeamKey: testTeamKey}); err != nil {
		t.Fatalf("first seed: %v\n%s", err, out)
	}
	is := f.issueByTitle(CommentedIssueTitle)
	is.Comments = is.Comments[:1] // a comment was deleted by hand
	if out, err := runSeed(t, f, Options{TeamKey: testTeamKey}); err != nil {
		t.Fatalf("second seed: %v\n%s", err, out)
	}
	if len(is.Comments) != 2 {
		t.Errorf("comments = %v, want the missing one re-added once", is.Comments)
	}
}

func TestDryRunRunsNoMutations(t *testing.T) {
	f := newFakeLinear()
	out, err := runSeed(t, f, Options{TeamKey: testTeamKey, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	if len(f.mutations) != 0 {
		t.Errorf("dry-run ran mutations %v", f.mutations)
	}
	if !strings.Contains(out, "would create issue "+NullFieldsIssueTitle) {
		t.Errorf("dry-run plan missing null-fields issue:\n%s", out)
	}
}

func TestRefusesNonSandboxTeam(t *testing.T) {
	f := newFakeLinear()
	f.teamName = "Engineering"
	if _, err := runSeed(t, f, Options{TeamKey: testTeamKey}); err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("seed into a non-sandbox team: err=%v, want refusal", err)
	}
	if len(f.mutations) != 0 {
		t.Errorf("refused run still ran %v", f.mutations)
	}
}

func TestUnknownTeamIsAnError(t *testing.T) {
	f := newFakeLinear()
	if _, err := runSeed(t, f, Options{TeamKey: "NOPE"}); err == nil {
		t.Fatal("seed with an unknown team key succeeded")
	}
}

func TestGraphQLErrorsAreReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errors":[{"message":"Authentication required"}]}`))
	}))
	defer srv.Close()
	var out strings.Builder
	err := Seed(context.Background(), newClient(srv.URL, testAPIKey, srv.Client()), Options{TeamKey: testTeamKey}, seedkit.NewReport(&out, false, testAPIKey))
	if err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("err = %v, want the GraphQL error message", err)
	}
}

func TestSendsAPIKeyAsBareAuthorization(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.Write([]byte(`{"data":{"teams":{"nodes":[]}}}`))
	}))
	defer srv.Close()
	var out strings.Builder
	Seed(context.Background(), newClient(srv.URL, "test-linear-key", srv.Client()), Options{TeamKey: testTeamKey}, seedkit.NewReport(&out, true))
	if got != "test-linear-key" {
		t.Fatalf("Authorization = %q, want the bare key %q", got, "test-linear-key")
	}
}

func mustResources(t *testing.T, out string) map[string]string {
	t.Helper()
	m, err := seedkit.ParseResources(out)
	if err != nil {
		t.Fatalf("resources JSON: %v\n%s", err, out)
	}
	return m
}
