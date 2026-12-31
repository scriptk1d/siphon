// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bridge

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/scriptk1d/siphon/extensions"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

// DefaultExtensionDir returns the default directory where the unpacked browser extensions are exported.
func DefaultExtensionDir() string {
	return filepath.Join(ipc.RuntimeDir(), "browser-extension")
}

// ExportBrowserExtension unpacks ready-to-load Chrome (chrome/) and Firefox (firefox/) extension folders into destDir.
func ExportBrowserExtension(destDir string) (string, error) {
	if strings.TrimSpace(destDir) == "" {
		destDir = DefaultExtensionDir()
	}
	absDir, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	if err := exportBrowserVariant(filepath.Join(absDir, "chrome"), "webext/manifest.json"); err != nil {
		return "", err
	}
	if err := exportBrowserVariant(filepath.Join(absDir, "firefox"), "webext/manifest.firefox.json"); err != nil {
		return "", err
	}
	return absDir, nil
}

func exportBrowserVariant(targetDir, manifestEmbedPath string) error {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	manifestBytes, err := extensions.WebExtFS.ReadFile(manifestEmbedPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(targetDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		return err
	}

	return fs.WalkDir(extensions.WebExtFS, "webext", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := strings.TrimPrefix(p, "webext")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || rel == "manifest.json" || rel == "manifest.firefox.json" {
			return nil
		}
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if mkErr := os.MkdirAll(filepath.Dir(dst), 0o755); mkErr != nil {
			return mkErr
		}
		raw, rErr := extensions.WebExtFS.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		return os.WriteFile(dst, raw, 0o644)
	})
}
