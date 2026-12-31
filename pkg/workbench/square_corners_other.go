// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

//go:build !windows

package workbench

import "github.com/scriptk1d/nothing/desktop"

// SharpWindowGTKCSS overrides GTK 4 default client-side decoration corner rounding
// so Linux Wayland and X11 windows maintain 0px square outer corners.
const SharpWindowGTKCSS = `
window,
window.csd,
window.solid-csd,
window.background,
window.unified,
window > contents,
headerbar {
	border-radius: 0px;
}
`

// EnforceNativeSquareCorners is a no-op on macOS and Linux (Linux uses SharpWindowGTKCSS).
func EnforceNativeSquareCorners(_ *desktop.Window) {}
