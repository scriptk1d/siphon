// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package updater

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type testReleasePayload struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt string         `json:"published_at"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	Assets      []ReleaseAsset `json:"assets"`
}

func TestCompareVersionsSemver2(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "v0.1.0", 0},
		{"0.1.0", "0.1.1", -1},
		{"0.2.0-beta.1", "0.2.0", -1},
		{"0.2.0-beta.2", "0.2.0-beta.10", -1},
		{"0.2.0-rc.1", "0.2.0-beta.9", 1},
		{"1.0.0", "0.9.9", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckLatestAndStrictArchFiltering(t *testing.T) {
	releases := []testReleasePayload{
		{
			TagName:     "v0.2.0-beta.1",
			Name:        "Siphon v0.2.0-beta.1",
			Prerelease:  true,
			HTMLURL:     "https://github.com/scriptk1d/siphon/releases/tag/v0.2.0-beta.1",
			PublishedAt: "2026-12-30T00:00:00Z",
			Body:        "## Highlights\n- **Browser Session Inheritance**: Instant authenticated download capture.\n",
			Assets: []ReleaseAsset{
				{Name: "siphon-v0.2.0-beta.1-linux-amd64.tar.gz", DownloadURL: "https://example.test/beta-linux.tar.gz", Size: 1024},
				{Name: "SHA256SUMS.txt", DownloadURL: "https://example.test/beta-sums.txt"},
			},
		},
		{
			TagName:     "v0.1.2",
			Name:        "Siphon v0.1.2",
			Prerelease:  false,
			HTMLURL:     "https://github.com/scriptk1d/siphon/releases/tag/v0.1.2",
			PublishedAt: "2026-12-29T12:00:00Z",
			Body:        "## Highlights\n- **Offline Site Mirror**: Single-archive website export.\n",
			Assets: []ReleaseAsset{
				{Name: "siphon-v0.1.2-linux-riscv64.tar.gz", DownloadURL: "https://example.test/riscv64.tar.gz", Size: 1700},
				{Name: "siphon-v0.1.2-linux-loong64.tar.gz", DownloadURL: "https://example.test/loong64.tar.gz", Size: 1700},
				{Name: "siphon-v0.1.2-linux-386.tar.gz", DownloadURL: "https://example.test/386.tar.gz", Size: 1650},
				{Name: "siphon-v0.1.2-linux-amd64.tar.gz", DownloadURL: "https://example.test/amd64.tar.gz", Size: 1800},
				{Name: "siphon-v0.1.2-windows-amd64-portable.zip", DownloadURL: "https://example.test/win.zip", Size: 2048},
				{Name: "SHA256SUMS.txt", DownloadURL: "https://example.test/sums.txt"},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(releases)
	}))
	defer srv.Close()

	res := CheckLatestWithConfig(context.Background(), "0.1.0", Config{
		APIReleasesURL: srv.URL,
		Channel:        ChannelStable,
		GOOS:           "linux",
		GOARCH:         "amd64",
	})
	if res.Status != StatusUpdateAvailable || res.LatestVersion != "0.1.2" {
		t.Fatalf("unexpected stable result: %+v", res)
	}
	if res.AssetName != "siphon-v0.1.2-linux-amd64.tar.gz" {
		t.Fatalf("expected linux-amd64 asset, got %q", res.AssetName)
	}
	for _, c := range res.Candidates {
		if c.Asset.Name != "siphon-v0.1.2-linux-amd64.tar.gz" {
			t.Fatalf("foreign architecture asset leaked into linux/amd64 candidates: %s", c.Asset.Name)
		}
	}
}

func TestApplySiphonUpdateRPMUsesNoSignatureAndSurfacesStderr(t *testing.T) {
	var captured string
	dl := DownloadedUpdate{
		Version:   "0.1.5",
		Format:    FormatRPM,
		LocalPath: "/tmp/siphon-v0.1.5-linux-amd64.rpm",
		Env:       RuntimeEnv{GOOS: "linux", GOARCH: "amd64", ExecutablePath: "/opt/siphon/siphon", Method: InstallRPM},
	}
	res, err := ApplySiphonUpdate(context.Background(), dl, ApplyOptions{
		AllowDowngrade: true,
		PrivilegedRunner: func(_ context.Context, script string, _ string) (string, error) {
			captured = script
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("ApplySiphonUpdate RPM failed: %v", err)
	}
	if res.RelaunchBin != "/opt/siphon/siphon" {
		t.Fatalf("unexpected RelaunchBin: %s", res.RelaunchBin)
	}
	for _, want := range []string{"rpm -Uvh", "--nosignature", "--nodigest", "--replacepkgs", "--oldpackage", "'/tmp/siphon-v0.1.5-linux-amd64.rpm'"} {
		if !strings.Contains(captured, want) {
			t.Fatalf("expected %q in rpm command, got: %s", want, captured)
		}
	}

	_, err = ApplySiphonUpdate(context.Background(), dl, ApplyOptions{
		PrivilegedRunner: func(_ context.Context, _ string, _ string) (string, error) {
			return "error: Failed dependencies:\n\tlibfoo.so is needed", errors.New("exit status 2")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "Failed dependencies") {
		t.Fatalf("expected stderr details in error, got: %v", err)
	}
}
