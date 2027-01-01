// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package updater

import (
	"fmt"
	"strings"
)

// Supported canonical OS and architecture tokens enforced across release artifacts.
var (
	validOS = map[string]bool{
		"linux":   true,
		"macos":   true,
		"windows": true,
	}
	validArch = map[string]bool{
		"amd64":     true,
		"arm64":     true,
		"universal": true,
		"386":       true,
		"riscv64":   true,
		"loong64":   true,
	}
)

// CanonicalArtifactPrefix formats `<app>-v<version>-<os>-<arch>` and rejects non-canonical tokens.
func CanonicalArtifactPrefix(version, osToken, archToken string) (string, error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return "", fmt.Errorf("updater: empty version")
	}
	if !validOS[osToken] {
		return "", fmt.Errorf("updater: unsupported os token %q", osToken)
	}
	if !validArch[archToken] {
		return "", fmt.Errorf("updater: unsupported arch token %q", archToken)
	}
	return fmt.Sprintf("siphon-v%s-%s-%s", v, osToken, archToken), nil
}

// MatchesRuntimeArch enforces strict architecture matching so cross-arch assets are never installed.
func MatchesRuntimeArch(assetArch, runtimeOS, runtimeArch string) bool {
	if assetArch == runtimeArch && validArch[runtimeArch] {
		return true
	}
	if assetArch == "universal" && (runtimeOS == "macos" || runtimeOS == "darwin") && (runtimeArch == "amd64" || runtimeArch == "arm64") {
		return true
	}
	return false
}
