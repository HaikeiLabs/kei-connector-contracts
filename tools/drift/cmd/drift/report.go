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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// failure is one failing op (or a connector-level <connector>.sandbox
// entry) for the markdown report.
type failure struct {
	Conn     string
	Op       string
	Drift    []finding // set for drift
	ErrorMsg string    // set for errors, already redacted
}

// safeOp keeps report file names to the op-id alphabet.
var safeOp = regexp.MustCompile(`^[a-z0-9_.-]+$`)

// writeReports writes one markdown file per failing op into dir, named
// <op>.md. The workflow opens or updates one GitHub issue per file titled
// "drift: <op>", so the file name is the dedupe key. Nothing is written for
// a green run. The content names field paths and JSON types only, never a
// provider value or a credential.
func writeReports(dir string, fails []failure) error {
	if dir == "" || len(fails) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range fails {
		if !safeOp.MatchString(f.Op) {
			return fmt.Errorf("report: unsafe op id %q", f.Op)
		}
		if err := os.WriteFile(filepath.Join(dir, f.Op+".md"), []byte(renderReport(f)), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func renderReport(f failure) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- kei-drift op=%s -->\n", f.Op)
	if len(f.Drift) > 0 {
		fmt.Fprintf(&b, "## Drift: `%s` (%s)\n\n", f.Op, f.Conn)
		b.WriteString("The sandbox response no longer fits the contract: the strict unmarshal (unknown fields rejected) failed.\n\n")
		b.WriteString("| Field path | Provider value type | Expected |\n|---|---|---|\n")
		for _, d := range f.Drift {
			exp := d.Expected
			if d.Unknown {
				exp = "not in contract (unknown field)"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", cell(d.Path), cell(d.Provider), cell(exp))
		}
		fmt.Fprintf(&b, "\nUpdate the message in `proto/kei/connectors/%s/v1` and its fixture, or confirm the provider change is a bug.\n", f.Conn)
	} else {
		fmt.Fprintf(&b, "## Drift check error: `%s` (%s)\n\n", f.Op, f.Conn)
		fmt.Fprintf(&b, "```\n%s\n```\n\n", strings.ReplaceAll(f.ErrorMsg, "```", "'''"))
		b.WriteString("See docs/drift.md for the sandbox credential and resource variables.\n")
	}
	fmt.Fprintf(&b, "\nReproduce: `cd tools/drift && go run ./cmd/drift -connector %s` with the sandbox env set.\n", f.Conn)
	return b.String()
}

func cell(s string) string {
	return strings.NewReplacer("|", `\|`, "`", "'", "\n", " ").Replace(s)
}
