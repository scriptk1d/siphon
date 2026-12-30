// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
	"github.com/scriptk1d/siphon/pkg/engine/stream"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

func TestDynamicWorkStealingBisectionAndAuthenticatedDownload(t *testing.T) {
	// Generate 2 MiB deterministic random payload and SHA-256 digest.
	payload := make([]byte, 2*1024*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	expectedHash := hex.EncodeToString(sum[:])

	var rangeHits atomic.Int32
	var reqCount atomic.Int32

	// Protected Range HTTP server where the first range request is artificially throttled
	// so faster workers MUST bisect and steal the remaining tail.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer top-secret-token" || r.Header.Get("Cookie") != "sid=browser_cleanroom_1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"v1-firmware"`)

		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(payload)) {
			end = int64(len(payload)) - 1
		}
		if end > start {
			idx := reqCount.Add(1)
			rangeHits.Add(1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
			w.WriteHeader(http.StatusPartialContent)
			// Slow down connection #1 slightly to guarantee dynamic work-stealing bisection triggers.
			chunk := 64 * 1024
			for off := start; off <= end; off += int64(chunk) {
				if idx == 1 {
					time.Sleep(8 * time.Millisecond)
				}
				hi := min(off+int64(chunk), end+1)
				if _, err := w.Write(payload[off:hi]); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
			}
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	tmp := t.TempDir()
	vault, err := authvault.NewVault(tmp)
	if err != nil {
		t.Fatal(err)
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:    "Test Token",
		HostGlob: "127.0.0.1",
		Scheme:   authvault.SchemeBearer,
		Secret:   "top-secret-token",
	})

	mgr, err := core.NewManager(filepath.Join(tmp, "store"), filepath.Join(tmp, "out"))
	if err != nil {
		t.Fatal(err)
	}
	btDrv := bittorrent.NewDriver(vault)
	mgr.RegisterDriver(segmented.NewDriver(vault, 64*1024))
	mgr.RegisterDriver(stream.NewDriver(vault))
	mgr.RegisterDriver(btDrv)
	mgr.RegisterDriver(crawler.NewDriver(vault))

	// Boot local IPC server & submit via Native Messaging bridge (verifying browser cookie handoff + IPC + work-stealing).
	sock := filepath.Join(tmp, "siphon.sock")
	ipcSrv, err := ipc.NewServer(sock, mgr, vault, btDrv)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = ipcSrv.Serve(ctx) }()

	var inBuf, outBuf bytes.Buffer
	_ = bridge.WriteNativeFrame(&inBuf, bridge.NativeBrowserMessage{
		Action:   "intercept",
		URL:      srv.URL + "/rk-zu15eg.bin",
		FileName: "rk-zu15eg.bin",
		Cookie:   "sid=browser_cleanroom_1",
		Referer:  srv.URL + "/portal",
		Headers:  map[string]string{"Expected-Check": "1"},
	})
	cl := ipc.NewClient(sock)
	if err := bridge.ServeNativeHostLoop(&inBuf, &outBuf, cl); err != nil {
		t.Fatalf("native host loop failed: %v", err)
	}

	var reply struct {
		OK   bool                    `json:"ok"`
		Task core.TaskStatusSnapshot `json:"task"`
	}
	if err := bridge.ReadNativeFrame(&outBuf, &reply); err != nil || !reply.OK {
		t.Fatalf("native host intercept failed: err=%v reply=%+v", err, reply)
	}

	// Wait for completion and verify SHA-256 + dynamic work-stealing count.
	deadline := time.Now().Add(10 * time.Second)
	var finalSnap core.TaskStatusSnapshot
	for time.Now().Before(deadline) {
		sn, ok := mgr.Get(reply.Task.Spec.ID)
		if ok && (sn.State == core.StateCompleted || sn.State == core.StateFailed) {
			finalSnap = sn
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if finalSnap.State != core.StateCompleted {
		t.Fatalf("expected completed transfer, got state=%s err=%s", finalSnap.State, finalSnap.ErrorMsg)
	}
	if rangeHits.Load() < 2 {
		t.Fatalf("expected concurrent work-stealing range requests, got %d", rangeHits.Load())
	}

	downloaded, err := os.ReadFile(filepath.Join(tmp, "out", "rk-zu15eg.bin"))
	if err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256(downloaded)
	if hex.EncodeToString(gotSum[:]) != expectedHash {
		t.Fatal("downloaded payload bytes do not match source SHA-256")
	}
}

func TestBitTorrentBencodeMagnetAndWebSeedVerification(t *testing.T) {
	data := bytes.Repeat([]byte("SIPHON-BT-V1V2-PIECE-PAYLOAD!"), 4096)
	pieceLen := int64(32768)
	var piecesBuf bytes.Buffer
	for off := int64(0); off < int64(len(data)); off += pieceLen {
		end := min(off+pieceLen, int64(len(data)))
		h := sha1.Sum(data[off:end])
		piecesBuf.Write(h[:])
	}

	seedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	defer seedSrv.Close()

	torrentDict := map[string]any{
		"announce": "https://tracker.example.org/announce",
		"url-list": seedSrv.URL + "/bundle.bin",
		"info": map[string]any{
			"name":         "bundle.bin",
			"length":       int64(len(data)),
			"piece length": pieceLen,
			"pieces":       piecesBuf.String(),
		},
	}
	rawTorrent, err := bittorrent.EncodeBencode(torrentDict)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	torPath := filepath.Join(tmp, "bundle.torrent")
	if err := os.WriteFile(torPath, rawTorrent, 0o644); err != nil {
		t.Fatal(err)
	}

	meta, err := bittorrent.InspectTorrentBytes(rawTorrent)
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.InfoHashV1) != 40 || len(meta.InfoHashV2) != 64 || meta.TotalBytes != int64(len(data)) {
		t.Fatalf("unexpected torrent metadata: %+v", meta)
	}

	mag, err := bittorrent.ParseMagnetURI("magnet:?xt=urn:btih:" + meta.InfoHashV1 + "&dn=bundle.bin&xl=1024")
	if err != nil || mag.InfoHashV1 != meta.InfoHashV1 {
		t.Fatalf("magnet parse failed: %v %+v", err, mag)
	}

	drv := bittorrent.NewDriver(nil)
	err = drv.Execute(context.Background(), core.TaskSpec{
		URI:     torPath,
		SaveDir: tmp,
	}, nil)
	if err != nil {
		t.Fatalf("bittorrent WebSeed piece-verified download failed: %v", err)
	}
	outBytes, err := os.ReadFile(filepath.Join(tmp, "bundle.bin"))
	if err != nil || !bytes.Equal(outBytes, data) {
		t.Fatal("bittorrent output mismatch")
	}
}

func TestSiteMirrorOfflineLinkRewritingAndBundle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/index.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><link rel="stylesheet" href="/static/site.css"></head><body><a href="/docs/guide.html">Guide</a></body></html>`))
		case "/static/site.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(`body { background: url('/static/grid.svg'); }`))
		case "/static/grid.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"></svg>`))
		case "/docs/guide.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a href="/index.html">Back</a></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	drv := crawler.NewDriver(nil)
	err := drv.Execute(context.Background(), core.TaskSpec{
		URI:            srv.URL + "/",
		Protocol:       core.ProtocolSiteMirror,
		SaveDir:        tmp,
		MaxDepth:       2,
		MaxConnections: 4,
		BundleArchive:  true,
	}, nil)
	if err != nil {
		t.Fatalf("site mirror failed: %v", err)
	}

	entries, _ := os.ReadDir(tmp)
	var mirrorDir, zipFile string
	for _, e := range entries {
		if e.IsDir() {
			mirrorDir = filepath.Join(tmp, e.Name())
		} else if strings.HasSuffix(e.Name(), ".zip") {
			zipFile = filepath.Join(tmp, e.Name())
		}
	}
	if mirrorDir == "" || zipFile == "" {
		t.Fatalf("expected mirrored directory and offline .zip bundle in %s", tmp)
	}
	guideHTML, err := os.ReadFile(filepath.Join(mirrorDir, "docs", "guide.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guideHTML), `href="../index.html"`) {
		t.Fatalf("expected relative offline link rewrite in docs/guide.html, got: %s", string(guideHTML))
	}
}

func TestHLSEncryptedStreamMuxer(t *testing.T) {
	key := []byte("0123456789abcdef")
	encryptSeg := func(plain []byte, seq uint64) []byte {
		pad := aes.BlockSize - (len(plain) % aes.BlockSize)
		padded := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
		var iv [16]byte
		binary.BigEndian.PutUint64(iv[8:], seq)
		blk, _ := aes.NewCipher(key)
		out := make([]byte, len(padded))
		cipher.NewCBCEncrypter(blk, iv[:]).CryptBlocks(out, padded)
		return out
	}

	seg0 := []byte("TS_SEGMENT_ZERO_PAYLOAD_")
	seg1 := []byte("TS_SEGMENT_ONE_PAYLOAD__")

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2500000\n%s/media.m3u8\n", srvURL)
		case "/media.m3u8":
			_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n#EXT-X-KEY:METHOD=AES-128,URI=\"%s/enc.key\"\n#EXTINF:4.0,\nseg0.ts\n#EXTINF:4.0,\nseg1.ts\n#EXT-X-ENDLIST\n", srvURL)
		case "/enc.key":
			_, _ = w.Write(key)
		case "/seg0.ts":
			_, _ = w.Write(encryptSeg(seg0, 10))
		case "/seg1.ts":
			_, _ = w.Write(encryptSeg(seg1, 11))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	tmp := t.TempDir()
	drv := stream.NewDriver(nil)
	err := drv.Execute(context.Background(), core.TaskSpec{
		URI:      srv.URL + "/master.m3u8",
		SaveDir:  tmp,
		FileName: "video.ts",
	}, nil)
	if err != nil {
		t.Fatalf("HLS AES-128 stream download failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(tmp, "video.ts"))
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), seg0...), seg1...)
	if !bytes.Equal(got, want) {
		t.Fatalf("decrypted muxed stream mismatch: got %q, want %q", string(got), string(want))
	}
}
