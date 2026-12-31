// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package segmented

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func makeRangeServer(t *testing.T, getPayload func() ([]byte, string), delayPerChunk time.Duration, dropAfterBytes int64) *httptest.Server {
	t.Helper()
	var served atomic.Int64
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, etag := getPayload()
		w.Header().Set("Accept-Ranges", "bytes")
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		if ifRange := r.Header.Get("If-Range"); ifRange != "" && etag != "" && ifRange != etag {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if st >= int64(len(payload)) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(payload)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if en >= int64(len(payload)) {
			en = int64(len(payload)) - 1
		}
		slice := payload[st : en+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		w.WriteHeader(http.StatusPartialContent)

		const step = 32 * 1024
		for off := 0; off < len(slice); off += step {
			end := min(off+step, len(slice))
			if delayPerChunk > 0 {
				time.Sleep(delayPerChunk)
			}
			n, err := w.Write(slice[off:end])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			if err != nil {
				return
			}
			if dropAfterBytes > 0 && served.Add(int64(n)) >= dropAfterBytes {
				// Simulate abrupt mid-stream TCP reset
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, hErr := hj.Hijack(); hErr == nil {
						_ = conn.Close()
					}
				}
				return
			}
		}
	}))
}

func waitTaskState(t *testing.T, mgr *core.Manager, id string, timeout time.Duration, pred func(core.TaskStatusSnapshot) bool) core.TaskStatusSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap, ok := mgr.Get(id)
		if ok && pred(snap) {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap, _ := mgr.Get(id)
	t.Fatalf("timed out waiting for task %s; last state=%s err=%q done=%d/%d", id, snap.State, snap.ErrorMsg, snap.BytesDone, snap.BytesTotal)
	return snap
}

// TC-01 (P0): Downloading a file whose name collides with a pre-existing unrelated user file on disk
// must NOT silently overwrite or destroy the user's existing file.
func TestChaos_TC01_NoSilentOverwriteExistingUserFile(t *testing.T) {
	tmp := t.TempDir()
	dlDir := filepath.Join(tmp, "downloads")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-existing unrelated user file on disk (no .siphon.meta)
	existingContent := []byte("IMPORTANT_USER_DOCUMENT_DO_NOT_OVERWRITE")
	existingPath := filepath.Join(dlDir, "report.bin")
	if err := os.WriteFile(existingPath, existingContent, 0o644); err != nil {
		t.Fatal(err)
	}

	remotePayload := make([]byte, 512*1024)
	_, _ = rand.Read(remotePayload)
	srv := makeRangeServer(t, func() ([]byte, string) { return remotePayload, `"etag-v1"` }, 0, 0)
	defer srv.Close()

	mgr, err := core.NewManager(filepath.Join(tmp, "state"), dlDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr.RegisterDriver(NewDriver(nil, 128*1024))

	snap, err := mgr.Submit(core.TaskSpec{URI: srv.URL + "/report.bin", MaxConnections: 4})
	if err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, mgr, snap.Spec.ID, 5*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted || s.State == core.StateFailed
	})
	if done.State != core.StateCompleted {
		t.Fatalf("expected completed download, got %s (%s)", done.State, done.ErrorMsg)
	}

	// Verify pre-existing user file was NOT overwritten!
	gotExisting, err := os.ReadFile(existingPath)
	if err != nil {
		t.Fatalf("existing user file vanished: %v", err)
	}
	if !bytes.Equal(gotExisting, existingContent) {
		t.Fatalf("DATA LOSS (P0): pre-existing unrelated user file %s was silently overwritten by new download!", existingPath)
	}
	if done.DestPath == existingPath {
		t.Fatalf("expected auto-disambiguated DestPath distinct from %s", existingPath)
	}
	gotNew, err := os.ReadFile(done.DestPath)
	if err != nil || !bytes.Equal(gotNew, remotePayload) {
		t.Fatalf("new downloaded file %s missing or corrupted", done.DestPath)
	}
}

// TC-02 (P0): Pause mid-download -> remote file mutates (new ETag & bytes) -> Resume
// must invalidate stale checkpoint and produce 100% pure new-version bytes (never spliced corruption).
func TestChaos_TC02_RemoteMutationDuringPauseMustNotSplice(t *testing.T) {
	tmp := t.TempDir()
	v1 := bytes.Repeat([]byte("A"), 2*1024*1024)
	v2 := bytes.Repeat([]byte("B"), 2*1024*1024)

	var mu sync.RWMutex
	curPayload := v1
	curETag := `"v1-aaa"`

	srv := makeRangeServer(t, func() ([]byte, string) {
		mu.RLock()
		defer mu.RUnlock()
		return curPayload, curETag
	}, 25*time.Millisecond, 0)
	defer srv.Close()

	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(NewDriver(nil, 128*1024))

	snap, err := mgr.Submit(core.TaskSpec{URI: srv.URL + "/mutating.bin", MaxConnections: 4})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskState(t, mgr, snap.Spec.ID, 5*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateActive && s.BytesDone > 64*1024
	})
	if !mgr.Pause(snap.Spec.ID) {
		t.Fatal("Pause failed")
	}

	// Mutate remote file while paused
	mu.Lock()
	curPayload = v2
	curETag = `"v2-bbb"`
	mu.Unlock()

	if !mgr.Resume(snap.Spec.ID) {
		t.Fatal("Resume failed")
	}
	done := waitTaskState(t, mgr, snap.Spec.ID, 15*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted || s.State == core.StateFailed
	})
	if done.State != core.StateCompleted {
		t.Fatalf("expected clean re-download completion, got %s (%s)", done.State, done.ErrorMsg)
	}
	got, err := os.ReadFile(done.DestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, v2) {
		t.Fatalf("SILENT CORRUPTION (P0): resumed file spliced old v1 and new v2 bytes (got sha256=%s, want v2=%s)", sha256Hex(got), sha256Hex(v2))
	}
}

// TC-03 (P0): Abrupt crash recovery (no Shutdown) + corrupted tasks.json resilience.
func TestChaos_TC03_CrashRecoveryAndCorruptedTasksJSON(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	dlDir := filepath.Join(tmp, "dl")

	payload := make([]byte, 1024*1024)
	_, _ = rand.Read(payload)
	srv := makeRangeServer(t, func() ([]byte, string) { return payload, `"crash-etag"` }, 20*time.Millisecond, 0)
	defer srv.Close()

	mgr1, err := core.NewManager(stateDir, dlDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr1.RegisterDriver(NewDriver(nil, 128*1024))
	mgr1.SetMaxActiveTasks(1)
	mgr1.Limiter().SetLimitBPS(128 * 1024)

	s1, _ := mgr1.Submit(core.TaskSpec{URI: srv.URL + "/one.bin", MaxConnections: 4})
	s2, _ := mgr1.Submit(core.TaskSpec{URI: srv.URL + "/two.bin", MaxConnections: 4})
	waitTaskState(t, mgr1, s1.Spec.ID, 5*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateActive && s.BytesDone > 32*1024
	})
	// Pause s1 briefly to flush checkpoint, then simulate restart without Shutdown()
	mgr1.Pause(s1.Spec.ID)
	mgr1.Resume(s1.Spec.ID)

	// Simulate fresh process loading stateDir (abrupt crash)
	mgr2, err := core.NewManager(stateDir, dlDir)
	if err != nil {
		t.Fatalf("NewManager on crashed stateDir failed: %v", err)
	}
	mgr2.RegisterDriver(NewDriver(nil, 128*1024))
	mgr2.SetMaxActiveTasks(2)

	r1, ok1 := mgr2.Get(s1.Spec.ID)
	r2, ok2 := mgr2.Get(s2.Spec.ID)
	if !ok1 || !ok2 {
		t.Fatalf("expected both tasks persisted across crash, got ok1=%v ok2=%v", ok1, ok2)
	}
	if r1.State != core.StatePaused || r2.State != core.StatePaused {
		t.Fatalf("expected interrupted active/queued tasks recovered as PAUSED, got r1=%s r2=%s", r1.State, r2.State)
	}
	mgr2.Resume(s1.Spec.ID)
	mgr2.Resume(s2.Spec.ID)
	waitTaskState(t, mgr2, s1.Spec.ID, 15*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted
	})
	waitTaskState(t, mgr2, s2.Spec.ID, 15*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted
	})
	_ = r2

	// Stop mgr1 cleanly at end of test
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mgr1.Shutdown(ctx)

	// Part B: Truncated/corrupted tasks.json must not crash startup
	corruptDir := filepath.Join(tmp, "corrupt-state")
	_ = os.MkdirAll(corruptDir, 0o700)
	_ = os.WriteFile(filepath.Join(corruptDir, "tasks.json"), []byte(`[{"spec":{"id":"tsk_1"},"state":"active"`), 0o600)
	mgr3, err := core.NewManager(corruptDir, dlDir)
	if err != nil {
		t.Fatalf("NewManager should gracefully recover from corrupted tasks.json, got err: %v", err)
	}
	if len(mgr3.List()) != 0 {
		t.Fatalf("expected empty list on corrupted JSON, got %d", len(mgr3.List()))
	}
}

// TC-05 (P0): Rapid out-of-order lifecycle race: Submit -> Pause -> Resume -> Pause -> Cancel -> Remove(deleteFiles=true) -> Re-Submit.
func TestChaos_TC05_RapidLifecycleRaceAndCleanup(t *testing.T) {
	tmp := t.TempDir()
	payload := make([]byte, 1024*1024)
	_, _ = rand.Read(payload)
	srv := makeRangeServer(t, func() ([]byte, string) { return payload, `"race-etag"` }, 10*time.Millisecond, 0)
	defer srv.Close()

	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(NewDriver(nil, 128*1024))

	snap, err := mgr.Submit(core.TaskSpec{URI: srv.URL + "/race.bin", MaxConnections: 8})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			switch n % 3 {
			case 0:
				mgr.Pause(snap.Spec.ID)
			case 1:
				mgr.Resume(snap.Spec.ID)
			case 2:
				time.Sleep(15 * time.Millisecond)
				mgr.Cancel(snap.Spec.ID)
			}
		}(i)
	}
	wg.Wait()

	destPath := filepath.Join(tmp, "dl", "race.bin")
	if !mgr.Remove(snap.Spec.ID, true) {
		t.Fatal("Remove(deleteFiles=true) returned false")
	}
	if _, err := os.Stat(destPath); err == nil {
		t.Fatalf("orphaned payload %s remained after Remove(deleteFiles=true)", destPath)
	}
	if _, err := os.Stat(destPath + ".siphon.meta"); err == nil {
		t.Fatalf("orphaned checkpoint %s.siphon.meta remained after Remove(deleteFiles=true)", destPath)
	}

	// Re-submit same URL and verify clean 100% completion
	snap2, err := mgr.Submit(core.TaskSpec{URI: srv.URL + "/race.bin", MaxConnections: 4, ExpectedSHA256: sha256Hex(payload)})
	if err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, mgr, snap2.Spec.ID, 15*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted || s.State == core.StateFailed
	})
	if done.State != core.StateCompleted {
		t.Fatalf("re-submit failed: %s (%s)", done.State, done.ErrorMsg)
	}
}

// TC-06 (P0): Read-only destination directory must fail cleanly (no false success) and never leave corrupted state.
func TestChaos_TC06_ReadOnlyDirectoryMustFailCleanly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0500 enforcement skipped on root/windows")
	}
	tmp := t.TempDir()
	roDir := filepath.Join(tmp, "readonly-dl")
	if err := os.MkdirAll(roDir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(roDir, 0o755)

	payload := []byte("readonly-test-payload")
	srv := makeRangeServer(t, func() ([]byte, string) { return payload, `"ro-etag"` }, 0, 0)
	defer srv.Close()

	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "default-dl"))
	if err != nil {
		t.Fatal(err)
	}
	mgr.RegisterDriver(NewDriver(nil, 128*1024))

	snap, err := mgr.Submit(core.TaskSpec{URI: srv.URL + "/blocked.bin", SaveDir: roDir, MaxConnections: 2})
	if err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, mgr, snap.Spec.ID, 5*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateFailed || s.State == core.StateCompleted
	})
	if done.State != core.StateFailed {
		t.Fatalf("FALSE SUCCESS (P0): expected StateFailed on read-only dir, got %s", done.State)
	}
	if strings.TrimSpace(done.ErrorMsg) == "" {
		t.Fatal("expected non-empty error message on permission failure")
	}
}

// TC-07 (P0): Out-of-order queue scheduler mutations under MaxActiveTasks=1.
func TestChaos_TC07_QueueSchedulerOutOfOrderMutations(t *testing.T) {
	tmp := t.TempDir()
	payload := make([]byte, 512*1024)
	_, _ = rand.Read(payload)
	srv := makeRangeServer(t, func() ([]byte, string) { return payload, `"q-etag"` }, 20*time.Millisecond, 0)
	defer srv.Close()

	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(NewDriver(nil, 128*1024))
	mgr.SetMaxActiveTasks(1)

	t1, _ := mgr.Submit(core.TaskSpec{URI: srv.URL + "/t1.bin", MaxConnections: 2})
	t2, _ := mgr.Submit(core.TaskSpec{URI: srv.URL + "/t2.bin", MaxConnections: 2})
	t3, _ := mgr.Submit(core.TaskSpec{URI: srv.URL + "/t3.bin", MaxConnections: 2})

	waitTaskState(t, mgr, t1.Spec.ID, 5*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateActive
	})
	// Remove queued t2 while t1 is running
	if !mgr.Remove(t2.Spec.ID, true) {
		t.Fatal("failed to remove queued t2")
	}
	// Pause t1 -> t3 MUST automatically promote
	if !mgr.Pause(t1.Spec.ID) {
		t.Fatal("failed to pause t1")
	}
	waitTaskState(t, mgr, t3.Spec.ID, 5*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateActive || s.State == core.StateProbing || s.State == core.StateCompleted
	})
	// Resume t1 while t3 is running -> t1 MUST queue (not bypass MaxActiveTasks=1)
	if !mgr.Resume(t1.Spec.ID) {
		t.Fatal("failed to resume t1 into queue")
	}
	g1, _ := mgr.Get(t1.Spec.ID)
	g3, _ := mgr.Get(t3.Spec.ID)
	if (g3.State == core.StateActive || g3.State == core.StateProbing) && g1.State != core.StateQueued {
		t.Fatalf("MaxActiveTasks=1 violated: t3=%s while t1=%s", g3.State, g1.State)
	}

	waitTaskState(t, mgr, t3.Spec.ID, 15*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted
	})
	waitTaskState(t, mgr, t1.Spec.ID, 15*time.Second, func(s core.TaskStatusSnapshot) bool {
		return s.State == core.StateCompleted
	})
}

// TC-08 (P0): Multi-mirror mid-stream TCP reset + wrong-size mirror + dead primary failover.
func TestChaos_TC08_MultiMirrorMidStreamResetAndSizeMismatch(t *testing.T) {
	tmp := t.TempDir()
	payload := make([]byte, 1024*1024)
	_, _ = rand.Read(payload)

	deadPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer deadPrimary.Close()

	flakyMirror := makeRangeServer(t, func() ([]byte, string) { return payload, `"m-etag"` }, 0, 128*1024)
	defer flakyMirror.Close()

	wrongSizeMirror := makeRangeServer(t, func() ([]byte, string) { return payload[:256*1024], `"bad-etag"` }, 0, 0)
	defer wrongSizeMirror.Close()

	healthyMirror := makeRangeServer(t, func() ([]byte, string) { return payload, `"m-etag"` }, 0, 0)
	defer healthyMirror.Close()

	drv := NewDriver(nil, 128*1024)
	err := drv.Execute(context.Background(), core.TaskSpec{
		URI:            deadPrimary.URL + "/asset.bin",
		Mirrors:        []string{flakyMirror.URL + "/asset.bin", wrongSizeMirror.URL + "/asset.bin", healthyMirror.URL + "/asset.bin"},
		SaveDir:        tmp,
		FileName:       "asset.bin",
		MaxConnections: 6,
	}, nil)
	if err != nil {
		t.Fatalf("multi-mirror chaos Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(tmp, "asset.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("multi-mirror output corrupted: len=%d want=%d", len(got), len(payload))
	}
}

// TC-12 (P1): Input boundaries (extreme range expansion, reversed range, Unicode/emoji/traversal filenames).
func TestChaos_TC12_InputBoundariesUnicodeAndTraversal(t *testing.T) {
	// Extreme range [01-99999] must NOT explode beyond cap; reversed range [10-01] stays unexpanded
	extreme := core.ExpandURLPatterns("https://cdn.example.com/p-[01-99999].bin\nhttps://cdn.example.com/rev-[10-01].bin\nhttp://[::1]:8080/v6.bin\n")
	if len(extreme) != 3 {
		t.Fatalf("expected extreme/reversed ranges NOT to explode, got %d items", len(extreme))
	}

	// Path traversal + Unicode/Emoji filenames
	if safe := core.SanitizeFileName("../../.ssh/authorized_keys", "fb.bin"); strings.Contains(safe, "..") || strings.Contains(safe, "/") {
		t.Fatalf("path traversal survived SanitizeFileName: %q", safe)
	}
	uni := core.SanitizeFileName("\u6d4b\u8bd5\u62a5\u544a\U0001f680_2027.tar.zst", "fb.bin")
	if !strings.Contains(uni, "\u6d4b\u8bd5\u62a5\u544a\U0001f680_2027.tar.zst") {
		t.Fatalf("Unicode/emoji filename mangled: %q", uni)
	}
}
