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
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// AuditRow is the part of a kei-proxy audit record the e2e asserts on. The
// field names are the contracts audit record's (audit.AuditRecord).
type AuditRow struct {
	ToolName        string `json:"tool_name"`
	Decision        string `json:"decision"`
	InvokingSubject string `json:"invoking_subject"`
	PolicyReason    string `json:"policy_reason"`
	CredentialKind  string `json:"credential_kind"`
}

// AuditLog is the parsed local audit spool (KEI_PROXY_AUDIT).
type AuditLog struct {
	Rows []AuditRow
	raw  []byte
}

// ReadAudit parses the JSON-lines spool at path. A record is either a
// top-level object with tool_name or wraps one in a nested object (the
// spool envelope). Lines that are not JSON are skipped. A missing file is an
// empty log.
func ReadAudit(path string) (AuditLog, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return AuditLog{}, nil
	}
	if err != nil {
		return AuditLog{}, err
	}
	log := AuditLog{raw: raw}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var doc map[string]any
		if json.Unmarshal(sc.Bytes(), &doc) != nil {
			continue
		}
		if row, ok := findRow(doc); ok {
			log.Rows = append(log.Rows, row)
		}
	}
	return log, sc.Err()
}

func findRow(doc map[string]any) (AuditRow, bool) {
	if _, ok := doc["tool_name"].(string); ok {
		raw, _ := json.Marshal(doc)
		var row AuditRow
		if json.Unmarshal(raw, &row) == nil {
			return row, true
		}
	}
	for _, v := range doc {
		if nested, ok := v.(map[string]any); ok {
			if row, ok := findRow(nested); ok {
				return row, true
			}
		}
	}
	return AuditRow{}, false
}

// Has reports whether a row records decision for tool and subject.
func (l AuditLog) Has(tool, decision, subject string) bool {
	_, ok := l.Find(tool, decision, subject)
	return ok
}

// Find returns the first row for tool, decision and subject.
func (l AuditLog) Find(tool, decision, subject string) (AuditRow, bool) {
	for _, r := range l.Rows {
		if r.ToolName == tool && r.Decision == decision && r.InvokingSubject == subject {
			return r, true
		}
	}
	return AuditRow{}, false
}

// Count returns the number of rows for target, decision and subject whose
// policy_reason contains reason ("" matches any reason).
func (l AuditLog) Count(target, decision, subject, reason string) int {
	n := 0
	for _, r := range l.Rows {
		if r.ToolName == target && r.Decision == decision && r.InvokingSubject == subject && strings.Contains(r.PolicyReason, reason) {
			n++
		}
	}
	return n
}

// ConnectorTarget is the audit tool_name kei-proxy records for an
// exact-target (connector, capability) decision and release.
func ConnectorTarget(connectorID, capability string) string {
	return "connector:" + connectorID + "/" + capability
}

// Contains reports whether s occurs anywhere in the raw spool: the leak check.
func (l AuditLog) Contains(s string) bool {
	return s != "" && strings.Contains(string(l.raw), s)
}
