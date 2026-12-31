// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench_test

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
	"github.com/scriptk1d/siphon/pkg/engine/stream"
	"github.com/scriptk1d/siphon/pkg/workbench"
)

func TestWorkbenchThemesStartupAnimationAndConcurrentFrames(t *testing.T) {
	payload := make([]byte, 768*1024)
	_, _ = rand.Read(payload)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if en >= int64(len(payload)) {
			en = int64(len(payload)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(en-st+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[st : en+1])
	}))
	defer srv.Close()

	tmp := t.TempDir()
	vault, err := authvault.NewVault(tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := core.NewManager(filepath.Join(tmp, "store"), filepath.Join(tmp, "downloads"))
	if err != nil {
		t.Fatal(err)
	}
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
	}, 1280, 800)
	defer tester.Close()

	if !tester.DragRegionAt(ui.Point{X: 460, Y: 14}) {
		t.Fatal("expected frameless TitleBar to register OS window drag region")
	}

	// 1. Exercise Startup Splash Animation across keyframes (0.25, 0.72, 1.0)
	app.SplashActiveSig.Set(true)
	for _, prog := range []float32{0.25, 0.72, 1.0} {
		app.SplashProgressOverride = prog
		tester.Frame()
	}
	app.SplashProgressOverride = -1
	app.SplashActiveSig.Set(false)
	tester.Frame()

	// 2. Submit concurrent background transfers WHILE stepping UI frames to prove zero cross-goroutine Signal race!
	snap, err := app.Svc.Mgr.Submit(core.TaskSpec{
		URI:            srv.URL + "/sdk-linux-amd64.tar.zst",
		MaxConnections: 8,
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		cur, _ := mgr.Get(snap.Spec.ID)
		if cur.State == core.StateCompleted {
			break
		}
		time.Sleep(8 * time.Millisecond)
	}
	app.Svc.RefreshTasks()
	tester.Frame()

	// 3. Step through all 5 workspace tabs
	for _, tabID := range []workbench.WorkspaceTabID{
		workbench.TabTransfers,
		workbench.TabBitTorrent,
		workbench.TabSiteMirror,
		workbench.TabAuthVault,
		workbench.TabCaptureRule,
	} {
		app.SwitchWorkspace(tabID)
		tester.Frame()
		if app.Kernel.ActiveTabID.Peek() != string(tabID) {
			t.Fatalf("expected active workspace tab %q, got %q", tabID, app.Kernel.ActiveTabID.Peek())
		}
	}

	// 4. Exercise all 10 Dark & Light curated themes and all 3 corner geometries (8px, 4px, 0px)
	for _, preset := range workbench.CuratedThemePresets() {
		app.ApplyThemePreset(preset.ID)
		tester.Frame()
		if app.IsLightSig.Peek() != preset.IsLight {
			t.Fatalf("theme %s IsLight mismatch: got %v, want %v", preset.ID, app.IsLightSig.Peek(), preset.IsLight)
		}
	}
	for _, rad := range []float32{theme.RadiusSharp, theme.RadiusCompact, theme.RadiusRounded} {
		app.SetCornerGeometry(rad)
		tester.Frame()
	}

	// 5. Render full high-DPI RGBA pixel frame
	app.ApplyThemePreset("Siphon Midnight")
	app.SwitchWorkspace(workbench.TabTransfers)
	app.Svc.DropZoneOpen.Set(true)
	img := ui.Render(func() {
		app.RenderRoot()
	}, 1280, 800, 1.5)
	if img.Bounds().Dx() != 1920 || img.Bounds().Dy() != 1200 {
		t.Fatalf("unexpected rendered frame dimensions: %v", img.Bounds())
	}
}

func BenchmarkWorkbench60FPSFrameRender(b *testing.B) {
	tmp := b.TempDir()
	vault, _ := authvault.NewVault(tmp)
	mgr, err := core.NewManager(filepath.Join(tmp, "store"), filepath.Join(tmp, "downloads"))
	if err != nil {
		b.Fatal(err)
	}
	bt := bittorrent.NewDriver(vault)
	app, err := workbench.NewApp(mgr, vault, bt, filepath.Join(tmp, "wb"))
	if err != nil {
		b.Fatal(err)
	}
	tester := ui.NewTester(func() {
		app.RenderRoot()
	}, 1280, 800)
	defer tester.Close()
	tester.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tester.Frame()
	}
}
