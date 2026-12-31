// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type gatedTestDriver struct {
	mu      sync.Mutex
	gates   map[string]chan struct{}
	running atomic.Int32
	peak    atomic.Int32
}

func newGatedTestDriver() *gatedTestDriver {
	return &gatedTestDriver{gates: make(map[string]chan struct{})}
}

func (d *gatedTestDriver) Kind() ProtocolKind { return ProtocolSegmentedHTTP }
func (d *gatedTestDriver) Supports(uri string) bool {
	return strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://")
}

func (d *gatedTestDriver) gateFor(uri string) chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	ch, ok := d.gates[uri]
	if !ok {
		ch = make(chan struct{})
		d.gates[uri] = ch
	}
	return ch
}

func (d *gatedTestDriver) release(uri string) {
	d.mu.Lock()
	ch, ok := d.gates[uri]
	if !ok {
		ch = make(chan struct{})
		d.gates[uri] = ch
	}
	d.mu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (d *gatedTestDriver) Execute(ctx context.Context, spec TaskSpec, rep ProgressReporter) error {
	cur := d.running.Add(1)
	for {
		old := d.peak.Load()
		if cur <= old || d.peak.CompareAndSwap(old, cur) {
			break
		}
	}
	defer d.running.Add(-1)

	rep.SetState(StateActive, "Downloading")
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-d.gateFor(spec.URI):
		return nil
	}
}

func TestQueueConcurrencySchedulerAndAutoCategory(t *testing.T) {
	tmp := t.TempDir()
	defaultDir := filepath.Join(tmp, "Downloads")
	mgr, err := NewManager(filepath.Join(tmp, "state"), defaultDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	drv := newGatedTestDriver()
	mgr.RegisterDriver(drv)
	mgr.SetMaxActiveTasks(2)
	mgr.SetAutoCategoryDirs(true)

	s1, err := mgr.Submit(TaskSpec{URI: "https://cdn.example.com/sdk-v1.tar.zst"})
	if err != nil {
		t.Fatalf("Submit 1: %v", err)
	}
	s2, err := mgr.Submit(TaskSpec{URI: "https://cdn.example.com/clip.mp4"})
	if err != nil {
		t.Fatalf("Submit 2: %v", err)
	}
	s3, err := mgr.Submit(TaskSpec{URI: "https://cdn.example.com/manual.pdf"})
	if err != nil {
		t.Fatalf("Submit 3: %v", err)
	}
	s4, err := mgr.Submit(TaskSpec{URI: "https://cdn.example.com/installer.dmg"})
	if err != nil {
		t.Fatalf("Submit 4: %v", err)
	}

	// Verify auto-category subfolder routing.
	if filepath.Base(s1.Spec.SaveDir) != "Archives" {
		t.Fatalf("expected Archives subfolder, got %s", s1.Spec.SaveDir)
	}
	if filepath.Base(s2.Spec.SaveDir) != "Videos" {
		t.Fatalf("expected Videos subfolder, got %s", s2.Spec.SaveDir)
	}
	if filepath.Base(s3.Spec.SaveDir) != "Documents" {
		t.Fatalf("expected Documents subfolder, got %s", s3.Spec.SaveDir)
	}
	if filepath.Base(s4.Spec.SaveDir) != "Programs" {
		t.Fatalf("expected Programs subfolder, got %s", s4.Spec.SaveDir)
	}

	// Task 3 and 4 must wait in StateQueued while 1 and 2 occupy the 2 active slots.
	time.Sleep(40 * time.Millisecond)
	g3, _ := mgr.Get(s3.Spec.ID)
	g4, _ := mgr.Get(s4.Spec.ID)
	if g3.State != StateQueued || g4.State != StateQueued {
		t.Fatalf("expected tasks 3 & 4 queued, got %s and %s", g3.State, g4.State)
	}
	if drv.peak.Load() > 2 {
		t.Fatalf("expected peak active <= 2, got %d", drv.peak.Load())
	}

	// Completing task 1 must automatically promote task 3 (FIFO) while task 4 stays queued.
	drv.release(s1.Spec.URI)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		g1, _ := mgr.Get(s1.Spec.ID)
		g3, _ = mgr.Get(s3.Spec.ID)
		if g1.State == StateCompleted && (g3.State == StateActive || g3.State == StateProbing) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	g3, _ = mgr.Get(s3.Spec.ID)
	g4, _ = mgr.Get(s4.Spec.ID)
	if g3.State != StateActive && g3.State != StateProbing {
		t.Fatalf("expected task 3 promoted to active, got %s", g3.State)
	}
	if g4.State != StateQueued {
		t.Fatalf("expected task 4 still queued, got %s", g4.State)
	}

	// Raising MaxActiveTasks to 3 must immediately promote task 4 without waiting.
	mgr.SetMaxActiveTasks(3)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		g4, _ = mgr.Get(s4.Spec.ID)
		if g4.State == StateActive || g4.State == StateProbing {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if g4.State != StateActive && g4.State != StateProbing {
		t.Fatalf("expected task 4 promoted after SetMaxActiveTasks(3), got %s", g4.State)
	}

	drv.release(s2.Spec.URI)
	drv.release(s3.Spec.URI)
	drv.release(s4.Spec.URI)
}

func TestExpandURLPatterns(t *testing.T) {
	in := "# Batch parts\nhttps://cdn.example.com/archive.part[01-04].rar\nhttps://img.example.com/p-[2-6:2].png\nhttp://[::1]:8080/single.bin\n"
	got := ExpandURLPatterns(in)
	want := []string{
		"https://cdn.example.com/archive.part01.rar",
		"https://cdn.example.com/archive.part02.rar",
		"https://cdn.example.com/archive.part03.rar",
		"https://cdn.example.com/archive.part04.rar",
		"https://img.example.com/p-2.png",
		"https://img.example.com/p-4.png",
		"https://img.example.com/p-6.png",
		"http://[::1]:8080/single.bin",
	}
	if len(got) != len(want) {
		t.Fatalf("len mismatch: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("idx %d: got %q, want %q", i, got[i], want[i])
		}
	}
}
