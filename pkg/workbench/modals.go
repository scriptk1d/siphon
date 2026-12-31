// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/appicon"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/updater"
)

func (a *App) renderQuickDropOverlay() {
	ui.Dynamic(func() {
		_ = a.Svc.LangSig.Get()
		dropURL := a.QuickDropURLSig
		rad := theme.ActiveRadiusTokens()

		ui.Column().Style(
			s.Position(s.Absolute),
			s.Right(18),
			s.Top(52),
			s.Width(330),
			s.Padding(16),
			s.Gap(10),
			s.Radius(rad.LG),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Accent.Alpha(0.55)),
			s.Shadow(s.BoxShadow{Y: 14, Blur: 36, Color: s.RGBA(0, 0, 0, 0.34)}),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Box().Style(
						s.Width(26),
						s.Height(26),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Radius(rad.SM),
						s.Background(s.Palette.Accent.Alpha(0.16)),
						s.TextColor(s.Palette.Accent),
					).Children(func() {
						ui.Icon(IconDropTarget).Style(s.Width(15), s.Height(15), s.Shrink(0))
					})
					ui.Text(a.Svc.T("modal.drop.title")).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
				})
				button.SecondarySM(a.Svc.T("modal.about.close"), func() { a.Svc.DropZoneOpen.Set(false) })
			})
			ui.Text(a.Svc.T("modal.drop.desc")).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			input.Text(dropURL, input.TextOptions{
				Placeholder: a.Svc.T("modal.drop.placeholder"),
				Clearable:   true,
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				button.SecondarySM(a.Svc.T("modal.drop.browse_torrent"), func() {
					a.Svc.PickTorrentFiles(a.Svc.TPeek("picker.select_torrent"), false, func(paths []string) {
						if len(paths) > 0 {
							dropURL.Set(paths[0])
						}
					})
				})
				ui.Dynamic(func() {
					empty := strings.TrimSpace(dropURL.Get()) == ""
					button.Render(button.Options{
						Label:          a.Svc.T("modal.drop.start"),
						Variant:        button.VariantPrimary,
						Disabled:       empty,
						DisabledReason: a.Svc.T("modal.drop.disabled_empty"),
						OnClick: func() {
							u := strings.TrimSpace(dropURL.Peek())
							if u == "" {
								return
							}
							if _, err := a.Svc.Mgr.Submit(core.TaskSpec{URI: u, MaxConnections: 8}); err != nil {
								a.Svc.Toast.Push(a.Svc.TPeek("toast.submission_failed"), err.Error(), feedback.ToneDanger)
							} else {
								dropURL.Set("")
								a.Svc.RefreshTasks()
								a.SwitchWorkspace(TabTransfers)
								a.Svc.Toast.Push(a.Svc.TPeek("modal.drop.added_title"), a.Svc.TPeek("modal.drop.added_msg"), feedback.ToneSuccess)
							}
						},
					})
				})
			})
		})
	})
}

func (a *App) renderNewDownloadModal() {
	ui.Dynamic(func() {
		if !a.Svc.NewDialogOpen.Get() {
			return
		}
		_ = a.Svc.LangSig.Get()
		dialog.Render(dialog.Config{
			Open:     a.Svc.NewDialogOpen,
			Title:    a.Svc.T("modal.add.title"),
			Subtitle: a.Svc.T("modal.add.subtitle"),
			Width:    540,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					input.Field(a.Svc.T("modal.add.links_label"), a.Svc.T("modal.add.range_hint"), "", func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							ui.TextArea(a.NewURLSig).
								Placeholder("https://releases.example.com/sdk-v2.4.tar.zst\nmagnet:?xt=urn:btih:...").
								Style(
									s.Width(s.Fill),
									s.Height(76),
									s.Padding(8, 10),
									s.Radius(theme.ActiveRadiusTokens().MD),
									s.Background(s.Palette.Background),
									s.BorderWidth(1),
									s.BorderColor(s.Palette.Border),
									s.TextColor(s.Palette.Text),
								)
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
								ui.Dynamic(func() {
									expanded := core.ExpandURLPatterns(a.NewURLSig.Get())
									if len(expanded) > 0 {
										badge.Pill(a.Svc.T("modal.add.links_ready", len(expanded)), badge.ToneAccent)
									} else {
										ui.Box()
									}
								})
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									button.SecondarySM(a.Svc.T("modal.add.import_txt"), func() {
										a.Svc.PickURLListFile(a.Svc.TPeek("picker.import_url_list"), func(txt string) {
											cur := strings.TrimSpace(a.NewURLSig.Peek())
											if cur != "" {
												a.NewURLSig.Set(cur + "\n" + txt)
											} else {
												a.NewURLSig.Set(txt)
											}
										})
									})
									button.SecondarySM(a.Svc.T("modal.add.browse_torrent"), func() {
										a.Svc.PickTorrentFiles(a.Svc.TPeek("picker.select_torrents"), true, func(paths []string) {
											cur := strings.TrimSpace(a.NewURLSig.Peek())
											joined := strings.Join(paths, "\n")
											if cur != "" {
												a.NewURLSig.Set(cur + "\n" + joined)
											} else {
												a.NewURLSig.Set(joined)
											}
										})
									})
								})
							})
						})
					})
					input.Field(a.Svc.T("modal.add.mirrors_label"), "", "", func() {
						input.Text(a.NewMirrorsSig, input.TextOptions{
							Placeholder: a.Svc.T("modal.add.mirrors_placeholder"),
							Clearable:   true,
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
							input.Field(a.Svc.T("modal.add.save_to_label"), "", "", func() {
								ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
										input.Text(a.NewSaveDirSig, input.TextOptions{
											Placeholder: a.Svc.Mgr.DefaultSaveDir(),
										})
									})
									button.Secondary(a.Svc.T("settings.downloads.browse"), func() {
										a.Svc.PickDirectory(a.Svc.TPeek("picker.select_folder"), a.NewSaveDirSig.Peek(), func(dir string) {
											a.NewSaveDirSig.Set(dir)
										})
									})
								})
							})
						})
						ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
							input.Field(a.Svc.T("modal.add.rename_label"), "", "", func() {
								input.Text(a.NewFileNameSig, input.TextOptions{
									Placeholder: a.Svc.T("modal.add.rename_placeholder"),
								})
							})
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
							input.Field(a.Svc.T("modal.add.connections_label"), a.Svc.T("modal.add.connections_hint"), "", func() {
								input.NumberStepper(a.NewConnSig, 1, 32, 2, nil)
							})
						})
						ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
							ui.Dynamic(func() {
								shaErr := validateSHA256InputLocalized(a.Svc, a.NewSHA256Sig.Get())
								input.Field(a.Svc.T("modal.add.sha256_label"), a.Svc.T("modal.add.sha256_hint"), shaErr, func() {
									input.Text(a.NewSHA256Sig, input.TextOptions{
										Placeholder: a.Svc.T("modal.add.sha256_placeholder"),
									})
								})
							})
						})
					})
				})
			},
			Footer: func() {
				button.Secondary(a.Svc.T("modal.add.cancel"), func() { a.Svc.NewDialogOpen.Set(false) })
				ui.Dynamic(func() {
					noLinks := strings.TrimSpace(a.NewURLSig.Get()) == ""
					shaErr := validateSHA256InputLocalized(a.Svc, a.NewSHA256Sig.Get())
					disReason := ""
					if noLinks {
						disReason = a.Svc.T("modal.add.disabled_empty")
					} else if shaErr != "" {
						disReason = shaErr
					}
					button.Render(button.Options{
						Label:          a.Svc.T("modal.add.submit"),
						Variant:        button.VariantPrimary,
						Disabled:       noLinks || shaErr != "",
						DisabledReason: disReason,
						OnClick: func() {
							urls := core.ExpandURLPatterns(a.NewURLSig.Peek())
							if len(urls) == 0 {
								a.Svc.Toast.Push(a.Svc.TPeek("modal.add.empty_title"), a.Svc.TPeek("modal.add.empty_msg"), feedback.ToneWarning)
								return
							}
							var lastID, lastName string
							added := 0
							for _, u := range urls {
								fn := ""
								sha := ""
								var mirrors []string
								if len(urls) == 1 {
									fn = a.NewFileNameSig.Peek()
									sha = a.NewSHA256Sig.Peek()
									mirrors = ParseMirrorInput(a.NewMirrorsSig.Peek())
								}
								snap, err := a.Svc.Mgr.Submit(core.TaskSpec{
									URI:            u,
									Mirrors:        mirrors,
									SaveDir:        a.NewSaveDirSig.Peek(),
									FileName:       fn,
									ExpectedSHA256: sha,
									MaxConnections: a.NewConnSig.Peek(),
								})
								if err != nil {
									a.Svc.Toast.Push(a.Svc.TPeek("modal.add.err_title"), err.Error(), feedback.ToneDanger)
									continue
								}
								added++
								lastID = snap.Spec.ID
								lastName = snap.ResolvedName
							}
							if added > 0 {
								a.NewURLSig.Set("")
								a.NewFileNameSig.Set("")
								a.NewSHA256Sig.Set("")
								a.NewMirrorsSig.Set("")
								a.Svc.NewDialogOpen.Set(false)
								a.Svc.SelectedTaskSig.Set(lastID)
								a.Svc.RefreshTasks()
								a.SwitchWorkspace(TabTransfers)
								if added == 1 {
									a.Svc.Toast.Push(a.Svc.TPeek("modal.add.started_title"), lastName, feedback.ToneSuccess)
								} else {
									a.Svc.Toast.Push(a.Svc.TPeek("modal.add.batch_title"), a.Svc.TPeek("modal.add.batch_msg", added), feedback.ToneSuccess)
								}
							}
						},
					})
				})
			},
		})
	})
}

func (a *App) initUpdaterController() {
	if a.UpdateCtrl == nil {
		return
	}
	a.UpdateCtrl.OnRestartReady = func(res updater.ApplyResult) {
		a.handleUpdateRestartReady(res)
	}
}

// OpenAboutAndCheckUpdates opens the About & Software Updates modal and triggers a fresh check if idle.
func (a *App) OpenAboutAndCheckUpdates() {
	a.Svc.AboutDialogOpen.Set(true)
	if a.UpdateCtrl != nil && !a.UpdateCtrl.Checking.Peek() && a.UpdateCtrl.Result.Peek().Status == updater.StatusIdle {
		a.UpdateCtrl.CheckAsync()
	}
}

func (a *App) handleUpdateRestartReady(res updater.ApplyResult) {
	if res.ExternalAsync {
		summary := strings.TrimSpace(res.Summary)
		if summary == "" {
			summary = a.Svc.TPeek("updater.external_launched")
		}
		a.Svc.Toast.Push(a.Svc.TPeek("updater.installer_ready"), summary, feedback.ToneSuccess)
		return
	}
	a.Svc.Toast.Push(a.Svc.TPeek("updater.installed_title"), a.Svc.TPeek("updater.restarting_msg"), feedback.ToneSuccess)
	go func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
		a.Svc.Mgr.Shutdown(sCtx)
		sCancel()
		if strings.TrimSpace(res.RelaunchBin) != "" {
			_ = updater.SpawnDetachedRelaunchAfterPIDExit(os.Getpid(), res.RelaunchBin, res.RelaunchArgs)
		}
		if a.OnRequestQuit != nil {
			a.OnRequestQuit()
		}
	}()
}

func (a *App) renderAboutModal() {
	ui.Dynamic(func() {
		if !a.Svc.AboutDialogOpen.Get() {
			return
		}
		_ = a.Svc.LangSig.Get()
		dialog.Render(dialog.Config{
			Open:     a.Svc.AboutDialogOpen,
			Title:    a.Svc.T("modal.about.title"),
			Subtitle: a.Svc.T("modal.about.subtitle"),
			Width:    560,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Padding(4, 0)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(14)).Children(func() {
						if bmp := appicon.Bitmap64(); bmp != nil {
							ui.Image(bmp).Style(s.Width(52), s.Height(52), s.Shrink(0))
						}
						ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(4)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Text("Siphon").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
								badge.Pill("v"+updater.AppVersion, badge.ToneAccent)
							})
							ui.Text(a.Svc.T("modal.about.desc")).
								Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
							ui.Text(updater.AppCopyright+" · "+updater.AppLicenseName).
								Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.TextMuted))
						})
					})

					updater.RenderCard(a.UpdateCtrl, updater.CardOptions{
						Title:          a.Svc.T("settings.interface.updates_title"),
						MaxNotesHeight: 150,
					})
				})
			},
			Footer: func() {
				button.Secondary(a.Svc.T("settings.interface.replay_intro"), func() {
					a.Svc.AboutDialogOpen.Set(false)
					a.ReplayStartupSplash()
				})
				button.Secondary(a.Svc.T("settings.interface.open_releases"), func() {
					url := updater.DefaultReleasesURL
					if a.UpdateCtrl != nil {
						if htmlURL := strings.TrimSpace(a.UpdateCtrl.Result.Peek().HTMLURL); htmlURL != "" {
							url = htmlURL
						}
					}
					_ = updater.OpenURL(url)
				})
				button.Primary(a.Svc.T("modal.about.close"), func() { a.Svc.AboutDialogOpen.Set(false) })
			},
		})
	})
}
