// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"testing"
	"time"

	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
)

func TestHCIGuidelinesUI1ToUI6(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := core.NewManager(tmp+"/store", tmp+"/downloads")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	}()
	vault, err := authvault.NewVault(tmp + "/vault")
	if err != nil {
		t.Fatal(err)
	}
	bt := bittorrent.NewDriver(vault)
	defer bt.Close()

	app, err := NewApp(mgr, vault, bt, tmp+"/prefs")
	if err != nil {
		t.Fatal(err)
	}
	app.SplashActiveSig.Set(false)

	tester := ui.NewTester(func() { app.RenderRoot() }, 1280, 820)
	defer tester.Close()
	tester.Frame()

	// UI1: Batch buttons exist when queue is empty and remain disabled safely (no panic/no-op).
	for _, lbl := range []string{"Resume All", "Pause All", "Clear Finished"} {
		if _, ok := tester.Find(lbl); !ok {
			t.Fatalf("UI1: expected toolbar button %q", lbl)
		}
	}

	// UI2: Danger confirmation modal displays Impact summary and Cancel safely dismisses without executing.
	confirmed := false
	app.Svc.RequestConfirm(
		"Remove Task From Queue",
		"Remove \"sample.iso\" from the transfer list?",
		"This removes the task entry from Siphon. Downloaded files on disk are kept.",
		"Confirm Remove",
		dialog.SeverityDanger,
		func() { confirmed = true },
	)
	tester.Frame()
	if _, ok := tester.Find("Remove Task From Queue"); !ok {
		t.Fatal("UI2: expected Danger confirmation modal title")
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatalf("UI2: click Cancel on Danger dialog: %v", err)
	}
	tester.Frame()
	if confirmed {
		t.Fatal("UI2: Cancel must never execute destructive confirmation callback")
	}
	if app.Svc.Confirm.Open.Peek() {
		t.Fatal("UI2: expected confirmation dialog closed after Cancel")
	}

	// UI3: Danger toast is retained in Toast.Recent() and accessible via Recent Notifications pill (>=24px).
	tid := app.Svc.Toast.Push("Download Error", "Checksum mismatch on sample.iso", feedback.ToneDanger)
	app.Svc.Toast.Dismiss(tid)
	tester.Frame()
	if len(app.Svc.Toast.Recent()) == 0 {
		t.Fatal("UI3: expected Toast.Recent() to retain dismissed danger alert")
	}
	rect, ok := tester.Find("Recent Notifications")
	if !ok {
		t.Fatal("UI3: expected Recent Notifications pill in titlebar")
	}
	// UI4: Minimum 24px hit target on compact titlebar notification pill.
	if rect.H < 24 || rect.W < 24 {
		t.Fatalf("UI4: expected Recent Notifications button >= 24x24, got %.1fx%.1f", rect.W, rect.H)
	}
	if err := tester.Click("Recent Notifications"); err != nil {
		t.Fatalf("UI3: click Recent Notifications: %v", err)
	}
	tester.Frame()
	if !app.Svc.RecentNotifOpen.Peek() {
		t.Fatal("UI3: expected Recent Notifications modal to open")
	}
	app.Svc.RecentNotifOpen.Set(false)
	tester.Frame()

	// UI5: Inline SHA-256 validation preserves user input and blocks invalid submission.
	app.Svc.NewDialogOpen.Set(true)
	app.NewURLSig.Set("https://example.com/archive.tar.zst")
	app.NewSHA256Sig.Set("not-a-valid-sha256")
	tester.Frame()
	if errMsg := validateSHA256Input(app.NewSHA256Sig.Peek()); errMsg == "" {
		t.Fatal("UI5: expected validation error for malformed SHA-256")
	}
	if _, ok := tester.Find("Expected 64 hex characters (got 18)"); !ok {
		t.Fatalf("UI5: expected inline SHA-256 error message in New Download modal, texts=%v", tester.Texts())
	}
	if app.NewURLSig.Peek() != "https://example.com/archive.tar.zst" || app.NewSHA256Sig.Peek() != "not-a-valid-sha256" {
		t.Fatal("UI5: inline validation must preserve user input")
	}
	app.Svc.NewDialogOpen.Set(false)
	app.NewURLSig.Set("")
	app.NewSHA256Sig.Set("")
	tester.Frame()

	// UI6: Settings workspace mounts synchronized numeric input beside speed-limit slider without errors.
	app.SwitchWorkspace(TabSettings)
	tester.Frame()
	if _, ok := tester.Find("Bandwidth & Speed Control"); !ok {
		t.Fatal("UI6: expected Bandwidth & Speed Control section in Settings workspace")
	}
	if _, ok := tester.Find("Apply Limit"); !ok {
		t.Fatal("UI6: expected Apply Limit control beside synchronized slider input")
	}
}

func TestConfirmWithOptionDeleteLocalFilesToggle(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := core.NewManager(tmp+"/store", tmp+"/downloads")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	}()
	vault, err := authvault.NewVault(tmp + "/vault")
	if err != nil {
		t.Fatal(err)
	}
	bt := bittorrent.NewDriver(vault)
	defer bt.Close()
	app, err := NewApp(mgr, vault, bt, tmp+"/prefs")
	if err != nil {
		t.Fatal(err)
	}
	app.SplashActiveSig.Set(false)
	tester := ui.NewTester(func() { app.RenderRoot() }, 1280, 820)
	defer tester.Close()
	tester.Frame()

	// Open remove confirmation with delete-local-files checkbox (default unchecked).
	gotChecked := true
	called := false
	app.Svc.RequestConfirmWithOption(
		app.Svc.TPeek("transfers.confirm.remove_title"),
		app.Svc.TPeek("transfers.confirm.remove_msg", "demo.iso"),
		app.Svc.TPeek("transfers.confirm.remove_impact"),
		app.Svc.TPeek("transfers.confirm.remove_impact_delete"),
		app.Svc.TPeek("transfers.confirm.remove_delete_files"),
		app.Svc.TPeek("transfers.confirm.remove_btn"),
		false,
		dialog.SeverityDanger,
		func(deleteFiles bool) {
			called = true
			gotChecked = deleteFiles
		},
	)
	tester.Frame()
	if _, ok := tester.Find("Also delete local files from disk (including partial files)"); !ok {
		t.Fatalf("expected delete-local-files checkbox label in modal, texts=%v", tester.Texts())
	}
	if err := tester.Click("Confirm Remove"); err != nil {
		t.Fatalf("click Confirm Remove (unchecked): %v", err)
	}
	tester.Frame()
	if !called || gotChecked {
		t.Fatalf("expected callback(false) when unchecked, got called=%v checked=%v", called, gotChecked)
	}

	// Re-open, check the box, verify danger impact text updates, and confirm -> callback(true).
	called = false
	gotChecked = false
	app.Svc.RequestConfirmWithOption(
		app.Svc.TPeek("transfers.confirm.remove_title"),
		app.Svc.TPeek("transfers.confirm.remove_msg", "demo.iso"),
		app.Svc.TPeek("transfers.confirm.remove_impact"),
		app.Svc.TPeek("transfers.confirm.remove_impact_delete"),
		app.Svc.TPeek("transfers.confirm.remove_delete_files"),
		app.Svc.TPeek("transfers.confirm.remove_btn"),
		false,
		dialog.SeverityDanger,
		func(deleteFiles bool) {
			called = true
			gotChecked = deleteFiles
		},
	)
	tester.Frame()
	if err := tester.Click("Also delete local files from disk (including partial files)"); err != nil {
		t.Fatalf("click delete-local-files checkbox: %v", err)
	}
	tester.Frame()
	if !app.Svc.Confirm.Checked.Peek() {
		t.Fatal("expected Checked signal to become true after clicking checkbox")
	}
	if _, ok := tester.Find("This removes the task and permanently deletes its downloaded and temporary files from disk. This cannot be undone."); !ok {
		t.Fatalf("expected destructive impact warning after checking box, texts=%v", tester.Texts())
	}
	if err := tester.Click("Confirm Remove"); err != nil {
		t.Fatalf("click Confirm Remove (checked): %v", err)
	}
	tester.Frame()
	if !called || !gotChecked {
		t.Fatalf("expected callback(true) when checked, got called=%v checked=%v", called, gotChecked)
	}
}
