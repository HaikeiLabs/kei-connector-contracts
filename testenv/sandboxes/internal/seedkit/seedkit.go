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

// Package seedkit holds what every sandbox seed tool shares: a minimal JSON
// HTTP client and a report that plans in dry-run mode and redacts secrets.
package seedkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Client is a minimal JSON-over-HTTP client. Header is sent on every request
// (authentication, API version).
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Header  http.Header
}

// Do sends in (when non-nil) as a JSON body to BaseURL+path and decodes a 2xx
// JSON response into out (when non-nil). A 404 is returned as a status with a
// nil error, because "missing" is what the seed tools check for; any other
// non-2xx status is an error.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return 0, err
	}
	for k, vs := range c.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, truncate(raw, 300))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: decode response: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

func truncate(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// Report prints one line per seeded resource. In dry-run mode Create plans
// instead of approving the write. Every line is passed through a redaction of
// the given secrets as a safety net: the tools never print a credential on
// purpose.
type Report struct {
	DryRun                     bool
	Existing, Created, Planned int

	w       io.Writer
	secrets []string
}

// NewReport returns a report writing to w that redacts every non-empty secret.
func NewReport(w io.Writer, dryRun bool, secrets ...string) *Report {
	r := &Report{DryRun: dryRun, w: w}
	for _, s := range secrets {
		if s != "" {
			r.secrets = append(r.secrets, s)
		}
	}
	return r
}

func (r *Report) printf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	for _, s := range r.secrets {
		line = strings.ReplaceAll(line, s, "[REDACTED]")
	}
	fmt.Fprintln(r.w, line)
}

// Exists records a resource that is already present.
func (r *Report) Exists(kind, name string) {
	r.Existing++
	r.printf("exists %s %s", kind, name)
}

// Create records a missing resource and reports whether the caller should
// write it: false in dry-run mode.
func (r *Report) Create(kind, name string) bool {
	if r.DryRun {
		r.Planned++
		r.printf("would create %s %s", kind, name)
		return false
	}
	r.Created++
	r.printf("create %s %s", kind, name)
	return true
}

// Output prints a KEY=value line for a resource identifier the owner stores
// as a repository secret (see docs/sandboxes.md).
func (r *Report) Output(key, value string) {
	r.printf("%s=%s", key, value)
}

// Fail prints a redacted error line.
func (r *Report) Fail(tool string, err error) {
	r.printf("%s: error: %v", tool, err)
}

// Summary prints the final counts.
func (r *Report) Summary(tool string) {
	if r.DryRun {
		r.printf("%s: dry-run, %d exist, %d would be created, nothing written", tool, r.Existing, r.Planned)
		return
	}
	r.printf("%s: %d exist, %d created", tool, r.Existing, r.Created)
}
