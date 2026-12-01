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

package conformance

import (
	"testing"

	_ "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/notion/v1"
	contracts "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/contracts/v1"
)

// TestNotionConnectionsPinAPIVersion: Notion refuses a request without a
// Notion-Version header (400 missing_version), so every Notion connection
// pins the API version the operations are modelled on.
func TestNotionConnectionsPinAPIVersion(t *testing.T) {
	c, ok := contracts.LookupConnector("notion")
	if !ok {
		t.Fatal("LookupConnector(notion): not found")
	}
	if len(c.GetConnections()) == 0 {
		t.Fatal("notion declares no connections")
	}
	for _, conn := range c.GetConnections() {
		var got []string
		for _, h := range conn.GetFixedHeaders() {
			if h.GetName() == "Notion-Version" {
				got = append(got, h.GetValue())
			}
		}
		if len(got) != 1 || got[0] != "2022-06-28" {
			t.Errorf("connection %s Notion-Version = %v, want [2022-06-28]", conn.GetName(), got)
		}
	}
}
