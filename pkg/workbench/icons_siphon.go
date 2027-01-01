// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"path/filepath"
	"strings"

	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/core"
)

// Custom crisp 24x24 vector iconography for Siphon navigation, media actions, themes, and file types.
var (
	IconPlay = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<polygon points="7,5 19,12 7,19" fill="currentColor"/>
	</svg>`))

	IconPause = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<rect x="6" y="5" width="4" height="14" rx="1" fill="currentColor"/>
		<rect x="14" y="5" width="4" height="14" rx="1" fill="currentColor"/>
	</svg>`))

	IconStop = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<rect x="6" y="6" width="12" height="12" rx="1.5" fill="currentColor"/>
	</svg>`))

	IconMagnet = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
		<path d="M6 3v7a6 6 0 0 0 12 0V3"/>
		<line x1="4" y1="3" x2="8" y2="3"/>
		<line x1="16" y1="3" x2="20" y2="3"/>
		<line x1="6" y1="7" x2="9" y2="7"/>
		<line x1="15" y1="7" x2="18" y2="7"/>
	</svg>`))

	IconPalette = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
		<circle cx="13.5" cy="6.5" r="1" fill="currentColor"/>
		<circle cx="17.5" cy="10.5" r="1" fill="currentColor"/>
		<circle cx="8.5" cy="7.5" r="1" fill="currentColor"/>
		<circle cx="6.5" cy="12.5" r="1" fill="currentColor"/>
		<path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.93 0 1.68-.75 1.68-1.68 0-.43-.17-.83-.44-1.13-.27-.3-.43-.7-.43-1.13 0-.93.75-1.68 1.68-1.68H16.5c3.04 0 5.5-2.46 5.5-5.5C22 5.95 17.52 2 12 2z"/>
	</svg>`))

	IconSun = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round">
		<circle cx="12" cy="12" r="4"/>
		<line x1="12" y1="2" x2="12" y2="4.5"/>
		<line x1="12" y1="19.5" x2="12" y2="22"/>
		<line x1="4.93" y1="4.93" x2="6.7" y2="6.7"/>
		<line x1="17.3" y1="17.3" x2="19.07" y2="19.07"/>
		<line x1="2" y1="12" x2="4.5" y2="12"/>
		<line x1="19.5" y1="12" x2="22" y2="12"/>
		<line x1="4.93" y1="19.07" x2="6.7" y2="17.3"/>
		<line x1="17.3" y1="6.7" x2="19.07" y2="4.93"/>
	</svg>`))

	IconMoon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
		<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>
	</svg>`))

	IconSparkles = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
		<path d="M12 3l1.9 4.6L18.5 9.5l-4.6 1.9L12 16l-1.9-4.6L5.5 9.5l4.6-1.9L12 3z"/>
		<path d="M19 15l.9 2.1L22 18l-2.1.9L19 21l-.9-2.1L16 18l2.1-.9L19 15z"/>
	</svg>`))

	IconDropTarget = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
		<rect x="3" y="3" width="18" height="18" rx="3" stroke-dasharray="4 3"/>
		<path d="M12 8v8m0 0l-3.5-3.5M12 16l3.5-3.5"/>
	</svg>`))

	IconFileDisc = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9">
		<circle cx="12" cy="12" r="9"/>
		<circle cx="12" cy="12" r="2.8"/>
		<path d="M12 3a9 9 0 0 1 9 9" opacity="0.5"/>
	</svg>`))

	IconFileStream = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
		<rect x="3" y="5" width="18" height="14" rx="2.5"/>
		<polygon points="10,9 16,12 10,15" fill="currentColor" stroke="none"/>
	</svg>`))

	IconFileArchiveBox = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
		<path d="M21 8v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8"/>
		<rect x="2" y="4" width="20" height="4" rx="1"/>
		<line x1="10" y1="12" x2="14" y2="12"/>
	</svg>`))

	IconOpenExternal = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
		<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>
		<polyline points="15 3 21 3 21 9"/>
		<line x1="10" y1="14" x2="21" y2="3"/>
	</svg>`))

	IconSliders = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round">
		<line x1="4" y1="6" x2="20" y2="6"/>
		<circle cx="9" cy="6" r="2" fill="currentColor"/>
		<line x1="4" y1="12" x2="20" y2="12"/>
		<circle cx="15" cy="12" r="2" fill="currentColor"/>
		<line x1="4" y1="18" x2="20" y2="18"/>
		<circle cx="11" cy="18" r="2" fill="currentColor"/>
	</svg>`))
)

// fileVisualForTask returns a purpose-matched vector icon, i18n kind key, and adaptive Light/Dark accent color for a task.
func fileVisualForTask(t core.TaskStatusSnapshot) (*ui.SVG, string, s.Color) {
	switch t.Spec.Protocol {
	case core.ProtocolBitTorrent:
		return IconMagnet, "kind.swarm", s.LightDark(s.Hex("#059669"), s.Hex("#34d399"))
	case core.ProtocolSiteMirror:
		return IconFileArchiveBox, "kind.mirror", s.LightDark(s.Hex("#d97706"), s.Hex("#fbbf24"))
	case core.ProtocolStreamMux:
		return IconFileStream, "kind.media", s.LightDark(s.Hex("#e11d48"), s.Hex("#fb7185"))
	case core.ProtocolFTP:
		return IconFileArchiveBox, "kind.ftp", s.LightDark(s.Hex("#0891b2"), s.Hex("#22d3ee"))
	case core.ProtocolTFTP:
		return IconFileDisc, "kind.tftp", s.LightDark(s.Hex("#4f46e5"), s.Hex("#818cf8"))
	case core.ProtocolSFTP:
		return IconFileArchiveBox, "kind.sftp", s.LightDark(s.Hex("#0d9488"), s.Hex("#2dd4bf"))
	case core.ProtocolWebDAV:
		return IconFileArchiveBox, "kind.webdav", s.LightDark(s.Hex("#9333ea"), s.Hex("#c084fc"))
	case core.ProtocolMetalink:
		return IconFileArchiveBox, "kind.metalink", s.LightDark(s.Hex("#ea580c"), s.Hex("#fb923c"))
	case core.ProtocolS3:
		return IconFileArchiveBox, "kind.s3", s.LightDark(s.Hex("#ca8a04"), s.Hex("#facc15"))
	case core.ProtocolIPFS:
		return IconFileDisc, "kind.ipfs", s.LightDark(s.Hex("#0f766e"), s.Hex("#2dd4bf"))
	case core.ProtocolSCP:
		return IconFileArchiveBox, "kind.scp", s.LightDark(s.Hex("#334155"), s.Hex("#94a3b8"))
	}

	ext := strings.ToLower(filepath.Ext(t.ResolvedName))
	switch ext {
	case ".iso", ".img", ".dmg", ".qcow2":
		return IconFileDisc, "kind.image", s.LightDark(s.Hex("#0284c7"), s.Hex("#38bdf8"))
	case ".zip", ".zst", ".gz", ".xz", ".tar", ".7z", ".rar", ".deb", ".rpm":
		return IconFileArchiveBox, "kind.package", s.LightDark(s.Hex("#7c3aed"), s.Hex("#a78bfa"))
	case ".mp4", ".mkv", ".ts", ".webm", ".mov", ".mp3", ".flac":
		return IconFileStream, "kind.video", s.LightDark(s.Hex("#e11d48"), s.Hex("#fb7185"))
	default:
		return IconDropTarget, "kind.direct", s.LightDark(s.Hex("#0891b2"), s.Hex("#22d3ee"))
	}
}
