// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// ErrUnsafePath indicates a relative path attempted to escape the configured destination directory.
var ErrUnsafePath = errors.New("core: path escapes destination directory")

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeFileName scrubs untrusted HTTP Content-Disposition, URL, or metainfo leaf names
// so they cannot traverse directories, inject control characters, or collide with reserved OS device names.
func SanitizeFileName(raw, fallback string) string {
	if fallback == "" {
		fallback = "download.bin"
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	// Normalize both slash types so Windows-style backslashes inside Linux headers are also stripped.
	s = strings.ReplaceAll(s, "\\", "/")
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == 0 || unicode.IsControl(r):
			continue
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(b.String(), " .")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return fallback
	}
	stem := cleaned
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	if windowsReservedNames[strings.ToUpper(stem)] {
		cleaned = "_" + cleaned
	}
	if len(cleaned) > 220 {
		ext := filepath.Ext(cleaned)
		if len(ext) > 24 {
			ext = ext[:24]
		}
		cleaned = cleaned[:220-len(ext)] + ext
	}
	return cleaned
}

// SafeJoinUnder joins untrusted relative path components under baseDir and rejects any
// traversal (`..`), absolute root, or drive-letter escape outside baseDir.
func SafeJoinUnder(baseDir string, relPath string) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return "", errors.New("core: empty base directory")
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	norm := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	if norm == "" || strings.HasPrefix(norm, "/") || strings.ContainsRune(norm, 0) {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, relPath)
	}
	parts := strings.Split(norm, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("%w: %q", ErrUnsafePath, relPath)
		}
		safeSeg := SanitizeFileName(p, "")
		if safeSeg == "" || safeSeg == "download.bin" && p != "download.bin" {
			return "", fmt.Errorf("%w: invalid segment %q", ErrUnsafePath, p)
		}
		cleanParts = append(cleanParts, safeSeg)
	}
	if len(cleanParts) == 0 {
		return "", fmt.Errorf("%w: empty relative path", ErrUnsafePath)
	}
	joined := filepath.Join(append([]string{absBase}, cleanParts...)...)
	relCheck, err := filepath.Rel(absBase, joined)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, relPath)
	}
	return joined, nil
}

// WriteFileAtomic writes data to a sibling temporary file, flushes via Sync, and atomically
// renames it into targetPath so power loss or crashes never produce truncated JSON/checkpoint files.
func WriteFileAtomic(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmpPath := fmt.Sprintf("%s.tmp.%s", targetPath, hex.EncodeToString(suffix[:]))

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if runtime.GOOS == "windows" {
			bakPath := fmt.Sprintf("%s.bak.%s", targetPath, hex.EncodeToString(suffix[:]))
			hadTarget := os.Rename(targetPath, bakPath) == nil
			if err2 := os.Rename(tmpPath, targetPath); err2 == nil {
				if hadTarget {
					_ = os.Remove(bakPath)
				}
				return nil
			}
			if hadTarget {
				_ = os.Rename(bakPath, targetPath)
			}
		}
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// UniqueDestPath returns basePath when no conflicting file exists on disk (or allowExisting
// explicitly permits reusing it, such as resuming an active checkpoint). Otherwise it allocates
// a non-colliding sibling path ("name (1).ext", "name (2).ext", ...) to prevent silent overwrites.
func UniqueDestPath(basePath string, allowExisting func(candidate string) bool) string {
	isFree := func(cand string) bool {
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return true
		}
		return allowExisting != nil && allowExisting(cand)
	}
	if isFree(basePath) {
		return basePath
	}
	ext := filepath.Ext(basePath)
	stem := strings.TrimSuffix(basePath, ext)
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if isFree(cand) {
			return cand
		}
	}
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	return fmt.Sprintf("%s (%s)%s", stem, hex.EncodeToString(suffix[:]), ext)
}

// PreserveCorruptFile saves a forensic backup copy of a malformed config/state file so
// subsequent atomic writes do not permanently destroy potentially recoverable user data.
func PreserveCorruptFile(path string) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	bak := fmt.Sprintf("%s.corrupt.%s.bak", path, hex.EncodeToString(suffix[:]))
	_ = os.WriteFile(bak, raw, 0o600)
}
