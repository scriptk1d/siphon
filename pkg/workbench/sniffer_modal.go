// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"
	"strings"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/transfer"
	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

// AttachIPCServer connects the live local IPC server to the Workbench so browser capture settings
// stay synchronized and newly sniffed webpage resources appear immediately in the UI.
func (a *App) AttachIPCServer(srv *ipc.Server) {
	if a == nil || a.Svc == nil || srv == nil {
		return
	}
	a.Svc.IPCServer = srv
	a.Svc.SyncCaptureConfig()
	a.Svc.RefreshSniffedResources()
	srv.SetSniffedHandler(func() {
		a.Svc.EnqueueUI(func() {
			a.Svc.RefreshSniffedResources()
		})
	})
}

// SyncCaptureConfig pushes the current Workbench capture toggles and minimum size threshold to the IPC server.
func (sv *Services) SyncCaptureConfig() {
	if sv == nil || sv.IPCServer == nil {
		return
	}
	minMB := int64(1)
	if sv.MinInterceptMBSig != nil {
		minMB = int64(sv.MinInterceptMBSig.Peek())
		if minMB < 0 {
			minMB = 0
		}
	}
	sv.IPCServer.SetCaptureConfig(ipc.CaptureConfig{
		AutoIntercept:     sv.AutoInterceptSig != nil && sv.AutoInterceptSig.Peek(),
		StreamSniff:       sv.StreamSniffSig != nil && sv.StreamSniffSig.Peek(),
		MinInterceptBytes: minMB * 1024 * 1024,
	})
}

// RefreshSniffedResources reloads the sniffed webpage resource list from the local IPC server.
func (sv *Services) RefreshSniffedResources() {
	if sv == nil || sv.SniffedResourcesSig == nil || sv.IPCServer == nil {
		return
	}
	sv.SniffedResourcesSig.Set(sv.IPCServer.ListSniffedResources())
}

// SubmitSniffedResource hands off any captured browser session cookies/headers and queues the resource for download.
func (sv *Services) SubmitSniffedResource(res ipc.SniffedResource) error {
	if sv == nil || sv.Mgr == nil || strings.TrimSpace(res.URL) == "" {
		return nil
	}
	if sv.Vault != nil && (res.Cookie != "" || res.Referer != "" || len(res.Headers) > 0) {
		sv.Vault.HandoffSession(authvault.EphemeralBrowserSession{
			OriginURL: res.URL,
			Referer:   res.Referer,
			UserAgent: res.UserAgent,
			Cookie:    res.Cookie,
			Headers:   res.Headers,
		})
	}
	_, err := sv.Mgr.Submit(core.TaskSpec{
		URI:           res.URL,
		FileName:      res.FileName,
		EphemeralHdrs: res.Headers,
	})
	if err == nil {
		sv.MarkForceDirty()
	}
	return err
}

func (a *App) renderSnifferPill() {
	ui.Dynamic(func() {
		items := a.Svc.SniffedResourcesSig.Get()
		lbl := a.Svc.T("topbar.sniffer")
		if len(items) > 0 {
			lbl = fmt.Sprintf("%s (%d)", lbl, len(items))
		}
		rt := theme.ActiveRadiusTokens()
		fg := s.Palette.TextMuted
		bg := s.Palette.Surface
		if len(items) > 0 {
			fg = s.Palette.Accent
			bg = s.Palette.Accent.Alpha(0.12)
		}
		ui.Row().Style(
			s.Height(24),
			s.Padding(0, 8),
			s.Align(s.Center),
			s.Gap(5),
			s.Radius(rt.SM),
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Cursor(s.CursorPointer),
			s.Hover(s.BorderColor(s.Palette.Accent)),
		).OnClick(func() {
			a.Svc.RefreshSniffedResources()
			a.Svc.SnifferDialogOpen.Set(true)
		}).Children(func() {
			ui.Icon(icons.Globe).Style(s.Width(13), s.Height(13), s.Shrink(0), s.TextColor(fg))
			ui.Text(lbl).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(fg))
		})
	})
}

func (a *App) renderSnifferModal() {
	ui.Dynamic(func() {
		if !a.Svc.SnifferDialogOpen.Get() {
			return
		}
		items := a.Svc.SniffedResourcesSig.Get()
		dialog.Render(dialog.Config{
			Open:     a.Svc.SnifferDialogOpen,
			Title:    a.Svc.T("sniffer.modal.title"),
			Subtitle: a.Svc.T("sniffer.modal.subtitle"),
			Width:    660,
			Body: func() {
				if len(items) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24, 16), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(icons.Globe).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
						ui.Text(a.Svc.T("sniffer.modal.empty")).Style(
							s.FontSize(12),
							s.TextColor(s.Palette.TextMuted),
						)
					})
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.MaxHeight(360), s.Gap(8), s.Overflow(s.Scroll)).Children(func() {
					for _, it := range items {
						res := it
						rt := theme.ActiveRadiusTokens()
						tone := badge.ToneAccent
						switch res.Kind {
						case "stream":
							tone = badge.ToneWarning
						case "audio":
							tone = badge.ToneSuccess
						case "archive", "document":
							tone = badge.ToneNeutral
						}
						ui.Row().Style(
							s.Width(s.Fill),
							s.Padding(10, 12),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(10),
							s.Radius(rt.MD),
							s.Background(s.Palette.Surface),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.Border),
						).Children(func() {
							ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(3)).Children(func() {
								name := res.FileName
								if strings.TrimSpace(name) == "" {
									name = res.URL
								}
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									badge.Pill(strings.ToUpper(res.Kind), tone)
									ui.Text(name).Style(
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(s.Palette.Text),
										s.SingleLine(true),
									)
								})
								meta := res.URL
								if res.SizeBytes > 0 {
									meta = transfer.FormatBytes(res.SizeBytes) + " · " + meta
								}
								if res.PageTitle != "" {
									meta = res.PageTitle + " · " + meta
								}
								ui.Text(meta).Style(
									s.Font("monospace"),
									s.FontSize(10.5),
									s.TextColor(s.Palette.TextMuted),
									s.SingleLine(true),
								)
							})
							button.PrimarySM(a.Svc.T("sniffer.modal.grab"), func() {
								if err := a.Svc.SubmitSniffedResource(res); err != nil {
									a.Svc.Toast.Push(a.Svc.TPeek("toast.download_error"), err.Error(), feedback.ToneDanger)
									return
								}
								a.Svc.Toast.Push(a.Svc.TPeek("sniffer.modal.queued"), res.FileName, feedback.ToneSuccess)
							})
						})
					}
				})
			},
			Footer: func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
					button.SecondarySM(a.Svc.T("sniffer.modal.clear"), func() {
						if a.Svc.IPCServer != nil {
							a.Svc.IPCServer.ClearSniffedResources()
						}
						a.Svc.SniffedResourcesSig.Set(nil)
					})
					ui.Row().Style(s.Gap(8)).Children(func() {
						if len(items) > 0 {
							button.PrimarySM(a.Svc.T("sniffer.modal.grab_all"), func() {
								queued := 0
								for _, res := range items {
									if a.Svc.SubmitSniffedResource(res) == nil {
										queued++
									}
								}
								a.Svc.Toast.Push(a.Svc.TPeek("sniffer.modal.queued"), fmt.Sprintf("%d", queued), feedback.ToneSuccess)
								a.Svc.SnifferDialogOpen.Set(false)
							})
						}
						button.SecondarySM(a.Svc.T("sniffer.modal.close"), func() {
							a.Svc.SnifferDialogOpen.Set(false)
						})
					})
				})
			},
		})
	})
}
