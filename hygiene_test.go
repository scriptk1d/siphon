// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package siphon_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

const requiredSPDX = "// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0"

func containsCJK(s string) (rune, bool) {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
			(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF) {
			return r, true
		}
	}
	return 0, false
}

func isLocalizedChineseDoc(relPath string) bool {
	sl := filepath.ToSlash(relPath)
	return strings.HasSuffix(sl, ".zh-CN.md") || strings.HasPrefix(sl, "docs/zh-CN/")
}

func TestZeroCJKInAllCommentsAndSourceFiles(t *testing.T) {
	fset := token.NewFileSet()
	goCount := 0

	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "screenshots" || d.Name() == "dist" {
				return filepath.SkipDir
			}
			return nil
		}

		ext := filepath.Ext(d.Name())
		if ext == ".go" {
			goCount++
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			content := string(raw)
			if !strings.HasPrefix(content, requiredSPDX) {
				t.Errorf("%s is missing required SPDX license header", p)
			}

			fileAST, err := parser.ParseFile(fset, p, raw, parser.ParseComments)
			if err != nil {
				t.Fatalf("parse %s: %v", p, err)
			}
			for _, cg := range fileAST.Comments {
				for _, c := range cg.List {
					if r, bad := containsCJK(c.Text); bad {
						pos := fset.Position(c.Pos())
						t.Errorf("%s:%d: forbidden CJK character %q (%U) in comment: %s",
							pos.Filename, pos.Line, r, r, c.Text)
					}
				}
			}
			if r, bad := containsCJK(content); bad {
				t.Errorf("%s: forbidden CJK character %q (%U) in source file", p, r, r)
			}
		} else if ext == ".js" || ext == ".yml" || ext == ".yaml" || (ext == ".md" && !isLocalizedChineseDoc(p)) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			if r, bad := containsCJK(string(raw)); bad {
				t.Errorf("%s: forbidden CJK character %q (%U)", p, r, r)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repository: %v", err)
	}
	if goCount < 25 {
		t.Fatalf("expected at least 25 Go files scanned, got %d", goCount)
	}
}

func TestZeroSiblingCouplingAndHeadlessEngineIsolation(t *testing.T) {
	fset := token.NewFileSet()

	// 1. Engine transport drivers under pkg/engine/* must never import sibling pkg/engine/* drivers.
	entries, err := os.ReadDir("pkg/engine")
	if err != nil {
		t.Fatalf("readdir pkg/engine: %v", err)
	}
	for _, sub := range entries {
		if !sub.IsDir() {
			continue
		}
		subDir := filepath.Join("pkg/engine", sub.Name())
		files, err := os.ReadDir(subDir)
		if err != nil {
			t.Fatalf("readdir %s: %v", subDir, err)
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".go") {
				continue
			}
			fp := filepath.Join(subDir, f.Name())
			astFile, err := parser.ParseFile(fset, fp, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports %s: %v", fp, err)
			}
			for _, imp := range astFile.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(impPath, "github.com/scriptk1d/siphon/pkg/engine/") {
					t.Errorf("driver %s must have zero sibling coupling, but imports %q", fp, impPath)
				}
			}
		}
	}

	// 2. Headless domain packages must never depend on GUI packages (nothing UI/desktop/workbench, mygo, pkg/workbench, pkg/appicon).
	headlessRoots := []string{
		"assets",
		"pkg/core",
		"pkg/ipc",
		"pkg/authvault",
		"pkg/engine",
		"pkg/bittorrent",
		"pkg/crawler",
		"pkg/bridge",
		"pkg/updater",
	}
	for _, root := range headlessRoots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return walkErr
			}
			astFile, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s: %v", p, err)
			}
			for _, imp := range astFile.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if impPath == "github.com/scriptk1d/nothing/updater" && strings.HasPrefix(filepath.ToSlash(p), "pkg/updater/") {
					continue
				}
				if strings.HasPrefix(impPath, "github.com/scriptk1d/nothing") ||
					strings.HasPrefix(impPath, "github.com/egoist/mygo") ||
					strings.HasPrefix(impPath, "github.com/scriptk1d/siphon/pkg/workbench") ||
					strings.HasPrefix(impPath, "github.com/scriptk1d/siphon/pkg/appicon") ||
					strings.HasPrefix(impPath, "github.com/scriptk1d/siphon/cmd/") {
					t.Errorf("headless package file %s must not import GUI or top-level binary dependency %q", p, impPath)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}

func TestStrictLayeringAndModularityCeiling(t *testing.T) {
	const maxLines = 1000
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if lc := strings.Count(string(raw), "\n"); lc > maxLines {
			t.Errorf("modularity ceiling exceeded: %s has %d lines (max %d)", p, lc, maxLines)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repository: %v", err)
	}
}
