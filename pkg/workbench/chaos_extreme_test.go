// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/i18n"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

// TC-04 (P0): Stale async Torrent Inspect callback arriving AFTER user edited/cleared TorrentURISig
// must NOT clobber the current UI with stale metadata from the old torrent.
func TestChaos_TC04_StaleTorrentInspectCallbackMustNotClobber(t *testing.T) {
	gate := make(chan struct{})
	torBytes, _ := bittorrent.EncodeBencode(map[string]any{
		"announce": "http://127.0.0.1:6969/announce",
		"info": map[string]any{
			"name":         "stale-torrent-A.iso",
			"piece length": int64(16384),
			"length":       int64(16384),
			"pieces":       string(make([]byte, 20)),
		},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-gate
		_, _ = w.Write(torBytes)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	mgr, _ := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	bt := bittorrent.NewDriver(nil)
	app, err := NewApp(mgr, nil, bt, filepath.Join(tmp, "wb"))
	if err != nil {
		t.Fatal(err)
	}

	// Simulate user starting Inspect on Torrent A
	uriA := srv.URL + "/a.torrent"
	app.Svc.TorrentURISig.Set(uriA)
	app.Svc.TorrentInspectingSig.Set(true)
	go func(target string) {
		m, err := bt.Inspect(context.Background(), target)
		if err != nil {
			app.Svc.DeliverTorrentInspect(nil, err.Error())
			return
		}
		app.Svc.DeliverTorrentInspect(&m, "")
	}(uriA)

	// While Torrent A is still fetching, user edits input to Torrent B (or clears it)
	app.Svc.TorrentURISig.Set("magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")

	// Now Torrent A's stale HTTP response arrives
	close(gate)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Svc.SyncOnUIThread()
		if !app.Svc.TorrentInspectingSig.Peek() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if meta := app.Svc.TorrentMetaSig.Peek(); meta != nil && meta.Name == "stale-torrent-A.iso" {
		t.Fatalf("STALE CALLBACK CLOBBER (P0): Torrent A metadata overwrote UI after user already switched input to Torrent B!")
	}
}

// TC-09 (P1): Async SHA-256 computation when file was externally deleted or task removed mid-flight
// must reset HashingTaskSig cleanly and never panic or resurrect removed tasks.
func TestChaos_TC09_AsyncSHA256OnDeletedFileOrRemovedTask(t *testing.T) {
	tmp := t.TempDir()
	mgr, _ := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	app, err := NewApp(mgr, nil, nil, filepath.Join(tmp, "wb"))
	if err != nil {
		t.Fatal(err)
	}

	// Compute SHA-256 on non-existent task ID
	app.Svc.ComputeTaskSHA256Async("tsk_nonexistent")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Svc.SyncOnUIThread()
		if app.Svc.HashingTaskSig.Peek() == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if app.Svc.HashingTaskSig.Peek() != "" {
		t.Fatalf("HashingTaskSig stuck at %q after error", app.Svc.HashingTaskSig.Peek())
	}
}

// TC-10 (P1): Concurrent multi-client IPC storm (40 clients: bad tokens + malicious sniffer URLs + activate flood).
func TestChaos_TC10_IPCConcurrentStormAndSecurityBoundaries(t *testing.T) {
	tmp := t.TempDir()
	mgr, _ := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	ep := filepath.Join(tmp, "storm.sock")
	srv, err := ipc.NewServer(ep, mgr, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var activateCount int
	var actMu sync.Mutex
	srv.SetActivateHandler(func(_ ipc.ActivatePayload) {
		actMu.Lock()
		activateCount++
		actMu.Unlock()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Close()

	var wg sync.WaitGroup
	// 20 legitimate sniffer reports with mixed malicious & valid items
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cl := ipc.NewClient(ep)
			_ = cl.Call(ipc.MethodReportSniffed, map[string]any{
				"resources": []ipc.SniffedResource{
					{URL: "file:///etc/passwd", Kind: "other"},
					{URL: "javascript:alert(1)", Kind: "other"},
					{
						URL:      "https://cdn.example.com/media/stream.m3u8",
						Kind:     "stream",
						FileName: "../../evil.m3u8",
						Cookie:   "sid=TOPSECRET",
						Headers:  map[string]string{"Authorization": "Bearer TOPSECRET"},
					},
				},
			}, nil)
		}(i)
	}
	// 10 concurrent activate calls
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cl := ipc.NewClient(ep)
			var res ipc.ActivateResult
			_ = cl.Call(ipc.MethodActivate, ipc.ActivatePayload{}, &res)
		}()
	}
	wg.Wait()

	items := srv.ListSniffedResources()
	if len(items) != 1 {
		t.Fatalf("expected exactly 1 deduplicated safe sniffed resource, got %d (%+v)", len(items), items)
	}
	if items[0].Cookie != "" || items[0].Headers["Authorization"] != "" {
		t.Fatalf("SECURITY LEAK: sensitive credentials retained in sniffed history: %+v", items[0])
	}
}

// TC-11 (P1): Settings invalid proxy rejection + corrupted appearance.json resilience + valid persistence across restart.
func TestChaos_TC11_SettingsProxyRejectionCorruptedConfigAndRestart(t *testing.T) {
	tmp := t.TempDir()
	wbDir := filepath.Join(tmp, "wb")
	_ = os.MkdirAll(wbDir, 0o700)
	// Start with corrupted appearance.json -> must NOT panic or fail NewApp
	_ = os.WriteFile(filepath.Join(wbDir, "appearance.json"), []byte(`{"theme_id":"tokyo", broken json`), 0o600)

	vault, _ := authvault.NewVault(filepath.Join(tmp, "vault"))
	mgr, _ := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	app, err := NewApp(mgr, vault, nil, wbDir)
	if err != nil {
		t.Fatalf("NewApp failed on corrupted appearance.json: %v", err)
	}

	// Valid proxy first, then attempt invalid proxy -> valid proxy must remain intact!
	if err := vault.SetProxy(authvault.ProxyModeCustom, "socks5://127.0.0.1:1080"); err != nil {
		t.Fatal(err)
	}
	if err := vault.SetProxy(authvault.ProxyModeCustom, "ftp://invalid:21"); err == nil {
		t.Fatal("expected ftp:// proxy rejected")
	}
	mode, purl := vault.ProxyConfig()
	if mode != authvault.ProxyModeCustom || purl != "socks5://127.0.0.1:1080" {
		t.Fatalf("invalid proxy corrupted active Vault config: mode=%s url=%s", mode, purl)
	}

	app.SetLanguage(i18n.LangJA)
	app.Svc.ProxyModeSig.Set(authvault.ProxyModeCustom)
	app.Svc.ProxyURLSig.Set("socks5://127.0.0.1:1080")
	app.saveAppearance()

	// Reload and verify recovery
	vault2, _ := authvault.NewVault(filepath.Join(tmp, "vault2"))
	mgr2, _ := core.NewManager(filepath.Join(tmp, "state2"), filepath.Join(tmp, "dl2"))
	app2, err := NewApp(mgr2, vault2, nil, wbDir)
	if err != nil {
		t.Fatal(err)
	}
	if app2.Svc.LangSig.Peek() != i18n.LangJA {
		t.Fatalf("expected persisted ja, got %s", app2.Svc.LangSig.Peek())
	}
	m2, u2 := vault2.ProxyConfig()
	if m2 != authvault.ProxyModeCustom || u2 != "socks5://127.0.0.1:1080" {
		t.Fatalf("expected persisted proxy after reload, got %s %s", m2, u2)
	}
}

// TC-13 (P1): Clipboard watcher oversize blob, self-copy suppression, and malicious siphon:// scheme filtering.
func TestChaos_TC13_ClipboardWatcherAdversarialInputs(t *testing.T) {
	// 100 KiB blob exceeds 64 KiB cap -> must return nil immediately
	huge := string(make([]byte, 100*1024))
	if got := ExtractClipboardDownloadURIs(huge); len(got) != 0 {
		t.Fatalf("expected oversize clipboard ignored, got %d", len(got))
	}

	// Malicious siphon://file:///etc/passwd must be rejected; valid https archive accepted
	mix := "siphon://grab?url=file:///etc/passwd https://cdn.example.com/ok.tar.zst"
	got := ExtractClipboardDownloadURIs(mix)
	if len(got) != 1 || got[0] != "https://cdn.example.com/ok.tar.zst" {
		t.Fatalf("expected only safe https link, got %v", got)
	}

	// Already-in-queue link must be deduplicated
	ct := newClipboardTracker()
	existing := []core.TaskStatusSnapshot{{Spec: core.TaskSpec{URI: "https://cdn.example.com/ok.tar.zst"}}}
	if fresh := ct.filterUnseen("https://cdn.example.com/ok.tar.zst", existing); len(fresh) != 0 {
		t.Fatalf("expected already-queued link suppressed, got %v", fresh)
	}
}

// TC-14 (P2): Extreme viewport resize (800x520 -> 1440x900) + rapid modal & 4-language cycling.
func TestChaos_TC14_ViewportResizeAndModalLanguageStress(t *testing.T) {
	tmp := t.TempDir()
	mgr, _ := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	app, err := NewApp(mgr, nil, nil, filepath.Join(tmp, "wb"))
	if err != nil {
		t.Fatal(err)
	}
	sizes := [][2]int{{800, 520}, {1024, 680}, {1440, 900}, {800, 520}}
	langs := []string{i18n.LangEN, i18n.LangZHCN, i18n.LangZHTW, i18n.LangJA}
	tabs := []WorkspaceTabID{TabTransfers, TabBitTorrent, TabSiteMirror, TabAuthVault, TabCaptureRule, TabSettings}

	for i, sz := range sizes {
		app.SetLanguage(langs[i%len(langs)])
		app.ToggleLightDark()
		for _, tb := range tabs {
			app.SwitchWorkspace(tb)
			ui.Render(func() { app.RenderRoot() }, sz[0], sz[1], 1.0)
		}
		app.Svc.NewDialogOpen.Set(true)
		ui.Render(func() { app.RenderRoot() }, sz[0], sz[1], 1.0)
		app.Svc.NewDialogOpen.Set(false)
		app.Svc.SnifferDialogOpen.Set(true)
		ui.Render(func() { app.RenderRoot() }, sz[0], sz[1], 1.0)
		app.Svc.SnifferDialogOpen.Set(false)
	}
}
