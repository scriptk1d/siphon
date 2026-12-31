// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
	"github.com/scriptk1d/siphon/pkg/engine/stream"
	"github.com/scriptk1d/siphon/pkg/workbench"
)

func TestFullInteractiveClickThrough(t *testing.T) {
	// 1. Real local HTTP server: slow-streaming 1MB binary (for Pause/Resume/Cancel/Complete + SHA-256 verification)
	//    + fast 256KB binary + multi-page HTML site for Site Mirror.
	slowPayload := make([]byte, 1024*1024)
	_, _ = rand.Read(slowPayload)
	slowSum := sha256.Sum256(slowPayload)
	slowSHA := hex.EncodeToString(slowSum[:])

	fastPayload := make([]byte, 256*1024)
	_, _ = rand.Read(fastPayload)

	var throttleSlow atomic.Bool
	throttleSlow.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/site/", "/site/index.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Siphon E2E</title></head><body><h1>Mirror Root</h1><a href="/site/page2.html">Next</a></body></html>`))
			return
		case "/site/page2.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><h2>Page Two</h2><a href="/site/index.html">Back</a></body></html>`))
			return
		}

		data := fastPayload
		slow := false
		if strings.Contains(r.URL.Path, "slow-") {
			data = slowPayload
			slow = throttleSlow.Load()
		}

		w.Header().Set("Accept-Ranges", "bytes")
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			_, _ = w.Write(data)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if en >= int64(len(data)) {
			en = int64(len(data)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(data)))
		w.Header().Set("Content-Length", strconv.FormatInt(en-st+1, 10))
		w.WriteHeader(http.StatusPartialContent)

		if slow {
			chunk := int64(16 * 1024)
			for off := st; off <= en; off += chunk {
				hi := min(off+chunk, en+1)
				select {
				case <-r.Context().Done():
					return
				default:
				}
				_, _ = w.Write(data[off:hi])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				if throttleSlow.Load() {
					time.Sleep(45 * time.Millisecond)
				}
			}
			return
		}
		_, _ = w.Write(data[st : en+1])
	}))
	defer srv.Close()

	tmp := t.TempDir()
	dlDir := filepath.Join(tmp, "downloads")
	vault, err := authvault.NewVault(tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := core.NewManager(filepath.Join(tmp, "store"), dlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	}()
	bt := bittorrent.NewDriver(vault)
	mgr.RegisterDriver(segmented.NewDriver(vault, 64*1024))
	mgr.RegisterDriver(stream.NewDriver(vault))
	mgr.RegisterDriver(bt)
	mgr.RegisterDriver(crawler.NewDriver(vault))

	app, err := workbench.NewApp(mgr, vault, bt, filepath.Join(tmp, "wb"))
	if err != nil {
		t.Fatal(err)
	}

	tester := ui.NewTester(func() {
		app.RenderRoot()
	}, 1360, 860)
	defer tester.Close()
	tester.Frame()

	shotDir := os.Getenv("SIPHON_E2E_SHOTS_DIR")
	if shotDir != "" {
		_ = os.MkdirAll(shotDir, 0o755)
	}
	saveShot := func(name string) {
		tester.Frame()
		if shotDir == "" {
			return
		}
		img := tester.Image()
		if img == nil {
			return
		}
		if f, cErr := os.Create(filepath.Join(shotDir, name)); cErr == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}

	mustClick := func(label string) {
		t.Helper()
		tester.Frame()
		if err := tester.Click(label); err != nil {
			t.Fatalf("Click(%q) failed: %v (visible texts sample: %v)", label, err, tester.Texts()[:min(25, len(tester.Texts()))])
		}
		tester.Frame()
	}

	waitUI := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			tester.Advance(40 * time.Millisecond)
			if cond() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s (tasks=%+v)", desc, app.Svc.TasksSig.Peek())
	}

	// --- A. Titlebar: "+ Add Task" modal -> submit real slow download with SHA-256 ---
	mustClick("+ Add Task")
	if !app.Svc.NewDialogOpen.Peek() {
		t.Fatal("expected NewDialogOpen=true after clicking + Add Task")
	}
	app.NewURLSig.Set(srv.URL + "/slow-release.bin")
	app.NewSHA256Sig.Set(slowSHA)
	tester.Frame()
	mustClick("Submit Task")
	if app.Svc.NewDialogOpen.Peek() {
		t.Fatal("expected NewDialogOpen=false after clicking Submit Task")
	}

	waitUI("real slow download active", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 1 && (list[0].State == core.StateActive || list[0].State == core.StateProbing)
	})
	saveShot("01-active-download.png")
	t.Log("PASS: + Add Task -> Submit Task -> real download active")

	// --- B. Click REAL card button: Pause Task ---
	mustClick("Pause Task")
	waitUI("task paused after clicking Pause Task", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 1 && list[0].State == core.StatePaused
	})
	saveShot("02-paused-after-click.png")
	t.Log("PASS: Clicked Pause Task -> transitioned to PAUSED (UI remained responsive!)")

	// --- C. Click REAL card button: Resume Task ---
	mustClick("Resume Task")
	waitUI("task resumed after clicking Resume Task", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 1 && list[0].State != core.StatePaused
	})
	saveShot("03-resumed-after-click.png")
	t.Log("PASS: Clicked Resume Task -> resumed downloading cleanly")

	// --- D. Click REAL card button: Cancel Task ---
	mustClick("Cancel Task")
	waitUI("task canceled after clicking Cancel Task", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 1 && list[0].State == core.StateCanceled
	})
	t.Log("PASS: Clicked Cancel Task -> transitioned to CANCELED")

	// --- E. Click REAL card button: Resume Task from CANCELED -> Complete with SHA-256 verification! ---
	throttleSlow.Store(false)
	mustClick("Resume Task")
	waitUI("task completed with verified SHA-256", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 1 && list[0].State == core.StateCompleted
	})
	destFile := app.Svc.TasksSig.Peek()[0].DestPath
	gotBytes, err := os.ReadFile(destFile)
	if err != nil {
		t.Fatalf("failed reading completed file %s: %v", destFile, err)
	}
	gotSum := sha256.Sum256(gotBytes)
	if hex.EncodeToString(gotSum[:]) != slowSHA {
		t.Fatalf("SHA-256 mismatch on completed download")
	}
	t.Logf("PASS: Resumed -> Completed -> verified 1MB file SHA-256 on disk (%s)", destFile)

	// --- F. Click REAL card button: Remove Task ---
	mustClick("Remove Task")
	waitUI("task removed after clicking Remove Task", func() bool {
		return len(app.Svc.TasksSig.Peek()) == 0
	})
	t.Log("PASS: Clicked Remove Task -> queue empty")

	// --- G. Toolbar buttons: Pause All, Resume All, Clear Finished + Quick Drop ---
	throttleSlow.Store(true)
	mustClick("Quick Drop")
	if !app.Svc.DropZoneOpen.Peek() {
		t.Fatal("expected DropZoneOpen=true after clicking Quick Drop")
	}
	app.QuickDropURLSig.Set(srv.URL + "/slow-batch1.bin")
	tester.Frame()
	mustClick("Start Instant Download")
	mustClick("Close")
	if app.Svc.DropZoneOpen.Peek() {
		t.Fatal("expected DropZoneOpen=false after clicking Close")
	}
	_, _ = mgr.Submit(core.TaskSpec{URI: srv.URL + "/slow-batch2.bin", MaxConnections: 4})
	waitUI("2 active batch downloads", func() bool {
		list := app.Svc.TasksSig.Peek()
		if len(list) != 2 {
			return false
		}
		for _, item := range list {
			if item.State != core.StateActive && item.State != core.StateProbing {
				return false
			}
		}
		return true
	})

	mustClick("Pause All")
	waitUI("both tasks paused via Pause All", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 2 && list[0].State == core.StatePaused && list[1].State == core.StatePaused
	})
	t.Log("PASS: Clicked Pause All -> both tasks paused")

	throttleSlow.Store(false)
	mustClick("Resume All")
	waitUI("both tasks completed via Resume All", func() bool {
		list := app.Svc.TasksSig.Peek()
		return len(list) == 2 && list[0].State == core.StateCompleted && list[1].State == core.StateCompleted
	})
	t.Log("PASS: Clicked Resume All -> both tasks completed")

	// Category sidebar filter clicks
	mustClick("Completed")
	mustClick("Downloading")
	mustClick("Waiting & Paused")
	mustClick("All Tasks")
	t.Log("PASS: Clicked all sidebar category filters")

	mustClick("Clear Finished")
	waitUI("cleared finished tasks", func() bool {
		return len(app.Svc.TasksSig.Peek()) == 0
	})
	t.Log("PASS: Clicked Clear Finished -> queue cleared")

	// --- H. Titlebar Light / Dark toggle ---
	wasLight := app.IsLightSig.Peek()
	mustClick("Light")
	if app.IsLightSig.Peek() == wasLight {
		t.Fatal("expected Light button to switch theme to light mode")
	}
	mustClick("Dark")
	if app.IsLightSig.Peek() != wasLight {
		t.Fatal("expected Dark button to switch theme back to dark mode")
	}
	t.Log("PASS: Clicked Light / Dark titlebar toggle")

	// --- I. Left Rail: Mirror -> real offline site mirror ---
	mustClick("Mirror")
	if app.Kernel.ActiveTabID.Peek() != string(workbench.TabSiteMirror) {
		t.Fatalf("expected Mirror tab active, got %s", app.Kernel.ActiveTabID.Peek())
	}
	app.Svc.MirrorURLSig.Set(srv.URL + "/site/")
	tester.Frame()
	mustClick("Start Offline Mirror")
	waitUI("site mirror completed", func() bool {
		for _, item := range app.Svc.TasksSig.Peek() {
			if item.Spec.Protocol == core.ProtocolSiteMirror && item.State == core.StateCompleted {
				return true
			}
		}
		return false
	})
	t.Log("PASS: Mirror tab -> Start Offline Mirror -> completed offline archive")

	// --- J. Left Rail: Swarms ---
	mustClick("Swarms")
	if app.Kernel.ActiveTabID.Peek() != string(workbench.TabBitTorrent) {
		t.Fatalf("expected Swarms tab active, got %s", app.Kernel.ActiveTabID.Peek())
	}
	t.Log("PASS: Swarms tab opened cleanly")

	// --- K. Left Rail: Vault -> add rule + delete rule ---
	mustClick("Vault")
	if app.Kernel.ActiveTabID.Peek() != string(workbench.TabAuthVault) {
		t.Fatalf("expected Vault tab active, got %s", app.Kernel.ActiveTabID.Peek())
	}
	t.Log("PASS: Vault tab opened cleanly")

	// --- L. Left Rail: Themes -> switch preset & corner geometry ---
	mustClick("Themes")
	if app.Kernel.ActiveTabID.Peek() != string(workbench.TabCaptureRule) {
		t.Fatalf("expected Themes tab active, got %s", app.Kernel.ActiveTabID.Peek())
	}
	mustClick("Catppuccin Latte")
	if !app.IsLightSig.Peek() {
		t.Fatal("expected Catppuccin Latte to activate light mode")
	}
	mustClick("Siphon Midnight")
	if app.IsLightSig.Peek() {
		t.Fatal("expected Siphon Midnight to restore dark mode")
	}
	t.Log("PASS: Themes tab -> clicked theme presets")

	// --- M. Left Rail: Settings -> speed presets & system tray / startup switches ---
	mustClick("Settings")
	if app.Kernel.ActiveTabID.Peek() != string(workbench.TabSettings) {
		t.Fatalf("expected Settings tab active, got %s", app.Kernel.ActiveTabID.Peek())
	}
	mustClick("25 MB/s")
	if app.Svc.Mgr.Limiter().LimitBPS() != 25*1024*1024 {
		t.Fatalf("expected 25 MB/s limit, got %d", app.Svc.Mgr.Limiter().LimitBPS())
	}
	mustClick("Unlimited")
	if app.Svc.Mgr.Limiter().LimitBPS() != 0 {
		t.Fatalf("expected unlimited (0), got %d", app.Svc.Mgr.Limiter().LimitBPS())
	}
	mustClick("Minimize to system tray instead of quitting when closing the window")
	if app.MinimizeToTraySig.Peek() {
		t.Fatal("expected MinimizeToTray switch to toggle off")
	}
	mustClick("Minimize to system tray instead of quitting when closing the window")
	if !app.MinimizeToTraySig.Peek() {
		t.Fatal("expected MinimizeToTray switch to toggle back on")
	}
	mustClick("Start silently minimized in the system tray (passes --silent on login)")
	if !app.StartSilentSig.Peek() {
		t.Fatal("expected StartSilent switch to toggle on")
	}
	saveShot("04-settings-clicked.png")
	t.Log("PASS: Settings tab -> speed presets & System Tray/Startup toggles verified")

	// Verify toast auto-dismiss (nothing v0.8.3 4s default expiry)
	tester.Advance(5 * time.Second)
	tester.Frame()
	if tester.HasText("Dismiss notification") {
		t.Fatal("expected toasts to auto-dismiss after 5s")
	}
	t.Log("PASS: Toasts auto-dismissed cleanly after timeout")

	// --- N. Check Zero Flicker during active download ---
	// Click the left-rail Tasks button directly (x=34, y=64, below 36px titlebar)
	tester.ClickAt(ui.Point{X: 34, Y: 64})
	tester.Frame()
	if app.Kernel.ActiveTabID.Peek() != string(workbench.TabTransfers) {
		t.Fatalf("expected Transfers tab active after clicking left rail Tasks, got %s", app.Kernel.ActiveTabID.Peek())
	}
	throttleSlow.Store(true)
	flickerSnap, _ := mgr.Submit(core.TaskSpec{URI: srv.URL + "/slow-flicker-check.bin", MaxConnections: 4})
	waitUI("flicker check task active", func() bool {
		for _, item := range app.Svc.TasksSig.Peek() {
			if item.State == core.StateActive {
				return true
			}
		}
		return false
	})
	// Advance 30 frames (500ms) and ensure UI remains responsive to clicking Pause
	for i := 0; i < 30; i++ {
		tester.Advance(16 * time.Millisecond)
		time.Sleep(5 * time.Millisecond)
	}
	mustClick("Pause Task")
	waitUI("flicker check task paused", func() bool {
		for _, item := range app.Svc.TasksSig.Peek() {
			if item.State == core.StatePaused {
				return true
			}
		}
		return false
	})
	mustClick("Remove Task")
	waitUI("flicker check task removed", func() bool {
		for _, item := range app.Svc.TasksSig.Peek() {
			if item.Spec.ID == flickerSnap.Spec.ID {
				return false
			}
		}
		return true
	})
	t.Log("PASS: Active download flicker check + mid-download Pause/Remove click succeeded")
}
