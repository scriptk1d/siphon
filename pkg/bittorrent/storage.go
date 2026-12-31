// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

type diskFileSpan struct {
	path   string
	offset int64
	length int64
}

type swarmStorage struct {
	rootDir string
	spans   []diskFileSpan
	total   int64
	mu      sync.Mutex
	files   map[string]*os.File
}

func newSwarmStorage(saveDir string, meta MetainfoSummary) (*swarmStorage, string, error) {
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		return nil, "", err
	}
	st := &swarmStorage{
		files: make(map[string]*os.File),
		total: meta.TotalBytes,
	}
	if len(meta.Files) <= 1 {
		dest, err := core.SafeJoinUnder(saveDir, meta.Name)
		if err != nil {
			return nil, "", err
		}
		st.rootDir = saveDir
		st.spans = []diskFileSpan{{path: dest, offset: 0, length: meta.TotalBytes}}
		return st, dest, nil
	}
	bundleDir, err := core.SafeJoinUnder(saveDir, meta.Name)
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		return nil, "", err
	}
	st.rootDir = bundleDir
	var off int64
	for _, f := range meta.Files {
		fp, err := core.SafeJoinUnder(bundleDir, f.Path)
		if err != nil {
			return nil, "", err
		}
		st.spans = append(st.spans, diskFileSpan{path: fp, offset: off, length: f.Length})
		off += f.Length
	}
	st.total = off
	return st, bundleDir, nil
}

func (s *swarmStorage) openFileLocked(path string, create bool) (*os.File, error) {
	if f, ok := s.files[path]; ok {
		return f, nil
	}
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, err
		}
		s.files[path] = f
		return f, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	s.files[path] = f
	return f, nil
}

func (s *swarmStorage) writeAt(globalOff int64, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rem := data
	cur := globalOff
	for _, sp := range s.spans {
		if len(rem) == 0 {
			break
		}
		if cur >= sp.offset+sp.length || sp.length == 0 {
			continue
		}
		if cur < sp.offset {
			break
		}
		localOff := cur - sp.offset
		avail := sp.length - localOff
		n := int64(len(rem))
		if n > avail {
			n = avail
		}
		f, err := s.openFileLocked(sp.path, true)
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(rem[:n], localOff); err != nil {
			return err
		}
		rem = rem[n:]
		cur += n
	}
	return nil
}

func (s *swarmStorage) readAt(globalOff int64, dst []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rem := dst
	cur := globalOff
	for _, sp := range s.spans {
		if len(rem) == 0 {
			break
		}
		if cur >= sp.offset+sp.length || sp.length == 0 {
			continue
		}
		if cur < sp.offset {
			break
		}
		localOff := cur - sp.offset
		avail := sp.length - localOff
		n := int64(len(rem))
		if n > avail {
			n = avail
		}
		f, err := s.openFileLocked(sp.path, false)
		if err != nil {
			return err
		}
		if _, err := f.ReadAt(rem[:n], localOff); err != nil {
			return err
		}
		rem = rem[n:]
		cur += n
	}
	if len(rem) > 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (s *swarmStorage) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.files {
		_ = f.Sync()
		_ = f.Close()
		delete(s.files, k)
	}
}

// rollingSpeedMeter measures instantaneous throughput over a 5-second sliding window (50 x 100ms buckets).
type rollingSpeedMeter struct {
	mu       sync.Mutex
	buckets  [50]int64
	lastTick int64
}

func (m *rollingSpeedMeter) advanceLocked(nowTick int64) {
	if m.lastTick == 0 {
		m.lastTick = nowTick
		return
	}
	diff := nowTick - m.lastTick
	if diff <= 0 {
		return
	}
	if diff >= int64(len(m.buckets)) {
		m.buckets = [50]int64{}
	} else {
		for i := int64(1); i <= diff; i++ {
			m.buckets[(m.lastTick+i)%int64(len(m.buckets))] = 0
		}
	}
	m.lastTick = nowTick
}

func (m *rollingSpeedMeter) add(n int64) {
	if n <= 0 {
		return
	}
	nowTick := time.Now().UnixMilli() / 100
	m.mu.Lock()
	m.advanceLocked(nowTick)
	m.buckets[nowTick%int64(len(m.buckets))] += n
	m.mu.Unlock()
}

func (m *rollingSpeedMeter) bytesPerSec() int64 {
	nowTick := time.Now().UnixMilli() / 100
	m.mu.Lock()
	m.advanceLocked(nowTick)
	var sum int64
	for _, b := range m.buckets {
		sum += b
	}
	m.mu.Unlock()
	return sum / 5
}
