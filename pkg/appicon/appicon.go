// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package appicon

import (
	_ "embed"
	"sync"

	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/ui"
)

// AppReverseID defines the canonical reverse-DNS desktop identifier across Wayland and XDG portals.
const AppReverseID = "io.github.scriptk1d.siphon"

//go:embed icon_256.png
var embeddedPNG256 []byte

//go:embed icon_64.png
var embeddedPNG64 []byte

//go:embed icon_32.png
var embeddedPNG32 []byte

//go:embed icon.svg
var embeddedSVG []byte

// BrandGlyph is the 24x24 0px sharp flat industrial vector emblem rendered in the frameless titlebar.
var BrandGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
  <rect x="3" y="2" width="3" height="2" fill="currentColor"/>
  <rect x="10.5" y="2" width="3" height="2" fill="currentColor"/>
  <rect x="18" y="2" width="3" height="2" fill="currentColor"/>
  <polygon points="3,5 6,5 6,7.5 10.5,12 10.5,14 8.5,14 8.5,12.8 3,7.3" fill="currentColor"/>
  <rect x="10.5" y="5" width="3" height="9" fill="currentColor"/>
  <polygon points="18,5 21,5 21,7.3 15.5,12.8 15.5,14 13.5,14 13.5,12 18,7.5" fill="currentColor"/>
  <polygon points="6,13.5 18,13.5 18,14.5 12,20 6,14.5" fill="currentColor"/>
  <rect x="4" y="21" width="11" height="2" fill="currentColor"/>
  <rect x="16.5" y="21" width="3.5" height="2" fill="currentColor"/>
</svg>`))

var (
	bmpOnce sync.Once
	bmp64   *ui.Bitmap
)

func clone(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

// PNG256 returns a copy of the 256x256 RGBA PNG application icon.
func PNG256() []byte { return clone(embeddedPNG256) }

// PNG64 returns a copy of the 64x64 RGBA PNG application icon.
func PNG64() []byte { return clone(embeddedPNG64) }

// PNG32 returns a copy of the 32x32 RGBA PNG tray icon.
func PNG32() []byte { return clone(embeddedPNG32) }

// SVG returns a copy of the scalable vector brand icon.
func SVG() []byte { return clone(embeddedSVG) }

// Bitmap64 decodes the 64x64 brand icon into a UI bitmap for About panels.
func Bitmap64() *ui.Bitmap {
	bmpOnce.Do(func() {
		bmp64, _ = ui.DecodeBitmap(embeddedPNG64)
	})
	return bmp64
}

// BootstrapAppIcon seeds desktop and dock icon metadata once the desktop runtime is ready (WhenReady).
func BootstrapAppIcon() {
	_ = desktop.App.Dock.SetIcon(embeddedPNG256)
}

// ApplyWindowIcon binds the embedded application icon to a native desktop window.
func ApplyWindowIcon(win *desktop.Window) {
	if win == nil {
		return
	}
	_ = win.SetIcon(embeddedPNG256)
}
