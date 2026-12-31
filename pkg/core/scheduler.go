// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"os"
	"path/filepath"
	"strings"
)

// MaxActiveTasks returns the concurrent active download ceiling (0 = unlimited).
func (m *Manager) MaxActiveTasks() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxActive
}

// SetMaxActiveTasks updates the concurrent active download limit (0 = unlimited)
// and immediately promotes waiting queued tasks if free slots become available.
func (m *Manager) SetMaxActiveTasks(n int) {
	if n < 0 {
		n = 0
	}
	m.mu.Lock()
	m.maxActive = n
	promoted := m.promoteQueuedLocked()
	m.mu.Unlock()
	if promoted > 0 {
		m.saveState()
	}
	m.notify()
}

// AutoCategoryDirs reports whether downloads using the default folder are routed into category subfolders.
func (m *Manager) AutoCategoryDirs() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.autoCategory
}

// SetAutoCategoryDirs enables or disables automatic subfolder categorization for default-folder tasks.
func (m *Manager) SetAutoCategoryDirs(enabled bool) {
	m.mu.Lock()
	m.autoCategory = enabled
	m.mu.Unlock()
	m.notify()
}

func (m *Manager) activeRunningLocked() int {
	count := 0
	for _, mt := range m.tasks {
		if mt.cancel != nil {
			count++
			continue
		}
		if mt.snap.State == StateActive || mt.snap.State == StateProbing || mt.snap.State == StateVerifying {
			count++
		}
	}
	return count
}

func (m *Manager) canStartAnotherLocked() bool {
	if m.maxActive <= 0 {
		return true
	}
	return m.activeRunningLocked() < m.maxActive
}

// promoteQueuedLocked starts waiting StateQueued tasks in FIFO submission order until maxActive is reached.
func (m *Manager) promoteQueuedLocked() int {
	promoted := 0
	for _, id := range m.order {
		if !m.canStartAnotherLocked() {
			break
		}
		mt, ok := m.tasks[id]
		if !ok || mt.cancel != nil || mt.snap.State != StateQueued {
			continue
		}
		drv, err := m.resolveProtocolLocked(mt.snap.Spec)
		if err != nil {
			mt.snap.State = StateFailed
			mt.snap.ErrorMsg = err.Error()
			continue
		}
		mt.snap.Detail = ""
		m.startLocked(mt, drv)
		promoted++
	}
	return promoted
}

// InferCategorySubdir classifies a download by protocol and filename into a clean subfolder name.
func InferCategorySubdir(proto ProtocolKind, fileName string) string {
	switch proto {
	case ProtocolSiteMirror:
		return "Websites"
	case ProtocolBitTorrent:
		return "Torrents"
	case ProtocolStreamMux:
		return "Videos"
	}
	lower := strings.ToLower(strings.TrimSpace(fileName))
	switch {
	case hasAnySuffix(lower, ".zip", ".tar.gz", ".tgz", ".tar.zst", ".tar.xz", ".tar.bz2", ".7z", ".rar", ".iso", ".img"):
		return "Archives"
	case hasAnySuffix(lower, ".mp4", ".mkv", ".webm", ".mov", ".avi", ".flv", ".m4v", ".ts", ".m3u8", ".mpd"):
		return "Videos"
	case hasAnySuffix(lower, ".mp3", ".flac", ".wav", ".aac", ".ogg", ".opus", ".m4a"):
		return "Audio"
	case hasAnySuffix(lower, ".pdf", ".epub", ".mobi", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".md", ".txt", ".csv"):
		return "Documents"
	case hasAnySuffix(lower, ".exe", ".msi", ".dmg", ".pkg", ".deb", ".rpm", ".appimage", ".apk"):
		return "Programs"
	default:
		return ""
	}
}

func hasAnySuffix(s string, suffixes ...string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

func (m *Manager) applyAutoCategoryDirLocked(baseDir string, proto ProtocolKind, fileName string) string {
	if !m.autoCategory {
		return baseDir
	}
	if filepath.Clean(baseDir) != filepath.Clean(m.defaultDir) {
		return baseDir
	}
	sub := InferCategorySubdir(proto, fileName)
	if sub == "" {
		return baseDir
	}
	target := filepath.Join(baseDir, sub)
	_ = os.MkdirAll(target, 0o755)
	return target
}
