// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package metalink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

func TestMetalinkV4AndV3ParseAndFailover(t *testing.T) {
	payload := []byte("metalink-verified-payload-content-0123456789")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad":
			w.WriteHeader(http.StatusInternalServerError)
		case "/corrupt":
			_, _ = w.Write([]byte("wrong-bytes"))
		case "/good":
			_, _ = w.Write(payload)
		case "/pkg.meta4":
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="pkg.tar.zst">
    <size>%d</size>
    <hash type="sha-256">%s</hash>
    <url priority="1">%s/bad</url>
    <url priority="2">%s/corrupt</url>
    <url priority="3">%s/good</url>
  </file>
</metalink>`, len(payload), hexSum, "http://"+r.Host, "http://"+r.Host, "http://"+r.Host)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Metalink v3 parsing check
	v3 := []byte(`<metalink version="3.0"><files><file name="a.iso"><size>42</size>
<verification><hash type="sha256">` + hexSum + `</hash></verification>
<resources><url preference="10">https://slow.example/a.iso</url>
<url preference="90">https://fast.example/a.iso</url></resources></file></files></metalink>`)
	e, err := ParseXML(v3)
	if err != nil {
		t.Fatalf("ParseXML v3: %v", err)
	}
	if e.Name != "a.iso" || e.Size != 42 || e.URLs[0] != "https://fast.example/a.iso" {
		t.Fatalf("unexpected v3 entry: %+v", e)
	}

	// Execute v4 with failover past 500 and corrupt mirror to good mirror with SHA-256 check
	drv := NewDriver(nil)
	if !drv.Supports(srv.URL + "/pkg.meta4") {
		t.Fatal("expected .meta4 supported")
	}
	dlDir := t.TempDir()
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "ml-1",
		URI:     srv.URL + "/pkg.meta4",
		SaveDir: dlDir,
	}, nil); err != nil {
		t.Fatalf("Metalink Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "pkg.tar.zst"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %q err=%v", string(got), err)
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
	snap, err := mgr.Submit(core.TaskSpec{URI: srv.URL + "/pkg.meta4"})
	if err != nil || snap.Spec.Protocol != core.ProtocolMetalink {
		t.Fatalf("expected auto-routed ProtocolMetalink, got %+v err=%v", snap.Spec.Protocol, err)
	}
}
