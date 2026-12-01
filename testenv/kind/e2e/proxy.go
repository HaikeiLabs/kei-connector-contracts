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
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ProxyConfig is the environment of the kei-proxy under test.
type ProxyConfig struct {
	// Binary is the kei-proxy executable.
	Binary string
	// ControlPlaneURL is the fake control plane.
	ControlPlaneURL string
	// SecretsEndpoint is the LocalStack Secrets Manager endpoint.
	SecretsEndpoint string
	// Dir holds the state directory, socket and audit spool. Keep it short:
	// a Unix socket path is limited to about 100 bytes.
	Dir string
}

// SocketPath is the daemon socket.
func (c ProxyConfig) SocketPath() string { return filepath.Join(c.Dir, "rt.sock") }

// AuditPath is the local audit spool.
func (c ProxyConfig) AuditPath() string { return filepath.Join(c.Dir, "audit.jsonl") }

// env is built from scratch so no KEI_* or AWS_* value from the operator's
// shell reaches the proxy. Every credential here is a fake or a LocalStack
// placeholder.
func (c ProxyConfig) env() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + c.Dir,
		"TMPDIR=" + c.Dir,
		"KEI_RUNTIME_TOKEN=" + RuntimeToken,
		"KEI_RUNTIME_CONTROL_PLANE_URL=" + c.ControlPlaneURL,
		"KEI_RUNTIME_STATE_DIR=" + filepath.Join(c.Dir, "state"),
		"KEI_RUNTIME_SOCKET_PATH=" + c.SocketPath(),
		// serve also opens a TCP listener (default :8085, all interfaces);
		// keep it on loopback with a kernel-chosen port.
		"KEI_PROXY_LISTEN_ADDR=127.0.0.1:0",
		"KEI_PROXY_AUDIT=" + c.AuditPath(),
		"KEI_CREDENTIAL_RELEASE=identity",
		"KEI_CREDENTIAL_RELEASE_URL=" + c.ControlPlaneURL,
		"KEI_TOKENLESS_OWNER_SESSION=false",
		"KEI_SECRETS_BACKEND=" + SecretsBackend,
		"KEI_AWS_SECRETS_MANAGER_ENDPOINT=" + c.SecretsEndpoint,
		// credential sync requires a sync key even when no delivery is
		// pending; the fake queue is always empty, so it is never used.
		"KEI_CREDENTIAL_SYNC_KEY_ID=kind-e2e-sync-key",
		"KEI_CREDENTIAL_SYNC_PRIVATE_KEY=kind-e2e-unused",
		"AWS_ACCESS_KEY_ID=test",
		"AWS_SECRET_ACCESS_KEY=test",
		"AWS_REGION=us-east-1",
		"AWS_EC2_METADATA_DISABLED=true",
	}
	return env
}

// Run runs one kei-proxy subcommand to completion.
func (c ProxyConfig) Run(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, c.Binary, args...)
	cmd.Env = c.env()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	return out.String(), errb.String(), err
}

// Daemon is a running kei-proxy serve.
type Daemon struct {
	cmd    *exec.Cmd
	output *lockedBuffer
	done   chan error
}

// Serve starts kei-proxy serve and waits until /readyz answers 200.
func (c ProxyConfig) Serve(ctx context.Context, ready time.Duration) (*Daemon, error) {
	cmd := exec.Command(c.Binary, "serve")
	cmd.Env = c.env()
	buf := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = buf, buf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	d := &Daemon{cmd: cmd, output: buf, done: make(chan error, 1)}
	go func() { d.done <- cmd.Wait() }()
	h := NewHarness(c.SocketPath(), RuntimeToken)
	deadline := time.Now().Add(ready)
	for time.Now().Before(deadline) {
		select {
		case err := <-d.done:
			d.done <- err
			return d, fmt.Errorf("kei-proxy serve exited before ready: %v", err)
		case <-ctx.Done():
			return d, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		if h.Ready(ctx) {
			return d, nil
		}
	}
	return d, errors.New("kei-proxy serve not ready in time")
}

// Output is everything the daemon wrote so far.
func (d *Daemon) Output() string { return d.output.String() }

// Stop interrupts the daemon and waits for it to exit.
func (d *Daemon) Stop() {
	if d == nil || d.cmd.Process == nil {
		return
	}
	_ = d.cmd.Process.Signal(os.Interrupt)
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
		_ = d.cmd.Process.Kill()
		<-d.done
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Redact replaces every non-empty secret in s.
func Redact(s string, secrets ...string) string {
	for _, v := range secrets {
		if v != "" {
			s = strings.ReplaceAll(s, v, "[REDACTED]")
		}
	}
	return s
}
