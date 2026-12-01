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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connection"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/github/v1/githubops"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/linear/v1/linearops"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/notion/v1/notionops"
	contractspb "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/contracts/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// adapter runs one connector's request file through the generated ops and
// reports an outcome per operation.
type adapter func(env adapterEnv)

// adapters maps a connector id to its adapter. Connectors without an adapter
// are skipped, not failed: the nightly check grows adapter by adapter.
var adapters = map[string]adapter{
	"database": runDatabase,
	"github":   runGithub,
	"linear":   runLinear,
	"notion":   runNotion,
}

// adapterEnv is everything one adapter needs to run its connector's
// operations and report the outcomes.
type adapterEnv struct {
	ctx      context.Context
	connID   string
	base     string
	cred     credential
	client   *http.Client
	capture  *bodyCapture
	requests []requestSpec
	rep      *reporter
	// env resolves ${KEI_SANDBOX_*} placeholders in request args; secrets
	// are the credential variable names that must never be placeholders.
	env       map[string]string
	secrets   map[string]bool
	opTimeout time.Duration
	// graphql marks a connector whose ops answer a GraphQL envelope.
	graphql bool
	// sqlEnvelope marks a SQL connection over HTTP (Snowflake SQL API v2):
	// the provider body is the API's result envelope, not the response
	// message, so the connection's own envelope decoding is the drift
	// check, and ErrDecode is drift.
	sqlEnvelope bool
}

// newHTTPConn builds the authenticated connection the generated ops run on,
// from the contract connection the credential belongs to, so its header
// name and fixed headers (an API version pin) go out as a harness's would.
// A connection the generated registry does not know falls back to the
// manifest kind alone.
func newHTTPConn(env adapterEnv) (connection.HTTP, error) {
	connProto := &contractspb.Connection{
		Name: env.cred.Connection,
		Kind: env.cred.Kind,
	}
	if c, ok := contractspb.LookupConnector(env.connID); ok {
		for _, conn := range c.GetConnections() {
			if conn.GetName() == env.cred.Connection {
				connProto = conn
				break
			}
		}
	}
	return connection.NewHTTP(env.base, connProto, env.cred.Value, env.client)
}

// opFunc runs one generated operation over the connection and returns the
// call error plus a fresh response message for the strict re-unmarshal.
type opFunc func(ctx context.Context, args json.RawMessage) (proto.Message, error)

// check runs one request spec: expand its args, invoke the op, then
// strict-unmarshal the captured body with DiscardUnknown=false after the
// same normalization the generated decode applies (GraphQL envelope, top-level
// array). A call error is reported as ERROR (the sandbox answered but not
// contract-clean), a strict unmarshal failure as DRIFT with one finding per
// misfit, success as PASS. Only the call error is shown when both fire: an
// error body is not the response schema.
func (env adapterEnv) check(spec requestSpec, fn opFunc) {
	op := spec.Op
	args, err := expandArgs(spec.Args, env.env, env.secrets)
	if err != nil {
		env.rep.err(env.connID, op, err)
		return
	}
	ctx := env.ctx
	if env.opTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, env.opTimeout)
		defer cancel()
	}
	resp, callErr := fn(ctx, args)
	if env.sqlEnvelope {
		switch {
		case errors.Is(callErr, connection.ErrDecode):
			// The decode error names the column and the expected shape,
			// never a cell value.
			env.rep.drift(env.connID, op, []finding{{Path: "$", Provider: callErr.Error(), Expected: "Snowflake SQL API v2 result envelope"}})
		case callErr != nil:
			env.rep.err(env.connID, op, callErr)
		default:
			env.rep.pass(env.connID, op)
		}
		return
	}
	if callErr != nil && !errors.Is(callErr, connection.ErrDecode) {
		env.rep.err(env.connID, op, callErr)
		return
	}
	// A decode failure means even the lenient unmarshal rejected the body
	// (e.g. a type change): that is drift, explained by the analyzer below.
	if resp == nil {
		env.rep.err(env.connID, op, fmt.Errorf("no response message for strict check"))
		return
	}
	md := resp.ProtoReflect().Descriptor()
	body, err := normalizeBody(env.capture.take(), md, env.graphql)
	if err != nil {
		env.rep.drift(env.connID, op, []finding{{Path: "$", Provider: err.Error(), Expected: "object " + string(md.Name())}})
		return
	}
	if err := strictUnmarshal(body, resp); err != nil {
		fs := analyze(body, md)
		if len(fs) == 0 {
			// protojson rejected something the analyzer does not model. Its
			// message can quote provider values, so it is not printed.
			fs = []finding{{Path: "$", Provider: "undiagnosed", Expected: "strict protojson decode of " + string(md.Name()) + " (run locally for detail)"}}
		}
		env.rep.drift(env.connID, op, fs)
		return
	}
	env.rep.pass(env.connID, op)
}

// strictUnmarshal re-unmarshals the raw provider body into the operation's
// response type with DiscardUnknown=false. The generated ops unmarshal
// leniently (connection.CallHTTP hard-codes DiscardUnknown=true), so this is
// the only place drift becomes visible.
func strictUnmarshal(body []byte, resp proto.Message) error {
	if err := (protojson.UnmarshalOptions{}).Unmarshal(body, resp); err != nil {
		return fmt.Errorf("strict unmarshal: %w", err)
	}
	return nil
}

// unmarshalArgs fills an operation's request from the request file's args.
// Request files are repo-owned; a malformed args value is reported, not
// ignored. Unknown args are dropped: the request files are maintained by
// hand and may carry more context than one op needs.
func unmarshalArgs(args json.RawMessage, req proto.Message) error {
	if len(args) == 0 {
		return nil
	}
	return (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(args, req)
}

// opOf adapts one generated operation method to an opFunc: it fills a fresh
// request from the args and returns a fresh response message for the strict
// re-unmarshal (the method's own response is lenient and nil on error).
func opOf[Req, Resp proto.Message](call func(context.Context, Req) (Resp, error)) opFunc {
	return func(ctx context.Context, args json.RawMessage) (proto.Message, error) {
		var zeroReq Req
		req := zeroReq.ProtoReflect().New().Interface().(Req)
		if err := unmarshalArgs(args, req); err != nil {
			return nil, fmt.Errorf("request args: %w", err)
		}
		_, err := call(ctx, req)
		var zeroResp Resp
		return zeroResp.ProtoReflect().New().Interface(), err
	}
}

// githubOps maps every github READ operation id to its generated call.
func githubOps(conn connection.HTTP) map[string]opFunc {
	q := githubops.New(conn)
	return map[string]opFunc{
		"github.actions.runs.attempts.get":   opOf(q.GetRunAttempt),
		"github.actions.runs.jobs.list":      opOf(q.ListRunJobs),
		"github.actions.runs.list":           opOf(q.ListWorkflowRuns),
		"github.actions.workflows.runs.list": opOf(q.ListWorkflowRunsByWorkflow),
		"github.checks.runs.list":            opOf(q.ListCheckRuns),
		"github.git.commits.get":             opOf(q.GetGitCommit),
		"github.git.refs.get":                opOf(q.GetRef),
		"github.issues.get":                  opOf(q.GetIssue),
		"github.issues.list":                 opOf(q.ListIssues),
		"github.pulls.get":                   opOf(q.GetPullRequest),
		"github.pulls.list":                  opOf(q.ListPulls),
		"github.pulls.reviews.list":          opOf(q.ListReviews),
		"github.repos.commits.get":           opOf(q.GetCommit),
		"github.repos.commits.list":          opOf(q.ListCommits),
		"github.repos.contents.get":          opOf(q.GetContents),
		"github.repos.contents.list":         opOf(q.ListContents),
		"github.repos.get":                   opOf(q.GetRepository),
	}
}

// linearOps maps every linear READ operation id to its generated call.
func linearOps(conn connection.HTTP) map[string]opFunc {
	q := linearops.New(conn)
	return map[string]opFunc{
		"linear.cycles.list":   opOf(q.ListCycles),
		"linear.issues.get":    opOf(q.GetIssue),
		"linear.issues.search": opOf(q.SearchIssues),
		"linear.projects.list": opOf(q.ListProjects),
		"linear.teams.get":     opOf(q.GetTeam),
	}
}

// notionOps maps every notion READ operation id to its generated call.
func notionOps(conn connection.HTTP) map[string]opFunc {
	q := notionops.New(conn)
	return map[string]opFunc{
		"notion.databases.query": opOf(q.QueryDatabase),
		"notion.pages.get":       opOf(q.GetPage),
		"notion.search":          opOf(q.Search),
	}
}

// adapterOpIDs returns the op ids a connector's adapter can run. The tables
// are built over a nil connection: only their keys are read.
func adapterOpIDs(connID string) map[string]bool {
	var table map[string]opFunc
	switch connID {
	case "database":
		table = databaseOps(nil)
	case "github":
		table = githubOps(nil)
	case "linear":
		table = linearOps(nil)
	case "notion":
		table = notionOps(nil)
	}
	ids := map[string]bool{}
	for id := range table {
		ids[id] = true
	}
	return ids
}

// runOps executes the request file against one op table.
func runOps(env adapterEnv, table map[string]opFunc) {
	for _, spec := range env.requests {
		fn, ok := table[spec.Op]
		if !ok {
			env.rep.err(env.connID, spec.Op, fmt.Errorf("no drift adapter for op"))
			continue
		}
		env.check(spec, fn)
	}
}

func runGithub(env adapterEnv) {
	conn, err := newHTTPConn(env)
	if err != nil {
		env.rep.err(env.connID, env.connID+".connect", err)
		return
	}
	runOps(env, githubOps(conn))
}

func runLinear(env adapterEnv) {
	conn, err := newHTTPConn(env)
	if err != nil {
		env.rep.err(env.connID, env.connID+".connect", err)
		return
	}
	env.graphql = true
	runOps(env, linearOps(conn))
}

func runNotion(env adapterEnv) {
	conn, err := newHTTPConn(env)
	if err != nil {
		env.rep.err(env.connID, env.connID+".connect", err)
		return
	}
	runOps(env, notionOps(conn))
}

// bodyCapture records the last response body that flowed through the
// connection's http.Client, so the drift check can re-unmarshal the exact
// bytes the provider sent.
type bodyCapture struct {
	base http.RoundTripper
	mu   sync.Mutex
	last []byte
}

func (c *bodyCapture) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	body, rerr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if rerr == nil {
		c.mu.Lock()
		c.last = body
		c.mu.Unlock()
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	return resp, rerr
}

func (c *bodyCapture) take() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}
