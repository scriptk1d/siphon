// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package updater_test

import (
	"testing"

	"github.com/scriptk1d/siphon/pkg/updater"
)

func TestStrictArchMatching(t *testing.T) {
	if !updater.MatchesRuntimeArch("loong64", "linux", "loong64") {
		t.Fatal("expected exact loong64 match")
	}
	if updater.MatchesRuntimeArch("amd64", "linux", "loong64") {
		t.Fatal("must reject amd64 asset on loong64 runtime")
	}
	if !updater.MatchesRuntimeArch("universal", "macos", "arm64") {
		t.Fatal("expected macos universal asset to match arm64")
	}
	if updater.MatchesRuntimeArch("universal", "linux", "amd64") {
		t.Fatal("must reject universal token on non-macos runtime")
	}
}
