// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core_test

import (
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
)

func BenchmarkRateLimiterUnlimitedFastPath(b *testing.B) {
	rl := core.NewRateLimiter(0)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := rl.WaitN(ctx, 65536); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkSegmentPlannerBisectAndBuckets(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p := core.NewSegmentPlanner(64*1024*1024, 64*1024)
		var spans []core.RangeSpan
		for w := 0; w < 16; w++ {
			sp, err := p.ClaimOrBisect()
			if err != nil {
				break
			}
			spans = append(spans, sp)
		}
		for _, sp := range spans {
			off := sp.Current
			for off < sp.End {
				acc, done := p.Advance(sp.ID, off, 65536)
				off += acc
				if done {
					break
				}
			}
		}
		_ = p.RenderBuckets(64)
	}
}

func BenchmarkBencodeInspectTorrent(b *testing.B) {
	payload := bytes.Repeat([]byte("SIPHON-BENCHMARK-PIECE-BLOCK-DATA!"), 2048)
	pieceLen := int64(16384)
	var pieces bytes.Buffer
	for off := int64(0); off < int64(len(payload)); off += pieceLen {
		end := min(off+pieceLen, int64(len(payload)))
		h := sha1.Sum(payload[off:end])
		pieces.Write(h[:])
	}
	rawTorrent, err := bittorrent.EncodeBencode(map[string]any{
		"announce": "https://tracker.example.org/announce",
		"url-list": []any{"https://cdn1.example.org/sdk.tar.zst", "https://cdn2.example.org/sdk.tar.zst"},
		"info": map[string]any{
			"name":         "sdk-v2.4-linux-amd64.tar.zst",
			"piece length": pieceLen,
			"pieces":       pieces.String(),
			"files": []any{
				map[string]any{"length": int64(len(payload) / 2), "path": []any{"bin", "siphon"}},
				map[string]any{"length": int64(len(payload) - len(payload)/2), "path": []any{"share", "manual.dat"}},
			},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(rawTorrent)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := bittorrent.InspectTorrentBytes(rawTorrent); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSegmentedWorkStealing8Streams(b *testing.B) {
	const size = 4 * 1024 * 1024 // 4 MiB per iteration
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), size/16)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"bench-v1"`)
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if en >= int64(len(payload)) {
			en = int64(len(payload)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(en-st+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[st : en+1])
	}))
	defer srv.Close()

	tmp := b.TempDir()
	drv := segmented.NewDriver(nil, 128*1024)
	ctx := context.Background()

	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		spec := core.TaskSpec{
			ID:             fmt.Sprintf("bench_%d", i),
			URI:            srv.URL + "/payload.bin",
			SaveDir:        tmp,
			FileName:       "payload.bin",
			MaxConnections: 8,
		}
		if err := drv.Execute(ctx, spec, nil); err != nil {
			b.Fatal(err)
		}
	}
}
