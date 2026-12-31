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

const (
	defaultMinStealBytes = 128 * 1024
	streamChunkBufBytes  = 128 * 1024
	maxSegmentRetries    = 4
)

var ioBufferPool = sync.Pool{
	New: func() any {
		b := make([]byte, streamChunkBufBytes)
		return &b
	},
}

type checkpointMeta struct {
	URI          string           `json:"uri"`
	TotalBytes   int64            `json:"total_bytes"`
	ETag         string           `json:"etag,omitempty"`
	LastModified string           `json:"last_modified,omitempty"`
	Spans        []core.RangeSpan `json:"spans"`
}

// Driver implements dynamic work-stealing segmented HTTP/HTTPS transfers with pooled buffers,
// automatic transient fault retry, ETag consistency checks, and atomic checkpoint resume.
type Driver struct {
	client        *http.Client
	vault         *authvault.Vault
	minStealBytes int64
	activeMu      sync.Mutex
	activePaths   map[string]struct{}
}

// NewDriver constructs a segmented HTTP transport driver bound to vault.
func NewDriver(vault *authvault.Vault, minStealBytes int64) *Driver {
	if minStealBytes <= 0 {
		minStealBytes = defaultMinStealBytes
	}
	tr := &http.Transport{
		Proxy:                 authvault.TransportProxy(vault),
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ReadBufferSize:        32 * 1024,
		WriteBufferSize:       8 * 1024,
		DisableCompression:    true, // Preserve exact byte offsets and eliminate transparent gzip CPU overhead
		ForceAttemptHTTP2:     true,
	}
	return &Driver{
		client:        &http.Client{Transport: tr},
		vault:         vault,
		minStealBytes: minStealBytes,
		activePaths:   make(map[string]struct{}),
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
	primaryURI   string
	fileName     string
	totalBytes   int64
	acceptRanges bool
	etag         string
	lastModified string
}

func parseContentRangeTotal(hdr string) int64 {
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
		return core.SanitizeFileName(spec.FileName, "download.bin")
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := params["filename"]; fn != "" {
				return core.SanitizeFileName(fn, "download.bin")
			}
		}
	}
	if resp.Request != nil && resp.Request.URL != nil {
		base := filepath.Base(resp.Request.URL.Path)
		if base != "" && base != "." && base != "/" {
			return core.SanitizeFileName(base, "download.bin")
		}
	}
	if u, err := url.Parse(spec.URI); err == nil {
		base := filepath.Base(u.Path)
		if base != "" && base != "." && base != "/" {
			return core.SanitizeFileName(base, "download.bin")
		}
	}
	return "download.bin"
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusRequestTimeout ||
		code == http.StatusInternalServerError ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func formatRangeHeader(start, endInclusive int64) string {
	var buf [48]byte
	b := append(buf[:0], "bytes="...)
	b = strconv.AppendInt(b, start, 10)
	b = append(b, '-')
	b = strconv.AppendInt(b, endInclusive, 10)
	return string(b)
}

func sleepBackoff(ctx context.Context, attempt int) error {
	delay := time.Duration(25*(1<<min(attempt, 5))) * time.Millisecond
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d *Driver) probe(ctx context.Context, pool *mirrorPool, spec core.TaskSpec, rep core.ProgressReporter) (probeInfo, error) {
	candidates := pool.allURIs()
	var lastErr error
	for _, targetURI := range candidates {
		info, err := d.probeOneEndpoint(ctx, targetURI, spec, rep)
		if err == nil {
			info.primaryURI = targetURI
			return info, nil
		}
		lastErr = err
		pool.markFailure(targetURI, false)
		if ctx.Err() != nil {
			return probeInfo{}, ctx.Err()
		}
	}
	return probeInfo{}, lastErr
}

func (d *Driver) probeOneEndpoint(ctx context.Context, targetURI string, spec core.TaskSpec, rep core.ProgressReporter) (probeInfo, error) {
	var lastErr error
	for attempt := 0; attempt <= maxSegmentRetries; attempt++ {
		if attempt > 0 {
			if err := sleepBackoff(ctx, attempt-1); err != nil {
				return probeInfo{}, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURI, nil)
		if err != nil {
			return probeInfo{}, err
		}
		if d.vault != nil {
			d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
		}
		req.Header.Set("Range", "bytes=0-0")

		resp, err := d.client.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return probeInfo{}, ctx.Err()
			}
			continue
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			_ = resp.Body.Close()
			if rep != nil {
				rep.MarkAuthExpired(fmt.Sprintf("HTTP %d authentication required or session expired", resp.StatusCode))
			}
			return probeInfo{}, fmt.Errorf("segmented: HTTP %d authentication rejected", resp.StatusCode)
		}
		if isRetryableStatus(resp.StatusCode) {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("segmented: transient HTTP %d during probe", resp.StatusCode)
			continue
		}
		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
			_ = resp.Body.Close()
			return probeInfo{}, fmt.Errorf("segmented: probe failed with HTTP %d", resp.StatusCode)
		}

		info := probeInfo{
			fileName:     resolveDownloadName(spec, resp),
			etag:         strings.TrimSpace(resp.Header.Get("ETag")),
			lastModified: strings.TrimSpace(resp.Header.Get("Last-Modified")),
		}
		if resp.StatusCode == http.StatusPartialContent {
			info.acceptRanges = true
			info.totalBytes = parseContentRangeTotal(resp.Header.Get("Content-Range"))
		} else if resp.StatusCode == http.StatusOK {
			info.acceptRanges = strings.EqualFold(resp.Header.Get("Accept-Ranges"), "bytes")
			info.totalBytes = resp.ContentLength
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return info, nil
	}
	return probeInfo{}, lastErr
}

func checkpointMatchesRemote(cm checkpointMeta, info probeInfo) bool {
	if cm.TotalBytes != info.totalBytes || len(cm.Spans) == 0 {
		return false
	}
	if cm.ETag != "" && info.etag != "" && !strings.HasPrefix(cm.ETag, "W/") && !strings.HasPrefix(info.etag, "W/") {
		if cm.ETag != info.etag {
			return false
		}
	}
	if cm.ETag == "" && cm.LastModified != "" && info.lastModified != "" && cm.LastModified != info.lastModified {
		return false
	}
	return true
}

func (d *Driver) claimDestPath(basePath string, allowExisting func(candidate string) bool) string {
	d.activeMu.Lock()
	defer d.activeMu.Unlock()
	if d.activePaths == nil {
		d.activePaths = make(map[string]struct{})
	}
	canUse := func(cand string) bool {
		if _, busy := d.activePaths[cand]; busy {
			return false
		}
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return true
		}
		return allowExisting != nil && allowExisting(cand)
	}
	if canUse(basePath) {
		d.activePaths[basePath] = struct{}{}
		return basePath
	}
	ext := filepath.Ext(basePath)
	stem := strings.TrimSuffix(basePath, ext)
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if canUse(cand) {
			d.activePaths[cand] = struct{}{}
			return cand
		}
	}
	d.activePaths[basePath] = struct{}{}
	return basePath
}

func (d *Driver) releaseDestPath(path string) {
	d.activeMu.Lock()
	delete(d.activePaths, path)
	d.activeMu.Unlock()
}

// Execute runs dynamic work-stealing segmented HTTP download or single-stream fallback.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	pool := newMirrorPool(spec.URI, spec.Mirrors)
	info, err := d.probe(ctx, pool, spec, rep)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath, err := core.SafeJoinUnder(spec.SaveDir, info.fileName)
	if err != nil {
		return err
	}
	destPath = d.claimDestPath(destPath, func(cand string) bool {
		_, mErr := os.Stat(cand + ".siphon.meta")
		return mErr == nil
	})
	defer d.releaseDestPath(destPath)
	resolvedName := filepath.Base(destPath)
	metaPath := destPath + ".siphon.meta"

	if rep != nil {
		rep.SetResolvedTarget(resolvedName, destPath, info.totalBytes, info.acceptRanges && info.totalBytes > 0)
	}

	if !info.acceptRanges || info.totalBytes <= 0 || spec.MaxConnections <= 1 {
		streamSpec := spec
		if info.primaryURI != "" {
			streamSpec.URI = info.primaryURI
		}
		return d.downloadSingleStream(ctx, streamSpec, destPath, info.totalBytes, rep)
	}

	// Load or initialize sparse file & checkpoint spans (invalidating stale data if remote ETag changed).
	var savedSpans []core.RangeSpan
	if rawMeta, mErr := os.ReadFile(metaPath); mErr == nil {
		var cm checkpointMeta
		if json.Unmarshal(rawMeta, &cm) == nil && checkpointMatchesRemote(cm, info) {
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

	maxWorkers := min(max(spec.MaxConnections, 1), 32)

	var (
		activeWorkers atomic.Int32
		stealCount    atomic.Int32
		bytesDelta    atomic.Int64
		firstErrMu    sync.Mutex
		firstErr      error
	)

	saveCheckpoint := func() {
		cm := checkpointMeta{
			URI:          spec.URI,
			TotalBytes:   info.totalBytes,
			ETag:         info.etag,
			LastModified: info.lastModified,
			Spans:        planner.Snapshot(),
		}
		if raw, jErr := json.Marshal(cm); jErr == nil {
			_ = core.WriteFileAtomic(metaPath, raw, 0o600)
		}
	}

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()

	var tickerDone chan struct{}
	if rep != nil {
		tickerDone = make(chan struct{})
		go func() {
			defer close(tickerDone)
			tk := time.NewTicker(110 * time.Millisecond)
			defer tk.Stop()
			lastTime := time.Now()
			var smoothSpeed int64
			ticks := 0
			bucketScratch := make([]core.BucketState, 64)
			for {
				select {
				case <-workerCtx.Done():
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
					if ticks%6 == 0 {
						saveCheckpoint()
					}
					steals := int(stealCount.Load())
					workers := int(activeWorkers.Load())
					planner.RenderBucketsInto(bucketScratch)
					detail := fmt.Sprintf("%d active connections · %d dynamic splits", workers, steals)
					if pool.len() > 1 {
						detail = fmt.Sprintf("%d mirrors · %s", pool.len(), detail)
					}
					rep.UpdateProgress(planner.CompletedBytes(), smoothSpeed, workers, steals, bucketScratch, detail)
				}
			}
		}()
	}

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
				wErr := d.transferSpanWithRetry(workerCtx, pool, spec, info, outFile, planner, span, &bytesDelta, rep)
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
	if tickerDone != nil {
		<-tickerDone
	}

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

func (d *Driver) transferSpanWithRetry(
	ctx context.Context,
	pool *mirrorPool,
	spec core.TaskSpec,
	info probeInfo,
	outFile *os.File,
	planner *core.SegmentPlanner,
	span core.RangeSpan,
	bytesDelta *atomic.Int64,
	rep core.ProgressReporter,
) error {
	offset := span.Current
	var lastErr error

	maxAttempts := maxSegmentRetries + pool.len()
	for attempt := 0; attempt <= maxAttempts; attempt++ {
		if offset >= span.End {
			return nil
		}
		if attempt > 0 {
			if err := sleepBackoff(ctx, min(attempt-1, 4)); err != nil {
				return err
			}
		}
		targetURI := pool.pick()
		nextOff, done, retryable, err := d.streamRangeAttempt(ctx, targetURI, pool.len() > 1, spec, info, outFile, planner, span.ID, offset, span.End, bytesDelta, rep)
		if err == nil || done {
			pool.markSuccess(targetURI)
		} else {
			pool.markFailure(targetURI, !retryable)
			if pool.len() > 1 && targetURI != info.primaryURI {
				retryable = true
			}
		}
		offset = nextOff
		if done || err == nil {
			return nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			return err
		}
	}
	return lastErr
}

func (d *Driver) streamRangeAttempt(
	ctx context.Context,
	targetURI string,
	multiMirror bool,
	spec core.TaskSpec,
	info probeInfo,
	outFile *os.File,
	planner *core.SegmentPlanner,
	spanID int,
	startOffset int64,
	initialEnd int64,
	bytesDelta *atomic.Int64,
	rep core.ProgressReporter,
) (newOffset int64, done bool, retryable bool, err error) {
	offset := startOffset
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURI, nil)
	if err != nil {
		return offset, false, false, err
	}
	if d.vault != nil {
		d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
	req.Header.Set("Range", formatRangeHeader(offset, initialEnd-1))
	if !multiMirror && info.etag != "" && !strings.HasPrefix(info.etag, "W/") {
		req.Header.Set("If-Range", info.etag)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return offset, false, ctx.Err() == nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if rep != nil {
			rep.MarkAuthExpired(fmt.Sprintf("HTTP %d session expired during segment fetch", resp.StatusCode))
		}
		return offset, false, false, fmt.Errorf("segmented: HTTP %d unauthorized", resp.StatusCode)
	}
	if isRetryableStatus(resp.StatusCode) {
		return offset, false, true, fmt.Errorf("segmented: transient HTTP %d on range", resp.StatusCode)
	}
	// If server returned 200 OK instead of 206 PartialContent on a non-zero offset (e.g. If-Range mismatch because remote file mutated!),
	// fail closed rather than splicing byte 0 onto offset!
	if resp.StatusCode == http.StatusOK {
		if offset > 0 {
			return offset, false, false, errors.New("segmented: remote resource changed mid-transfer (If-Range mismatch)")
		}
		respETag := strings.TrimSpace(resp.Header.Get("ETag"))
		if info.etag != "" && respETag != "" && !strings.HasPrefix(info.etag, "W/") && !strings.HasPrefix(respETag, "W/") && respETag != info.etag {
			return offset, false, false, errors.New("segmented: remote ETag changed before stream start")
		}
	}
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return offset, false, false, fmt.Errorf("segmented: unexpected status %d on range [%d,%d)", resp.StatusCode, offset, initialEnd)
	}
	if multiMirror && resp.StatusCode == http.StatusPartialContent {
		if crTotal := parseContentRangeTotal(resp.Header.Get("Content-Range")); crTotal > 0 && crTotal != info.totalBytes {
			return offset, false, false, fmt.Errorf("segmented: mirror size mismatch (%d != %d)", crTotal, info.totalBytes)
		}
	}

	bufPtr := ioBufferPool.Get().(*[]byte)
	defer ioBufferPool.Put(bufPtr)
	buf := *bufPtr

	var limiter *core.RateLimiter
	if rep != nil {
		limiter = rep.Limiter()
	}

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if limiter != nil {
				if lErr := limiter.WaitN(ctx, n); lErr != nil {
					return offset, false, false, lErr
				}
			}
			accepted, spanDone := planner.Advance(spanID, offset, int64(n))
			if accepted > 0 {
				if _, wErr := outFile.WriteAt(buf[:accepted], offset); wErr != nil {
					planner.Rollback(spanID, offset, accepted)
					return offset, false, false, wErr
				}
				offset += accepted
				if rep != nil {
					bytesDelta.Add(accepted)
				}
			}
			if spanDone {
				return offset, true, false, nil
			}
		}
		if errors.Is(rErr, io.EOF) {
			// Check whether the server closed prematurely before fulfilling the remaining non-stolen bytes!
			_, spanDone := planner.Advance(spanID, offset, 0)
			if spanDone {
				return offset, true, false, nil
			}
			return offset, false, true, io.ErrUnexpectedEOF
		}
		if rErr != nil {
			return offset, false, ctx.Err() == nil, rErr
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
	var lastErr error
	for attempt := 0; attempt <= maxSegmentRetries; attempt++ {
		if attempt > 0 {
			if err := sleepBackoff(ctx, attempt-1); err != nil {
				return err
			}
		}
		retryable, err := d.downloadSingleStreamOnce(ctx, spec, destPath, totalBytes, rep)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			return err
		}
	}
	return lastErr
}

func (d *Driver) downloadSingleStreamOnce(
	ctx context.Context,
	spec core.TaskSpec,
	destPath string,
	totalBytes int64,
	rep core.ProgressReporter,
) (retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URI, nil)
	if err != nil {
		return false, err
	}
	if d.vault != nil {
		d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return ctx.Err() == nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if rep != nil {
			rep.MarkAuthExpired(fmt.Sprintf("HTTP %d authentication required or session expired", resp.StatusCode))
		}
		return false, fmt.Errorf("segmented: single-stream HTTP %d unauthorized", resp.StatusCode)
	}
	if isRetryableStatus(resp.StatusCode) {
		return true, fmt.Errorf("segmented: transient single-stream HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return false, fmt.Errorf("segmented: single-stream HTTP %d", resp.StatusCode)
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return false, err
	}
	defer out.Close()

	bufPtr := ioBufferPool.Get().(*[]byte)
	defer ioBufferPool.Put(bufPtr)
	buf := *bufPtr

	var written int64
	start := time.Now()
	lastReport := start
	var limiter *core.RateLimiter
	if rep != nil {
		limiter = rep.Limiter()
	}

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if limiter != nil {
				if lErr := limiter.WaitN(ctx, n); lErr != nil {
					return false, lErr
				}
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return false, wErr
			}
			written += int64(n)
			if rep != nil && time.Since(lastReport) >= 100*time.Millisecond {
				lastReport = time.Now()
				el := max(0.001, time.Since(start).Seconds())
				rep.UpdateProgress(written, int64(float64(written)/el), 1, 0, nil, "1 connection (stream)")
			}
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			return ctx.Err() == nil, rErr
		}
	}
	if totalBytes > 0 && written < totalBytes {
		return true, fmt.Errorf("segmented: truncated stream (%d/%d bytes)", written, totalBytes)
	}
	if rep != nil {
		rep.UpdateProgress(written, 0, 0, 0, nil, "Completed")
	}
	return false, out.Sync()
}
