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
	"strings"

	"github.com/HaikeiLabs/kei-connector-contracts/testenv/sandboxes/internal/seedkit"
)

// The deterministic synthetic dataset. Titles are the idempotency key within
// the sandbox team; a comment is keyed by its exact body on its issue.
// SearchTerm is one plain word (no punctuation for the search tokenizer to
// split) in the commented issue's title and description, for drift's
// linear.issues.search.
const (
	TitlePrefix          = "[kei-sandbox] "
	SeedLabel            = "kei-sandbox-seed"
	SearchTerm           = "keiseedsearch"
	CommentedIssueTitle  = TitlePrefix + SearchTerm + " issue with label and comments"
	NullFieldsIssueTitle = TitlePrefix + "issue with null fields"
)

type issueSpec struct {
	Title       string
	Description *string // nil: no description
	Labelled    bool
	Priority    int // 0: no priority
	Comments    []string
}

var datasetIssues = []issueSpec{
	{
		Title:       CommentedIssueTitle,
		Description: new("Synthetic seed issue with a label, a priority and two comments. Search term: " + SearchTerm + "."),
		Labelled:    true,
		Priority:    2,
		Comments: []string{
			TitlePrefix + "first synthetic comment",
			TitlePrefix + "second synthetic comment — ünïcødé ✓",
		},
	},
	{
		// No description, labels, priority, assignee or comments: exercises
		// null and empty fields in the issue contract.
		Title: NullFieldsIssueTitle,
	},
	{
		Title:       TitlePrefix + "unicode issue — ünïcødé ✓ 日本語",
		Description: new("Description with unicode: ünïcødé ✓ 日本語 🚀"),
		Labelled:    true,
	},
}

// Options selects the sandbox team and the run mode.
type Options struct {
	TeamKey string
	DryRun  bool
}

// graphQL is a Linear GraphQL client over a seedkit client. Personal API keys
// go in the Authorization header as-is (no Bearer prefix).
type graphQL struct{ c *seedkit.Client }

func newClient(endpoint, apiKey string, hc *http.Client) graphQL {
	return graphQL{&seedkit.Client{
		BaseURL: endpoint,
		HTTP:    hc,
		Header:  http.Header{"Authorization": {apiKey}},
	}}
}

// do runs one named operation. GraphQL reports failures in a 200 response's
// errors array, so those are errors here too.
func (g graphQL) do(ctx context.Context, op, query string, vars map[string]any, out any) error {
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	body := map[string]any{"operationName": op, "query": query, "variables": vars}
	status, err := g.c.Do(ctx, http.MethodPost, "", body, &resp)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("%s: endpoint not found", op)
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, e := range resp.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("%s: %s", op, strings.Join(msgs, "; "))
	}
	if out != nil {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}

const (
	qTeamByKey = `query TeamByKey($key: String!) {
  teams(filter: {key: {eq: $key}}) { nodes { id key name } }
}`
	qLabelByName = `query LabelByName($teamId: ID!, $name: String!) {
  issueLabels(filter: {name: {eq: $name}, team: {id: {eq: $teamId}}}) { nodes { id } }
}`
	mLabelCreate = `mutation LabelCreate($teamId: String!, $name: String!) {
  issueLabelCreate(input: {teamId: $teamId, name: $name, color: "#5319e7"}) { success issueLabel { id } }
}`
	qIssueByTitle = `query IssueByTitle($teamId: ID!, $title: String!) {
  issues(filter: {team: {id: {eq: $teamId}}, title: {eq: $title}}) {
    nodes { id identifier comments { nodes { body } } }
  }
}`
	mIssueCreate = `mutation IssueCreate($input: IssueCreateInput!) {
  issueCreate(input: $input) { success issue { id identifier } }
}`
	mCommentCreate = `mutation CommentCreate($issueId: String!, $body: String!) {
  commentCreate(input: {issueId: $issueId, body: $body}) { success }
}`
)

type nodes[T any] struct {
	Nodes []T `json:"nodes"`
}

type existingIssue struct {
	ID         string                       `json:"id"`
	Identifier string                       `json:"identifier"`
	Comments   nodes[struct{ Body string }] `json:"comments"`
}

const pendingID = "<assigned on a real run>"

// Seed fills in the missing parts of the dataset in the sandbox team
// (existing data is left alone) and prints the resources JSON drift reads
// (docs/sandboxes.md).
func Seed(ctx context.Context, g graphQL, o Options, r *seedkit.Report) error {
	if o.TeamKey == "" {
		return fmt.Errorf("team key is required")
	}
	var teams struct {
		Teams nodes[struct{ ID, Key, Name string }] `json:"teams"`
	}
	if err := g.do(ctx, "TeamByKey", qTeamByKey, map[string]any{"key": o.TeamKey}, &teams); err != nil {
		return err
	}
	if len(teams.Teams.Nodes) != 1 {
		return fmt.Errorf("team %q not found or not visible to the seed key", o.TeamKey)
	}
	team := teams.Teams.Nodes[0]
	if !strings.Contains(strings.ToLower(team.Name), "sandbox") {
		return fmt.Errorf("refusing to seed team %s (%q): the team name must contain \"sandbox\"", team.Key, team.Name)
	}

	labelID, err := ensureLabel(ctx, g, team.ID, r)
	if err != nil {
		return err
	}
	issueID := pendingID
	for _, spec := range datasetIssues {
		identifier, err := ensureIssue(ctx, g, team.ID, labelID, spec, r)
		if err != nil {
			return err
		}
		if spec.Title == CommentedIssueTitle {
			issueID = identifier
		}
	}

	// TEAM_ID is the UUID, not the key: drift's linear.cycles.list filters on it.
	r.Resource("KEI_SANDBOX_LINEAR_TEAM_ID", team.ID)
	if issueID == pendingID {
		r.Pending("KEI_SANDBOX_LINEAR_ISSUE_ID", "assigned on a real run")
	} else {
		r.Resource("KEI_SANDBOX_LINEAR_ISSUE_ID", issueID)
	}
	r.Resource("KEI_SANDBOX_LINEAR_SEARCH_TERM", SearchTerm)
	r.Summary("seed linear")
	return nil
}

// ensureLabel returns the seed label's id, or "" in dry-run when it is
// missing.
func ensureLabel(ctx context.Context, g graphQL, teamID string, r *seedkit.Report) (string, error) {
	var found struct {
		IssueLabels nodes[struct{ ID string }] `json:"issueLabels"`
	}
	if err := g.do(ctx, "LabelByName", qLabelByName, map[string]any{"teamId": teamID, "name": SeedLabel}, &found); err != nil {
		return "", err
	}
	if len(found.IssueLabels.Nodes) > 0 {
		r.Exists("label", SeedLabel)
		return found.IssueLabels.Nodes[0].ID, nil
	}
	if !r.Create("label", SeedLabel) {
		return "", nil
	}
	var created struct {
		IssueLabelCreate struct {
			IssueLabel struct{ ID string } `json:"issueLabel"`
		} `json:"issueLabelCreate"`
	}
	if err := g.do(ctx, "LabelCreate", mLabelCreate, map[string]any{"teamId": teamID, "name": SeedLabel}, &created); err != nil {
		return "", err
	}
	return created.IssueLabelCreate.IssueLabel.ID, nil
}

// ensureIssue creates the issue when missing, adds its missing comments, and
// returns its identifier (pendingID in dry-run when it does not exist yet).
func ensureIssue(ctx context.Context, g graphQL, teamID, labelID string, spec issueSpec, r *seedkit.Report) (string, error) {
	var found struct {
		Issues nodes[existingIssue] `json:"issues"`
	}
	if err := g.do(ctx, "IssueByTitle", qIssueByTitle, map[string]any{"teamId": teamID, "title": spec.Title}, &found); err != nil {
		return "", err
	}

	var issue existingIssue
	if len(found.Issues.Nodes) > 0 {
		issue = found.Issues.Nodes[0]
		r.Exists("issue", spec.Title)
	} else if r.Create("issue", spec.Title) {
		input := map[string]any{"teamId": teamID, "title": spec.Title}
		if spec.Description != nil {
			input["description"] = *spec.Description
		}
		if spec.Labelled {
			input["labelIds"] = []string{labelID}
		}
		if spec.Priority != 0 {
			input["priority"] = spec.Priority
		}
		var created struct {
			IssueCreate struct {
				Issue existingIssue `json:"issue"`
			} `json:"issueCreate"`
		}
		if err := g.do(ctx, "IssueCreate", mIssueCreate, map[string]any{"input": input}, &created); err != nil {
			return "", err
		}
		issue = created.IssueCreate.Issue
	} else {
		for _, c := range spec.Comments {
			r.Create("comment", c)
		}
		return pendingID, nil
	}

	have := map[string]bool{}
	for _, c := range issue.Comments.Nodes {
		have[c.Body] = true
	}
	for _, body := range spec.Comments {
		if have[body] {
			r.Exists("comment", body)
			continue
		}
		if !r.Create("comment", body) {
			continue
		}
		if err := g.do(ctx, "CommentCreate", mCommentCreate, map[string]any{"issueId": issue.ID, "body": body}, nil); err != nil {
			return "", err
		}
	}
	return issue.Identifier, nil
}
