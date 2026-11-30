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
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/HaikeiLabs/kei-connector-contracts/testenv/sandboxes/internal/seedkit"
)

// The deterministic synthetic dataset. Titles are the idempotency key: a
// resource whose title (or name, or path) already exists is left alone. The
// null-fields issue carries no label, so the title, not the label, is the key.
const (
	TitlePrefix          = "[kei-sandbox] "
	SeedLabel            = "kei-sandbox-seed"
	SeedBranch           = "kei-sandbox/seed-pr"
	WorkflowPath         = ".github/workflows/kei-sandbox.yaml"
	NullFieldsIssueTitle = TitlePrefix + "issue with null fields"
	PullTitle            = TitlePrefix + "seed pull request"
)

type issueSpec struct {
	Title  string
	Body   *string // nil: the issue has a JSON null body
	Labels []string
	Closed bool
}

var datasetIssues = []issueSpec{
	{
		Title:  TitlePrefix + "issue with labels",
		Body:   new("Synthetic seed issue with a label and a markdown body.\n\n- item one\n- item two"),
		Labels: []string{SeedLabel},
	},
	{
		// No body, labels, assignees or milestone: exercises null and empty
		// fields in the issue contract.
		Title: NullFieldsIssueTitle,
	},
	{
		Title:  TitlePrefix + "unicode issue — ünïcødé ✓ 日本語",
		Body:   new("Body with unicode: ünïcødé ✓ 日本語 🚀"),
		Labels: []string{SeedLabel},
	},
	{
		Title:  TitlePrefix + "closed issue",
		Body:   new("Synthetic seed issue that is closed after creation."),
		Labels: []string{SeedLabel},
		Closed: true,
	},
}

// seedBranchFiles are committed one by one to SeedBranch: one commit each.
var seedBranchFiles = []struct{ Path, Content string }{
	{"sandbox/seed-one.md", "# kei sandbox seed\n\nFirst synthetic commit.\n"},
	{"sandbox/seed-two.md", "# kei sandbox seed\n\nSecond synthetic commit.\n"},
}

// workflowFile runs on every push to the sandbox repository, so the seed's
// own commits produce workflow runs for github.actions.runs.list.
const workflowFile = `name: kei-sandbox
on:
  push:
  workflow_dispatch:
permissions:
  contents: read
jobs:
  noop:
    runs-on: ubuntu-latest
    steps:
      - run: echo "kei sandbox synthetic workflow run"
`

// Options selects the sandbox repository and the run mode.
type Options struct {
	Owner, Repo  string
	DryRun       bool
	SkipWorkflow bool // the seed token lacks the Workflows permission
}

func newClient(baseURL, token string, hc *http.Client) *seedkit.Client {
	return &seedkit.Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    hc,
		Header: http.Header{
			"Authorization":        {"Bearer " + token},
			"Accept":               {"application/vnd.github+json"},
			"X-Github-Api-Version": {"2022-11-28"},
		},
	}
}

type seeder struct {
	c    *seedkit.Client
	o    Options
	r    *seedkit.Report
	repo string // /repos/<owner>/<repo>
}

// Seed creates the missing parts of the dataset in the sandbox repository and
// prints the resource identifiers drift reads (docs/sandboxes.md).
func Seed(ctx context.Context, c *seedkit.Client, o Options, r *seedkit.Report) error {
	if o.Owner == "" || o.Repo == "" {
		return fmt.Errorf("owner and repo are required")
	}
	if !strings.Contains(strings.ToLower(o.Repo), "sandbox") {
		return fmt.Errorf("refusing to seed %s/%s: the repository name must contain \"sandbox\"", o.Owner, o.Repo)
	}
	s := &seeder{c: c, o: o, r: r, repo: "/repos/" + url.PathEscape(o.Owner) + "/" + url.PathEscape(o.Repo)}

	var repoInfo struct {
		DefaultBranch string `json:"default_branch"`
	}
	status, err := c.Do(ctx, http.MethodGet, s.repo, nil, &repoInfo)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || repoInfo.DefaultBranch == "" {
		return fmt.Errorf("repository %s/%s not found or not visible to the seed token", o.Owner, o.Repo)
	}

	if err := s.ensureLabel(ctx); err != nil {
		return err
	}
	nullIssue, err := s.ensureIssues(ctx)
	if err != nil {
		return err
	}
	if !o.SkipWorkflow {
		if err := s.ensureFile(ctx, repoInfo.DefaultBranch, WorkflowPath, workflowFile); err != nil {
			return err
		}
	}
	if err := s.ensureBranch(ctx, repoInfo.DefaultBranch); err != nil {
		return err
	}
	for _, f := range seedBranchFiles {
		if err := s.ensureFile(ctx, SeedBranch, f.Path, f.Content); err != nil {
			return err
		}
	}
	pull, err := s.ensurePull(ctx, repoInfo.DefaultBranch)
	if err != nil {
		return err
	}

	r.Output("KEI_SANDBOX_GITHUB_OWNER", o.Owner)
	r.Output("KEI_SANDBOX_GITHUB_REPO", o.Repo)
	r.Output("KEI_SANDBOX_GITHUB_ISSUE_NUMBER", nullIssue)
	r.Output("KEI_SANDBOX_GITHUB_PULL_NUMBER", pull)
	r.Output("KEI_SANDBOX_GITHUB_REF", "heads/"+SeedBranch)
	r.Summary("seed github")
	return nil
}

const pendingNumber = "<assigned on a real run>"

func (s *seeder) ensureLabel(ctx context.Context) error {
	status, err := s.c.Do(ctx, http.MethodGet, s.repo+"/labels/"+url.PathEscape(SeedLabel), nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNotFound {
		s.r.Exists("label", SeedLabel)
		return nil
	}
	if !s.r.Create("label", SeedLabel) {
		return nil
	}
	_, err = s.c.Do(ctx, http.MethodPost, s.repo+"/labels", map[string]string{
		"name": SeedLabel, "color": "5319e7", "description": "Synthetic kei sandbox seed data",
	}, nil)
	return err
}

// existingIssues maps the title of every issue (pull requests excluded) to
// its number, across all pages.
func (s *seeder) existingIssues(ctx context.Context) (map[string]int, error) {
	const perPage = 100
	titles := map[string]int{}
	for page := 1; ; page++ {
		var batch []struct {
			Number      int    `json:"number"`
			Title       string `json:"title"`
			PullRequest any    `json:"pull_request"`
		}
		path := fmt.Sprintf("%s/issues?state=all&per_page=%d&page=%d", s.repo, perPage, page)
		if _, err := s.c.Do(ctx, http.MethodGet, path, nil, &batch); err != nil {
			return nil, err
		}
		for _, is := range batch {
			if is.PullRequest == nil {
				titles[is.Title] = is.Number
			}
		}
		if len(batch) < perPage {
			return titles, nil
		}
	}
}

// ensureIssues creates the missing dataset issues and returns the number of
// the null-fields issue.
func (s *seeder) ensureIssues(ctx context.Context) (string, error) {
	existing, err := s.existingIssues(ctx)
	if err != nil {
		return "", err
	}
	nullNumber := pendingNumber
	for _, spec := range datasetIssues {
		number, ok := existing[spec.Title]
		if ok {
			s.r.Exists("issue", spec.Title)
		} else if s.r.Create("issue", spec.Title) {
			in := struct {
				Title  string   `json:"title"`
				Body   *string  `json:"body,omitempty"`
				Labels []string `json:"labels,omitempty"`
			}{spec.Title, spec.Body, spec.Labels}
			var created struct {
				Number int `json:"number"`
			}
			if _, err := s.c.Do(ctx, http.MethodPost, s.repo+"/issues", in, &created); err != nil {
				return "", err
			}
			number, ok = created.Number, true
			if spec.Closed {
				path := s.repo + "/issues/" + strconv.Itoa(number)
				if _, err := s.c.Do(ctx, http.MethodPatch, path, map[string]string{"state": "closed"}, nil); err != nil {
					return "", err
				}
			}
		}
		if ok && spec.Title == NullFieldsIssueTitle {
			nullNumber = strconv.Itoa(number)
		}
	}
	return nullNumber, nil
}

func (s *seeder) refSHA(ctx context.Context, branch string) (string, bool, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	status, err := s.c.Do(ctx, http.MethodGet, s.repo+"/git/ref/heads/"+branch, nil, &ref)
	if err != nil || status == http.StatusNotFound {
		return "", false, err
	}
	return ref.Object.SHA, true, nil
}

func (s *seeder) ensureBranch(ctx context.Context, base string) error {
	if _, ok, err := s.refSHA(ctx, SeedBranch); err != nil || ok {
		if ok {
			s.r.Exists("branch", SeedBranch)
		}
		return err
	}
	if !s.r.Create("branch", SeedBranch) {
		return nil
	}
	sha, ok, err := s.refSHA(ctx, base)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("default branch %s has no commits: create the repository with a README", base)
	}
	_, err = s.c.Do(ctx, http.MethodPost, s.repo+"/git/refs", map[string]string{
		"ref": "refs/heads/" + SeedBranch, "sha": sha,
	}, nil)
	return err
}

// ensureFile commits path on branch when it is missing: one commit per file.
func (s *seeder) ensureFile(ctx context.Context, branch, path, content string) error {
	name := branch + ":" + path
	status, err := s.c.Do(ctx, http.MethodGet, s.repo+"/contents/"+path+"?ref="+url.QueryEscape(branch), nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNotFound {
		s.r.Exists("file", name)
		return nil
	}
	if !s.r.Create("file", name) {
		return nil
	}
	_, err = s.c.Do(ctx, http.MethodPut, s.repo+"/contents/"+path, map[string]string{
		"message": "kei-sandbox: seed " + path,
		"content": base64.StdEncoding.EncodeToString([]byte(content)),
		"branch":  branch,
	}, nil)
	return err
}

// ensurePull opens the seed pull request when missing and returns its number.
func (s *seeder) ensurePull(ctx context.Context, base string) (string, error) {
	var pulls []struct {
		Number int `json:"number"`
	}
	head := url.QueryEscape(s.o.Owner + ":" + SeedBranch)
	if _, err := s.c.Do(ctx, http.MethodGet, s.repo+"/pulls?state=all&per_page=100&head="+head, nil, &pulls); err != nil {
		return "", err
	}
	if len(pulls) > 0 {
		s.r.Exists("pull", PullTitle)
		return strconv.Itoa(pulls[0].Number), nil
	}
	if !s.r.Create("pull", PullTitle) {
		return pendingNumber, nil
	}
	var created struct {
		Number int `json:"number"`
	}
	_, err := s.c.Do(ctx, http.MethodPost, s.repo+"/pulls", map[string]string{
		"title": PullTitle,
		"head":  SeedBranch,
		"base":  base,
		"body":  "Synthetic kei sandbox pull request. Never merge.",
	}, &created)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(created.Number), nil
}
