// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package crawler_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
)

// TC-18 (P0): Site mirror zip export must NOT silently overwrite a pre-existing .zip file.
func TestChaos_TC18_MirrorZipNoSilentOverwrite(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><h1>Mirror Test</h1></body></html>"))
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	slug := core.SanitizeFileName(strings.ReplaceAll(u.Host, ":", "_"), "site")

	dlDir := t.TempDir()
	existingZip := filepath.Join(dlDir, slug+"-mirror.zip")
	original := []byte("ORIGINAL_USER_ARCHIVE_BYTES_DO_NOT_OVERWRITE")
	if err := os.WriteFile(existingZip, original, 0o644); err != nil {
		t.Fatal(err)
	}

	drv := crawler.NewDriver(nil)
	spec := core.TaskSpec{
		ID:             "tsk_tc18",
		URI:            srv.URL + "/",
		SaveDir:        dlDir,
		MaxDepth:       1,
		MaxConnections: 2,
		BundleArchive:  true,
	}
	if err := drv.Execute(context.Background(), spec, nil); err != nil {
		t.Fatalf("mirror Execute failed: %v", err)
	}

	gotOrig, err := os.ReadFile(existingZip)
	if err != nil {
		t.Fatalf("failed to read original zip: %v", err)
	}
	if !bytes.Equal(gotOrig, original) {
		t.Fatalf("DATA LOSS (P0): mirror zip silently overwrote pre-existing user archive %s", existingZip)
	}

	altZip := filepath.Join(dlDir, slug+"-mirror (1).zip")
	if st, err := os.Stat(altZip); err != nil || st.Size() == 0 {
		t.Fatalf("expected non-colliding mirror archive at %s, err=%v", altZip, err)
	}
}
