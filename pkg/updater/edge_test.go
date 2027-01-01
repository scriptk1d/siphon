// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestClassifyAssetFormatAllArchitectures(t *testing.T) {
	cases := []struct {
		name     string
		wantOS   string
		wantFmt  PackageFormat
		wantArch string
		wantUni  bool
	}{
		{"siphon-v0.1.11-linux-amd64.tar.zst", "linux", FormatTarZst, "amd64", false},
		{"siphon-v0.1.11-linux-arm64.tzst", "linux", FormatTarZst, "arm64", false},
		{"siphon-v0.1.11-linux-riscv64.tar.zst", "linux", FormatTarZst, "riscv64", false},
		{"siphon-v0.1.11-linux-loong64.tar.zst", "linux", FormatTarZst, "loong64", false},
		{"siphon-v0.1.11-linux-386.tar.zst", "linux", FormatTarZst, "386", false},
		{"siphon-v0.1.11-macos-universal.tar.zst", "darwin", FormatTarZst, "universal", true},
		{"siphon-v0.1.11-windows-x86_64.tar.zst", "windows", FormatTarZst, "amd64", false},
		{"siphon-v0.1.11-unknown-amd64.tar.zst", "", FormatTarZst, "amd64", false},
		{"siphon-v0.1.11-linux-riscv64.tar.gz", "linux", FormatPortableTar, "riscv64", false},
		{"siphon-v0.1.11-linux-loong64.tar.gz", "linux", FormatPortableTar, "loong64", false},
		{"siphon-v0.1.11-linux-386.tar.gz", "linux", FormatPortableTar, "386", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOS, gotFmt, gotArch, gotUni := ClassifyAssetFormat(tc.name)
			if gotOS != tc.wantOS || gotFmt != tc.wantFmt || gotArch != tc.wantArch || gotUni != tc.wantUni {
				t.Fatalf("ClassifyAssetFormat(%q) = (%q,%v,%q,%v), want (%q,%v,%q,%v)",
					tc.name, gotOS, gotFmt, gotArch, gotUni, tc.wantOS, tc.wantFmt, tc.wantArch, tc.wantUni)
			}
		})
	}
}

func TestSelectBestAssetAndStrictArchRejection(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "siphon-v0.1.11-linux-amd64.tar.gz", DownloadURL: "https://example.com/linux-amd64.tar.gz"},
		{Name: "siphon-v0.1.11-linux-arm64.tar.zst", DownloadURL: "https://example.com/linux-arm64.tar.zst"},
		{Name: "siphon-v0.1.11-windows-amd64.zip", DownloadURL: "https://example.com/win-amd64.zip"},
		{Name: "siphon-v0.1.11-macos-universal.dmg", DownloadURL: "https://example.com/mac-uni.dmg"},
	}

	got := SelectBestAssetForPlatform(assets, "linux", "arm64")
	if got == nil || !strings.Contains(got.Name, "linux-arm64") {
		t.Fatalf("expected linux-arm64 asset, got %+v", got)
	}
	// Never return amd64/arm64 binary for riscv64.
	if mismatch := SelectBestAssetForPlatform(assets, "linux", "riscv64"); mismatch != nil {
		t.Fatalf("expected nil for mismatched arch riscv64, got %+v", mismatch)
	}
	// Universal macOS asset must never match Linux.
	macOnly := []ReleaseAsset{{Name: "siphon-v0.1.11-macos-universal.tar.zst", DownloadURL: "https://example.com/mac.tar.zst"}}
	if cands, _ := RankCandidateAssets(macOnly, RuntimeEnv{GOOS: "linux", GOARCH: "amd64"}); len(cands) != 0 {
		t.Fatalf("expected darwin universal rejected on linux, got %+v", cands)
	}
	if mac := SelectBestAssetForPlatform(assets, "darwin", "arm64"); mac == nil || !strings.Contains(mac.Name, "macos-universal") {
		t.Fatalf("expected macos-universal for darwin/arm64, got %+v", mac)
	}
}

func TestChecksumsParsingAndFind(t *testing.T) {
	digest := strings.Repeat("a", 64)
	manifest := digest + "  dist/siphon-v0.1.11-linux-amd64.tar.gz\n"
	got, ok := ParseSHA256Sums(manifest, "path/to/siphon-v0.1.11-linux-amd64.tar.gz")
	if !ok || got != digest {
		t.Fatalf("ParseSHA256Sums = (%q, %v), want (%q, true)", got, ok, digest)
	}
	if _, ok := ParseSHA256Sums(manifest, "nonexistent.tar.gz"); ok {
		t.Fatal("expected missing asset lookup to return false")
	}

	url := FindChecksumsAssetURL([]ReleaseAsset{
		{Name: "siphon-v0.1.11-linux-amd64.tar.gz", DownloadURL: "https://example.com/a"},
		{Name: "SHA256SUMS.txt", DownloadURL: "https://example.com/SHA256SUMS.txt"},
	})
	if url != "https://example.com/SHA256SUMS.txt" {
		t.Fatalf("FindChecksumsAssetURL = %q", url)
	}
	if FindChecksumsAssetURL(nil) != "" {
		t.Fatal("expected empty checksum URL for empty assets")
	}
}

func TestDownloadAndVerifyCandidateGuards(t *testing.T) {
	payload := []byte("verified-siphon-binary-payload")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asset.tar.zst":
			_, _ = w.Write(payload)
		case "/bad.tar.zst":
			_, _ = w.Write([]byte("tampered"))
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(hexSum + "  siphon-v0.1.11-linux-amd64.tar.zst\n" + hexSum + "  bad.tar.zst\n"))
		case "/missing.txt":
			_, _ = w.Write([]byte(hexSum + "  other-file.tar.zst\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Empty download URL fails closed.
	if _, err := DownloadAndVerifyCandidate(context.Background(), Result{ChecksumsURL: srv.URL + "/SHA256SUMS.txt"}, CandidateAsset{}, srv.Client(), "", nil); err == nil {
		t.Fatal("expected error for empty download URL")
	}
	// 2. Missing SHA256SUMS URL fails closed.
	if _, err := DownloadAndVerifyCandidate(context.Background(), Result{}, CandidateAsset{Asset: ReleaseAsset{Name: "a", DownloadURL: srv.URL + "/asset.tar.zst"}}, srv.Client(), "", nil); err == nil {
		t.Fatal("expected fail-closed error when ChecksumsURL is empty")
	}
	// 3. Valid payload passes and sets FormatTarZst.
	dl, err := DownloadAndVerifyCandidate(
		context.Background(),
		Result{ChecksumsURL: srv.URL + "/SHA256SUMS.txt"},
		CandidateAsset{Asset: ReleaseAsset{Name: "siphon-v0.1.11-linux-amd64.tar.zst", DownloadURL: srv.URL + "/asset.tar.zst"}},
		srv.Client(), "", nil,
	)
	if err != nil {
		t.Fatalf("expected verified download, got err=%v", err)
	}
	defer os.RemoveAll(dl.LocalPath)
	if !dl.SHA256Verified || dl.Format != FormatTarZst {
		t.Fatalf("unexpected download metadata: %+v", dl)
	}
	// 4. Tampered payload rejected.
	if _, err := DownloadAndVerifyCandidate(
		context.Background(),
		Result{ChecksumsURL: srv.URL + "/SHA256SUMS.txt"},
		CandidateAsset{Asset: ReleaseAsset{Name: "bad.tar.zst", DownloadURL: srv.URL + "/bad.tar.zst"}},
		srv.Client(), "", nil,
	); err == nil {
		t.Fatal("expected tampered payload to be rejected")
	}
	// 5. Asset absent from SHA256SUMS rejected.
	if _, err := DownloadAndVerifyCandidate(
		context.Background(),
		Result{ChecksumsURL: srv.URL + "/missing.txt"},
		CandidateAsset{Asset: ReleaseAsset{Name: "siphon-v0.1.11-linux-amd64.tar.zst", DownloadURL: srv.URL + "/asset.tar.zst"}},
		srv.Client(), "", nil,
	); err == nil {
		t.Fatal("expected unlisted asset to be rejected")
	}
}

func TestVersionAndHelperFunctions(t *testing.T) {
	if NormalizeChannel("prerelease") != ChannelPrerelease {
		t.Fatal("NormalizeChannel mismatch")
	}
	if !IsPrereleaseVersion("v0.2.0-beta.1") || IsPrereleaseVersion("v0.2.0") {
		t.Fatal("IsPrereleaseVersion mismatch")
	}
	if CompareVersions("v0.1.11", "v0.1.10") <= 0 {
		t.Fatal("expected v0.1.11 > v0.1.10")
	}
	if got := NormalizeVersion("  v0.1.11 "); got != "0.1.11" {
		t.Fatalf("NormalizeVersion = %q", got)
	}
	if got := shellSingleQuote("it's ok"); got != "'it'\"'\"'s ok'" {
		t.Fatalf("shellSingleQuote = %q", got)
	}
	if FormatByteSize(0) == "" {
		t.Fatal("expected non-empty byte size")
	}
	if cfg := DefaultConfig(); cfg.Repo != "siphon" || cfg.Owner != "scriptk1d" {
		t.Fatalf("unexpected default repo %q", cfg.Repo)
	}
	if got := CanonicalArtifactPrefix; got != nil {
		p, err := got("v0.1.11", "linux", "amd64")
		if err != nil || !strings.Contains(p, "siphon-v0.1.11-linux-amd64") {
			t.Fatalf("CanonicalArtifactPrefix = (%q, %v)", p, err)
		}
	}
	if !MatchesRuntimeArch("universal", "darwin", "arm64") {
		t.Fatal("expected universal arch match on darwin/arm64")
	}
	if MatchesRuntimeArch("amd64", "linux", "arm64") {
		t.Fatal("expected amd64 rejected on linux/arm64")
	}
}
