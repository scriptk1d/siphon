// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestComputeTaskSHA256AndExportURIs(t *testing.T) {
	tmp := t.TempDir()
	sample := []byte("siphon-checksum-verification-payload")
	fPath := filepath.Join(tmp, "sample.bin")
	if err := os.WriteFile(fPath, sample, 0o644); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	wantSum := sha256.Sum256(sample)
	wantHex := hex.EncodeToString(wantSum[:])

	gotHex, err := ComputeFileSHA256(fPath)
	if err != nil || gotHex != wantHex {
		t.Fatalf("ComputeFileSHA256 = %q, %v; want %q", gotHex, err, wantHex)
	}

	exported := ExportQueueURIs([]TaskStatusSnapshot{
		{Spec: TaskSpec{URI: "https://cdn.example.com/a.zip"}},
		{Spec: TaskSpec{URI: "https://cdn.example.com/b.iso"}},
		{Spec: TaskSpec{URI: "https://cdn.example.com/a.zip"}},
	})
	if exported != "https://cdn.example.com/a.zip\nhttps://cdn.example.com/b.iso\n" {
		t.Fatalf("unexpected exported URIs:\n%q", exported)
	}
}
