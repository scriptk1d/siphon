// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package webdav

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

func TestWebDAVPropfindResumeAuthAndRouting(t *testing.T) {
	payload := bytes.Repeat([]byte("siphon-webdav-"), 4096)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/protected.bin" {
			u, p, ok := r.BasicAuth()
			if !ok || u != "bob" || p != "hunter2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if r.Method == "PROPFIND" {
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:propstat><D:prop><D:getcontentlength>%d</D:getcontentlength></D:prop></D:propstat></D:response></D:multistatus>`, len(payload))
			return
		}
		if r.URL.Path == "/missing.bin" {
			http.NotFound(w, r)
			return
		}
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			startStr := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
			if off, err := strconv.Atoi(startStr); err == nil && off >= 0 && off < len(payload) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(payload)-1, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[off:])
				return
			}
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	davBase := strings.Replace(srv.URL, "http://", "webdav://", 1)
	vault, err := authvault.NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:    "LocalDAV",
		HostGlob: "127.0.0.1",
		Scheme:   authvault.SchemeBasic,
		Username: "bob",
		Secret:   "hunter2",
	})

	drv := NewDriver(vault)
	for _, uri := range []string{"dav://h/a", "davs://h/a", "webdav://h/a", "webdavs://h/a"} {
		if !drv.Supports(uri) {
			t.Fatalf("expected WebDAV driver to support %s", uri)
		}
	}

	// 1. Authenticated PROPFIND + Range resume download.
	dlDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dlDir, "protected.bin.siphon.part"), payload[:1024], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "dav-1",
		URI:     davBase + "/protected.bin",
		SaveDir: dlDir,
	}, nil); err != nil {
		t.Fatalf("WebDAV Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "protected.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("WebDAV payload mismatch: got %d bytes, want %d (err=%v)", len(got), len(payload), err)
	}

	// 2. Unauthorized returns error.
	unauth := NewDriver(nil)
	if err := unauth.Execute(context.Background(), core.TaskSpec{
		ID:      "dav-401",
		URI:     davBase + "/protected.bin",
		SaveDir: t.TempDir(),
	}, nil); err == nil {
		t.Fatal("expected 401 error without credentials")
	}

	// 3. 404 returns error.
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "dav-404",
		URI:     davBase + "/missing.bin",
		SaveDir: t.TempDir(),
	}, nil); err == nil {
		t.Fatal("expected 404 error")
	}

	// 4. Manager auto-routing.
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
	snap, err := mgr.Submit(core.TaskSpec{URI: strings.Replace(srv.URL, "http://", "dav://", 1) + "/public.bin"})
	if err != nil {
		t.Fatalf("Manager Submit dav: %v", err)
	}
	if snap.Spec.Protocol != core.ProtocolWebDAV {
		t.Fatalf("expected auto-routed ProtocolWebDAV, got %q", snap.Spec.Protocol)
	}
}
