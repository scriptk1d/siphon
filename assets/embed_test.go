// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package assets_test

import (
	"bytes"
	"testing"

	"github.com/scriptk1d/siphon/assets"
)

func TestEmbeddedIconFormats(t *testing.T) {
	if !bytes.Contains(assets.IconSVG(), []byte("<svg")) {
		t.Fatal("expected valid SVG payload in IconSVG")
	}
	if !bytes.Contains(assets.IconSymbolicSVG(), []byte("viewBox=\"0 0 24 24\"")) {
		t.Fatal("expected 24x24 symbolic SVG payload")
	}
	pngMagic := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	for name, payload := range map[string][]byte{
		"256": assets.IconPNG256(),
		"64":  assets.IconPNG64(),
		"32":  assets.IconPNG32(),
		"16":  assets.IconPNG16(),
	} {
		if !bytes.HasPrefix(payload, pngMagic) {
			t.Fatalf("icon_%s.png missing PNG signature", name)
		}
	}
	ico := assets.IconICO()
	if len(ico) < 6 || ico[0] != 0 || ico[1] != 0 || ico[2] != 1 || ico[3] != 0 {
		t.Fatal("icon.ico missing standard ICO header")
	}
	icns := assets.IconICNS()
	if !bytes.HasPrefix(icns, []byte("icns")) {
		t.Fatal("icon.icns missing icns container signature")
	}
}
