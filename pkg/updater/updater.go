// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

// Package updater reuses github.com/scriptk1d/nothing/updater for online GitHub Releases checks,
// OS/package-manager environment detection (RPM, DEB, AppImage, Flatpak, /opt portable, macOS, Windows),
// SHA-256 verification, strict multi-architecture asset matching, and atomic upgrade/relaunch flows for Siphon.
package updater

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	nupdater "github.com/scriptk1d/nothing/updater"
)

// AppVersion is the current Siphon semantic version (overridable at build time via -ldflags -X).
var AppVersion = "0.1.12"

const (
	AppName           = "Siphon"
	AppAuthor         = "scriptk1d"
	AppGitHubHandle   = "scriptk1d"
	AppGitHubURL      = "https://github.com/scriptk1d"
	AppGitHubRepoSlug = "scriptk1d/siphon"
	AppGitHubRepoURL  = "https://github.com/scriptk1d/siphon"
	AppXHandle        = "scriptk1d"
	AppXURL           = "https://x.com/scriptk1d"
	AppCopyright      = "Copyright (c) 2026 scriptk1d. All rights reserved."
	AppLicenseName    = "MIT & MITNC-1.0"
	AppFlatpakID      = "io.github.scriptk1d.siphon"

	DefaultOwner       = "scriptk1d"
	DefaultRepo        = "siphon"
	DefaultRepoURL     = "https://github.com/scriptk1d/siphon"
	DefaultReleasesURL = "https://github.com/scriptk1d/siphon/releases"
	DefaultAPILatest   = "https://api.github.com/repos/scriptk1d/siphon/releases/latest"
	DefaultAPIReleases = "https://api.github.com/repos/scriptk1d/siphon/releases?per_page=15"
	DefaultHTMLLatest  = "https://github.com/scriptk1d/siphon/releases/latest"
	DefaultTimeout     = nupdater.DefaultTimeout
)

// FormatTarZst identifies portable .tar.zst/.tzst Siphon release bundles alongside nothing/updater formats.
const FormatTarZst PackageFormat = "tar.zst"

// Re-export core types & errors directly from github.com/scriptk1d/nothing/updater.
type (
	Channel          = nupdater.Channel
	Status           = nupdater.Status
	ReleaseAsset     = nupdater.ReleaseAsset
	Result           = nupdater.Result
	Config           = nupdater.Config
	RuntimeEnv       = nupdater.RuntimeEnv
	EnvProbe         = nupdater.EnvProbe
	InstallMethod    = nupdater.InstallMethod
	PackageFormat    = nupdater.PackageFormat
	CandidateAsset   = nupdater.CandidateAsset
	DownloadProgress = nupdater.DownloadProgress
	DownloadedUpdate = nupdater.DownloadedUpdate
	ApplyOptions     = nupdater.ApplyOptions
	ApplyResult      = nupdater.ApplyResult
	ParsedChangelog  = nupdater.ParsedChangelog
	ChangelogItem    = nupdater.ChangelogItem
	Controller       = nupdater.Controller
	CardOptions      = nupdater.CardOptions
)

const (
	ChannelStable     Channel = nupdater.ChannelStable
	ChannelPrerelease Channel = nupdater.ChannelPrerelease

	StatusIdle            Status = nupdater.StatusIdle
	StatusChecking        Status = nupdater.StatusChecking
	StatusUpToDate        Status = nupdater.StatusUpToDate
	StatusUpdateAvailable Status = nupdater.StatusUpdateAvailable
	StatusNoReleaseYet    Status = nupdater.StatusNoReleaseYet
	StatusError           Status = nupdater.StatusError

	InstallUnknown  InstallMethod = nupdater.InstallUnknown
	InstallRPM      InstallMethod = nupdater.InstallRPM
	InstallDEB      InstallMethod = nupdater.InstallDEB
	InstallAppImage InstallMethod = nupdater.InstallAppImage
	InstallFlatpak  InstallMethod = nupdater.InstallFlatpak
	InstallPortable InstallMethod = nupdater.InstallPortable
	InstallWinSetup InstallMethod = nupdater.InstallWinSetup
	InstallMacApp   InstallMethod = nupdater.InstallMacApp

	FormatUnknown       PackageFormat = nupdater.FormatUnknown
	FormatRPM           PackageFormat = nupdater.FormatRPM
	FormatDEB           PackageFormat = nupdater.FormatDEB
	FormatAppImage      PackageFormat = nupdater.FormatAppImage
	FormatPortableTar   PackageFormat = nupdater.FormatPortableTar
	FormatStandaloneTar PackageFormat = nupdater.FormatStandaloneTar
	FormatWinSetup      PackageFormat = nupdater.FormatWinSetup
	FormatWinMSI        PackageFormat = nupdater.FormatWinMSI
	FormatPortableZip   PackageFormat = nupdater.FormatPortableZip
	FormatDMG           PackageFormat = nupdater.FormatDMG
	FormatMacAppZip     PackageFormat = nupdater.FormatMacAppZip
	FormatWinExe        PackageFormat = nupdater.FormatWinExe
)

var (
	ErrElevationRequired    = nupdater.ErrElevationRequired
	ErrFlatpakManagedUpdate = nupdater.ErrFlatpakManagedUpdate
)

func NormalizeChannel(raw string) Channel { return nupdater.NormalizeChannel(raw) }
func IsPrereleaseVersion(v string) bool   { return nupdater.IsPrereleaseVersion(v) }
func NormalizeVersion(v string) string    { return nupdater.NormalizeVersion(v) }
func CompareVersions(a, b string) int     { return nupdater.CompareVersions(a, b) }
func CleanupStaleUpdateArtifacts()        { nupdater.CleanupStaleUpdateArtifacts() }
func CleanExecutablePath(p string) string { return nupdater.CleanExecutablePath(p) }
func FormatByteSize(n int64) string       { return nupdater.FormatByteSize(n) }
func ParseConciseChangelog(raw, ver string) ParsedChangelog {
	return nupdater.ParseConciseChangelog(raw, ver, AppName)
}
func SpawnDetachedRelaunchAfterPIDExit(pid int, binPath string, args []string) error {
	return nupdater.SpawnDetachedRelaunchAfterPIDExit(pid, binPath, args)
}
func VerifyManifestEd25519(manifestBytes, sigPayload []byte, pubKeyHex string) error {
	return nupdater.VerifyManifestEd25519(manifestBytes, sigPayload, pubKeyHex)
}
func NewController(currentVersion string, cfg Config) *Controller {
	return nupdater.NewController(currentVersion, cfg)
}
func RenderCard(ctrl *Controller, opts CardOptions) {
	nupdater.RenderCard(ctrl, opts)
}
func RenderBanner(ctrl *Controller, onOpenDetails func()) {
	nupdater.RenderBanner(ctrl, onOpenDetails)
}
func ApplyUpdate(ctx context.Context, dl DownloadedUpdate, opts ApplyOptions) (ApplyResult, error) {
	return nupdater.ApplyUpdate(ctx, dl, opts)
}
func HasInstalledBinaryChangedSinceStartup() (bool, string) {
	return nupdater.HasInstalledBinaryChangedSinceStartup()
}

// DefaultConfig returns the standard Siphon GitHub Releases updater configuration.
func DefaultConfig() Config {
	return Config{
		Owner:         DefaultOwner,
		Repo:          DefaultRepo,
		AppName:       AppName,
		BinaryName:    DefaultRepo,
		FlatpakID:     AppFlatpakID,
		ReleasesURL:   DefaultReleasesURL,
		HTMLLatestURL: DefaultHTMLLatest,
		Channel:       ChannelStable,
	}
}

// NewSiphonController constructs a fully wired reactive online update Controller for Siphon,
// including cross-platform package installation (DEB/RPM via pkexec/sudo, macOS DMG/App, Windows Setup/Zip,
// Linux portable tar.gz/AppImage) and browser release link handoff.
func NewSiphonController(currentVersion string) *Controller {
	cur := strings.TrimSpace(currentVersion)
	if cur == "" {
		cur = AppVersion
	}
	ctrl := nupdater.NewController(cur, DefaultConfig())
	ctrl.PrivilegedRunner = runPrivilegedScript
	ctrl.ApplyOverride = ApplySiphonUpdate
	ctrl.OnOpenURL = func(u string) {
		_ = OpenURL(u)
	}
	return ctrl
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func resolveTargetExe(dl DownloadedUpdate, opts ApplyOptions) string {
	targetExe := CleanExecutablePath(dl.Env.ExecutablePath)
	if targetExe == "" {
		if exe, err := os.Executable(); err == nil {
			targetExe = CleanExecutablePath(exe)
		}
	}
	if strings.TrimSpace(opts.TargetInstallDir) != "" && targetExe != "" {
		targetExe = filepath.Join(strings.TrimSpace(opts.TargetInstallDir), filepath.Base(targetExe))
	}
	return targetExe
}

func formatPrivilegedErr(out string, err error) error {
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 126 {
		return errors.New("authentication canceled by user")
	}
	msg := strings.TrimSpace(out)
	if msg == "" {
		return err
	}
	lines := strings.Split(msg, "\n")
	var kept []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t != "" {
			kept = append(kept, t)
		}
	}
	if len(kept) > 3 {
		kept = kept[len(kept)-3:]
	}
	summary := strings.Join(kept, " | ")
	if len(summary) > 240 {
		summary = summary[:240] + "..."
	}
	return fmt.Errorf("%v: %s", err, summary)
}

// ApplySiphonUpdate installs a verified update package, extending nothing/updater with unsigned-RPM
// compatibility (RPM 6.0 / Fedora 42+ enforces OpenPGP signature checks unless --nosignature is passed,
// while Siphon already verifies SHA256SUMS.txt), detailed stderr reporting, and macOS DMG/App support.
func ApplySiphonUpdate(ctx context.Context, dl DownloadedUpdate, opts ApplyOptions) (ApplyResult, error) {
	if opts.BinaryName == "" {
		opts.BinaryName = DefaultRepo
	}
	if opts.PrivilegedRunner == nil {
		opts.PrivilegedRunner = runPrivilegedScript
	}
	targetExe := resolveTargetExe(dl, opts)
	switch dl.Format {
	case FormatRPM:
		if opts.PrivilegedRunner == nil {
			return ApplyResult{}, ErrElevationRequired
		}
		flags := "-Uvh --nosignature --nodigest --replacepkgs"
		if opts.AllowDowngrade {
			flags += " --oldpackage"
		}
		script := fmt.Sprintf("rpm %s %s", flags, shellSingleQuote(dl.LocalPath))
		if out, err := opts.PrivilegedRunner(ctx, script, opts.SudoPassword); err != nil {
			return ApplyResult{}, formatPrivilegedErr(out, err)
		}
		return ApplyResult{RelaunchBin: targetExe, Summary: "RPM package installed"}, nil
	case FormatDEB:
		if opts.PrivilegedRunner == nil {
			return ApplyResult{}, ErrElevationRequired
		}
		script := fmt.Sprintf("dpkg -i --force-overwrite %s || apt-get install -f -y", shellSingleQuote(dl.LocalPath))
		if out, err := opts.PrivilegedRunner(ctx, script, opts.SudoPassword); err != nil {
			return ApplyResult{}, formatPrivilegedErr(out, err)
		}
		return ApplyResult{RelaunchBin: targetExe, Summary: "DEB package installed"}, nil
	case FormatDMG:
		if runtime.GOOS == "darwin" {
			cmd := exec.Command("open", dl.LocalPath)
			configureDetachedSession(cmd)
			if err := cmd.Start(); err != nil {
				return ApplyResult{}, err
			}
			return ApplyResult{ExternalAsync: true, Summary: "Opened macOS disk image installer"}, nil
		}
	case FormatMacAppZip:
		if runtime.GOOS == "darwin" {
			cmd := exec.Command("open", "-R", dl.LocalPath)
			configureDetachedSession(cmd)
			if err := cmd.Start(); err != nil {
				return ApplyResult{}, err
			}
			return ApplyResult{ExternalAsync: true, Summary: "Revealed macOS application bundle in Finder"}, nil
		}
	}
	return nupdater.ApplyUpdate(ctx, dl, opts)
}

// OpenURL launches rawURL in the user's default system web browser.
func OpenURL(rawURL string) error {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return errors.New("empty URL")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	configureDetachedSession(cmd)
	return cmd.Start()
}

func runPrivilegedScript(ctx context.Context, script string, sudoPassword string) (string, error) {
	if runtime.GOOS == "windows" {
		return "", ErrElevationRequired
	}
	if strings.TrimSpace(sudoPassword) != "" {
		cmd := exec.CommandContext(ctx, "sudo", "-S", "sh", "-c", script)
		cmd.Stdin = strings.NewReader(sudoPassword + "\n")
		out, err := cmd.CombinedOutput()
		return string(out), formatPrivilegedErr(string(out), err)
	}
	if pkexecPath, err := exec.LookPath("pkexec"); err == nil {
		cmd := exec.CommandContext(ctx, pkexecPath, "sh", "-c", script)
		out, runErr := cmd.CombinedOutput()
		return string(out), formatPrivilegedErr(string(out), runErr)
	}
	return "", ErrElevationRequired
}

// DetectRuntimeEnvironment detects whether Siphon was installed via DEB, RPM, AppImage, Flatpak,
// macOS .app, Windows Setup, or portable archive (including read-only paths like /opt).
func DetectRuntimeEnvironment() RuntimeEnv {
	return nupdater.DetectRuntimeEnvironment(AppName, DefaultRepo, AppFlatpakID)
}

// DetectRuntimeEnvironmentWithProbe classifies the installation environment from probe signals.
func DetectRuntimeEnvironmentWithProbe(p EnvProbe) RuntimeEnv {
	return nupdater.DetectRuntimeEnvironmentWithProbe(p)
}

// ClassifyAssetFormat parses release asset filenames across all canonical OS and architecture tokens.
func ClassifyAssetFormat(name string) (goos string, format PackageFormat, arch string, isUniversal bool) {
	low := strings.ToLower(strings.TrimSpace(name))
	if strings.HasSuffix(low, ".tar.zst") || strings.HasSuffix(low, ".tzst") {
		switch {
		case strings.Contains(low, "universal"):
			isUniversal = true
			arch = "universal"
		case strings.Contains(low, "arm64") || strings.Contains(low, "aarch64"):
			arch = "arm64"
		case strings.Contains(low, "amd64") || strings.Contains(low, "x86_64") || strings.Contains(low, "x64"):
			arch = "amd64"
		case strings.Contains(low, "riscv64"):
			arch = "riscv64"
		case strings.Contains(low, "loong64"):
			arch = "loong64"
		case strings.Contains(low, "386") || strings.Contains(low, "i686"):
			arch = "386"
		}
		switch {
		case strings.Contains(low, "darwin") || strings.Contains(low, "macos") || strings.Contains(low, "osx"):
			return "darwin", FormatTarZst, arch, isUniversal
		case strings.Contains(low, "windows") || strings.Contains(low, "win"):
			return "windows", FormatTarZst, arch, isUniversal
		case strings.Contains(low, "linux"):
			return "linux", FormatTarZst, arch, isUniversal
		default:
			return "", FormatTarZst, arch, isUniversal
		}
	}
	goos, format, arch, isUniversal = nupdater.ClassifyAssetFormat(name)
	if arch == "" && !isUniversal {
		switch {
		case strings.Contains(low, "riscv64"):
			arch = "riscv64"
		case strings.Contains(low, "loong64"):
			arch = "loong64"
		case strings.Contains(low, "-386") || strings.Contains(low, "_386") || strings.Contains(low, "i686"):
			arch = "386"
		}
	}
	return goos, format, arch, isUniversal
}

// RankCandidateAssets ranks compatible release artifacts for env using nothing/updater
// with strict architecture rejection for riscv64/loong64/386/arm64/amd64.
func RankCandidateAssets(assets []ReleaseAsset, env RuntimeEnv) (candidates []CandidateAsset, needsChoice bool) {
	cands, needsChoice := nupdater.RankCandidateAssets(assets, env)

	goos := strings.ToLower(strings.TrimSpace(env.GOOS))
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.ToLower(strings.TrimSpace(env.GOARCH))
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	filtered := make([]CandidateAsset, 0, len(cands))
	for _, c := range cands {
		_, _, cArch, cUni := ClassifyAssetFormat(c.Asset.Name)
		if cArch != "" && !cUni && cArch != goarch {
			continue
		}
		if cUni && goos != "darwin" {
			continue
		}
		filtered = append(filtered, c)
	}
	cands = filtered

	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		seen[c.Asset.Name] = true
	}

	var extras []CandidateAsset
	for _, a := range assets {
		if seen[a.Name] {
			continue
		}
		aOS, aFmt, aArch, aUni := ClassifyAssetFormat(a.Name)
		if aFmt != FormatTarZst {
			continue
		}
		if aOS != "" && aOS != goos {
			continue
		}
		if aArch != "" && !aUni && aArch != goarch {
			continue
		}
		extras = append(extras, CandidateAsset{
			Asset:       a,
			Format:      FormatTarZst,
			IsUniversal: aUni,
		})
	}
	if len(extras) > 0 {
		combined := make([]CandidateAsset, 0, len(cands)+len(extras))
		combined = append(combined, cands...)
		combined = append(combined, extras...)
		sort.SliceStable(combined, func(i, j int) bool {
			si := siphonCandidateScore(combined[i], env, goarch)
			sj := siphonCandidateScore(combined[j], env, goarch)
			if si != sj {
				return si > sj
			}
			return combined[i].Asset.Name < combined[j].Asset.Name
		})
		for i := range combined {
			combined[i].Recommended = i == 0
		}
		cands = combined
	}
	if len(cands) > 1 && env.Ambiguous {
		needsChoice = true
	}
	return cands, needsChoice
}

func siphonCandidateScore(c CandidateAsset, env RuntimeEnv, goarch string) int {
	_, _, aArch, aUni := ClassifyAssetFormat(c.Asset.Name)
	sc := 10
	if aArch == goarch {
		sc += 20
	} else if aUni || (env.GOOS == "darwin" && aArch == "") {
		sc += 15
	}
	switch env.Method {
	case InstallDEB:
		if c.Format == FormatDEB {
			sc += 120
		}
	case InstallRPM:
		if c.Format == FormatRPM {
			sc += 120
		}
	case InstallAppImage:
		if c.Format == FormatAppImage {
			sc += 120
		}
	case InstallMacApp:
		if c.Format == FormatMacAppZip {
			sc += 110
		} else if c.Format == FormatDMG {
			sc += 95
		}
	case InstallWinSetup:
		if c.Format == FormatWinSetup {
			sc += 110
		} else if c.Format == FormatWinMSI {
			sc += 95
		} else if c.Format == FormatPortableZip {
			sc += 75
		}
	default:
		switch c.Format {
		case FormatTarZst:
			if env.GOOS == "windows" {
				sc += 80
			} else {
				sc += 105
			}
		case FormatPortableTar, FormatStandaloneTar:
			sc += 95
		case FormatPortableZip, FormatWinExe:
			if env.GOOS == "windows" {
				sc += 105
			} else {
				sc += 80
			}
		case FormatWinSetup:
			sc += 65
		case FormatDEB, FormatRPM:
			if env.PreferredDistroFormat == c.Format {
				sc += 45
			} else {
				sc += 25
			}
		case FormatAppImage:
			sc += 55
		}
	}
	return sc
}

// CheckLatest queries GitHub Releases for Siphon on the Stable channel.
func CheckLatest(ctx context.Context, currentVersion string) Result {
	return CheckLatestWithConfig(ctx, currentVersion, Config{})
}

// CheckLatestWithConfig queries GitHub Releases via github.com/scriptk1d/nothing/updater
// with automatic Siphon runtime environment detection and candidate asset ranking.
func CheckLatestWithConfig(ctx context.Context, currentVersion string, cfg Config) Result {
	if strings.TrimSpace(cfg.Owner) == "" && strings.TrimSpace(cfg.APIReleasesURL) == "" && strings.TrimSpace(cfg.APILatestURL) == "" {
		cfg.Owner = DefaultOwner
		cfg.Repo = DefaultRepo
	}
	if strings.TrimSpace(cfg.AppName) == "" {
		cfg.AppName = AppName
	}
	if strings.TrimSpace(cfg.BinaryName) == "" {
		cfg.BinaryName = DefaultRepo
	}
	if strings.TrimSpace(cfg.FlatpakID) == "" {
		cfg.FlatpakID = AppFlatpakID
	}
	if strings.TrimSpace(cfg.ReleasesURL) == "" {
		cfg.ReleasesURL = DefaultReleasesURL
	}
	if strings.TrimSpace(cfg.HTMLLatestURL) == "" && strings.TrimSpace(cfg.APIReleasesURL) == "" && strings.TrimSpace(cfg.APILatestURL) == "" {
		cfg.HTMLLatestURL = DefaultHTMLLatest
	}

	curVer := strings.TrimSpace(currentVersion)
	if curVer == "" {
		curVer = AppVersion
	}

	res := nupdater.CheckLatest(ctx, curVer, cfg)

	if len(res.Candidates) > 0 {
		rawAssets := make([]ReleaseAsset, len(res.Candidates))
		for i, c := range res.Candidates {
			rawAssets[i] = c.Asset
		}
		ranked, needsChoice := RankCandidateAssets(rawAssets, res.Env)
		if len(ranked) > 0 {
			res.Candidates = ranked
			res.NeedsAssetChoice = needsChoice
			res.AssetName = ranked[0].Asset.Name
			res.AssetSize = ranked[0].Asset.Size
			res.MatchedFormat = ranked[0].Format
			if strings.TrimSpace(ranked[0].Asset.DownloadURL) != "" {
				res.DownloadURL = ranked[0].Asset.DownloadURL
			}
		}
	}
	return res
}

// DownloadAndVerifyCandidate downloads cand from res with fail-closed SHA-256 verification.
func DownloadAndVerifyCandidate(
	ctx context.Context,
	res Result,
	cand CandidateAsset,
	client *http.Client,
	ed25519PubKeyHex string,
	onProgress func(DownloadProgress),
) (DownloadedUpdate, error) {
	if strings.TrimSpace(cand.Asset.DownloadURL) == "" {
		return DownloadedUpdate{}, errors.New("empty release package download URL")
	}
	if strings.TrimSpace(res.ChecksumsURL) == "" {
		return DownloadedUpdate{}, errors.New("refusing unverified update: release is missing SHA256SUMS.txt")
	}
	dl, err := nupdater.DownloadUpdate(ctx, res, cand, client, ed25519PubKeyHex, onProgress)
	if err != nil {
		return DownloadedUpdate{}, err
	}
	if !dl.SHA256Verified {
		_ = os.RemoveAll(filepath.Dir(dl.LocalPath))
		return DownloadedUpdate{}, fmt.Errorf("asset %q not listed in SHA256SUMS.txt", cand.Asset.Name)
	}
	if _, parsedFmt, _, _ := ClassifyAssetFormat(cand.Asset.Name); parsedFmt != FormatUnknown {
		dl.Format = parsedFmt
	}
	return dl, nil
}

// ParseSHA256Sums parses a sha256sum manifest and returns assetName's 64-char hex digest.
func ParseSHA256Sums(manifest string, assetName string) (string, bool) {
	sums := nupdater.ParseSHA256Manifest(manifest)
	want := strings.TrimSpace(assetName)
	if idx := strings.LastIndexAny(want, `/\`); idx >= 0 {
		want = want[idx+1:]
	}
	digest, ok := sums[want]
	return digest, ok
}

// FindChecksumsAssetURL locates SHA256SUMS.txt inside a release's asset list.
func FindChecksumsAssetURL(assets []ReleaseAsset) string {
	for _, a := range assets {
		low := strings.ToLower(strings.TrimSpace(a.Name))
		if low == "sha256sums.txt" || low == "checksums.txt" || strings.HasSuffix(low, "sha256sums.txt") {
			return strings.TrimSpace(a.DownloadURL)
		}
	}
	return ""
}

// SelectBestAssetForPlatform picks the best matching release asset for goos/goarch.
func SelectBestAssetForPlatform(assets []ReleaseAsset, goos, goarch string) *ReleaseAsset {
	return SelectBestAssetForEnv(assets, RuntimeEnv{
		GOOS:   goos,
		GOARCH: goarch,
		Method: InstallPortable,
	})
}

// SelectBestAssetForEnv selects the highest-priority compatible release asset for env.
func SelectBestAssetForEnv(assets []ReleaseAsset, env RuntimeEnv) *ReleaseAsset {
	cands, _ := RankCandidateAssets(assets, env)
	if len(cands) == 0 {
		return nil
	}
	cp := cands[0].Asset
	return &cp
}

// RelaunchDetached launches binPath as a detached process with zero console window on Windows.
func RelaunchDetached(binPath string, args []string) error {
	cmd := exec.Command(binPath, args...)
	configureDetachedSession(cmd)
	return cmd.Start()
}
