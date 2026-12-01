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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Harness is the harness side of kei-proxy's owner-only Unix socket: it opens
// named sessions, asks for decisions and releases credentials, as an
// agentware harness does.
type Harness struct {
	client *http.Client
	token  string
}

// NewHarness returns a client for the kei-proxy socket at socketPath that
// authenticates with the runtime token.
func NewHarness(socketPath, token string) *Harness {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &Harness{
		token: token,
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socketPath)
			},
		}},
	}
}

// Connector names the connector and capability of an exact-target request.
type Connector struct {
	ConnectorID string `json:"connector_id"`
	Capability  string `json:"capability"`
}

// AuthorizeRequest is a kei.authorize-request/v1 for a harness tool.
type AuthorizeRequest struct {
	Schema    string     `json:"schema"`
	Tool      string     `json:"tool"`
	Connector *Connector `json:"connector,omitempty"`
	Resource  string     `json:"resource,omitempty"`
}

// AuthorizeResponse is the part of kei.authorize-response/v1 the e2e reads.
type AuthorizeResponse struct {
	Schema     string `json:"schema"`
	Decision   string `json:"decision"`
	ReasonCode string `json:"reason_code"`
}

// ReleaseRequest is a kei.credential-release-request/v1.
type ReleaseRequest struct {
	Schema    string     `json:"schema"`
	Tool      string     `json:"tool"`
	Connector *Connector `json:"connector,omitempty"`
	Resource  string     `json:"resource"`
}

// ReleaseResponse is a kei.credential-release-response/v1.
type ReleaseResponse struct {
	Schema     string `json:"schema"`
	Decision   string `json:"decision"`
	ReasonCode string `json:"reason_code"`
	Credential *struct {
		AccessToken  string `json:"access_token"`
		ConnectorID  string `json:"connector_id"`
		AccountModel string `json:"account_model"`
		ExpiresAt    string `json:"expires_at"`
	} `json:"credential"`
}

// Secret is the released credential value, or "" when none was released.
func (r ReleaseResponse) Secret() string {
	if r.Credential == nil {
		return ""
	}
	return r.Credential.AccessToken
}

// Ready reports whether GET /readyz answers 200.
func (h *Harness) Ready(ctx context.Context) bool {
	status, _, err := h.do(ctx, http.MethodGet, "/readyz", "", nil, nil)
	return err == nil && status == http.StatusOK
}

// OpenSession opens a named kei.session/v2 for a linked identity and returns
// its session ID.
func (h *Harness) OpenSession(ctx context.Context, source, externalID string) (string, error) {
	var out struct {
		SessionID string `json:"session_id"`
	}
	body := map[string]string{"schema": "kei.session/v2", "source": source, "external_id": externalID}
	status, raw, err := h.do(ctx, http.MethodPut, "/v1/session", "", body, &out)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated && status != http.StatusOK || out.SessionID == "" {
		return "", fmt.Errorf("PUT /v1/session = %d %s", status, raw)
	}
	return out.SessionID, nil
}

// CloseSession ends a named session.
func (h *Harness) CloseSession(ctx context.Context, session string) error {
	status, raw, err := h.do(ctx, http.MethodDelete, "/v1/session", session, nil, nil)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return fmt.Errorf("DELETE /v1/session = %d %s", status, raw)
	}
	return nil
}

// Authorize asks for a decision in session.
func (h *Harness) Authorize(ctx context.Context, session string, req AuthorizeRequest) (AuthorizeResponse, error) {
	req.Schema = "kei.authorize-request/v1"
	var out AuthorizeResponse
	_, _, err := h.do(ctx, http.MethodPost, "/v1/authorize", session, req, &out)
	return out, err
}

// Release asks for the connector credential in session.
func (h *Harness) Release(ctx context.Context, session string, req ReleaseRequest) (ReleaseResponse, error) {
	req.Schema = "kei.credential-release-request/v1"
	var out ReleaseResponse
	_, _, err := h.do(ctx, http.MethodPost, "/v1/credentials:release", session, req, &out)
	return out, err
}

// do sends one request. The raw body it returns is for error messages about
// session and readiness calls only; it is never returned for a release.
func (h *Harness) do(ctx context.Context, method, path, session string, in, out any) (int, string, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, "", err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://kei-proxy"+path, body)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if session != "" {
		req.Header.Set("X-Kei-Session", session)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, "", err
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, "", fmt.Errorf("%s %s: decode %d response: %w", method, path, resp.StatusCode, err)
		}
	}
	if path == "/v1/credentials:release" {
		return resp.StatusCode, "", nil
	}
	return resp.StatusCode, string(raw), nil
}
