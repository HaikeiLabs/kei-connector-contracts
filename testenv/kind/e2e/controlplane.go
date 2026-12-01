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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// BundleContentType is the media type of a v2 policy bundle response.
const BundleContentType = "application/vnd.kei.policy-bundle.v2+json"

// ControlPlaneOptions configures the fake control plane.
type ControlPlaneOptions struct {
	// GitHubToken is the sandbox token the identity-service route releases
	// for the github connector. Empty answers NOT_CONNECTED.
	GitHubToken string
}

// FakeControlPlane is a loopback stand-in for the Kei control plane and the
// identity service: runtime identity, heartbeats, the v2 policy bundle, the
// external credential ref list, an empty credential delivery queue, and the
// github connector credential release. It authenticates the runtime token
// and validates nothing else; the e2e owns the assertions.
type FakeControlPlane struct {
	server *httptest.Server
	opts   ControlPlaneOptions
	bundle []byte

	mu             sync.Mutex
	heartbeats     int
	githubResolves int
	unhandled      []string
}

// NewFakeControlPlane starts the fake on 127.0.0.1 with a freshly issued
// Bundle.
func NewFakeControlPlane(opts ControlPlaneOptions) *FakeControlPlane {
	f := &FakeControlPlane{opts: opts, bundle: Bundle(time.Now())}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

// URL is the base URL for KEI_RUNTIME_CONTROL_PLANE_URL.
func (f *FakeControlPlane) URL() string { return f.server.URL }

// Close shuts the fake down.
func (f *FakeControlPlane) Close() { f.server.Close() }

// HeartbeatCount is the number of heartbeats received.
func (f *FakeControlPlane) HeartbeatCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heartbeats
}

// GitHubResolves is the number of github credential releases served.
func (f *FakeControlPlane) GitHubResolves() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.githubResolves
}

// Unhandled lists the "METHOD path" of every request the fake did not serve,
// so an e2e failure can name a route a newer kei-proxy started calling.
func (f *FakeControlPlane) Unhandled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.unhandled...)
}

func (f *FakeControlPlane) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Authorization") != "Bearer "+RuntimeToken {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]string{"code": "invalid_runtime_token"}})
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/whoami":
		writeJSON(w, http.StatusOK, map[string]any{
			"id": InstallationID, "org_id": OrgID, "workspace_id": WorkspaceID, "agent_id": AgentID,
			"platform": "cli", "status": "active", "binding_status": "verified",
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/runtime:heartbeat":
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		f.mu.Lock()
		f.heartbeats++
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
	case (r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/policy-bundles/current") ||
		(r.Method == http.MethodPost && r.URL.Path == "/api/v1/runtime/policy-bundles/current:refresh"):
		sum := sha256.Sum256(f.bundle)
		etag := "sha256:" + hex.EncodeToString(sum[:])
		if r.Header.Get("If-None-Match") == `"`+etag+`"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", BundleContentType)
		w.Header().Set("ETag", `"`+etag+`"`)
		w.Header().Set("Kei-Policy-Bundle-Version", "1")
		_, _ = w.Write(f.bundle)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/external-credential-refs":
		writeJSON(w, http.StatusOK, map[string]any{"external_credential_refs": []any{map[string]any{
			"connector_id": PostgresConnectorID, "field": PostgresField, "credential_ref": PostgresSecretName, "status": "active",
		}}})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/model-profiles/assigned":
		// The e2e agent has no model profile.
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]string{"code": "model_profile_not_assigned"}})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/runtime/credential-delivery:claim":
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/connectorCredentials:resolve":
		writeJSON(w, http.StatusOK, map[string]any{"credentials": []any{}})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/connectorCredentials/"+GitHubConnectorID+":resolve":
		f.resolveGitHub(w, r)
	default:
		f.mu.Lock()
		f.unhandled = append(f.unhandled, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		http.Error(w, "fake control plane: unsupported route", http.StatusNotImplemented)
	}
}

func (f *FakeControlPlane) resolveGitHub(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Resource string `json:"resource"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	if strings.TrimSpace(f.opts.GitHubToken) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"connector_id": GitHubConnectorID, "failure": map[string]any{"reason": "NOT_CONNECTED"}})
		return
	}
	f.mu.Lock()
	f.githubResolves++
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"connector_id": GitHubConnectorID, "issuer": "https://github.com", "resource": body.Resource, "account_model": "shared",
		"credential": map[string]any{
			"access_token": f.opts.GitHubToken, "token_type": "Bearer",
			"expire_time": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
