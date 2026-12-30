// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package assets

import _ "embed"

//go:embed icon.svg
var iconSVG []byte

//go:embed icon_symbolic.svg
var iconSymbolicSVG []byte

//go:embed icon_256.png
var iconPNG256 []byte

//go:embed icon_64.png
var iconPNG64 []byte

//go:embed icon_32.png
var iconPNG32 []byte

//go:embed icon_16.png
var iconPNG16 []byte

//go:embed icon.ico
var iconICO []byte

//go:embed icon.icns
var iconICNS []byte

func cloneBytes(src []byte) []byte {
	out := make([]byte, len(src))
	copy(out, src)
	return out
}

// IconSVG returns a copy of the 1024x1024 0px sharp industrial master vector icon.
func IconSVG() []byte { return cloneBytes(iconSVG) }

// IconSymbolicSVG returns a copy of the 24x24 monochrome symbolic vector icon.
func IconSymbolicSVG() []byte { return cloneBytes(iconSymbolicSVG) }

// IconPNG256 returns a copy of the embedded 256x256 RGBA PNG application icon.
func IconPNG256() []byte { return cloneBytes(iconPNG256) }

// IconPNG64 returns a copy of the embedded 64x64 RGBA PNG application icon.
func IconPNG64() []byte { return cloneBytes(iconPNG64) }

// IconPNG32 returns a copy of the embedded 32x32 RGBA PNG tray icon.
func IconPNG32() []byte { return cloneBytes(iconPNG32) }

// IconPNG16 returns a copy of the embedded 16x16 RGBA PNG indicator icon.
func IconPNG16() []byte { return cloneBytes(iconPNG16) }

// IconICO returns a copy of the multi-resolution Windows ICO container.
func IconICO() []byte { return cloneBytes(iconICO) }

// IconICNS returns a copy of the multi-resolution Apple ICNS container.
func IconICNS() []byte { return cloneBytes(iconICNS) }
