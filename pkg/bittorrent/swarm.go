// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultMaxSwarmPeers  = 32
	peerRequestPipeline   = 8
	peerReadIdleTimeout   = 25 * time.Second
	reannounceInterval    = 45 * time.Second
	metadataSearchTimeout = 90 * time.Second
)

type diskFileSpan struct {
	path   string
	offset int64
	length int64
}

type swarmStorage struct {
	rootDir string
	spans   []diskFileSpan
	total   int64
	mu      sync.Mutex
	files   map[string]*os.File
}

func newSwarmStorage(saveDir string, meta MetainfoSummary) (*swarmStorage, string, error) {
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		return nil, "", err
	}
	st := &swarmStorage{
		files: make(map[string]*os.File),
		total: meta.TotalBytes,
	}
	if len(meta.Files) <= 1 {
		dest, err := core.SafeJoinUnder(saveDir, meta.Name)
		if err != nil {
			return nil, "", err
		}
		st.rootDir = saveDir
		st.spans = []diskFileSpan{{path: dest, offset: 0, length: meta.TotalBytes}}
		return st, dest, nil
	}
	bundleDir, err := core.SafeJoinUnder(saveDir, meta.Name)
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		return nil, "", err
	}
	st.rootDir = bundleDir
	var off int64
	for _, f := range meta.Files {
		fp, err := core.SafeJoinUnder(bundleDir, f.Path)
		if err != nil {
			return nil, "", err
		}
		st.spans = append(st.spans, diskFileSpan{path: fp, offset: off, length: f.Length})
		off += f.Length
	}
	st.total = off
	return st, bundleDir, nil
}

func (s *swarmStorage) openFileLocked(path string, create bool) (*os.File, error) {
	if f, ok := s.files[path]; ok {
		return f, nil
	}
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, err
		}
		s.files[path] = f
		return f, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	s.files[path] = f
	return f, nil
}

func (s *swarmStorage) writeAt(globalOff int64, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rem := data
	cur := globalOff
	for _, sp := range s.spans {
		if len(rem) == 0 {
			break
		}
		if cur >= sp.offset+sp.length || sp.length == 0 {
			continue
		}
		if cur < sp.offset {
			break
		}
		localOff := cur - sp.offset
		avail := sp.length - localOff
		n := int64(len(rem))
		if n > avail {
			n = avail
		}
		f, err := s.openFileLocked(sp.path, true)
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(rem[:n], localOff); err != nil {
			return err
		}
		rem = rem[n:]
		cur += n
	}
	return nil
}

func (s *swarmStorage) readAt(globalOff int64, dst []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rem := dst
	cur := globalOff
	for _, sp := range s.spans {
		if len(rem) == 0 {
			break
		}
		if cur >= sp.offset+sp.length || sp.length == 0 {
			continue
		}
		if cur < sp.offset {
			break
		}
		localOff := cur - sp.offset
		avail := sp.length - localOff
		n := int64(len(rem))
		if n > avail {
			n = avail
		}
		f, err := s.openFileLocked(sp.path, false)
		if err != nil {
			return err
		}
		if _, err := f.ReadAt(rem[:n], localOff); err != nil {
			return err
		}
		rem = rem[n:]
		cur += n
	}
	if len(rem) > 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (s *swarmStorage) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.files {
		_ = f.Sync()
		_ = f.Close()
		delete(s.files, k)
	}
}

type pieceState uint8

const (
	piecePending pieceState = iota
	pieceInFlight
	pieceVerified
)

type swarmCoordinator struct {
	infoHash [20]byte
	peerID   [20]byte
	meta     MetainfoSummary
	storage  *swarmStorage
	limiter  *core.RateLimiter
	rep      core.ProgressReporter

	mu          sync.Mutex
	pieces      []pieceState
	donePieces  int
	bytesDone   int64
	activePeers int
	startTime   time.Time
	sessionRead atomic.Int64

	peerMu    sync.Mutex
	seenPeers map[string]bool
	peerQueue chan PeerAddr
}

func (sc *swarmCoordinator) enqueuePeers(peers []PeerAddr) int {
	added := 0
	sc.peerMu.Lock()
	for _, p := range peers {
		if !p.Valid() {
			continue
		}
		k := p.Key()
		if sc.seenPeers[k] {
			continue
		}
		sc.seenPeers[k] = true
		select {
		case sc.peerQueue <- p:
			added++
		default:
		}
	}
	sc.peerMu.Unlock()
	return added
}

func (sc *swarmCoordinator) knownPeerCount() int {
	sc.peerMu.Lock()
	defer sc.peerMu.Unlock()
	return len(sc.seenPeers)
}

func (sc *swarmCoordinator) pieceLen(idx int) int64 {
	start := int64(idx) * sc.meta.PieceLength
	rem := sc.meta.TotalBytes - start
	if rem > sc.meta.PieceLength {
		return sc.meta.PieceLength
	}
	if rem < 0 {
		return 0
	}
	return rem
}

func (sc *swarmCoordinator) verifyExistingPieces() {
	buf := make([]byte, min(sc.meta.PieceLength, 4*1024*1024))
	for i := 0; i < sc.meta.PieceCount; i++ {
		pl := sc.pieceLen(i)
		if pl <= 0 {
			continue
		}
		if int64(len(buf)) < pl {
			buf = make([]byte, pl)
		}
		if err := sc.storage.readAt(int64(i)*sc.meta.PieceLength, buf[:pl]); err != nil {
			continue
		}
		if sha1.Sum(buf[:pl]) == sc.meta.PieceSHA1[i] {
			sc.pieces[i] = pieceVerified
			sc.donePieces++
			sc.bytesDone += pl
		}
	}
}

func (sc *swarmCoordinator) pickPieceForPeer(pc *PeerConn) (int, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for i, st := range sc.pieces {
		if st == piecePending && pc.hasPiece(i) {
			sc.pieces[i] = pieceInFlight
			return i, true
		}
	}
	// End-game fallback: allow stealing an in-flight piece when no pending pieces remain.
	for i, st := range sc.pieces {
		if st == pieceInFlight && pc.hasPiece(i) {
			return i, true
		}
	}
	return -1, false
}

func (sc *swarmCoordinator) releasePiece(idx int) {
	sc.mu.Lock()
	if idx >= 0 && idx < len(sc.pieces) && sc.pieces[idx] == pieceInFlight {
		sc.pieces[idx] = piecePending
	}
	sc.mu.Unlock()
}

func (sc *swarmCoordinator) commitPiece(idx int, data []byte) (allDone bool, err error) {
	if idx < 0 || idx >= len(sc.meta.PieceSHA1) {
		return false, errors.New("bittorrent: piece index out of range")
	}
	if sha1.Sum(data) != sc.meta.PieceSHA1[idx] {
		sc.releasePiece(idx)
		return false, fmt.Errorf("bittorrent: piece %d SHA-1 mismatch", idx)
	}
	if err := sc.storage.writeAt(int64(idx)*sc.meta.PieceLength, data); err != nil {
		sc.releasePiece(idx)
		return false, err
	}
	sc.mu.Lock()
	if sc.pieces[idx] != pieceVerified {
		sc.pieces[idx] = pieceVerified
		sc.donePieces++
		sc.bytesDone += int64(len(data))
	}
	allDone = sc.donePieces >= sc.meta.PieceCount
	sc.mu.Unlock()
	sc.reportProgress()
	return allDone, nil
}

func (sc *swarmCoordinator) isComplete() bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.meta.PieceCount > 0 && sc.donePieces >= sc.meta.PieceCount
}

func (sc *swarmCoordinator) adjustActivePeers(delta int) {
	sc.mu.Lock()
	sc.activePeers += delta
	if sc.activePeers < 0 {
		sc.activePeers = 0
	}
	sc.mu.Unlock()
	sc.reportProgress()
}

func (sc *swarmCoordinator) reportProgress() {
	if sc.rep == nil || sc.meta.PieceCount <= 0 {
		return
	}
	sc.mu.Lock()
	done := sc.bytesDone
	doneP := sc.donePieces
	totalP := sc.meta.PieceCount
	active := sc.activePeers
	buckets := make([]core.BucketState, 64)
	for i, st := range sc.pieces {
		bIdx := i * 64 / totalP
		if bIdx >= 64 {
			bIdx = 63
		}
		switch st {
		case pieceVerified:
			if buckets[bIdx] == 0 {
				buckets[bIdx] = core.BucketCompleted
			}
		case pieceInFlight:
			buckets[bIdx] = core.BucketActive
		}
	}
	el := max(0.001, time.Since(sc.startTime).Seconds())
	sc.mu.Unlock()

	spd := int64(float64(sc.sessionRead.Load()) / el)
	detail := fmt.Sprintf("%d peers · %d/%d pieces verified", active, doneP, totalP)
	sc.rep.UpdateProgress(done, spd, active, 0, buckets, detail)
}

func (d *Driver) executeSwarm(ctx context.Context, spec core.TaskSpec, meta MetainfoSummary, rep core.ProgressReporter) error {
	if meta.InfoHashV1 == "" {
		return errors.New("bittorrent: swarm download requires a valid BTv1 info-hash")
	}
	infoHash, err := DecodeInfoHashV1(meta.InfoHashV1)
	if err != nil {
		return err
	}
	peerID := GeneratePeerID()

	swarmCtx, cancelSwarm := context.WithCancel(ctx)
	defer cancelSwarm()

	sc := &swarmCoordinator{
		infoHash:  infoHash,
		peerID:    peerID,
		meta:      meta,
		rep:       rep,
		startTime: time.Now(),
		seenPeers: make(map[string]bool),
		peerQueue: make(chan PeerAddr, 512),
	}
	if rep != nil {
		sc.limiter = rep.Limiter()
	}

	// Start continuous peer discovery via all trackers + BEP-5 DHT.
	go func() {
		DiscoverPeers(swarmCtx, d.client, meta.Trackers, infoHash, peerID, defaultListenPort, meta.TotalBytes, true, func(peers []PeerAddr) {
			sc.enqueuePeers(peers)
		})
		ticker := time.NewTicker(reannounceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-swarmCtx.Done():
				return
			case <-ticker.C:
				DiscoverPeers(swarmCtx, d.client, meta.Trackers, infoHash, peerID, defaultListenPort, meta.TotalBytes, false, func(peers []PeerAddr) {
					sc.enqueuePeers(peers)
				})
			}
		}
	}()

	var warmConns []*PeerConn
	defer func() {
		for _, pc := range warmConns {
			_ = pc.Close()
		}
	}()

	// Phase 1: If magnet link lacks piece hashes, fetch BEP-9 ut_metadata from peers.
	if meta.PieceCount == 0 || meta.PieceLength == 0 || len(meta.PieceSHA1) == 0 {
		if rep != nil {
			rep.SetState(core.StateProbing, fmt.Sprintf("Searching peers & magnet metadata (%d trackers + DHT)...", len(meta.Trackers)))
		}
		resolved, readyPeer, mErr := sc.resolveMagnetMetadata(swarmCtx, meta)
		if mErr != nil {
			return mErr
		}
		meta = resolved
		sc.meta = meta
		if readyPeer != nil {
			warmConns = append(warmConns, readyPeer)
		}
	}

	if meta.PieceCount == 0 || meta.PieceLength == 0 {
		return errors.New("bittorrent: resolved torrent metadata contains no downloadable pieces")
	}

	// Phase 2: Prepare storage & verify any already-downloaded pieces on disk for Resume.
	storage, destTarget, err := newSwarmStorage(spec.SaveDir, meta)
	if err != nil {
		return err
	}
	defer storage.close()
	sc.storage = storage
	sc.pieces = make([]pieceState, meta.PieceCount)

	if rep != nil {
		rep.SetResolvedTarget(meta.Name, destTarget, meta.TotalBytes, true)
	}
	sc.verifyExistingPieces()
	sc.reportProgress()
	if sc.isComplete() {
		return nil
	}

	// Phase 3: Launch concurrent TCP peer workers to download & SHA-1 verify all pieces.
	maxPeers := defaultMaxSwarmPeers
	if spec.MaxConnections > 0 {
		maxPeers = min(48, max(12, spec.MaxConnections*4))
	}

	var wg sync.WaitGroup
	for _, pc := range warmConns {
		conn := pc
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc.runPeerLoop(swarmCtx, cancelSwarm, conn)
		}()
	}
	warmConns = nil // ownership transferred to goroutines

	for i := 0; i < maxPeers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if sc.isComplete() || swarmCtx.Err() != nil {
					return
				}
				select {
				case <-swarmCtx.Done():
					return
				case addr := <-sc.peerQueue:
					pc, dErr := DialPeer(swarmCtx, addr, sc.infoHash, sc.peerID)
					if dErr != nil {
						continue
					}
					sc.runPeerLoop(swarmCtx, cancelSwarm, pc)
				}
			}
		}()
	}

	wg.Wait()
	if sc.isComplete() {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("bittorrent: swarm ended before all pieces completed")
}

func (sc *swarmCoordinator) resolveMagnetMetadata(ctx context.Context, base MetainfoSummary) (MetainfoSummary, *PeerConn, error) {
	metaCtx, cancel := context.WithTimeout(ctx, metadataSearchTimeout)
	defer cancel()

	type metaResult struct {
		raw  []byte
		peer *PeerConn
	}
	resCh := make(chan metaResult, 1)

	// Periodic status ticker while discovering peers.
	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-metaCtx.Done():
				return
			case <-t.C:
				if sc.rep != nil {
					sc.rep.SetState(core.StateProbing, fmt.Sprintf("Fetching magnet metadata (%d peers discovered)...", sc.knownPeerCount()))
				}
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-metaCtx.Done():
					return
				case addr := <-sc.peerQueue:
					pc, err := DialPeer(metaCtx, addr, sc.infoHash, sc.peerID)
					if err != nil {
						continue
					}
					raw, err := pc.FetchMetadataFromPeer(metaCtx, func(pex []PeerAddr) {
						sc.enqueuePeers(pex)
					})
					if err != nil {
						_ = pc.Close()
						continue
					}
					select {
					case resCh <- metaResult{raw: raw, peer: pc}:
						cancel()
					default:
						_ = pc.Close()
					}
					return
				}
			}
		}()
	}

	select {
	case got := <-resCh:
		wg.Wait()
		parsed, err := InspectInfoBytes(got.raw)
		if err != nil {
			_ = got.peer.Close()
			return MetainfoSummary{}, nil, err
		}
		parsed.Trackers = base.Trackers
		parsed.WebSeeds = base.WebSeeds
		return parsed, got.peer, nil
	case <-metaCtx.Done():
		wg.Wait()
		if ctx.Err() != nil {
			return MetainfoSummary{}, nil, ctx.Err()
		}
		return MetainfoSummary{}, nil, fmt.Errorf("bittorrent: timed out fetching magnet metadata (%d peers tried)", sc.knownPeerCount())
	}
}

func (sc *swarmCoordinator) runPeerLoop(ctx context.Context, cancelSwarm context.CancelFunc, pc *PeerConn) {
	defer pc.Close()
	sc.adjustActivePeers(1)
	defer sc.adjustActivePeers(-1)

	_ = pc.sendInterested()

	var (
		curPiece     = -1
		curPieceBuf  []byte
		curPieceLen  int
		nextReqOff   int
		inFlightReqs int
		gotBlocks    map[int]bool
		bytesInPiece int
	)

	resetPiece := func() {
		if curPiece >= 0 {
			sc.releasePiece(curPiece)
			curPiece = -1
		}
		curPieceBuf = nil
		curPieceLen = 0
		nextReqOff = 0
		inFlightReqs = 0
		gotBlocks = nil
		bytesInPiece = 0
	}
	defer resetPiece()

	fillPipeline := func() error {
		if pc.choked {
			return nil
		}
		if curPiece < 0 {
			idx, ok := sc.pickPieceForPeer(pc)
			if !ok {
				return nil
			}
			pl := int(sc.pieceLen(idx))
			if pl <= 0 {
				return nil
			}
			curPiece = idx
			curPieceLen = pl
			curPieceBuf = make([]byte, pl)
			nextReqOff = 0
			inFlightReqs = 0
			gotBlocks = make(map[int]bool)
			bytesInPiece = 0
		}
		for inFlightReqs < peerRequestPipeline && nextReqOff < curPieceLen {
			reqLen := btBlockSize
			if nextReqOff+reqLen > curPieceLen {
				reqLen = curPieceLen - nextReqOff
			}
			if err := pc.sendRequest(uint32(curPiece), uint32(nextReqOff), uint32(reqLen)); err != nil {
				return err
			}
			nextReqOff += reqLen
			inFlightReqs++
		}
		return nil
	}

	if err := fillPipeline(); err != nil {
		return
	}

	for !sc.isComplete() && ctx.Err() == nil {
		msg, err := pc.readMessage(ctx, peerReadIdleTimeout)
		if err != nil {
			return
		}
		if msg.keepAlive {
			continue
		}
		switch msg.id {
		case msgChoke:
			pc.choked = true
			resetPiece()
		case msgUnchoke:
			pc.choked = false
			if err := fillPipeline(); err != nil {
				return
			}
		case msgHave:
			if len(msg.payload) == 4 {
				pc.setPiece(int(binary.BigEndian.Uint32(msg.payload)))
				if err := fillPipeline(); err != nil {
					return
				}
			}
		case msgBitfield:
			pc.bitfield = append([]byte(nil), msg.payload...)
			if err := fillPipeline(); err != nil {
				return
			}
		case msgHaveAll:
			pc.haveAll = true
			if err := fillPipeline(); err != nil {
				return
			}
		case msgExtended:
			pc.handleExtended(msg.payload, func(pex []PeerAddr) {
				sc.enqueuePeers(pex)
			})
		case msgPiece:
			if len(msg.payload) < 8 {
				continue
			}
			pIdx := int(binary.BigEndian.Uint32(msg.payload[0:4]))
			begin := int(binary.BigEndian.Uint32(msg.payload[4:8]))
			block := msg.payload[8:]
			if pIdx != curPiece || curPiece < 0 || begin < 0 || begin+len(block) > curPieceLen {
				continue
			}
			if sc.limiter != nil && len(block) > 0 {
				if lErr := sc.limiter.WaitN(ctx, len(block)); lErr != nil {
					return
				}
			}
			if !gotBlocks[begin] {
				copy(curPieceBuf[begin:], block)
				gotBlocks[begin] = true
				bytesInPiece += len(block)
				sc.sessionRead.Add(int64(len(block)))
			}
			if inFlightReqs > 0 {
				inFlightReqs--
			}
			if bytesInPiece >= curPieceLen {
				donePieceIdx := curPiece
				pieceData := curPieceBuf
				curPiece = -1
				curPieceBuf = nil
				allDone, cErr := sc.commitPiece(donePieceIdx, pieceData)
				if cErr != nil {
					return
				}
				if allDone {
					cancelSwarm()
					return
				}
			}
			if err := fillPipeline(); err != nil {
				return
			}
		}
	}
}
