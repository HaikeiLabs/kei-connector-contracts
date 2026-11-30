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

// Command github reseeds the GitHub connector sandbox repository: it fills in
// whatever is missing from a deterministic synthetic dataset (labelled
// issues, an issue with null fields, a closed issue, a unicode issue, a
// workflow whose pushes produce runs, a branch with two commits, a pull
// request with one review) and leaves existing data alone.
//
// Titles, names and paths are the idempotency keys, so re-runs never
// duplicate. --dry-run reads the repository and prints the plan without
// writing. The last thing printed is the resources JSON for the
// kei/ci/connector-sandbox/resources secret.
//
// The write-scoped seed token is read from KEI_SEED_GITHUB_TOKEN and is never
// stored; drift uses a separate read-only token. See docs/sandboxes.md.
//
//	go -C testenv/sandboxes run ./github --owner <login> --repo <sandbox-repo> [--dry-run] [--resources-out FILE]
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
	runWait := flag.Duration("run-wait", 90*time.Second, "how long to wait for Actions to start a run on the seed branch head")
	resourcesOut := flag.String("resources-out", "", "also write the resources JSON to this file")
	timeout := flag.Duration("timeout", 5*time.Minute, "overall timeout")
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
	opts := Options{Owner: *owner, Repo: *repo, DryRun: *dryRun, RunWait: *runWait}
	if err := Seed(ctx, client, opts, rep); err != nil {
		rep.Fail("seed github", err)
		os.Exit(1)
	}
	if err := seedkit.WriteResources(*resourcesOut, rep); err != nil {
		rep.Fail("seed github", err)
		os.Exit(1)
	}
}
