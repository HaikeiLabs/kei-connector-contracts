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

package connection_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connection"
	database "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1/databaseops"
	contracts "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/contracts/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// syntheticJWT is not token-shaped on purpose: the connection treats it as
// opaque.
const syntheticJWT = "synthetic-keypair-jwt"

func snowflakeConn(t *testing.T, srv *httptest.Server) connection.SQL {
	t.Helper()
	conn, err := connection.NewSnowflakeSQL(connection.SnowflakeConfig{
		BaseURL:      srv.URL,
		Token:        func(context.Context) (string, error) { return syntheticJWT, nil },
		Warehouse:    "SYNTHETIC_WH",
		Role:         "SYNTHETIC_READER",
		Database:     "SYNTHETIC_DB",
		Schema:       "PUBLIC",
		Client:       srv.Client(),
		PollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewSnowflakeSQL: %v", err)
	}
	return conn
}

const rowTypeJSON = `[
  {"name":"ID","type":"fixed","precision":38,"scale":0,"nullable":false},
  {"name":"NAME","type":"text","length":256,"nullable":true},
  {"name":"BALANCE","type":"fixed","precision":38,"scale":18,"nullable":true},
  {"name":"PAYLOAD","type":"variant","nullable":true},
  {"name":"ACTIVE","type":"boolean","nullable":true},
  {"name":"RATIO","type":"real","nullable":true},
  {"name":"CREATED","type":"timestamp_ntz","precision":9,"scale":9,"nullable":true},
  {"name":"UPDATED","type":"timestamp_tz","precision":9,"scale":9,"nullable":true},
  {"name":"DAY","type":"date","nullable":true}
]`

func TestSnowflakeRunQuery_SendsStatementAndDecodesTypedCells(t *testing.T) {
	var got struct {
		Statement string                     `json:"statement"`
		Warehouse string                     `json:"warehouse"`
		Role      string                     `json:"role"`
		Database  string                     `json:"database"`
		Schema    string                     `json:"schema"`
		Timeout   int                        `json:"timeout"`
		Bindings  map[string]json.RawMessage `json:"bindings"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/statements" {
			t.Errorf("request = %s %s, want POST /api/v2/statements", r.Method, r.URL.Path)
		}
		if h := r.Header.Get("Authorization"); h != "Bearer "+syntheticJWT {
			t.Errorf("Authorization = %q", h)
		}
		if h := r.Header.Get("X-Snowflake-Authorization-Token-Type"); h != "KEYPAIR_JWT" {
			t.Errorf("token type header = %q, want KEYPAIR_JWT", h)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("body: %v", err)
		}
		fmt.Fprintf(w, `{"code":"090001","statementHandle":"h1","resultSetMetaData":{"numRows":2,"format":"jsonv2","partitionInfo":[{"rowCount":2}],"rowType":%s},"data":[
		  ["99999999999999999999999999999999999999","Big-ID Account","12345678901234567890.123456789012345678","{\"owner\":\"synthetic\"}","true","0.5","1700000000.123000000","1700000000.000000000 1500","19675"],
		  ["1","Synthetic One","0.000000000000000001",null,"false",null,null,null,null]
		],"someNewField":{"x":1}}`, rowTypeJSON)
	}))
	defer srv.Close()

	q := databaseops.New(snowflakeConn(t, srv))
	maxRows := int64(100)
	resp, err := q.RunQuery(context.Background(), &database.RunQueryRequest{
		Dialect: database.Dialect_DIALECT_SNOWFLAKE,
		Sql:     "SELECT * FROM SYNTHETIC_DOCUMENTS WHERE ID >= ? AND ACTIVE = ? AND RATIO > ? AND NAME <> ?",
		Params: []*structpb.Value{
			structpb.NewStringValue("9007199254740993"),
			structpb.NewBoolValue(true),
			structpb.NewNumberValue(0.25),
			structpb.NewNullValue(),
		},
		MaxRows: &maxRows,
	})
	if err != nil {
		t.Fatalf("RunQuery: %v", err)
	}

	if got.Statement == "" || got.Warehouse != "SYNTHETIC_WH" || got.Role != "SYNTHETIC_READER" ||
		got.Database != "SYNTHETIC_DB" || got.Schema != "PUBLIC" || got.Timeout <= 0 {
		t.Errorf("statement body = %+v", got)
	}
	wantBindings := map[string]string{
		"1": `{"type":"TEXT","value":"9007199254740993"}`,
		"2": `{"type":"BOOLEAN","value":"true"}`,
		"3": `{"type":"REAL","value":"0.25"}`,
		"4": `{"type":"TEXT","value":null}`,
	}
	for k, want := range wantBindings {
		if string(got.Bindings[k]) != want {
			t.Errorf("binding %s = %s, want %s", k, got.Bindings[k], want)
		}
	}

	gotJSON, _ := protojson.Marshal(resp)
	var out struct {
		Columns []struct{ Name, Type string }
		Rows    [][]any
	}
	if err := json.Unmarshal(gotJSON, &out); err != nil {
		t.Fatal(err)
	}
	wantTypes := []string{"number(38,0)", "varchar", "number(38,18)", "variant", "boolean", "float", "timestamp_ntz", "timestamp_tz", "date"}
	for i, c := range out.Columns {
		if c.Type != wantTypes[i] {
			t.Errorf("column %s type = %q, want %q", c.Name, c.Type, wantTypes[i])
		}
	}
	r0, r1 := out.Rows[0], out.Rows[1]
	checks := []struct {
		name      string
		got, want any
	}{
		{"NUMBER(38) beyond 2^53 stays a string", r0[0], "99999999999999999999999999999999999999"},
		{"small integer is a number", r1[0], float64(1)},
		{"scaled decimal stays a string", r0[2], "12345678901234567890.123456789012345678"},
		{"variant is its JSON text", r0[3], `{"owner":"synthetic"}`},
		{"null stays null", r1[3], nil},
		{"boolean", r0[4], true},
		{"real", r0[5], 0.5},
		{"timestamp_ntz is RFC 3339 UTC", r0[6], "2023-11-14T22:13:20.123Z"},
		{"timestamp_tz is RFC 3339 UTC", r0[7], "2023-11-14T22:13:20Z"},
		{"date is RFC 3339 UTC midnight", r0[8], "2023-11-14T00:00:00Z"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: got %#v, want %#v", c.name, c.got, c.want)
		}
	}
	if resp.GetTruncated() {
		t.Error("truncated = true, want false")
	}
}

func TestSnowflakeQuery_FetchesPartitionsUntilMaxRows(t *testing.T) {
	var partitionCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			fmt.Fprint(w, `{"statementHandle":"h2","resultSetMetaData":{"rowType":[{"name":"N","type":"fixed","precision":38,"scale":0}],"partitionInfo":[{"rowCount":2},{"rowCount":2},{"rowCount":2}]},"data":[["1"],["2"]]}`)
		case r.URL.Path == "/api/v2/statements/h2" && r.URL.Query().Get("partition") == "1":
			partitionCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+syntheticJWT {
				t.Error("partition request without the JWT")
			}
			fmt.Fprint(w, `{"data":[["3"],["4"]]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer srv.Close()

	cols, rows, truncated, err := snowflakeConn(t, srv).Query(context.Background(), "SELECT N", nil, 3)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(cols) != 1 || len(rows) != 3 || !truncated {
		t.Fatalf("got %d cols, %d rows, truncated=%v; want 1, 3, true", len(cols), len(rows), truncated)
	}
	if partitionCalls.Load() != 1 {
		t.Errorf("partition fetches = %d, want 1 (stop once maxRows+1 rows are known)", partitionCalls.Load())
	}
}

func TestSnowflakeQuery_PollsAsyncStatement(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"code":"333334","statementHandle":"h3","statementStatusUrl":"/api/v2/statements/h3"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/statements/h3":
			if polls.Add(1) < 2 {
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprint(w, `{"code":"333334","statementHandle":"h3"}`)
				return
			}
			fmt.Fprint(w, `{"statementHandle":"h3","resultSetMetaData":{"rowType":[{"name":"N","type":"text"}],"partitionInfo":[{"rowCount":1}]},"data":[["done"]]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	defer srv.Close()

	_, rows, _, err := snowflakeConn(t, srv).Query(context.Background(), "SELECT 'done'", nil, 10)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(rows) != 1 || rows[0][0] != "done" {
		t.Fatalf("rows = %v", rows)
	}
}

func TestSnowflakeQuery_MapsProviderErrorsWithoutBodyOrToken(t *testing.T) {
	cases := []struct {
		status    int
		kind      contracts.ErrorKind
		retryable bool
	}{
		{401, contracts.ErrorKind_ERROR_KIND_UNAUTHORIZED, false},
		{403, contracts.ErrorKind_ERROR_KIND_FORBIDDEN, false},
		{422, contracts.ErrorKind_ERROR_KIND_INVALID, false},
		{429, contracts.ErrorKind_ERROR_KIND_RATE_LIMITED, true},
		{503, contracts.ErrorKind_ERROR_KIND_UNAVAILABLE, true},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				fmt.Fprint(w, `{"code":"002003","message":"SQL compilation error: Object 'SECRET_TABLE_NAME' does not exist"}`)
			}))
			defer srv.Close()
			_, _, _, err := snowflakeConn(t, srv).Query(context.Background(), "SELECT 1", nil, 1)
			var ce *connection.Error
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want *connection.Error", err)
			}
			if ce.Kind != c.kind || ce.Retryable != c.retryable || ce.Status != c.status {
				t.Errorf("error = %+v, want kind %v retryable %v", ce, c.kind, c.retryable)
			}
			if strings.Contains(err.Error(), "SECRET_TABLE_NAME") || strings.Contains(err.Error(), syntheticJWT) {
				t.Errorf("error leaks the body or token: %v", err)
			}
		})
	}
}

func TestSnowflakeQuery_EnvelopeDriftIsErrDecode(t *testing.T) {
	bodies := map[string]string{
		"cell is not a string":         `{"resultSetMetaData":{"rowType":[{"name":"N","type":"fixed","scale":0}]},"data":[[1]]}`,
		"row width differs":            `{"resultSetMetaData":{"rowType":[{"name":"N","type":"text"}]},"data":[["a","b"]]}`,
		"no rowType":                   `{"data":[["a"]]}`,
		"fixed value is not a number":  `{"resultSetMetaData":{"rowType":[{"name":"N","type":"fixed","scale":0}]},"data":[["x"]]}`,
		"timestamp is not epoch-based": `{"resultSetMetaData":{"rowType":[{"name":"T","type":"timestamp_ntz"}]},"data":[["2023-11-14"]]}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			_, _, _, err := snowflakeConn(t, srv).Query(context.Background(), "SELECT 1", nil, 5)
			if !errors.Is(err, connection.ErrDecode) {
				t.Fatalf("err = %v, want ErrDecode", err)
			}
		})
	}
}

func TestSnowflakeQuery_TokenErrorStopsBeforeTheCall(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	conn, err := connection.NewSnowflakeSQL(connection.SnowflakeConfig{
		BaseURL: srv.URL,
		Token:   func(context.Context) (string, error) { return "", errors.New("key unavailable") },
		Client:  srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := conn.Query(context.Background(), "SELECT 1", nil, 1); err == nil {
		t.Fatal("Query succeeded without a token")
	}
	if calls.Load() != 0 {
		t.Errorf("server called %d times", calls.Load())
	}
}

func TestNewSnowflakeSQL_ValidatesConfigAndNeverPrintsSecrets(t *testing.T) {
	tok := func(context.Context) (string, error) { return syntheticJWT, nil }
	bad := map[string]connection.SnowflakeConfig{
		"no base URL":  {Token: tok, Client: http.DefaultClient},
		"no token":     {BaseURL: "https://example.invalid", Client: http.DefaultClient},
		"no client":    {BaseURL: "https://example.invalid", Token: tok},
		"query in URL": {BaseURL: "https://example.invalid/?x=1", Token: tok, Client: http.DefaultClient},
	}
	for name, cfg := range bad {
		if _, err := connection.NewSnowflakeSQL(cfg); err == nil {
			t.Errorf("%s: NewSnowflakeSQL accepted the config", name)
		}
	}
	conn, err := connection.NewSnowflakeSQL(connection.SnowflakeConfig{BaseURL: "https://example.invalid", Token: tok, Client: http.DefaultClient})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{fmt.Sprint(conn), fmt.Sprintf("%v", conn), fmt.Sprintf("%#v", conn), fmt.Sprintf("%+v", conn)} {
		if strings.Contains(s, syntheticJWT) || strings.Contains(s, "0x") {
			t.Errorf("formatted connection leaks state: %s", s)
		}
	}
}

func TestSnowflakeQuery_RejectsUnsupportedBinding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server called with an unsupported binding")
	}))
	defer srv.Close()
	_, _, _, err := snowflakeConn(t, srv).Query(context.Background(), "SELECT ?", []any{[]any{"a"}}, 1)
	if err == nil {
		t.Fatal("list binding accepted")
	}
}
