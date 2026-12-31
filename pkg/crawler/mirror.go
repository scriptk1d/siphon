// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package crawler

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	maxMirrorAssetBytes   = 64 * 1024 * 1024 // 64 MiB cap per crawled page/asset
	defaultMaxMirrorPages = 500              // Default page/asset ceiling to guard against infinite link graphs
)

var (
	attrLinkRe = regexp.MustCompile(`(?i)\b(href|src)\s*=\s*["']([^"'#?]+)(?:\?[^"'#]*)?["']`)
	cssURLRe   = regexp.MustCompile(`(?i)url\(\s*["']?([^"')#?]+)(?:\?[^"')#]*)?["']?\s*\)`)
)

// Driver executes bounded concurrent site mirroring, offline relative-link rewriting, and single-file ZIP archive export.
type Driver struct {
	client *http.Client
	vault  *authvault.Vault
}

// NewDriver constructs a site-mirroring transport driver.
func NewDriver(vault *authvault.Vault) *Driver {
	tr := &http.Transport{
		Proxy:               authvault.TransportProxy(vault),
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	}
	return &Driver{
		client: &http.Client{Transport: tr, Timeout: 30 * time.Second},
		vault:  vault,
	}
}

// Kind returns the canonical protocol identifier.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolSiteMirror }

// Supports returns false for implicit URI matching because site mirroring is invoked explicitly via ProtocolSiteMirror.
func (d *Driver) Supports(_ string) bool { return false }

type crawlNode struct {
	u     *url.URL
	depth int
}

func localRelPathForURL(u *url.URL, isHTML bool) string {
	clean := path.Clean("/" + u.Path)
	if clean == "." || clean == "/" || strings.HasSuffix(u.Path, "/") {
		clean = path.Join(clean, "index.html")
	} else if isHTML && filepath.Ext(clean) == "" {
		clean += ".html"
	}
	res := strings.TrimPrefix(clean, "/")
	if res == "" {
		return "index.html"
	}
	return res
}

func rewriteOfflineReferences(content string, pageURL, rootURL *url.URL, pageRelPath string) (string, []*url.URL) {
	var discovered []*url.URL
	pageDir := path.Dir(pageRelPath)

	rewriteTarget := func(rawRef string) (string, bool) {
		trimmed := strings.TrimSpace(rawRef)
		if trimmed == "" || strings.HasPrefix(trimmed, "data:") || strings.HasPrefix(trimmed, "mailto:") || strings.HasPrefix(trimmed, "javascript:") {
			return rawRef, false
		}
		refURL, err := url.Parse(trimmed)
		if err != nil {
			return rawRef, false
		}
		abs := pageURL.ResolveReference(refURL)
		if !strings.EqualFold(abs.Hostname(), rootURL.Hostname()) || (abs.Scheme != "http" && abs.Scheme != "https") {
			return rawRef, false
		}
		abs.Fragment = ""
		discovered = append(discovered, abs)

		ext := strings.ToLower(path.Ext(abs.Path))
		likelyHTML := ext == "" || ext == ".html" || ext == ".htm"
		targetRel := localRelPathForURL(abs, likelyHTML)
		relLink, rErr := filepath.Rel(filepath.FromSlash(pageDir), filepath.FromSlash(targetRel))
		if rErr != nil {
			return targetRel, true
		}
		return filepath.ToSlash(relLink), true
	}

	rewritten := attrLinkRe.ReplaceAllStringFunc(content, func(m string) string {
		sub := attrLinkRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		if newRef, ok := rewriteTarget(sub[2]); ok {
			return fmt.Sprintf(`%s="%s"`, sub[1], newRef)
		}
		return m
	})

	rewritten = cssURLRe.ReplaceAllStringFunc(rewritten, func(m string) string {
		sub := cssURLRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		if newRef, ok := rewriteTarget(sub[1]); ok {
			return fmt.Sprintf(`url("%s")`, newRef)
		}
		return m
	})

	return rewritten, discovered
}

// Execute crawls a site graph up to spec.MaxDepth, rewrites links for offline viewing, and optionally bundles a .zip archive.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	rootURL, err := url.Parse(strings.TrimSpace(spec.URI))
	if err != nil || rootURL.Host == "" || (rootURL.Scheme != "http" && rootURL.Scheme != "https") {
		return errors.New("crawler: invalid root site URL")
	}
	maxDepth := spec.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 2
	}
	maxPages := spec.MaxPages
	if maxPages <= 0 {
		maxPages = defaultMaxMirrorPages
	}

	siteSlug := core.SanitizeFileName(strings.ReplaceAll(rootURL.Host, ":", "_"), "site")
	mirrorRoot, err := core.SafeJoinUnder(spec.SaveDir, siteSlug+"-mirror")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(mirrorRoot, 0o755); err != nil {
		return err
	}

	targetDisplay := mirrorRoot
	if spec.BundleArchive {
		targetDisplay = mirrorRoot + ".zip"
	}
	if rep != nil {
		rep.SetResolvedTarget(filepath.Base(targetDisplay), targetDisplay, 0, false)
	}

	visited := map[string]bool{rootURL.String(): true}
	var visMu sync.Mutex

	currentLevel := []crawlNode{{u: rootURL, depth: 0}}
	var (
		savedFiles []string
		totalBytes int64
		start      = time.Now()
		lastRep    = time.Time{}
		buckets    = make([]core.BucketState, 64)
	)

	workers := min(max(spec.MaxConnections, 1), 16)

	for len(currentLevel) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var (
			nextLevel []crawlNode
			nextMu    sync.Mutex
			wg        sync.WaitGroup
			firstErr  error
			errOnce   sync.Once
		)
		poolSize := min(workers, len(currentLevel))
		jobs := make(chan crawlNode, poolSize*2)

		for w := 0; w < poolSize; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for node := range jobs {
					if ctx.Err() != nil {
						return
					}
					req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, node.u.String(), nil)
					if rErr != nil {
						continue
					}
					if d.vault != nil {
						d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
					}
					resp, rErr := d.client.Do(req)
					if rErr != nil {
						if node.depth == 0 {
							errOnce.Do(func() { firstErr = rErr })
						}
						continue
					}
					if resp.StatusCode >= 400 {
						_ = resp.Body.Close()
						if node.depth == 0 {
							errOnce.Do(func() { firstErr = fmt.Errorf("crawler: root HTTP %d", resp.StatusCode) })
						}
						continue
					}
					body, rErr := io.ReadAll(io.LimitReader(resp.Body, maxMirrorAssetBytes))
					_ = resp.Body.Close()
					if rErr != nil {
						continue
					}

					ct := strings.ToLower(resp.Header.Get("Content-Type"))
					isHTML := strings.Contains(ct, "text/html") || strings.HasSuffix(node.u.Path, ".html") || node.u.Path == "" || strings.HasSuffix(node.u.Path, "/")
					isCSS := strings.Contains(ct, "text/css") || strings.HasSuffix(node.u.Path, ".css")

					relPath := localRelPathForURL(node.u, isHTML)
					outBytes := body

					if isHTML || isCSS {
						rewritten, links := rewriteOfflineReferences(string(body), node.u, rootURL, relPath)
						outBytes = []byte(rewritten)
						if node.depth < maxDepth {
							for _, child := range links {
								key := child.String()
								visMu.Lock()
								seen := visited[key] || len(visited) >= maxPages
								if !seen {
									visited[key] = true
								}
								visMu.Unlock()
								if !seen {
									nextMu.Lock()
									nextLevel = append(nextLevel, crawlNode{u: child, depth: node.depth + 1})
									nextMu.Unlock()
								}
							}
						}
					}

					fullOut, jErr := core.SafeJoinUnder(mirrorRoot, relPath)
					if jErr == nil {
						if core.WriteFileAtomic(fullOut, outBytes, 0o644) == nil {
							nextMu.Lock()
							savedFiles = append(savedFiles, fullOut)
							totalBytes += int64(len(outBytes))
							cnt := len(savedFiles)
							tb := totalBytes
							now := time.Now()
							shouldReport := rep != nil && now.Sub(lastRep) >= 100*time.Millisecond
							if shouldReport {
								lastRep = now
								for b := 0; b < min(64, cnt*4); b++ {
									buckets[b] = core.BucketCompleted
								}
								el := max(0.001, now.Sub(start).Seconds())
								rep.UpdateProgress(tb, int64(float64(tb)/el), poolSize, 0, buckets, fmt.Sprintf("Saved %d offline pages/assets (depth %d/%d)", cnt, node.depth, maxDepth))
							}
							nextMu.Unlock()
						}
					}
				}
			}()
		}

		for _, item := range currentLevel {
			select {
			case jobs <- item:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				break
			}
		}
		close(jobs)
		wg.Wait()
		if firstErr != nil {
			return firstErr
		}
		currentLevel = nextLevel
	}

	if rep != nil {
		for b := range buckets {
			buckets[b] = core.BucketCompleted
		}
		rep.UpdateProgress(totalBytes, 0, 0, 0, buckets, fmt.Sprintf("Saved %d offline pages/assets", len(savedFiles)))
	}

	if spec.BundleArchive {
		outZip := core.UniqueDestPath(mirrorRoot+".zip", nil)
		if err := zipDirectory(mirrorRoot, outZip); err != nil {
			return err
		}
		if rep != nil {
			rep.SetResolvedTarget(filepath.Base(outZip), outZip, totalBytes, false)
		}
	}
	return nil
}

func zipDirectory(srcDir, outZip string) error {
	tmpZip := outZip + ".tmp"
	zf, err := os.Create(tmpZip)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(zf)

	walkErr := filepath.Walk(srcDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	})
	if walkErr != nil {
		_ = zw.Close()
		_ = zf.Close()
		_ = os.Remove(tmpZip)
		return walkErr
	}
	if err := zw.Close(); err != nil {
		_ = zf.Close()
		_ = os.Remove(tmpZip)
		return err
	}
	if err := zf.Sync(); err != nil {
		_ = zf.Close()
		_ = os.Remove(tmpZip)
		return err
	}
	if err := zf.Close(); err != nil {
		_ = os.Remove(tmpZip)
		return err
	}
	return os.Rename(tmpZip, outZip)
}
