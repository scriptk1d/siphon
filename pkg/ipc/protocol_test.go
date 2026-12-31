// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipc

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

func TestSingleInstanceActivationAndCaptureRPC(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := core.NewManager(filepath.Join(tmp, "state"), filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	endpoint := filepath.Join(tmp, "control.sock")
	srv, err := NewServer(endpoint, mgr, nil, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Close()

	cl := NewClient(endpoint)

	// 1. Headless server (no activate handler) reports HasGUI=false.
	var ping PingResult
	if err := cl.Call(MethodPing, nil, &ping); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if ping.HasGUI {
		t.Fatalf("expected HasGUI=false before SetActivateHandler")
	}
	var actRes ActivateResult
	if err := cl.Call(MethodActivate, ActivatePayload{}, &actRes); err != nil {
		t.Fatalf("Activate headless failed: %v", err)
	}
	if actRes.Activated || actRes.HasGUI {
		t.Fatalf("expected headless activate false, got %+v", actRes)
	}

	// 2. Duplicate server on the same endpoint must fail while primary is running.
	if _, err := NewServer(endpoint, mgr, nil, nil); err == nil {
		t.Fatalf("expected second NewServer on active endpoint to fail")
	}

	// 3. Register GUI activate handler and verify wake-up + URI forwarding.
	woke := make(chan ActivatePayload, 1)
	srv.SetActivateHandler(func(p ActivatePayload) {
		woke <- p
	})
	if err := cl.Call(MethodPing, nil, &ping); err != nil {
		t.Fatalf("Ping with GUI failed: %v", err)
	}
	if !ping.HasGUI {
		t.Fatalf("expected HasGUI=true after SetActivateHandler")
	}
	if err := cl.Call(MethodActivate, ActivatePayload{OpenDialog: true}, &actRes); err != nil {
		t.Fatalf("Activate GUI failed: %v", err)
	}
	if !actRes.Activated || !actRes.HasGUI {
		t.Fatalf("expected Activated=true HasGUI=true, got %+v", actRes)
	}
	select {
	case got := <-woke:
		if !got.OpenDialog {
			t.Fatalf("expected OpenDialog=true in activate payload")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("activate callback was not invoked")
	}

	// 4. Capture config get/set.
	var cfg CaptureConfig
	if err := cl.Call(MethodGetCaptureConfig, nil, &cfg); err != nil {
		t.Fatalf("GetCaptureConfig failed: %v", err)
	}
	if !cfg.AutoIntercept || !cfg.StreamSniff || cfg.MinInterceptBytes <= 0 {
		t.Fatalf("unexpected default CaptureConfig: %+v", cfg)
	}
	updated := CaptureConfig{AutoIntercept: false, StreamSniff: true, MinInterceptBytes: 5 * 1024 * 1024}
	if err := cl.Call(MethodSetCaptureConfig, updated, &cfg); err != nil {
		t.Fatalf("SetCaptureConfig failed: %v", err)
	}
	if cfg.AutoIntercept || cfg.MinInterceptBytes != 5*1024*1024 {
		t.Fatalf("unexpected updated CaptureConfig: %+v", cfg)
	}

	// 5. Sniffed resource reporting, deduplication, listing, and clearing.
	var sniffNotified atomic.Int32
	srv.SetSniffedHandler(func() { sniffNotified.Add(1) })
	reportReq := map[string]any{
		"resources": []SniffedResource{
			{URL: "https://cdn.example.com/hls/master.m3u8", Kind: "stream", FileName: "master.m3u8", PageTitle: "Demo Stream"},
			{URL: "https://cdn.example.com/video/clip.mp4", Kind: "video", FileName: "clip.mp4", SizeBytes: 42000000},
			{URL: "https://cdn.example.com/hls/master.m3u8", Kind: "stream", FileName: "master.m3u8"}, // duplicate
		},
	}
	var reportRes map[string]int
	if err := cl.Call(MethodReportSniffed, reportReq, &reportRes); err != nil {
		t.Fatalf("ReportSniffed failed: %v", err)
	}
	if reportRes["added"] != 2 || reportRes["total"] != 2 {
		t.Fatalf("expected added=2 total=2, got %+v", reportRes)
	}
	if sniffNotified.Load() == 0 {
		t.Fatalf("expected OnSniffed callback to fire")
	}

	var list []SniffedResource
	if err := cl.Call(MethodListSniffed, nil, &list); err != nil {
		t.Fatalf("ListSniffed failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 sniffed resources, got %d", len(list))
	}

	var clearRes map[string]int
	if err := cl.Call(MethodClearSniffed, nil, &clearRes); err != nil {
		t.Fatalf("ClearSniffed failed: %v", err)
	}
	if clearRes["cleared"] != 2 {
		t.Fatalf("expected cleared=2, got %+v", clearRes)
	}
}
