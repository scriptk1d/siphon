// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bridge_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

func TestNativeMessagingFrameRoundTrip(t *testing.T) {
	type sample struct {
		Action string `json:"action"`
		URL    string `json:"url"`
	}
	var buf bytes.Buffer
	in := sample{Action: "intercept", URL: "https://example.com/archive.tar.zst"}
	if err := bridge.WriteNativeFrame(&buf, in); err != nil {
		t.Fatalf("write frame failed: %v", err)
	}
	var out sample
	if err := bridge.ReadNativeFrame(&buf, &out); err != nil {
		t.Fatalf("read frame failed: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", out, in)
	}
}

func TestExportBrowserExtensionAndManifests(t *testing.T) {
	tmp := t.TempDir()
	extDir, err := bridge.ExportBrowserExtension(filepath.Join(tmp, "ext"))
	if err != nil {
		t.Fatalf("ExportBrowserExtension failed: %v", err)
	}
	for _, browser := range []string{"chrome", "firefox"} {
		for _, rel := range []string{"manifest.json", "background.js", "popup.html", "popup.css", "popup.js", filepath.Join("icons", "icon_32.png")} {
			if _, err := os.Stat(filepath.Join(extDir, browser, rel)); err != nil {
				t.Fatalf("expected exported %s file %s: %v", browser, rel, err)
			}
		}
	}
	chromeManifest, _ := os.ReadFile(filepath.Join(extDir, "chrome", "manifest.json"))
	if !strings.Contains(string(chromeManifest), `"service_worker"`) || strings.Contains(string(chromeManifest), `"scripts"`) {
		t.Fatalf("chrome manifest must use service_worker without scripts: %s", string(chromeManifest))
	}
	firefoxManifest, _ := os.ReadFile(filepath.Join(extDir, "firefox", "manifest.json"))
	if !strings.Contains(string(firefoxManifest), `"scripts"`) || !strings.Contains(string(firefoxManifest), `"siphon@scriptk1d.github.io"`) {
		t.Fatalf("firefox manifest must use scripts and gecko ID: %s", string(firefoxManifest))
	}

	paths, err := bridge.WriteNativeHostManifestsWithExtID("/usr/bin/siphon", filepath.Join(tmp, "hosts"), "abcdefghijklmnopabcdefghijklmnop")
	if err != nil || len(paths) != 2 {
		t.Fatalf("WriteNativeHostManifestsWithExtID failed: paths=%v err=%v", paths, err)
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if !strings.Contains(string(raw), "chrome-extension://abcdefghijklmnopabcdefghijklmnop/") {
		t.Fatalf("expected custom extension ID in manifest, got:\n%s", string(raw))
	}
}

func TestNativeHostSnifferAndConfigBridge(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	endpoint := filepath.Join(tmp, "control.sock")
	srv, err := ipc.NewServer(endpoint, mgr, nil, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Close()

	var inBuf bytes.Buffer
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{Action: "get_config"})
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{
		Action: "report_sniffed",
		Resources: []ipc.SniffedResource{
			{URL: "https://media.example.com/live/index.m3u8", Kind: "stream", FileName: "index.m3u8"},
		},
	})
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{Action: "list_sniffed"})

	var outBuf bytes.Buffer
	if err := bridge.ServeNativeHostLoop(&inBuf, &outBuf, ipc.NewClient(endpoint)); err != nil {
		t.Fatalf("ServeNativeHostLoop: %v", err)
	}

	var resp1, resp2, resp3 map[string]any
	if err := bridge.ReadNativeFrame(&outBuf, &resp1); err != nil || resp1["ok"] != true {
		t.Fatalf("get_config reply failed: %+v err=%v", resp1, err)
	}
	if err := bridge.ReadNativeFrame(&outBuf, &resp2); err != nil || resp2["ok"] != true {
		t.Fatalf("report_sniffed reply failed: %+v err=%v", resp2, err)
	}
	if err := bridge.ReadNativeFrame(&outBuf, &resp3); err != nil || resp3["ok"] != true {
		t.Fatalf("list_sniffed reply failed: %+v err=%v", resp3, err)
	}
	resList, ok := resp3["resources"].([]any)
	if !ok || len(resList) != 1 {
		t.Fatalf("expected 1 sniffed resource, got %+v", resp3["resources"])
	}
}

func TestBridgeSecurityHardening(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	endpoint := filepath.Join(tmp, "control.sock")
	srv, err := ipc.NewServer(endpoint, mgr, nil, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Close()

	// 1. Disallowed schemes must be rejected by ParseSiphonURI.
	if _, err := bridge.ParseSiphonURI("siphon://grab?url=file:///etc/passwd"); err == nil {
		t.Fatal("expected ParseSiphonURI to reject file:// URL")
	}
	if _, err := bridge.ParseSiphonURI("siphon://grab?url=javascript:alert(1)"); err == nil {
		t.Fatal("expected ParseSiphonURI to reject javascript: URL")
	}

	// 2. Disallowed schemes in Native Messaging intercept/mirror must fail, and cookies/auth must be scrubbed from sniffed history.
	var inBuf bytes.Buffer
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{Action: "intercept", URL: "file:///etc/passwd"})
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{Action: "mirror", URL: "javascript:alert(1)"})
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{
		Action: "report_sniffed",
		Resources: []ipc.SniffedResource{
			{URL: "file:///etc/shadow", Kind: "other"},
			{
				URL:      "https://cdn.example.com/v/stream.m3u8",
				Kind:     "stream",
				FileName: "../../evil.m3u8",
				Cookie:   "session=secret123",
				Headers:  map[string]string{"Authorization": "Bearer secret", "Accept": "*/*"},
			},
		},
	})
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{Action: "list_sniffed"})

	var outBuf bytes.Buffer
	if err := bridge.ServeNativeHostLoop(&inBuf, &outBuf, ipc.NewClient(endpoint)); err != nil {
		t.Fatalf("ServeNativeHostLoop: %v", err)
	}

	var r1, r2, r3, r4 map[string]any
	_ = bridge.ReadNativeFrame(&outBuf, &r1)
	_ = bridge.ReadNativeFrame(&outBuf, &r2)
	_ = bridge.ReadNativeFrame(&outBuf, &r3)
	_ = bridge.ReadNativeFrame(&outBuf, &r4)
	if r1["ok"] != false || r2["ok"] != false {
		t.Fatalf("expected file:// and javascript: to be rejected, got r1=%+v r2=%+v", r1, r2)
	}
	items := srv.ListSniffedResources()
	if len(items) != 1 {
		t.Fatalf("expected only 1 valid https sniffed resource, got %d", len(items))
	}
	if items[0].Cookie != "" || items[0].Headers["Authorization"] != "" {
		t.Fatalf("expected Cookie and Authorization to be scrubbed from sniffed history, got %+v", items[0])
	}
	if strings.Contains(items[0].FileName, "..") || strings.Contains(items[0].FileName, "/") {
		t.Fatalf("expected sanitized filename, got %q", items[0].FileName)
	}

	// 3. Valid custom Chrome extension ID replaces placeholder origin instead of keeping it.
	paths, err := bridge.WriteNativeHostManifestsWithExtID("/usr/bin/siphon", filepath.Join(tmp, "hosts-strict"), "abcdefghijklmnopabcdefghijklmnop")
	if err != nil || len(paths) == 0 {
		t.Fatalf("WriteNativeHostManifestsWithExtID: %v", err)
	}
	raw, _ := os.ReadFile(paths[0])
	if strings.Contains(string(raw), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatalf("expected placeholder origin to be replaced when valid ext ID is given: %s", string(raw))
	}
}
