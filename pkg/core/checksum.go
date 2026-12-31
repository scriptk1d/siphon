// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// ComputeFileSHA256 streams path from disk using a pooled 128 KiB buffer and returns its lowercase hex SHA-256 digest.
func ComputeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", errors.New("cannot compute single-file SHA-256 on a directory")
	}

	h := sha256.New()
	bp := verifyBufPool.Get().(*[]byte)
	defer verifyBufPool.Put(bp)
	if _, err := io.CopyBuffer(h, f, *bp); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ComputeTaskSHA256 hashes the completed file of task id, stores ComputedSHA256 in persisted state, and notifies listeners.
func (m *Manager) ComputeTaskSHA256(id string) (string, error) {
	m.mu.RLock()
	mt, ok := m.tasks[id]
	if !ok {
		m.mu.RUnlock()
		return "", errors.New("task not found")
	}
	dest := mt.snap.DestPath
	existing := strings.TrimSpace(mt.snap.ComputedSHA256)
	m.mu.RUnlock()

	if existing != "" {
		return existing, nil
	}
	if strings.TrimSpace(dest) == "" {
		return "", errors.New("task has no destination file")
	}
	sum, err := ComputeFileSHA256(dest)
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	if cur, stillOK := m.tasks[id]; stillOK {
		cur.snap.ComputedSHA256 = sum
		cur.snap.UpdatedAt = time.Now()
	}
	m.mu.Unlock()
	m.saveState()
	m.notify()
	return sum, nil
}

// ExportQueueURIs formats all unique non-empty task URIs in tasks as a newline-delimited list suitable for .txt export.
func ExportQueueURIs(tasks []TaskStatusSnapshot) string {
	seen := make(map[string]struct{}, len(tasks))
	var lines []string
	for _, t := range tasks {
		u := strings.TrimSpace(t.Spec.URI)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		lines = append(lines, u)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
