// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"
	"math"
	"net/url"
	"strings"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/chart"
	"github.com/scriptk1d/nothing/dialog"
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

type transfersModule struct{}

func (m *transfersModule) ID() string { return "transfers" }

func (m *transfersModule) Register(k *wb.Kernel) error {
	filterSig := ui.NewSignal("all")

	// Contextual Left Sub-Navigation Sidebar: Queue Groups + Live Speed Waveform Card
	k.RegisterPanel(wb.PanelSpec{
		ID:            "panel.categories",
		ModuleID:      m.ID(),
		TitleKey:      "panel.categories",
		FallbackTitle: "Task Queue",
		Slot:          wb.SlotLeft,
		DefaultOpen:   true,
		Order:         10,
		Render: func(k *wb.Kernel) {
			sv, ok := wb.Use[*Services](k)
			if !ok {
				return
			}
			cats := []struct {
				Key      string
				LabelKey string
				Icon     *ui.SVG
			}{
				{"all", "transfers.cat.all", icons.Download},
				{"active", "transfers.cat.active", icons.Bolt},
				{"paused", "transfers.cat.paused", IconPause},
				{"completed", "transfers.cat.completed", icons.Check},
				{"torrents", "transfers.cat.torrents", IconMagnet},
				{"mirrors", "transfers.cat.mirrors", icons.Globe},
			}

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
				ui.Dynamic(func() {
					_ = sv.LangSig.Get()
					tasks := sv.TasksSig.Get()
					counts := countAllCategories(tasks)
					curFlt := filterSig.Get()
					rt := theme.ActiveRadiusTokens()
					ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
						for _, c := range cats {
							cat := c
							cnt := counts[cat.Key]
							on := curFlt == cat.Key

							bg := s.Transparent
							fg := s.Palette.TextMuted
							fw := s.Medium
							if on {
								bg = s.Palette.Accent.Alpha(0.14)
								fg = s.Palette.Accent
								fw = s.Semibold
							}

							ui.Row().Style(
								s.Width(s.Fill),
								s.Height(32),
								s.Padding(0, 10),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Radius(rt.MD),
								s.Background(bg),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(s.Palette.Accent.Alpha(0.08))),
							).OnClick(func() {
								filterSig.Set(cat.Key)
								openTransfersTab(k)
							}).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.Icon(cat.Icon).Style(s.Width(14), s.Height(14), s.Shrink(0), s.TextColor(fg))
									ui.Text(sv.T(cat.LabelKey)).Style(s.FontSize(11.5), s.FontWeight(fw), s.TextColor(fg))
								})
								if cnt > 0 {
									ui.Box().Style(
										s.Padding(1, 7),
										s.Radius(99),
										s.Background(s.Palette.Surface),
										s.BorderWidth(1),
										s.BorderColor(s.Palette.Border),
									).Children(func() {
										ui.Text(fmt.Sprintf("%d", cnt)).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(fg))
									})
								}
							})
						}
					})
				})

				// Live Speed Monitor Card with Smooth OKLab Area Sparkline
				ui.Dynamic(func() {
					_ = sv.LangSig.Get()
					_ = sv.TasksSig.Get()
					wave := sv.SpeedWaveSig.Get()
					rt := theme.ActiveRadiusTokens()
					act, spd, comp := sv.Mgr.AggregateTelemetry()
					spdColor := s.LightDark(s.Hex("#0284c7"), s.Hex("#38bdf8"))

					// Reuse recorded wave directly to avoid per-frame slice allocations; only synthesize on cold start.
					plotVals := wave
					maxV := 0.0
					for _, v := range wave {
						if v > maxV {
							maxV = v
						}
					}
					if maxV <= 0.001 && spd > 0 {
						plotVals = make([]float64, len(wave))
						curMB := float64(spd) / (1024.0 * 1024.0)
						for i := range plotVals {
							t := float64(i) / float64(max(1, len(plotVals)-1))
							plotVals[i] = curMB * (0.35 + 0.65*t)
						}
					}

					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(10, 12),
						s.Gap(6),
						s.Radius(rt.MD),
						s.Background(s.Palette.Background),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Text(sv.T("transfers.kpi.live_speed")).Style(s.Font("monospace"), s.FontSize(9.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
							lim := sv.Mgr.Limiter().LimitBPS()
							limTxt := sv.T("transfers.kpi.no_limit")
							if lim > 0 {
								limTxt = transfer.FormatRate(lim)
							}
							ui.Text(limTxt).Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.Accent))
						})

						ui.Text(transfer.FormatRate(spd)).Style(
							s.Font("monospace"),
							s.FontSize(16),
							s.FontWeight(s.Bold),
							s.TextColor(s.LightDark(s.Hex("#059669"), s.Hex("#34d399"))),
						)

						chart.Sparkline(plotVals, spdColor, chart.SparklineOptions{
							Height:      38,
							Smooth:      true,
							FillArea:    true,
							StrokeWidth: 1.8,
						})

						ui.Text(sv.T("transfers.kpi.summary", act, comp)).
							Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
					})
				})
			})
		},
	})

	// Bottom Dock Panel: Live 64-Cell Animated Segment Heatmap & Inspector
	k.RegisterPanel(wb.PanelSpec{
		ID:            "panel.segments",
		ModuleID:      m.ID(),
		TitleKey:      "panel.segments",
		FallbackTitle: "Segment & Connection Inspector",
		Slot:          wb.SlotBottom,
		DefaultOpen:   true,
		Order:         10,
		Render: func(k *wb.Kernel) {
			renderLiveSegmentMatrix(k)
		},
	})

	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.transfers",
		ModuleID:      m.ID(),
		FallbackTitle: "Transfers",
		FallbackDesc:  "High-speed multi-connection download queue",
		Order:         10,
		OnLaunch:      openTransfersTab,
	})

	wb.Provide[*ui.Signal[string]](k, filterSig)
	return nil
}

func openTransfersTab(k *wb.Kernel) {
	title := "Transfers"
	if sv, ok := wb.Use[*Services](k); ok {
		title = sv.TabTitle(TabTransfers)
	}
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabTransfers),
		Kind:      "workspace",
		ModuleID:  "transfers",
		Title:     ui.NewSignal(title),
		AccentHex: "#38bdf8",
		Closable:  false,
		Render:    renderTransfersWorkspace,
	})
}

func renderTransfersWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}
	filterSig, _ := wb.Use[*ui.Signal[string]](k)
	if filterSig == nil {
		filterSig = ui.NewSignal("all")
	}
	searchSig := sv.SearchQuerySig

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Gap(12),
	).Children(func() {
		// Top Filter & Batch Control Bar
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(10),
		).Children(func() {
			ui.Box().Style(s.Width(310)).Children(func() {
				input.Search(searchSig, input.SearchOptions{
					Placeholder: func() string { return sv.T("transfers.search_placeholder") },
					Height:      32,
				})
			})
			ui.Dynamic(func() {
				_ = sv.LangSig.Get()
				tasks := sv.TasksSig.Get()
				resumable, pausable, finished := 0, 0, 0
				for _, t := range tasks {
					switch t.State {
					case core.StatePaused, core.StateFailed, core.StateCanceled:
						resumable++
					case core.StateQueued, core.StateProbing, core.StateActive, core.StateVerifying:
						pausable++
					case core.StateCompleted:
						finished++
					}
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					button.Render(button.Options{
						Label:          sv.T("transfers.action.resume_all"),
						Variant:        button.VariantSecondary,
						Size:           button.SizeSM,
						Disabled:       resumable == 0,
						DisabledReason: sv.T("transfers.disabled.no_resumable"),
						OnClick: func() {
							sv.RunTaskAction(func() {
								for _, t := range sv.Mgr.List() {
									sv.Mgr.Resume(t.Spec.ID)
								}
							})
						},
					})
					button.Render(button.Options{
						Label:          sv.T("transfers.action.pause_all"),
						Variant:        button.VariantSecondary,
						Size:           button.SizeSM,
						Disabled:       pausable == 0,
						DisabledReason: sv.T("transfers.disabled.no_pausable"),
						OnClick: func() {
							sv.RunTaskAction(func() {
								for _, t := range sv.Mgr.List() {
									sv.Mgr.Pause(t.Spec.ID)
								}
							})
						},
					})
					button.Render(button.Options{
						Label:          sv.T("transfers.action.clear_finished"),
						Variant:        button.VariantSecondary,
						Size:           button.SizeSM,
						Disabled:       finished == 0,
						DisabledReason: sv.T("transfers.disabled.no_finished"),
						OnClick: func() {
							finCount := finished
							sv.RequestConfirmWithOption(
								sv.TPeek("transfers.confirm.clear_title"),
								sv.TPeek("transfers.confirm.clear_msg"),
								sv.TPeek("transfers.confirm.clear_impact", finCount),
								sv.TPeek("transfers.confirm.clear_impact_delete", finCount),
								sv.TPeek("transfers.confirm.clear_delete_files"),
								sv.TPeek("transfers.confirm.clear_btn"),
								false,
								dialog.SeverityWarning,
								func(deleteFiles bool) {
									sv.RunTaskAction(func() { sv.Mgr.ClearCompletedWithFiles(deleteFiles) })
								},
							)
						},
					})
				})
			})
		})

		// Spacious Tactile Task Card List
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(0),
			s.Grow(1),
			s.MinHeight(0),
			s.Gap(10),
			s.Overflow(s.Scroll),
		).Children(func() {
			ui.Dynamic(func() {
				_ = sv.LangSig.Get()
				tasks := sv.TasksSig.Get()
				flt := filterSig.Get()
				q := strings.ToLower(strings.TrimSpace(searchSig.Get()))
				selID := sv.SelectedTaskSig.Get()

				shown := 0
				for _, item := range tasks {
					t := item
					if !matchesCategoryFilter(t, flt) {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(t.ResolvedName+" "+t.Spec.URI), q) {
						continue
					}
					shown++
					renderModernTransferCard(sv, t, selID == t.Spec.ID)
				}
				if shown == 0 {
					card.Card(func() {
						feedback.EmptyState(
							icons.Download,
							sv.T("transfers.empty.queue_title"),
							sv.T("transfers.empty.queue_subtitle"),
							func() { button.Primary(sv.T("transfers.empty.add_btn"), func() { sv.NewDialogOpen.Set(true) }) },
						)
					})
				}
			})
		})
	})
}

func countAllCategories(tasks []core.TaskStatusSnapshot) map[string]int {
	c := map[string]int{"all": len(tasks)}
	for _, t := range tasks {
		switch t.State {
		case core.StateActive, core.StateProbing, core.StateVerifying:
			c["active"]++
		case core.StatePaused, core.StateQueued, core.StateFailed:
			c["paused"]++
		case core.StateCompleted:
			c["completed"]++
		}
		switch t.Spec.Protocol {
		case core.ProtocolBitTorrent:
			c["torrents"]++
		case core.ProtocolSiteMirror:
			c["mirrors"]++
		}
	}
	return c
}

func matchesCategoryFilter(t core.TaskStatusSnapshot, flt string) bool {
	switch flt {
	case "active":
		return t.State == core.StateActive || t.State == core.StateProbing || t.State == core.StateVerifying
	case "paused":
		return t.State == core.StatePaused || t.State == core.StateQueued || t.State == core.StateFailed
	case "completed":
		return t.State == core.StateCompleted
	case "torrents":
		return t.Spec.Protocol == core.ProtocolBitTorrent
	case "mirrors":
		return t.Spec.Protocol == core.ProtocolSiteMirror
	default:
		return true
	}
}

func statusBadgeFor(sv *Services, st core.TaskState) (string, badge.Tone) {
	switch st {
	case core.StateActive:
		return sv.T("transfers.status.downloading"), badge.ToneAccent
	case core.StateProbing:
		return sv.T("transfers.status.connecting"), badge.ToneAccent
	case core.StateVerifying:
		return sv.T("transfers.status.verifying"), badge.ToneAccent
	case core.StateCompleted:
		return sv.T("transfers.status.completed"), badge.ToneSuccess
	case core.StatePaused:
		return sv.T("transfers.status.paused"), badge.ToneWarning
	case core.StateFailed:
		return sv.T("transfers.status.failed"), badge.ToneDanger
	case core.StateCanceled:
		return sv.T("transfers.status.stopped"), badge.ToneNeutral
	default:
		return sv.T("transfers.status.waiting"), badge.ToneNeutral
	}
}

func hostLabelForURI(sv *Services, raw string) string {
	if strings.HasPrefix(strings.ToLower(raw), "magnet:") {
		return sv.T("transfers.host.swarm")
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Hostname()
	}
	return sv.T("transfers.host.direct")
}

func renderModernTransferCard(sv *Services, t core.TaskStatusSnapshot, selected bool) {
	rad := theme.ActiveRadiusTokens()
	fileIcon, kindKey, kindAccent := fileVisualForTask(t)
	kindTag := sv.T(kindKey)

	borderCol := s.Palette.Border
	cardBg := s.Palette.Surface
	borderW := float32(1)
	if selected {
		borderCol = s.Palette.Accent
		cardBg = s.LightDark(s.Hex("#ffffff"), s.Palette.Surface)
		borderW = 1.5
	}

	var pct float32
	if t.State == core.StateCompleted {
		pct = 100
	} else if t.BytesTotal > 0 {
		pct = float32(min(100.0, float64(t.BytesDone)/float64(t.BytesTotal)*100.0))
	}
	isActive := t.State == core.StateActive || t.State == core.StateProbing || t.State == core.StateVerifying
	effectsOn := sv.AppRef == nil || sv.AppRef.EffectsOnSig.Get()

	var etaText string
	if isActive && t.SpeedBPS > 0 && t.BytesTotal > t.BytesDone {
		sec := max(int64(1), (t.BytesTotal-t.BytesDone+t.SpeedBPS-1)/t.SpeedBPS)
		etaText = sv.T("transfers.eta_left", transfer.FormatETA(sec))
	} else if t.State == core.StateCompleted {
		etaText = fallbackStr(t.Detail, sv.T("transfers.saved_to_disk"))
	} else if t.ErrorMsg != "" {
		etaText = t.ErrorMsg
	} else {
		etaText = fallbackStr(t.Detail, sv.T("transfers.ready"))
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(12, 14),
		s.Gap(10),
		s.Radius(rad.LG),
		s.Background(cardBg),
		s.BorderWidth(borderW),
		s.BorderColor(borderCol),
		s.Shadow(s.BoxShadow{Y: 2, Blur: 10, Color: s.RGBA(0, 0, 0, 0.08)}),
		s.Cursor(s.CursorPointer),
		s.Hover(s.BorderColor(s.Palette.Accent)),
	).OnClick(func() {
		sv.SelectedTaskSig.Set(t.Spec.ID)
	}).Children(func() {
		// Top Row: File-Type Emblem + Title/Host + Speed & Icon Action Bar
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			// Left: Tinted 42x42 Icon Tile + File Name & Metadata Chips
			ui.Row().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Box().Style(
					s.Width(42),
					s.Height(42),
					s.Shrink(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Radius(max(rad.MD, 8)),
					s.Background(kindAccent.Alpha(0.14)),
					s.BorderWidth(1),
					s.BorderColor(kindAccent.Alpha(0.32)),
					s.TextColor(kindAccent),
				).Children(func() {
					ui.Icon(fileIcon).Style(s.Width(21), s.Height(21), s.Shrink(0))
				})

				ui.Column().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(t.ResolvedName).Style(
							s.FontSize(13),
							s.FontWeight(s.Semibold),
							s.TextColor(s.Palette.Text),
							s.SingleLine(true),
						)
						lbl, tone := statusBadgeFor(sv, t.State)
						badge.Status(lbl, tone)
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(kindTag+" · "+hostLabelForURI(sv, t.Spec.URI)).Style(
							s.FontSize(11),
							s.TextColor(s.Palette.TextMuted),
							s.SingleLine(true),
						)
						ui.Text("·  "+etaText).Style(
							s.FontSize(11),
							s.TextColor(s.Palette.TextMuted),
							s.SingleLine(true),
						)
					})
				})
			})

			// Right: Live Throughput Readout + Tactile Icon Controls
			ui.Row().Style(s.Align(s.Center), s.Gap(14), s.Shrink(0)).Children(func() {
				if isActive && t.SpeedBPS > 0 {
					ui.Column().Style(s.Align(s.End), s.Gap(1)).Children(func() {
						ui.Text(transfer.FormatRate(t.SpeedBPS)).Style(
							s.Font("monospace"),
							s.FontSize(13),
							s.FontWeight(s.Bold),
							s.TextColor(s.LightDark(s.Hex("#059669"), s.Hex("#34d399"))),
						)
						ui.Text(sv.T("transfers.streams", max(1, t.ActiveWorkers))).Style(
							s.Font("monospace"),
							s.FontSize(10),
							s.TextColor(s.Palette.TextMuted),
						)
					})
				}

				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					taskID := t.Spec.ID
					taskSnap := t
					if t.State == core.StateCompleted {
						cardIconActionBtn(sv.TPeek("transfers.action.open_file"), IconOpenExternal, s.Palette.Accent, rad.SM, func() {
							sv.OpenTaskFile(taskSnap)
						})
					}
					if t.DestPath != "" || t.Spec.SaveDir != "" {
						cardIconActionBtn(sv.TPeek("transfers.action.open_folder"), icons.Folder, s.Palette.Text, rad.SM, func() {
							sv.RevealTaskInFolder(taskSnap)
						})
					}
					if t.Spec.URI != "" {
						cardIconActionBtn(sv.TPeek("transfers.action.copy_link"), icons.Copy, s.Palette.TextMuted, rad.SM, func() {
							sv.CopyTextToClipboard(taskSnap.Spec.URI, sv.TPeek("transfers.toast.link_copied"))
						})
					}
					if isActive {
						cardIconActionBtn(sv.TPeek("transfers.tooltip.pause"), IconPause, s.Palette.Text, rad.SM, func() {
							sv.RunTaskAction(func() { sv.Mgr.Pause(taskID) })
						})
					} else if t.State == core.StatePaused || t.State == core.StateFailed || t.State == core.StateCanceled {
						cardIconActionBtn(sv.TPeek("transfers.tooltip.resume"), IconPlay, s.Palette.Accent, rad.SM, func() {
							sv.RunTaskAction(func() { sv.Mgr.Resume(taskID) })
						})
					}
					taskName := fallbackStr(t.ResolvedName, t.Spec.URI)
					if t.State != core.StateCompleted && t.State != core.StateCanceled {
						cardIconActionBtn(sv.TPeek("transfers.tooltip.cancel"), IconStop, s.LightDark(s.Hex("#dc2626"), s.Hex("#fb7185")), rad.SM, func() {
							sv.RequestConfirm(
								sv.TPeek("transfers.confirm.cancel_title"),
								sv.TPeek("transfers.confirm.cancel_msg", taskName),
								sv.TPeek("transfers.confirm.cancel_impact"),
								sv.TPeek("transfers.confirm.cancel_btn"),
								dialog.SeverityDanger,
								func() {
									sv.RunTaskAction(func() { sv.Mgr.Cancel(taskID) })
								},
							)
						})
					}
					cardIconActionBtn(sv.TPeek("transfers.tooltip.remove"), icons.Trash, s.Palette.TextMuted, rad.SM, func() {
						sv.RequestConfirmWithOption(
							sv.TPeek("transfers.confirm.remove_title"),
							sv.TPeek("transfers.confirm.remove_msg", taskName),
							sv.TPeek("transfers.confirm.remove_impact"),
							sv.TPeek("transfers.confirm.remove_impact_delete"),
							sv.TPeek("transfers.confirm.remove_delete_files"),
							sv.TPeek("transfers.confirm.remove_btn"),
							false,
							dialog.SeverityDanger,
							func(deleteFiles bool) {
								sv.RunTaskAction(func() { sv.Mgr.Remove(taskID, deleteFiles) })
							},
						)
					})
				})
			})
		})

		// Bottom Row: Fluid Gradient Progress Track with Specular Shimmer + Size Summary
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			trackBg := s.LightDark(s.Hex("#e2e8f0"), s.Hex("#17233a"))
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(7),
				s.Radius(99),
				s.Background(trackBg),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				if pct <= 0.1 || r.W < 4 {
					return
				}
				fillW := max(6, r.W*(pct/100.0))
				fromCol := s.Hex("#0ea5e9")
				toCol := s.Hex("#10b981")
				if t.State == core.StateCompleted {
					fromCol = s.Hex("#10b981")
					toCol = s.Hex("#34d399")
				} else if t.State == core.StateFailed {
					fromCol = s.Hex("#e11d48")
					toCol = s.Hex("#fb7185")
				} else if t.State == core.StatePaused {
					fromCol = s.Hex("#d97706")
					toCol = s.Hex("#fbbf24")
				}

				p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, ui.LinearGradient{
					From:  fromCol,
					To:    toCol,
					Angle: 90,
					Oklab: true,
				}, r.H*0.5)

				// Travelling specular highlight wave on active transfers
				if isActive && effectsOn && fillW > 24 {
					phase := float32(math.Mod(float64(p.Now().UnixMilli())/1100.0, 1.0))
					shimW := min(64.0, fillW*0.35)
					shimX := r.X + (fillW-shimW)*phase
					p.Fill(ui.Rect{X: shimX, Y: r.Y, W: shimW, H: r.H}, s.RGBA(255, 255, 255, 0.34), r.H*0.5)
				}
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				sizeStr := transfer.FormatBytes(t.BytesDone)
				if t.BytesTotal > 0 {
					sizeStr += " / " + transfer.FormatBytes(t.BytesTotal)
				}
				ui.Text(sizeStr).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))

				pctLabel := fmt.Sprintf("%.1f%%", pct)
				if t.StealCount > 0 {
					pctLabel = sv.T("transfers.dynamic_splits", t.StealCount, pct)
				}
				ui.Text(pctLabel).Style(s.Font("monospace"), s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			})
		})
	})
}

func cardIconActionBtn(label string, ic *ui.SVG, tint s.Color, rad float32, onClick func()) {
	ui.ButtonBase().Label(label).Tooltip(label).Style(
		s.Width(30),
		s.Height(28),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Radius(max(rad, 6)),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.TextColor(tint),
		s.Cursor(s.CursorPointer),
		s.Hover(s.BorderColor(s.Palette.Accent), s.Background(s.Palette.Accent.Alpha(0.12))),
	).OnClick(onClick).Children(func() {
		ui.Icon(ic).Style(s.Width(14), s.Height(14), s.Shrink(0))
	})
}

func renderLiveSegmentMatrix(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}
	ui.Dynamic(func() {
		_ = sv.LangSig.Get()
		_ = sv.TasksSig.Get()
		selID := sv.SelectedTaskSig.Get()
		snap, found := sv.Mgr.Get(selID)
		if !found {
			ui.Text(sv.T("inspector.select_hint")).
				Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
			return
		}

		rad := theme.ActiveRadiusTokens()
		isLight := sv.AppRef != nil && sv.AppRef.IsLightSig.Get()
		emptyCell := s.Hex("#17263f")
		if isLight {
			emptyCell = s.Hex("#dce4f0")
		}

		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(fmt.Sprintf("%s  ->  %s", snap.ResolvedName, snap.DestPath)).
					Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
				ui.Text(sv.T("inspector.streams_splits", snap.ActiveWorkers, snap.StealCount)).
					Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.Accent))
			})

			// 64-Cell Painter-Rendered Segment Heatmap with Breathing Glow on Active Cells
			buckets := snap.Buckets
			if len(buckets) == 0 {
				buckets = make([]core.BucketState, 64)
			}
			cellR := min(rad.SM, 4)
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(24),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				n := len(buckets)
				if n == 0 || r.W < 64 {
					return
				}
				gap := float32(2.5)
				cellW := max(2, (r.W-gap*float32(n-1))/float32(n))
				pulse := float32(1.0)
				if (sv.AppRef == nil || sv.AppRef.EffectsOnSig.Peek()) && !p.ReduceMotion() {
					pulse = float32(0.78 + 0.22*math.Sin(float64(p.Now().UnixMilli())/190.0))
				}

				for i, bState := range buckets {
					cx := r.X + float32(i)*(cellW+gap)
					col := emptyCell
					switch bState {
					case core.BucketCompleted:
						col = s.Hex("#10b981")
					case core.BucketStolen:
						col = s.Hex("#38bdf8").Alpha(pulse)
					case core.BucketActive:
						col = s.Hex("#0284c7").Alpha(pulse)
					}
					p.Fill(ui.Rect{X: cx, Y: r.Y, W: cellW, H: r.H}, col, cellR)
				}
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(16)).Children(func() {
					legendDot("#10b981", sv.T("inspector.legend.verified"), cellR)
					legendDot("#38bdf8", sv.T("inspector.legend.split"), cellR)
					legendDot("#0284c7", sv.T("inspector.legend.active"), cellR)
					if isLight {
						legendDot("#dce4f0", sv.T("inspector.legend.queued"), cellR)
					} else {
						legendDot("#17263f", sv.T("inspector.legend.queued"), cellR)
					}
				})

				hashingID := ""
				if sv.HashingTaskSig != nil {
					hashingID = sv.HashingTaskSig.Get()
				}
				if snap.ComputedSHA256 != "" {
					sum := snap.ComputedSHA256
					short := sum
					if len(sum) > 20 {
						short = sum[:12] + "..." + sum[len(sum)-8:]
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text("SHA-256: "+short).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Hex("#10b981")))
						button.SecondarySM(sv.T("inspector.copy_sha256"), func() {
							sv.CopyTextToClipboard(sum, sv.TPeek("inspector.sha256_copied"))
						})
					})
				} else if snap.State == core.StateCompleted && snap.Spec.Protocol != core.ProtocolSiteMirror {
					tid := snap.Spec.ID
					button.Render(button.Options{
						Label:        sv.T("inspector.compute_sha256"),
						LoadingLabel: sv.T("inspector.computing_sha256"),
						Loading:      hashingID == tid,
						Size:         button.SizeSM,
						Variant:      button.VariantSecondary,
						OnClick: func() {
							sv.ComputeTaskSHA256Async(tid)
						},
					})
				}
			})
		})
	})
}

func legendDot(hexCol, label string, r float32) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Box().Style(s.Width(10), s.Height(10), s.Radius(r), s.Background(s.Hex(hexCol)))
		ui.Text(label).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
	})
}
