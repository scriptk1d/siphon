// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipc

import (
	"context"
	"os"
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Helper subprocess entry used by TestChaos_TC15_SIGKILLStaleSocketRecovery.
func TestChaos_TC15_HelperIPCProcess(t *testing.T) {
	ep := os.Getenv("SIPHON_CHAOS_IPC_ENDPOINT")
	if ep == "" {
		return
	}
	srv, err := NewServer(ep, nil, nil, nil)
	if err != nil {
		t.Fatalf("helper NewServer failed: %v", err)
	}
	defer srv.Close()
	_ = srv.Serve(context.Background())
}

// TC-15 (P0): Abrupt OS SIGKILL leaves a stale Unix socket and rpc.token on disk;
// restarting Siphon on the same endpoint must detect the dead peer, clean up the stale socket,
// rotate rpc.token, and serve new clients cleanly.
func TestChaos_TC15_SIGKILLStaleSocketRecovery(t *testing.T) {
	rtDir := t.TempDir()
	ep := filepath.Join(rtDir, "siphon.sock")

	cmd := exec.Command(os.Args[0], "-test.run=^TestChaos_TC15_HelperIPCProcess$")
	cmd.Env = append(os.Environ(), "SIPHON_CHAOS_IPC_ENDPOINT="+ep)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to spawn IPC helper subprocess: %v", err)
	}

	// Wait for helper IPC server to come online and respond to Ping.
	cl := NewClient(ep)
	deadline := time.Now().Add(5 * time.Second)
	online := false
	for time.Now().Before(deadline) {
		if cl.Ping() == nil {
			online = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !online {
		_ = cmd.Process.Kill()
		t.Fatalf("helper IPC subprocess never became reachable at %s; output=%s", ep, outBuf.String())
	}

	tok1, err := os.ReadFile(tokenPathFor(ep))
	if err != nil || len(tok1) == 0 {
		_ = cmd.Process.Kill()
		t.Fatalf("expected rpc.token to exist before SIGKILL: err=%v", err)
	}

	// Abruptly terminate the process via SIGKILL (no graceful Close).
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL failed: %v", err)
	}
	_, _ = cmd.Process.Wait()

	// Verify dead instance is no longer reachable, yet stale endpoint file remains on disk.
	if cl.Ping() == nil {
		t.Fatalf("expected Ping to fail after SIGKILL")
	}
	if _, err := os.Stat(ep); err != nil {
		t.Fatalf("expected stale endpoint artifact %s to remain after SIGKILL: %v", ep, err)
	}

	// Start a fresh server on the exact same endpoint: must recover cleanly and rotate token.
	srv2, err := NewServer(ep, nil, nil, nil)
	if err != nil {
		t.Fatalf("RECOVERY FAILED (P0): NewServer could not recover stale socket after SIGKILL: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv2.Serve(ctx) }()
	defer srv2.Close()

	if err := NewClient(ep).Ping(); err != nil {
		t.Fatalf("expected recovered server to respond to Ping: %v", err)
	}

	tok2, err := os.ReadFile(tokenPathFor(ep))
	if err != nil || len(tok2) == 0 {
		t.Fatalf("expected rotated rpc.token after recovery: err=%v", err)
	}
	if string(tok1) == string(tok2) {
		t.Fatalf("SECURITY (P1): rpc.token was not rotated across restart")
	}
}
