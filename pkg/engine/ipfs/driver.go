// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const progressBuckets = 64

var defaultGateways = []string{
	"https://ipfs.io",
	"https://dweb.link",
	"https://w3s.link",
}

// Driver implements Pure-Go IPFS/IPNS downloads via multi-gateway HTTP failover.
type Driver struct {
	Vault    *authvault.Vault
	Client   *http.Client
	Gateways []string
}

// NewDriver constructs an IPFS/IPNS transport driver.
func NewDriver(vault *authvault.Vault) *Driver {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = authvault.TransportProxy(vault)
	return &Driver{
		Vault:  vault,
		Client: &http.Client{Transport: tr},
	}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolIPFS }

// Supports matches ipfs:// and ipns:// URIs.
func (d *Driver) Supports(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(u, "ipfs://") || strings.HasPrefix(u, "ipns://")
}

func resolveGatewayPath(raw string) (ns, cidPath, fileName string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", "", fmt.Errorf("ipfs: invalid URI: %w", err)
	}
	sc := strings.ToLower(u.Scheme)
	if sc != "ipfs" && sc != "ipns" {
		return "", "", "", fmt.Errorf("ipfs: unsupported scheme %q", u.Scheme)
	}
	id := u.Hostname()
	if id == "" {
		return "", "", "", errors.New("ipfs: missing CID or IPNS name")
	}
	rel := strings.TrimPrefix(u.Path, "/")
	cidPath = id
	if rel != "" {
		cidPath += "/" + rel
		fileName = core.SanitizeFileName(filepath.Base(rel), id)
	} else {
		fileName = core.SanitizeFileName(id, "ipfs-object")
	}
	return sc, cidPath, fileName, nil
}

// Execute fetches an ipfs:// or ipns:// resource across configured gateways with automatic failover.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	ns, cidPath, inferredName, err := resolveGatewayPath(spec.URI)
	if err != nil {
		return err
	}
	fileName := spec.FileName
	if fileName == "" {
		fileName = inferredName
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, fileName)
	partPath := destPath + ".siphon.part"

	gateways := d.gateways(spec.Mirrors)
	if len(gateways) == 0 {
		return errors.New("ipfs: no gateways configured")
	}

	var lastErr error
	for _, gw := range gateways {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		target := strings.TrimRight(gw, "/") + "/" + ns + "/" + cidPath
		if rep != nil {
			rep.SetState(core.StateProbing, fmt.Sprintf("Querying %s", gw))
		}
		err = d.fetchFromGateway(ctx, target, partPath, destPath, fileName, rep)
		if err == nil {
			finalDest := destPath
			if _, sErr := os.Stat(finalDest); sErr == nil {
				finalDest = core.UniqueDestPath(destPath, nil)
			}
			if rErr := os.Rename(partPath, finalDest); rErr != nil {
				return rErr
			}
			st, _ := os.Stat(finalDest)
			var done int64
			if st != nil {
				done = st.Size()
			}
			if rep != nil {
				rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, done, true)
				rep.UpdateProgress(done, 0, 0, 0, fullBuckets(), "Completed")
			}
			return nil
		}
		lastErr = err
	}
	return fmt.Errorf("ipfs: all %d gateways failed: %w", len(gateways), lastErr)
}

func (d *Driver) gateways(mirrors []string) []string {
	if len(mirrors) > 0 {
		return mirrors
	}
	if len(d.Gateways) > 0 {
		return d.Gateways
	}
	return defaultGateways
}

func (d *Driver) fetchFromGateway(ctx context.Context, target, partPath, destPath, fileName string, rep core.ProgressReporter) error {
	var offset int64
	if st, err := os.Stat(partPath); err == nil && !st.IsDir() {
		offset = st.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := d.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, target)
	}
	resumable := resp.StatusCode == http.StatusPartialContent
	total := resp.ContentLength
	if resumable && total > 0 {
		total += offset
	} else if !resumable {
		offset = 0
	}
	flags := os.O_CREATE | os.O_WRONLY
	if resumable {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	if rep != nil {
		rep.SetResolvedTarget(fileName, destPath, maxInt64(total, 0), true)
		rep.SetState(core.StateActive, "Downloading via IPFS gateway")
	}
	buf := make([]byte, 64*1024)
	done := offset
	start := time.Now()
	lastTick := start
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if rep != nil && rep.Limiter() != nil {
				if lErr := rep.Limiter().WaitN(ctx, n); lErr != nil {
					return lErr
				}
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			done += int64(n)
			now := time.Now()
			if rep != nil && now.Sub(lastTick) >= 100*time.Millisecond {
				elapsed := now.Sub(start).Seconds()
				var speed int64
				if elapsed > 0 {
					speed = int64(float64(done-offset) / elapsed)
				}
				rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, total), "IPFS transfer")
				lastTick = now
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			return rErr
		}
	}
	return out.Sync()
}

func (d *Driver) httpClient() *http.Client {
	if d.Client != nil {
		return d.Client
	}
	return http.DefaultClient
}

func progressBucketsFor(done, total int64) []core.BucketState {
	b := make([]core.BucketState, progressBuckets)
	if total <= 0 {
		return b
	}
	filled := int(float64(done) / float64(total) * progressBuckets)
	if filled > progressBuckets {
		filled = progressBuckets
	}
	for i := 0; i < filled; i++ {
		b[i] = core.BucketCompleted
	}
	if filled < progressBuckets {
		b[filled] = core.BucketActive
	}
	return b
}

func fullBuckets() []core.BucketState {
	b := make([]core.BucketState, progressBuckets)
	for i := range b {
		b[i] = core.BucketCompleted
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
