// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type managedTask struct {
	snap   TaskStatusSnapshot
	cancel context.CancelFunc
	doneCh chan struct{}
}

const speedHistoryLen = 48

// Manager coordinates protocol drivers, persistent queue state, rate limiting, and reactive UI updates.
type Manager struct {
	mu           sync.RWMutex
	saveMu       sync.Mutex
	wg           sync.WaitGroup
	storeDir     string
	defaultDir   string
	maxActive    int
	autoCategory bool
	limiter      *RateLimiter
	drivers      map[ProtocolKind]TransportDriver
	driverOrder  []TransportDriver
	tasks        map[string]*managedTask
	order        []string
	subs         map[int]func()
	nextSubID    int
	speedHistory []float64
	lastSample   time.Time
}

// NewManager creates a transfer manager persisting state in storeDir and saving downloads to defaultDir.
func NewManager(storeDir, defaultDir string) (*Manager, error) {
	if storeDir != "" {
		if err := os.MkdirAll(storeDir, 0o700); err != nil {
			return nil, err
		}
	}
	if defaultDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			defaultDir = filepath.Join(home, "Downloads")
		} else {
			defaultDir = os.TempDir()
		}
	}
	_ = os.MkdirAll(defaultDir, 0o755)

	m := &Manager{
		storeDir:     storeDir,
		defaultDir:   defaultDir,
		limiter:      NewRateLimiter(0),
		drivers:      make(map[ProtocolKind]TransportDriver),
		tasks:        make(map[string]*managedTask),
		subs:         make(map[int]func()),
		speedHistory: make([]float64, speedHistoryLen),
	}
	m.loadState()
	return m, nil
}

// DefaultSaveDir returns the configured default output directory.
func (m *Manager) DefaultSaveDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.defaultDir
}

// SetDefaultSaveDir updates the default output directory for new downloads.
func (m *Manager) SetDefaultSaveDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("download directory cannot be empty")
	}
	cleaned := filepath.Clean(dir)
	if err := os.MkdirAll(cleaned, 0o755); err != nil {
		return err
	}
	m.mu.Lock()
	m.defaultDir = cleaned
	m.mu.Unlock()
	m.notify()
	return nil
}

// Limiter returns the global shared bandwidth token bucket.
func (m *Manager) Limiter() *RateLimiter {
	return m.limiter
}

// RegisterDriver mounts a protocol implementation into the transfer kernel.
func (m *Manager) RegisterDriver(d TransportDriver) {
	if d == nil {
		return
	}
	m.mu.Lock()
	m.drivers[d.Kind()] = d
	m.driverOrder = append(m.driverOrder, d)
	m.mu.Unlock()
}

// Subscribe registers a reactive listener invoked whenever task state or telemetry changes.
func (m *Manager) Subscribe(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	m.mu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subs[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *Manager) notify() {
	m.mu.RLock()
	if len(m.subs) == 0 {
		m.mu.RUnlock()
		return
	}
	listeners := make([]func(), 0, len(m.subs))
	for _, fn := range m.subs {
		listeners = append(listeners, fn)
	}
	m.mu.RUnlock()
	for _, fn := range listeners {
		fn()
	}
}

func newTaskID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "tsk_" + hex.EncodeToString(b[:])
}

func inferFileName(rawURI string) string {
	u, err := url.Parse(strings.TrimSpace(rawURI))
	if err == nil {
		if strings.EqualFold(u.Scheme, "magnet") {
			if dn := u.Query().Get("dn"); dn != "" {
				return SanitizeFileName(dn, "magnet-swarm")
			}
			return "magnet-swarm"
		}
		base := filepath.Base(u.Path)
		if base != "" && base != "." && base != "/" {
			return SanitizeFileName(base, "download.bin")
		}
		if u.Host != "" {
			return SanitizeFileName(strings.ReplaceAll(u.Host, ":", "_"), "download.bin")
		}
	}
	return "download.bin"
}

func (m *Manager) resolveProtocolLocked(spec TaskSpec) (TransportDriver, error) {
	if spec.Protocol != "" {
		if d, ok := m.drivers[spec.Protocol]; ok {
			return d, nil
		}
		return nil, fmt.Errorf("core: protocol driver %q is not mounted", spec.Protocol)
	}
	for _, kind := range []ProtocolKind{ProtocolBitTorrent, ProtocolStreamMux, ProtocolMetalink, ProtocolFTP, ProtocolTFTP, ProtocolSFTP, ProtocolSCP, ProtocolWebDAV, ProtocolS3, ProtocolIPFS, ProtocolSegmentedHTTP} {
		if d, ok := m.drivers[kind]; ok && d.Supports(spec.URI) {
			return d, nil
		}
	}
	for _, d := range m.driverOrder {
		if d.Supports(spec.URI) {
			return d, nil
		}
	}
	return nil, fmt.Errorf("core: no transport driver matches %q", spec.URI)
}

// Submit enqueues and starts a new transfer job.
func (m *Manager) Submit(spec TaskSpec) (TaskStatusSnapshot, error) {
	spec.URI = strings.TrimSpace(spec.URI)
	if spec.URI == "" {
		return TaskStatusSnapshot{}, errors.New("core: empty resource URI")
	}
	if spec.ID == "" {
		spec.ID = newTaskID()
	}
	if spec.SaveDir == "" {
		spec.SaveDir = m.defaultDir
	}
	if spec.FileName != "" {
		spec.FileName = SanitizeFileName(spec.FileName, "")
	}
	if spec.MaxConnections <= 0 {
		spec.MaxConnections = 8
	}
	if spec.CreatedAt.IsZero() {
		spec.CreatedAt = time.Now()
	}

	m.mu.Lock()
	drv, err := m.resolveProtocolLocked(spec)
	if err != nil {
		m.mu.Unlock()
		return TaskStatusSnapshot{}, err
	}
	spec.Protocol = drv.Kind()
	name := spec.FileName
	if name == "" {
		name = inferFileName(spec.URI)
	}
	spec.SaveDir = m.applyAutoCategoryDirLocked(spec.SaveDir, spec.Protocol, name)
	snap := TaskStatusSnapshot{
		Spec:         spec,
		State:        StateQueued,
		ResolvedName: name,
		DestPath:     filepath.Join(spec.SaveDir, name),
		Buckets:      make([]BucketState, 64),
		Detail:       "Waiting in queue",
		UpdatedAt:    time.Now(),
	}
	mt := &managedTask{snap: snap}
	m.tasks[spec.ID] = mt
	m.order = append(m.order, spec.ID)
	if m.canStartAnotherLocked() {
		mt.snap.Detail = ""
		m.startLocked(mt, drv)
	}
	snap = mt.snap
	m.mu.Unlock()
	m.saveState()

	m.notify()
	return snap, nil
}

func (m *Manager) startLocked(mt *managedTask, drv TransportDriver) {
	if mt.cancel != nil {
		mt.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	mt.cancel = cancel
	mt.doneCh = doneCh
	mt.snap.State = StateProbing
	mt.snap.ErrorMsg = ""
	mt.snap.AuthExpired = false
	mt.snap.UpdatedAt = time.Now()

	spec := mt.snap.Spec
	rep := &taskReporter{mgr: m, id: spec.ID}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(doneCh)
		err := drv.Execute(ctx, spec, rep)
		m.mu.Lock()
		cur, ok := m.tasks[spec.ID]
		if !ok {
			m.mu.Unlock()
			return
		}
		// Guard against clobbering a freshly restarted run if Pause -> Resume happened rapidly.
		if cur.doneCh == doneCh {
			cur.cancel = nil
			cur.snap.SpeedBPS = 0
			cur.snap.ActiveWorkers = 0
			cur.snap.UpdatedAt = time.Now()

			switch {
			case err == nil:
				if spec.ExpectedSHA256 != "" && cur.snap.DestPath != "" {
					cur.snap.State = StateVerifying
					m.mu.Unlock()
					m.notify()

					destToVerify := cur.snap.DestPath
					vErr := verifyFileSHA256(destToVerify, spec.ExpectedSHA256)
					m.mu.Lock()
					cur, ok = m.tasks[spec.ID]
					if !ok || cur.doneCh != doneCh || cur.snap.State == StateCanceled || cur.snap.State == StatePaused {
						m.promoteQueuedLocked()
						m.mu.Unlock()
						return
					}
					if vErr != nil {
						cur.snap.State = StateFailed
						cur.snap.ErrorMsg = vErr.Error()
					} else {
						cur.snap.State = StateCompleted
						if cur.snap.BytesTotal > 0 {
							cur.snap.BytesDone = cur.snap.BytesTotal
						}
						for i := range cur.snap.Buckets {
							cur.snap.Buckets[i] = BucketCompleted
						}
						cur.snap.ComputedSHA256 = strings.ToLower(strings.TrimSpace(spec.ExpectedSHA256))
						cur.snap.Detail = "SHA-256 verified"
					}
				} else {
					cur.snap.State = StateCompleted
					if cur.snap.BytesTotal > 0 {
						cur.snap.BytesDone = cur.snap.BytesTotal
					}
					for i := range cur.snap.Buckets {
						cur.snap.Buckets[i] = BucketCompleted
					}
				}
			case errors.Is(err, context.Canceled):
				if cur.snap.State != StatePaused && cur.snap.State != StateCanceled {
					cur.snap.State = StatePaused
				}
			default:
				cur.snap.State = StateFailed
				cur.snap.ErrorMsg = err.Error()
			}
			m.promoteQueuedLocked()
			m.mu.Unlock()
			m.saveState()
			m.notify()
			return
		}
		m.mu.Unlock()
		m.notify()
	}()
}

var verifyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 128*1024)
		return &b
	},
}

func verifyFileSHA256(path, expectedHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	bp := verifyBufPool.Get().(*[]byte)
	defer verifyBufPool.Put(bp)
	if _, err := io.CopyBuffer(h, f, *bp); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(expectedHex)) {
		return fmt.Errorf("integrity mismatch: got sha256 %s, expected %s", got, expectedHex)
	}
	return nil
}

// Pause halts active network workers for id and waits briefly for checkpoint flush before returning.
func (m *Manager) Pause(id string) bool {
	m.mu.Lock()
	mt, ok := m.tasks[id]
	if !ok || (mt.snap.State != StateActive && mt.snap.State != StateProbing && mt.snap.State != StateQueued) {
		m.mu.Unlock()
		return false
	}
	mt.snap.State = StatePaused
	mt.snap.SpeedBPS = 0
	mt.snap.ActiveWorkers = 0
	mt.snap.UpdatedAt = time.Now()
	cancel := mt.cancel
	doneCh := mt.doneCh
	mt.cancel = nil
	m.promoteQueuedLocked()
	m.mu.Unlock()
	m.saveState()

	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(750 * time.Millisecond):
		}
	}
	m.notify()
	return true
}

// Resume restarts a paused or failed transfer from its persisted disk checkpoint.
func (m *Manager) Resume(id string) bool {
	m.mu.Lock()
	mt, ok := m.tasks[id]
	if !ok || (mt.snap.State != StatePaused && mt.snap.State != StateFailed && mt.snap.State != StateCanceled) {
		m.mu.Unlock()
		return false
	}
	prevDone := mt.doneCh
	m.mu.Unlock()

	if prevDone != nil {
		select {
		case <-prevDone:
		case <-time.After(500 * time.Millisecond):
		}
	}

	m.mu.Lock()
	mt, ok = m.tasks[id]
	if !ok || (mt.snap.State != StatePaused && mt.snap.State != StateFailed && mt.snap.State != StateCanceled) {
		m.mu.Unlock()
		return false
	}
	drv, err := m.resolveProtocolLocked(mt.snap.Spec)
	if err != nil {
		m.mu.Unlock()
		return false
	}
	if m.canStartAnotherLocked() {
		mt.snap.Detail = ""
		m.startLocked(mt, drv)
	} else {
		mt.snap.State = StateQueued
		mt.snap.ErrorMsg = ""
		mt.snap.Detail = "Waiting in queue"
		mt.snap.UpdatedAt = time.Now()
	}
	m.mu.Unlock()
	m.saveState()
	m.notify()
	return true
}

// Cancel stops an active transfer and marks it canceled.
func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	mt, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return false
	}
	mt.snap.State = StateCanceled
	mt.snap.SpeedBPS = 0
	mt.snap.ActiveWorkers = 0
	mt.snap.UpdatedAt = time.Now()
	cancel := mt.cancel
	mt.cancel = nil
	m.promoteQueuedLocked()
	m.mu.Unlock()
	m.saveState()
	if cancel != nil {
		cancel()
	}
	m.notify()
	return true
}

// Remove deletes task id from the queue and optionally removes its partial/completed disk files.
func (m *Manager) Remove(id string, deleteFiles bool) bool {
	m.mu.Lock()
	mt, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return false
	}
	cancel := mt.cancel
	doneCh := mt.doneCh
	destPath := mt.snap.DestPath
	saveDir := mt.snap.Spec.SaveDir
	delete(m.tasks, id)
	for i, oid := range m.order {
		if oid == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	m.promoteQueuedLocked()
	m.mu.Unlock()
	m.saveState()

	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(1200 * time.Millisecond):
		}
	}
	if deleteFiles && destPath != "" {
		removeTaskDiskFiles(destPath, saveDir)
	}
	m.notify()
	return true
}

// ClearCompleted purges all completed or canceled entries from the queue history (keeping downloaded files intact).
func (m *Manager) ClearCompleted() int {
	return m.ClearCompletedWithFiles(false)
}

// ClearCompletedWithFiles purges all completed or canceled entries from the queue history and
// optionally removes their downloaded and temporary disk files.
func (m *Manager) ClearCompletedWithFiles(deleteFiles bool) int {
	type diskTarget struct {
		destPath string
		saveDir  string
	}
	m.mu.Lock()
	removed := 0
	var targets []diskTarget
	kept := m.order[:0]
	for _, id := range m.order {
		mt, ok := m.tasks[id]
		if !ok {
			continue
		}
		if mt.snap.State == StateCompleted || mt.snap.State == StateCanceled {
			if deleteFiles && mt.snap.DestPath != "" {
				targets = append(targets, diskTarget{
					destPath: mt.snap.DestPath,
					saveDir:  mt.snap.Spec.SaveDir,
				})
			}
			delete(m.tasks, id)
			removed++
			continue
		}
		kept = append(kept, id)
	}
	m.order = kept
	m.mu.Unlock()
	for _, tgt := range targets {
		removeTaskDiskFiles(tgt.destPath, tgt.saveDir)
	}
	if removed > 0 {
		m.saveState()
		m.notify()
	}
	return removed
}

func removeTaskDiskFiles(destPath, saveDir string) {
	cleanDest := filepath.Clean(strings.TrimSpace(destPath))
	if cleanDest == "" || cleanDest == "." || cleanDest == string(filepath.Separator) || filepath.Dir(cleanDest) == cleanDest {
		return
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && cleanDest == filepath.Clean(home) {
		return
	}
	cleanSaveDir := ""
	if strings.TrimSpace(saveDir) != "" {
		cleanSaveDir = filepath.Clean(saveDir)
		if cleanDest == cleanSaveDir {
			return
		}
	}

	// Remove companion checkpoint and partial transfer files first.
	for _, sidecar := range []string{
		cleanDest + ".siphon.meta",
		cleanDest + ".siphon.part",
		cleanDest + ".tmp",
	} {
		removePathWithRetry(sidecar, false)
	}

	info, err := os.Stat(cleanDest)
	if err != nil {
		return
	}
	if info.IsDir() {
		// Only recursively delete directories that are strictly nested under saveDir (when known).
		if cleanSaveDir != "" {
			rel, relErr := filepath.Rel(cleanSaveDir, cleanDest)
			if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return
			}
		}
		removePathWithRetry(cleanDest, true)
		return
	}
	removePathWithRetry(cleanDest, false)
}

func removePathWithRetry(path string, recursive bool) {
	for attempt := 0; attempt < 4; attempt++ {
		var err error
		if recursive {
			err = os.RemoveAll(path)
		} else {
			err = os.Remove(path)
		}
		if err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
}

// Shutdown gracefully pauses all active tasks, flushes checkpoints, and saves queue state.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	for _, mt := range m.tasks {
		if mt.cancel != nil {
			mt.snap.State = StatePaused
			mt.snap.SpeedBPS = 0
			mt.snap.ActiveWorkers = 0
			mt.cancel()
			mt.cancel = nil
		}
	}
	m.mu.Unlock()

	allDone := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(allDone)
	}()
	select {
	case <-allDone:
	case <-ctx.Done():
	}
	m.saveState()
}

// List returns all tasks ordered newest-first.
func (m *Manager) List() []TaskStatusSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TaskStatusSnapshot, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if mt, ok := m.tasks[m.order[i]]; ok {
			cp := mt.snap
			if len(mt.snap.Buckets) > 0 {
				cp.Buckets = append([]BucketState(nil), mt.snap.Buckets...)
			}
			out = append(out, cp)
		}
	}
	return out
}

// Get returns the current snapshot for task id.
func (m *Manager) Get(id string) (TaskStatusSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mt, ok := m.tasks[id]
	if !ok {
		return TaskStatusSnapshot{}, false
	}
	cp := mt.snap
	cp.Buckets = append([]BucketState(nil), mt.snap.Buckets...)
	return cp, true
}

// AggregateTelemetry returns active count, total live throughput, and completed count.
func (m *Manager) AggregateTelemetry() (active int, totalSpeedBPS int64, completed int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mt := range m.tasks {
		switch mt.snap.State {
		case StateActive, StateProbing, StateVerifying:
			active++
			totalSpeedBPS += mt.snap.SpeedBPS
		case StateCompleted:
			completed++
		}
	}
	return active, totalSpeedBPS, completed
}

// RecordSpeedSample appends the current aggregate MB/s reading into the rolling 48-sample waveform ring.
func (m *Manager) RecordSpeedSample() []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var totalBPS int64
	for _, mt := range m.tasks {
		if mt.snap.State == StateActive || mt.snap.State == StateProbing {
			totalBPS += mt.snap.SpeedBPS
		}
	}
	now := time.Now()
	if now.Sub(m.lastSample) >= 90*time.Millisecond {
		m.lastSample = now
		mbps := float64(totalBPS) / (1024.0 * 1024.0)
		copy(m.speedHistory, m.speedHistory[1:])
		m.speedHistory[len(m.speedHistory)-1] = mbps
	}
	out := make([]float64, len(m.speedHistory))
	copy(out, m.speedHistory)
	return out
}

func (m *Manager) stateFilePath() string {
	if m.storeDir == "" {
		return ""
	}
	return filepath.Join(m.storeDir, "tasks.json")
}

func (m *Manager) saveState() {
	path := m.stateFilePath()
	if path == "" {
		return
	}
	m.saveMu.Lock()
	defer m.saveMu.Unlock()

	m.mu.RLock()
	list := make([]TaskStatusSnapshot, 0, len(m.order))
	for _, id := range m.order {
		if mt, ok := m.tasks[id]; ok {
			cp := mt.snap
			if len(mt.snap.Buckets) > 0 {
				cp.Buckets = append([]BucketState(nil), mt.snap.Buckets...)
			}
			list = append(list, cp)
		}
	}
	m.mu.RUnlock()

	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	_ = WriteFileAtomic(path, raw, 0o600)
}

func (m *Manager) loadState() {
	path := m.stateFilePath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var list []TaskStatusSnapshot
	if err := json.Unmarshal(raw, &list); err != nil {
		PreserveCorruptFile(path)
		return
	}
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].Spec.CreatedAt.Before(list[j].Spec.CreatedAt)
	})
	for _, sn := range list {
		if sn.State == StateActive || sn.State == StateProbing || sn.State == StateVerifying || sn.State == StateQueued {
			sn.State = StatePaused
			sn.SpeedBPS = 0
			sn.ActiveWorkers = 0
		}
		if len(sn.Buckets) == 0 {
			sn.Buckets = make([]BucketState, 64)
		}
		m.tasks[sn.Spec.ID] = &managedTask{snap: sn}
		m.order = append(m.order, sn.Spec.ID)
	}
}

type taskReporter struct {
	mgr *Manager
	id  string
}

func (r *taskReporter) SetResolvedTarget(fileName, destPath string, totalBytes int64, resumable bool) {
	r.mgr.mu.Lock()
	if mt, ok := r.mgr.tasks[r.id]; ok {
		if fileName != "" {
			mt.snap.ResolvedName = SanitizeFileName(fileName, mt.snap.ResolvedName)
		}
		if destPath != "" {
			mt.snap.DestPath = destPath
		}
		mt.snap.BytesTotal = totalBytes
		mt.snap.Resumable = resumable
		mt.snap.State = StateActive
		mt.snap.UpdatedAt = time.Now()
	}
	r.mgr.mu.Unlock()
	r.mgr.notify()
}

func (r *taskReporter) UpdateProgress(bytesDone, speedBPS int64, activeWorkers, stealCount int, buckets []BucketState, detail string) {
	r.mgr.mu.Lock()
	if mt, ok := r.mgr.tasks[r.id]; ok {
		mt.snap.BytesDone = bytesDone
		mt.snap.SpeedBPS = speedBPS
		mt.snap.ActiveWorkers = activeWorkers
		mt.snap.StealCount = stealCount
		if len(buckets) > 0 {
			mt.snap.Buckets = append(mt.snap.Buckets[:0], buckets...)
		}
		if detail != "" {
			mt.snap.Detail = detail
		}
		if mt.snap.State == StateProbing {
			mt.snap.State = StateActive
		}
		mt.snap.UpdatedAt = time.Now()
	}
	r.mgr.mu.Unlock()
	r.mgr.notify()
}

func (r *taskReporter) SetState(st TaskState, detail string) {
	r.mgr.mu.Lock()
	if mt, ok := r.mgr.tasks[r.id]; ok {
		mt.snap.State = st
		if detail != "" {
			mt.snap.Detail = detail
		}
		mt.snap.UpdatedAt = time.Now()
	}
	r.mgr.mu.Unlock()
	r.mgr.notify()
}

func (r *taskReporter) MarkAuthExpired(msg string) {
	r.mgr.mu.Lock()
	if mt, ok := r.mgr.tasks[r.id]; ok {
		mt.snap.AuthExpired = true
		mt.snap.Detail = msg
		mt.snap.UpdatedAt = time.Now()
	}
	r.mgr.mu.Unlock()
	r.mgr.notify()
}

func (r *taskReporter) Limiter() *RateLimiter {
	return r.mgr.limiter
}
