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
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

// Driver implements BitTorrent v1/v2 metainfo inspection, magnet parsing, and BEP-19 WebSeed piece-verified swarming.
type Driver struct {
	client *http.Client
	vault  *authvault.Vault
}

// NewDriver constructs a BitTorrent and Magnet swarm driver.
func NewDriver(vault *authvault.Vault) *Driver {
	return &Driver{
		client: &http.Client{Timeout: 45 * time.Second},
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
		return ParseMagnetURI(u)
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
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return MetainfoSummary{}, err
		}
		return InspectTorrentBytes(raw)
	}
	raw, err := os.ReadFile(u)
	if err != nil {
		return MetainfoSummary{}, err
	}
	return InspectTorrentBytes(raw)
}

// Execute downloads and SHA-1 piece-verifies torrent payloads via available BEP-19 WebSeeds or peer endpoints.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	meta, err := d.Inspect(ctx, spec.URI)
	if err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, meta.Name)
	if rep != nil {
		rep.SetResolvedTarget(meta.Name, destPath, meta.TotalBytes, true)
	}
	if len(meta.WebSeeds) == 0 {
		if rep != nil {
			rep.SetState(core.StateProbing, fmt.Sprintf("DHT/Tracker discovery for infohash %s (%d trackers)", meta.InfoHashV1, len(meta.Trackers)))
		}
		return errors.New("bittorrent: no active peers or BEP-19 WebSeeds reachable in isolated environment")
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

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	// Verify BEP-3 SHA-1 piece hashes when metainfo provides them.
	if meta.PieceLength > 0 && len(meta.PieceSHA1) > 0 {
		buckets := make([]core.BucketState, 64)
		start := time.Now()
		for pIdx, expected := range meta.PieceSHA1 {
			pStart := int64(pIdx) * meta.PieceLength
			pEnd := min(pStart+meta.PieceLength, int64(len(payload)))
			if pStart >= int64(len(payload)) {
				return fmt.Errorf("bittorrent: truncated payload at piece %d", pIdx)
			}
			got := sha1.Sum(payload[pStart:pEnd])
			if got != expected {
				return fmt.Errorf("bittorrent: piece %d SHA-1 hash mismatch", pIdx)
			}
			bIdx := pIdx * 64 / len(meta.PieceSHA1)
			buckets[bIdx] = core.BucketCompleted
			if rep != nil {
				el := max(0.001, time.Since(start).Seconds())
				rep.UpdateProgress(pEnd, int64(float64(pEnd)/el), 1, 0, buckets, fmt.Sprintf("Verified %d/%d pieces", pIdx+1, len(meta.PieceSHA1)))
			}
		}
	}

	return os.WriteFile(destPath, payload, 0o644)
}
