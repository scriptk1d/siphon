// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package metalink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const progressBuckets = 64

// Entry represents a parsed Metalink file entry with prioritized mirrors and optional SHA-256.
type Entry struct {
	Name   string
	Size   int64
	SHA256 string
	URLs   []string
}

type rankedURL struct {
	url      string
	priority int
}

// Driver implements Pure-Go Metalink v4 (RFC 5854) and v3 downloads with mirror failover and SHA-256 verification.
type Driver struct {
	Vault  *authvault.Vault
	Client *http.Client
}

// NewDriver constructs a Metalink transport driver.
func NewDriver(vault *authvault.Vault) *Driver {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = authvault.TransportProxy(vault)
	return &Driver{
		Vault:  vault,
		Client: &http.Client{Transport: tr},
	}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolMetalink }

// Supports matches .meta4 and .metalink manifest URIs.
func (d *Driver) Supports(uri string) bool {
	low := strings.ToLower(strings.TrimSpace(uri))
	if q := strings.IndexByte(low, '?'); q >= 0 {
		low = low[:q]
	}
	return strings.HasSuffix(low, ".meta4") || strings.HasSuffix(low, ".metalink")
}

// ParseXML parses both RFC 5854 Metalink v4 and legacy Metalink v3 XML documents.
func ParseXML(raw []byte) (Entry, error) {
	if e, ok := parseMeta4(raw); ok {
		return e, nil
	}
	if e, ok := parseMeta3(raw); ok {
		return e, nil
	}
	return Entry{}, errors.New("metalink: no downloadable file entries found")
}

type meta4Doc struct {
	Files []struct {
		Name   string `xml:"name,attr"`
		Size   string `xml:"size"`
		Hashes []struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"hash"`
		URLs []struct {
			Priority string `xml:"priority,attr"`
			Value    string `xml:",chardata"`
		} `xml:"url"`
	} `xml:"file"`
}

func parseMeta4(raw []byte) (Entry, bool) {
	var doc meta4Doc
	if err := xml.Unmarshal(raw, &doc); err != nil || len(doc.Files) == 0 {
		return Entry{}, false
	}
	f := doc.Files[0]
	var e Entry
	e.Name = strings.TrimSpace(f.Name)
	if n, err := strconv.ParseInt(strings.TrimSpace(f.Size), 10, 64); err == nil && n >= 0 {
		e.Size = n
	}
	for _, h := range f.Hashes {
		if strings.EqualFold(strings.TrimSpace(h.Type), "sha-256") || strings.EqualFold(strings.TrimSpace(h.Type), "sha256") {
			e.SHA256 = strings.ToLower(strings.TrimSpace(h.Value))
		}
	}
	var ranked []rankedURL
	for _, u := range f.URLs {
		val := strings.TrimSpace(u.Value)
		if !isHTTPURL(val) {
			continue
		}
		pri := 999999
		if p, err := strconv.Atoi(strings.TrimSpace(u.Priority)); err == nil && p > 0 {
			pri = p
		}
		ranked = append(ranked, rankedURL{url: val, priority: pri})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].priority < ranked[j].priority })
	for _, r := range ranked {
		e.URLs = append(e.URLs, r.url)
	}
	return e, len(e.URLs) > 0
}

type meta3Doc struct {
	Files []struct {
		File []struct {
			Name         string `xml:"name,attr"`
			Size         string `xml:"size"`
			Verification struct {
				Hashes []struct {
					Type  string `xml:"type,attr"`
					Value string `xml:",chardata"`
				} `xml:"hash"`
			} `xml:"verification"`
			Resources struct {
				URLs []struct {
					Preference string `xml:"preference,attr"`
					Value      string `xml:",chardata"`
				} `xml:"url"`
			} `xml:"resources"`
		} `xml:"file"`
	} `xml:"files"`
}

func parseMeta3(raw []byte) (Entry, bool) {
	var doc meta3Doc
	if err := xml.Unmarshal(raw, &doc); err != nil || len(doc.Files) == 0 || len(doc.Files[0].File) == 0 {
		return Entry{}, false
	}
	f := doc.Files[0].File[0]
	var e Entry
	e.Name = strings.TrimSpace(f.Name)
	if n, err := strconv.ParseInt(strings.TrimSpace(f.Size), 10, 64); err == nil && n >= 0 {
		e.Size = n
	}
	for _, h := range f.Verification.Hashes {
		if strings.EqualFold(strings.TrimSpace(h.Type), "sha256") || strings.EqualFold(strings.TrimSpace(h.Type), "sha-256") {
			e.SHA256 = strings.ToLower(strings.TrimSpace(h.Value))
		}
	}
	var ranked []rankedURL
	for _, u := range f.Resources.URLs {
		val := strings.TrimSpace(u.Value)
		if !isHTTPURL(val) {
			continue
		}
		pref := 0
		if p, err := strconv.Atoi(strings.TrimSpace(u.Preference)); err == nil {
			pref = p
		}
		ranked = append(ranked, rankedURL{url: val, priority: -pref})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].priority < ranked[j].priority })
	for _, r := range ranked {
		e.URLs = append(e.URLs, r.url)
	}
	return e, len(e.URLs) > 0
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	sc := strings.ToLower(u.Scheme)
	return (sc == "http" || sc == "https") && u.Hostname() != ""
}

// Execute fetches the Metalink manifest, parses its mirrors, downloads with failover, and verifies SHA-256.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	if rep != nil {
		rep.SetState(core.StateProbing, "Fetching Metalink manifest")
	}
	raw, err := d.fetchManifest(ctx, spec)
	if err != nil {
		return err
	}
	entry, err := ParseXML(raw)
	if err != nil {
		return err
	}

	fileName := spec.FileName
	if fileName == "" {
		fileName = core.SanitizeFileName(entry.Name, "download.bin")
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, fileName)
	partPath := destPath + ".siphon.part"

	var lastErr error
	for _, mirror := range entry.URLs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = d.downloadMirror(ctx, mirror, partPath, destPath, fileName, entry.Size, spec, rep)
		if err == nil {
			if entry.SHA256 != "" {
				if vErr := verifySHA256(partPath, entry.SHA256); vErr != nil {
					_ = os.Remove(partPath)
					lastErr = vErr
					continue
				}
			}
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
				rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, maxInt64(entry.Size, done), true)
				rep.UpdateProgress(done, 0, 0, 0, fullBuckets(), "Completed")
			}
			return nil
		}
		lastErr = err
	}
	return fmt.Errorf("metalink: all %d mirrors failed: %w", len(entry.URLs), lastErr)
}

func (d *Driver) fetchManifest(ctx context.Context, spec core.TaskSpec) ([]byte, error) {
	uri := strings.TrimSpace(spec.URI)
	if strings.HasPrefix(strings.ToLower(uri), "file://") {
		u, err := url.Parse(uri)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(u.Path)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	if d.Vault != nil {
		d.Vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
	}
	resp, err := d.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metalink: manifest HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
}

func (d *Driver) downloadMirror(ctx context.Context, mirror, partPath, destPath, fileName string, total int64, spec core.TaskSpec, rep core.ProgressReporter) error {
	var offset int64
	if st, err := os.Stat(partPath); err == nil && !st.IsDir() {
		offset = st.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirror, nil)
	if err != nil {
		return err
	}
	if d.Vault != nil {
		d.Vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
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
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, mirror)
	}
	resumable := resp.StatusCode == http.StatusPartialContent
	if !resumable {
		offset = 0
		if resp.ContentLength > 0 {
			total = resp.ContentLength
		}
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
		rep.SetState(core.StateActive, "Downloading via Metalink")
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
				rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, total), "Metalink transfer")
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

func verifySHA256(path, expected string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("metalink: sha256 mismatch got %s want %s", got, expected)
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
