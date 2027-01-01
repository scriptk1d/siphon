// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipfs

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

func TestIPFSGatewayFailoverAndRouting(t *testing.T) {
	payload := []byte("hello-ipfs-content-addressed-world")

	badGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer badGW.Close()

	goodGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ipfs/QmTestCID/dir/file.txt" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer goodGW.Close()

	drv := NewDriver(nil)
	drv.Gateways = []string{badGW.URL, goodGW.URL}
	if !drv.Supports("ipfs://QmTestCID/dir/file.txt") || !drv.Supports("ipns://example.com/a") {
		t.Fatal("expected ipfs:// and ipns:// supported")
	}

	dlDir := t.TempDir()
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "ipfs-1",
		URI:     "ipfs://QmTestCID/dir/file.txt",
		SaveDir: dlDir,
	}, nil); err != nil {
		t.Fatalf("IPFS Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "file.txt"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("IPFS payload mismatch: got %q err=%v", string(got), err)
	}

	// Manager auto-routing
	mgr, err := core.NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(drv)
	snap, err := mgr.Submit(core.TaskSpec{URI: "ipfs://QmTestCID/dir/file.txt"})
	if err != nil || snap.Spec.Protocol != core.ProtocolIPFS {
		t.Fatalf("expected auto-routed ProtocolIPFS, got %+v err=%v", snap.Spec.Protocol, err)
	}
}
