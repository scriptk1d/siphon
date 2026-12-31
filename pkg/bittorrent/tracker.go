// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	udpProtocolID        uint64 = 0x41727101980
	udpActionConnect     uint32 = 0
	udpActionAnnounce    uint32 = 1
	maxTrackerRespBytes  int64  = 2 * 1024 * 1024
	defaultListenPort    uint16 = 6881
	defaultTrackerNumWnt        = 80
)

var defaultDHTBootstrapNodes = []string{
	"router.bittorrent.com:6881",
	"dht.transmissionbt.com:6881",
	"router.utorrent.com:6881",
	"dht.aelitis.com:6881",
}

// PeerAddr identifies a discovered BitTorrent peer endpoint.
type PeerAddr struct {
	IP   net.IP
	Port uint16
}

// Key returns the canonical host:port string for deduplication and dialing.
func (p PeerAddr) Key() string {
	return net.JoinHostPort(p.IP.String(), strconv.Itoa(int(p.Port)))
}

// Valid reports whether p has a dialable non-zero IP and port.
func (p PeerAddr) Valid() bool {
	return len(p.IP) > 0 && !p.IP.IsUnspecified() && p.Port > 0
}

// GeneratePeerID creates a standard 20-byte BitTorrent peer ID with Siphon prefix (-SP0130-).
func GeneratePeerID() [20]byte {
	var id [20]byte
	copy(id[:8], "-SP0130-")
	_, _ = rand.Read(id[8:])
	return id
}

// AnnounceTracker queries a single http://, https://, or udp:// tracker URL and returns discovered peers.
func AnnounceTracker(ctx context.Context, client *http.Client, trackerURL string, infoHash, peerID [20]byte, port uint16, left int64) ([]PeerAddr, error) {
	u, err := url.Parse(strings.TrimSpace(trackerURL))
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return announceHTTP(ctx, client, u, infoHash, peerID, port, left)
	case "udp":
		return announceUDP(ctx, u, infoHash, peerID, port, left)
	default:
		return nil, fmt.Errorf("bittorrent: unsupported tracker scheme %q", u.Scheme)
	}
}

func announceHTTP(ctx context.Context, client *http.Client, u *url.URL, infoHash, peerID [20]byte, port uint16, left int64) ([]PeerAddr, error) {
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	if left < 0 {
		left = 0
	}
	sep := "?"
	if u.RawQuery != "" {
		sep = "&"
	}
	rawURL := fmt.Sprintf("%s%sinfo_hash=%s&peer_id=%s&port=%d&uploaded=0&downloaded=0&left=%d&compact=1&numwant=%d&event=started",
		u.String(),
		sep,
		percentEncodeBytes(infoHash[:]),
		percentEncodeBytes(peerID[:]),
		port,
		left,
		defaultTrackerNumWnt,
	)
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Siphon/0.1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("bittorrent: tracker HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTrackerRespBytes))
	if err != nil {
		return nil, err
	}
	decoded, err := DecodeBencode(body)
	if err != nil {
		return nil, err
	}
	dict, ok := decoded.(map[string]any)
	if !ok {
		return nil, errors.New("bittorrent: tracker response is not a dictionary")
	}
	if fail := strField(dict, "failure reason"); fail != "" {
		return nil, fmt.Errorf("bittorrent: tracker failure: %s", fail)
	}

	var peers []PeerAddr
	switch p := dict["peers"].(type) {
	case string:
		peers = append(peers, parseCompactPeersV4([]byte(p))...)
	case []any:
		for _, item := range p {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			ip := net.ParseIP(strField(m, "ip"))
			pPort, _ := m["port"].(int64)
			if ip != nil && pPort > 0 && pPort <= 65535 {
				peers = append(peers, PeerAddr{IP: ip, Port: uint16(pPort)})
			}
		}
	}
	if p6, ok := dict["peers6"].(string); ok && len(p6) >= 18 {
		peers = append(peers, parseCompactPeersV6([]byte(p6))...)
	}
	return peers, nil
}

// announceUDP implements BEP-15 UDP Tracker Protocol (connect -> announce).
func announceUDP(ctx context.Context, u *url.URL, infoHash, peerID [20]byte, port uint16, left int64) ([]PeerAddr, error) {
	host := u.Host
	if host == "" {
		return nil, errors.New("bittorrent: udp tracker missing host")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "80")
	}
	dialer := net.Dialer{Timeout: 4 * time.Second}
	conn, err := dialer.DialContext(ctx, "udp", host)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var txBytes [4]byte
	_, _ = rand.Read(txBytes[:])
	txID := binary.BigEndian.Uint32(txBytes[:])

	// 1. Connect request (16 bytes)
	var connReq [16]byte
	binary.BigEndian.PutUint64(connReq[0:8], udpProtocolID)
	binary.BigEndian.PutUint32(connReq[8:12], udpActionConnect)
	binary.BigEndian.PutUint32(connReq[12:16], txID)

	_ = conn.SetDeadline(deadlineFromCtx(ctx, 4*time.Second))
	if _, err := conn.Write(connReq[:]); err != nil {
		return nil, err
	}
	var connResp [64]byte
	n, err := conn.Read(connResp[:])
	if err != nil {
		return nil, err
	}
	if n < 16 {
		return nil, errors.New("bittorrent: short udp connect response")
	}
	if binary.BigEndian.Uint32(connResp[0:4]) != udpActionConnect || binary.BigEndian.Uint32(connResp[4:8]) != txID {
		return nil, errors.New("bittorrent: udp connect mismatch")
	}
	connID := binary.BigEndian.Uint64(connResp[8:16])

	// 2. Announce request (98 bytes)
	_, _ = rand.Read(txBytes[:])
	txID = binary.BigEndian.Uint32(txBytes[:])
	var keyBytes [4]byte
	_, _ = rand.Read(keyBytes[:])

	var annReq [98]byte
	binary.BigEndian.PutUint64(annReq[0:8], connID)
	binary.BigEndian.PutUint32(annReq[8:12], udpActionAnnounce)
	binary.BigEndian.PutUint32(annReq[12:16], txID)
	copy(annReq[16:36], infoHash[:])
	copy(annReq[36:56], peerID[:])
	binary.BigEndian.PutUint64(annReq[56:64], 0) // downloaded
	if left < 0 {
		left = 0
	}
	binary.BigEndian.PutUint64(annReq[64:72], uint64(left))
	binary.BigEndian.PutUint64(annReq[72:80], 0) // uploaded
	binary.BigEndian.PutUint32(annReq[80:84], 2) // event: started
	binary.BigEndian.PutUint32(annReq[84:88], 0) // IP address (default)
	copy(annReq[88:92], keyBytes[:])
	binary.BigEndian.PutUint32(annReq[92:96], uint32(defaultTrackerNumWnt))
	binary.BigEndian.PutUint16(annReq[96:98], port)

	_ = conn.SetDeadline(deadlineFromCtx(ctx, 5*time.Second))
	if _, err := conn.Write(annReq[:]); err != nil {
		return nil, err
	}
	annResp := make([]byte, 4096)
	n, err = conn.Read(annResp)
	if err != nil {
		return nil, err
	}
	if n < 20 {
		return nil, errors.New("bittorrent: short udp announce response")
	}
	if binary.BigEndian.Uint32(annResp[0:4]) != udpActionAnnounce || binary.BigEndian.Uint32(annResp[4:8]) != txID {
		return nil, errors.New("bittorrent: udp announce mismatch")
	}
	peerBytes := annResp[20:n]
	if isUDPAddrIPv6(conn.RemoteAddr()) {
		return parseCompactPeersV6(peerBytes), nil
	}
	return parseCompactPeersV4(peerBytes), nil
}

// QueryDHT performs a lightweight BEP-5 Kademlia get_peers lookup across bootstrap routers
// and up to 1 hop of returned closer nodes, streaming discovered peers to onPeers.
func QueryDHT(ctx context.Context, infoHash [20]byte, onPeers func([]PeerAddr)) {
	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}
	defer pc.Close()

	var nodeID [20]byte
	_, _ = rand.Read(nodeID[:])

	queryBytes, err := EncodeBencode(map[string]any{
		"t": "gp",
		"y": "q",
		"q": "get_peers",
		"a": map[string]any{
			"id":        string(nodeID[:]),
			"info_hash": string(infoHash[:]),
		},
	})
	if err != nil {
		return
	}

	sendTo := func(addrStr string) {
		raddr, rErr := net.ResolveUDPAddr("udp4", addrStr)
		if rErr != nil {
			return
		}
		_, _ = pc.WriteTo(queryBytes, raddr)
	}

	for _, node := range defaultDHTBootstrapNodes {
		if ctx.Err() != nil {
			return
		}
		sendTo(node)
	}

	seenNodes := make(map[string]bool)
	hopSent := 0
	buf := make([]byte, 4096)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		_ = pc.SetReadDeadline(deadlineFromCtx(ctx, 1200*time.Millisecond))
		n, _, rErr := pc.ReadFrom(buf)
		if rErr != nil {
			if ne, ok := rErr.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		val, dErr := DecodeBencode(buf[:n])
		if dErr != nil {
			continue
		}
		root, ok := val.(map[string]any)
		if !ok {
			continue
		}
		rMap, ok := root["r"].(map[string]any)
		if !ok {
			continue
		}
		if vals, ok := rMap["values"].([]any); ok {
			var found []PeerAddr
			for _, v := range vals {
				if bs, ok := v.(string); ok {
					found = append(found, parseCompactPeersV4([]byte(bs))...)
				}
			}
			if len(found) > 0 && onPeers != nil {
				onPeers(found)
			}
		}
		if nodesRaw, ok := rMap["nodes"].(string); ok && hopSent < 32 {
			raw := []byte(nodesRaw)
			for i := 0; i+26 <= len(raw) && hopSent < 32; i += 26 {
				ip := net.IPv4(raw[i+20], raw[i+21], raw[i+22], raw[i+23])
				p := binary.BigEndian.Uint16(raw[i+24 : i+26])
				if p == 0 || ip.IsUnspecified() {
					continue
				}
				addr := net.JoinHostPort(ip.String(), strconv.Itoa(int(p)))
				if !seenNodes[addr] {
					seenNodes[addr] = true
					hopSent++
					sendTo(addr)
				}
			}
		}
	}
}

// DiscoverPeers fans out tracker announces and BEP-5 DHT lookups concurrently, streaming peers to onPeers.
func DiscoverPeers(ctx context.Context, client *http.Client, trackers []string, infoHash, peerID [20]byte, port uint16, left int64, enableDHT bool, onPeers func([]PeerAddr)) {
	var wg sync.WaitGroup
	for _, tr := range trackers {
		trURL := strings.TrimSpace(tr)
		if trURL == "" {
			continue
		}
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			peers, err := AnnounceTracker(ctx, client, u, infoHash, peerID, port, left)
			if err == nil && len(peers) > 0 && onPeers != nil {
				onPeers(peers)
			}
		}(trURL)
	}
	if enableDHT {
		wg.Add(1)
		go func() {
			defer wg.Done()
			QueryDHT(ctx, infoHash, onPeers)
		}()
	}
	wg.Wait()
}

func parseCompactPeersV4(b []byte) []PeerAddr {
	n := len(b) / 6
	if n == 0 {
		return nil
	}
	out := make([]PeerAddr, 0, n)
	for i := 0; i < n; i++ {
		off := i * 6
		ip := net.IPv4(b[off], b[off+1], b[off+2], b[off+3])
		port := binary.BigEndian.Uint16(b[off+4 : off+6])
		p := PeerAddr{IP: ip, Port: port}
		if p.Valid() {
			out = append(out, p)
		}
	}
	return out
}

func parseCompactPeersV6(b []byte) []PeerAddr {
	n := len(b) / 18
	if n == 0 {
		return nil
	}
	out := make([]PeerAddr, 0, n)
	for i := 0; i < n; i++ {
		off := i * 18
		ip := make(net.IP, 16)
		copy(ip, b[off:off+16])
		port := binary.BigEndian.Uint16(b[off+16 : off+18])
		p := PeerAddr{IP: ip, Port: port}
		if p.Valid() {
			out = append(out, p)
		}
	}
	return out
}

func percentEncodeBytes(b []byte) string {
	const hexChars = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(b) * 3)
	for _, c := range b {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexChars[c>>4])
			sb.WriteByte(hexChars[c&0x0F])
		}
	}
	return sb.String()
}

func isUDPAddrIPv6(addr net.Addr) bool {
	if ua, ok := addr.(*net.UDPAddr); ok && ua != nil {
		return ua.IP.To4() == nil
	}
	return false
}

func deadlineFromCtx(ctx context.Context, dur time.Duration) time.Time {
	d := time.Now().Add(dur)
	if dl, ok := ctx.Deadline(); ok && dl.Before(d) {
		return dl
	}
	return d
}
