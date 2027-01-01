// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package s3

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

func TestS3SigV4ResumeAndRouting(t *testing.T) {
	payload := bytes.Repeat([]byte("siphon-s3-object-"), 2048)
	var sawAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mybucket/data/file.bin" {
			http.NotFound(w, r)
			return
		}
		sawAuth = r.Header.Get("Authorization")
		if !strings.HasPrefix(sawAuth, "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			off, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[off:])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	vault, err := authvault.NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:    "LocalS3",
		HostGlob: "127.0.0.1",
		Scheme:   authvault.SchemeBasic,
		Username: "AKIAEXAMPLE",
		Secret:   "SECRETEXAMPLE",
	})

	drv := NewDriver(vault)
	drv.Endpoint = srv.URL
	drv.Region = "ap-southeast-1"
	drv.Now = func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

	if !drv.Supports("s3://mybucket/data/file.bin") {
		t.Fatal("expected s3:// supported")
	}

	dlDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dlDir, "file.bin.siphon.part"), payload[:512], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "s3-1",
		URI:     "s3://mybucket/data/file.bin",
		SaveDir: dlDir,
	}, nil); err != nil {
		t.Fatalf("S3 Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "file.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("S3 payload mismatch: got %d want %d (err=%v)", len(got), len(payload), err)
	}
	if !strings.Contains(sawAuth, "AKIAEXAMPLE/20270101/ap-southeast-1/s3/aws4_request") {
		t.Fatalf("unexpected SigV4 Authorization header: %q", sawAuth)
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
	snap, err := mgr.Submit(core.TaskSpec{URI: "s3://mybucket/data/file.bin"})
	if err != nil || snap.Spec.Protocol != core.ProtocolS3 {
		t.Fatalf("expected auto-routed ProtocolS3, got %+v err=%v", snap.Spec.Protocol, err)
	}
}
