// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const maxMetainfoBytes = 32 * 1024 * 1024 // 32 MiB ceiling on .torrent files

// Driver implements BitTorrent v1/v2 metainfo inspection, magnet parsing, and streaming BEP-19 WebSeed piece-verified swarming.
type Driver struct {
	client        *http.Client
	vault         *authvault.Vault
	btMu          sync.Mutex
	btClient      *torrent.Client
	dlLimiter     *rate.Limiter
	extraTrackers []string
}

// NewDriver constructs a BitTorrent and Magnet swarm driver.
func NewDriver(vault *authvault.Vault) *Driver {
	tr := &http.Transport{
		Proxy:           authvault.TransportProxy(vault),
		MaxIdleConns:    32,
		IdleConnTimeout: 60 * time.Second,
	}
	return &Driver{
		client: &http.Client{Transport: tr, Timeout: 60 * time.Second},
		vault:  vault,
	}
}

// Kind returns the canonical protocol identifier.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolBitTorrent }

// Supports matches magnet links and .torrent metainfo locators.
func (d *Driver) Supports(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(u, "magnet:?") || strings.HasSuffix(u, ".torrent")
}

// Inspect resolves metadata from a local .torrent file, remote .torrent URL, or magnet URI.
func (d *Driver) Inspect(ctx context.Context, uri string) (MetainfoSummary, error) {
	u := strings.TrimSpace(uri)
	if strings.HasPrefix(strings.ToLower(u), "magnet:?") {
		m, err := ParseMagnetURI(u)
		m.SourceURI = u
		return m, err
	}
	if strings.HasPrefix(strings.ToLower(u), "http://") || strings.HasPrefix(strings.ToLower(u), "https://") {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return MetainfoSummary{}, err
		}
		if d.vault != nil {
			d.vault.DecorateRequest(req, "", nil)
		}
		resp, err := d.client.Do(req)
		if err != nil {
			return MetainfoSummary{}, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return MetainfoSummary{}, fmt.Errorf("bittorrent: metainfo HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMetainfoBytes))
		if err != nil {
			return MetainfoSummary{}, err
		}
		m, err := InspectTorrentBytes(raw)
		m.SourceURI = u
		return m, err
	}
	st, err := os.Stat(u)
	if err != nil {
		return MetainfoSummary{}, err
	}
	if st.Size() > maxMetainfoBytes {
		return MetainfoSummary{}, errors.New("bittorrent: .torrent file exceeds 32 MiB limit")
	}
	raw, err := os.ReadFile(u)
	if err != nil {
		return MetainfoSummary{}, err
	}
	m, err := InspectTorrentBytes(raw)
	m.SourceURI = u
	return m, err
}

// Execute streams and SHA-1 piece-verifies torrent payloads to disk without buffering the entire payload in RAM.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	meta, err := d.Inspect(ctx, spec.URI)
	if err != nil {
		return err
	}
	destPath, err := core.SafeJoinUnder(spec.SaveDir, meta.Name)
	if err != nil {
		return err
	}
	if rep != nil {
		rep.SetResolvedTarget(meta.Name, destPath, meta.TotalBytes, true)
	}
	if len(meta.WebSeeds) == 0 {
		return d.executeSwarm(ctx, spec, meta, rep)
	}

	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	seedURL := meta.WebSeeds[0]
	if strings.HasSuffix(seedURL, "/") && len(meta.Files) == 1 {
		seedURL += meta.Name
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, seedURL, nil)
	if err != nil {
		return err
	}
	if d.vault != nil {
		d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("bittorrent: WebSeed HTTP %d", resp.StatusCode)
	}

	destPath = core.UniqueDestPath(destPath, nil)
	if rep != nil {
		rep.SetResolvedTarget(filepath.Base(destPath), destPath, meta.TotalBytes, false)
	}
	tmpPath := destPath + ".siphon.part"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		_ = out.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	var limiter *core.RateLimiter
	if rep != nil {
		limiter = rep.Limiter()
	}

	if meta.PieceLength > 0 && len(meta.PieceSHA1) > 0 {
		pieceBuf := make([]byte, min(meta.PieceLength, 8*1024*1024))
		buckets := make([]core.BucketState, 64)
		start := time.Now()
		var written int64

		for pIdx, expected := range meta.PieceSHA1 {
			want := meta.PieceLength
			if meta.TotalBytes > 0 && written+want > meta.TotalBytes {
				want = meta.TotalBytes - written
			}
			if want <= 0 {
				break
			}
			if int64(len(pieceBuf)) < want {
				pieceBuf = make([]byte, want)
			}
			n, rErr := io.ReadFull(resp.Body, pieceBuf[:want])
			if rErr != nil && !errors.Is(rErr, io.ErrUnexpectedEOF) {
				return fmt.Errorf("bittorrent: read piece %d: %w", pIdx, rErr)
			}
			if int64(n) != want && pIdx < len(meta.PieceSHA1)-1 {
				return fmt.Errorf("bittorrent: truncated payload at piece %d", pIdx)
			}
			if limiter != nil && n > 0 {
				if lErr := limiter.WaitN(ctx, n); lErr != nil {
					return lErr
				}
			}
			got := sha1.Sum(pieceBuf[:n])
			if got != expected {
				return fmt.Errorf("bittorrent: piece %d SHA-1 hash mismatch", pIdx)
			}
			if _, wErr := out.Write(pieceBuf[:n]); wErr != nil {
				return wErr
			}
			written += int64(n)
			bIdx := pIdx * 64 / len(meta.PieceSHA1)
			buckets[bIdx] = core.BucketCompleted
			if rep != nil {
				el := max(0.001, time.Since(start).Seconds())
				rep.UpdateProgress(written, int64(float64(written)/el), 1, 0, buckets, fmt.Sprintf("Verified %d/%d pieces", pIdx+1, len(meta.PieceSHA1)))
			}
		}
	} else {
		if _, err := io.Copy(out, resp.Body); err != nil {
			return err
		}
	}

	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(destPath)
		if err2 := os.Rename(tmpPath, destPath); err2 != nil {
			return err2
		}
	}
	cleanupTmp = false
	return nil
}

// SetExtraTrackers configures user-supplied tracker announce URLs merged into every non-local swarm.
func (d *Driver) SetExtraTrackers(raw []string) {
	var cleaned []string
	seen := make(map[string]struct{}, len(raw))
	for _, line := range raw {
		for _, tok := range strings.Fields(line) {
			u := strings.TrimSpace(tok)
			l := strings.ToLower(u)
			if !strings.HasPrefix(l, "udp://") && !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "ws://") && !strings.HasPrefix(l, "wss://") {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			cleaned = append(cleaned, u)
		}
	}
	d.btMu.Lock()
	d.extraTrackers = cleaned
	d.btMu.Unlock()
}

// ExtraTrackers returns a copy of user-configured extra tracker announce URLs.
func (d *Driver) ExtraTrackers() []string {
	d.btMu.Lock()
	defer d.btMu.Unlock()
	out := make([]string, len(d.extraTrackers))
	copy(out, d.extraTrackers)
	return out
}
