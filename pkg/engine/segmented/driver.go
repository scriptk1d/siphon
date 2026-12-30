// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package segmented

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const defaultMinStealBytes = 128 * 1024

type checkpointMeta struct {
	URI        string           `json:"uri"`
	TotalBytes int64            `json:"total_bytes"`
	ETag       string           `json:"etag,omitempty"`
	Spans      []core.RangeSpan `json:"spans"`
}

// Driver implements dynamic work-stealing segmented HTTP/HTTPS transfers with checkpoint resume.
type Driver struct {
	client        *http.Client
	vault         *authvault.Vault
	minStealBytes int64
}

// NewDriver constructs a segmented HTTP transport driver bound to vault.
func NewDriver(vault *authvault.Vault, minStealBytes int64) *Driver {
	if minStealBytes <= 0 {
		minStealBytes = defaultMinStealBytes
	}
	tr := &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     60 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	return &Driver{
		client:        &http.Client{Transport: tr},
		vault:         vault,
		minStealBytes: minStealBytes,
	}
}

// Kind returns the canonical protocol identifier.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolSegmentedHTTP }

// Supports matches standard HTTP and HTTPS resource URIs.
func (d *Driver) Supports(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

type probeInfo struct {
	fileName     string
	totalBytes   int64
	acceptRanges bool
	etag         string
}

func parseContentRangeTotal(hdr string) int64 {
	// Format: "bytes 0-0/1048576"
	slash := strings.LastIndexByte(hdr, '/')
	if slash < 0 || slash+1 >= len(hdr) {
		return -1
	}
	totStr := strings.TrimSpace(hdr[slash+1:])
	if totStr == "*" {
		return -1
	}
	n, err := strconv.ParseInt(totStr, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func resolveDownloadName(spec core.TaskSpec, resp *http.Response) string {
	if spec.FileName != "" {
		return filepath.Base(spec.FileName)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := params["filename"]; fn != "" {
				return filepath.Base(fn)
			}
		}
	}
	if resp.Request != nil && resp.Request.URL != nil {
		base := filepath.Base(resp.Request.URL.Path)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	if u, err := url.Parse(spec.URI); err == nil {
		base := filepath.Base(u.Path)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	return "download.bin"
}

func (d *Driver) probe(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) (probeInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URI, nil)
	if err != nil {
		return probeInfo{}, err
	}
	if d.vault != nil {
		d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
	req.Header.Set("Range", "bytes=0-0")

	resp, err := d.client.Do(req)
	if err != nil {
		return probeInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if rep != nil {
			rep.MarkAuthExpired(fmt.Sprintf("HTTP %d authentication required or session expired", resp.StatusCode))
		}
		return probeInfo{}, fmt.Errorf("segmented: HTTP %d authentication rejected", resp.StatusCode)
	}
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		return probeInfo{}, fmt.Errorf("segmented: probe failed with HTTP %d", resp.StatusCode)
	}

	info := probeInfo{
		fileName: resolveDownloadName(spec, resp),
		etag:     resp.Header.Get("ETag"),
	}
	if resp.StatusCode == http.StatusPartialContent {
		info.acceptRanges = true
		info.totalBytes = parseContentRangeTotal(resp.Header.Get("Content-Range"))
	} else if resp.StatusCode == http.StatusOK {
		info.acceptRanges = strings.EqualFold(resp.Header.Get("Accept-Ranges"), "bytes")
		info.totalBytes = resp.ContentLength
	}
	return info, nil
}

// Execute runs dynamic work-stealing segmented HTTP download or single-stream fallback.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	info, err := d.probe(ctx, spec, rep)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, info.fileName)
	metaPath := destPath + ".siphon.meta"

	if rep != nil {
		rep.SetResolvedTarget(info.fileName, destPath, info.totalBytes, info.acceptRanges && info.totalBytes > 0)
	}

	if !info.acceptRanges || info.totalBytes <= 0 || spec.MaxConnections <= 1 {
		return d.downloadSingleStream(ctx, spec, destPath, info.totalBytes, rep)
	}

	// Load or initialize sparse file & checkpoint spans.
	var savedSpans []core.RangeSpan
	if rawMeta, mErr := os.ReadFile(metaPath); mErr == nil {
		var cm checkpointMeta
		if json.Unmarshal(rawMeta, &cm) == nil && cm.TotalBytes == info.totalBytes && (cm.ETag == "" || info.etag == "" || cm.ETag == info.etag) {
			if st, sErr := os.Stat(destPath); sErr == nil && st.Size() == info.totalBytes {
				savedSpans = cm.Spans
			}
		}
	}

	var outFile *os.File
	if len(savedSpans) > 0 {
		outFile, err = os.OpenFile(destPath, os.O_RDWR, 0o644)
	} else {
		outFile, err = os.OpenFile(destPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
		if err == nil {
			err = outFile.Truncate(info.totalBytes)
		}
	}
	if err != nil {
		return err
	}
	defer outFile.Close()

	planner := core.RestoreSegmentPlanner(info.totalBytes, d.minStealBytes, savedSpans)
	if planner.IsComplete() {
		_ = os.Remove(metaPath)
		return nil
	}

	maxWorkers := spec.MaxConnections
	if maxWorkers > 32 {
		maxWorkers = 32
	}

	var (
		activeWorkers atomic.Int32
		stealCount    atomic.Int32
		bytesDelta    atomic.Int64
		firstErrMu    sync.Mutex
		firstErr      error
	)

	saveCheckpoint := func() {
		cm := checkpointMeta{
			URI:        spec.URI,
			TotalBytes: info.totalBytes,
			ETag:       info.etag,
			Spans:      planner.Snapshot(),
		}
		if raw, jErr := json.Marshal(cm); jErr == nil {
			_ = os.WriteFile(metaPath, raw, 0o600)
		}
	}

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()

	// Telemetry & checkpoint ticker
	tickerDone := make(chan struct{})
	go func() {
		defer close(tickerDone)
		tk := time.NewTicker(120 * time.Millisecond)
		defer tk.Stop()
		lastTime := time.Now()
		var smoothSpeed int64
		ticks := 0
		for {
			select {
			case <-workerCtx.Done():
				saveCheckpoint()
				return
			case now := <-tk.C:
				dt := now.Sub(lastTime).Seconds()
				lastTime = now
				delta := bytesDelta.Swap(0)
				if dt > 0 {
					inst := int64(float64(delta) / dt)
					if smoothSpeed == 0 {
						smoothSpeed = inst
					} else {
						smoothSpeed = (smoothSpeed*3 + inst*2) / 5
					}
				}
				ticks++
				if ticks%5 == 0 {
					saveCheckpoint()
				}
				if rep != nil {
					steals := int(stealCount.Load())
					workers := int(activeWorkers.Load())
					detail := fmt.Sprintf("%d streams · %d dynamic bisections", workers, steals)
					rep.UpdateProgress(planner.CompletedBytes(), smoothSpeed, workers, steals, planner.RenderBuckets(64), detail)
				}
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < maxWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if workerCtx.Err() != nil {
					return
				}
				span, cErr := planner.ClaimOrBisect()
				if errors.Is(cErr, core.ErrNoStealableRange) {
					return
				}
				if span.Stolen {
					stealCount.Add(1)
				}

				activeWorkers.Add(1)
				wErr := d.transferSpan(workerCtx, spec, outFile, planner, span, &bytesDelta, rep)
				activeWorkers.Add(-1)

				if wErr != nil {
					planner.ReleaseSpan(span.ID)
					if workerCtx.Err() == nil {
						firstErrMu.Lock()
						if firstErr == nil {
							firstErr = wErr
							cancelWorkers()
						}
						firstErrMu.Unlock()
					}
					return
				}
			}
		}()
	}

	wg.Wait()
	cancelWorkers()
	<-tickerDone

	if ctx.Err() != nil {
		saveCheckpoint()
		return ctx.Err()
	}
	if firstErr != nil {
		saveCheckpoint()
		return firstErr
	}
	if !planner.IsComplete() {
		saveCheckpoint()
		return fmt.Errorf("segmented: incomplete transfer (%d/%d bytes)", planner.CompletedBytes(), info.totalBytes)
	}

	if err := outFile.Sync(); err != nil {
		return err
	}
	_ = os.Remove(metaPath)
	if rep != nil {
		rep.UpdateProgress(info.totalBytes, 0, 0, int(stealCount.Load()), planner.RenderBuckets(64), "Completed")
	}
	return nil
}

func (d *Driver) transferSpan(
	ctx context.Context,
	spec core.TaskSpec,
	outFile *os.File,
	planner *core.SegmentPlanner,
	span core.RangeSpan,
	bytesDelta *atomic.Int64,
	rep core.ProgressReporter,
) error {
	if span.Current >= span.End {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URI, nil)
	if err != nil {
		return err
	}
	if d.vault != nil {
		d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", span.Current, span.End-1))

	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if rep != nil {
			rep.MarkAuthExpired(fmt.Sprintf("HTTP %d session expired during segment fetch", resp.StatusCode))
		}
		return fmt.Errorf("segmented: HTTP %d unauthorized", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("segmented: unexpected status %d on range [%d,%d)", resp.StatusCode, span.Current, span.End)
	}

	buf := make([]byte, 32*1024)
	offset := span.Current
	var limiter *core.RateLimiter
	if rep != nil {
		limiter = rep.Limiter()
	}

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if limiter != nil {
				if lErr := limiter.WaitN(ctx, n); lErr != nil {
					return lErr
				}
			}
			accepted, done := planner.Advance(span.ID, offset, int64(n))
			if accepted > 0 {
				if _, wErr := outFile.WriteAt(buf[:accepted], offset); wErr != nil {
					return wErr
				}
				offset += accepted
				bytesDelta.Add(accepted)
			}
			if done {
				// Either span reached natural end or tail was bisected and stolen by a faster worker.
				return nil
			}
		}
		if errors.Is(rErr, io.EOF) {
			return nil
		}
		if rErr != nil {
			return rErr
		}
	}
}

func (d *Driver) downloadSingleStream(
	ctx context.Context,
	spec core.TaskSpec,
	destPath string,
	totalBytes int64,
	rep core.ProgressReporter,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URI, nil)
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
		return fmt.Errorf("segmented: single-stream HTTP %d", resp.StatusCode)
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	buf := make([]byte, 32*1024)
	var written int64
	start := time.Now()
	var limiter *core.RateLimiter
	if rep != nil {
		limiter = rep.Limiter()
	}

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if limiter != nil {
				if lErr := limiter.WaitN(ctx, n); lErr != nil {
					return lErr
				}
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			written += int64(n)
			if rep != nil {
				el := time.Since(start).Seconds()
				var spd int64
				if el > 0 {
					spd = int64(float64(written) / el)
				}
				rep.UpdateProgress(written, spd, 1, 0, nil, "1 stream (non-range)")
			}
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			return rErr
		}
	}
	return out.Sync()
}
