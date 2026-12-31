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
	"github.com/scriptk1d/nothing/theme"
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
	title := "Swarms & Torrents"
	if sv, ok := wb.Use[*Services](k); ok {
		title = sv.TabTitle(TabBitTorrent)
	}
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabBitTorrent),
		Kind:      "workspace",
		ModuleID:  "torrents",
		Title:     ui.NewSignal(title),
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
	selRevSig := ui.NewSignal(0)

	inspectNow := func() {
		raw := uriSig.Peek()
		if raw == "" {
			sv.Toast.Push(sv.TPeek("torrents.inspector.empty_title"), sv.TPeek("torrents.inspector.empty_msg"), feedback.ToneWarning)
			return
		}
		if sv.TorrentInspectingSig.Peek() {
			return
		}
		gen := sv.BeginTorrentInspect()
		sv.TorrentInspectingSig.Set(true)
		go func(reqGen uint64, target string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			m, err := sv.BT.Inspect(ctx, target)
			if err != nil {
				sv.DeliverTorrentInspectFor(reqGen, target, nil, err.Error())
				return
			}
			sv.DeliverTorrentInspectFor(reqGen, target, &m, "")
		}(gen, raw)
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(12), s.Overflow(s.Scroll)).Children(func() {
		ui.Dynamic(func() {
			_ = sv.LangSig.Get()
			card.Card(func() {
				card.Header(
					icons.Peers,
					sv.T("torrents.inspector.title"),
					sv.T("torrents.inspector.desc"),
					nil,
				)
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Text(uriSig, input.TextOptions{
							Placeholder: sv.T("torrents.inspector.placeholder"),
							Clearable:   true,
						})
					})
					button.Secondary(sv.T("modal.add.browse_torrent"), func() {
						sv.PickTorrentFiles(sv.TPeek("picker.select_torrent"), false, func(paths []string) {
							if len(paths) > 0 {
								uriSig.Set(paths[0])
								inspectNow()
							}
						})
					})
					ui.Dynamic(func() {
						inspecting := sv.TorrentInspectingSig.Get()
						emptyURI := strings.TrimSpace(uriSig.Get()) == ""
						_ = selRevSig.Get()
						curMeta := metaSig.Get()
						zeroSelected := false
						if curMeta != nil && len(curMeta.Files) > 0 {
							selCount := 0
							for _, f := range curMeta.Files {
								if f.Selected {
									selCount++
								}
							}
							zeroSelected = selCount == 0
						}
						startDisabledReason := sv.T("torrents.inspector.disabled_empty")
						if !emptyURI && zeroSelected {
							startDisabledReason = sv.T("torrents.inspector.disabled_no_files")
						}
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							button.Render(button.Options{
								Label:          sv.T("torrents.inspector.btn"),
								LoadingLabel:   sv.T("torrents.inspector.loading"),
								LoadingTooltip: sv.T("torrents.inspector.loading_tip"),
								Loading:        inspecting,
								Disabled:       emptyURI,
								DisabledReason: sv.T("torrents.inspector.disabled_empty"),
								Variant:        button.VariantSecondary,
								OnClick:        inspectNow,
							})
							button.Render(button.Options{
								Label:          sv.T("torrents.inspector.start"),
								Disabled:       emptyURI || zeroSelected,
								DisabledReason: startDisabledReason,
								Variant:        button.VariantPrimary,
								OnClick: func() {
									var selected []int
									if cm := metaSig.Peek(); cm != nil {
										for idx, f := range cm.Files {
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
										sv.Toast.Push(sv.TPeek("torrents.inspector.add_failed"), err.Error(), feedback.ToneDanger)
										return
									}
									sv.SelectedTaskSig.Set(snap.Spec.ID)
									sv.RefreshTasks()
									openTransfersTab(k)
									sv.Toast.Push(sv.TPeek("torrents.inspector.added"), snap.ResolvedName, feedback.ToneSuccess)
								},
							})
						})
					})
				})
			})

			ui.Dynamic(func() {
				meta := metaSig.Get()
				_ = selRevSig.Get()
				if meta == nil {
					return
				}
				var selFiles int
				var selBytes int64
				for _, f := range meta.Files {
					if f.Selected {
						selFiles++
						selBytes += f.Length
					}
				}

				card.Card(func() {
					card.Header(icons.Database, meta.Name, sv.T("torrents.meta.subtitle"), func() {
						badge.Pill(sv.T("torrents.meta.badge", len(meta.Trackers), len(meta.WebSeeds)), badge.ToneAccent)
					})

					ui.Row().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
						infoMetric(sv.T("torrents.meta.hash"), fallbackStr(meta.InfoHashV1, "--"))
						infoMetric(sv.T("torrents.meta.total_size"), transfer.FormatBytes(meta.TotalBytes))
						infoMetric(sv.T("torrents.meta.pieces"), fmt.Sprintf("%d (%s)", meta.PieceCount, transfer.FormatBytes(meta.PieceLength)))
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Margin(6, 0, 2, 0)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(sv.T("torrents.meta.included_files")).Style(s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
							badge.Pill(
								sv.T("torrents.selected_summary", selFiles, len(meta.Files), transfer.FormatBytes(selBytes)),
								badge.ToneNeutral,
							)
						})
						if len(meta.Files) > 1 {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								button.SecondarySM(sv.T("torrents.select_all"), func() {
									for i := range meta.Files {
										meta.Files[i].Selected = true
									}
									selRevSig.Set(selRevSig.Peek() + 1)
								})
								button.SecondarySM(sv.T("torrents.deselect_all"), func() {
									for i := range meta.Files {
										meta.Files[i].Selected = false
									}
									selRevSig.Set(selRevSig.Peek() + 1)
								})
								button.SecondarySM(sv.T("torrents.media_only"), func() {
									for i := range meta.Files {
										cat := core.InferCategorySubdir(core.ProtocolSegmentedHTTP, meta.Files[i].Path)
										meta.Files[i].Selected = cat == "Videos" || cat == "Audio" || cat == "Archives"
									}
									selRevSig.Set(selRevSig.Peek() + 1)
								})
							})
						}
					})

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
								selRevSig.Set(selRevSig.Peek() + 1)
							})
							ui.Text(transfer.FormatBytes(fEntry.Length)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						})
					}
				})
			})

			// Custom Extra Trackers Pool Card
			if sv.ExtraTrackersSig != nil {
				card.Card(func() {
					card.Header(
						icons.Globe,
						sv.T("torrents.trackers.title"),
						sv.T("torrents.trackers.desc"),
						func() {
							ui.Dynamic(func() {
								_ = sv.ExtraTrackersSig.Get()
								n := 0
								if sv.BT != nil {
									n = len(sv.BT.ExtraTrackers())
								}
								badge.Pill(sv.T("torrents.trackers.custom_badge", n), badge.ToneAccent)
							})
						},
					)
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						ui.TextArea(sv.ExtraTrackersSig).
							Placeholder(sv.T("torrents.trackers.placeholder")).
							Style(
								s.Width(s.Fill),
								s.Height(82),
								s.Padding(8, 10),
								s.Radius(theme.ActiveRadiusTokens().MD),
								s.Background(s.Palette.Background),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border),
								s.TextColor(s.Palette.Text),
							)
						ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
							button.PrimarySM(sv.T("torrents.trackers.save"), func() {
								raw := sv.ExtraTrackersSig.Peek()
								if sv.BT != nil {
									sv.BT.SetExtraTrackers(strings.Split(raw, "\n"))
								}
								if sv.AppRef != nil {
									sv.AppRef.saveAppearance()
								}
								n := 0
								if sv.BT != nil {
									n = len(sv.BT.ExtraTrackers())
								}
								sv.ExtraTrackersSig.Set(raw)
								sv.Toast.Push(sv.TPeek("torrents.trackers.saved"), sv.TPeek("torrents.trackers.active_msg", n), feedback.ToneSuccess)
							})
						})
					})
				})
			}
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
