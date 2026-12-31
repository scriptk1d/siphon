// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package stream

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
)

// TC-17 (P0): HLS stream merge must NOT silently overwrite a pre-existing unrelated user file.
func TestChaos_TC17_StreamNoSilentOverwriteExistingFile(t *testing.T) {
	segData := []byte("HLS_SEGMENT_PAYLOAD_DATA_1234567890")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg0.ts\n#EXT-X-ENDLIST\n"))
		case "/seg0.ts":
			_, _ = w.Write(segData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dlDir := t.TempDir()
	existing := filepath.Join(dlDir, "clip.ts")
	original := []byte("PREEXISTING_USER_VIDEO_DO_NOT_OVERWRITE")
	if err := os.WriteFile(existing, original, 0o644); err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(nil)
	spec := core.TaskSpec{
		ID:             "tsk_tc17",
		URI:            srv.URL + "/live.m3u8",
		SaveDir:        dlDir,
		FileName:       "clip.ts",
		MaxConnections: 2,
	}
	if err := drv.Execute(context.Background(), spec, nil); err != nil {
		t.Fatalf("stream Execute failed: %v", err)
	}

	gotOrig, err := os.ReadFile(existing)
	if err != nil {
		t.Fatalf("failed to read original file: %v", err)
	}
	if !bytes.Equal(gotOrig, original) {
		t.Fatalf("DATA LOSS (P0): stream download silently overwrote existing user file %s", existing)
	}

	alt := filepath.Join(dlDir, "clip (1).ts")
	gotNew, err := os.ReadFile(alt)
	if err != nil {
		t.Fatalf("expected non-colliding output at %s: %v", alt, err)
	}
	if !bytes.Equal(gotNew, segData) {
		t.Fatalf("new stream output mismatch: got %q want %q", gotNew, segData)
	}
}
