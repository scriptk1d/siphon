// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"fmt"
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
				ui.Text("Quick Drop Zone").Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
			})
			button.SecondarySM("Close", func() { a.Svc.DropZoneOpen.Set(false) })
		})
		ui.Text("Drop or paste any file link, stream playlist, or magnet URI for instant multi-connection acceleration.").
			Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		input.Text(dropURL, input.TextOptions{
			Placeholder: "https://... or magnet:?xt=...",
			Clearable:   true,
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			button.SecondarySM("Browse .torrent", func() {
				a.Svc.PickTorrentFiles("Select Torrent File", false, func(paths []string) {
					if len(paths) > 0 {
						dropURL.Set(paths[0])
					}
				})
			})
			ui.Dynamic(func() {
				empty := strings.TrimSpace(dropURL.Get()) == ""
				button.Render(button.Options{
					Label:          "Start Instant Download",
					Variant:        button.VariantPrimary,
					Disabled:       empty,
					DisabledReason: "Paste a link or select a .torrent file first",
					OnClick: func() {
						u := strings.TrimSpace(dropURL.Peek())
						if u == "" {
							return
						}
						if _, err := a.Svc.Mgr.Submit(core.TaskSpec{URI: u, MaxConnections: 8}); err != nil {
							a.Svc.Toast.Push("Submission Failed", err.Error(), feedback.ToneDanger)
						} else {
							dropURL.Set("")
							a.Svc.RefreshTasks()
							a.SwitchWorkspace(TabTransfers)
							a.Svc.Toast.Push("Task Added", "High-speed transfer started", feedback.ToneSuccess)
						}
					},
				})
			})
		})
	})
}

func (a *App) renderNewDownloadModal() {
	dialog.Render(dialog.Config{
		Open:     a.Svc.NewDialogOpen,
		Title:    "Add Download Task",
		Subtitle: "Paste one or multiple URLs (one per line), magnet links, or streaming media playlists",
		Width:    540,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				input.Field("Download Links", a.Svc.T("modal.add.range_hint"), "", func() {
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
									badge.Pill(fmt.Sprintf(a.Svc.T("modal.add.links_ready"), len(expanded)), badge.ToneAccent)
								} else {
									ui.Box()
								}
							})
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								button.SecondarySM(a.Svc.T("modal.add.import_txt"), func() {
									a.Svc.PickURLListFile("Import URL List", func(txt string) {
										cur := strings.TrimSpace(a.NewURLSig.Peek())
										if cur != "" {
											a.NewURLSig.Set(cur + "\n" + txt)
										} else {
											a.NewURLSig.Set(txt)
										}
									})
								})
								button.SecondarySM("Browse .torrent...", func() {
									a.Svc.PickTorrentFiles("Select Torrent File(s)", true, func(paths []string) {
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
						input.Field("Save To Folder", "", "", func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
									input.Text(a.NewSaveDirSig, input.TextOptions{
										Placeholder: a.Svc.Mgr.DefaultSaveDir(),
									})
								})
								button.Secondary("Browse...", func() {
									a.Svc.PickDirectory("Select Download Folder", a.NewSaveDirSig.Peek(), func(dir string) {
										a.NewSaveDirSig.Set(dir)
									})
								})
							})
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field("Rename File (Single Link)", "", "", func() {
							input.Text(a.NewFileNameSig, input.TextOptions{
								Placeholder: "Auto-detect",
							})
						})
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field("Split Connections", "Up to 32 dynamic streams", "", func() {
							input.NumberStepper(a.NewConnSig, 1, 32, 2, nil)
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
						ui.Dynamic(func() {
							shaErr := validateSHA256Input(a.NewSHA256Sig.Get())
							input.Field("Expected SHA-256 Checksum (Optional)", "Verified automatically on finish", shaErr, func() {
								input.Text(a.NewSHA256Sig, input.TextOptions{
									Placeholder: "64-character hex digest",
								})
							})
						})
					})
				})
			})
		},
		Footer: func() {
			button.Secondary("Cancel", func() { a.Svc.NewDialogOpen.Set(false) })
			ui.Dynamic(func() {
				noLinks := strings.TrimSpace(a.NewURLSig.Get()) == ""
				shaErr := validateSHA256Input(a.NewSHA256Sig.Get())
				disReason := ""
				if noLinks {
					disReason = "Paste at least one download URL or magnet link first"
				} else if shaErr != "" {
					disReason = shaErr
				}
				button.Render(button.Options{
					Label:          "Submit Task",
					Variant:        button.VariantPrimary,
					Disabled:       noLinks || shaErr != "",
					DisabledReason: disReason,
					OnClick: func() {
						urls := core.ExpandURLPatterns(a.NewURLSig.Peek())
						if len(urls) == 0 {
							a.Svc.Toast.Push("Empty Link", "Paste at least one download URL or magnet link", feedback.ToneWarning)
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
								a.Svc.Toast.Push("Cannot Add Link", err.Error(), feedback.ToneDanger)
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
								a.Svc.Toast.Push("Download Started", lastName, feedback.ToneSuccess)
							} else {
								a.Svc.Toast.Push("Batch Queued", fmt.Sprintf("Started %d downloads", added), feedback.ToneSuccess)
							}
						}
					},
				})
			})
		},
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
			summary = "External installer launched"
		}
		a.Svc.Toast.Push("Update Installer Ready", summary, feedback.ToneSuccess)
		return
	}
	a.Svc.Toast.Push("Update Installed", "Restarting Siphon to finish applying the update...", feedback.ToneSuccess)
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
	dialog.Render(dialog.Config{
		Open:     a.Svc.AboutDialogOpen,
		Title:    "About Siphon",
		Subtitle: "High-Speed Multi-Protocol Download & Offline Website Workbench",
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
						ui.Text("Fast multi-connection downloads, magnet & torrent swarms, signed-in browser capture, and complete offline website archiving.").
							Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
						ui.Text(updater.AppCopyright+" · "+updater.AppLicenseName).
							Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.TextMuted))
					})
				})

				updater.RenderCard(a.UpdateCtrl, updater.CardOptions{
					Title:          "Software Updates",
					MaxNotesHeight: 150,
				})
			})
		},
		Footer: func() {
			button.Secondary("Replay Intro", func() {
				a.Svc.AboutDialogOpen.Set(false)
				a.ReplayStartupSplash()
			})
			button.Secondary("Open Releases", func() {
				url := updater.DefaultReleasesURL
				if a.UpdateCtrl != nil {
					if htmlURL := strings.TrimSpace(a.UpdateCtrl.Result.Peek().HTMLURL); htmlURL != "" {
						url = htmlURL
					}
				}
				_ = updater.OpenURL(url)
			})
			button.Primary("Close", func() { a.Svc.AboutDialogOpen.Set(false) })
		},
	})
}
