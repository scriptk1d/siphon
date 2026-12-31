// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	btProtocolString  = "BitTorrent protocol"
	btBlockSize       = 16384 // Standard 16 KiB BitTorrent wire block size
	btMetaChunkSize   = 16384 // BEP-9 ut_metadata piece size
	maxWireMsgBytes   = 4 * 1024 * 1024
	maxMetaSizeBytes  = 16 * 1024 * 1024
	defaultPeerReqq   = 128
	maxPeerReqq       = 256
	peerDialTimeout   = 3500 * time.Millisecond
	peerHSDeadline    = 5 * time.Second
	peerReadBufBytes  = 256 * 1024
	peerWriteBufBytes = 64 * 1024
)

const (
	msgChoke         byte = 0
	msgUnchoke       byte = 1
	msgInterested    byte = 2
	msgNotInterested byte = 3
	msgHave          byte = 4
	msgBitfield      byte = 5
	msgRequest       byte = 6
	msgPiece         byte = 7
	msgCancel        byte = 8
	msgSuggestPiece  byte = 13
	msgHaveAll       byte = 14
	msgHaveNone      byte = 15
	msgRejectRequest byte = 16
	msgAllowedFast   byte = 17
	msgExtended      byte = 20

	localExtMetadataID byte = 1
	localExtPEXID      byte = 2
)

// PeerConn wraps a single buffered TCP BitTorrent peer wire connection with BEP-6 and BEP-10 support.
type PeerConn struct {
	conn         net.Conn
	br           *bufio.Reader
	bw           *bufio.Writer
	readScratch  []byte
	addr         PeerAddr
	infoHash     [20]byte
	remoteID     [20]byte
	supportsEx   bool
	supportsFast bool

	writeMu      sync.Mutex
	choked       bool
	haveAll      bool
	bitfield     []byte
	peerMetaID   byte
	peerPEXID    byte
	peerReqq     int
	metadataSize int
}

// DialPeer performs a TCP dial and BEP-3/BEP-6/BEP-10 BitTorrent handshake with addr.
func DialPeer(ctx context.Context, addr PeerAddr, infoHash, peerID [20]byte) (*PeerConn, error) {
	dialer := net.Dialer{Timeout: peerDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr.Key())
	if err != nil {
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetReadBuffer(512 * 1024)
		_ = tc.SetWriteBuffer(128 * 1024)
	}
	pc := &PeerConn{
		conn:        conn,
		br:          bufio.NewReaderSize(conn, peerReadBufBytes),
		bw:          bufio.NewWriterSize(conn, peerWriteBufBytes),
		readScratch: make([]byte, btBlockSize+64),
		addr:        addr,
		infoHash:    infoHash,
		choked:      true,
		peerReqq:    defaultPeerReqq,
	}
	if err := pc.handshake(ctx, peerID); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if pc.supportsEx {
		_ = pc.sendExtendedHandshake()
	}
	return pc, nil
}

// Close closes the underlying TCP connection.
func (p *PeerConn) Close() error {
	if p == nil || p.conn == nil {
		return nil
	}
	return p.conn.Close()
}

func (p *PeerConn) handshake(ctx context.Context, peerID [20]byte) error {
	var hs [68]byte
	hs[0] = byte(len(btProtocolString))
	copy(hs[1:20], btProtocolString)
	hs[25] |= 0x10 // BEP-10 Extension Protocol bit
	hs[27] |= 0x04 // BEP-6 Fast Extension bit
	copy(hs[28:48], p.infoHash[:])
	copy(hs[48:68], peerID[:])

	_ = p.conn.SetDeadline(deadlineFromCtx(ctx, peerHSDeadline))
	if _, err := p.conn.Write(hs[:]); err != nil {
		return err
	}
	var resp [68]byte
	if _, err := io.ReadFull(p.br, resp[:]); err != nil {
		return err
	}
	if resp[0] != byte(len(btProtocolString)) || string(resp[1:20]) != btProtocolString {
		return errors.New("bittorrent: invalid peer handshake protocol")
	}
	if !bytes.Equal(resp[28:48], p.infoHash[:]) {
		return errors.New("bittorrent: peer info-hash mismatch")
	}
	p.supportsEx = (resp[25] & 0x10) != 0
	p.supportsFast = (resp[27] & 0x04) != 0
	copy(p.remoteID[:], resp[48:68])
	_ = p.conn.SetDeadline(time.Time{})
	return nil
}

func (p *PeerConn) writeMsgLocked(id byte, payload []byte) error {
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(1+len(payload)))
	hdr[4] = id
	if _, err := p.bw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := p.bw.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (p *PeerConn) sendMessage(id byte, payload []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_ = p.conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
	if err := p.writeMsgLocked(id, payload); err != nil {
		return err
	}
	return p.bw.Flush()
}

// queueRequest buffers a BEP-3 Request message without flushing immediately;
// callers must invoke flush() after queueing a batch of requests.
func (p *PeerConn) queueRequest(pieceIdx, begin, length uint32) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	var buf [17]byte
	binary.BigEndian.PutUint32(buf[0:4], 13)
	buf[4] = msgRequest
	binary.BigEndian.PutUint32(buf[5:9], pieceIdx)
	binary.BigEndian.PutUint32(buf[9:13], begin)
	binary.BigEndian.PutUint32(buf[13:17], length)
	_, err := p.bw.Write(buf[:])
	return err
}

func (p *PeerConn) queueCancel(pieceIdx, begin, length uint32) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	var buf [17]byte
	binary.BigEndian.PutUint32(buf[0:4], 13)
	buf[4] = msgCancel
	binary.BigEndian.PutUint32(buf[5:9], pieceIdx)
	binary.BigEndian.PutUint32(buf[9:13], begin)
	binary.BigEndian.PutUint32(buf[13:17], length)
	_, err := p.bw.Write(buf[:])
	return err
}

func (p *PeerConn) flush() error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.bw.Buffered() == 0 {
		return nil
	}
	_ = p.conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
	return p.bw.Flush()
}

func (p *PeerConn) sendExtendedHandshake() error {
	body, err := EncodeBencode(map[string]any{
		"m": map[string]any{
			"ut_metadata": int(localExtMetadataID),
			"ut_pex":      int(localExtPEXID),
		},
		"reqq": maxPeerReqq,
		"v":    "Siphon 0.1",
	})
	if err != nil {
		return err
	}
	payload := make([]byte, 1+len(body))
	payload[0] = 0 // extended handshake ID
	copy(payload[1:], body)
	return p.sendMessage(msgExtended, payload)
}

func (p *PeerConn) sendInterested() error {
	return p.sendMessage(msgInterested, nil)
}

func (p *PeerConn) sendHave(pieceIdx uint32) error {
	var payload [4]byte
	binary.BigEndian.PutUint32(payload[:], pieceIdx)
	return p.sendMessage(msgHave, payload[:])
}

func (p *PeerConn) sendMetadataRequest(piece int) error {
	if p.peerMetaID == 0 {
		return errors.New("bittorrent: peer does not advertise ut_metadata")
	}
	body, err := EncodeBencode(map[string]any{
		"msg_type": 0,
		"piece":    piece,
	})
	if err != nil {
		return err
	}
	payload := make([]byte, 1+len(body))
	payload[0] = p.peerMetaID
	copy(payload[1:], body)
	return p.sendMessage(msgExtended, payload)
}

type wireMsg struct {
	keepAlive bool
	id        byte
	payload   []byte
}

// readMessage reads the next framed peer wire message into p.readScratch (valid until the next readMessage call).
func (p *PeerConn) readMessage(ctx context.Context, timeout time.Duration) (wireMsg, error) {
	_ = p.conn.SetReadDeadline(deadlineFromCtx(ctx, timeout))
	var lenBuf [4]byte
	if _, err := io.ReadFull(p.br, lenBuf[:]); err != nil {
		return wireMsg{}, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 {
		return wireMsg{keepAlive: true}, nil
	}
	if n > maxWireMsgBytes {
		return wireMsg{}, fmt.Errorf("bittorrent: oversized wire message %d", n)
	}
	if int(n) > cap(p.readScratch) {
		p.readScratch = make([]byte, n)
	}
	buf := p.readScratch[:n]
	if _, err := io.ReadFull(p.br, buf); err != nil {
		return wireMsg{}, err
	}
	return wireMsg{
		id:      buf[0],
		payload: buf[1:],
	}, nil
}

func (p *PeerConn) hasPiece(idx int) bool {
	if idx < 0 {
		return false
	}
	if p.haveAll {
		return true
	}
	byteIdx := idx / 8
	if byteIdx >= len(p.bitfield) {
		return false
	}
	bit := uint(7 - (idx % 8))
	return (p.bitfield[byteIdx] & (1 << bit)) != 0
}

func (p *PeerConn) setPiece(idx int) {
	if idx < 0 {
		return
	}
	byteIdx := idx / 8
	if byteIdx >= len(p.bitfield) {
		grown := make([]byte, byteIdx+1)
		copy(grown, p.bitfield)
		p.bitfield = grown
	}
	bit := uint(7 - (idx % 8))
	p.bitfield[byteIdx] |= 1 << bit
}

func (p *PeerConn) handleExtended(payload []byte, onPEX func([]PeerAddr)) (gotExtHS bool, metaPiece int, metaData []byte, hasMetaData bool, rejected bool) {
	if len(payload) < 2 {
		return false, 0, nil, false, false
	}
	extID := payload[0]
	body := payload[1:]
	switch extID {
	case 0: // Extended handshake
		val, err := DecodeBencode(body)
		if err != nil {
			return false, 0, nil, false, false
		}
		root, ok := val.(map[string]any)
		if !ok {
			return false, 0, nil, false, false
		}
		if ms, ok := root["metadata_size"].(int64); ok && ms > 0 && ms <= maxMetaSizeBytes {
			p.metadataSize = int(ms)
		}
		if rq, ok := root["reqq"].(int64); ok && rq >= 16 {
			p.peerReqq = min(maxPeerReqq, int(rq))
		}
		if mMap, ok := root["m"].(map[string]any); ok {
			if id, ok := mMap["ut_metadata"].(int64); ok && id > 0 && id <= 255 {
				p.peerMetaID = byte(id)
			}
			if id, ok := mMap["ut_pex"].(int64); ok && id > 0 && id <= 255 {
				p.peerPEXID = byte(id)
			}
		}
		return true, 0, nil, false, false
	case localExtMetadataID:
		val, nextPos, _, _, err := decodeAt(body, 0, 0, false)
		if err != nil {
			return false, 0, nil, false, false
		}
		dict, ok := val.(map[string]any)
		if !ok {
			return false, 0, nil, false, false
		}
		mt, _ := dict["msg_type"].(int64)
		pc, _ := dict["piece"].(int64)
		if ts, ok := dict["total_size"].(int64); ok && ts > 0 && ts <= maxMetaSizeBytes && p.metadataSize == 0 {
			p.metadataSize = int(ts)
		}
		if mt == 2 {
			return false, int(pc), nil, false, true
		}
		if mt == 1 && nextPos <= len(body) {
			return false, int(pc), body[nextPos:], true, false
		}
	case localExtPEXID:
		if onPEX == nil {
			return false, 0, nil, false, false
		}
		val, err := DecodeBencode(body)
		if err != nil {
			return false, 0, nil, false, false
		}
		dict, ok := val.(map[string]any)
		if !ok {
			return false, 0, nil, false, false
		}
		var discovered []PeerAddr
		if added, ok := dict["added"].(string); ok && len(added) >= 6 {
			discovered = append(discovered, parseCompactPeersV4([]byte(added))...)
		}
		if added6, ok := dict["added6"].(string); ok && len(added6) >= 18 {
			discovered = append(discovered, parseCompactPeersV6([]byte(added6))...)
		}
		if len(discovered) > 0 {
			onPEX(discovered)
		}
	}
	return false, 0, nil, false, false
}

// FetchMetadataFromPeer fetches and SHA-1 verifies the complete BEP-9 ut_metadata info dictionary from p.
func (p *PeerConn) FetchMetadataFromPeer(ctx context.Context, onPEX func([]PeerAddr)) ([]byte, error) {
	if !p.supportsEx {
		return nil, errors.New("bittorrent: peer lacks BEP-10 extension support")
	}
	deadline := time.Now().Add(15 * time.Second)
	var (
		totalPieces int
		chunks      [][]byte
		gotCount    int
		requested   bool
	)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if !requested && p.peerMetaID > 0 && p.metadataSize > 0 {
			totalPieces = (p.metadataSize + btMetaChunkSize - 1) / btMetaChunkSize
			chunks = make([][]byte, totalPieces)
			for i := 0; i < totalPieces; i++ {
				if err := p.sendMetadataRequest(i); err != nil {
					return nil, err
				}
			}
			requested = true
		}
		msg, err := p.readMessage(ctx, 5*time.Second)
		if err != nil {
			return nil, err
		}
		if msg.keepAlive {
			continue
		}
		switch msg.id {
		case msgBitfield:
			p.bitfield = append([]byte(nil), msg.payload...)
		case msgHave:
			if len(msg.payload) == 4 {
				p.setPiece(int(binary.BigEndian.Uint32(msg.payload)))
			}
		case msgChoke:
			p.choked = true
		case msgUnchoke:
			p.choked = false
		case msgHaveAll:
			p.haveAll = true
		case msgExtended:
			gotHS, pieceIdx, data, hasData, rejected := p.handleExtended(msg.payload, onPEX)
			if rejected {
				return nil, errors.New("bittorrent: peer rejected metadata request")
			}
			if gotHS && (p.peerMetaID == 0 || p.metadataSize == 0) {
				return nil, errors.New("bittorrent: peer does not have metadata")
			}
			if hasData && totalPieces > 0 && pieceIdx >= 0 && pieceIdx < totalPieces && chunks[pieceIdx] == nil {
				cp := make([]byte, len(data))
				copy(cp, data)
				chunks[pieceIdx] = cp
				gotCount++
				if gotCount == totalPieces {
					full := make([]byte, 0, p.metadataSize)
					for _, ch := range chunks {
						full = append(full, ch...)
					}
					if len(full) > p.metadataSize {
						full = full[:p.metadataSize]
					}
					sum := sha1.Sum(full)
					if sum != p.infoHash {
						return nil, errors.New("bittorrent: fetched metadata SHA-1 mismatch")
					}
					return full, nil
				}
			}
		}
	}
	return nil, errors.New("bittorrent: metadata fetch timed out")
}
