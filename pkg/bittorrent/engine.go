// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"

	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	engineDefaultMaxConns = 100
	engineMaxConnsCap     = 128
	engineProgressTick    = 300 * time.Millisecond
)

// defaultPublicTrackers is a curated high-availability public tracker pool merged into
// non-loopback magnet/torrent downloads to accelerate peer discovery alongside DHT and PEX.
var defaultPublicTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://tracker.tiny-vps.com:6969/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://tracker.moeking.me:6969/announce",
	"udp://explodie.org:6969/announce",
	"udp://tracker1.bt.moack.co.kr:80/announce",
	"udp://tracker.theoks.net:6969/announce",
	"udp://tracker-udp.gbitt.info:80/announce",
	"udp://tracker.nyaa.vc:6969/announce",
	"udp://tracker.corpscorp.online:80/announce",
	"udp://p4p.arenabg.com:1337/announce",
	"udp://tracker.dler.org:6969/announce",
	"udp://tracker.bittor.pw:1337/announce",
	"udp://tracker.0x7c0.com:6969/announce",
	"udp://retracker.lanta.me:2710/announce",
	"https://tracker.tamersunion.org:443/announce",
	"https://tracker.gbitt.info:443/announce",
	"https://tracker.7471.top:443/announce",
	"https://tracker.lilithraws.org:443/announce",
	"http://tracker.mywaifu.best:6969/announce",
	"http://tracker.waaa.moe:6969/announce",
}

// rollingSpeedMeter measures instantaneous throughput over a 5-second sliding window (50 x 100ms buckets).
type rollingSpeedMeter struct {
	mu       sync.Mutex
	buckets  [50]int64
	lastTick int64
}

func (m *rollingSpeedMeter) advanceLocked(nowTick int64) {
	if m.lastTick == 0 {
		m.lastTick = nowTick
		return
	}
	diff := nowTick - m.lastTick
	if diff <= 0 {
		return
	}
	if diff >= int64(len(m.buckets)) {
		m.buckets = [50]int64{}
	} else {
		for i := int64(1); i <= diff; i++ {
			m.buckets[(m.lastTick+i)%int64(len(m.buckets))] = 0
		}
	}
	m.lastTick = nowTick
}

func (m *rollingSpeedMeter) add(n int64) {
	if n <= 0 {
		return
	}
	nowTick := time.Now().UnixMilli() / 100
	m.mu.Lock()
	m.advanceLocked(nowTick)
	m.buckets[nowTick%int64(len(m.buckets))] += n
	m.mu.Unlock()
}

func (m *rollingSpeedMeter) bytesPerSec() int64 {
	nowTick := time.Now().UnixMilli() / 100
	m.mu.Lock()
	m.advanceLocked(nowTick)
	var sum int64
	for _, b := range m.buckets {
		sum += b
	}
	m.mu.Unlock()
	return sum / 5
}

func newProductionTorrentClient(dlLimiter *rate.Limiter, localOnly bool) (*torrent.Client, error) {
	cfg := torrent.NewDefaultClientConfig()
	cfg.Slogger = slog.New(slog.DiscardHandler)
	cfg.ListenPort = 0
	cfg.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   os.TempDir(),
		PieceCompletion: storage.NewMapPieceCompletion(),
		DisableMmap:     true,
	})
	cfg.Bep20 = "-SP0170-"
	cfg.DisableWebtorrent = true
	cfg.NoUpload = false
	cfg.Seed = false
	cfg.EstablishedConnsPerTorrent = engineDefaultMaxConns
	cfg.HalfOpenConnsPerTorrent = 50
	cfg.TotalHalfOpenConns = 120
	cfg.HeaderObfuscationPolicy = torrent.HeaderObfuscationPolicy{
		Preferred:        true,
		RequirePreferred: false,
	}
	if dlLimiter != nil {
		cfg.DownloadRateLimiter = dlLimiter
	}
	if localOnly {
		cfg.NoDHT = true
		cfg.NoDefaultPortForwarding = true
		cfg.DisablePEX = true
		cfg.HeaderObfuscationPolicy = torrent.HeaderObfuscationPolicy{
			Preferred:        false,
			RequirePreferred: false,
		}
	}
	return torrent.NewClient(cfg)
}

func (d *Driver) getSharedClient() (*torrent.Client, *rate.Limiter, error) {
	d.btMu.Lock()
	defer d.btMu.Unlock()
	if d.btClient != nil {
		return d.btClient, d.dlLimiter, nil
	}
	lim := rate.NewLimiter(rate.Inf, 256*1024)
	cl, err := newProductionTorrentClient(lim, false)
	if err != nil {
		return nil, nil, err
	}
	d.btClient = cl
	d.dlLimiter = lim
	return cl, lim, nil
}

// Close shuts down the shared BitTorrent client and releases its network listeners.
func (d *Driver) Close() {
	d.btMu.Lock()
	cl := d.btClient
	d.btClient = nil
	d.btMu.Unlock()
	if cl != nil {
		cl.Close()
	}
}

func (d *Driver) buildTorrentSpec(ctx context.Context, uri string) (*torrent.TorrentSpec, error) {
	u := strings.TrimSpace(uri)
	if strings.HasPrefix(strings.ToLower(u), "magnet:?") {
		return torrent.TorrentSpecFromMagnetUri(u)
	}
	var raw []byte
	var err error
	if strings.HasPrefix(strings.ToLower(u), "http://") || strings.HasPrefix(strings.ToLower(u), "https://") {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if rErr != nil {
			return nil, rErr
		}
		if d.vault != nil {
			d.vault.DecorateRequest(req, "", nil)
		}
		resp, dErr := d.client.Do(req)
		if dErr != nil {
			return nil, dErr
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("bittorrent: metainfo HTTP %d", resp.StatusCode)
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, maxMetainfoBytes))
	} else {
		raw, err = os.ReadFile(u)
	}
	if err != nil {
		return nil, err
	}
	mi, err := metainfo.Load(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return torrent.TorrentSpecFromMetaInfo(mi), nil
}

func hasLoopbackTrackers(tiers [][]string) bool {
	for _, tier := range tiers {
		for _, tr := range tier {
			parsed, err := url.Parse(strings.TrimSpace(tr))
			if err != nil {
				continue
			}
			h := parsed.Hostname()
			if h == "127.0.0.1" || h == "localhost" || h == "::1" {
				return true
			}
		}
	}
	return false
}

func appendPublicTrackers(tSpec *torrent.TorrentSpec, userTrackers []string) {
	seen := make(map[string]bool, 32+len(userTrackers))
	for _, tier := range tSpec.Trackers {
		for _, tr := range tier {
			seen[strings.TrimSpace(tr)] = true
		}
	}
	var extra []string
	for _, tr := range userTrackers {
		if !seen[tr] {
			seen[tr] = true
			extra = append(extra, tr)
		}
	}
	for _, tr := range defaultPublicTrackers {
		if !seen[tr] {
			seen[tr] = true
			extra = append(extra, tr)
		}
	}
	if len(extra) > 0 {
		tSpec.Trackers = append(tSpec.Trackers, extra)
	}
}

func syncDownloadRateLimit(lim *rate.Limiter, rep core.ProgressReporter, lastLimit *int64) {
	if lim == nil || rep == nil || rep.Limiter() == nil {
		return
	}
	bps := rep.Limiter().LimitBPS()
	if bps == *lastLimit {
		return
	}
	*lastLimit = bps
	if bps <= 0 {
		lim.SetLimit(rate.Inf)
		lim.SetBurst(256 * 1024)
		return
	}
	burst := max(64*1024, int(bps/2))
	lim.SetLimit(rate.Limit(bps))
	lim.SetBurst(burst)
}

func buildTorrentHeatmap(t *torrent.Torrent) (buckets []core.BucketState, completedPieces, totalPieces int) {
	buckets = make([]core.BucketState, 64)
	totalPieces = t.NumPieces()
	if totalPieces <= 0 {
		return buckets, 0, 0
	}
	runs := t.PieceStateRuns()
	idx := 0
	for _, run := range runs {
		end := idx + run.Length
		if run.Complete {
			completedPieces += run.Length
		}
		if run.Complete || run.Partial {
			bStart := idx * 64 / totalPieces
			bEnd := (end - 1) * 64 / totalPieces
			if bStart < 0 {
				bStart = 0
			}
			if bEnd >= 64 {
				bEnd = 63
			}
			for b := bStart; b <= bEnd; b++ {
				if run.Complete {
					if buckets[b] == 0 {
						buckets[b] = core.BucketCompleted
					}
				} else if run.Partial {
					buckets[b] = core.BucketActive
				}
			}
		}
		idx = end
	}
	return buckets, completedPieces, totalPieces
}

func (d *Driver) executeSwarm(ctx context.Context, spec core.TaskSpec, meta MetainfoSummary, rep core.ProgressReporter) error {
	tSpec, err := d.buildTorrentSpec(ctx, spec.URI)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}

	localOnly := hasLoopbackTrackers(tSpec.Trackers)
	if !localOnly {
		appendPublicTrackers(tSpec, d.ExtraTrackers())
	}

	var (
		cl        *torrent.Client
		dlLimiter *rate.Limiter
	)
	if localOnly {
		dlLimiter = rate.NewLimiter(rate.Inf, 256*1024)
		cl, err = newProductionTorrentClient(dlLimiter, true)
		if err != nil {
			return err
		}
		defer cl.Close()
	} else {
		cl, dlLimiter, err = d.getSharedClient()
		if err != nil {
			return err
		}
	}

	store := storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   spec.SaveDir,
		PieceCompletion: storage.NewMapPieceCompletion(),
		DisableMmap:     true,
	})
	defer store.Close()
	tSpec.Storage = store

	t, _, err := cl.AddTorrentSpec(tSpec)
	if err != nil {
		return err
	}
	defer t.Drop()

	maxConns := engineDefaultMaxConns
	if spec.MaxConnections > 0 {
		maxConns = min(engineMaxConnsCap, max(engineDefaultMaxConns, spec.MaxConnections*10))
	}
	t.SetMaxEstablishedConns(maxConns)

	// Phase 1: Wait for magnet metadata resolution (BEP-9 ut_metadata via uTP/TCP/DHT/PEX).
	if t.Info() == nil {
		if rep != nil {
			rep.SetState(core.StateProbing, "Connecting to peers & fetching magnet metadata...")
		}
		probeTicker := time.NewTicker(500 * time.Millisecond)
		defer probeTicker.Stop()
	WaitInfo:
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.GotInfo():
				break WaitInfo
			case <-probeTicker.C:
				if rep != nil {
					st := t.Stats()
					rep.SetState(core.StateProbing, fmt.Sprintf("Fetching magnet metadata (%d active / %d peers)...", st.ActivePeers, st.TotalPeers))
				}
			}
		}
	}

	info := t.Info()
	if info == nil {
		return errors.New("bittorrent: resolved torrent metadata is empty")
	}
	targetName := info.BestName()
	if targetName == "" {
		targetName = meta.Name
	}
	destTarget, err := core.SafeJoinUnder(spec.SaveDir, targetName)
	if err != nil {
		return err
	}
	allFiles := t.Files()
	var selectedFiles []*torrent.File
	if len(spec.SelectedFiles) > 0 && len(allFiles) > 0 && len(spec.SelectedFiles) < len(allFiles) {
		wantIdx := make(map[int]bool, len(spec.SelectedFiles))
		for _, idx := range spec.SelectedFiles {
			if idx >= 0 && idx < len(allFiles) {
				wantIdx[idx] = true
			}
		}
		if len(wantIdx) > 0 {
			for i, f := range allFiles {
				if wantIdx[i] {
					selectedFiles = append(selectedFiles, f)
				} else {
					f.Cancel()
				}
			}
		}
	}

	totalBytes := info.TotalLength()
	if len(selectedFiles) > 0 {
		totalBytes = 0
		for _, f := range selectedFiles {
			totalBytes += f.Length()
		}
	}
	if rep != nil {
		rep.SetResolvedTarget(targetName, destTarget, totalBytes, true)
	}

	// Phase 2: Request only selected file pieces (or full torrent when all files are selected).
	if len(selectedFiles) > 0 {
		for _, f := range selectedFiles {
			f.Download()
		}
	} else {
		t.DownloadAll()
	}

	var (
		meter      rollingSpeedMeter
		initStats  = t.Stats()
		lastRead   = initStats.BytesReadUsefulData.Int64()
		lastLimit  = int64(-1)
		progTicker = time.NewTicker(engineProgressTick)
	)
	defer progTicker.Stop()

	for {
		syncDownloadRateLimit(dlLimiter, rep, &lastLimit)
		done := t.BytesCompleted()
		if len(selectedFiles) > 0 {
			done = 0
			for _, f := range selectedFiles {
				done += min(f.BytesCompleted(), f.Length())
			}
		}
		st := t.Stats()
		curRead := st.BytesReadUsefulData.Int64()
		if curRead > lastRead {
			meter.add(curRead - lastRead)
			lastRead = curRead
		}

		buckets, donePieces, totalPieces := buildTorrentHeatmap(t)
		spd := meter.bytesPerSec()
		if rep != nil {
			detail := fmt.Sprintf("%d active / %d peers (%d seeders) · %d/%d pieces",
				st.ActivePeers, st.TotalPeers, st.ConnectedSeeders, donePieces, totalPieces)
			rep.UpdateProgress(done, spd, st.ActivePeers, 0, buckets, detail)
		}

		if totalBytes > 0 && done >= totalBytes {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-progTicker.C:
		}
	}
}
