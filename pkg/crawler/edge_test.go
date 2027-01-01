// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package crawler

import (
	"archive/zip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalRelPathForURLAndRewriteOffline(t *testing.T) {
	u1, _ := url.Parse("https://docs.example.com/")
	if got := localRelPathForURL(u1, true); got != "index.html" {
		t.Fatalf("root path = %q, want index.html", got)
	}
	u2, _ := url.Parse("https://docs.example.com/guide/intro")
	if got := filepath.ToSlash(localRelPathForURL(u2, true)); got != "guide/intro.html" {
		t.Fatalf("html path = %q, want guide/intro.html", got)
	}
	u3, _ := url.Parse("https://docs.example.com/assets/app.css")
	if got := filepath.ToSlash(localRelPathForURL(u3, false)); got != "assets/app.css" {
		t.Fatalf("asset path = %q, want assets/app.css", got)
	}

	root, _ := url.Parse("https://docs.example.com/")
	page, _ := url.Parse("https://docs.example.com/guide/index.html")
	html := `<a href="/about.html#team">About</a><a href="https://evil.other/steal">Ext</a><img src="../img/logo.png">`
	rewritten, links := rewriteOfflineReferences(html, page, root, filepath.Join("guide", "index.html"))
	if len(links) == 0 {
		t.Fatal("expected discovered same-origin links")
	}
	for _, l := range links {
		if l.Host != "docs.example.com" {
			t.Fatalf("cross-origin link leaked into crawl queue: %s", l.String())
		}
	}
	if !strings.Contains(rewritten, "https://evil.other/steal") {
		t.Fatalf("expected external link left intact, got: %s", rewritten)
	}
}

func TestZipDirectoryIntegrity(t *testing.T) {
	src := t.TempDir()
	sub := filepath.Join(src, "assets")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}

	outZip := filepath.Join(t.TempDir(), "bundle.zip")
	if err := zipDirectory(src, outZip); err != nil {
		t.Fatalf("zipDirectory: %v", err)
	}
	zr, err := zip.OpenReader(outZip)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	if len(zr.File) != 2 {
		t.Fatalf("expected 2 zipped files, got %d", len(zr.File))
	}
}
