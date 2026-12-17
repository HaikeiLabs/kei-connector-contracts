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
	"reflect"
	"testing"
	"time"
)

func agentGroupMembershipsDoc(t *testing.T, now time.Time, memberships any) []byte {
	t.Helper()
	doc := v2BundleDoc(now)
	if memberships != nil {
		doc["agent_group_memberships"] = memberships
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func acceptAnyV2Schema(t *testing.T) {
	t.Helper()
	SetV2SchemaValidator(func([]byte) error { return nil })
	t.Cleanup(func() { SetV2SchemaValidator(nil) })
}

func TestV2BundleDecodesAgentGroupMemberships(t *testing.T) {
	acceptAnyV2Schema(t)
	now := time.Now().UTC()
	raw := agentGroupMembershipsDoc(t, now, []any{
		map[string]any{"agent_id": "agent-1", "groups": []string{"contractors", "restricted"}},
		map[string]any{"agent_id": "agent-2", "groups": []string{}},
	})

	v, err := ValidateV2(raw, v2Installation, v2Org, v2Workspace, 1, now)
	if err != nil {
		t.Fatalf("bundle with agent_group_memberships: %v", err)
	}
	want := []AgentGroupMembership{
		{AgentID: "agent-1", Groups: []string{"contractors", "restricted"}},
		{AgentID: "agent-2", Groups: []string{}},
	}
	if got := v.Payload.AgentGroupMemberships; !reflect.DeepEqual(got, want) {
		t.Fatalf("AgentGroupMemberships = %#v, want %#v", got, want)
	}
}

func TestV2BundleWithoutAgentGroupMembershipsDecodesUnchanged(t *testing.T) {
	acceptAnyV2Schema(t)
	now := time.Now().UTC()

	v, err := ValidateV2(agentGroupMembershipsDoc(t, now, nil), v2Installation, v2Org, v2Workspace, 1, now)
	if err != nil {
		t.Fatalf("bundle without agent_group_memberships: %v", err)
	}
	if v.Payload.AgentGroupMemberships != nil {
		t.Fatalf("absent field must decode to nil, got %#v", v.Payload.AgentGroupMemberships)
	}
	if len(v.Payload.Identities) != 1 || v.Payload.Identities[0].UserID != "user-alice" {
		t.Fatalf("identities = %+v", v.Payload.Identities)
	}
}

func TestV2BundleEmptyAgentGroupMembershipsDecodes(t *testing.T) {
	acceptAnyV2Schema(t)
	now := time.Now().UTC()

	v, err := ValidateV2(agentGroupMembershipsDoc(t, now, []any{}), v2Installation, v2Org, v2Workspace, 1, now)
	if err != nil {
		t.Fatalf("bundle with empty agent_group_memberships: %v", err)
	}
	if v.Payload.AgentGroupMemberships == nil || len(v.Payload.AgentGroupMemberships) != 0 {
		t.Fatalf("an empty list must decode to an empty, non-nil slice, got %#v", v.Payload.AgentGroupMemberships)
	}
}

func TestV2BundleRejectsUnknownFieldInAgentGroupMembership(t *testing.T) {
	acceptAnyV2Schema(t)
	now := time.Now().UTC()
	raw := agentGroupMembershipsDoc(t, now, []any{
		map[string]any{"agent_id": "agent-1", "groups": []string{"restricted"}, "permits": true},
	})

	if _, err := ValidateV2(raw, v2Installation, v2Org, v2Workspace, 1, now); err == nil {
		t.Fatal("an unknown field inside an agent group membership must be rejected")
	}
}

func TestAgentGroupMembershipsRoundTripOmitsAbsentField(t *testing.T) {
	out, err := json.Marshal(Payload{})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["agent_group_memberships"]; ok {
		t.Fatal("a payload without memberships must not encode agent_group_memberships")
	}
}
