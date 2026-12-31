// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package stream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
)

func TestParseMPDSegmentTimelineAndDownload(t *testing.T) {
	mpdXML := `<?xml version="1.0" encoding="utf-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT6S">
  <Period duration="PT6S">
    <AdaptationSet mimeType="video/mp4" contentType="video">
      <SegmentTemplate timescale="1000" initialization="init-$RepresentationID$.mp4" media="chunk-$RepresentationID$-$Number%03d$.m4s" startNumber="1">
        <SegmentTimeline>
          <S t="0" d="2000" r="2"/>
        </SegmentTimeline>
      </SegmentTemplate>
      <Representation id="480p" bandwidth="1200000"/>
      <Representation id="1080p" bandwidth="4800000"/>
    </AdaptationSet>
  </Period>
</MPD>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live/manifest.mpd":
			w.Header().Set("Content-Type", "application/dash+xml")
			_, _ = w.Write([]byte(mpdXML))
		case "/live/init-1080p.mp4":
			_, _ = w.Write([]byte("INIT1080|"))
		case "/live/chunk-1080p-001.m4s":
			_, _ = w.Write([]byte("SEG1|"))
		case "/live/chunk-1080p-002.m4s":
			_, _ = w.Write([]byte("SEG2|"))
		case "/live/chunk-1080p-003.m4s":
			_, _ = w.Write([]byte("SEG3"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := NewDriver(nil)
	if !drv.Supports(srv.URL + "/live/manifest.mpd?token=abc") {
		t.Fatal("expected Supports(.mpd?token=abc) == true")
	}

	tmp := t.TempDir()
	err := drv.Execute(context.Background(), core.TaskSpec{
		URI:            srv.URL + "/live/manifest.mpd",
		SaveDir:        tmp,
		FileName:       "manifest.mpd",
		MaxConnections: 4,
	}, nil)
	if err != nil {
		t.Fatalf("Execute MPD failed: %v", err)
	}

	outPath := filepath.Join(tmp, "manifest.mp4")
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read muxed mp4: %v", err)
	}
	if string(got) != "INIT1080|SEG1|SEG2|SEG3" {
		t.Fatalf("unexpected muxed DASH output: %q", string(got))
	}
}
