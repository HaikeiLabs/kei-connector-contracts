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

// Command github seeds the GitHub connector sandbox repository with a
// deterministic synthetic dataset: labelled issues, an issue with null
// fields, a closed issue, a unicode issue, a branch with two commits, a pull
// request and a workflow whose pushes produce workflow runs.
//
// It creates only what is missing (titles, names and paths are the
// idempotency keys), so re-runs never duplicate. --dry-run reads the
// repository and prints the plan without writing.
//
// The write-scoped seed token is read from KEI_SEED_GITHUB_TOKEN and is never
// stored as a repository secret; drift uses a separate read-only token. See
// docs/sandboxes.md.
//
//	go -C testenv/sandboxes run ./github --owner <login> --repo <sandbox-repo> [--dry-run]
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
	owner := flag.String("owner", os.Getenv("KEI_SANDBOX_GITHUB_OWNER"), "sandbox repository owner (default $KEI_SANDBOX_GITHUB_OWNER)")
	repo := flag.String("repo", os.Getenv("KEI_SANDBOX_GITHUB_REPO"), "sandbox repository name; must contain \"sandbox\" (default $KEI_SANDBOX_GITHUB_REPO)")
	apiURL := flag.String("api-url", "https://api.github.com", "GitHub REST API base URL")
	dryRun := flag.Bool("dry-run", false, "read and print the plan, write nothing")
	skipWorkflow := flag.Bool("skip-workflow", false, "do not commit the workflow file (seed token without the Workflows permission)")
	timeout := flag.Duration("timeout", 2*time.Minute, "overall timeout")
	flag.Parse()

	token := os.Getenv("KEI_SEED_GITHUB_TOKEN")
	if token == "" {
		fmt.Fprintln(os.Stderr, "seed github: KEI_SEED_GITHUB_TOKEN is not set (write-scoped seed token; see docs/sandboxes.md)")
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	rep := seedkit.NewReport(os.Stdout, *dryRun, token)
	client := newClient(*apiURL, token, &http.Client{Timeout: 30 * time.Second})
	opts := Options{Owner: *owner, Repo: *repo, DryRun: *dryRun, SkipWorkflow: *skipWorkflow}
	if err := Seed(ctx, client, opts, rep); err != nil {
		rep.Fail("seed github", err)
		os.Exit(1)
	}
}
