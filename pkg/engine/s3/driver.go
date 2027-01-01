// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package s3

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultRegion   = "us-east-1"
	emptyBodySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	progressBuckets = 64
)

// Driver implements Pure-Go S3 / S3-compatible object downloads (s3://bucket/key)
// using standard-library AWS Signature Version 4 (AWS4-HMAC-SHA256).
type Driver struct {
	Vault    *authvault.Vault
	Client   *http.Client
	Endpoint string // Optional default endpoint override for MinIO/R2/testing
	Region   string // Optional default region (defaults to us-east-1)
	Now      func() time.Time
}

// NewDriver constructs an S3 transport driver wired to the optional AuthVault.
func NewDriver(vault *authvault.Vault) *Driver {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = authvault.TransportProxy(vault)
	return &Driver{
		Vault:  vault,
		Client: &http.Client{Transport: tr},
	}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolS3 }

// Supports matches s3:// URIs.
func (d *Driver) Supports(uri string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(uri)), "s3://")
}

func (d *Driver) resolveObjectURL(raw string) (*url.URL, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, "", fmt.Errorf("s3: invalid URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "s3") {
		return nil, "", fmt.Errorf("s3: unsupported scheme %q", u.Scheme)
	}
	bucket := u.Hostname()
	key := strings.TrimPrefix(u.Path, "/")
	if bucket == "" || key == "" {
		return nil, "", errors.New("s3: expected s3://bucket/key")
	}
	region := u.Query().Get("region")
	if region == "" {
		region = d.Region
	}
	if region == "" {
		region = defaultRegion
	}
	endpoint := strings.TrimSpace(u.Query().Get("endpoint"))
	if endpoint == "" {
		endpoint = strings.TrimSpace(d.Endpoint)
	}
	if endpoint != "" {
		ep, pErr := url.Parse(endpoint)
		if pErr != nil || ep.Hostname() == "" {
			return nil, "", fmt.Errorf("s3: invalid endpoint %q", endpoint)
		}
		ep.Path = strings.TrimRight(ep.Path, "/") + "/" + bucket + "/" + key
		return ep, region, nil
	}
	target := &url.URL{
		Scheme: "https",
		Host:   fmt.Sprintf("%s.s3.%s.amazonaws.com", bucket, region),
		Path:   "/" + key,
	}
	return target, region, nil
}

// SignRequestV4 signs an outgoing S3 HTTP request with AWS Signature Version 4.
func SignRequestV4(req *http.Request, accessKey, secretKey, region string, now time.Time) {
	ts := now.UTC()
	amzDate := ts.Format("20060102T150405Z")
	dateStamp := ts.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", emptyBodySHA256)
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}

	hdrMap := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": emptyBodySHA256,
		"x-amz-date":           amzDate,
	}
	keys := make([]string, 0, len(hdrMap))
	for k := range hdrMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var canonHdrs strings.Builder
	for _, k := range keys {
		canonHdrs.WriteString(k)
		canonHdrs.WriteByte(':')
		canonHdrs.WriteString(hdrMap[k])
		canonHdrs.WriteByte('\n')
	}
	signedHdrs := strings.Join(keys, ";")
	canonReq := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonHdrs.String(),
		signedHdrs,
		emptyBodySHA256,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	strToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonReq)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, strToSign))

	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHdrs, sig)
	req.Header.Set("Authorization", auth)
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// Execute downloads the S3 object with optional SigV4 auth, Range resume, rate limiting, and progress.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	target, region, err := d.resolveObjectURL(spec.URI)
	if err != nil {
		return err
	}
	fileName := spec.FileName
	if fileName == "" {
		fileName = core.SanitizeFileName(filepath.Base(target.Path), "object.bin")
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, fileName)
	partPath := destPath + ".siphon.part"

	var offset int64
	if st, sErr := os.Stat(partPath); sErr == nil && !st.IsDir() {
		offset = st.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	if d.Vault != nil {
		if ak, sk, ok := d.Vault.LookupBasicForHost(target.Hostname(), target.Path, spec.AuthProfileID); ok && ak != "" {
			nowFn := d.Now
			if nowFn == nil {
				nowFn = time.Now
			}
			SignRequestV4(req, ak, sk, region, nowFn())
		}
	}

	if rep != nil {
		rep.SetState(core.StateProbing, fmt.Sprintf("Fetching %s", fileName))
	}
	resp, err := d.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		msg := fmt.Sprintf("s3: HTTP %d", resp.StatusCode)
		if rep != nil {
			rep.MarkAuthExpired(msg)
		}
		return errors.New(msg)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("s3: unexpected HTTP %d", resp.StatusCode)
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
	defer func() {
		if out != nil {
			_ = out.Close()
		}
	}()

	if rep != nil {
		rep.SetResolvedTarget(fileName, destPath, maxInt64(total, 0), true)
		rep.SetState(core.StateActive, "Downloading from S3")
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
				rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, total), "S3 transfer")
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
		rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, maxInt64(total, done), true)
		rep.UpdateProgress(done, 0, 0, 0, fullBuckets(), "Completed")
	}
	return nil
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
