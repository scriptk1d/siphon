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

	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
	"github.com/scriptk1d/siphon/pkg/engine/stream"
	"github.com/scriptk1d/siphon/pkg/workbench"
)

func TestWorkbenchEndToEndInteractionsAndZeroRadius(t *testing.T) {
	payload := make([]byte, 512*1024)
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
	if app.ThemeMgr.RadiusSM() != 0 || app.ThemeMgr.RadiusMD() != 0 || app.ThemeMgr.RadiusLG() != 0 {
		t.Fatalf("expected strict 0px sharp industrial radius tokens, got %+v", app.ThemeMgr.Tokens())
	}

	tester := ui.NewTester(func() {
		app.RenderRoot()
	}, 1280, 800)
	defer tester.Close()

	// Verify frameless TitleBar OS drag region.
	if !tester.DragRegionAt(ui.Point{X: 520, Y: 14}) {
		t.Fatal("expected top 0px TitleBar to register OS window drag region")
	}

	// Submit a real multi-connection download through the GUI state and step through all 5 unified workspace tabs.
	snap, err := app.Svc.Mgr.Submit(core.TaskSpec{
		URI:            srv.URL + "/sdk-linux-amd64.tar.zst",
		MaxConnections: 8,
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mgr.Get(snap.Spec.ID)
		if cur.State == core.StateCompleted {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	app.Svc.RefreshTasks()
	tester.Frame()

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

	// Render real pixel frame to guarantee zero panic or layout failure across the visual tree.
	app.SwitchWorkspace(workbench.TabTransfers)
	app.Svc.DropZoneOpen.Set(true)
	img := ui.Render(func() {
		app.RenderRoot()
	}, 1280, 800, 1.5)
	if img.Bounds().Dx() != 1920 || img.Bounds().Dy() != 1200 {
		t.Fatalf("unexpected rendered frame dimensions: %v", img.Bounds())
	}
}
