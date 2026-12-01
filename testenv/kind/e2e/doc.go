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

// Package e2e is the local kind connector e2e (docs/e2e.md). It runs the
// normal kei-proxy binary in identity mode against a loopback fake control
// plane that serves a hand-built kei.policy-bundle/v2 bundle, and acts as the
// harness over kei-proxy's owner-only Unix socket: authorize, credential
// release, the provider call, a typed unmarshal of the result, and the audit
// row, for allow and deny cases. The seeded Postgres and the LocalStack secret
// store that holds its DSN run in a kind cluster (testenv/kind). No live Kei
// workspace is involved.
//
// The module is separate so the root contract module stays stdlib-only.
// Without KIND_E2E=1 only the unit tests of the fixture, the fake control
// plane and the audit reader run.
package e2e
