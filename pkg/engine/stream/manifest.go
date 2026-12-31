// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package stream

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const maxSegmentBytes = 64 * 1024 * 1024 // 64 MiB safety cap per HLS media segment

// SegmentItem represents a single media chunk inside an HLS playlist.
type SegmentItem struct {
	Seq     uint64
	URI     string
	KeyURI  string
	KeyIV   []byte
	InitMap string
}

// ParseM3U8 parses either a Master playlist (returning highest-bandwidth variant URL) or Media segments.
func ParseM3U8(baseURL string, body []byte) (variantURL string, segments []SegmentItem, err error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", nil, err
	}
	resolve := func(ref string) string {
		u, pErr := url.Parse(strings.TrimSpace(ref))
		if pErr != nil {
			return ref
		}
		return base.ResolveReference(u).String()
	}

	sc := bufio.NewScanner(bytes.NewReader(body))
	var (
		bestBW     int64 = -1
		pendingBW  int64 = -1
		expectVar  bool
		mediaSeq   uint64
		curKeyURI  string
		curKeyIV   []byte
		curInitMap string
	)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			pendingBW = parseAttrInt(line, "BANDWIDTH")
			expectVar = true
			continue
		}
		if expectVar && !strings.HasPrefix(line, "#") {
			if pendingBW >= bestBW {
				bestBW = pendingBW
				variantURL = resolve(line)
			}
			expectVar = false
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:") {
			val := strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:")
			if n, pErr := strconv.ParseUint(strings.TrimSpace(val), 10, 64); pErr == nil {
				mediaSeq = n
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MAP:") {
			if u := parseAttrQuoted(line, "URI"); u != "" {
				curInitMap = resolve(u)
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-KEY:") {
			method := parseAttrRaw(line, "METHOD")
			if strings.EqualFold(method, "NONE") {
				curKeyURI = ""
				curKeyIV = nil
			} else if strings.EqualFold(method, "AES-128") {
				curKeyURI = resolve(parseAttrQuoted(line, "URI"))
				ivHex := strings.TrimPrefix(strings.TrimPrefix(parseAttrRaw(line, "IV"), "0x"), "0X")
				if len(ivHex) == 32 {
					if rawIV, hErr := hex.DecodeString(ivHex); hErr == nil {
						curKeyIV = rawIV
					}
				}
			}
			continue
		}
		if !strings.HasPrefix(line, "#") {
			segments = append(segments, SegmentItem{
				Seq:     mediaSeq + uint64(len(segments)),
				URI:     resolve(line),
				KeyURI:  curKeyURI,
				KeyIV:   append([]byte(nil), curKeyIV...),
				InitMap: curInitMap,
			})
		}
	}
	return variantURL, segments, sc.Err()
}

func parseAttrInt(line, key string) int64 {
	raw := parseAttrRaw(line, key)
	n, _ := strconv.ParseInt(raw, 10, 64)
	return n
}

func parseAttrQuoted(line, key string) string {
	return strings.Trim(parseAttrRaw(line, key), `"`)
}

func parseAttrRaw(line, key string) string {
	idx := strings.Index(line, key+"=")
	if idx < 0 {
		return ""
	}
	rest := line[idx+len(key)+1:]
	if strings.HasPrefix(rest, `"`) {
		end := strings.IndexByte(rest[1:], '"')
		if end >= 0 {
			return rest[:end+2]
		}
	}
	if comma := strings.IndexByte(rest, ','); comma >= 0 {
		return rest[:comma]
	}
	return rest
}

func decryptAES128CBC(ciphertext, key, iv []byte, seq uint64) ([]byte, error) {
	if len(key) != 16 {
		return nil, fmt.Errorf("stream: invalid AES-128 key length %d", len(key))
	}
	if len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("stream: encrypted segment size not multiple of AES block")
	}
	var ivBuf [16]byte
	if len(iv) == 16 {
		copy(ivBuf[:], iv)
	} else {
		binary.BigEndian.PutUint64(ivBuf[8:], seq)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(blk, ivBuf[:]).CryptBlocks(plain, ciphertext)
	if len(plain) == 0 {
		return plain, nil
	}
	pad := int(plain[len(plain)-1])
	if pad <= 0 || pad > aes.BlockSize || pad > len(plain) {
		return plain, nil
	}
	for i := len(plain) - pad; i < len(plain); i++ {
		if int(plain[i]) != pad {
			return plain, nil
		}
	}
	return plain[:len(plain)-pad], nil
}

// Driver handles concurrent segment retrieval, AES-128 decryption, and container concatenation for HLS manifests.
type Driver struct {
	client *http.Client
	vault  *authvault.Vault
}

// NewDriver constructs a streaming manifest transport driver.
func NewDriver(vault *authvault.Vault) *Driver {
	return &Driver{
		client: &http.Client{Timeout: 45 * time.Second},
		vault:  vault,
	}
}

// Kind returns the canonical protocol identifier.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolStreamMux }

// Supports matches HLS (.m3u8) manifest URIs.
func (d *Driver) Supports(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	return strings.Contains(u, ".m3u8")
}

func (d *Driver) fetchBytesWithRetry(ctx context.Context, target string, spec core.TaskSpec) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(40*(1<<attempt)) * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if d.vault != nil {
			d.vault.DecorateRequest(req, spec.AuthProfileID, spec.EphemeralHdrs)
		}
		resp, err := d.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("stream: transient HTTP %d fetching %s", resp.StatusCode, target)
			continue
		}
		if resp.StatusCode >= 400 {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("stream: HTTP %d fetching %s", resp.StatusCode, target)
		}
		data, rErr := io.ReadAll(io.LimitReader(resp.Body, maxSegmentBytes))
		_ = resp.Body.Close()
		if rErr != nil {
			lastErr = rErr
			continue
		}
		return data, nil
	}
	return nil, lastErr
}

// Execute fetches the playlist, downloads segments concurrently, decrypts AES-128 chunks, and muxes atomically to disk.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	raw, err := d.fetchBytesWithRetry(ctx, spec.URI, spec)
	if err != nil {
		return err
	}
	variantURL, segments, err := ParseM3U8(spec.URI, raw)
	if err != nil {
		return err
	}
	if variantURL != "" && len(segments) == 0 {
		raw, err = d.fetchBytesWithRetry(ctx, variantURL, spec)
		if err != nil {
			return err
		}
		_, segments, err = ParseM3U8(variantURL, raw)
		if err != nil {
			return err
		}
	}
	if len(segments) == 0 {
		return errors.New("stream: playlist contains zero media segments")
	}

	outName := spec.FileName
	if outName == "" {
		outName = "stream.ts"
	} else if strings.HasSuffix(strings.ToLower(outName), ".m3u8") {
		outName = strings.TrimSuffix(outName, filepath.Ext(outName)) + ".ts"
	}
	outName = core.SanitizeFileName(outName, "stream.ts")
	destPath, err := core.SafeJoinUnder(spec.SaveDir, outName)
	if err != nil {
		return err
	}
	if rep != nil {
		rep.SetResolvedTarget(outName, destPath, int64(len(segments)), false)
	}

	chunks := make([][]byte, len(segments))
	keyCache := make(map[string][]byte)
	var keyMu sync.Mutex

	workers := min(max(spec.MaxConnections, 1), 16)
	sem := make(chan struct{}, workers)
	var (
		wg       sync.WaitGroup
		firstErr error
		errOnce  sync.Once
		doneSegs int
		progMu   sync.Mutex
		start    = time.Now()
		totalB   int64
	)

	buckets := make([]core.BucketState, 64)

	for idx, seg := range segments {
		i, sItem := idx, seg
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			data, fErr := d.fetchBytesWithRetry(ctx, sItem.URI, spec)
			if fErr != nil {
				errOnce.Do(func() { firstErr = fErr })
				return
			}
			if sItem.KeyURI != "" {
				keyMu.Lock()
				kBytes, ok := keyCache[sItem.KeyURI]
				keyMu.Unlock()
				if !ok {
					kBytes, fErr = d.fetchBytesWithRetry(ctx, sItem.KeyURI, spec)
					if fErr != nil {
						errOnce.Do(func() { firstErr = fErr })
						return
					}
					keyMu.Lock()
					keyCache[sItem.KeyURI] = kBytes
					keyMu.Unlock()
				}
				data, fErr = decryptAES128CBC(data, kBytes, sItem.KeyIV, sItem.Seq)
				if fErr != nil {
					errOnce.Do(func() { firstErr = fErr })
					return
				}
			}

			progMu.Lock()
			chunks[i] = data
			doneSegs++
			totalB += int64(len(data))
			bIdx := i * 64 / len(segments)
			if bIdx >= 0 && bIdx < 64 {
				buckets[bIdx] = core.BucketCompleted
			}
			if rep != nil {
				el := time.Since(start).Seconds()
				var spd int64
				if el > 0 {
					spd = int64(float64(totalB) / el)
				}
				rep.UpdateProgress(int64(doneSegs), spd, workers, 0, buckets, fmt.Sprintf("Media stream %d/%d segments", doneSegs, len(segments)))
			}
			progMu.Unlock()
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if firstErr != nil {
		return firstErr
	}

	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	tmpOut := destPath + ".siphon.part"
	out, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	if segments[0].InitMap != "" {
		if initBytes, iErr := d.fetchBytesWithRetry(ctx, segments[0].InitMap, spec); iErr == nil {
			if _, err := out.Write(initBytes); err != nil {
				_ = out.Close()
				_ = os.Remove(tmpOut)
				return err
			}
		}
	}
	for _, ch := range chunks {
		if _, err := out.Write(ch); err != nil {
			_ = out.Close()
			_ = os.Remove(tmpOut)
			return err
		}
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpOut)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpOut)
		return err
	}
	_ = os.Remove(destPath)
	return os.Rename(tmpOut, destPath)
}
