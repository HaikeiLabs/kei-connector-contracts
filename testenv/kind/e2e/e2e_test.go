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
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connection"
	databasev1 "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1/databaseops"
	githubv1 "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/github/v1"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/github/v1/githubops"
	contractspb "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/contracts/v1"
	_ "github.com/lib/pq"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// Resources the exact-target requests name.
const (
	pgResource = "testenv"
	// The row ids the typed query reads: id 10 has a NULL handle, and
	// 9007199254740993 is above 2^53 (testenv/seed/postgres.sql).
	bigAccountID = "9007199254740993"
)

// e2eEnv is the live environment, or a skip.
type e2eEnv struct {
	proxy   ProxyConfig
	cp      *FakeControlPlane
	harness *Harness
	daemon  *Daemon
	github  githubSandbox
}

type githubSandbox struct {
	token, owner, repo string
	// released is the token the fake identity service releases: the
	// sandbox token, or a placeholder when it is unset.
	released string
}

// missing names the unset sandbox variables.
func (g githubSandbox) missing() []string {
	var out []string
	for _, v := range []struct{ name, value string }{
		{"KEI_SANDBOX_GITHUB_TOKEN", g.token}, {"KEI_SANDBOX_GITHUB_OWNER", g.owner}, {"KEI_SANDBOX_GITHUB_REPO", g.repo},
	} {
		if v.value == "" {
			out = append(out, v.name)
		}
	}
	return out
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func startE2E(t *testing.T) *e2eEnv {
	t.Helper()
	if os.Getenv("KIND_E2E") != "1" {
		t.Skip("kind e2e: set KIND_E2E=1 with the kind cluster up (make -C testenv/kind e2e); see docs/e2e.md")
	}
	bin := os.Getenv("KEI_PROXY_PATH")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("kei-proxy"); err != nil {
			t.Fatal("kind e2e: KEI_PROXY_PATH is unset and kei-proxy is not on PATH")
		}
	}
	gh := githubSandbox{token: os.Getenv("KEI_SANDBOX_GITHUB_TOKEN"), owner: os.Getenv("KEI_SANDBOX_GITHUB_OWNER"), repo: os.Getenv("KEI_SANDBOX_GITHUB_REPO")}
	// Without the sandbox the fake identity service releases a placeholder,
	// so the github authorize and release still run; only the provider call
	// skips.
	gh.released = gh.token
	if gh.released == "" {
		gh.released = "kind-e2e-placeholder-not-a-token"
	}
	cp := NewFakeControlPlane(ControlPlaneOptions{GitHubToken: gh.released})
	t.Cleanup(cp.Close)

	// A short directory: the socket path must fit in sockaddr_un.
	dir, err := os.MkdirTemp("", "ke2e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := ProxyConfig{
		Binary: bin, ControlPlaneURL: cp.URL(), Dir: dir,
		SecretsEndpoint: envOr("KIND_E2E_SECRETS_ENDPOINT", "http://127.0.0.1:14566"),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// credential sync resolves the postgres connector's external
	// credential_ref in LocalStack and records it in the connector index.
	stdout, stderr, err := cfg.Run(ctx, "credential", "sync")
	if err != nil {
		t.Fatalf("kei-proxy credential sync: %v\nstdout: %s\nstderr: %s", err, stdout, Redact(stderr, gh.released))
	}
	var synced struct {
		ExternalRefs struct {
			Resolved   []string `json:"resolved_connector_ids"`
			Unresolved []any    `json:"unresolved"`
		} `json:"external_refs"`
	}
	if err := json.Unmarshal([]byte(stdout), &synced); err != nil || !contains(synced.ExternalRefs.Resolved, PostgresConnectorID) {
		t.Fatalf("credential sync did not resolve the postgres ref (is LocalStack up at %s?): %v\nstdout: %s\nstderr: %s",
			cfg.SecretsEndpoint, err, stdout, Redact(stderr, gh.released))
	}

	daemon, err := cfg.Serve(ctx, 60*time.Second)
	t.Cleanup(daemon.Stop)
	if err != nil {
		t.Fatalf("kei-proxy serve: %v\nunhandled control-plane routes: %v\n%s", err, cp.Unhandled(), Redact(daemon.Output(), gh.released))
	}
	return &e2eEnv{proxy: cfg, cp: cp, harness: NewHarness(cfg.SocketPath(), RuntimeToken), daemon: daemon, github: gh}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (e *e2eEnv) session(t *testing.T, p Principal) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id, err := e.harness.OpenSession(ctx, IdentitySource, p.ExternalID)
	if err != nil {
		t.Fatalf("open session for %s: %v\n%s", p.ExternalID, err, e.daemonLog())
	}
	t.Cleanup(func() { _ = e.harness.CloseSession(context.Background(), id) })
	return id
}

func (e *e2eEnv) daemonLog() string { return Redact(e.daemon.Output(), e.github.released) }

// authorize and release fail the test on a transport error only.
func (e *e2eEnv) authorize(t *testing.T, session string, req AuthorizeRequest) AuthorizeResponse {
	t.Helper()
	got, err := e.harness.Authorize(context.Background(), session, req)
	if err != nil {
		t.Fatalf("authorize %s: %v", req.Tool, err)
	}
	return got
}

func (e *e2eEnv) release(t *testing.T, session string, req ReleaseRequest) ReleaseResponse {
	t.Helper()
	got, err := e.harness.Release(context.Background(), session, req)
	if err != nil {
		t.Fatalf("release %s: %v", req.Tool, err)
	}
	return got
}

var (
	pgConnector     = &Connector{ConnectorID: PostgresConnectorID, Capability: PostgresCapability}
	githubConnector = &Connector{ConnectorID: GitHubConnectorID, Capability: GitHubCapability}
)

// TestKindE2E runs the allow and deny flows against one daemon and checks the
// audit spool last, so every case has written its rows.
func TestKindE2E(t *testing.T) {
	e := startE2E(t)
	member := e.session(t, Member)
	nonMember := e.session(t, NonMember)
	var dsn string

	t.Run("postgres member allowed: authorize, release, query, typed unmarshal", func(t *testing.T) {
		got := e.authorize(t, member, AuthorizeRequest{Tool: ToolPGQuery, Connector: pgConnector, Resource: pgResource})
		if got.Decision != "permit" {
			t.Fatalf("authorize pg_query (member) = %+v, want permit\n%s", got, e.daemonLog())
		}
		rel := e.release(t, member, ReleaseRequest{Tool: ToolPGQuery, Connector: pgConnector, Resource: pgResource})
		if rel.Decision != "allow" || rel.Secret() == "" || rel.Credential.ConnectorID != PostgresConnectorID {
			t.Fatalf("release pg_query (member) = decision %q reason %q, want allow with the DSN\n%s", rel.Decision, rel.ReasonCode, e.daemonLog())
		}
		dsn = rel.Secret()
		resp := runTypedQuery(t, dsn, "SELECT id, name, handle FROM accounts WHERE id IN (10, "+bigAccountID+") ORDER BY id")
		if len(resp.GetColumns()) != 3 || len(resp.GetRows()) != 2 || resp.GetTruncated() {
			t.Fatalf("query result = %d columns, %d rows, truncated %v; want 3, 2, false", len(resp.GetColumns()), len(resp.GetRows()), resp.GetTruncated())
		}
		null := resp.GetRows()[0].GetValues()
		if _, isNull := null[2].GetKind().(*structpb.Value_NullValue); null[0].GetNumberValue() != 10 || !isNull {
			t.Fatalf("row id 10 = %v, want id 10 and a NULL handle", null)
		}
		if big := resp.GetRows()[1].GetValues()[0].GetStringValue(); big != bigAccountID {
			t.Fatalf("id above 2^53 = %q, want the exact string %s", big, bigAccountID)
		}
		count := runTypedQuery(t, dsn, "SELECT count(*) AS n FROM accounts")
		if n := count.GetRows()[0].GetValues()[0].GetNumberValue(); n != 101 {
			t.Fatalf("accounts = %v, want 101 (seed)", n)
		}
	})

	t.Run("postgres non-member denied, no credential", func(t *testing.T) {
		got := e.authorize(t, nonMember, AuthorizeRequest{Tool: ToolPGQuery, Connector: pgConnector, Resource: pgResource})
		if got.Decision == "permit" {
			t.Fatalf("authorize pg_query (non-member) = %+v, want a non-permit", got)
		}
		rel := e.release(t, nonMember, ReleaseRequest{Tool: ToolPGQuery, Connector: pgConnector, Resource: pgResource})
		if rel.Decision == "allow" || rel.Secret() != "" || rel.ReasonCode == "" {
			t.Fatalf("release pg_query (non-member) = decision %q reason %q credential %v, want a typed deny and no credential", rel.Decision, rel.ReasonCode, rel.Secret() != "")
		}
	})

	t.Run("tool without a permit denied, no credential", func(t *testing.T) {
		got := e.authorize(t, member, AuthorizeRequest{Tool: ToolPGAdmin, Connector: pgConnector, Resource: pgResource})
		if got.Decision == "permit" || got.ReasonCode != "no_matching_policy" {
			t.Fatalf("authorize pg_admin = %+v, want no_matching_policy", got)
		}
		rel := e.release(t, member, ReleaseRequest{Tool: ToolPGAdmin, Connector: pgConnector, Resource: pgResource})
		if rel.Decision == "allow" || rel.Secret() != "" {
			t.Fatalf("release pg_admin = decision %q reason %q, want deny and no credential", rel.Decision, rel.ReasonCode)
		}
	})

	t.Run("tool-only permit: authorize allows, release denies connector_not_named", func(t *testing.T) {
		got := e.authorize(t, member, AuthorizeRequest{Tool: ToolPGPeek})
		if got.Decision != "permit" {
			t.Fatalf("authorize pg_peek = %+v, want permit (tool-only policy)", got)
		}
		rel := e.release(t, member, ReleaseRequest{Tool: ToolPGPeek, Connector: pgConnector, Resource: pgResource})
		if rel.Decision == "allow" || rel.Secret() != "" || rel.ReasonCode != "connector_not_named" {
			t.Fatalf("release pg_peek = decision %q reason %q credential %v, want connector_not_named and no credential", rel.Decision, rel.ReasonCode, rel.Secret() != "")
		}
	})

	t.Run("github non-member denied, no credential", func(t *testing.T) {
		resource := "repos/" + envOr("KEI_SANDBOX_GITHUB_OWNER", "sandbox-owner") + "/" + envOr("KEI_SANDBOX_GITHUB_REPO", "sandbox-repo")
		got := e.authorize(t, nonMember, AuthorizeRequest{Tool: ToolGitHubRepo, Connector: githubConnector, Resource: resource})
		if got.Decision == "permit" {
			t.Fatalf("authorize github_get_repo (non-member) = %+v, want a non-permit", got)
		}
		rel := e.release(t, nonMember, ReleaseRequest{Tool: ToolGitHubRepo, Connector: githubConnector, Resource: resource})
		if rel.Decision == "allow" || rel.Secret() != "" {
			t.Fatalf("release github_get_repo (non-member) = decision %q reason %q, want deny and no credential", rel.Decision, rel.ReasonCode)
		}
	})

	t.Run("github member allowed: authorize, release, sandbox call, typed unmarshal", func(t *testing.T) {
		owner, repo := envOr("KEI_SANDBOX_GITHUB_OWNER", "sandbox-owner"), envOr("KEI_SANDBOX_GITHUB_REPO", "sandbox-repo")
		resource := "repos/" + owner + "/" + repo
		got := e.authorize(t, member, AuthorizeRequest{Tool: ToolGitHubRepo, Connector: githubConnector, Resource: resource})
		if got.Decision != "permit" {
			t.Fatalf("authorize github_get_repo (member) = %+v, want permit", got)
		}
		rel := e.release(t, member, ReleaseRequest{Tool: ToolGitHubRepo, Connector: githubConnector, Resource: resource})
		if rel.Decision != "allow" || rel.Secret() != e.github.released || rel.Credential.ExpiresAt == "" {
			t.Fatalf("release github_get_repo (member) = decision %q reason %q, want allow with the identity-service token and an expiry", rel.Decision, rel.ReasonCode)
		}
		if missing := e.github.missing(); len(missing) > 0 {
			t.Skipf("SKIP github sandbox call: %s unset (see docs/sandboxes.md); authorize and release ran with a placeholder token", strings.Join(missing, ", "))
		}
		conn, err := connection.NewHTTP("https://api.github.com", &contractspb.Connection{Name: "kind-e2e-github", Kind: contractspb.ConnectionKind_CONNECTION_KIND_HTTP_BEARER}, rel.Secret(), &http.Client{Timeout: 30 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		repoResp, err := githubops.New(conn).GetRepository(context.Background(), &githubv1.GetRepositoryRequest{Owner: owner, Repository: repo})
		if err != nil {
			t.Fatalf("github sandbox GetRepository: %v", Redact(err.Error(), e.github.token))
		}
		typed := roundTrip(t, repoResp, &githubv1.GetRepositoryResponse{})
		if !strings.EqualFold(typed.GetFullName(), owner+"/"+repo) || typed.GetId() == 0 {
			t.Fatalf("typed repository = full_name %q id %d, want %s/%s", typed.GetFullName(), typed.GetId(), owner, repo)
		}
	})

	t.Run("audit rows", func(t *testing.T) {
		pgTarget := ConnectorTarget(PostgresConnectorID, PostgresCapability)
		ghTarget := ConnectorTarget(GitHubConnectorID, GitHubCapability)
		// An exact-target authorize and its release each write one row, and
		// both record the connector target, not the harness tool name.
		type row struct {
			target, decision string
			who              Principal
			reason           string
			n                int
		}
		want := []row{
			{pgTarget, "allow", Member, "", 2},                            // pg_query authorize + release
			{pgTarget, "deny", NonMember, "no policy check matched", 2},   // pg_query authorize + release
			{pgTarget, "deny", Member, "no policy check matched", 2},      // pg_admin authorize + release
			{ToolPGPeek, "allow", Member, "", 1},                          // pg_peek tool-only authorize
			{pgTarget, "deny", Member, "does not name this connector", 1}, // pg_peek release: connector_not_named
			{ghTarget, "deny", NonMember, "no policy check matched", 2},   // github authorize + release
			{ghTarget, "allow", Member, "", 2},                            // github authorize + release
		}
		// The collector writes asynchronously; wait for the last row.
		var log AuditLog
		for deadline := time.Now().Add(15 * time.Second); ; {
			var err error
			if log, err = ReadAudit(e.proxy.AuditPath()); err != nil {
				t.Fatal(err)
			}
			if log.Count(pgTarget, "deny", Member.Subject(), "does not name this connector") > 0 || time.Now().After(deadline) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		for _, r := range log.Rows {
			t.Logf("audit: %-60s %-5s %-16s %-14s %s", r.ToolName, r.Decision, r.InvokingSubject, r.CredentialKind, r.PolicyReason)
		}
		for _, w := range want {
			if got := log.Count(w.target, w.decision, w.who.Subject(), w.reason); got != w.n {
				t.Errorf("audit rows %s %s %s (reason %q) = %d, want %d", w.target, w.decision, w.who.Subject(), w.reason, got, w.n)
			}
		}
		if !hasCredentialKind(log, pgTarget, "secret_store") {
			t.Errorf("no allowed postgres release row with credential_kind secret_store")
		}
		for name, secret := range map[string]string{"postgres DSN": dsn, "github token": e.github.released, "runtime token": RuntimeToken} {
			if log.Contains(secret) {
				t.Errorf("audit spool contains the %s", name)
			}
			if secret != "" && strings.Contains(e.daemon.Output(), secret) {
				t.Errorf("kei-proxy output contains the %s", name)
			}
		}
	})

	if u := e.cp.Unhandled(); len(u) > 0 {
		t.Logf("fake control plane did not serve: %v", u)
	}
}

func hasCredentialKind(log AuditLog, tool, kind string) bool {
	for _, r := range log.Rows {
		if r.ToolName == tool && r.Decision == "allow" && r.CredentialKind == kind {
			return true
		}
	}
	return false
}

// runTypedQuery runs sql through the generated databaseops client on the
// released DSN, then sends the response through protojson and back, as a
// harness does when it hands the result to a model: the typed unmarshal.
func runTypedQuery(t *testing.T, dsn, query string) *databasev1.RunQueryResponse {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("open released DSN: %v", Redact(err.Error(), dsn))
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := databaseops.New(connection.NewSQL(db)).RunQuery(ctx, &databasev1.RunQueryRequest{Dialect: databasev1.Dialect_DIALECT_POSTGRES, Sql: query})
	if err != nil {
		t.Fatalf("RunQuery: %v", Redact(err.Error(), dsn))
	}
	return roundTrip(t, resp, &databasev1.RunQueryResponse{})
}

func roundTrip[M proto.Message](t *testing.T, in proto.Message, out M) M {
	t.Helper()
	raw, err := protojson.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, out); err != nil {
		t.Fatalf("typed unmarshal: %v", err)
	}
	return out
}
