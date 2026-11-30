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
	"testing"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/bundle"
)

// The runtime validates the bundle against the catalog's closed JSON Schema;
// that schema is not in this repo, so the unit test skips it and the live
// e2e (kei-proxy) is the schema check.
func verifiedFixture(t *testing.T) *bundle.Verified {
	t.Helper()
	bundle.SetV2SchemaValidator(func([]byte) error { return nil })
	now := time.Now().UTC()
	v, err := bundle.ValidateV2(Bundle(now), InstallationID, OrgID, WorkspaceID, 0, now)
	if err != nil {
		t.Fatalf("ValidateV2(fixture bundle) = %v", err)
	}
	return v
}

func subject(t *testing.T, v *bundle.Verified, p Principal) *bundle.SessionSubject {
	t.Helper()
	id, ok := v.LookupIdentity(IdentitySource, p.ExternalID, time.Now())
	if !ok {
		t.Fatalf("identity %s not linked in the fixture bundle", p.ExternalID)
	}
	return &bundle.SessionSubject{UserID: id.UserID, Source: id.Source, ExternalID: id.ExternalID, Groups: id.Groups, Status: bundle.SubjectLinked}
}

// The contracts evaluator decides tool-only calls. The connector-scoped
// permits (pg_query, github_get_repo) need the exact-target context
// (connector, capability, resource) that only kei-proxy supplies, so here they
// must not match a tool-only call; the live e2e covers their allow path.
func TestFixtureBundleDecisions(t *testing.T) {
	v := verifiedFixture(t)
	cases := []struct {
		name    string
		who     Principal
		tool    string
		outcome string
		reason  string
	}{
		{"member may call the tool-only permit", Member, ToolPGPeek, "allow", ""},
		{"non-member is denied the tool-only permit", NonMember, ToolPGPeek, "deny", "no_matching_policy"},
		{"tool without a permit is denied", Member, ToolPGAdmin, "deny", "no_matching_policy"},
		{"connector-scoped permit needs the connector context", Member, ToolPGQuery, "deny", "no_matching_policy"},
		{"unregistered tool is denied", Member, "pg_drop", "deny", "tool_not_registered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := v.EvaluateV2HarnessTool(tc.tool, AgentID, subject(t, v, tc.who), time.Now())
			if got.Outcome != tc.outcome || got.ReasonCode != tc.reason {
				t.Fatalf("%s %s = %s (%s), want %s (%s)", tc.who.ExternalID, tc.tool, got.Outcome, got.ReasonCode, tc.outcome, tc.reason)
			}
		})
	}
}

func TestFixtureBundleConnectors(t *testing.T) {
	v := verifiedFixture(t)
	pg, ok := v.Connector(PostgresConnectorID)
	if !ok {
		t.Fatal("postgres connector descriptor missing")
	}
	if pg.CredentialSource != "opaque_ref" || pg.AccountModel != "shared" || pg.CredentialBackend != SecretsBackend {
		t.Fatalf("postgres descriptor = %+v, want shared opaque_ref on %s", pg, SecretsBackend)
	}
	if _, ok := v.Connector(GitHubConnectorID); !ok {
		t.Fatal("github connector descriptor missing")
	}
	for _, id := range []string{PostgresConnectorID, GitHubConnectorID} {
		if !v.AgentBoundToConnector(AgentID, id) {
			t.Fatalf("agent %s not bound to connector %s", AgentID, id)
		}
	}
}
