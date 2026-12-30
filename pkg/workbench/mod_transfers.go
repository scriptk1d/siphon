// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"
	"strings"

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

type transfersModule struct{}

func (m *transfersModule) ID() string { return "transfers" }

func (m *transfersModule) Register(k *wb.Kernel) error {
	filterSig := ui.NewSignal("all")

	// Left Sidebar Panel: Unified Queue Categories & Quick Telemetry
	k.RegisterPanel(wb.PanelSpec{
		ID:            "panel.categories",
		ModuleID:      m.ID(),
		FallbackTitle: "Categories",
		Slot:          wb.SlotLeft,
		DefaultOpen:   true,
		Order:         10,
		Render: func(k *wb.Kernel) {
			sv, ok := wb.Use[*Services](k)
			if !ok {
				return
			}
			cats := []struct {
				Key   string
				Label string
			}{
				{"all", "All Downloads"},
				{"active", "Active"},
				{"completed", "Completed"},
				{"torrents", "Torrents & Magnets"},
				{"mirrors", "Offline Websites"},
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				for _, c := range cats {
					cat := c
					ui.Dynamic(func() {
						on := filterSig.Get() == cat.Key
						bg := s.Transparent
						fg := s.Palette.TextMuted
						if on {
							bg = s.Palette.Accent.Alpha(0.16)
							fg = s.Palette.Accent
						}
						ui.Button(cat.Label).Style(
							s.Width(s.Fill),
							s.Height(28),
							s.Padding(0, 10),
							s.Radius(0),
							s.Justify(s.Start),
							s.FontSize(11.5),
							s.FontWeight(s.Medium),
							s.Background(bg),
							s.TextColor(fg),
							s.Cursor(s.CursorPointer),
						).OnClick(func() {
							filterSig.Set(cat.Key)
							openTransfersTab(k)
						})
					})
				}

				ui.Box().Style(
					s.Width(s.Fill),
					s.Margin(10, 0, 0, 0),
					s.Padding(10),
					s.Background(s.Palette.Background),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
				).Children(func() {
					ui.Dynamic(func() {
						list := sv.TasksSig.Get()
						act, spd, comp := sv.Mgr.AggregateTelemetry()
						ui.Column().Style(s.Gap(4)).Children(func() {
							ui.Text("QUEUE SUMMARY").Style(s.Font("monospace"), s.FontSize(9.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
							ui.Text(fmt.Sprintf("Total Jobs: %d", len(list))).Style(s.FontSize(11), s.TextColor(s.Palette.Text))
							ui.Text(fmt.Sprintf("Active: %d · Done: %d", act, comp)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
							ui.Text("Speed: "+transfer.FormatRate(spd)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Hex("#34d399")))
						})
					})
				})
			})
		},
	})

	// Bottom Dock Panel: Live 64-Cell Segment Map & Connection Inspector
	k.RegisterPanel(wb.PanelSpec{
		ID:            "panel.segments",
		ModuleID:      m.ID(),
		FallbackTitle: "Live Segment Map",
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

	// Store category filter signal for the Transfers tab view.
	wb.Provide[*ui.Signal[string]](k, filterSig)
	return nil
}

func openTransfersTab(k *wb.Kernel) {
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabTransfers),
		Kind:      "workspace",
		ModuleID:  "transfers",
		Title:     ui.NewSignal("Transfers"),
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
	searchSig := ui.NewSignal("")

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Gap(10),
	).Children(func() {
		// Action & Search Toolbar
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(10),
		).Children(func() {
			ui.Box().Style(s.Width(280)).Children(func() {
				input.Search(searchSig, input.SearchOptions{
					Placeholder: func() string { return "Filter downloads by file name or domain..." },
					Height:      28,
				})
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				button.PrimarySM("+ Add Link", func() { sv.NewDialogOpen.Set(true) })
				button.SecondarySM("Pause All", func() {
					for _, t := range sv.Mgr.List() {
						sv.Mgr.Pause(t.Spec.ID)
					}
					sv.RefreshTasks()
				})
				button.SecondarySM("Resume All", func() {
					for _, t := range sv.Mgr.List() {
						sv.Mgr.Resume(t.Spec.ID)
					}
					sv.RefreshTasks()
				})
			})
		})

		// Table Header Row (Strict Column Alignment)
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(28),
			s.Padding(0, 10),
			s.Align(s.Center),
			s.Gap(10),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Text("FILE / SOURCE").Style(s.Width(0), s.Grow(4), s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
			ui.Text("TYPE").Style(s.Width(84), s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
			ui.Text("PROGRESS").Style(s.Width(0), s.Grow(3), s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
			ui.Text("RATE / SIZE").Style(s.Width(154), s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
			ui.Text("STATUS").Style(s.Width(86), s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
			ui.Text("ACTIONS").Style(s.Width(132), s.Font("monospace"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
		})

		// Scrollable Transfer Rows
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(0),
			s.Grow(1),
			s.MinHeight(0),
			s.Gap(4),
			s.Overflow(s.Scroll),
		).Children(func() {
			ui.Dynamic(func() {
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
					renderTransferRow(sv, t, selID == t.Spec.ID)
				}
				if shown == 0 {
					card.Card(func() {
						feedback.EmptyState(
							icons.Download,
							"No downloads in this view",
							"Click + New Download, drop a link into Quick Drop Zone, or capture directly from your browser.",
							func() { button.PrimarySM("+ New Download", func() { sv.NewDialogOpen.Set(true) }) },
						)
					})
				}
			})
		})
	})
}

func matchesCategoryFilter(t core.TaskStatusSnapshot, flt string) bool {
	switch flt {
	case "active":
		return t.State == core.StateActive || t.State == core.StateProbing || t.State == core.StateVerifying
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

func protocolLabel(kind core.ProtocolKind) string {
	switch kind {
	case core.ProtocolBitTorrent:
		return "TORRENT"
	case core.ProtocolSiteMirror:
		return "MIRROR"
	case core.ProtocolStreamMux:
		return "STREAM"
	default:
		return "DIRECT"
	}
}

func statusBadgeFor(st core.TaskState) (string, badge.Tone) {
	switch st {
	case core.StateActive, core.StateProbing, core.StateVerifying:
		return strings.ToUpper(string(st)), badge.ToneAccent
	case core.StateCompleted:
		return "DONE", badge.ToneSuccess
	case core.StatePaused:
		return "PAUSED", badge.ToneWarning
	case core.StateFailed:
		return "FAILED", badge.ToneDanger
	case core.StateCanceled:
		return "CANCELED", badge.ToneNeutral
	default:
		return "QUEUED", badge.ToneNeutral
	}
}

func renderTransferRow(sv *Services, t core.TaskStatusSnapshot, selected bool) {
	bc := s.Palette.Border
	bg := s.Palette.Surface
	if selected {
		bc = s.Palette.Accent
		bg = s.Palette.Accent.Alpha(0.08)
	}

	var pct float32
	if t.State == core.StateCompleted {
		pct = 100
	} else if t.BytesTotal > 0 {
		pct = float32(float64(t.BytesDone) / float64(t.BytesTotal) * 100.0)
	}

	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(8, 10),
		s.Align(s.Center),
		s.Gap(10),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bc),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		sv.SelectedTaskSig.Set(t.Spec.ID)
	}).Children(func() {
		// Col 1: File & Source URI
		ui.Column().Style(s.Width(0), s.Grow(4), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t.ResolvedName).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
			sub := t.Spec.URI
			if t.Detail != "" {
				sub = t.Detail + " · " + t.Spec.URI
			}
			if t.ErrorMsg != "" {
				sub = t.ErrorMsg
			}
			ui.Text(sub).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})

		// Col 2: Protocol Kind
		ui.Box().Style(s.Width(84)).Children(func() {
			badge.Pill(protocolLabel(t.Spec.Protocol), badge.ToneNeutral)
		})

		// Col 3: Progress Bar
		ui.Column().Style(s.Width(0), s.Grow(3), s.Gap(3)).Children(func() {
			tone := feedback.ToneAccent
			if t.State == core.StateCompleted {
				tone = feedback.ToneSuccess
			} else if t.State == core.StateFailed {
				tone = feedback.ToneDanger
			}
			feedback.Progress(pct, tone, fmt.Sprintf("%.1f%%", pct))
		})

		// Col 4: Rate & Size
		ui.Column().Style(s.Width(154), s.Gap(2)).Children(func() {
			rateStr := transfer.FormatRate(t.SpeedBPS)
			if t.SpeedBPS <= 0 {
				rateStr = "--"
			}
			ui.Text(rateStr).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Hex("#34d399")), s.SingleLine(true))
			sizeStr := transfer.FormatBytes(t.BytesDone)
			if t.BytesTotal > 0 {
				sizeStr += " / " + transfer.FormatBytes(t.BytesTotal)
			}
			ui.Text(sizeStr).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})

		// Col 5: Status Badge
		ui.Box().Style(s.Width(86)).Children(func() {
			lbl, tone := statusBadgeFor(t.State)
			badge.Status(lbl, tone)
		})

		// Col 6: Unified Row Controls
		ui.Row().Style(s.Width(132), s.Align(s.Center), s.Gap(4)).Children(func() {
			if t.State == core.StateActive || t.State == core.StateProbing {
				button.SecondarySM("Pause", func() {
					sv.Mgr.Pause(t.Spec.ID)
					sv.RefreshTasks()
				})
			} else if t.State == core.StatePaused || t.State == core.StateFailed || t.State == core.StateCanceled {
				button.PrimarySM("Resume", func() {
					sv.Mgr.Resume(t.Spec.ID)
					sv.RefreshTasks()
				})
			}
			if t.State != core.StateCompleted && t.State != core.StateCanceled {
				button.DangerSM("Cancel", func() {
					sv.Mgr.Cancel(t.Spec.ID)
					sv.RefreshTasks()
				})
			}
		})
	})
}

func renderLiveSegmentMatrix(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}
	ui.Dynamic(func() {
		_ = sv.TasksSig.Get()
		selID := sv.SelectedTaskSig.Get()
		snap, found := sv.Mgr.Get(selID)
		if !found {
			ui.Text("Select a download above to inspect its live multi-connection segment map and save path.").
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(fmt.Sprintf("%s  ->  %s", snap.ResolvedName, snap.DestPath)).
					Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
				ui.Text(fmt.Sprintf("Connections: %d · Dynamic Splits: %d", snap.ActiveWorkers, snap.StealCount)).
					Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Hex("#38bdf8")))
			})

			// 64-Cell 0px Sharp Industrial Segment Bitmap
			buckets := snap.Buckets
			if len(buckets) == 0 {
				buckets = make([]core.BucketState, 64)
			}
			ui.Row().Style(s.Width(s.Fill), s.Height(22), s.Gap(2)).Children(func() {
				for _, bState := range buckets {
					col := s.Hex("#132238")
					switch bState {
					case core.BucketCompleted:
						col = s.Hex("#10b981")
					case core.BucketStolen:
						col = s.Hex("#38bdf8")
					case core.BucketActive:
						col = s.Hex("#0284c7")
					}
					ui.Box().Style(
						s.Width(0),
						s.Grow(1),
						s.Height(s.Fill),
						s.Radius(0),
						s.Background(col),
					)
				}
			})

			// Legend Row
			ui.Row().Style(s.Align(s.Center), s.Gap(14)).Children(func() {
				legendItem("#10b981", "Completed Segment")
				legendItem("#38bdf8", "Split & Accelerated")
				legendItem("#0284c7", "Downloading")
				legendItem("#132238", "Remaining")
			})
		})
	})
}

func legendItem(hexCol, label string) {
	ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
		ui.Box().Style(s.Width(10), s.Height(10), s.Radius(0), s.Background(s.Hex(hexCol)))
		ui.Text(label).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
	})
}
