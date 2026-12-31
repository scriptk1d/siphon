// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/scriptk1d/nothing/ui"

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
