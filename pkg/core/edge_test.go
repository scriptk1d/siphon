// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSafeIOAndSanitizeBoundaries(t *testing.T) {
	if got := SanitizeFileName("", "fallback.bin"); got != "fallback.bin" {
		t.Fatalf("empty sanitize = %q", got)
	}
	if got := SanitizeFileName("../../etc/passwd", "fallback.bin"); strings.Contains(got, "..") || strings.Contains(got, "/") {
		t.Fatalf("traversal not sanitized: %q", got)
	}
	if got := SanitizeFileName("CON", "fallback.bin"); got == "CON" {
		t.Fatalf("Windows reserved name not sanitized: %q", got)
	}

	base := t.TempDir()
	if _, err := SafeJoinUnder(base, "../escape.txt"); err == nil {
		t.Fatal("expected path traversal rejected by SafeJoinUnder")
	}
	safe, err := SafeJoinUnder(base, "sub/file.bin")
	if err != nil || !strings.HasPrefix(safe, base) {
		t.Fatalf("SafeJoinUnder valid = (%q, %v)", safe, err)
	}

	target := filepath.Join(base, "atomic.json")
	if err := WriteFileAtomic(target, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	uniq := UniqueDestPath(target, nil)
	if uniq == target {
		t.Fatalf("expected UniqueDestPath to pick new path when target exists, got %q", uniq)
	}
	PreserveCorruptFile(target)
	matches, err := filepath.Glob(target + ".corrupt.*.bak")
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected forensic backup copy, got %v (err=%v)", matches, err)
	}
	if raw, err := os.ReadFile(matches[0]); err != nil || string(raw) != `{"ok":true}` {
		t.Fatalf("backup content mismatch: %q (err=%v)", string(raw), err)
	}
}

func TestLimiterExpandAndCategoryHelpers(t *testing.T) {
	rl := NewRateLimiter(0)
	if rl.LimitBPS() != 0 {
		t.Fatalf("expected unlimited 0, got %d", rl.LimitBPS())
	}
	if err := rl.WaitN(context.Background(), 1024); err != nil {
		t.Fatalf("unlimited WaitN failed: %v", err)
	}
	rl.SetLimitBPS(1024)
	if rl.LimitBPS() != 1024 {
		t.Fatalf("expected limit 1024, got %d", rl.LimitBPS())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_ = rl.WaitN(ctx, 1024*1024) // must return promptly on ctx timeout

	expanded := ExpandURLPatterns("https://example.com/part-[01-03].bin")
	if len(expanded) != 3 || expanded[0] != "https://example.com/part-01.bin" || expanded[2] != "https://example.com/part-03.bin" {
		t.Fatalf("ExpandURLPatterns = %v", expanded)
	}
	if empty := ExpandURLPatterns("   \n\t "); len(empty) != 0 {
		t.Fatalf("expected empty expansion, got %v", empty)
	}

	if got := InferCategorySubdir(ProtocolSegmentedHTTP, "archive.tar.zst"); got == "" {
		t.Fatal("expected non-empty category subdir for archive")
	}
	if got := InferCategorySubdir(ProtocolBitTorrent, "ubuntu.iso"); got == "" {
		t.Fatal("expected non-empty category subdir for torrent")
	}

	uris := ExportQueueURIs([]TaskStatusSnapshot{
		{Spec: TaskSpec{URI: "https://a.example/1"}},
		{Spec: TaskSpec{URI: "https://b.example/2"}},
	})
	if !strings.Contains(uris, "https://a.example/1") || !strings.Contains(uris, "https://b.example/2") {
		t.Fatalf("ExportQueueURIs = %q", uris)
	}

	mgr, err := NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	if err := mgr.SetDefaultSaveDir("   "); err == nil {
		t.Fatal("expected empty default save dir rejected")
	}
}

func TestRemoveAndClearCompletedDeleteLocalFilesAndSidecars(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(filepath.Join(dir, "store"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Shutdown(context.Background())

	// 1. Single task removal with deleteFiles=true removes payload, .siphon.part, .siphon.meta, and .tmp.
	payload := filepath.Join(dir, "iso.bin")
	for _, p := range []string{payload, payload + ".siphon.part", payload + ".siphon.meta", payload + ".tmp"} {
		if err := os.WriteFile(p, []byte("residual"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mgr.mu.Lock()
	mgr.tasks["t-single"] = &managedTask{
		snap: TaskStatusSnapshot{
			Spec:     TaskSpec{ID: "t-single", SaveDir: dir, URI: "https://example.com/iso.bin"},
			State:    StatePaused,
			DestPath: payload,
		},
	}
	mgr.order = append(mgr.order, "t-single")
	mgr.mu.Unlock()

	if !mgr.Remove("t-single", true) {
		t.Fatal("expected Remove(t-single, true) to succeed")
	}
	for _, p := range []string{payload, payload + ".siphon.part", payload + ".siphon.meta", payload + ".tmp"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted, stat err=%v", p, err)
		}
	}

	// 2. Directory download output inside SaveDir is recursively removed, while SaveDir itself is protected.
	subDir := filepath.Join(dir, "site-mirror")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.tasks["t-dir"] = &managedTask{
		snap: TaskStatusSnapshot{
			Spec:     TaskSpec{ID: "t-dir", SaveDir: dir, URI: "https://example.com/"},
			State:    StateCompleted,
			DestPath: subDir,
		},
	}
	mgr.tasks["t-guard"] = &managedTask{
		snap: TaskStatusSnapshot{
			Spec:     TaskSpec{ID: "t-guard", SaveDir: dir, URI: "https://example.com/guard"},
			State:    StateCompleted,
			DestPath: dir,
		},
	}
	mgr.order = append(mgr.order, "t-dir", "t-guard")
	mgr.mu.Unlock()

	if removed := mgr.ClearCompletedWithFiles(true); removed != 2 {
		t.Fatalf("expected 2 completed tasks removed, got %d", removed)
	}
	if _, err := os.Stat(subDir); !os.IsNotExist(err) {
		t.Fatalf("expected nested task directory %s to be deleted", subDir)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("SaveDir must never be deleted by ClearCompletedWithFiles: %v", err)
	}

	// 3. ClearCompletedWithFiles(false) keeps disk files intact.
	keptFile := filepath.Join(dir, "kept.zip")
	if err := os.WriteFile(keptFile, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.tasks["t-keep"] = &managedTask{
		snap: TaskStatusSnapshot{
			Spec:     TaskSpec{ID: "t-keep", SaveDir: dir, URI: "https://example.com/kept.zip"},
			State:    StateCanceled,
			DestPath: keptFile,
		},
	}
	mgr.order = append(mgr.order, "t-keep")
	mgr.mu.Unlock()

	if removed := mgr.ClearCompletedWithFiles(false); removed != 1 {
		t.Fatalf("expected 1 canceled task removed, got %d", removed)
	}
	if _, err := os.Stat(keptFile); err != nil {
		t.Fatalf("expected keptFile to remain when deleteFiles=false: %v", err)
	}
}
