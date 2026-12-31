// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"
	"strings"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"

	"github.com/scriptk1d/siphon/pkg/appicon"
	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/i18n"
	"github.com/scriptk1d/siphon/pkg/updater"
)

type settingsModule struct{}

func (m *settingsModule) ID() string { return string(TabSettings) }

func (m *settingsModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.settings",
		ModuleID:      m.ID(),
		FallbackTitle: "Settings",
		FallbackDesc:  "Download folders, connection defaults, speed limits, browser capture, language, and updates",
		Order:         60,
		OnLaunch:      openSettingsTab,
	})
	return nil
}

func openSettingsTab(k *wb.Kernel) {
	title := "Settings"
	if sv, ok := wb.Use[*Services](k); ok {
		title = sv.TPeek("nav.settings.title")
	}
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabSettings),
		Kind:      "workspace",
		ModuleID:  string(TabSettings),
		Title:     ui.NewSignal(title),
		AccentHex: "#38bdf8",
		Closable:  true,
		Render:    renderSettingsWorkspace,
	})
}

func renderSettingsWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}

	saveDirSig := ui.NewSignal(sv.Mgr.DefaultSaveDir())
	savedDirSig := ui.NewSignal(sv.Mgr.DefaultSaveDir())
	limitMBPS := ui.NewSignal(float64(sv.Mgr.Limiter().LimitBPS()) / (1024 * 1024))
	installedPathsSig := ui.NewSignal("")
	exportedExtSig := ui.NewSignal("")

	savePrefs := func() {
		sv.SyncCaptureConfig()
		if sv.AppRef != nil {
			sv.AppRef.saveAppearance()
		}
	}

	applySaveDir := func(dir string) {
		if err := sv.Mgr.SetDefaultSaveDir(dir); err != nil {
			sv.Toast.Push(sv.TPeek("settings.downloads.invalid_folder"), err.Error(), feedback.ToneDanger)
			return
		}
		clean := sv.Mgr.DefaultSaveDir()
		saveDirSig.Set(clean)
		savedDirSig.Set(clean)
		if sv.AppRef != nil {
			sv.AppRef.NewSaveDirSig.Set(clean)
		}
		if sv.MirrorSaveDirSig != nil {
			sv.MirrorSaveDirSig.Set(clean)
		}
		savePrefs()
		sv.Toast.Push(sv.TPeek("settings.downloads.folder_updated"), clean, feedback.ToneSuccess)
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(14), s.Overflow(s.Scroll)).Children(func() {
		ui.Dynamic(func() {
			_ = sv.LangSig.Get()
			// 1. Downloads & Default Storage
			card.Card(func() {
				card.Header(
					icons.Folder,
					sv.T("settings.downloads.title"),
					sv.T("settings.downloads.desc"),
					nil,
				)
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					input.Field(sv.T("settings.downloads.folder_label"), sv.T("settings.downloads.folder_hint"), "", func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(0), s.Grow(1), s.Padding(22, 0, 0, 0)).Children(func() {
								input.Text(saveDirSig, input.TextOptions{
									Placeholder: sv.Mgr.DefaultSaveDir(),
								})
							})
							button.Secondary(sv.T("settings.downloads.browse"), func() {
								sv.PickDirectory(sv.TPeek("settings.downloads.folder_label"), saveDirSig.Peek(), func(dir string) {
									applySaveDir(dir)
								})
							})
							ui.Dynamic(func() {
								dirty := strings.TrimSpace(saveDirSig.Get()) != strings.TrimSpace(savedDirSig.Get())
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									if dirty {
										badge.Pill(sv.T("settings.downloads.unsaved"), badge.ToneWarning)
									}
									button.Render(button.Options{
										Label:          sv.T("settings.downloads.apply"),
										Variant:        button.VariantPrimary,
										Disabled:       !dirty,
										DisabledReason: sv.T("settings.downloads.saved_reason"),
										OnClick: func() {
											applySaveDir(saveDirSig.Peek())
										},
									})
								})
							})
						})
					})

					if sv.AppRef != nil {
						ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
							ui.Box().Style(s.Width(240)).Children(func() {
								input.Field(sv.T("settings.downloads.connections_label"), sv.T("settings.downloads.connections_hint"), "", func() {
									input.NumberStepper(sv.AppRef.NewConnSig, 1, 32, 2, func(_ int) {
										savePrefs()
									})
								})
							})
							ui.Box().Style(s.Width(240)).Children(func() {
								input.Field(sv.T("settings.downloads.max_active_label"), sv.T("settings.downloads.max_active_hint"), "", func() {
									input.NumberStepper(sv.MaxActiveSig, 0, 16, 1, func(n int) {
										sv.Mgr.SetMaxActiveTasks(n)
										savePrefs()
									})
								})
							})
							ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
								input.Switch(sv.AutoCategorySig, sv.T("settings.downloads.auto_category"), func(on bool) {
									sv.Mgr.SetAutoCategoryDirs(on)
									savePrefs()
								})
							})
						})
					}
				})
			})

			// 2. Bandwidth & Speed Control
			card.Card(func() {
				card.Header(
					IconSliders,
					sv.T("settings.bandwidth.title"),
					sv.T("settings.bandwidth.desc"),
					nil,
				)
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						for _, presetMB := range []float64{0, 10, 25, 50, 100} {
							val := presetMB
							lbl := sv.T("transfers.unlimited")
							if val > 0 {
								lbl = fmt.Sprintf("%.0f MB/s", val)
							}
							button.SecondarySM(lbl, func() {
								limitMBPS.Set(val)
								sv.Mgr.Limiter().SetLimitBPS(int64(val * 1024 * 1024))
								savePrefs()
								sv.Toast.Push(sv.TPeek("settings.bandwidth.updated"), lbl, feedback.ToneAccent)
							})
						}
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
						ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
							input.Slider(limitMBPS, 0, 200, 5, input.SliderOptions{ShowInput: true})
						})
						ui.Dynamic(func() {
							mb := limitMBPS.Get()
							lbl := sv.T("transfers.unlimited")
							if mb > 0 {
								lbl = fmt.Sprintf("%.0f MB/s", mb)
							}
							ui.Text(lbl).Style(s.Width(90), s.Font("monospace"), s.FontSize(11.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent))
						})
						button.PrimarySM(sv.T("settings.bandwidth.apply"), func() {
							bps := int64(limitMBPS.Peek() * 1024 * 1024)
							sv.Mgr.Limiter().SetLimitBPS(bps)
							savePrefs()
							sv.Toast.Push(sv.TPeek("settings.bandwidth.updated"), sv.TPeek("settings.bandwidth.desc"), feedback.ToneAccent)
						})
					})

				})
			})

			// 3. Browser Download Interception & Webpage Resource Sniffing
			card.Card(func() {
				card.Header(
					icons.Link,
					sv.T("settings.capture.title"),
					sv.T("settings.capture.desc"),
					func() { badge.Status(sv.T("settings.capture.ready"), badge.ToneSuccess) },
				)
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					input.Switch(sv.AutoInterceptSig, sv.T("settings.capture.auto_intercept"), func(_ bool) { savePrefs() })
					input.Switch(sv.StreamSniffSig, sv.T("settings.capture.stream_sniff"), func(_ bool) { savePrefs() })
					input.Switch(sv.ClipWatchSig, sv.T("settings.capture.clip_watch"), func(_ bool) { savePrefs() })

					ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.End)).Children(func() {
						ui.Box().Style(s.Shrink(0)).Children(func() {
							input.Field(sv.T("settings.capture.min_size_label"), "", "", func() {
								ui.Dynamic(func() {
									curMB := sv.MinInterceptMBSig.Get()
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										for _, mb := range []int{0, 1, 5, 10} {
											val := mb
											lbl := sv.T("settings.capture.min_size_all")
											if val > 0 {
												lbl = fmt.Sprintf("%d MB", val)
											}
											variant := button.VariantSecondary
											if curMB == val {
												variant = button.VariantPrimary
											}
											button.Render(button.Options{
												Label:   lbl,
												Variant: variant,
												Size:    button.SizeSM,
												OnClick: func() {
													sv.MinInterceptMBSig.Set(val)
													savePrefs()
												},
											})
										}
									})
								})
							})
						})
						ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
							input.Field(sv.T("settings.capture.ext_id_label"), "", "", func() {
								input.Text(sv.ChromiumExtIDSig, input.TextOptions{
									Placeholder: sv.T("settings.capture.ext_id_placeholder"),
									OnChange:    func() { savePrefs() },
								})
							})
						})
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Margin(4, 0, 0, 0)).Children(func() {
						ui.Text(sv.T("settings.capture.bridge_active")).
							Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							button.SecondarySM(sv.T("settings.capture.open_sniffer"), func() {
								sv.RefreshSniffedResources()
								sv.SnifferDialogOpen.Set(true)
							})
							button.SecondarySM(sv.T("settings.capture.export_ext"), func() {
								dir, err := bridge.ExportBrowserExtension("")
								if err != nil {
									sv.Toast.Push(sv.TPeek("settings.capture.export_error"), err.Error(), feedback.ToneDanger)
									return
								}
								exportedExtSig.Set(sv.TPeek("settings.capture.exported_to", dir))
								sv.Toast.Push(sv.TPeek("settings.capture.ext_exported"), dir, feedback.ToneSuccess)
							})
							button.PrimarySM(sv.T("settings.capture.register_host"), func() {
								extID := strings.TrimSpace(sv.ChromiumExtIDSig.Peek())
								paths, err := bridge.WriteNativeHostManifestsWithExtID("", "", extID)
								if err != nil || len(paths) == 0 {
									sv.Toast.Push(sv.TPeek("settings.capture.reg_error"), sv.TPeek("settings.capture.reg_failed_msg"), feedback.ToneDanger)
									return
								}
								installedPathsSig.Set(sv.TPeek("settings.capture.reg_summary", len(paths), paths[0]))
								sv.Toast.Push(sv.TPeek("settings.capture.host_registered"), sv.TPeek("settings.capture.reg_toast_msg", len(paths)), feedback.ToneSuccess)
							})
						})
					})

					ui.Dynamic(func() {
						if msg := exportedExtSig.Get(); msg != "" {
							ui.Text(msg).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.Accent))
						}
						if msg := installedPathsSig.Get(); msg != "" {
							ui.Text(msg).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.LightDark(s.Hex("#059669"), s.Hex("#34d399"))))
						}
					})
				})
			})

			// 4. System Tray & Startup
			if sv.AppRef != nil {
				a := sv.AppRef
				card.Card(func() {
					card.Header(
						icons.Bolt,
						sv.T("settings.tray.title"),
						sv.T("settings.tray.desc"),
						func() {
							if a.TrayAvailable && a.NativeWin != nil {
								button.SecondarySM(sv.T("settings.tray.hide_now"), func() { a.HideToTray() })
							}
						},
					)
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						input.Switch(a.MinimizeToTraySig, sv.T("settings.tray.minimize_on_close"), func(_ bool) {
							savePrefs()
						})
						input.Switch(a.LaunchAtLoginSig, sv.T("settings.tray.launch_login"), func(on bool) {
							if err := a.SetLaunchAtLogin(on); err != nil {
								sv.Toast.Push(sv.TPeek("settings.tray.startup_error"), err.Error(), feedback.ToneDanger)
								return
							}
							if on {
								sv.Toast.Push(sv.TPeek("settings.tray.login_enabled_title"), sv.TPeek("settings.tray.login_enabled_msg"), feedback.ToneSuccess)
							} else {
								sv.Toast.Push(sv.TPeek("settings.tray.login_disabled_title"), sv.TPeek("settings.tray.login_disabled_msg"), feedback.ToneNeutral)
							}
						})
						input.Switch(a.StartSilentSig, sv.T("settings.tray.start_silent"), func(on bool) {
							if err := a.SetStartSilent(on); err != nil {
								sv.Toast.Push(sv.TPeek("settings.tray.startup_error"), err.Error(), feedback.ToneDanger)
								return
							}
							if on {
								sv.Toast.Push(sv.TPeek("settings.tray.silent_enabled_title"), sv.TPeek("settings.tray.silent_enabled_msg"), feedback.ToneAccent)
							} else {
								sv.Toast.Push(sv.TPeek("settings.tray.silent_disabled_title"), sv.TPeek("settings.tray.silent_disabled_msg"), feedback.ToneNeutral)
							}
						})
					})
				})
			}

			// 4b. Outbound Network Proxy
			card.Card(func() {
				card.Header(
					icons.Globe,
					sv.T("settings.proxy.mode_label"),
					sv.T("settings.proxy.desc"),
					nil,
				)
				applyProxy := func(mode string) {
					if sv.Vault != nil {
						if err := sv.Vault.SetProxy(mode, sv.ProxyURLSig.Peek()); err != nil {
							sv.Toast.Push(sv.TPeek("settings.proxy.invalid"), err.Error(), feedback.ToneDanger)
							return
						}
					}
					sv.ProxyModeSig.Set(mode)
					savePrefs()
					sv.Toast.Push(sv.TPeek("settings.proxy.updated"), mode, feedback.ToneAccent)
				}
				ui.Dynamic(func() {
					curMode := sv.ProxyModeSig.Get()
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						for _, opt := range []struct{ Mode, Label string }{
							{authvault.ProxyModeSystem, sv.T("settings.proxy.system")},
							{authvault.ProxyModeDirect, sv.T("settings.proxy.direct")},
							{authvault.ProxyModeCustom, sv.T("settings.proxy.custom")},
						} {
							o := opt
							v := button.VariantSecondary
							if curMode == o.Mode {
								v = button.VariantPrimary
							}
							button.Render(button.Options{
								Label:   o.Label,
								Variant: v,
								Size:    button.SizeSM,
								OnClick: func() {
									if o.Mode == authvault.ProxyModeCustom && strings.TrimSpace(sv.ProxyURLSig.Peek()) == "" {
										sv.ProxyModeSig.Set(authvault.ProxyModeCustom)
										return
									}
									applyProxy(o.Mode)
								},
							})
						}
						if curMode == authvault.ProxyModeCustom {
							ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
								input.Text(sv.ProxyURLSig, input.TextOptions{
									Placeholder: sv.T("settings.proxy.url_placeholder"),
								})
							})
							button.PrimarySM(sv.T("settings.proxy.apply"), func() {
								applyProxy(authvault.ProxyModeCustom)
							})
						}
					})
				})
			})

			// 5. Interface, Language & About Siphon
			if sv.AppRef != nil {
				a := sv.AppRef
				card.Card(func() {
					card.Header(
						icons.Settings,
						sv.T("settings.interface.title"),
						sv.T("settings.interface.desc"),
						func() { badge.Pill("v"+updater.AppVersion, badge.ToneAccent) },
					)
					ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
						// Display Language Selector
						input.Field(sv.T("settings.interface.language_label"), sv.T("settings.interface.language_hint"), "", func() {
							curLang := sv.LangSig.Get()
							ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
								for _, lang := range i18n.SupportedLanguages() {
									l := lang
									variant := button.VariantSecondary
									if curLang == l.Code {
										variant = button.VariantPrimary
									}
									button.Render(button.Options{
										Label:   l.NativeName,
										Variant: variant,
										Size:    button.SizeSM,
										OnClick: func() {
											a.SetLanguage(l.Code)
										},
									})
								}
							})
						})

						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(14)).Children(func() {
								input.Switch(a.EffectsOnSig, sv.T("settings.interface.effects"), func(_ bool) { savePrefs() })
								input.Switch(a.StartupAnimPrefSig, sv.T("settings.interface.startup_anim"), func(_ bool) { savePrefs() })
							})
							ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
								button.SecondarySM(sv.T("settings.interface.replay_intro"), func() { a.ReplayStartupSplash() })
								button.SecondarySM(sv.T("settings.interface.theme_studio"), func() { a.SwitchWorkspace(TabCaptureRule) })
							})
						})

						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(6, 0, 0, 0)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
								if bmp := appicon.Bitmap64(); bmp != nil {
									ui.Image(bmp).Style(s.Width(32), s.Height(32))
								}
								ui.Text("Siphon · "+updater.AppCopyright+" · "+updater.AppLicenseName).
									Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
							})
							button.SecondarySM(sv.T("settings.interface.open_releases"), func() { _ = updater.OpenURL(updater.DefaultReleasesURL) })
						})

						updater.RenderCard(a.UpdateCtrl, updater.CardOptions{
							Title:          sv.T("settings.interface.updates_title"),
							MaxNotesHeight: 160,
						})
					})
				})
			}
		})
	})
}

// PickDirectory opens a native OS folder picker without blocking the UI thread.
func (sv *Services) PickDirectory(title, defaultPath string, onPick func(string)) {
	if sv == nil || onPick == nil {
		return
	}
	var parent *desktop.Window
	if sv.AppRef != nil {
		parent = sv.AppRef.NativeWin
	}
	if strings.TrimSpace(defaultPath) == "" && sv.Mgr != nil {
		defaultPath = sv.Mgr.DefaultSaveDir()
	}
	sv.dialogActive.Add(1)
	go func() {
		defer sv.dialogActive.Add(-1)
		paths, err := desktop.Dialog.Open(desktop.OpenDialogOptions{
			Parent:            parent,
			Title:             title,
			DefaultPath:       defaultPath,
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		sv.EnqueueUI(func() { onPick(chosen) })
	}()
}

// PickTorrentFiles opens a native OS file picker filtered to .torrent files without blocking the UI thread.
func (sv *Services) PickTorrentFiles(title string, multiple bool, onPick func([]string)) {
	if sv == nil || onPick == nil {
		return
	}
	var parent *desktop.Window
	if sv.AppRef != nil {
		parent = sv.AppRef.NativeWin
	}
	defaultPath := ""
	if sv.Mgr != nil {
		defaultPath = sv.Mgr.DefaultSaveDir()
	}
	sv.dialogActive.Add(1)
	go func() {
		defer sv.dialogActive.Add(-1)
		paths, err := desktop.Dialog.Open(desktop.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defaultPath,
			Multiple:    multiple,
			Filters: []desktop.FileFilter{
				{Name: sv.TPeek("picker.filter.torrent"), Extensions: []string{"torrent"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := append([]string(nil), paths...)
		sv.EnqueueUI(func() { onPick(chosen) })
	}()
}
