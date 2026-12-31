// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/scriptk1d/nothing"
	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	"github.com/scriptk1d/nothing/loading"
	"github.com/scriptk1d/nothing/palette"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/transfer"
	"github.com/scriptk1d/nothing/ui"
	"github.com/scriptk1d/nothing/window"
	wb "github.com/scriptk1d/nothing/workbench"
	"github.com/scriptk1d/nothing/zoom"

	"github.com/scriptk1d/siphon/pkg/appicon"
	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/updater"
)

// WorkspaceTabID identifies a top-level Main Workspace Tab exposed via the left navigation rail.
type WorkspaceTabID string

const (
	TabTransfers   WorkspaceTabID = "transfers"
	TabBitTorrent  WorkspaceTabID = "torrents"
	TabSiteMirror  WorkspaceTabID = "site-mirror"
	TabAuthVault   WorkspaceTabID = "auth-vault"
	TabCaptureRule WorkspaceTabID = "capture-rules"
)

// WorkspaceEntry describes a primary rail destination.
type WorkspaceEntry struct {
	ID          WorkspaceTabID
	ShortLabel  string
	Title       string
	Description string
	Icon        *ui.SVG
	Order       int
}

// DefaultWorkspaceEntries returns the canonical primary destinations mounted on the left icon rail.
func DefaultWorkspaceEntries() []WorkspaceEntry {
	return []WorkspaceEntry{
		{ID: TabTransfers, ShortLabel: "Tasks", Title: "Transfers", Description: "Active, queued, and completed downloads", Icon: icons.Download, Order: 10},
		{ID: TabBitTorrent, ShortLabel: "Swarms", Title: "Swarms & Torrents", Description: "Magnet links, torrent files, and selective file lists", Icon: IconMagnet, Order: 20},
		{ID: TabSiteMirror, ShortLabel: "Mirror", Title: "Site Mirror", Description: "Complete offline website download and link rewriting", Icon: icons.Globe, Order: 30},
		{ID: TabAuthVault, ShortLabel: "Vault", Title: "Credentials & Sessions", Description: "Saved site logins and inherited browser sessions", Icon: icons.Shield, Order: 40},
		{ID: TabCaptureRule, ShortLabel: "Themes", Title: "Themes & Preferences", Description: "Theme studio, motion effects, browser bridge, and speed rules", Icon: IconPalette, Order: 50},
	}
}

// Services bundles backend capabilities provided to modular workbench views via wb.Provide.
// Background engine goroutines NEVER mutate UI signals directly; they set dirty atomically
// and SyncOnUIThread flushes changes safely on the single UI render thread.
type Services struct {
	Mgr                  *core.Manager
	Vault                *authvault.Vault
	BT                   *bittorrent.Driver
	AppRef               *App
	Toast                *feedback.ToastManager
	TasksSig             *ui.Signal[[]core.TaskStatusSnapshot]
	SpeedWaveSig         *ui.Signal[[]float64]
	SelectedTaskSig      *ui.Signal[string]
	SearchQuerySig       *ui.Signal[string]
	NewDialogOpen        *ui.Signal[bool]
	AboutDialogOpen      *ui.Signal[bool]
	DropZoneOpen         *ui.Signal[bool]
	AutoInterceptSig     *ui.Signal[bool]
	StreamSniffSig       *ui.Signal[bool]
	ClipWatchSig         *ui.Signal[bool]
	AuthRulesSig         *ui.Signal[[]authvault.DomainCredentialRule]
	AuthSessionsSig      *ui.Signal[[]authvault.EphemeralBrowserSession]
	TorrentURISig        *ui.Signal[string]
	TorrentMetaSig       *ui.Signal[*bittorrent.MetainfoSummary]
	TorrentInspectingSig *ui.Signal[bool]
	MirrorURLSig         *ui.Signal[string]
	MirrorSaveDirSig     *ui.Signal[string]
	MirrorDepthSig       *ui.Signal[int]
	MirrorWorkersSig     *ui.Signal[int]
	MirrorBundleSig      *ui.Signal[bool]
	dirty                atomic.Bool
	authDirty            atomic.Bool
	torrentDirty         atomic.Bool
	pendingMetaMu        sync.Mutex
	pendingMeta          *bittorrent.MetainfoSummary
	pendingMetaErr       string
}

// MarkDirty flags background state changes safely from any goroutine without touching UI signals.
func (sv *Services) MarkDirty() {
	sv.dirty.Store(true)
}

// MarkAuthDirty flags credential or browser-session updates safely from any goroutine.
func (sv *Services) MarkAuthDirty() {
	sv.authDirty.Store(true)
}

// DeliverTorrentInspect queues an async torrent inspection result for application on the UI thread.
func (sv *Services) DeliverTorrentInspect(meta *bittorrent.MetainfoSummary, errMsg string) {
	sv.pendingMetaMu.Lock()
	sv.pendingMeta = meta
	sv.pendingMetaErr = errMsg
	sv.pendingMetaMu.Unlock()
	sv.torrentDirty.Store(true)
}

// RefreshTasks pulls the latest snapshot list and speed waveform into UI signals (must be called on UI thread).
func (sv *Services) RefreshTasks() {
	sv.dirty.Store(false)
	list := sv.Mgr.List()
	sv.TasksSig.Set(list)
	sv.SpeedWaveSig.Set(sv.Mgr.RecordSpeedSample())
	curSel := sv.SelectedTaskSig.Peek()
	if curSel == "" && len(list) > 0 {
		sv.SelectedTaskSig.Set(list[0].Spec.ID)
	}
}

// SyncOnUIThread flushes any pending background progress, vault, or inspection updates safely before frame layout.
func (sv *Services) SyncOnUIThread() {
	if sv.dirty.Swap(false) {
		list := sv.Mgr.List()
		sv.TasksSig.Set(list)
		sv.SpeedWaveSig.Set(sv.Mgr.RecordSpeedSample())
		curSel := sv.SelectedTaskSig.Peek()
		if curSel == "" && len(list) > 0 {
			sv.SelectedTaskSig.Set(list[0].Spec.ID)
		}
	}
	if sv.authDirty.Swap(false) && sv.Vault != nil {
		sv.AuthRulesSig.Set(sv.Vault.ListRules())
		sv.AuthSessionsSig.Set(sv.Vault.ListSessions())
	}
	if sv.torrentDirty.Swap(false) {
		sv.pendingMetaMu.Lock()
		meta := sv.pendingMeta
		errMsg := sv.pendingMetaErr
		sv.pendingMeta = nil
		sv.pendingMetaErr = ""
		sv.pendingMetaMu.Unlock()
		sv.TorrentInspectingSig.Set(false)
		if errMsg != "" {
			sv.Toast.Push("Inspection Error", errMsg, feedback.ToneDanger)
		} else if meta != nil {
			sv.TorrentMetaSig.Set(meta)
		}
	}
}

// App encapsulates the modern dual-rail, multi-theme, motion-enhanced Siphon Workbench GUI.
type App struct {
	storeDir     string
	ThemeMgr     *theme.Manager
	ThemeEditor  *theme.EditorState
	ZoomCtrl     *zoom.Controller
	PaletteCtrl  *palette.Controller
	WinMgr       *window.Manager
	Kernel       *wb.Kernel
	Svc          *Services
	NativeWin    *desktop.Window
	WinMaximized *ui.Signal[bool]

	// Appearance, Theme & Startup Animation state
	ActiveThemeSig         *ui.Signal[string]
	IsLightSig             *ui.Signal[bool]
	RadiusSig              *ui.Signal[float32]
	EffectsOnSig           *ui.Signal[bool]
	StartupAnimPrefSig     *ui.Signal[bool]
	SplashActiveSig        *ui.Signal[bool]
	SplashProgressOverride float32
	splashStart            time.Time
	lastDarkTheme          string
	lastLightTheme         string
	customTheme            *theme.CustomSpec
	CustomPaletteOpenSig   *ui.Signal[bool]
	QuickDropURLSig        *ui.Signal[string]

	// New Download modal form signals
	NewURLSig      *ui.Signal[string]
	NewFileNameSig *ui.Signal[string]
	NewSaveDirSig  *ui.Signal[string]
	NewSHA256Sig   *ui.Signal[string]
	NewConnSig     *ui.Signal[int]
	UpdateNoteSig  *ui.Signal[string]
}

// NewApp wires all 5 independent Workbench feature modules onto nothing/workbench.Kernel.
func NewApp(mgr *core.Manager, vault *authvault.Vault, bt *bittorrent.Driver, storeDir string) (*App, error) {
	tm := nothing.NewThemeManager("Tokyo Night")

	initialWave := make([]float64, 48)
	var initRules []authvault.DomainCredentialRule
	var initSessions []authvault.EphemeralBrowserSession
	if vault != nil {
		initRules = vault.ListRules()
		initSessions = vault.ListSessions()
	}
	sv := &Services{
		Mgr:                  mgr,
		Vault:                vault,
		BT:                   bt,
		Toast:                nothing.NewToastManager(4),
		TasksSig:             ui.NewSignalFunc(mgr.List(), nil),
		SpeedWaveSig:         ui.NewSignalFunc(initialWave, nil),
		SelectedTaskSig:      ui.NewSignal(""),
		SearchQuerySig:       ui.NewSignal(""),
		NewDialogOpen:        ui.NewSignal(false),
		AboutDialogOpen:      ui.NewSignal(false),
		DropZoneOpen:         ui.NewSignal(false),
		AutoInterceptSig:     ui.NewSignal(true),
		StreamSniffSig:       ui.NewSignal(true),
		ClipWatchSig:         ui.NewSignal(true),
		AuthRulesSig:         ui.NewSignalFunc(initRules, nil),
		AuthSessionsSig:      ui.NewSignalFunc(initSessions, nil),
		TorrentURISig:        ui.NewSignal(""),
		TorrentMetaSig:       ui.NewSignal[*bittorrent.MetainfoSummary](nil),
		TorrentInspectingSig: ui.NewSignal(false),
		MirrorURLSig:         ui.NewSignal(""),
		MirrorSaveDirSig:     ui.NewSignal(mgr.DefaultSaveDir()),
		MirrorDepthSig:       ui.NewSignal(3),
		MirrorWorkersSig:     ui.NewSignal(6),
		MirrorBundleSig:      ui.NewSignal(true),
	}
	if initial := mgr.List(); len(initial) > 0 {
		sv.SelectedTaskSig.Set(initial[0].Spec.ID)
	}

	mods := []wb.Module{
		&transfersModule{},
		&torrentsModule{},
		&mirrorModule{},
		&authModule{},
		&integrationModule{},
	}
	kernel, err := wb.NewKernel(wb.AppSpec{
		ID:            "siphon",
		Title:         "Siphon",
		Version:       "v" + updater.AppVersion,
		StoreDir:      storeDir,
		DefaultLocale: "en",
		Modules:       mods,
	})
	if err != nil {
		return nil, err
	}
	wb.Provide[*Services](kernel, sv)
	kernel.Start()
	kernel.StatusBanner.Set("Ready · Listening for browser, clipboard, and command-line downloads")

	openTransfersTab(kernel)

	app := &App{
		storeDir:               storeDir,
		ThemeMgr:               tm,
		ThemeEditor:            theme.NewEditorState(),
		ZoomCtrl:               nothing.NewZoomController(100),
		PaletteCtrl:            nothing.NewPaletteController(),
		WinMgr:                 nothing.NewWindowManager(),
		Kernel:                 kernel,
		Svc:                    sv,
		WinMaximized:           ui.NewSignal(false),
		ActiveThemeSig:         ui.NewSignal("Siphon Midnight"),
		IsLightSig:             ui.NewSignal(false),
		RadiusSig:              ui.NewSignal(theme.RadiusRounded),
		EffectsOnSig:           ui.NewSignal(true),
		StartupAnimPrefSig:     ui.NewSignal(true),
		SplashActiveSig:        ui.NewSignal(false),
		SplashProgressOverride: -1,
		lastDarkTheme:          "Siphon Midnight",
		lastLightTheme:         "Siphon Daylight",
		CustomPaletteOpenSig:   ui.NewSignal(false),
		QuickDropURLSig:        ui.NewSignal(""),
		NewURLSig:              ui.NewSignal(""),
		NewFileNameSig:         ui.NewSignal(""),
		NewSaveDirSig:          ui.NewSignal(mgr.DefaultSaveDir()),
		NewSHA256Sig:           ui.NewSignal(""),
		NewConnSig:             ui.NewSignal(8),
		UpdateNoteSig:          ui.NewSignal("Current version v" + updater.AppVersion + " is ready."),
	}
	sv.AppRef = app

	cfg := app.loadAppearance()
	app.lastDarkTheme = fallbackStr(cfg.LastDarkID, "Siphon Midnight")
	app.lastLightTheme = fallbackStr(cfg.LastLightID, "Siphon Daylight")
	app.EffectsOnSig.Set(cfg.EnableEffects)
	app.StartupAnimPrefSig.Set(cfg.StartupSplash)
	sv.AutoInterceptSig.Set(cfg.AutoIntercept)
	sv.StreamSniffSig.Set(cfg.StreamSniff)
	sv.ClipWatchSig.Set(cfg.ClipWatch)
	if cfg.SpeedLimitBPS > 0 {
		mgr.Limiter().SetLimitBPS(cfg.SpeedLimitBPS)
	}
	app.SetCornerGeometry(cfg.CornerRadius)
	if cfg.CustomTheme != nil && cfg.ThemeID == cfg.CustomTheme.Name {
		cp := *cfg.CustomTheme
		app.customTheme = &cp
		pal := cp.ToPaletteTheme()
		app.ThemeMgr.SetPalette(pal)
		app.IsLightSig.Set(!pal.IsDark())
		app.ActiveThemeSig.Set(cp.Name)
	} else {
		app.ApplyThemePreset(fallbackStr(cfg.ThemeID, "Siphon Midnight"))
	}
	if cfg.ZoomPercent >= 75 && cfg.ZoomPercent <= 160 {
		app.ZoomCtrl.Set(cfg.ZoomPercent)
	}

	// Background engine and vault callbacks only set atomic dirty bits so UI signals remain 100% race-free.
	mgr.Subscribe(func() {
		sv.MarkDirty()
	})
	if vault != nil {
		vault.Subscribe(func() {
			sv.MarkAuthDirty()
		})
	}

	return app, nil
}

// EnableStartupSplash arms the animated launch sequence when opening the desktop window.
func (a *App) EnableStartupSplash() {
	if a.StartupAnimPrefSig.Peek() {
		a.ReplayStartupSplash()
	}
}

// SwitchWorkspace opens and focuses one of the 5 unified primary views.
func (a *App) SwitchWorkspace(id WorkspaceTabID) {
	a.Kernel.LeftOpen.Set(id == TabTransfers)
	a.Kernel.BottomOpen.Set(id == TabTransfers)
	switch id {
	case TabTransfers:
		openTransfersTab(a.Kernel)
	case TabBitTorrent:
		openTorrentsTab(a.Kernel)
	case TabSiteMirror:
		openMirrorTab(a.Kernel)
	case TabAuthVault:
		openAuthTab(a.Kernel)
	case TabCaptureRule:
		openIntegrationTab(a.Kernel)
	}
}

// RenderRoot renders the frameless chrome, slim vertical icon rail, modular workbench shell, overlays, and startup animation.
func (a *App) RenderRoot() {
	a.Svc.SyncOnUIThread()
	theme.Bind(a.ThemeMgr)
	zoom.Bind(a.ZoomCtrl)

	ui.ZStack().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.TextColor(s.Palette.Text),
	).Draw(func(p *ui.Painter, _ ui.Rect) {
		// When active downloads are running, schedule gentle frame ticks so live speed waves and progress shimmers flow smoothly.
		act, _, _ := a.Svc.Mgr.AggregateTelemetry()
		if act > 0 {
			a.Svc.SyncOnUIThread()
			if a.EffectsOnSig.Peek() && !p.ReduceMotion() {
				p.AnimationFrameRate(24)
			} else {
				p.AnimationFrameRate(4)
			}
		} else if a.Svc.TorrentInspectingSig.Peek() {
			a.Svc.SyncOnUIThread()
			p.AnimationFrameRate(10)
		}
	}).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Gap(0),
		).Children(func() {
			// 1. Sleek Frameless Client-Side TitleBar
			window.RenderTitleBar(window.TitleBarConfig{
				BrandIcon:     appicon.BrandGlyph,
				BrandTitle:    "Siphon",
				VersionBadge:  "v" + updater.AppVersion,
				Height:        36,
				EnableOSDrag:  true,
				ShowWinChrome: a.NativeWin != nil,
				Controls: window.WindowControlsConfig{
					Window:    a.NativeWin,
					Maximized: a.WinMaximized,
				},
				Menus: []window.MenuSpec{
					{
						Label: "Tasks",
						Populate: func(m *ui.Menu) {
							m.Item("New Download Task...").OnClick(func() { a.Svc.NewDialogOpen.Set(true) })
							m.Item("Open Magnet / Torrent...").OnClick(func() { a.SwitchWorkspace(TabBitTorrent) })
							m.Item("Mirror Website Offline...").OnClick(func() { a.SwitchWorkspace(TabSiteMirror) })
							m.Separator()
							m.Item("Pause All Active").OnClick(func() {
								go func() {
									for _, t := range a.Svc.Mgr.List() {
										a.Svc.Mgr.Pause(t.Spec.ID)
									}
									a.Svc.MarkDirty()
								}()
							})
							m.Item("Resume All Paused").OnClick(func() {
								go func() {
									for _, t := range a.Svc.Mgr.List() {
										a.Svc.Mgr.Resume(t.Spec.ID)
									}
									a.Svc.MarkDirty()
								}()
							})
							m.Item("Clear Completed History").OnClick(func() {
								n := a.Svc.Mgr.ClearCompleted()
								a.Svc.RefreshTasks()
								a.Svc.Toast.Push("History Cleaned", fmt.Sprintf("Cleared %d finished entry(s)", n), feedback.ToneNeutral)
							})
						},
					},
					{
						Label: "Appearance",
						Populate: func(m *ui.Menu) {
							m.Item("Toggle Light / Dark Theme").OnClick(func() { a.ToggleLightDark() })
							m.Item("Open Theme Studio...").OnClick(func() { a.SwitchWorkspace(TabCaptureRule) })
							m.Separator()
							for _, pr := range CuratedThemePresets() {
								target := pr
								m.Item("Theme: " + target.Title).OnClick(func() { a.ApplyThemePreset(target.ID) })
							}
							m.Separator()
							m.Item("Corner Style: Soft (8px)").OnClick(func() { a.SetCornerGeometry(theme.RadiusRounded) })
							m.Item("Corner Style: Compact (4px)").OnClick(func() { a.SetCornerGeometry(theme.RadiusCompact) })
							m.Item("Corner Style: Sharp (0px)").OnClick(func() { a.SetCornerGeometry(theme.RadiusSharp) })
						},
					},
					{
						Label: "View",
						Populate: func(m *ui.Menu) {
							m.Item("Toggle Sub-Categories Sidebar").OnClick(func() { a.Kernel.ToggleSlot(wb.SlotLeft) })
							m.Item("Toggle Live Segment Inspector").OnClick(func() { a.Kernel.ToggleSlot(wb.SlotBottom) })
							m.Item("Toggle Floating Quick Drop").OnClick(func() { a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek()) })
							m.Item("Command Palette...").OnClick(func() { a.PaletteCtrl.Open() })
						},
					},
					{
						Label: "Help",
						Populate: func(m *ui.Menu) {
							m.Item("Replay Launch Animation").OnClick(func() { a.ReplayStartupSplash() })
							m.Item("About Siphon & Check Updates...").OnClick(func() { a.Svc.AboutDialogOpen.Set(true) })
						},
					},
				},
				RenderRight: func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(0, 10)).Children(func() {
						// Live throughput pill with animated wave bars when active
						ui.Dynamic(func() {
							_ = a.Svc.TasksSig.Get()
							rt := theme.ActiveRadiusTokens()
							act, spd, _ := a.Svc.Mgr.AggregateTelemetry()
							spdColor := s.LightDark(s.Hex("#059669"), s.Hex("#34d399"))
							ui.Row().Style(
								s.Height(24),
								s.Padding(0, 10),
								s.Align(s.Center),
								s.Gap(6),
								s.Radius(rt.Pill),
								s.Background(s.Palette.Accent.Alpha(0.10)),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border),
							).Children(func() {
								if act > 0 && a.EffectsOnSig.Get() {
									loading.BarsWave(loading.Options{Size: 12, Color: spdColor})
								} else {
									ui.Box().Style(s.Width(7), s.Height(7), s.Radius(99), s.Background(spdColor))
								}
								ui.Text(fmt.Sprintf("%d active · %s", act, transfer.FormatRate(spd))).Style(
									s.Font("monospace"),
									s.FontSize(10.5),
									s.FontWeight(s.Semibold),
									s.TextColor(spdColor),
								)
							})
						})

						// Quick Sun/Moon theme switch pill
						ui.Dynamic(func() {
							isLight := a.IsLightSig.Get()
							rt := theme.ActiveRadiusTokens()
							ic := IconSun
							tip := "Light"
							if isLight {
								ic = IconMoon
								tip = "Dark"
							}
							ui.Row().Style(
								s.Height(24),
								s.Padding(0, 8),
								s.Align(s.Center),
								s.Gap(4),
								s.Radius(rt.SM),
								s.Background(s.Palette.Surface),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border),
								s.Cursor(s.CursorPointer),
								s.Hover(s.BorderColor(s.Palette.Accent)),
							).OnClick(func() {
								a.ToggleLightDark()
							}).Children(func() {
								ui.Box().Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Text)).Children(func() { ui.Icon(ic) })
								ui.Text(tip).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
							})
						})

						button.SecondarySM("Quick Drop", func() {
							a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek())
						})
						button.PrimarySM("+ Add Task", func() {
							a.Svc.NewDialogOpen.Set(true)
						})
					})
				},
			})

			// 2. Main Body: Slim Left Icon Rail + Modular Workbench Shell
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(0),
				s.Grow(1),
				s.MinHeight(0),
				s.Gap(0),
			).Children(func() {
				a.renderSlimPrimaryRail()

				ui.Box().Style(
					s.Width(0),
					s.Grow(1),
					s.Height(s.Fill),
					s.MinWidth(0),
				).Children(func() {
					wb.RenderShell(a.Kernel, wb.ShellOptions{
						FillHeight:  true,
						HideTopBar:  true,
						LeftWidth:   220,
						BottomH:     154,
						WelcomeText: "Choose a view on the left rail or click + Add Task to begin.",
					})
				})
			})
		})

		// 3. Floating Quick Drop-Zone Mini Overlay
		ui.Show(a.Svc.DropZoneOpen.Get, func() {
			a.renderQuickDropOverlay()
		})

		// 4. Modals & Command Palette
		a.renderNewDownloadModal()
		a.renderAboutModal()
		a.mountCommandPalette()
		feedback.RenderToastViewport(a.Svc.Toast)

		// 5. Choreographed Startup Animation Overlay
		ui.Show(a.SplashActiveSig.Get, func() {
			a.renderStartupSplashOverlay()
		})
	})
}

func (a *App) renderSlimPrimaryRail() {
	entries := DefaultWorkspaceEntries()

	ui.Column().Style(
		s.Width(68),
		s.Height(s.Fill),
		s.Shrink(0),
		s.Padding(10, 6),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Background(s.LightDark(s.Hex("#eef2f8"), s.Hex("#0d1323"))),
		s.BorderWidth(0, 1, 0, 0),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		// Top Navigation Icons
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			for _, ent := range entries {
				item := ent
				ui.Dynamic(func() {
					active := a.Kernel.ActiveTabID.Get() == string(item.ID)
					rt := theme.ActiveRadiusTokens()
					tileBg := s.Transparent
					fg := s.Palette.TextMuted
					if active {
						tileBg = s.Palette.Accent.Alpha(0.16)
						fg = s.Palette.Accent
					}

					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
					).OnClick(func() {
						a.SwitchWorkspace(item.ID)
					}).Children(func() {
						// Active left glowing accent bar
						barCol := s.Transparent
						if active {
							barCol = s.Palette.Accent
						}
						ui.Box().Style(
							s.Width(3),
							s.Height(24),
							s.Radius(2),
							s.Background(barCol),
						)

						ui.Column().Style(
							s.Width(0),
							s.Grow(1),
							s.Padding(7, 2),
							s.Align(s.Center),
							s.Gap(3),
							s.Radius(rt.MD),
							s.Background(tileBg),
							s.Hover(s.Background(s.Palette.Accent.Alpha(0.10))),
						).Children(func() {
							ui.Box().Style(s.Width(19), s.Height(19), s.TextColor(fg)).Children(func() {
								ui.Icon(item.Icon)
							})
							ui.Text(item.ShortLabel).Style(
								s.FontSize(9.5),
								s.FontWeight(s.Semibold),
								s.TextColor(fg),
								s.SingleLine(true),
							)
						})
					})
				})
			}
		})

		// Bottom Quick-Action Icon Stack (Add Task, Theme Toggle, Drop Zone, About/Intro)
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Dynamic(func() {
				rt := theme.ActiveRadiusTokens()
				// Glowing Gradient + Button
				ui.Box().Style(
					s.Width(42),
					s.Height(42),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Radius(max(rt.MD, 10)),
					ui.GradientFill(ui.LinearGradient{
						From:  s.Hex("#0ea5e9"),
						To:    s.Hex("#10b981"),
						Angle: 135,
						Oklab: true,
					}),
					s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.Hex("#06b6d4").Alpha(0.36)}),
					s.Cursor(s.CursorPointer),
				).OnClick(func() {
					a.Svc.NewDialogOpen.Set(true)
				}).Children(func() {
					ui.Box().Style(s.Width(18), s.Height(18), s.TextColor(s.Hex("#ffffff"))).Children(func() {
						ui.Icon(icons.Plus)
					})
				})
			})

			railSmallIconBtn := func(ic *ui.SVG, onClick func()) {
				ui.Dynamic(func() {
					rt := theme.ActiveRadiusTokens()
					ui.Box().Style(
						s.Width(36),
						s.Height(32),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Radius(rt.SM),
						s.TextColor(s.Palette.TextMuted),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text)),
					).OnClick(onClick).Children(func() {
						ui.Box().Style(s.Width(16), s.Height(16)).Children(func() { ui.Icon(ic) })
					})
				})
			}

			ui.Dynamic(func() {
				if a.IsLightSig.Get() {
					railSmallIconBtn(IconMoon, func() { a.ToggleLightDark() })
				} else {
					railSmallIconBtn(IconSun, func() { a.ToggleLightDark() })
				}
			})
			railSmallIconBtn(IconDropTarget, func() { a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek()) })
			railSmallIconBtn(IconSparkles, func() { a.Svc.AboutDialogOpen.Set(true) })
		})
	})
}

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
					ui.Box().Style(s.Width(15), s.Height(15)).Children(func() { ui.Icon(IconDropTarget) })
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
		button.Primary("Start Instant Download", func() {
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
				input.Field("Download Links", "Supports HTTP/HTTPS, Magnet URIs, .torrent paths, and .m3u8 media playlists", "", func() {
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
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
						input.Field("Save To Folder", "", "", func() {
							input.Text(a.NewSaveDirSig, input.TextOptions{
								Placeholder: a.Svc.Mgr.DefaultSaveDir(),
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
						input.Field("Expected SHA-256 Checksum (Optional)", "Verified automatically on finish", "", func() {
							input.Text(a.NewSHA256Sig, input.TextOptions{
								Placeholder: "64-character hex digest",
							})
						})
					})
				})
			})
		},
		Footer: func() {
			button.Secondary("Cancel", func() { a.Svc.NewDialogOpen.Set(false) })
			button.Primary("Submit Task", func() {
				lines := strings.Split(a.NewURLSig.Peek(), "\n")
				var urls []string
				for _, ln := range lines {
					if u := strings.TrimSpace(ln); u != "" {
						urls = append(urls, u)
					}
				}
				if len(urls) == 0 {
					a.Svc.Toast.Push("Empty Link", "Paste at least one download URL or magnet link", feedback.ToneWarning)
					return
				}
				var lastID, lastName string
				added := 0
				for _, u := range urls {
					fn := ""
					sha := ""
					if len(urls) == 1 {
						fn = a.NewFileNameSig.Peek()
						sha = a.NewSHA256Sig.Peek()
					}
					snap, err := a.Svc.Mgr.Submit(core.TaskSpec{
						URI:            u,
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
			})
		},
	})
}

func (a *App) renderAboutModal() {
	dialog.Render(dialog.Config{
		Open:     a.Svc.AboutDialogOpen,
		Title:    "About Siphon",
		Subtitle: "High-Speed Multi-Protocol Download & Offline Website Workbench",
		Width:    460,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Padding(6, 0)).Children(func() {
				if bmp := appicon.Bitmap64(); bmp != nil {
					ui.Image(bmp).Style(s.Width(64), s.Height(64))
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text("Siphon").Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
					badge.Pill("v"+updater.AppVersion, badge.ToneAccent)
				})
				ui.Text("Fast multi-connection downloads, magnet & torrent swarms, signed-in browser capture, and complete offline website archiving.").
					Style(s.FontSize(11.5), s.TextAlign(s.Center), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
				ui.Text(updater.AppCopyright+" · "+updater.AppLicenseName).
					Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.TextMuted))

				ui.Dynamic(func() {
					ui.Text(a.UpdateNoteSig.Get()).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.Accent))
				})
			})
		},
		Footer: func() {
			button.Secondary("Replay Intro", func() {
				a.Svc.AboutDialogOpen.Set(false)
				a.ReplayStartupSplash()
			})
			button.Secondary("Check Updates", func() {
				a.UpdateNoteSig.Set("Checking GitHub Releases...")
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					defer cancel()
					res := updater.CheckLatest(ctx, updater.AppVersion)
					msg := "Up to date (v" + updater.AppVersion + ")"
					if res.Status == updater.StatusUpdateAvailable {
						msg = "New update available: v" + res.LatestVersion
					} else if res.Status == updater.StatusNoReleaseYet {
						msg = "Running latest build v" + updater.AppVersion
					}
					a.UpdateNoteSig.Set(msg)
					a.Svc.MarkDirty()
				}()
			})
			button.Primary("Close", func() { a.Svc.AboutDialogOpen.Set(false) })
		},
	})
}

func (a *App) mountCommandPalette() {
	palette.Mount(a.PaletteCtrl, func() []palette.Entry {
		entries := []palette.Entry{
			{
				ID: "act.new", Title: "Tasks: Add New Download Task",
				Keywords: "new add grab url http magnet download batch",
				OnSelect: func() { a.Svc.NewDialogOpen.Set(true) },
			},
			{
				ID: "act.theme.toggle", Title: "Appearance: Toggle Light / Dark Mode",
				Keywords: "theme light dark daylight midnight switch",
				OnSelect: func() { a.ToggleLightDark() },
			},
			{
				ID: "act.splash", Title: "Motion: Replay Launch Animation",
				Keywords: "splash intro animation launch replay",
				OnSelect: func() { a.ReplayStartupSplash() },
			},
			{
				ID: "act.dropzone", Title: "Window: Toggle Floating Quick Drop Zone",
				Keywords: "drop zone floating mini panel",
				OnSelect: func() { a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek()) },
			},
		}
		for _, ent := range DefaultWorkspaceEntries() {
			target := ent
			entries = append(entries, palette.Entry{
				ID:       "nav." + string(target.ID),
				Title:    "Go to: " + target.Title,
				Keywords: target.Title + " " + target.Description,
				OnSelect: func() { a.SwitchWorkspace(target.ID) },
			})
		}
		for _, pr := range CuratedThemePresets() {
			preset := pr
			entries = append(entries, palette.Entry{
				ID:       "preset." + preset.ID,
				Title:    "Theme: " + preset.Title,
				Keywords: "theme palette " + preset.Title + " " + preset.Subtitle,
				OnSelect: func() { a.ApplyThemePreset(preset.ID) },
			})
		}
		return entries
	}, func(id string) {
		a.Kernel.StatusBanner.Set("Executed command: " + id)
	})
}
