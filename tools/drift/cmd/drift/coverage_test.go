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
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The real repo files: the coverage gate runs against what the nightly job
// runs, not a test copy.
const (
	repoManifest    = "../../../../manifest/connector-manifest.v1.json"
	repoRequestsDir = "../../../../testenv/drift"
)

func loadRepoManifest(t *testing.T) manifest {
	t.Helper()
	raw, err := os.ReadFile(repoManifest)
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestEveryReadOpHasARequest fails when a read-class operation of a
// connector that has a request file has no request entry, or when a request
// entry names an op that is not a read op of that connector or has no
// adapter. Adding a read op to the manifest without a drift request turns
// this test red.
func TestEveryReadOpHasARequest(t *testing.T) {
	m := loadRepoManifest(t)
	for _, c := range m.Connectors {
		path := filepath.Join(repoRequestsDir, c.ID+".json")
		raw, err := os.ReadFile(path)
		if err != nil {
			continue // no request file: the connector is not in the drift set yet
		}
		var rf requestFile
		if err := json.Unmarshal(raw, &rf); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		have := map[string]bool{}
		for _, r := range rf.Requests {
			if have[r.Op] {
				t.Errorf("%s: duplicate request for %s", path, r.Op)
			}
			have[r.Op] = true
		}
		reads := map[string]bool{}
		var missing []string
		for _, capab := range c.Capabilities {
			if capab.Class != "read" {
				continue
			}
			reads[capab.ID] = true
			if !have[capab.ID] {
				missing = append(missing, capab.ID)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("%s: read ops without a drift request: %s", path, strings.Join(missing, ", "))
		}
		table := adapterOpIDs(c.ID)
		for op := range have {
			if !reads[op] {
				t.Errorf("%s: %s is not a read op of %s (drift runs reads only)", path, op, c.ID)
			}
			if !table[op] {
				t.Errorf("%s: %s has no drift adapter op", path, op)
			}
		}
	}
}

// identifyingArgs name sandbox resources. They must come from
// KEI_SANDBOX_<CONNECTOR>_<FIELD> placeholders so no org, repo or team name
// is hard-coded in this public repo.
var identifyingArgs = map[string]bool{
	"owner": true, "repository": true, "issue_number": true, "pull_number": true,
	"run_id": true, "workflow_id": true, "ref": true, "commit_sha": true,
	"sha": true, "path": true, "team_id": true, "id": true, "term": true,
	"page_id": true, "database_id": true, "query": true,
}

func TestRequestFilesUsePlaceholders(t *testing.T) {
	m := loadRepoManifest(t)
	for _, c := range m.Connectors {
		path := filepath.Join(repoRequestsDir, c.ID+".json")
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rf struct {
			Requests []struct {
				Op   string         `json:"op"`
				Args map[string]any `json:"args"`
			} `json:"requests"`
		}
		if err := json.Unmarshal(raw, &rf); err != nil {
			t.Fatal(err)
		}
		prefix := "${" + envPrefix + envName(c.ID) + "_"
		for _, r := range rf.Requests {
			for k, v := range r.Args {
				if !identifyingArgs[k] {
					continue
				}
				s, ok := v.(string)
				if !ok || !strings.Contains(s, prefix) {
					t.Errorf("%s: %s arg %q must use a %s...} placeholder, got %v", path, r.Op, k, prefix, v)
				}
			}
		}
	}
}
