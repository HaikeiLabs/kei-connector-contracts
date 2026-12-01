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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connection"
	database "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1/databaseops"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// snowflakeCases is fixtures/connection/snowflake.v1.json, the parity cases
// the Go, Python and TypeScript Snowflake connections all replay.
type snowflakeCases struct {
	Decode struct {
		MaxRows  int64           `json:"max_rows"`
		Envelope json.RawMessage `json:"envelope"`
		Response json.RawMessage `json:"response"`
	} `json:"decode"`
	Bindings struct {
		Params []json.RawMessage          `json:"params"`
		Expect map[string]json.RawMessage `json:"expect"`
	} `json:"bindings"`
	Drift []struct {
		Name     string          `json:"name"`
		Envelope json.RawMessage `json:"envelope"`
	} `json:"drift"`
}

func loadSnowflakeCases(t *testing.T) snowflakeCases {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "fixtures", "connection", "snowflake.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c snowflakeCases
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func serveEnvelope(t *testing.T, body []byte, gotBindings *map[string]json.RawMessage) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotBindings != nil {
			var stmt struct {
				Bindings map[string]json.RawMessage `json:"bindings"`
			}
			_ = json.NewDecoder(r.Body).Decode(&stmt)
			*gotBindings = stmt.Bindings
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSnowflakeParity_Decode(t *testing.T) {
	c := loadSnowflakeCases(t)
	srv := serveEnvelope(t, c.Decode.Envelope, nil)
	resp, err := databaseops.New(snowflakeConn(t, srv)).RunQuery(context.Background(), &database.RunQueryRequest{
		Dialect: database.Dialect_DIALECT_SNOWFLAKE, Sql: "SELECT 1", MaxRows: &c.Decode.MaxRows,
	})
	if err != nil {
		t.Fatalf("RunQuery: %v", err)
	}
	got, _ := protojson.Marshal(resp)
	var gotV, wantV any
	_ = json.Unmarshal(got, &gotV)
	_ = json.Unmarshal(c.Decode.Response, &wantV)
	if !reflect.DeepEqual(gotV, wantV) {
		t.Fatalf("response:\n got %s\nwant %s", got, c.Decode.Response)
	}
}

func TestSnowflakeParity_Bindings(t *testing.T) {
	c := loadSnowflakeCases(t)
	var got map[string]json.RawMessage
	srv := serveEnvelope(t, c.Decode.Envelope, &got)
	var params []*structpb.Value
	for _, p := range c.Bindings.Params {
		v := &structpb.Value{}
		if err := protojson.Unmarshal(p, v); err != nil {
			t.Fatal(err)
		}
		params = append(params, v)
	}
	if _, err := databaseops.New(snowflakeConn(t, srv)).RunQuery(context.Background(), &database.RunQueryRequest{Sql: "SELECT 1", Params: params}); err != nil {
		t.Fatalf("RunQuery: %v", err)
	}
	for k, want := range c.Bindings.Expect {
		var g, w any
		_ = json.Unmarshal(got[k], &g)
		_ = json.Unmarshal(want, &w)
		if !reflect.DeepEqual(g, w) {
			t.Errorf("binding %s = %s, want %s", k, got[k], want)
		}
	}
	if len(got) != len(c.Bindings.Expect) {
		t.Errorf("bindings = %d, want %d", len(got), len(c.Bindings.Expect))
	}
}

func TestSnowflakeParity_Drift(t *testing.T) {
	c := loadSnowflakeCases(t)
	for _, d := range c.Drift {
		t.Run(d.Name, func(t *testing.T) {
			srv := serveEnvelope(t, d.Envelope, nil)
			_, _, _, err := snowflakeConn(t, srv).Query(context.Background(), "SELECT 1", nil, 5)
			if !errors.Is(err, connection.ErrDecode) {
				t.Fatalf("err = %v, want ErrDecode", err)
			}
		})
	}
}
