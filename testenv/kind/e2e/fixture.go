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
	"encoding/json"
	"fmt"
	"time"
)

// The audience of the fake control plane and the bundle it serves.
const (
	InstallationID = "inst-kind-e2e"
	OrgID          = "org-kind-e2e"
	WorkspaceID    = "ws-kind-e2e"
	AgentID        = "agent-kind-e2e"
	// RuntimeToken is the fake runtime credential the fake control plane
	// accepts. It is not a Kei credential and authorizes nothing elsewhere;
	// kei-proxy only requires the kh_live_ prefix.
	RuntimeToken = "kh_live_kind_e2e_fake_not_a_credential"
)

// Connector descriptors (UUIDs, as the runtime's credential index requires).
const (
	PostgresConnectorID = "00000000-0000-4000-8000-00000000e2e1"
	GitHubConnectorID   = "00000000-0000-4000-8000-00000000e2e2"

	// SecretsBackend is the runtime secret store kind (LocalStack stands in).
	SecretsBackend = "aws-secrets-manager"
	// PostgresSecretName is the customer-held secret (in LocalStack) the
	// postgres connector's external credential_ref names. Its value is the
	// read-only DSN (testenv/kind/manifests/localstack-init.sh).
	PostgresSecretName = "kei-e2e/connectors/postgres/dsn"
	PostgresField      = "dsn"
	PostgresCapability = "query.run"
	GitHubCapability   = "repository.read"
)

// Harness tools registered in the bundle (harness_executor routes).
const (
	// ToolPGQuery is permitted to the members group and names the postgres
	// connector, so a release returns the DSN.
	ToolPGQuery = "pg_query"
	// ToolPGPeek is permitted to the members group by a tool-only policy (no
	// connector_id): authorize allows, release denies connector_not_named.
	ToolPGPeek = "pg_peek"
	// ToolPGAdmin is registered but no policy permits it.
	ToolPGAdmin = "pg_admin"
	// ToolGitHubRepo is permitted to the members group and names the github
	// connector.
	ToolGitHubRepo = "github_get_repo"
)

// MembersGroup is the group the permits name.
const MembersGroup = "kind-e2e-members"

// IdentitySource is the session source of both linked identities.
const IdentitySource = "e2e"

// Principal is one linked identity in the bundle.
type Principal struct {
	ExternalID string
	UserID     string
	Groups     []string
}

var (
	// Member is in MembersGroup.
	Member = Principal{ExternalID: "ext-member", UserID: "u-member", Groups: []string{MembersGroup}}
	// NonMember is a linked workspace identity outside MembersGroup.
	NonMember = Principal{ExternalID: "ext-nonmember", UserID: "u-nonmember", Groups: []string{}}
)

// Subject is the audit invoking_subject of p.
func (p Principal) Subject() string { return "user:" + p.UserID }

// Bundle returns the hand-built kei.policy-bundle/v2 document the fake
// control plane serves, issued at now and valid for 12 hours.
func Bundle(now time.Time) []byte {
	now = now.UTC()
	scope := map[string]any{"org_id": OrgID, "workspace_id": WorkspaceID, "agent_id": AgentID}
	tool := func(name string) map[string]any {
		return map[string]any{
			"name": name, "source": IdentitySource, "operation_class": "read",
			"route": map[string]any{"harness_executor": map[string]any{"executor": IdentitySource, "registration": name}},
		}
	}
	permit := func(id, toolName string, connector map[string]any) map[string]any {
		selector := map[string]any{"source_principal": "group:" + MembersGroup, "source": IdentitySource, "tool": toolName}
		for k, v := range connector {
			selector[k] = v
		}
		return map[string]any{"policy_id": id, "name": id, "effect": "permit", "priority": 100, "scope": scope, "selector": selector}
	}
	identity := func(p Principal) map[string]any {
		return map[string]any{
			"source": IdentitySource, "external_id": p.ExternalID, "user_id": p.UserID, "status": "linked",
			"groups": p.Groups, "subject_token": "kind-e2e-subject-" + p.UserID,
		}
	}
	doc := map[string]any{
		"schema": "kei.policy-bundle/v2", "bundle_id": "kind-e2e-bundle", "bundle_version": 1, "policy_revision": 1,
		"issuer":    "kei-policy-catalog",
		"audience":  map[string]any{"installation_id": InstallationID, "org_id": OrgID, "workspace_id": WorkspaceID},
		"issued_at": now.Format(time.RFC3339Nano), "not_after": now.Add(12 * time.Hour).Format(time.RFC3339Nano),
		"refresh":            map[string]any{"poll_interval_seconds": 60, "stale_after_seconds": 300},
		"subject_resolution": map[string]any{"mode": "bundle", "max_cache_seconds": 0},
		"policy_set": map[string]any{
			"schema": "kei.policy-set/v2", "org_id": OrgID, "workspace_id": WorkspaceID, "match_semantics": "kei.match/v2",
			"evaluation": map[string]any{"precedence": []string{"priority_desc", "deny_before_permit", "policy_id_asc"}, "checks": "per_capability_first_match_and", "default": "deny"},
			"tools":      []any{tool(ToolPGQuery), tool(ToolPGPeek), tool(ToolPGAdmin), tool(ToolGitHubRepo)},
			"checks":     []any{},
			"tool_policies": []any{
				permit("pol-kind-e2e-pg-query", ToolPGQuery, map[string]any{"connector_id": PostgresConnectorID, "capability": PostgresCapability, "resource_id": "*"}),
				permit("pol-kind-e2e-pg-peek", ToolPGPeek, nil),
				permit("pol-kind-e2e-github", ToolGitHubRepo, map[string]any{"connector_id": GitHubConnectorID, "capability": GitHubCapability, "resource_id": "*"}),
			},
			"harness_match_semantics": "kei.harness-match/v1", "harness_policies": []any{},
			"connectors": []any{
				map[string]any{
					"id": PostgresConnectorID, "name": "kind-e2e-postgres", "provider": "postgres", "kind": "database",
					"credential_source": "opaque_ref", "account_model": "shared",
					"credential_ref": "kei://connectors/" + PostgresConnectorID + "/" + PostgresField, "credential_backend": SecretsBackend,
					"capabilities": []any{map[string]any{"name": PostgresCapability, "mutating": false}},
				},
				map[string]any{
					"id": GitHubConnectorID, "provider": "github", "credential_source": "oauth", "account_model": "shared",
					"capabilities": []any{map[string]any{"name": GitHubCapability, "mutating": false}},
				},
			},
		},
		"agent_connector_bindings": []any{
			map[string]any{"agent_id": AgentID, "connector_id": PostgresConnectorID, "capabilities": []string{PostgresCapability}},
			map[string]any{"agent_id": AgentID, "connector_id": GitHubConnectorID, "capabilities": []string{GitHubCapability}},
		},
		"identities": []any{identity(Member), identity(NonMember)},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(fmt.Sprintf("kind e2e: marshal bundle: %v", err))
	}
	return raw
}
