// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
)

func TestParseRealWorldMagnetURI(t *testing.T) {
	uri := "magnet:?xt=urn:btih:ed810311f1af78b9f9872da12076d2a413bd9ae5&dn=ida95&xl=5820581379" +
		"&tr=udp%3A%2F%2Ftracker.corpscorp.online%3A80%2Fannounce" +
		"&tr=udp%3A%2F%2Ftracker.torrent.eu.org%3A451%2Fannounce" +
		"&tr=https%3A%2F%2Ftracker.7471.top%3A443%2Fannounce" +
		"&tr=http%3A%2F%2Ftracker.mywaifu.best%3A6969%2Fannounce" +
		"&tr=udp%3A%2F%2Ftracker.nyaa.vc%3A6969%2Fannounce" +
		"&tr=http%3A%2F%2Ftracker.waaa.moe%3A6969%2Fannounce" +
		"&tr=udp%3A%2F%2Ftracker.opentrackr.org%3A1337%2Fannounce" +
		"&tr=udp%3A%2F%2Fopen.stealth.si%3A80%2Fannounce"

	meta, err := bittorrent.ParseMagnetURI(uri)
	if err != nil {
		t.Fatalf("ParseMagnetURI failed: %v", err)
	}
	if meta.InfoHashV1 != "ed810311f1af78b9f9872da12076d2a413bd9ae5" {
		t.Fatalf("unexpected InfoHashV1: %s", meta.InfoHashV1)
	}
	if meta.Name != "ida95" {
		t.Fatalf("unexpected Name: %s", meta.Name)
	}
	if meta.TotalBytes != 5820581379 {
		t.Fatalf("unexpected TotalBytes: %d", meta.TotalBytes)
	}
	if len(meta.Trackers) != 8 {
		t.Fatalf("expected 8 trackers, got %d: %v", len(meta.Trackers), meta.Trackers)
	}
	ih, err := bittorrent.DecodeInfoHashV1(meta.InfoHashV1)
	if err != nil || hex.EncodeToString(ih[:]) != meta.InfoHashV1 {
		t.Fatalf("DecodeInfoHashV1 failed: %v", err)
	}
}

func TestMagnetP2PSwarmEndToEnd(t *testing.T) {
	// 1. Build a multi-file payload (file1: 70 KiB, file2: 45 KiB; piece length: 32 KiB -> 4 pieces).
	file1 := make([]byte, 70*1024)
	file2 := make([]byte, 45*1024)
	_, _ = rand.Read(file1)
	_, _ = rand.Read(file2)
	fullPayload := append(append([]byte(nil), file1...), file2...)
	const pieceLen = 32 * 1024

	var piecesHashes bytes.Buffer
	numPieces := (len(fullPayload) + pieceLen - 1) / pieceLen
	for i := 0; i < numPieces; i++ {
		st := i * pieceLen
		en := min(st+pieceLen, len(fullPayload))
		h := sha1.Sum(fullPayload[st:en])
		piecesHashes.Write(h[:])
	}

	infoDict := map[string]any{
		"name":         "test-swarm-bundle",
		"piece length": int64(pieceLen),
		"pieces":       piecesHashes.String(),
		"files": []any{
			map[string]any{"length": int64(len(file1)), "path": []any{"alpha.bin"}},
			map[string]any{"length": int64(len(file2)), "path": []any{"sub", "beta.bin"}},
		},
	}
	infoRaw, err := bittorrent.EncodeBencode(infoDict)
	if err != nil {
		t.Fatal(err)
	}
	infoHash := sha1.Sum(infoRaw)
	infoHashHex := hex.EncodeToString(infoHash[:])

	// 2. Start a real local BEP-3 + BEP-10 + BEP-9 BitTorrent Seeder on 127.0.0.1.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	seederAddr := ln.Addr().(*net.TCPAddr)

	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go serveMockSeeder(c, infoHash, infoRaw, fullPayload, pieceLen, numPieces)
		}
	}()

	// 3. Start a real local BEP-15 UDP tracker returning our seeder's compact IPv4 address.
	udpPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udpPC.Close()
	udpAddr := udpPC.LocalAddr().(*net.UDPAddr)
	go serveMockUDPTracker(udpPC, seederAddr)

	// 4. Start a real local HTTP tracker returning our seeder's compact IPv4 address.
	compactPeer := make([]byte, 6)
	copy(compactPeer[0:4], seederAddr.IP.To4())
	binary.BigEndian.PutUint16(compactPeer[4:6], uint16(seederAddr.Port))
	httpTracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, _ := bittorrent.EncodeBencode(map[string]any{
			"interval": int64(60),
			"peers":    string(compactPeer),
		})
		_, _ = w.Write(resp)
	}))
	defer httpTracker.Close()

	// Verify both HTTP and UDP tracker announces directly first.
	peerID := bittorrent.GeneratePeerID()
	udpURL := fmt.Sprintf("udp://127.0.0.1:%d/announce", udpAddr.Port)
	udpPeers, err := bittorrent.AnnounceTracker(context.Background(), httpTracker.Client(), udpURL, infoHash, peerID, 6881, int64(len(fullPayload)))
	if err != nil || len(udpPeers) != 1 || udpPeers[0].Port != uint16(seederAddr.Port) {
		t.Fatalf("UDP tracker announce failed: peers=%v err=%v", udpPeers, err)
	}
	httpPeers, err := bittorrent.AnnounceTracker(context.Background(), httpTracker.Client(), httpTracker.URL+"/announce", infoHash, peerID, 6881, int64(len(fullPayload)))
	if err != nil || len(httpPeers) != 1 || httpPeers[0].Port != uint16(seederAddr.Port) {
		t.Fatalf("HTTP tracker announce failed: peers=%v err=%v", httpPeers, err)
	}

	// 5. Execute full Magnet URI download through core.Manager + bittorrent.Driver (NO WebSeeds!).
	tmp := t.TempDir()
	dlDir := filepath.Join(tmp, "downloads")
	vault, err := authvault.NewVault(tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := core.NewManager(filepath.Join(tmp, "store"), dlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	}()
	mgr.RegisterDriver(bittorrent.NewDriver(vault))

	magnetURI := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=test-swarm-bundle&tr=%s&tr=%s",
		infoHashHex,
		url.QueryEscape(udpURL),
		url.QueryEscape(httpTracker.URL+"/announce"),
	)
	snap, err := mgr.Submit(core.TaskSpec{URI: magnetURI, MaxConnections: 4})
	if err != nil {
		t.Fatalf("Submit magnet failed: %v", err)
	}

	completed := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := mgr.Get(snap.Spec.ID)
		if ok && cur.State == core.StateCompleted {
			completed = true
			break
		}
		if ok && cur.State == core.StateFailed {
			t.Fatalf("magnet download failed: %s", cur.ErrorMsg)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !completed {
		cur, _ := mgr.Get(snap.Spec.ID)
		t.Fatalf("timed out waiting for magnet download completion (state=%s detail=%s err=%s)", cur.State, cur.Detail, cur.ErrorMsg)
	}
	got1, err := os.ReadFile(filepath.Join(dlDir, "test-swarm-bundle", "alpha.bin"))
	if err != nil || !bytes.Equal(got1, file1) {
		t.Fatalf("alpha.bin mismatch or read error: err=%v len=%d want=%d", err, len(got1), len(file1))
	}
	got2, err := os.ReadFile(filepath.Join(dlDir, "test-swarm-bundle", "sub", "beta.bin"))
	if err != nil || !bytes.Equal(got2, file2) {
		t.Fatalf("sub/beta.bin mismatch or read error: err=%v len=%d want=%d", err, len(got2), len(file2))
	}
}

func serveMockUDPTracker(pc net.PacketConn, seeder *net.TCPAddr) {
	buf := make([]byte, 2048)
	const mockConnID uint64 = 0x1122334455667788
	for {
		n, raddr, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if n >= 16 && binary.BigEndian.Uint32(buf[8:12]) == 0 {
			txID := binary.BigEndian.Uint32(buf[12:16])
			var resp [16]byte
			binary.BigEndian.PutUint32(resp[0:4], 0)
			binary.BigEndian.PutUint32(resp[4:8], txID)
			binary.BigEndian.PutUint64(resp[8:16], mockConnID)
			_, _ = pc.WriteTo(resp[:], raddr)
		} else if n >= 98 && binary.BigEndian.Uint32(buf[8:12]) == 1 {
			txID := binary.BigEndian.Uint32(buf[12:16])
			var resp [26]byte
			binary.BigEndian.PutUint32(resp[0:4], 1)
			binary.BigEndian.PutUint32(resp[4:8], txID)
			binary.BigEndian.PutUint32(resp[8:12], 60) // interval
			binary.BigEndian.PutUint32(resp[12:16], 0) // leechers
			binary.BigEndian.PutUint32(resp[16:20], 1) // seeders
			copy(resp[20:24], seeder.IP.To4())
			binary.BigEndian.PutUint16(resp[24:26], uint16(seeder.Port))
			_, _ = pc.WriteTo(resp[:], raddr)
		}
	}
}

func serveMockSeeder(c net.Conn, infoHash [20]byte, infoRaw, fullPayload []byte, pieceLen, numPieces int) {
	defer c.Close()
	var hs [68]byte
	if _, err := io.ReadFull(c, hs[:]); err != nil {
		return
	}
	var respHS [68]byte
	respHS[0] = 19
	copy(respHS[1:20], "BitTorrent protocol")
	respHS[25] |= 0x10
	copy(respHS[28:48], infoHash[:])
	copy(respHS[48:68], "-SEEDER0000000000001")
	if _, err := c.Write(respHS[:]); err != nil {
		return
	}

	writeMsg := func(id byte, payload []byte) error {
		var hdr [5]byte
		binary.BigEndian.PutUint32(hdr[0:4], uint32(1+len(payload)))
		hdr[4] = id
		if _, err := c.Write(hdr[:]); err != nil {
			return err
		}
		if len(payload) > 0 {
			_, err := c.Write(payload)
			return err
		}
		return nil
	}

	// Send bitfield (all pieces set) + extended handshake with ut_metadata & metadata_size.
	bf := make([]byte, (numPieces+7)/8)
	for i := 0; i < numPieces; i++ {
		bf[i/8] |= 1 << uint(7-(i%8))
	}
	_ = writeMsg(5, bf)

	extBody, _ := bittorrent.EncodeBencode(map[string]any{
		"m":             map[string]any{"ut_metadata": 3},
		"metadata_size": len(infoRaw),
	})
	_ = writeMsg(20, append([]byte{0}, extBody...))

	peerMetaID := byte(1)
	var lenBuf [4]byte
	for {
		if _, err := io.ReadFull(c, lenBuf[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(lenBuf[:])
		if n == 0 {
			continue
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		msgID := buf[0]
		payload := buf[1:]
		switch msgID {
		case 2: // interested -> unchoke
			_ = writeMsg(1, nil)
		case 6: // request
			if len(payload) == 12 {
				pIdx := int(binary.BigEndian.Uint32(payload[0:4]))
				begin := int(binary.BigEndian.Uint32(payload[4:8]))
				reqLen := int(binary.BigEndian.Uint32(payload[8:12]))
				off := pIdx*pieceLen + begin
				if off >= 0 && off+reqLen <= len(fullPayload) {
					out := make([]byte, 8+reqLen)
					binary.BigEndian.PutUint32(out[0:4], uint32(pIdx))
					binary.BigEndian.PutUint32(out[4:8], uint32(begin))
					copy(out[8:], fullPayload[off:off+reqLen])
					_ = writeMsg(7, out)
				}
			}
		case 20: // extended
			if len(payload) < 2 {
				continue
			}
			extID := payload[0]
			if extID == 0 {
				if val, err := bittorrent.DecodeBencode(payload[1:]); err == nil {
					if root, ok := val.(map[string]any); ok {
						if m, ok := root["m"].(map[string]any); ok {
							if id, ok := m["ut_metadata"].(int64); ok && id > 0 {
								peerMetaID = byte(id)
							}
						}
					}
				}
			} else if extID == 3 {
				if val, err := bittorrent.DecodeBencode(payload[1:]); err == nil {
					if d, ok := val.(map[string]any); ok {
						pc, _ := d["piece"].(int64)
						st := int(pc) * 16384
						en := min(st+16384, len(infoRaw))
						if st >= 0 && st < len(infoRaw) {
							hdr, _ := bittorrent.EncodeBencode(map[string]any{
								"msg_type":   1,
								"piece":      pc,
								"total_size": len(infoRaw),
							})
							resp := make([]byte, 1+len(hdr)+(en-st))
							resp[0] = peerMetaID
							copy(resp[1:], hdr)
							copy(resp[1+len(hdr):], infoRaw[st:en])
							_ = writeMsg(20, resp)
						}
					}
				}
			}
		}
	}
}

func TestMagnetSwarmHighThroughputAndChokedPeers(t *testing.T) {
	// 4 MiB payload across 16 x 256 KiB pieces to exercise multi-piece pipelining & async commit pool.
	const pieceLen = 256 * 1024
	const numPieces = 16
	payload := make([]byte, pieceLen*numPieces)
	_, _ = rand.Read(payload)

	var piecesHashes bytes.Buffer
	for i := 0; i < numPieces; i++ {
		h := sha1.Sum(payload[i*pieceLen : (i+1)*pieceLen])
		piecesHashes.Write(h[:])
	}
	infoDict := map[string]any{
		"name":         "fast-payload.bin",
		"piece length": int64(pieceLen),
		"length":       int64(len(payload)),
		"pieces":       piecesHashes.String(),
	}
	infoRaw, err := bittorrent.EncodeBencode(infoDict)
	if err != nil {
		t.Fatal(err)
	}
	infoHash := sha1.Sum(infoRaw)
	infoHashHex := hex.EncodeToString(infoHash[:])

	// Start 2 fast seeders + 4 permanently choked peers that only send keep-alives.
	var compactPeers []byte
	addCompact := func(addr *net.TCPAddr) {
		var b [6]byte
		copy(b[0:4], addr.IP.To4())
		binary.BigEndian.PutUint16(b[4:6], uint16(addr.Port))
		compactPeers = append(compactPeers, b[:]...)
	}

	for i := 0; i < 4; i++ {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		addCompact(ln.Addr().(*net.TCPAddr))
		go func(l net.Listener) {
			for {
				c, aErr := l.Accept()
				if aErr != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					var hs [68]byte
					if _, err := io.ReadFull(conn, hs[:]); err != nil {
						return
					}
					var respHS [68]byte
					respHS[0] = 19
					copy(respHS[1:20], "BitTorrent protocol")
					copy(respHS[28:48], infoHash[:])
					copy(respHS[48:68], "-CHOKED0000000000001")
					_, _ = conn.Write(respHS[:])
					// Stay choked forever, periodically sending keep-alive.
					var ka [4]byte
					for range 5 {
						time.Sleep(500 * time.Millisecond)
						if _, err := conn.Write(ka[:]); err != nil {
							return
						}
					}
				}(c)
			}
		}(ln)
	}

	for i := 0; i < 2; i++ {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		addCompact(ln.Addr().(*net.TCPAddr))
		go func(l net.Listener) {
			for {
				c, aErr := l.Accept()
				if aErr != nil {
					return
				}
				go serveMockSeeder(c, infoHash, infoRaw, payload, pieceLen, numPieces)
			}
		}(ln)
	}

	httpTracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := r.URL.Query().Get("event")
		if ev != "completed" && ev != "stopped" && r.URL.Query().Get("left") == "0" {
			t.Errorf("tracker announce sent left=0 for incomplete magnet download (event=%q)", ev)
		}
		resp, _ := bittorrent.EncodeBencode(map[string]any{
			"interval": int64(60),
			"peers":    string(compactPeers),
		})
		_, _ = w.Write(resp)
	}))
	defer httpTracker.Close()

	tmp := t.TempDir()
	dlDir := filepath.Join(tmp, "downloads")
	vault, err := authvault.NewVault(tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := core.NewManager(filepath.Join(tmp, "store"), dlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	}()
	mgr.RegisterDriver(bittorrent.NewDriver(vault))

	// Magnet link intentionally omits &xl= to verify non-zero left sentinel on tracker announce.
	magnetURI := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=fast-payload.bin&tr=%s",
		infoHashHex,
		url.QueryEscape(httpTracker.URL+"/announce"),
	)
	start := time.Now()
	snap, err := mgr.Submit(core.TaskSpec{URI: magnetURI, MaxConnections: 8})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := mgr.Get(snap.Spec.ID)
		if ok && cur.State == core.StateCompleted {
			el := time.Since(start)
			t.Logf("4 MiB magnet swarm completed in %v (%.1f MB/s)", el, float64(len(payload))/(1024*1024)/el.Seconds())
			got, rErr := os.ReadFile(filepath.Join(dlDir, "fast-payload.bin"))
			if rErr != nil || !bytes.Equal(got, payload) {
				t.Fatalf("payload mismatch: err=%v len=%d want=%d", rErr, len(got), len(payload))
			}
			return
		}
		if ok && cur.State == core.StateFailed {
			t.Fatalf("download failed: %s", cur.ErrorMsg)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for 4 MiB magnet swarm completion")
}

func TestSelectiveFileSwarmAndExtraTrackers(t *testing.T) {
	drv := bittorrent.NewDriver(nil)
	drv.SetExtraTrackers([]string{"udp://tracker.custom.example:6969/announce\nhttps://tracker.custom.example/announce", "invalid://skip"})
	if got := drv.ExtraTrackers(); len(got) != 2 {
		t.Fatalf("expected 2 sanitized extra trackers, got %v", got)
	}

	const pieceLen = 64 * 1024
	const numPieces = 6 // 3 files x 2 pieces (128 KiB each)
	payload := make([]byte, pieceLen*numPieces)
	_, _ = rand.Read(payload)

	var piecesHashes bytes.Buffer
	for i := 0; i < numPieces; i++ {
		h := sha1.Sum(payload[i*pieceLen : (i+1)*pieceLen])
		piecesHashes.Write(h[:])
	}
	fileSize := int64(2 * pieceLen)
	infoDict := map[string]any{
		"name":         "bundle",
		"piece length": int64(pieceLen),
		"pieces":       piecesHashes.String(),
		"files": []any{
			map[string]any{"length": fileSize, "path": []any{"skip_first.bin"}},
			map[string]any{"length": fileSize, "path": []any{"wanted_middle.bin"}},
			map[string]any{"length": fileSize, "path": []any{"skip_last.bin"}},
		},
	}
	infoRaw, err := bittorrent.EncodeBencode(infoDict)
	if err != nil {
		t.Fatal(err)
	}
	infoHash := sha1.Sum(infoRaw)

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go serveMockSeeder(c, infoHash, infoRaw, payload, pieceLen, numPieces)
		}
	}()

	var peerBytes [6]byte
	addr := ln.Addr().(*net.TCPAddr)
	copy(peerBytes[0:4], addr.IP.To4())
	binary.BigEndian.PutUint16(peerBytes[4:6], uint16(addr.Port))

	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		resp, _ := bittorrent.EncodeBencode(map[string]any{
			"interval": int64(60),
			"peers":    string(peerBytes[:]),
		})
		_, _ = w.Write(resp)
	}))
	defer trSrv.Close()

	torrentBytes, err := bittorrent.EncodeBencode(map[string]any{
		"announce": trSrv.URL + "/announce",
		"info":     infoDict,
	})
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	torFile := filepath.Join(tmp, "bundle.torrent")
	if err := os.WriteFile(torFile, torrentBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(tmp, "out")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := drv.Execute(ctx, core.TaskSpec{
		URI:           torFile,
		Protocol:      core.ProtocolBitTorrent,
		SaveDir:       outDir,
		SelectedFiles: []int{1},
	}, nil); err != nil {
		t.Fatalf("selective torrent Execute failed: %v", err)
	}

	gotMiddle, err := os.ReadFile(filepath.Join(outDir, "bundle", "wanted_middle.bin"))
	if err != nil {
		t.Fatalf("expected wanted_middle.bin on disk: %v", err)
	}
	wantMiddle := payload[fileSize : 2*fileSize]
	if !bytes.Equal(gotMiddle, wantMiddle) {
		t.Fatal("wanted_middle.bin content mismatch")
	}
	if _, err := os.Stat(filepath.Join(outDir, "bundle", "skip_first.bin")); err == nil {
		t.Fatal("expected unselected skip_first.bin NOT to be created")
	}
	if _, err := os.Stat(filepath.Join(outDir, "bundle", "skip_last.bin")); err == nil {
		t.Fatal("expected unselected skip_last.bin NOT to be created")
	}
}
