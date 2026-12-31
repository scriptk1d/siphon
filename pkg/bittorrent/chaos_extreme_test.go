// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"bytes"
	"context"
	"crypto/sha1"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
)

// TC-20 (P0): BitTorrent WebSeed download must NOT silently overwrite an existing user file,
// and must reject SHA-1 piece corruption without leaving a bogus completed file on disk.
func TestChaos_TC20_WebSeedNoOverwriteAndPieceCorruption(t *testing.T) {
	goodPayload := bytes.Repeat([]byte("BT_WEBSEED_GOOD_"), 1024) // 16 KiB
	badPayload := bytes.Repeat([]byte("BT_WEBSEED_EVIL_"), 1024)
	pieceHash := sha1.Sum(goodPayload)

	var serveCorrupt bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/seed/payload.bin":
			if serveCorrupt {
				_, _ = w.Write(badPayload)
			} else {
				_, _ = w.Write(goodPayload)
			}
		case "/test.torrent":
			raw, _ := EncodeBencode(map[string]any{
				"announce": "http://127.0.0.1:1/announce",
				"url-list": srv.URL + "/seed/",
				"info": map[string]any{
					"name":         "payload.bin",
					"piece length": int64(len(goodPayload)),
					"length":       int64(len(goodPayload)),
					"pieces":       string(pieceHash[:]),
				},
			})
			_, _ = w.Write(raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Part A: Pre-existing unrelated user file must not be silently overwritten.
	dlDir := t.TempDir()
	existing := filepath.Join(dlDir, "payload.bin")
	userOrig := []byte("ORIGINAL_USER_FILE_MUST_SURVIVE")
	if err := os.WriteFile(existing, userOrig, 0o644); err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(nil)
	spec := core.TaskSpec{
		ID:      "tsk_tc20_a",
		URI:     srv.URL + "/test.torrent",
		SaveDir: dlDir,
	}
	if err := drv.Execute(context.Background(), spec, nil); err != nil {
		t.Fatalf("WebSeed Execute failed: %v", err)
	}

	gotOrig, err := os.ReadFile(existing)
	if err != nil || !bytes.Equal(gotOrig, userOrig) {
		t.Fatalf("DATA LOSS (P0): BitTorrent WebSeed silently overwrote existing user file %s", existing)
	}
	alt := filepath.Join(dlDir, "payload (1).bin")
	gotNew, err := os.ReadFile(alt)
	if err != nil || !bytes.Equal(gotNew, goodPayload) {
		t.Fatalf("expected verified WebSeed output at %s, err=%v", alt, err)
	}

	// Part B: Corrupted piece must fail with SHA-1 mismatch and leave no corrupted final file.
	serveCorrupt = true
	corruptDir := t.TempDir()
	specBad := core.TaskSpec{
		ID:      "tsk_tc20_b",
		URI:     srv.URL + "/test.torrent",
		SaveDir: corruptDir,
	}
	if err := drv.Execute(context.Background(), specBad, nil); err == nil {
		t.Fatalf("FALSE SUCCESS (P0): WebSeed accepted corrupted SHA-1 piece without error")
	}
	if _, err := os.Stat(filepath.Join(corruptDir, "payload.bin")); !os.IsNotExist(err) {
		t.Fatalf("expected no final file left on disk after SHA-1 mismatch")
	}
	if _, err := os.Stat(filepath.Join(corruptDir, "payload.bin.siphon.part")); !os.IsNotExist(err) {
		t.Fatalf("expected temp .siphon.part cleaned up after SHA-1 mismatch")
	}
}
