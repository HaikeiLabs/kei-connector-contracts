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
	"os"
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

	w         io.Writer
	secrets   []string
	resources map[string]string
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

// ResourcesSecret is the AWS Secrets Manager secret whose JSON keys are the
// seeded resource ids drift reads (docs/sandboxes.md).
const ResourcesSecret = "kei/ci/connector-sandbox/resources"

const resourcesMarker = "resources JSON for " + ResourcesSecret + ":"

// Resource records a seeded resource id under its drift variable name. The
// ids are printed as one JSON object by Summary.
func (r *Report) Resource(name, value string) {
	if r.resources == nil {
		r.resources = map[string]string{}
	}
	r.resources[name] = value
}

// Pending prints a note for a resource whose value does not exist yet
// (dry-run, or a workflow run Actions has not started). It is left out of
// the JSON so a wrong value is never stored.
func (r *Report) Pending(name, reason string) {
	r.printf("# %s not set: %s", name, reason)
}

// Resources returns a copy of the recorded resource ids.
func (r *Report) Resources() map[string]string {
	out := make(map[string]string, len(r.resources))
	for k, v := range r.resources {
		out[k] = v
	}
	return out
}

// ParseResources extracts the resources JSON object Summary printed in out.
func ParseResources(out string) (map[string]string, error) {
	_, rest, ok := strings.Cut(out, resourcesMarker+"\n")
	if !ok {
		return nil, fmt.Errorf("no %q block in output", resourcesMarker)
	}
	var m map[string]string
	if err := json.NewDecoder(strings.NewReader(rest)).Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// Fail prints a redacted error line.
func (r *Report) Fail(tool string, err error) {
	r.printf("%s: error: %v", tool, err)
}

// Summary prints the final counts and then the resources JSON object, the
// last thing in the output.
func (r *Report) Summary(tool string) {
	if r.DryRun {
		r.printf("%s: dry-run, %d exist, %d would be created, nothing written", tool, r.Existing, r.Planned)
	} else {
		r.printf("%s: %d exist, %d created", tool, r.Existing, r.Created)
	}
	r.printf("%s", resourcesMarker)
	b, _ := json.MarshalIndent(r.Resources(), "", "  ")
	r.printf("%s", b)
}

// WriteResources writes the report's resources JSON object to path (no-op
// for an empty path), so the github and linear outputs can be merged with
// jq -s add. The ids are not credentials; the file is still owner-only.
func WriteResources(path string, r *Report) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(r.Resources(), "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}
