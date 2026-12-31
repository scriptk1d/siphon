// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package segmented

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
)

func serveRangePayload(payload []byte, hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		w.Header().Set("Accept-Ranges", "bytes")
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if st >= int64(len(payload)) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(payload)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if en >= int64(len(payload)) {
			en = int64(len(payload)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(en-st+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[st : en+1])
	}
}

func TestMultiMirrorFailoverAndParallelAcceleration(t *testing.T) {
	payload := make([]byte, 2*1024*1024)
	_, _ = rand.Read(payload)

	// Dead primary server returning 503
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer deadSrv.Close()

	var m1Hits, m2Hits atomic.Int32
	mirror1 := httptest.NewServer(serveRangePayload(payload, &m1Hits))
	defer mirror1.Close()
	mirror2 := httptest.NewServer(serveRangePayload(payload, &m2Hits))
	defer mirror2.Close()

	// Corrupt wrong-sized mirror that must be rejected without corrupting output
	wrongPayload := make([]byte, 512*1024)
	badSizeMirror := httptest.NewServer(serveRangePayload(wrongPayload, nil))
	defer badSizeMirror.Close()

	tmp := t.TempDir()
	drv := NewDriver(nil, 128*1024)
	err := drv.Execute(context.Background(), core.TaskSpec{
		URI:            deadSrv.URL + "/sdk.bin",
		Mirrors:        []string{mirror1.URL + "/sdk.bin", mirror2.URL + "/sdk.bin", badSizeMirror.URL + "/sdk.bin"},
		SaveDir:        tmp,
		FileName:       "sdk.bin",
		MaxConnections: 8,
	}, nil)
	if err != nil {
		t.Fatalf("Execute multi-mirror failed: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(tmp, "sdk.bin"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("downloaded multi-mirror file bytes did not match original payload")
	}
	if m1Hits.Load() == 0 || m2Hits.Load() == 0 {
		t.Fatalf("expected both healthy mirrors to participate, got m1=%d m2=%d", m1Hits.Load(), m2Hits.Load())
	}
}
