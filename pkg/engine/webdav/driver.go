// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package webdav

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	requestTimeout  = 30 * time.Second
	progressBuckets = 64
)

// Driver implements Pure-Go WebDAV downloads (dav://, davs://, webdav://, webdavs://)
// with PROPFIND size discovery, Range resume, AuthVault decoration, and global proxy support.
type Driver struct {
	Vault  *authvault.Vault
	Client *http.Client
}

// NewDriver constructs a WebDAV transport driver wired to the optional AuthVault.
func NewDriver(vault *authvault.Vault) *Driver {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = authvault.TransportProxy(vault)
	return &Driver{
		Vault: vault,
		Client: &http.Client{
			Transport: tr,
		},
	}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolWebDAV }

// Supports matches dav://, davs://, webdav://, and webdavs:// URIs.
func (d *Driver) Supports(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(u, "dav://") ||
		strings.HasPrefix(u, "davs://") ||
		strings.HasPrefix(u, "webdav://") ||
		strings.HasPrefix(u, "webdavs://")
}

func normalizeHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "dav", "webdav":
		u.Scheme = "http"
	case "davs", "webdavs":
		u.Scheme = "https"
	default:
		return nil, fmt.Errorf("webdav: unsupported scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("webdav: missing host")
	}
	return u, nil
}

// Execute fetches a WebDAV resource using PROPFIND metadata probe and Range-resumable GET.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	target, err := normalizeHTTPURL(spec.URI)
	if err != nil {
		return err
	}
	fileName := spec.FileName
	if fileName == "" {
		fileName = core.SanitizeFileName(filepath.Base(target.Path), "download.bin")
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, fileName)
	partPath := destPath + ".siphon.part"

	var resumeOffset int64
	if st, sErr := os.Stat(partPath); sErr == nil && !st.IsDir() {
		resumeOffset = st.Size()
	}

	if rep != nil {
		rep.SetState(core.StateProbing, fmt.Sprintf("Probing %s", target.Hostname()))
	}

	totalBytes, authErr := d.propfindSize(ctx, target, spec)
	if authErr != nil {
		if rep != nil {
			rep.MarkAuthExpired(authErr.Error())
		}
		return authErr
	}

	if resumeOffset > 0 && totalBytes > 0 && resumeOffset >= totalBytes {
		if resumeOffset == totalBytes {
			if err := os.Rename(partPath, destPath); err != nil {
				return err
			}
			if rep != nil {
				rep.SetResolvedTarget(fileName, destPath, totalBytes, true)
				rep.UpdateProgress(totalBytes, 0, 0, 0, fullBuckets(), "Completed")
			}
			return nil
		}
		resumeOffset = 0
		_ = os.Remove(partPath)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	d.decorate(req, spec)
	if resumeOffset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", resumeOffset))
	}

	resp, err := d.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		msg := fmt.Sprintf("webdav: HTTP %d", resp.StatusCode)
		if rep != nil {
			rep.MarkAuthExpired(msg)
		}
		return errors.New(msg)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("webdav: unexpected HTTP %d", resp.StatusCode)
	}

	resumable := resp.StatusCode == http.StatusPartialContent
	if !resumable {
		resumeOffset = 0
		if resp.ContentLength > 0 {
			totalBytes = resp.ContentLength
		}
	} else if totalBytes <= 0 && resp.ContentLength > 0 {
		totalBytes = resumeOffset + resp.ContentLength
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
	defer func() {
		if out != nil {
			_ = out.Close()
		}
	}()

	if rep != nil {
		rep.SetResolvedTarget(fileName, destPath, maxInt64(totalBytes, 0), resumable || resp.Header.Get("Accept-Ranges") == "bytes")
		rep.SetState(core.StateActive, "Downloading via WebDAV")
	}

	buf := make([]byte, 64*1024)
	done := resumeOffset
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
					speed = int64(float64(done-resumeOffset) / elapsed)
				}
				rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, totalBytes), "WebDAV transfer")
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

	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	out = nil

	finalDest := destPath
	if _, sErr := os.Stat(finalDest); sErr == nil {
		finalDest = core.UniqueDestPath(destPath, nil)
	}
	if err := os.Rename(partPath, finalDest); err != nil {
		return err
	}
	if rep != nil {
		finalTotal := maxInt64(totalBytes, done)
		rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, finalTotal, true)
		rep.UpdateProgress(done, 0, 0, 0, fullBuckets(), "Completed")
	}
	return nil
}

type propfindMultiStatus struct {
	Responses []struct {
		PropStat []struct {
			Prop struct {
				ContentLength string `xml:"getcontentlength"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

func (d *Driver) propfindSize(ctx context.Context, target *url.URL, spec core.TaskSpec) (int64, error) {
	pCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	body := `<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:getcontentlength/></D:prop></D:propfind>`
	req, err := http.NewRequestWithContext(pCtx, "PROPFIND", target.String(), strings.NewReader(body))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Depth", "0")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	d.decorate(req, spec)

	resp, err := d.httpClient().Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return 0, errors.New("webdav: HTTP 401 unauthorized")
	}
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return 0, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return 0, nil
	}
	var ms propfindMultiStatus
	if err := xml.Unmarshal(raw, &ms); err != nil {
		return 0, nil
	}
	for _, r := range ms.Responses {
		for _, ps := range r.PropStat {
			if n, pErr := strconv.ParseInt(strings.TrimSpace(ps.Prop.ContentLength), 10, 64); pErr == nil && n >= 0 {
				return n, nil
			}
		}
	}
	return 0, nil
}

func (d *Driver) decorate(req *http.Request, spec core.TaskSpec) {
	if req.URL.User != nil {
		if u := req.URL.User.Username(); u != "" {
			p, _ := req.URL.User.Password()
			req.SetBasicAuth(u, p)
		}
	}
	if d.Vault != nil {
		d.Vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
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
