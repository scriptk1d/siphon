// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bridge_test

import (
	"bytes"
	"testing"

	"github.com/scriptk1d/siphon/pkg/bridge"
)

func TestNativeMessagingFrameRoundTrip(t *testing.T) {
	type sample struct {
		Action string `json:"action"`
		URL    string `json:"url"`
	}
	var buf bytes.Buffer
	in := sample{Action: "intercept", URL: "https://example.com/archive.tar.zst"}
	if err := bridge.WriteNativeFrame(&buf, in); err != nil {
		t.Fatalf("write frame failed: %v", err)
	}
	var out sample
	if err := bridge.ReadNativeFrame(&buf, &out); err != nil {
		t.Fatalf("read frame failed: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", out, in)
	}
}
