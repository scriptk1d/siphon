// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bridge

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeFrameGuardsAndRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := map[string]string{"action": "ping", "id": "42"}
	if err := WriteNativeFrame(&buf, in); err != nil {
		t.Fatalf("WriteNativeFrame: %v", err)
	}
	var out map[string]string
	if err := ReadNativeFrame(&buf, &out); err != nil {
		t.Fatalf("ReadNativeFrame: %v", err)
	}
	if out["action"] != "ping" || out["id"] != "42" {
		t.Fatalf("round-trip mismatch: %+v", out)
	}

	// Zero-length frame rejected.
	var zero bytes.Buffer
	_ = binary.Write(&zero, binary.LittleEndian, uint32(0))
	if err := ReadNativeFrame(&zero, &out); err == nil {
		t.Fatal("expected error for zero-length frame")
	}

	// Oversized frame header (>1MB) rejected without OOM.
	var huge bytes.Buffer
	_ = binary.Write(&huge, binary.LittleEndian, uint32(16*1024*1024))
	if err := ReadNativeFrame(&huge, &out); err == nil {
		t.Fatal("expected error for oversized frame")
	}

	// Truncated payload rejected.
	var trunc bytes.Buffer
	_ = binary.Write(&trunc, binary.LittleEndian, uint32(10))
	trunc.WriteString("{}")
	if err := ReadNativeFrame(&trunc, &out); err == nil {
		t.Fatal("expected error for truncated frame")
	}
}

func TestValidateBrowserURLAndSanitizeHeaders(t *testing.T) {
	for _, bad := range []string{"", "javascript:alert(1)", "file:///etc/passwd", "data:text/html,hi"} {
		if err := validateBrowserURL(bad, false); err == nil {
			t.Fatalf("expected dangerous URL %q rejected", bad)
		}
	}
	if err := validateBrowserURL("https://example.com/a.zip", false); err != nil {
		t.Fatalf("expected https URL allowed: %v", err)
	}
	if err := validateBrowserURL("magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", true); err != nil {
		t.Fatalf("expected magnet allowed when enabled: %v", err)
	}
	if err := validateBrowserURL("magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", false); err == nil {
		t.Fatal("expected magnet rejected when disabled")
	}

	hdrs := sanitizeBrowserHeaders(map[string]string{
		"Referer":        "https://example.com",
		"Bad\r\nHeader":  "x",
		"X-Injected":     "val\r\nEvil: 1",
		"Host":           "spoof.example",
		"Content-Length": "999",
		"":               "empty-key",
	})
	if hdrs["Referer"] != "https://example.com" {
		t.Fatalf("expected Referer preserved, got %+v", hdrs)
	}
	if _, ok := hdrs["Bad\r\nHeader"]; ok {
		t.Fatal("expected CRLF header key stripped")
	}
	if _, ok := hdrs["X-Injected"]; ok {
		t.Fatal("expected CRLF header value stripped")
	}
}

func TestChromeExtIDManifestsAndExport(t *testing.T) {
	if !isValidChromeExtID(strings.Repeat("a", 32)) {
		t.Fatal("expected valid 32-char Chrome extension ID")
	}
	if isValidChromeExtID("short") || isValidChromeExtID(strings.Repeat("z", 32)) {
		t.Fatal("expected invalid Chrome extension IDs rejected")
	}

	dir := t.TempDir()
	paths, err := WriteNativeHostManifestsWithExtID("/usr/local/bin/siphon", dir, strings.Repeat("b", 32))
	if err != nil {
		t.Fatalf("WriteNativeHostManifestsWithExtID: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("expected generated native host manifests")
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("manifest %s missing: %v", p, err)
		}
	}

	extOut, err := ExportBrowserExtension(filepath.Join(dir, "ext"))
	if err != nil {
		t.Fatalf("ExportBrowserExtension: %v", err)
	}
	if _, err := os.Stat(extOut); err != nil {
		t.Fatalf("exported extension dir missing: %v", err)
	}
}
