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
	"encoding/json"
	"testing"
	"time"
)

// withV2Doc re-decodes a test bundle after edit changes its JSON document.
func withV2Doc(t *testing.T, v *Verified, edit func(doc map[string]any)) *Verified {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(v.PayloadBytes, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var payload Payload
	if err := strictJSON(raw, &payload); err != nil {
		t.Fatal(err)
	}
	return &Verified{Payload: payload, PayloadBytes: raw, Digest: v.Digest}
}

// withAgentGroups sets agent_group_memberships; nil removes the field.
func withAgentGroups(t *testing.T, v *Verified, memberships []any) *Verified {
	t.Helper()
	return withV2Doc(t, v, func(doc map[string]any) {
		if memberships == nil {
			delete(doc, "agent_group_memberships")
			return
		}
		doc["agent_group_memberships"] = memberships
	})
}

func agentGroups(agentID string, groups ...string) any {
	return map[string]any{"agent_id": agentID, "groups": groups}
}

// groupHarnessPolicy is a tool policy for the harness test tool whose source
// principal is a group.
func groupHarnessPolicy(id, effect, group string) any {
	return map[string]any{
		"policy_id": id, "name": id, "effect": effect, "priority": 10,
		"scope":    map[string]any{"org_id": "org-v2", "workspace_id": "ws-v2"},
		"selector": map[string]any{"source_principal": "group:" + group, "source": "discord", "tool": "github.review_pr"},
	}
}

// harnessWithPolicies is the linked-user harness bundle with extra tool
// policies beside its user permit.
func harnessWithPolicies(t *testing.T, now time.Time, userPermit bool, extra ...any) *Verified {
	t.Helper()
	return withV2Doc(t, v2HarnessBundle(t, now, "linked", "permit"), func(doc map[string]any) {
		set := doc["policy_set"].(map[string]any)
		policies := []any{}
		if userPermit {
			policies = append(policies, set["tool_policies"].([]any)...)
		}
		set["tool_policies"] = append(policies, extra...)
	})
}

func TestV2HarnessToolDenyMatchesTheAgentsGroups(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	base := harnessWithPolicies(t, now, true, groupHarnessPolicy("deny-restricted", "deny", "restricted"))

	t.Run("user permitted, agent in a denied group: deny", func(t *testing.T) {
		v := withAgentGroups(t, base, []any{agentGroups("agent-a", "restricted")})
		if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "deny" || d.ReasonCode != "policy_deny" || d.PolicyID != "deny-restricted" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("another agent's groups do not apply", func(t *testing.T) {
		v := withAgentGroups(t, base, []any{agentGroups("agent-b", "restricted")})
		if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "harness-policy" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("no memberships field: unchanged", func(t *testing.T) {
		v := withAgentGroups(t, base, nil)
		if v.Payload.AgentGroupMemberships != nil {
			t.Fatal("fixture must omit agent_group_memberships")
		}
		if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "harness-policy" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("agent without an entry: unchanged", func(t *testing.T) {
		v := withAgentGroups(t, base, []any{})
		if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "harness-policy" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("empty agent id: unchanged", func(t *testing.T) {
		v := withAgentGroups(t, base, []any{agentGroups("", "restricted")})
		if d := v.EvaluateV2HarnessTool("github.review_pr", "", subject, now); d.Outcome != "allow" || d.PolicyID != "harness-policy" {
			t.Fatalf("decision = %+v", d)
		}
	})
}

func TestV2HarnessToolAgentGroupsNeverPermit(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	v := withAgentGroups(t,
		harnessWithPolicies(t, now, false, groupHarnessPolicy("permit-trusted", "permit", "trusted")),
		[]any{agentGroups("agent-a", "trusted")})

	if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "deny" || d.ReasonCode != "no_matching_policy" {
		t.Fatalf("an agent group named only in a permit must not grant: %+v", d)
	}
}

func TestV2HarnessToolAgentGroupDenyUsesTheBundlesPrecedence(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	lowDeny := groupHarnessPolicy("deny-restricted", "deny", "restricted").(map[string]any)
	lowDeny["priority"] = 1
	v := withAgentGroups(t, harnessWithPolicies(t, now, true, lowDeny), []any{agentGroups("agent-a", "restricted")})

	// Same precedence as a deny on the user's own groups: under priority_desc
	// a higher-priority permit still wins, under deny_overrides the deny wins.
	if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "allow" || d.PolicyID != "harness-policy" {
		t.Fatalf("priority_desc decision = %+v", d)
	}
	v = setV2Precedence(t, v, "deny_overrides")
	if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "deny" || d.PolicyID != "deny-restricted" {
		t.Fatalf("deny_overrides decision = %+v", d)
	}
}

func TestV2HarnessToolAgentGroupsAreTakenAsListed(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	// The issuer flattens nesting: "contractors" holds "vendors", and the
	// agent's entry lists both. Contracts does no nesting of its own.
	listed := harnessWithPolicies(t, now, true, groupHarnessPolicy("deny-vendors", "deny", "vendors"))
	v := withAgentGroups(t, listed, []any{agentGroups("agent-a", "contractors", "vendors")})
	if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "deny" || d.PolicyID != "deny-vendors" {
		t.Fatalf("a listed nested group must deny: %+v", d)
	}

	unlisted := harnessWithPolicies(t, now, true, groupHarnessPolicy("deny-subvendors", "deny", "subvendors"))
	v = withAgentGroups(t, unlisted, []any{agentGroups("agent-a", "contractors", "vendors")})
	if d := v.EvaluateV2HarnessTool("github.review_pr", "agent-a", subject, now); d.Outcome != "allow" {
		t.Fatalf("a group the entry does not list must not match: %+v", d)
	}
}

// groupPlanDeny denies one capability of the plan test tool to a group.
func groupPlanDeny(id, capability, group string) any {
	return map[string]any{
		"policy_id": id, "name": id, "effect": "deny", "priority": 10,
		"scope":    map[string]any{"org_id": "org-v2", "workspace_id": "ws-v2"},
		"selector": map[string]any{"source_principal": "group:" + group, "source": "github", "connector_id": "conn-a", "tool": "github.review_pr", "capability": capability},
	}
}

func groupPlanPermit(id, capability, group string) any {
	p := v2Permit(id, capability).(map[string]any)
	p["selector"].(map[string]any)["source_principal"] = "group:" + group
	return p
}

func TestV2PlanDenyMatchesTheAgentsGroups(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	subject := &SessionSubject{UserID: "user-alice", Source: "discord", ExternalID: "ext-alice", Status: SubjectLinked}
	ops := v2TestPlanOps()
	base := v2ToolBundle(t, now, []any{v2Permit("p1", "pull_request.read"), v2Permit("p2", "check.read"), groupPlanDeny("deny-checks", "check.read", "restricted")})

	t.Run("user permitted, agent in a denied group: deny", func(t *testing.T) {
		v := withAgentGroups(t, base, []any{agentGroups("agent-a", "restricted")})
		if d := v.EvaluateV2Plan("github.review_pr", "agent-a", subject, ops, now); d.Outcome != "deny" || d.ReasonCode != "policy_deny" || d.PolicyID != "deny-checks" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("no memberships field: unchanged", func(t *testing.T) {
		v := withAgentGroups(t, base, nil)
		if d := v.EvaluateV2Plan("github.review_pr", "agent-a", subject, ops, now); d.Outcome != "allow" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("agent without an entry: unchanged", func(t *testing.T) {
		v := withAgentGroups(t, base, []any{agentGroups("agent-b", "restricted")})
		if d := v.EvaluateV2Plan("github.review_pr", "agent-a", subject, ops, now); d.Outcome != "allow" {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("agent group named only in a permit does not grant", func(t *testing.T) {
		v := withAgentGroups(t,
			v2ToolBundle(t, now, []any{groupPlanPermit("g1", "pull_request.read", "trusted"), groupPlanPermit("g2", "check.read", "trusted")}),
			[]any{agentGroups("agent-a", "trusted")})
		if d := v.EvaluateV2Plan("github.review_pr", "agent-a", subject, ops, now); d.Outcome != "deny" || d.ReasonCode != "no_matching_policy" {
			t.Fatalf("decision = %+v", d)
		}
	})
}
