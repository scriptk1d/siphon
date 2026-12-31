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
	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"

	"github.com/scriptk1d/siphon/pkg/appicon"
	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/updater"
)

type settingsModule struct{}

func (m *settingsModule) ID() string { return string(TabSettings) }

func (m *settingsModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.settings",
		ModuleID:      m.ID(),
		FallbackTitle: "Settings",
		FallbackDesc:  "Download folders, connection defaults, speed limits, browser capture, and updates",
		Order:         60,
		OnLaunch:      openSettingsTab,
	})
	return nil
}

func openSettingsTab(k *wb.Kernel) {
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabSettings),
		Kind:      "workspace",
		ModuleID:  string(TabSettings),
		Title:     ui.NewSignal("Settings"),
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
	limitMBPS := ui.NewSignal(float64(sv.Mgr.Limiter().LimitBPS()) / (1024 * 1024))
	installedPathsSig := ui.NewSignal("")

	savePrefs := func() {
		if sv.AppRef != nil {
			sv.AppRef.saveAppearance()
		}
	}

	applySaveDir := func(dir string) {
		if err := sv.Mgr.SetDefaultSaveDir(dir); err != nil {
			sv.Toast.Push("Invalid Folder", err.Error(), feedback.ToneDanger)
			return
		}
		clean := sv.Mgr.DefaultSaveDir()
		saveDirSig.Set(clean)
		if sv.AppRef != nil {
			sv.AppRef.NewSaveDirSig.Set(clean)
		}
		if sv.MirrorSaveDirSig != nil {
			sv.MirrorSaveDirSig.Set(clean)
		}
		savePrefs()
		sv.Toast.Push("Download Folder Updated", clean, feedback.ToneSuccess)
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(14), s.Overflow(s.Scroll)).Children(func() {
		// 1. Downloads & Default Storage
		card.Card(func() {
			card.Header(
				icons.Folder,
				"Downloads & Storage",
				"Choose the default download folder and connection settings applied to new tasks",
				nil,
			)
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				input.Field("Default Download Folder", "New downloads and offline mirrors save here unless overridden per task", "", func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
							input.Text(saveDirSig, input.TextOptions{
								Placeholder: sv.Mgr.DefaultSaveDir(),
							})
						})
						button.Secondary("Browse...", func() {
							sv.PickDirectory("Select Default Download Folder", saveDirSig.Peek(), func(dir string) {
								applySaveDir(dir)
							})
						})
						button.Primary("Apply", func() {
							applySaveDir(saveDirSig.Peek())
						})
					})
				})

				if sv.AppRef != nil {
					ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Width(220)).Children(func() {
							input.Field("Default Split Connections", "Dynamic streams per new download (1 to 32)", "", func() {
								input.NumberStepper(sv.AppRef.NewConnSig, 1, 32, 2, func(_ int) {
									savePrefs()
								})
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
							savePrefs()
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
						savePrefs()
						sv.Toast.Push("Speed Limit Updated", "Applied live bandwidth ceiling", feedback.ToneAccent)
					})
				})
			})
		})

		// 3. Browser & System-Wide Capture
		card.Card(func() {
			card.Header(
				icons.Link,
				"Browser & System-Wide Capture",
				"Connect browsers, terminals, scripts, and system clipboard directly to this Siphon instance",
				func() { badge.Status("BRIDGE READY", badge.ToneSuccess) },
			)
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				input.Switch(sv.AutoInterceptSig, "Automatically take over large file downloads from connected browsers", func(_ bool) { savePrefs() })
				input.Switch(sv.StreamSniffSig, "Detect streaming media playlists (.m3u8) on visited pages", func(_ bool) { savePrefs() })
				input.Switch(sv.ClipWatchSig, "Watch system clipboard for copied download links and magnet URIs", func(_ bool) { savePrefs() })

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Margin(6, 0, 0, 0)).Children(func() {
					ui.Text("Local Bridge Active · Ready for browser & command-line handoff").
						Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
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

		// 4. System Tray & Startup
		if sv.AppRef != nil {
			a := sv.AppRef
			card.Card(func() {
				card.Header(
					icons.Bolt,
					"System Tray & Startup",
					"Keep Siphon running in the system tray and configure automatic login startup",
					func() {
						if a.TrayAvailable && a.NativeWin != nil {
							button.SecondarySM("Hide to Tray", func() { a.HideToTray() })
						}
					},
				)
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					input.Switch(a.MinimizeToTraySig, "Minimize to system tray instead of quitting when closing the window", func(_ bool) {
						savePrefs()
					})
					input.Switch(a.LaunchAtLoginSig, "Launch Siphon automatically when signing in to your computer", func(on bool) {
						if err := a.SetLaunchAtLogin(on); err != nil {
							sv.Toast.Push("Startup Error", err.Error(), feedback.ToneDanger)
							return
						}
						if on {
							sv.Toast.Push("Launch at Login Enabled", "Siphon will start automatically on sign-in", feedback.ToneSuccess)
						} else {
							sv.Toast.Push("Launch at Login Disabled", "Removed Siphon from login startup", feedback.ToneNeutral)
						}
					})
					input.Switch(a.StartSilentSig, "Start silently minimized in the system tray (passes --silent on login)", func(on bool) {
						if err := a.SetStartSilent(on); err != nil {
							sv.Toast.Push("Startup Error", err.Error(), feedback.ToneDanger)
							return
						}
						if on {
							sv.Toast.Push("Silent Startup Enabled", "Siphon will launch quietly into the system tray", feedback.ToneAccent)
						} else {
							sv.Toast.Push("Silent Startup Disabled", "Siphon will open its main window on launch", feedback.ToneNeutral)
						}
					})
				})
			})
		}

		// 5. Interface & About Siphon
		if sv.AppRef != nil {
			a := sv.AppRef
			card.Card(func() {
				card.Header(
					icons.Settings,
					"Interface & About Siphon",
					"Motion preferences, version information, and software update checks",
					func() { badge.Pill("v"+updater.AppVersion, badge.ToneAccent) },
				)
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(14)).Children(func() {
							input.Switch(a.EffectsOnSig, "Enable motion & live animations", func(_ bool) { savePrefs() })
							input.Switch(a.StartupAnimPrefSig, "Play launch animation on startup", func(_ bool) { savePrefs() })
						})
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							button.SecondarySM("Replay Intro", func() { a.ReplayStartupSplash() })
							button.SecondarySM("Theme Studio", func() { a.SwitchWorkspace(TabCaptureRule) })
						})
					})

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(8, 0, 0, 0)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
							if bmp := appicon.Bitmap64(); bmp != nil {
								ui.Image(bmp).Style(s.Width(40), s.Height(40))
							}
							ui.Column().Style(s.Gap(2)).Children(func() {
								ui.Text("Siphon · "+updater.AppCopyright+" · "+updater.AppLicenseName).
									Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
								ui.Dynamic(func() {
									ui.Text(a.UpdateNoteSig.Get()).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.Accent))
								})
							})
						})
						button.PrimarySM("Check Updates", func() {
							a.UpdateNoteSig.Set("Checking for updates...")
							sv.dialogActive.Add(1)
							go func() {
								defer sv.dialogActive.Add(-1)
								ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
								defer cancel()
								res := updater.CheckLatest(ctx, updater.AppVersion)
								msg := "Up to date (v" + updater.AppVersion + ")"
								if res.Status == updater.StatusUpdateAvailable {
									msg = "New update available: v" + res.LatestVersion
								} else if res.Status == updater.StatusNoReleaseYet {
									msg = "Running latest build v" + updater.AppVersion
								}
								sv.EnqueueUI(func() {
									a.UpdateNoteSig.Set(msg)
								})
							}()
						})
					})
				})
			})
		}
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
				{Name: "Torrent Files", Extensions: []string{"torrent"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := append([]string(nil), paths...)
		sv.EnqueueUI(func() { onPick(chosen) })
	}()
}
