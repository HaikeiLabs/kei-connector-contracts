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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	contractspb "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/contracts/v1"
)

// Options configures one drift run.
type Options struct {
	// ManifestPath is the path to connector-manifest.v1.json.
	ManifestPath string
	// RequestsDir holds per-connector request files <id>.json.
	RequestsDir string
	// Only restricts the run to one connector id (empty: all).
	Only string
	// Env is the environment to resolve KEI_SANDBOX_* credentials from.
	Env map[string]string
	// BaseURLs overrides a connector's manifest base_url by id (tests).
	BaseURLs map[string]string
	// Out receives the report lines.
	Out io.Writer
	// Require lists connector ids that must run: for these, a skip (no
	// credentials, no request file, no adapter) is an error, and an id
	// missing from the manifest is an error.
	Require []string
	// ReportDir, when set, receives one markdown file per failing op.
	ReportDir string
	// OpTimeout bounds each operation call (default 60s).
	OpTimeout time.Duration
}

// envPrefix is the prefix of the sandbox credential variables:
// KEI_SANDBOX_<CONNECTOR>_<FIELD>, e.g. KEI_SANDBOX_GITHUB_TOKEN.
const envPrefix = "KEI_SANDBOX_"

const skipNoCreds = "no sandbox credentials"

// Manifest is the subset of kei.connector-manifest/v1 the drift check needs.
type manifest struct {
	Connectors []manifestConnector `json:"connectors"`
}

type manifestConnector struct {
	ID           string            `json:"id"`
	BaseURL      string            `json:"base_url"`
	Connections  []manifestConnect `json:"connections"`
	Capabilities []struct {
		ID    string `json:"id"`
		Class string `json:"class"`
	} `json:"capabilities"`
}

type manifestConnect struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Engine names the engine a connection reaches (snowflake for the
	// database connector's key-pair connection); it scopes the env names.
	Engine      string          `json:"engine"`
	SetupFields []manifestField `json:"setup_fields"`
}

type manifestField struct {
	Name   string `json:"name"`
	Secret bool   `json:"secret"`
}

// requestFile is testenv/drift/<connector>.json: the safe READ operations to
// run against the sandbox.
type requestFile struct {
	Requests []requestSpec `json:"requests"`
}

type requestSpec struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

// credential is one resolved sandbox connection: everything needed to build
// a connection.HTTP, plus the raw values for redaction. Connection names the
// contract connection, which newHTTPConn builds from (header name, fixed
// headers); Kind is the manifest's, the fallback when the generated
// registry does not know the connection.
type credential struct {
	Connection string
	Kind       contractspb.ConnectionKind
	// Engine is the picked connection's engine (empty for most).
	Engine    string
	Value     string
	RawValues []string // every credential component, for redaction only
}

// secretEnvNames returns the environment names of every secret setup field
// in the manifest: KEI_SANDBOX_<CONNECTOR>_<FIELD>. Only these are
// credentials; the other KEI_SANDBOX_* variables name sandbox resources
// (owner, repo, team) and are neither redacted nor allowed as placeholders
// for credentials.
func secretEnvNames(m manifest) map[string]bool {
	names := map[string]bool{}
	for _, c := range m.Connectors {
		for _, conn := range c.Connections {
			for _, f := range conn.SetupFields {
				if f.Secret {
					names[credEnvName(c, conn, f)] = true
				}
			}
		}
	}
	return names
}

// collectCredentialValues gathers the values of every secret credential
// variable, plus any KEI_SANDBOX_* variable whose name looks like a
// credential (_TOKEN, _KEY, _SECRET, _PASSWORD) as a safety net, so the
// reporter can redact them. Resource values are not redacted: they are not
// secret, and redacting short values such as an issue number would mangle
// every line.
func collectCredentialValues(secrets map[string]bool, env map[string]string) []string {
	var vals []string
	for k, v := range env {
		if !strings.HasPrefix(k, envPrefix) || v == "" {
			continue
		}
		if secrets[k] || credentialLike(k) {
			vals = append(vals, v)
		}
	}
	return vals
}

func credentialLike(name string) bool {
	for _, suf := range []string{"_TOKEN", "_KEY", "_SECRET", "_PASSWORD"} {
		if strings.HasSuffix(name, suf) {
			return true
		}
	}
	return false
}

// Run executes the drift check and returns the process exit code: 0 when
// every run operation passed, 1 when any op drifted or errored or a required
// connector did not run.
func Run(ctx context.Context, o Options) int {
	raw, err := os.ReadFile(o.ManifestPath)
	if err != nil {
		fmt.Fprintf(o.Out, "drift: cannot read manifest: %v\n", err)
		return 1
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		fmt.Fprintf(o.Out, "drift: cannot parse manifest: %v\n", err)
		return 1
	}
	if o.OpTimeout <= 0 {
		o.OpTimeout = 60 * time.Second
	}

	secrets := secretEnvNames(m)
	rep := &reporter{out: o.Out, required: map[string]bool{}}
	rep.creds = collectCredentialValues(secrets, o.Env)
	for _, id := range o.Require {
		rep.required[id] = true
	}

	known := map[string]bool{}
	for _, c := range m.Connectors {
		known[c.ID] = true
		if o.Only != "" && c.ID != o.Only {
			continue
		}
		rep.begin(c.ID)
		runConnector(ctx, o, c, secrets, rep)
		rep.summary(c.ID)
	}
	for _, id := range o.Require {
		if !known[id] && (o.Only == "" || o.Only == id) {
			rep.connErr(id, "required connector not in manifest")
		}
	}
	fmt.Fprintf(o.Out, "drift: %d pass, %d drift, %d error, %d skip\n", rep.nPass, rep.nDrift, rep.nErrs, rep.nSkips)
	if err := writeReports(o.ReportDir, rep.fails); err != nil {
		fmt.Fprintf(o.Out, "drift: cannot write report: %v\n", err)
		return 1
	}
	if rep.failed {
		return 1
	}
	return 0
}

func runConnector(ctx context.Context, o Options, c manifestConnector, secrets map[string]bool, rep *reporter) {
	// The request file names the safe READ operations for this connector.
	raw, err := os.ReadFile(o.RequestsDir + "/" + c.ID + ".json")
	if err != nil {
		rep.skip(c.ID, fmt.Sprintf("no request file testenv/drift/%s.json", c.ID))
		return
	}
	var rf requestFile
	if err := json.Unmarshal(raw, &rf); err != nil {
		rep.skip(c.ID, fmt.Sprintf("unparsable request file: %v", err))
		return
	}
	if len(rf.Requests) == 0 {
		rep.skip(c.ID, "empty request file")
		return
	}

	adapter, ok := adapters[c.ID]
	if !ok {
		rep.skip(c.ID, "no drift adapter")
		return
	}

	cred, ok := pickCredential(c, o.Env)
	if !ok {
		rep.skip(c.ID, skipNoCreds)
		return
	}

	base := c.BaseURL
	if override, ok := o.BaseURLs[c.ID]; ok {
		base = override
	}

	capture := &bodyCapture{base: http.DefaultTransport}
	client := &http.Client{Transport: capture}
	env := adapterEnv{
		ctx:       ctx,
		connID:    c.ID,
		base:      base,
		cred:      cred,
		client:    client,
		capture:   capture,
		requests:  rf.Requests,
		rep:       rep,
		env:       o.Env,
		secrets:   secrets,
		opTimeout: o.OpTimeout,
	}
	adapter(env)
}

// pickCredential resolves the first connection of the connector whose secret
// setup fields are all present in the environment. The credential value is
// assembled per connection kind: bearer/header fields are the single secret
// value, basic is "user:password" in setup_fields order.
func pickCredential(c manifestConnector, env map[string]string) (credential, bool) {
	for _, conn := range c.Connections {
		var fields []string
		complete := true
		for _, f := range conn.SetupFields {
			if !f.Secret {
				continue
			}
			v := env[credEnvName(c, conn, f)]
			if v == "" {
				complete = false
				break
			}
			fields = append(fields, v)
		}
		if !complete || len(fields) == 0 {
			continue
		}
		var value string
		switch conn.Kind {
		case "http_bearer", "http_header":
			value = fields[0]
		case "http_basic":
			value = strings.Join(fields, ":")
		case "key_pair_jwt":
			// One secret document (the key pair); the adapter mints the JWT.
			if len(fields) != 1 {
				continue
			}
			value = fields[0]
		default:
			continue
		}
		return credential{
			Connection: conn.Name,
			Kind:       kindEnum(conn.Kind),
			Engine:     conn.Engine,
			Value:      value,
			RawValues:  fields,
		}, true
	}
	return credential{}, false
}

// credEnvName is the environment name of one secret setup field:
// KEI_SANDBOX_<CONNECTOR>_<FIELD>, except that a connection naming an engine
// uses the engine instead of the connector id. The database connector's
// snowflake_key_pair connection therefore reads KEI_SANDBOX_SNOWFLAKE_KEY_PAIR,
// not KEI_SANDBOX_DATABASE_KEY_PAIR.
func credEnvName(c manifestConnector, conn manifestConnect, f manifestField) string {
	scope := c.ID
	if conn.Engine != "" {
		scope = conn.Engine
	}
	return envPrefix + envName(scope) + "_" + envName(f.Name)
}

// envName maps an id or field name to its environment-variable form:
// letters and digits only, upper-cased, dashes to underscores.
func envName(s string) string {
	return strings.ToUpper(strings.ReplaceAll(s, "-", "_"))
}

func kindEnum(kind string) contractspb.ConnectionKind {
	switch kind {
	case "http_header":
		return contractspb.ConnectionKind_CONNECTION_KIND_HTTP_HEADER
	case "http_basic":
		return contractspb.ConnectionKind_CONNECTION_KIND_HTTP_BASIC
	case "key_pair_jwt":
		return contractspb.ConnectionKind_CONNECTION_KIND_KEY_PAIR_JWT
	default:
		return contractspb.ConnectionKind_CONNECTION_KIND_HTTP_BEARER
	}
}

// reporter writes one line per outcome and counts them, in total and per
// connector. Every line goes through redact so a credential value can never
// reach the output.
type reporter struct {
	out                          io.Writer
	creds                        []string
	required                     map[string]bool
	nPass, nDrift, nErrs, nSkips int
	failed                       bool
	fails                        []failure

	cur        counts
	skipReason string
}

type counts struct{ pass, drift, errs, skips int }

func (r *reporter) line(format string, a ...any) {
	fmt.Fprintln(r.out, redact(fmt.Sprintf(format, a...), r.creds))
}

func (r *reporter) begin(conn string) {
	r.cur = counts{}
	r.skipReason = ""
}

// summary writes the per-connector line, so a run that skipped a connector
// says so next to it instead of hiding it in the total.
func (r *reporter) summary(conn string) {
	c := r.cur
	status := "ok"
	switch {
	case c.errs > 0:
		status = "error"
	case c.drift > 0:
		status = "drift"
	case c.pass == 0 && r.skipReason != "":
		status = "skipped: " + r.skipReason
	case c.pass == 0:
		status = "skipped"
	}
	r.line("drift[%s]: %d pass, %d drift, %d error, %d skip (%s)", conn, c.pass, c.drift, c.errs, c.skips, status)
}

func (r *reporter) pass(conn, op string) {
	r.nPass++
	r.cur.pass++
	r.line("PASS %s", op)
}

func (r *reporter) drift(conn, op string, fs []finding) {
	r.nDrift++
	r.cur.drift++
	r.failed = true
	for _, f := range fs {
		r.line("DRIFT %s: %s", op, f)
	}
	r.fails = append(r.fails, failure{Conn: conn, Op: op, Drift: fs})
}

func (r *reporter) err(conn, op string, err error) {
	r.nErrs++
	r.cur.errs++
	r.failed = true
	msg := redact(err.Error(), r.creds)
	r.line("ERROR %s: %s", op, msg)
	r.fails = append(r.fails, failure{Conn: conn, Op: op, ErrorMsg: msg})
}

// connErr is a connector-level error, reported under <connector>.sandbox.
func (r *reporter) connErr(conn, why string) {
	r.nErrs++
	r.cur.errs++
	r.failed = true
	msg := redact(why, r.creds)
	r.line("ERROR %s: %s", conn, msg)
	r.fails = append(r.fails, failure{Conn: conn, Op: conn + ".sandbox", ErrorMsg: msg})
}

// skip records a connector or op that did not run. For a required
// connector it is an error instead: a check that skips must not look green.
func (r *reporter) skip(conn, why string) {
	if r.required[conn] {
		r.connErr(conn, why+" (required)")
		return
	}
	r.nSkips++
	r.cur.skips++
	if r.skipReason == "" {
		r.skipReason = why
	}
	r.line("SKIP %s: %s", conn, why)
}

// redact replaces every known credential value in s with "[redacted]".
func redact(s string, creds []string) string {
	for _, c := range creds {
		if c != "" {
			s = strings.ReplaceAll(s, c, "[redacted]")
		}
	}
	return s
}
