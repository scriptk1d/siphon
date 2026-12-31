// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"

	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

type integrationModule struct{}

func (m *integrationModule) ID() string { return "capture-rules" }

func (m *integrationModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.integration",
		ModuleID:      m.ID(),
		FallbackTitle: "Themes & Preferences",
		FallbackDesc:  "Theme studio, motion effects, browser extension bridge, and speed limits",
		Order:         50,
		OnLaunch:      openIntegrationTab,
	})
	return nil
}

func openIntegrationTab(k *wb.Kernel) {
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabCaptureRule),
		Kind:      "workspace",
		ModuleID:  "capture-rules",
		Title:     ui.NewSignal("Themes & Preferences"),
		AccentHex: "#38bdf8",
		Closable:  true,
		Render:    renderIntegrationWorkspace,
	})
}

func renderIntegrationWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}

	limitMBPS := ui.NewSignal(float64(sv.Mgr.Limiter().LimitBPS()) / (1024 * 1024))
	autoInterceptSig := ui.NewSignal(true)
	streamSniffSig := ui.NewSignal(true)
	installedPathsSig := ui.NewSignal("")

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(14), s.Overflow(s.Scroll)).Children(func() {
		// 1. Full Theme Studio & Motion Preferences
		if sv.AppRef != nil {
			sv.AppRef.renderThemeStudioCard()
		}

		// 2. Browser & System-Wide Capture
		card.Card(func() {
			card.Header(
				icons.Link,
				"Browser & System-Wide Capture",
				"Connect browsers, terminals, scripts, and system clipboard directly to this Siphon instance",
				func() { badge.Status("BRIDGE READY", badge.ToneSuccess) },
			)

			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				input.Switch(autoInterceptSig, "Automatically take over large file downloads from connected browsers", nil)
				input.Switch(streamSniffSig, "Detect streaming media playlists (.m3u8) on visited pages", nil)
				input.Switch(sv.ClipWatchSig, "Watch system clipboard for copied download links and magnet URIs", nil)

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Margin(6, 0, 0, 0)).Children(func() {
					ui.Text("Control Endpoint: "+ipc.DefaultEndpoint()).
						Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					button.PrimarySM("Register Browser Host", func() {
						paths, err := bridge.WriteNativeHostManifests("", "")
						if err != nil || len(paths) == 0 {
							sv.Toast.Push("Registration Error", "Could not write browser host manifests", feedback.ToneDanger)
							return
						}
						installedPathsSig.Set(fmt.Sprintf("Registered %d browser host manifest(s): %s", len(paths), paths[0]))
						sv.Toast.Push("Browser Bridge Installed", fmt.Sprintf("Registered %d browser profile path(s)", len(paths)), feedback.ToneSuccess)
					})
				})

				ui.Dynamic(func() {
					msg := installedPathsSig.Get()
					if msg != "" {
						ui.Text(msg).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.LightDark(s.Hex("#059669"), s.Hex("#34d399"))))
					}
				})
			})
		})

		// 3. Bandwidth & Speed Control with Quick Presets
		card.Card(func() {
			card.Header(
				IconSliders,
				"Bandwidth & Speed Control",
				"Adjust the live global speed ceiling across all running downloads (0 MB/s = Unlimited)",
				nil,
			)
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					for _, presetMB := range []float64{0, 10, 25, 50, 100} {
						val := presetMB
						lbl := "Unlimited"
						if val > 0 {
							lbl = fmt.Sprintf("%.0f MB/s", val)
						}
						button.SecondarySM(lbl, func() {
							limitMBPS.Set(val)
							sv.Mgr.Limiter().SetLimitBPS(int64(val * 1024 * 1024))
							sv.Toast.Push("Speed Limit Updated", lbl, feedback.ToneAccent)
						})
					}
				})

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Slider(limitMBPS, 0, 200, 5, input.SliderOptions{})
					})
					ui.Dynamic(func() {
						mb := limitMBPS.Get()
						lbl := "Unlimited"
						if mb > 0 {
							lbl = fmt.Sprintf("%.0f MB/s", mb)
						}
						ui.Text(lbl).Style(s.Width(90), s.Font("monospace"), s.FontSize(11.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent))
					})
					button.PrimarySM("Apply Limit", func() {
						bps := int64(limitMBPS.Peek() * 1024 * 1024)
						sv.Mgr.Limiter().SetLimitBPS(bps)
						sv.Toast.Push("Speed Limit Updated", "Applied live bandwidth ceiling", feedback.ToneAccent)
					})
				})
			})
		})
	})
}
