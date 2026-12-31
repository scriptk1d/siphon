// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultMaxSwarmPeers   = 96
	maxSwarmPeersCap       = 128
	minPeerPipeline        = 32
	maxPeerPipeline        = 256
	maxActivePiecesPerPeer = 3
	peerQueueCap           = 4096
	peerReadPollTimeout    = 4 * time.Second
	peerIdleDropTimeout    = 16 * time.Second
	peerChokeEvictTimeout  = 12 * time.Second
	peerSnubEvictTimeout   = 8 * time.Second
	peerSlowEvalInterval   = 15 * time.Second
	peerMinBytesPerSec     = 16 * 1024
	stalePieceStealAfter   = 12 * time.Second
	peerRetryCooldown      = 35 * time.Second
	reannounceInterval     = 30 * time.Second
	progressTickInterval   = 500 * time.Millisecond
	metadataSearchTimeout  = 90 * time.Second
	commitWorkerCount      = 4
)

type pieceState uint8

const (
	piecePending pieceState = iota
	pieceInFlight
	pieceVerified
)

type pieceCommitJob struct {
	idx  int
	data []byte
}

type swarmCoordinator struct {
	infoHash [20]byte
	peerID   [20]byte
	meta     MetainfoSummary
	storage  *swarmStorage
	limiter  *core.RateLimiter
	rep      core.ProgressReporter

	mu            sync.Mutex
	pieces        []pieceState
	pieceLastAct  []time.Time
	donePieces    int
	bytesDone     int64
	activePeers   int
	unchokedPeers int
	speed         rollingSpeedMeter
	inFlightBytes atomic.Int64

	peerMu         sync.Mutex
	peerNextTry    map[string]time.Time
	connectedPeers map[string]bool
	peerQueue      chan PeerAddr

	commitCh chan pieceCommitJob
}

func (sc *swarmCoordinator) enqueuePeers(peers []PeerAddr) int {
	added := 0
	now := time.Now()
	sc.peerMu.Lock()
	for _, p := range peers {
		if !p.Valid() {
			continue
		}
		k := p.Key()
		if sc.connectedPeers[k] {
			continue
		}
		if nextTry, ok := sc.peerNextTry[k]; ok && now.Before(nextTry) {
			continue
		}
		sc.peerNextTry[k] = now.Add(peerRetryCooldown)
		select {
		case sc.peerQueue <- p:
			added++
		default:
		}
	}
	sc.peerMu.Unlock()
	return added
}

func (sc *swarmCoordinator) markConnected(p PeerAddr, connected bool) {
	if !p.Valid() {
		return
	}
	k := p.Key()
	sc.peerMu.Lock()
	if connected {
		sc.connectedPeers[k] = true
	} else {
		delete(sc.connectedPeers, k)
		sc.peerNextTry[k] = time.Now().Add(peerRetryCooldown)
	}
	sc.peerMu.Unlock()
}

func (sc *swarmCoordinator) remainingBytes() int64 {
	sc.mu.Lock()
	total := sc.meta.TotalBytes
	done := sc.bytesDone
	sc.mu.Unlock()
	if total <= 0 {
		return 1 << 30 // Non-zero sentinel so trackers return seeders during magnet metadata probe
	}
	rem := total - done
	if rem <= 0 {
		return 1
	}
	return rem
}

func (sc *swarmCoordinator) requeueImmediate(p PeerAddr) {
	if !p.Valid() {
		return
	}
	sc.peerMu.Lock()
	delete(sc.peerNextTry, p.Key())
	sc.peerMu.Unlock()
	sc.enqueuePeers([]PeerAddr{p})
}

func (sc *swarmCoordinator) knownPeerCount() int {
	sc.peerMu.Lock()
	defer sc.peerMu.Unlock()
	return len(sc.peerNextTry)
}

func (sc *swarmCoordinator) queuedPeerCount() int {
	return len(sc.peerQueue)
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

func (sc *swarmCoordinator) pickPieceForPeer(pc *PeerConn, alreadyHeld map[int]bool) (int, bool) {
	now := time.Now()
	sc.mu.Lock()
	defer sc.mu.Unlock()

	// 1. Prefer unstarted pending pieces.
	for i, st := range sc.pieces {
		if st == piecePending && !alreadyHeld[i] && pc.hasPiece(i) {
			sc.pieces[i] = pieceInFlight
			sc.pieceLastAct[i] = now
			return i, true
		}
	}
	// 2. Steal stale in-flight pieces (stuck on a slow peer) or end-game duplicate fetch.
	oldestIdx := -1
	var oldestTime time.Time
	for i, st := range sc.pieces {
		if st != pieceInFlight || alreadyHeld[i] || !pc.hasPiece(i) {
			continue
		}
		act := sc.pieceLastAct[i]
		if oldestIdx < 0 || act.Before(oldestTime) {
			oldestIdx = i
			oldestTime = act
		}
	}
	if oldestIdx >= 0 && (now.Sub(oldestTime) >= stalePieceStealAfter || sc.meta.PieceCount-sc.donePieces <= 16) {
		sc.pieceLastAct[oldestIdx] = now
		return oldestIdx, true
	}
	return -1, false
}

func (sc *swarmCoordinator) touchPiece(idx int) {
	sc.mu.Lock()
	if idx >= 0 && idx < len(sc.pieceLastAct) {
		sc.pieceLastAct[idx] = time.Now()
	}
	sc.mu.Unlock()
}

func (sc *swarmCoordinator) releasePiece(idx int) {
	sc.mu.Lock()
	if idx >= 0 && idx < len(sc.pieces) && sc.pieces[idx] == pieceInFlight {
		sc.pieces[idx] = piecePending
	}
	sc.mu.Unlock()
}

func (sc *swarmCoordinator) commitPieceSync(idx int, data []byte) (allDone bool, err error) {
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
}

func (sc *swarmCoordinator) adjustUnchokedPeers(delta int) {
	sc.mu.Lock()
	sc.unchokedPeers += delta
	if sc.unchokedPeers < 0 {
		sc.unchokedPeers = 0
	}
	sc.mu.Unlock()
}

func (sc *swarmCoordinator) unchokedCount() int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.unchokedPeers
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
	unchoked := sc.unchokedPeers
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
	sc.mu.Unlock()

	liveDone := done + sc.inFlightBytes.Load()
	if liveDone > sc.meta.TotalBytes {
		liveDone = sc.meta.TotalBytes
	}
	if liveDone < done {
		liveDone = done
	}
	spd := sc.speed.bytesPerSec()
	detail := fmt.Sprintf("%d active / %d peers · %d/%d pieces", unchoked, active, doneP, totalP)
	sc.rep.UpdateProgress(liveDone, spd, active, 0, buckets, detail)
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
		infoHash:       infoHash,
		peerID:         peerID,
		meta:           meta,
		rep:            rep,
		peerNextTry:    make(map[string]time.Time, 512),
		connectedPeers: make(map[string]bool, 128),
		peerQueue:      make(chan PeerAddr, peerQueueCap),
		commitCh:       make(chan pieceCommitJob, 16),
	}
	if rep != nil {
		sc.limiter = rep.Limiter()
	}

	// Start continuous peer discovery via all trackers + iterative BEP-5 DHT.
	go func() {
		DiscoverPeers(swarmCtx, d.client, meta.Trackers, infoHash, peerID, defaultListenPort, sc.remainingBytes(), true, func(peers []PeerAddr) {
			sc.enqueuePeers(peers)
		})
		ticker := time.NewTicker(reannounceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-swarmCtx.Done():
				return
			case <-ticker.C:
				runDHT := sc.unchokedCount() < 16 || sc.queuedPeerCount() < 32
				DiscoverPeers(swarmCtx, d.client, meta.Trackers, infoHash, peerID, defaultListenPort, sc.remainingBytes(), runDHT, func(peers []PeerAddr) {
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
		resolved, readyPeers, mErr := sc.resolveMagnetMetadata(swarmCtx, meta)
		if mErr != nil {
			return mErr
		}
		meta = resolved
		sc.meta = meta
		warmConns = append(warmConns, readyPeers...)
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
	sc.pieceLastAct = make([]time.Time, meta.PieceCount)

	if rep != nil {
		rep.SetResolvedTarget(meta.Name, destTarget, meta.TotalBytes, true)
	}
	sc.verifyExistingPieces()
	sc.reportProgress()
	if sc.isComplete() {
		return nil
	}

	// Async SHA-1 verification + disk write pool so peer TCP loops never stall on disk I/O.
	var commitWG sync.WaitGroup
	for i := 0; i < commitWorkerCount; i++ {
		commitWG.Add(1)
		go func() {
			defer commitWG.Done()
			for job := range sc.commitCh {
				allDone, _ := sc.commitPieceSync(job.idx, job.data)
				sc.inFlightBytes.Add(-int64(len(job.data)))
				if allDone {
					sc.reportProgress()
					cancelSwarm()
				}
			}
		}()
	}

	// Smooth 500ms live speed & progress reporter.
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		t := time.NewTicker(progressTickInterval)
		defer t.Stop()
		for {
			select {
			case <-swarmCtx.Done():
				return
			case <-t.C:
				sc.reportProgress()
			}
		}
	}()

	// Phase 3: Launch concurrent TCP peer workers to download & SHA-1 verify all pieces.
	maxPeers := defaultMaxSwarmPeers
	if spec.MaxConnections > 0 {
		maxPeers = min(maxSwarmPeersCap, max(defaultMaxSwarmPeers, spec.MaxConnections*8))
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
	close(sc.commitCh)
	commitWG.Wait()
	cancelSwarm()
	<-progressDone
	sc.reportProgress()

	if sc.isComplete() {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("bittorrent: swarm ended before all pieces completed")
}

func (sc *swarmCoordinator) resolveMagnetMetadata(ctx context.Context, base MetainfoSummary) (MetainfoSummary, []*PeerConn, error) {
	metaCtx, cancel := context.WithTimeout(ctx, metadataSearchTimeout)
	defer cancel()

	type metaResult struct {
		raw  []byte
		peer *PeerConn
	}
	resCh := make(chan metaResult, 1)
	warmCh := make(chan *PeerConn, 24)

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
	for i := 0; i < 24; i++ {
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
						if metaCtx.Err() != nil && ctx.Err() == nil {
							sc.requeueImmediate(addr)
						}
						continue
					}
					raw, err := pc.FetchMetadataFromPeer(metaCtx, func(pex []PeerAddr) {
						sc.enqueuePeers(pex)
					})
					if err != nil {
						if metaCtx.Err() != nil && ctx.Err() == nil {
							// Keep this healthy connected peer warm for Phase 3 download.
							select {
							case warmCh <- pc:
							default:
								_ = pc.Close()
								sc.requeueImmediate(addr)
							}
							return
						}
						_ = pc.Close()
						continue
					}
					select {
					case resCh <- metaResult{raw: raw, peer: pc}:
						cancel()
					default:
						select {
						case warmCh <- pc:
						default:
							_ = pc.Close()
						}
					}
					return
				}
			}
		}()
	}

	select {
	case got := <-resCh:
		wg.Wait()
		close(warmCh)
		warm := []*PeerConn{got.peer}
		for p := range warmCh {
			warm = append(warm, p)
		}
		parsed, err := InspectInfoBytes(got.raw)
		if err != nil {
			for _, p := range warm {
				_ = p.Close()
			}
			return MetainfoSummary{}, nil, err
		}
		parsed.Trackers = base.Trackers
		parsed.WebSeeds = base.WebSeeds
		return parsed, warm, nil
	case <-metaCtx.Done():
		wg.Wait()
		close(warmCh)
		for p := range warmCh {
			_ = p.Close()
		}
		if ctx.Err() != nil {
			return MetainfoSummary{}, nil, ctx.Err()
		}
		return MetainfoSummary{}, nil, fmt.Errorf("bittorrent: timed out fetching magnet metadata (%d peers tried)", sc.knownPeerCount())
	}
}

type peerPiece struct {
	idx       int
	buf       []byte
	length    int
	nextOff   int
	gotBlocks []bool
	bytesGot  int
}

func (sc *swarmCoordinator) runPeerLoop(ctx context.Context, cancelSwarm context.CancelFunc, pc *PeerConn) {
	defer pc.Close()
	sc.markConnected(pc.addr, true)
	defer sc.markConnected(pc.addr, false)
	sc.adjustActivePeers(1)
	defer sc.adjustActivePeers(-1)

	isUnchokedCounted := false
	setUnchoked := func(u bool) {
		if u == isUnchokedCounted {
			return
		}
		isUnchokedCounted = u
		if u {
			sc.adjustUnchokedPeers(1)
		} else {
			sc.adjustUnchokedPeers(-1)
		}
	}
	defer setUnchoked(false)

	if !pc.choked {
		setUnchoked(true)
	}
	if err := pc.sendInterested(); err != nil {
		return
	}

	var (
		active       = make(map[int]*peerPiece, maxActivePiecesPerPeer)
		activeOrder  []int
		inFlightReqs int
		connectedAt  = time.Now()
		chokedSince  = connectedAt
		lastMsgAt    = connectedAt
		lastBlockAt  = connectedAt
		evalWindowAt = connectedAt
		evalBytes    int64
		peerSpeedBps int64
	)

	releaseAllPieces := func() {
		for idx, pp := range active {
			sc.inFlightBytes.Add(-int64(pp.bytesGot))
			sc.releasePiece(idx)
			delete(active, idx)
		}
		activeOrder = activeOrder[:0]
		inFlightReqs = 0
	}
	defer releaseAllPieces()

	removeActivePiece := func(idx int) {
		delete(active, idx)
		for i, id := range activeOrder {
			if id == idx {
				activeOrder = append(activeOrder[:i], activeOrder[i+1:]...)
				break
			}
		}
	}

	targetPipeline := func() int {
		capLimit := pc.peerReqq
		if capLimit < minPeerPipeline {
			capLimit = minPeerPipeline
		}
		if capLimit > maxPeerPipeline {
			capLimit = maxPeerPipeline
		}
		// Scale pipeline depth with peer's measured bandwidth-delay product (~250ms target RTT).
		desired := int(peerSpeedBps / (4 * btBlockSize))
		if desired < minPeerPipeline {
			desired = minPeerPipeline
		}
		if desired > capLimit {
			desired = capLimit
		}
		return desired
	}

	fillPipeline := func() error {
		if pc.choked {
			return nil
		}
		target := targetPipeline()
		queued := 0
		for inFlightReqs < target {
			var cur *peerPiece
			for _, id := range activeOrder {
				pp := active[id]
				if pp != nil && pp.nextOff < pp.length {
					cur = pp
					break
				}
			}
			if cur == nil {
				if len(active) >= maxActivePiecesPerPeer {
					break
				}
				held := make(map[int]bool, len(active))
				for id := range active {
					held[id] = true
				}
				idx, ok := sc.pickPieceForPeer(pc, held)
				if !ok {
					break
				}
				pl := int(sc.pieceLen(idx))
				if pl <= 0 {
					sc.releasePiece(idx)
					break
				}
				numBlocks := (pl + btBlockSize - 1) / btBlockSize
				cur = &peerPiece{
					idx:       idx,
					buf:       make([]byte, pl),
					length:    pl,
					gotBlocks: make([]bool, numBlocks),
				}
				active[idx] = cur
				activeOrder = append(activeOrder, idx)
			}

			for inFlightReqs < target && cur.nextOff < cur.length {
				reqLen := btBlockSize
				if cur.nextOff+reqLen > cur.length {
					reqLen = cur.length - cur.nextOff
				}
				if err := pc.queueRequest(uint32(cur.idx), uint32(cur.nextOff), uint32(reqLen)); err != nil {
					return err
				}
				cur.nextOff += reqLen
				inFlightReqs++
				queued++
			}
		}
		if queued > 0 {
			return pc.flush()
		}
		return nil
	}

	if err := fillPipeline(); err != nil {
		return
	}

	for !sc.isComplete() && ctx.Err() == nil {
		msg, err := pc.readMessage(ctx, peerReadPollTimeout)
		now := time.Now()
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				// Periodic liveness, choke, snub, and slow-peer eviction checks.
				if pc.choked && now.Sub(chokedSince) >= peerChokeEvictTimeout {
					return
				}
				if !pc.choked && inFlightReqs > 0 && now.Sub(lastBlockAt) >= peerSnubEvictTimeout {
					return
				}
				if now.Sub(lastMsgAt) >= peerIdleDropTimeout {
					return
				}
				continue
			}
			return
		}
		lastMsgAt = now

		// Evaluate choke & slow-peer eviction even when the peer sends KeepAlives or Have messages.
		if pc.choked && now.Sub(chokedSince) >= peerChokeEvictTimeout {
			return
		}
		if !pc.choked && now.Sub(evalWindowAt) >= peerSlowEvalInterval {
			elSec := max(1.0, now.Sub(evalWindowAt).Seconds())
			peerSpeedBps = int64(float64(evalBytes) / elSec)
			evalBytes = 0
			evalWindowAt = now
			if peerSpeedBps < peerMinBytesPerSec && sc.queuedPeerCount() > 0 {
				return
			}
		}

		if msg.keepAlive {
			continue
		}
		switch msg.id {
		case msgChoke:
			if !pc.choked {
				pc.choked = true
				chokedSince = now
				setUnchoked(false)
				releaseAllPieces()
			}
		case msgUnchoke:
			if pc.choked {
				pc.choked = false
				lastBlockAt = now
				evalWindowAt = now
				evalBytes = 0
				setUnchoked(true)
			}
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
		case msgRejectRequest:
			if len(msg.payload) == 12 {
				if inFlightReqs > 0 {
					inFlightReqs--
				}
				pIdx := int(binary.BigEndian.Uint32(msg.payload[0:4]))
				if pp, ok := active[pIdx]; ok {
					sc.inFlightBytes.Add(-int64(pp.bytesGot))
					sc.releasePiece(pIdx)
					removeActivePiece(pIdx)
				}
				if err := fillPipeline(); err != nil {
					return
				}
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
			if inFlightReqs > 0 {
				inFlightReqs--
			}
			pp, ok := active[pIdx]
			if !ok || begin < 0 || begin+len(block) > pp.length {
				if err := fillPipeline(); err != nil {
					return
				}
				continue
			}
			if sc.limiter != nil && len(block) > 0 {
				if lErr := sc.limiter.WaitN(ctx, len(block)); lErr != nil {
					return
				}
			}
			bIdx := begin / btBlockSize
			if bIdx >= 0 && bIdx < len(pp.gotBlocks) && !pp.gotBlocks[bIdx] {
				copy(pp.buf[begin:], block)
				pp.gotBlocks[bIdx] = true
				pp.bytesGot += len(block)
				nBytes := int64(len(block))
				sc.inFlightBytes.Add(nBytes)
				sc.speed.add(nBytes)
				sc.touchPiece(pIdx)
				evalBytes += nBytes
				lastBlockAt = now
				// Update peer's fast-path speed estimate once 1s has elapsed.
				if el := now.Sub(evalWindowAt).Seconds(); el >= 1.0 {
					est := int64(float64(evalBytes) / el)
					if est > peerSpeedBps {
						peerSpeedBps = est
					}
				}
			}
			if pp.bytesGot >= pp.length {
				doneIdx := pp.idx
				pieceData := pp.buf
				removeActivePiece(doneIdx)
				select {
				case sc.commitCh <- pieceCommitJob{idx: doneIdx, data: pieceData}:
				case <-ctx.Done():
					sc.inFlightBytes.Add(-int64(len(pieceData)))
					sc.releasePiece(doneIdx)
					return
				}
			}
			if err := fillPipeline(); err != nil {
				return
			}
		}
	}
}
