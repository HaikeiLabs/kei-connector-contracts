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

package bundle

import (
	"testing"
	"time"
)

// harnessPath is one v2 harness-policy decision path: shell or MCP. dst is
// the destination a policy names to match the path's call.
type harnessPath struct {
	name     string
	dst      string
	evaluate func(v *Verified, agentID string, subject *SessionSubject, now time.Time) Decision
}

var agentGroupHarnessPaths = []harnessPath{
	{
		name: "shell", dst: "shell:git status",
		evaluate: func(v *Verified, agentID string, subject *SessionSubject, now time.Time) Decision {
			return v.EvaluateV2Shell([]string{"git", "status"}, agentID, subject, now)
		},
	},
	{
		name: "mcp", dst: "mcp:slack.list_channels",
		evaluate: func(v *Verified, agentID string, subject *SessionSubject, now time.Time) Decision {
			return v.EvaluateV2MCP("slack", "list_channels", agentID, "claude_code", subject, now)
		},
	},
}

func TestV2HarnessPathsDenyMatchesTheAgentsGroups(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	for _, path := range agentGroupHarnessPaths {
		t.Run(path.name, func(t *testing.T) {
			base := v2MCPBundle(t, now, []mcpTestPolicy{
				{id: "user-permit", src: "user:user-alice", dst: path.dst, action: "permit", priority: 10},
				{id: "deny-restricted", src: "group:restricted", dst: path.dst, action: "deny", priority: 10},
			})

			v := withAgentGroups(t, base, []any{agentGroups("agent-a", "restricted")})
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "deny" || d.ReasonCode != "policy_deny" || d.PolicyID != "deny-restricted" {
				t.Fatalf("user permitted, agent in a denied group: %+v", d)
			}
			v = withAgentGroups(t, base, []any{agentGroups("agent-b", "restricted")})
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "user-permit" {
				t.Fatalf("another agent's groups must not apply: %+v", d)
			}
			v = withAgentGroups(t, base, nil)
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "user-permit" {
				t.Fatalf("no memberships field must change nothing: %+v", d)
			}
			v = withAgentGroups(t, base, []any{})
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "user-permit" {
				t.Fatalf("an agent without an entry must change nothing: %+v", d)
			}
			v = withAgentGroups(t, base, []any{agentGroups("", "restricted")})
			if d := path.evaluate(v, "", subject, now); d.Outcome != "deny" || d.ReasonCode != "agent_not_assigned" {
				t.Fatalf("no agent must keep today's agent_not_assigned: %+v", d)
			}
		})
	}
}

func TestV2HarnessPathsAgentGroupsNeverPermit(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	for _, path := range agentGroupHarnessPaths {
		t.Run(path.name, func(t *testing.T) {
			v := withAgentGroups(t,
				v2MCPBundle(t, now, []mcpTestPolicy{{id: "permit-trusted", src: "group:trusted", dst: path.dst, action: "permit", priority: 10}}),
				[]any{agentGroups("agent-a", "trusted")})
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "deny" || d.ReasonCode != "no_matching_policy" {
				t.Fatalf("an agent group named only in a permit must not grant: %+v", d)
			}
		})
	}
}

func TestV2HarnessPathsAgentGroupDenyUsesTheBundlesPrecedence(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	for _, path := range agentGroupHarnessPaths {
		t.Run(path.name, func(t *testing.T) {
			v := withAgentGroups(t, v2MCPBundle(t, now, []mcpTestPolicy{
				{id: "user-permit", src: "user:user-alice", dst: path.dst, action: "permit", priority: 100},
				{id: "deny-restricted", src: "group:restricted", dst: path.dst, action: "deny", priority: 1},
			}), []any{agentGroups("agent-a", "restricted")})
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "user-permit" {
				t.Fatalf("priority_desc decision = %+v", d)
			}
			v = setV2Precedence(t, v, "deny_overrides")
			if d := path.evaluate(v, "agent-a", subject, now); d.Outcome != "deny" || d.PolicyID != "deny-restricted" {
				t.Fatalf("deny_overrides decision = %+v", d)
			}
		})
	}
}
