// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

func TestChaosTransientNetworkDropsAndHTTP503Recovery(t *testing.T) {
	payload := make([]byte, 3*1024*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	expectedSHA := hex.EncodeToString(sum[:])

	var attemptCounter atomic.Int32

	// Chaos server: injects HTTP 503 on every 4th request and abruptly truncates TCP body mid-range on every 3rd request!
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attemptCounter.Add(1)
		if n%4 == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"chaos-v1"`)
		w.Header().Set("Content-Disposition", `attachment; filename="../../etc/CON.bin"`)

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
		totalLen := en - st + 1
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(totalLen, 10))
		w.WriteHeader(http.StatusPartialContent)

		// On every 3rd large range request, drop the connection halfway to force mid-stream retry from exact byte offset!
		if totalLen > 128*1024 && n%3 == 0 {
			half := totalLen / 2
			_, _ = w.Write(payload[st : st+half])
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, hErr := hj.Hijack(); hErr == nil {
					_ = conn.Close()
					return
				}
			}
			return
		}
		_, _ = w.Write(payload[st : en+1])
	}))
	defer srv.Close()

	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "downloads")
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), outDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr.RegisterDriver(segmented.NewDriver(nil, 64*1024))

	snap, err := mgr.Submit(core.TaskSpec{
		URI:            srv.URL + "/archive",
		MaxConnections: 8,
		ExpectedSHA256: expectedSHA,
	})
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(12 * time.Second)
	var final core.TaskStatusSnapshot
	for time.Now().Before(deadline) {
		cur, ok := mgr.Get(snap.Spec.ID)
		if ok && (cur.State == core.StateCompleted || cur.State == core.StateFailed) {
			final = cur
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if final.State != core.StateCompleted {
		t.Fatalf("chaos transfer did not recover: state=%s err=%s", final.State, final.ErrorMsg)
	}
	// Verify malicious Content-Disposition "../../etc/CON.bin" was sanitized to "_CON.bin" strictly inside outDir!
	if filepath.Dir(final.DestPath) != outDir || final.ResolvedName != "_CON.bin" {
		t.Fatalf("expected sanitized _CON.bin inside %s, got name=%q path=%q", outDir, final.ResolvedName, final.DestPath)
	}
}

func TestPauseReloadManagerAndResumeFromPersistedCheckpoint(t *testing.T) {
	payload := make([]byte, 2*1024*1024)
	_, _ = rand.Read(payload)
	sum := sha256.Sum256(payload)
	expectedSHA := hex.EncodeToString(sum[:])

	var gate atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"resume-etag-1"`)
		rng := r.Header.Get("Range")
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if en >= int64(len(payload)) {
			en = int64(len(payload)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(en-st+1, 10))
		w.WriteHeader(http.StatusPartialContent)

		chunk := int64(32 * 1024)
		for off := st; off <= en; off += chunk {
			hi := min(off+chunk, en+1)
			_, _ = w.Write(payload[off:hi])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			if !gate.Load() && en > st {
				time.Sleep(18 * time.Millisecond)
			}
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	outDir := filepath.Join(tmp, "out")

	mgr1, err := core.NewManager(stateDir, outDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr1.RegisterDriver(segmented.NewDriver(nil, 64*1024))

	snap, err := mgr1.Submit(core.TaskSpec{
		URI:            srv.URL + "/ubuntu.iso",
		MaxConnections: 4,
		ExpectedSHA256: expectedSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	startWait := time.Now().Add(3 * time.Second)
	for time.Now().Before(startWait) {
		if cur, ok := mgr1.Get(snap.Spec.ID); ok && cur.BytesDone > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !mgr1.Pause(snap.Spec.ID) {
		t.Fatal("expected Pause to succeed on active transfer")
	}
	metaPath := filepath.Join(outDir, "ubuntu.iso.siphon.meta")
	metaWait := time.Now().Add(2 * time.Second)
	var statErr error
	for time.Now().Before(metaWait) {
		if _, statErr = os.Stat(metaPath); statErr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if statErr != nil {
		t.Fatalf("expected persisted .siphon.meta checkpoint after Pause: %v", statErr)
	}

	// Simulate process restart by constructing a brand-new Manager reading tasks.json + .siphon.meta!
	gate.Store(true)
	mgr2, err := core.NewManager(stateDir, outDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr2.RegisterDriver(segmented.NewDriver(nil, 64*1024))
	if !mgr2.Resume(snap.Spec.ID) {
		t.Fatal("expected Resume on reloaded Manager to succeed")
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mgr2.Get(snap.Spec.ID)
		if cur.State == core.StateCompleted {
			return
		}
		if cur.State == core.StateFailed {
			t.Fatalf("resumed transfer failed: %s", cur.ErrorMsg)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for resumed download to complete and verify SHA-256")
}

func TestPathTraversalTorrentAndMalformedBencodeRejection(t *testing.T) {
	if _, err := core.SafeJoinUnder("/tmp/downloads", "../../etc/passwd"); !errors.Is(err, core.ErrUnsafePath) {
		t.Fatalf("expected ErrUnsafePath on traversal, got %v", err)
	}

	// Malicious .torrent with ".." path component must be rejected during inspection.
	badTorrent, err := bittorrent.EncodeBencode(map[string]any{
		"info": map[string]any{
			"name":         "evil",
			"piece length": int64(16384),
			"pieces":       strings.Repeat("a", 20),
			"files": []any{
				map[string]any{"length": int64(10), "path": []any{"..", "..", "etc", "shadow"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bittorrent.InspectTorrentBytes(badTorrent); err == nil {
		t.Fatal("expected malicious path-traversal .torrent to be rejected")
	}

	// Deeply nested Bencode bomb (>64 levels) must fail cleanly without stack overflow.
	deep := bytes.Repeat([]byte("l"), 128)
	deep = append(deep, bytes.Repeat([]byte("e"), 128)...)
	if _, err := bittorrent.DecodeBencode(deep); err == nil {
		t.Fatal("expected deeply nested bencode bomb to be rejected")
	}

	// Malformed integers (leading zero, -0, overflow) must fail cleanly.
	for _, sample := range []string{"i01e", "i-0e", "i99999999999999999999999999999e", "9999999:abc"} {
		if _, err := bittorrent.DecodeBencode([]byte(sample)); err == nil {
			t.Fatalf("expected malformed bencode %q to be rejected", sample)
		}
	}
}

func TestOverlongUnixSocketPathAndConcurrentPlannerStress(t *testing.T) {
	// Simulate >130-char macOS /var/folders/... path that exceeds sockaddr_un.sun_path (104 bytes).
	deepDir := filepath.Join(t.TempDir(), strings.Repeat("macos_var_folders_long_segment_", 4))
	sock := filepath.Join(deepDir, "siphon-control.sock")

	vault, _ := authvault.NewVault(deepDir)
	mgr, err := core.NewManager(filepath.Join(deepDir, "state"), filepath.Join(deepDir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := ipc.NewServer(sock, mgr, vault, nil)
	if err != nil {
		t.Fatalf("overlong Unix socket path failed to bind: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()

	cl := ipc.NewClient(sock)
	var pr ipc.PingResult
	if err := cl.Call(ipc.MethodPing, nil, &pr); err != nil {
		t.Fatalf("IPC ping over overlong socket path failed: %v", err)
	}
	_ = srv.Close()

	// 32-goroutine work-stealing stress: verify exact byte accounting with zero overlap or loss.
	const total = int64(16 * 1024 * 1024)
	planner := core.NewSegmentPlanner(total, 32*1024)
	var writtenTotal atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				sp, cErr := planner.ClaimOrBisect()
				if errors.Is(cErr, core.ErrNoStealableRange) {
					return
				}
				off := sp.Current
				for {
					acc, done := planner.Advance(sp.ID, off, 16384)
					off += acc
					writtenTotal.Add(acc)
					if done {
						break
					}
				}
			}
		}()
	}
	wg.Wait()
	if writtenTotal.Load() != total || !planner.IsComplete() {
		t.Fatalf("expected exact %d bytes across 32 thieves, got %d (complete=%v)", total, writtenTotal.Load(), planner.IsComplete())
	}
}

func TestSegmentPlannerRollbackRevertsUnpersistedBytes(t *testing.T) {
	pl := core.NewSegmentPlanner(1024, 256)
	sp, err := pl.ClaimOrBisect()
	if err != nil {
		t.Fatalf("ClaimOrBisect: %v", err)
	}
	acc, done := pl.Advance(sp.ID, 0, 512)
	if acc != 512 || done {
		t.Fatalf("unexpected Advance(%d, %v)", acc, done)
	}
	if pl.CompletedBytes() != 512 {
		t.Fatalf("expected 512 completed bytes, got %d", pl.CompletedBytes())
	}
	pl.Rollback(sp.ID, 0, acc)
	if pl.CompletedBytes() != 0 {
		t.Fatalf("expected 0 completed bytes after Rollback, got %d", pl.CompletedBytes())
	}
	if pl.IsComplete() {
		t.Fatal("planner must not be complete after Rollback")
	}
	sp2, err := pl.ClaimOrBisect()
	if err != nil || sp2.Current != 0 {
		t.Fatalf("expected rolled-back span to be reclaimable at offset 0, got %+v err=%v", sp2, err)
	}
}

func TestCrawlerRespectsMaxPagesCeiling(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><body><a href="/p%d.html">next1</a><a href="/p%d.html">next2</a></body></html>`, n*2, n*2+1)
	}))
	defer srv.Close()

	mgr, err := core.NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(crawler.NewDriver(nil))

	snap, err := mgr.Submit(core.TaskSpec{
		URI:            srv.URL + "/",
		Protocol:       core.ProtocolSiteMirror,
		MaxDepth:       10,
		MaxPages:       5,
		MaxConnections: 4,
	})
	if err != nil {
		t.Fatalf("Submit mirror: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := mgr.Get(snap.Spec.ID)
		if ok && (cur.State == core.StateCompleted || cur.State == core.StateFailed) {
			if cur.State != core.StateCompleted {
				t.Fatalf("mirror failed: %s", cur.ErrorMsg)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := hits.Load(); got > 5 {
		t.Fatalf("crawler exceeded MaxPages=5 ceiling: fetched %d pages", got)
	}
}
