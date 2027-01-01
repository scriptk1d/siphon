// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package stream

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
)

func TestDASHHelpersAndErrors(t *testing.T) {
	if !IsMPDPayload("https://cdn.example/video.mpd?token=1", nil) {
		t.Fatal("expected .mpd URL recognized")
	}
	if !IsMPDPayload("https://cdn.example/manifest", []byte(`<MPD xmlns="urn:mpeg:dash:schema:mpd:2011"></MPD>`)) {
		t.Fatal("expected MPD XML body recognized")
	}
	if IsMPDPayload("https://cdn.example/file.zip", []byte("PK\x03\x04")) {
		t.Fatal("expected zip payload rejected as MPD")
	}

	if d := parseISODurationSeconds("PT1H2M3.5S"); d != 3723.5 {
		t.Fatalf("parseISODurationSeconds(PT1H2M3.5S) = %v, want 3723.5", d)
	}
	if d := parseISODurationSeconds("invalid"); d != 0 {
		t.Fatalf("expected 0 for invalid duration, got %v", d)
	}

	got := expandDASHTemplate("seg-$RepresentationID$-$Bandwidth$-$Number%04d$-$Time$.m4s", "v1080", 4500000, 7, 1200)
	if got != "seg-v1080-4500000-0007-1200.m4s" {
		t.Fatalf("expandDASHTemplate = %q", got)
	}

	if _, _, err := ParseMPD("https://cdn.example/a.mpd", []byte("<broken")); err == nil {
		t.Fatal("expected error for malformed MPD XML")
	}
	if _, _, err := ParseMPD("https://cdn.example/a.mpd", []byte(`<MPD></MPD>`)); err == nil {
		t.Fatal("expected error for empty MPD")
	}
}

func TestDecryptAES128CBCGuardsAndRoundTrip(t *testing.T) {
	key := []byte("0123456789abcdef")
	plain := []byte("hello-stream-seg") // exact 16 bytes
	pad := bytes.Repeat([]byte{16}, 16)
	padded := append(append([]byte(nil), plain...), pad...)

	block, _ := aes.NewCipher(key)
	iv := make([]byte, aes.BlockSize)
	iv[15] = 5
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, padded)

	dec, err := decryptAES128CBC(ct, key, nil, 5)
	if err != nil {
		t.Fatalf("decryptAES128CBC: %v", err)
	}
	if !bytes.Equal(dec, plain) {
		t.Fatalf("decrypt mismatch: got %q, want %q", dec, plain)
	}

	if _, err := decryptAES128CBC(ct, []byte("short"), nil, 0); err == nil {
		t.Fatal("expected error for invalid key length")
	}
	if _, err := decryptAES128CBC([]byte("not-block-aligned"), key, nil, 0); err == nil {
		t.Fatal("expected error for non-block-aligned ciphertext")
	}
}

func TestParseM3U8VariantsAndInvalid(t *testing.T) {
	master := `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360
low/index.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=4500000,RESOLUTION=1920x1080
high/index.m3u8
`
	variant, segs, err := ParseM3U8("https://video.example/master.m3u8", []byte(master))
	if err != nil {
		t.Fatalf("ParseM3U8 master: %v", err)
	}
	if !strings.HasSuffix(variant, "/high/index.m3u8") {
		t.Fatalf("expected highest bandwidth variant, got %q", variant)
	}
	if len(segs) != 0 {
		t.Fatalf("expected no media segments for master playlist, got %d", len(segs))
	}

	v2, s2, err := ParseM3U8("https://video.example/empty.m3u8", []byte("#EXTM3U\n"))
	if err != nil || v2 != "" || len(s2) != 0 {
		t.Fatalf("empty playlist = (%q, %d, %v), want empty nil", v2, len(s2), err)
	}
}

func TestStreamDriverSupportsAndExecuteErrors(t *testing.T) {
	d := NewDriver(nil)
	if !d.Supports("https://cdn.example/live.m3u8") || !d.Supports("https://cdn.example/live.mpd") {
		t.Fatal("expected stream driver to support m3u8 and mpd")
	}
	if d.Supports("https://cdn.example/archive.zip") {
		t.Fatal("stream driver should not claim generic zip")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	err := d.Execute(context.Background(), core.TaskSpec{
		ID:       "t1",
		URI:      srv.URL + "/missing.m3u8",
		SaveDir:  t.TempDir(),
		FileName: filepath.Base("out.ts"),
	}, nil)
	if err == nil {
		t.Fatal("expected Execute error on 404 playlist")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = d.Execute(ctx, core.TaskSpec{
		ID:      "t2",
		URI:     srv.URL + "/missing.m3u8",
		SaveDir: t.TempDir(),
	}, nil)
	if err == nil {
		t.Fatal("expected Execute error on canceled context")
	}
}
