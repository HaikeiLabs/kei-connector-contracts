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
	"io"
	"net/http"
	"strings"
	"testing"
)

func cpDo(t *testing.T, method, url, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+RuntimeToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func TestFakeControlPlaneServesTheRuntimeRoutes(t *testing.T) {
	cp := NewFakeControlPlane(ControlPlaneOptions{GitHubToken: "fake-token-for-unit-test"})
	t.Cleanup(cp.Close)

	resp, body := cpDo(t, http.MethodGet, cp.URL()+"/api/v1/runtime/whoami", "")
	var who struct {
		ID, OrgID, WorkspaceID, AgentID, Status, BindingStatus string
	}
	_ = json.Unmarshal([]byte(strings.NewReplacer("org_id", "OrgID", "workspace_id", "WorkspaceID", "agent_id", "AgentID", "binding_status", "BindingStatus").Replace(body)), &who)
	if resp.StatusCode != http.StatusOK || who.ID != InstallationID || who.AgentID != AgentID || who.Status != "active" || who.BindingStatus != "verified" {
		t.Fatalf("whoami = %d %s", resp.StatusCode, body)
	}

	resp, body = cpDo(t, http.MethodGet, cp.URL()+"/api/v1/runtime/policy-bundles/current", "")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != BundleContentType || !strings.Contains(body, "kei.policy-bundle/v2") || resp.Header.Get("ETag") == "" {
		t.Fatalf("bundle = %d %q %.80s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}

	resp, body = cpDo(t, http.MethodGet, cp.URL()+"/api/v1/runtime/external-credential-refs", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, PostgresConnectorID) || !strings.Contains(body, PostgresSecretName) {
		t.Fatalf("external refs = %d %s", resp.StatusCode, body)
	}

	resp, _ = cpDo(t, http.MethodPost, cp.URL()+"/api/v1/runtime/credential-delivery:claim", "{}")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("claim = %d, want 204 (no Kei-delivered secrets)", resp.StatusCode)
	}

	resp, _ = cpDo(t, http.MethodPost, cp.URL()+"/api/v1/runtime:heartbeat", "{}")
	if resp.StatusCode/100 != 2 || cp.HeartbeatCount() != 1 {
		t.Fatalf("heartbeat = %d count=%d", resp.StatusCode, cp.HeartbeatCount())
	}

	resp, body = cpDo(t, http.MethodPost, cp.URL()+"/api/v1/connectorCredentials/"+GitHubConnectorID+":resolve", `{"resource":"repos/o/r"}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "fake-token-for-unit-test") || !strings.Contains(body, "expire_time") {
		t.Fatalf("github resolve = %d %s", resp.StatusCode, body)
	}
	if cp.GitHubResolves() != 1 {
		t.Fatalf("GitHubResolves = %d, want 1", cp.GitHubResolves())
	}

	resp, _ = cpDo(t, http.MethodGet, cp.URL()+"/api/v1/not-a-route", "")
	if resp.StatusCode != http.StatusNotImplemented || len(cp.Unhandled()) != 1 {
		t.Fatalf("unknown route = %d unhandled=%v", resp.StatusCode, cp.Unhandled())
	}
}

func TestFakeControlPlaneWithoutGitHubTokenReportsNotConnected(t *testing.T) {
	cp := NewFakeControlPlane(ControlPlaneOptions{})
	t.Cleanup(cp.Close)
	resp, body := cpDo(t, http.MethodPost, cp.URL()+"/api/v1/connectorCredentials/"+GitHubConnectorID+":resolve", "{}")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "NOT_CONNECTED") || strings.Contains(body, "access_token") {
		t.Fatalf("resolve without token = %d %s", resp.StatusCode, body)
	}
}

func TestFakeControlPlaneRejectsAWrongRuntimeToken(t *testing.T) {
	cp := NewFakeControlPlane(ControlPlaneOptions{})
	t.Cleanup(cp.Close)
	req, _ := http.NewRequest(http.MethodGet, cp.URL()+"/api/v1/runtime/whoami", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d, want 401", resp.StatusCode)
	}
}
