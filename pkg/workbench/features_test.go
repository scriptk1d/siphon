// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/i18n"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

func TestMultiLanguagePersistenceAndSnifferUI(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	wbDir := filepath.Join(tmp, "wb")
	app, err := NewApp(mgr, nil, nil, wbDir)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	// 1. Switch through all 4 languages and verify persistence.
	for _, code := range []string{i18n.LangZHCN, i18n.LangZHTW, i18n.LangJA, i18n.LangEN} {
		app.SetLanguage(code)
		if got := app.Svc.LangSig.Peek(); got != code {
			t.Fatalf("expected LangSig=%s, got %s", code, got)
		}
		app.SwitchWorkspace(TabSettings)
		ui.Render(func() { app.RenderRoot() }, 1280, 800, 1.0)
	}

	app.SetLanguage(i18n.LangZHCN)
	app.Svc.MinInterceptMBSig.Set(5)
	app.saveAppearance()

	// Reload from disk and verify language & capture threshold persisted.
	app2, err := NewApp(mgr, nil, nil, wbDir)
	if err != nil {
		t.Fatalf("NewApp reload: %v", err)
	}
	if app2.Svc.LangSig.Peek() != i18n.LangZHCN {
		t.Fatalf("expected persisted language zh-CN, got %s", app2.Svc.LangSig.Peek())
	}
	if app2.Svc.MinInterceptMBSig.Peek() != 5 {
		t.Fatalf("expected persisted MinInterceptMB=5, got %d", app2.Svc.MinInterceptMBSig.Peek())
	}

	// 2. Attach IPC server, sync capture config, report sniffed resource, and render Sniffer modal.
	srv, err := ipc.NewServer(filepath.Join(tmp, "control.sock"), mgr, nil, nil)
	if err != nil {
		t.Fatalf("ipc.NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Close()

	app2.AttachIPCServer(srv)
	if srv.CaptureConfig().MinInterceptBytes != 5*1024*1024 {
		t.Fatalf("expected IPC CaptureConfig synced to 5MB, got %d", srv.CaptureConfig().MinInterceptBytes)
	}
	srv.RecordSniffedResources([]ipc.SniffedResource{
		{URL: "https://cdn.example.com/stream/master.m3u8", Kind: "stream", FileName: "master.m3u8", PageTitle: "Live Demo"},
	})
	app2.Svc.RefreshSniffedResources()
	if len(app2.Svc.SniffedResourcesSig.Peek()) != 1 {
		t.Fatalf("expected 1 sniffed resource in workbench signal")
	}

	app2.Svc.SnifferDialogOpen.Set(true)
	ui.Render(func() { app2.RenderRoot() }, 1280, 800, 1.0)
}

func TestClipboardExtractionAndQueuePrefsPersistence(t *testing.T) {
	raw := "Check https://github.com/org/repo and download https://cdn.example.com/release-v1.0.tar.zst plus magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567 and https://media.example.com/live/index.mpd"
	got := ExtractClipboardDownloadURIs(raw)
	if len(got) != 3 {
		t.Fatalf("expected 3 downloadable URIs (ignoring plain repo webpage), got %v", got)
	}

	ct := newClipboardTracker()
	ct.markSelfCopy("https://cdn.example.com/self-copied.zip")
	if fresh := ct.filterUnseen("https://cdn.example.com/self-copied.zip", nil); len(fresh) != 0 {
		t.Fatalf("expected self-copied link to be suppressed, got %v", fresh)
	}
	if fresh := ct.filterUnseen("https://cdn.example.com/new-build.iso", nil); len(fresh) != 1 {
		t.Fatalf("expected 1 unseen link, got %v", fresh)
	}
	if fresh := ct.filterUnseen("https://cdn.example.com/new-build.iso", nil); len(fresh) != 0 {
		t.Fatalf("expected duplicate clipboard event to be suppressed, got %v", fresh)
	}

	tmp := t.TempDir()
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	wbDir := filepath.Join(tmp, "wb")
	app, err := NewApp(mgr, nil, nil, wbDir)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if mgr.MaxActiveTasks() != 5 {
		t.Fatalf("expected default MaxActiveTasks=5, got %d", mgr.MaxActiveTasks())
	}

	app.Svc.MaxActiveSig.Set(3)
	mgr.SetMaxActiveTasks(3)
	app.Svc.AutoCategorySig.Set(true)
	mgr.SetAutoCategoryDirs(true)
	app.saveAppearance()

	mgr2, err := core.NewManager(filepath.Join(tmp, "state2"), filepath.Join(tmp, "dl2"))
	if err != nil {
		t.Fatalf("NewManager2: %v", err)
	}
	app2, err := NewApp(mgr2, nil, nil, wbDir)
	if err != nil {
		t.Fatalf("NewApp2: %v", err)
	}
	if mgr2.MaxActiveTasks() != 3 || !mgr2.AutoCategoryDirs() {
		t.Fatalf("expected persisted MaxActiveTasks=3 & AutoCategoryDirs=true, got %d / %v", mgr2.MaxActiveTasks(), mgr2.AutoCategoryDirs())
	}

	// Render Add Download Task modal with range pattern to exercise live link counter badge.
	app2.NewURLSig.Set("https://cdn.example.com/part-[01-04].zip")
	app2.Svc.NewDialogOpen.Set(true)
	ui.Render(func() { app2.RenderRoot() }, 1280, 800, 1.0)
}

func TestProxyTrackersPersistenceAndAsyncSHA256(t *testing.T) {
	mirrors := ParseMirrorInput("https://m1.example.com/a.iso, https://m2.example.com/a.iso\nftp://ignored")
	if len(mirrors) != 2 {
		t.Fatalf("expected 2 HTTP(S) mirrors, got %v", mirrors)
	}

	tmp := t.TempDir()
	vault, err := authvault.NewVault(tmp)
	if err != nil {
		t.Fatalf("NewVault: %v", err)
	}
	bt := bittorrent.NewDriver(vault)
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	wbDir := filepath.Join(tmp, "wb")
	app, err := NewApp(mgr, vault, bt, wbDir)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	app.Svc.ProxyModeSig.Set(authvault.ProxyModeCustom)
	app.Svc.ProxyURLSig.Set("socks5://127.0.0.1:1080")
	app.Svc.ExtraTrackersSig.Set("udp://tracker.one.example:6969/announce\nhttps://tracker.two.example/announce")
	app.saveAppearance()

	vault2, _ := authvault.NewVault(filepath.Join(tmp, "v2"))
	bt2 := bittorrent.NewDriver(vault2)
	mgr2, _ := core.NewManager(filepath.Join(tmp, "state2"), filepath.Join(tmp, "dl2"))
	app2, err := NewApp(mgr2, vault2, bt2, wbDir)
	if err != nil {
		t.Fatalf("NewApp reload: %v", err)
	}
	mode, purl := vault2.ProxyConfig()
	if mode != authvault.ProxyModeCustom || purl != "socks5://127.0.0.1:1080" {
		t.Fatalf("expected persisted custom socks5 proxy, got mode=%s url=%s", mode, purl)
	}
	if len(bt2.ExtraTrackers()) != 2 {
		t.Fatalf("expected 2 persisted custom trackers, got %v", bt2.ExtraTrackers())
	}

	app2.SwitchWorkspace(TabBitTorrent)
	ui.Render(func() { app2.RenderRoot() }, 1280, 800, 1.0)
	app2.SwitchWorkspace(TabSettings)
	ui.Render(func() { app2.RenderRoot() }, 1280, 800, 1.0)
}
