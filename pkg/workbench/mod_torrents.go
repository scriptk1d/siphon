// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/transfer"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"

	"github.com/scriptk1d/siphon/pkg/core"
)

type torrentsModule struct{}

func (m *torrentsModule) ID() string { return "torrents" }

func (m *torrentsModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.torrents",
		ModuleID:      m.ID(),
		FallbackTitle: "Swarms & Torrents",
		FallbackDesc:  "Magnet link resolver and selective torrent file tree",
		Order:         20,
		OnLaunch:      openTorrentsTab,
	})
	return nil
}

func openTorrentsTab(k *wb.Kernel) {
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabBitTorrent),
		Kind:      "workspace",
		ModuleID:  "torrents",
		Title:     ui.NewSignal("Swarms & Torrents"),
		AccentHex: "#10b981",
		Closable:  true,
		Render:    renderTorrentsWorkspace,
	})
}

func renderTorrentsWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}

	uriSig := sv.TorrentURISig
	metaSig := sv.TorrentMetaSig

	inspectNow := func() {
		raw := uriSig.Peek()
		if raw == "" {
			sv.Toast.Push("Empty Input", "Paste a magnet link or .torrent file path first", feedback.ToneWarning)
			return
		}
		if sv.TorrentInspectingSig.Peek() {
			return
		}
		sv.TorrentInspectingSig.Set(true)
		go func(target string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			m, err := sv.BT.Inspect(ctx, target)
			if err != nil {
				sv.DeliverTorrentInspect(nil, err.Error())
				return
			}
			sv.DeliverTorrentInspect(&m, "")
		}(raw)
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(12), s.Overflow(s.Scroll)).Children(func() {
		card.Card(func() {
			card.Header(
				icons.Peers,
				"Magnet Link & Torrent File Inspector",
				"Parse magnet links or local .torrent files, review trackers and WebSeeds, and choose individual files before downloading",
				nil,
			)
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					input.Text(uriSig, input.TextOptions{
						Placeholder: "Paste magnet:?xt=urn:btih:... or choose a .torrent file",
						Clearable:   true,
					})
				})
				button.Secondary("Browse .torrent...", func() {
					sv.PickTorrentFiles("Select Torrent File", false, func(paths []string) {
						if len(paths) > 0 {
							uriSig.Set(paths[0])
							inspectNow()
						}
					})
				})
				ui.Dynamic(func() {
					inspecting := sv.TorrentInspectingSig.Get()
					emptyURI := strings.TrimSpace(uriSig.Get()) == ""
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						button.Render(button.Options{
							Label:          "Inspect Metadata",
							LoadingLabel:   "Inspecting...",
							LoadingTooltip: "Resolving torrent or magnet metadata...",
							Loading:        inspecting,
							Disabled:       emptyURI,
							DisabledReason: "Paste a magnet URI or select a .torrent file first",
							Variant:        button.VariantSecondary,
							OnClick:        inspectNow,
						})
						button.Render(button.Options{
							Label:          "Start Swarm Download",
							Disabled:       emptyURI,
							DisabledReason: "Paste a magnet URI or select a .torrent file first",
							Variant:        button.VariantPrimary,
							OnClick: func() {
								var selected []int
								if curMeta := metaSig.Peek(); curMeta != nil {
									for idx, f := range curMeta.Files {
										if f.Selected {
											selected = append(selected, idx)
										}
									}
								}
								snap, err := sv.Mgr.Submit(core.TaskSpec{
									URI:           uriSig.Peek(),
									Protocol:      core.ProtocolBitTorrent,
									SelectedFiles: selected,
								})
								if err != nil {
									sv.Toast.Push("Failed to Add Swarm", err.Error(), feedback.ToneDanger)
									return
								}
								sv.SelectedTaskSig.Set(snap.Spec.ID)
								sv.RefreshTasks()
								openTransfersTab(k)
								sv.Toast.Push("Swarm Added", snap.ResolvedName, feedback.ToneSuccess)
							},
						})
					})
				})
			})
		})

		ui.Dynamic(func() {
			meta := metaSig.Get()
			if meta == nil {
				return
			}
			card.Card(func() {
				card.Header(icons.Database, meta.Name, "Parsed Bundle Metadata & Selective File Priority", func() {
					badge.Pill(fmt.Sprintf("%d Trackers · %d WebSeeds", len(meta.Trackers), len(meta.WebSeeds)), badge.ToneAccent)
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
					infoMetric("HASH (V1)", fallbackStr(meta.InfoHashV1, "--"))
					infoMetric("TOTAL SIZE", transfer.FormatBytes(meta.TotalBytes))
					infoMetric("PIECES", fmt.Sprintf("%d (%s)", meta.PieceCount, transfer.FormatBytes(meta.PieceLength)))
				})

				ui.Text("INCLUDED FILES").Style(s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted), s.Margin(6, 0, 0, 0))
				for idx := range meta.Files {
					fileIdx := idx
					fEntry := meta.Files[fileIdx]
					chk := ui.NewSignal(fEntry.Selected)
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(6, 10),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Background(s.Palette.Background),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
					).Children(func() {
						input.Checkbox(chk, fEntry.Path, func(checked bool) {
							meta.Files[fileIdx].Selected = checked
						})
						ui.Text(transfer.FormatBytes(fEntry.Length)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					})
				}
			})
		})
	})
}

func infoMetric(label, value string) {
	ui.Column().Style(
		s.Width(0),
		s.Grow(1),
		s.Padding(8, 10),
		s.Gap(2),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Text(label).Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.TextMuted))
		ui.Text(value).Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
	})
}

func fallbackStr(v, fb string) string {
	if v == "" {
		return fb
	}
	return v
}
