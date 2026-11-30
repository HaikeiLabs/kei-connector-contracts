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

// Command linear seeds the Linear connector sandbox team with a deterministic
// synthetic dataset: a labelled issue with a priority and two comments, an
// issue with null fields, and a unicode issue.
//
// It creates only what is missing (issue titles and comment bodies are the
// idempotency keys), so re-runs never duplicate. --dry-run reads the team and
// prints the plan without writing.
//
// The write-scoped seed key is read from KEI_SEED_LINEAR_API_KEY and is never
// stored as a repository secret; drift uses a separate read-only key. See
// docs/sandboxes.md.
//
//	go -C testenv/sandboxes run ./linear --team-key <KEY> [--dry-run]
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/testenv/sandboxes/internal/seedkit"
)

func main() {
	teamKey := flag.String("team-key", os.Getenv("KEI_SANDBOX_LINEAR_TEAM_KEY"), "sandbox team key; the team name must contain \"sandbox\" (default $KEI_SANDBOX_LINEAR_TEAM_KEY)")
	apiURL := flag.String("api-url", "https://api.linear.app/graphql", "Linear GraphQL endpoint")
	dryRun := flag.Bool("dry-run", false, "read and print the plan, write nothing")
	timeout := flag.Duration("timeout", 2*time.Minute, "overall timeout")
	flag.Parse()

	apiKey := os.Getenv("KEI_SEED_LINEAR_API_KEY")
	if apiKey == "" {
		fmt.Fprintln(os.Stderr, "seed linear: KEI_SEED_LINEAR_API_KEY is not set (write-scoped seed key; see docs/sandboxes.md)")
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	rep := seedkit.NewReport(os.Stdout, *dryRun, apiKey)
	client := newClient(*apiURL, apiKey, &http.Client{Timeout: 30 * time.Second})
	if err := Seed(ctx, client, Options{TeamKey: *teamKey, DryRun: *dryRun}, rep); err != nil {
		rep.Fail("seed linear", err)
		os.Exit(1)
	}
}
