// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/scriptk1d/nothing"
	"github.com/scriptk1d/nothing/autostart"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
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
	"github.com/scriptk1d/siphon/pkg/i18n"
	"github.com/scriptk1d/siphon/pkg/ipc"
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
	TabSettings    WorkspaceTabID = "settings"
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
		{ID: TabCaptureRule, ShortLabel: "Themes", Title: "Theme Studio", Description: "Curated dark and light themes, corner geometry, and custom palettes", Icon: IconPalette, Order: 50},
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
	RecentNotifOpen      *ui.Signal[bool]
	Confirm              *ConfirmActionState
	IPCServer            *ipc.Server
	LangSig              *ui.Signal[string]
	AutoInterceptSig     *ui.Signal[bool]
	StreamSniffSig       *ui.Signal[bool]
	ClipWatchSig         *ui.Signal[bool]
	MaxActiveSig         *ui.Signal[int]
	AutoCategorySig      *ui.Signal[bool]
	ProxyModeSig         *ui.Signal[string]
	ProxyURLSig          *ui.Signal[string]
	ExtraTrackersSig     *ui.Signal[string]
	HashingTaskSig       *ui.Signal[string]
	MinInterceptMBSig    *ui.Signal[int]
	ChromiumExtIDSig     *ui.Signal[string]
	clipTracker          *clipboardTracker
	SnifferDialogOpen    *ui.Signal[bool]
	SniffedResourcesSig  *ui.Signal[[]ipc.SniffedResource]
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
	forceDirty           atomic.Bool
	authDirty            atomic.Bool
	torrentDirty         atomic.Bool
	inspectGen           atomic.Uint64
	pendingMetaMu        sync.Mutex
	pendingMeta          *bittorrent.MetainfoSummary
	pendingMetaErr       string
	pendingMetaGen       uint64
	pendingMetaURI       string
	pendingUIMu          sync.Mutex
	pendingUI            []func()
	pendingUIDirty       atomic.Bool
	dialogActive         atomic.Int32
	opActive             atomic.Int32
	actionQ              taskActionQueue
	lastTaskSyncNano     atomic.Int64
	lastActiveCount      atomic.Int32
	wakeMu               sync.Mutex
	wakeFn               func()
	wakePending          atomic.Bool
}

const taskRefreshThrottle = 350 * time.Millisecond

// SetWindowWake registers a thread-safe callback that schedules SyncOnUIThread on the main UI thread.
func (sv *Services) SetWindowWake(fn func()) {
	if sv == nil {
		return
	}
	sv.wakeMu.Lock()
	sv.wakeFn = fn
	sv.wakeMu.Unlock()
}

func (sv *Services) wakeUI() {
	if sv == nil {
		return
	}
	if !sv.wakePending.CompareAndSwap(false, true) {
		return
	}
	sv.wakeMu.Lock()
	fn := sv.wakeFn
	sv.wakeMu.Unlock()
	if fn != nil {
		fn()
	} else {
		sv.wakePending.Store(false)
	}
}

// MarkDirty flags background progress changes safely from any goroutine without touching UI signals.
func (sv *Services) MarkDirty() {
	sv.dirty.Store(true)
	act, _, _ := sv.Mgr.AggregateTelemetry()
	if int32(act) != sv.lastActiveCount.Load() {
		sv.forceDirty.Store(true)
		sv.wakeUI()
		return
	}
	if time.Now().UnixNano()-sv.lastTaskSyncNano.Load() >= int64(taskRefreshThrottle) {
		sv.wakeUI()
	}
}

// MarkForceDirty flags an immediate state transition (Pause, Resume, Cancel, Remove, Submit) and wakes the UI.
func (sv *Services) MarkForceDirty() {
	sv.forceDirty.Store(true)
	sv.dirty.Store(true)
	sv.wakeUI()
}

// RunTaskAction runs a manager control action off the UI thread and immediately flushes the resulting state.
func (sv *Services) RunTaskAction(fn func()) {
	if sv == nil || fn == nil {
		return
	}
	sv.opActive.Add(1)
	sv.wakeUI()
	sv.actionQ.enqueue(fn, func() {
		sv.opActive.Add(-1)
		sv.MarkForceDirty()
	})
}

// MarkAuthDirty flags credential or browser-session updates safely from any goroutine.
func (sv *Services) MarkAuthDirty() {
	sv.authDirty.Store(true)
	sv.wakeUI()
}

// BeginTorrentInspect advances the inspection generation token so stale callbacks are discarded.
func (sv *Services) BeginTorrentInspect() uint64 {
	return sv.inspectGen.Add(1)
}

// DeliverTorrentInspect queues an async torrent inspection result for application on the UI thread.
func (sv *Services) DeliverTorrentInspect(meta *bittorrent.MetainfoSummary, errMsg string) {
	src := ""
	if meta != nil {
		src = strings.TrimSpace(meta.SourceURI)
	}
	sv.DeliverTorrentInspectFor(0, src, meta, errMsg)
}

// DeliverTorrentInspectFor queues an async torrent inspection result tagged with its request generation and source URI.
func (sv *Services) DeliverTorrentInspectFor(gen uint64, sourceURI string, meta *bittorrent.MetainfoSummary, errMsg string) {
	sv.pendingMetaMu.Lock()
	sv.pendingMeta = meta
	sv.pendingMetaErr = errMsg
	sv.pendingMetaGen = gen
	sv.pendingMetaURI = strings.TrimSpace(sourceURI)
	sv.pendingMetaMu.Unlock()
	sv.torrentDirty.Store(true)
	sv.wakeUI()
}

// EnqueueUI schedules fn to run safely on the UI thread on the next sync pass.
func (sv *Services) EnqueueUI(fn func()) {
	if sv == nil || fn == nil {
		return
	}
	sv.pendingUIMu.Lock()
	sv.pendingUI = append(sv.pendingUI, fn)
	sv.pendingUIMu.Unlock()
	sv.pendingUIDirty.Store(true)
	sv.wakeUI()
}

// HasPendingUI reports whether queued UI callbacks or an active native picker dialog need frame polling.
func (sv *Services) HasPendingUI() bool {
	if sv == nil {
		return false
	}
	return sv.pendingUIDirty.Load() || sv.dialogActive.Load() > 0 || sv.opActive.Load() > 0
}

// HasImmediateWork reports whether a discrete state transition or UI callback is waiting to flush.
func (sv *Services) HasImmediateWork() bool {
	if sv == nil {
		return false
	}
	return sv.forceDirty.Load() || sv.authDirty.Load() || sv.torrentDirty.Load() || sv.pendingUIDirty.Load()
}

// HasDirty reports whether throttled background progress updates are pending.
func (sv *Services) HasDirty() bool {
	if sv == nil {
		return false
	}
	return sv.dirty.Load()
}

func (sv *Services) applyTaskListOnUIThread() {
	sv.dirty.Store(false)
	sv.forceDirty.Store(false)
	sv.lastTaskSyncNano.Store(time.Now().UnixNano())
	act, _, _ := sv.Mgr.AggregateTelemetry()
	sv.lastActiveCount.Store(int32(act))
	list := sv.Mgr.List()
	sv.TasksSig.Set(list)
	sv.SpeedWaveSig.Set(sv.Mgr.RecordSpeedSample())
	curSel := sv.SelectedTaskSig.Peek()
	if len(list) == 0 {
		if curSel != "" {
			sv.SelectedTaskSig.Set("")
		}
		return
	}
	foundSel := false
	for _, item := range list {
		if item.Spec.ID == curSel {
			foundSel = true
			break
		}
	}
	if !foundSel {
		sv.SelectedTaskSig.Set(list[0].Spec.ID)
	}
}

// RefreshTasks pulls the latest snapshot list and speed waveform into UI signals (must be called on UI thread).
func (sv *Services) RefreshTasks() {
	sv.applyTaskListOnUIThread()
}

// SyncOnUIThread flushes pending background progress, vault, or inspection updates safely outside Draw().
func (sv *Services) SyncOnUIThread() {
	sv.wakePending.Store(false)
	act, _, _ := sv.Mgr.AggregateTelemetry()
	force := sv.forceDirty.Swap(false)
	if int32(act) != sv.lastActiveCount.Load() {
		force = true
	}
	if force || (sv.dirty.Load() && time.Now().UnixNano()-sv.lastTaskSyncNano.Load() >= int64(taskRefreshThrottle)) {
		sv.applyTaskListOnUIThread()
	}
	if sv.authDirty.Swap(false) && sv.Vault != nil {
		sv.AuthRulesSig.Set(sv.Vault.ListRules())
		sv.AuthSessionsSig.Set(sv.Vault.ListSessions())
	}
	if sv.pendingUIDirty.Swap(false) {
		sv.pendingUIMu.Lock()
		fns := sv.pendingUI
		sv.pendingUI = nil
		sv.pendingUIMu.Unlock()
		for _, fn := range fns {
			fn()
		}
	}
	if sv.torrentDirty.Swap(false) {
		sv.pendingMetaMu.Lock()
		meta := sv.pendingMeta
		errMsg := sv.pendingMetaErr
		gen := sv.pendingMetaGen
		srcURI := sv.pendingMetaURI
		sv.pendingMeta = nil
		sv.pendingMetaErr = ""
		sv.pendingMetaGen = 0
		sv.pendingMetaURI = ""
		sv.pendingMetaMu.Unlock()
		staleGen := gen != 0 && gen != sv.inspectGen.Load()
		curURI := strings.TrimSpace(sv.TorrentURISig.Peek())
		if srcURI == "" && meta != nil {
			srcURI = strings.TrimSpace(meta.SourceURI)
		}
		staleURI := srcURI != "" && curURI != srcURI
		if !staleGen {
			sv.TorrentInspectingSig.Set(false)
		}
		if staleGen || staleURI {
			// Discard stale inspection callback so it never clobbers newer user input.
		} else if errMsg != "" {
			sv.Toast.Push(sv.TPeek("toast.inspection_error"), errMsg, feedback.ToneDanger)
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
	NewMirrorsSig  *ui.Signal[string]
	NewFileNameSig *ui.Signal[string]
	NewSaveDirSig  *ui.Signal[string]
	NewSHA256Sig   *ui.Signal[string]
	NewConnSig     *ui.Signal[int]
	UpdateCtrl     *updater.Controller

	// System Tray & Startup preferences
	MinimizeToTraySig *ui.Signal[bool]
	LaunchAtLoginSig  *ui.Signal[bool]
	StartSilentSig    *ui.Signal[bool]
	TrayAvailable     bool
	OnRequestQuit     func()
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
		RecentNotifOpen:      ui.NewSignal(false),
		Confirm:              newConfirmActionState(),
		LangSig:              ui.NewSignal(i18n.DetectSystemLang()),
		AutoInterceptSig:     ui.NewSignal(true),
		StreamSniffSig:       ui.NewSignal(true),
		ClipWatchSig:         ui.NewSignal(true),
		MaxActiveSig:         ui.NewSignal(5),
		AutoCategorySig:      ui.NewSignal(false),
		ProxyModeSig:         ui.NewSignal(authvault.ProxyModeSystem),
		ProxyURLSig:          ui.NewSignal(""),
		ExtraTrackersSig:     ui.NewSignal(""),
		HashingTaskSig:       ui.NewSignal(""),
		MinInterceptMBSig:    ui.NewSignal(1),
		clipTracker:          newClipboardTracker(),
		ChromiumExtIDSig:     ui.NewSignal(""),
		SnifferDialogOpen:    ui.NewSignal(false),
		SniffedResourcesSig:  ui.NewSignalFunc([]ipc.SniffedResource(nil), nil),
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
		&settingsModule{},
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
	for _, lang := range i18n.SupportedLanguages() {
		kernel.RegisterTranslations(lang.Code, i18n.Catalog(lang.Code))
	}
	wb.Provide[*Services](kernel, sv)
	kernel.Start()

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
		NewMirrorsSig:          ui.NewSignal(""),
		NewFileNameSig:         ui.NewSignal(""),
		NewSaveDirSig:          ui.NewSignal(mgr.DefaultSaveDir()),
		NewSHA256Sig:           ui.NewSignal(""),
		NewConnSig:             ui.NewSignal(8),
		UpdateCtrl:             updater.NewSiphonController(updater.AppVersion),
		MinimizeToTraySig:      ui.NewSignal(true),
		LaunchAtLoginSig:       ui.NewSignal(false),
		StartSilentSig:         ui.NewSignal(false),
	}
	sv.AppRef = app
	app.initUpdaterController()

	cfg := app.loadAppearance()
	app.lastDarkTheme = fallbackStr(cfg.LastDarkID, "Siphon Midnight")
	app.lastLightTheme = fallbackStr(cfg.LastLightID, "Siphon Daylight")
	app.EffectsOnSig.Set(cfg.EnableEffects)
	app.StartupAnimPrefSig.Set(cfg.StartupSplash)
	app.MinimizeToTraySig.Set(cfg.MinimizeToTray)
	app.LaunchAtLoginSig.Set(cfg.LaunchAtLogin)
	app.StartSilentSig.Set(cfg.StartSilent)
	if strings.TrimSpace(cfg.Language) != "" {
		sv.LangSig.Set(i18n.NormalizeLang(cfg.Language))
	}
	activeLang := sv.LangSig.Peek()
	if kernel.Locale != nil {
		kernel.Locale.Set(activeLang)
	}
	kernel.StatusBanner.Set(i18n.T(activeLang, "status.ready"))
	for _, tab := range kernel.Tabs.Peek() {
		if tab != nil && tab.Title != nil {
			tab.Title.Set(sv.TabTitle(WorkspaceTabID(tab.ID)))
		}
	}
	sv.AutoInterceptSig.Set(cfg.AutoIntercept)
	sv.StreamSniffSig.Set(cfg.StreamSniff)
	sv.ClipWatchSig.Set(cfg.ClipWatch)
	if cfg.MinInterceptMB >= 0 {
		sv.MinInterceptMBSig.Set(cfg.MinInterceptMB)
	}
	sv.ChromiumExtIDSig.Set(cfg.ChromiumExtID)
	if cfg.SpeedLimitBPS > 0 {
		mgr.Limiter().SetLimitBPS(cfg.SpeedLimitBPS)
	}
	if strings.TrimSpace(cfg.DefaultSaveDir) != "" {
		if err := mgr.SetDefaultSaveDir(cfg.DefaultSaveDir); err == nil {
			app.NewSaveDirSig.Set(mgr.DefaultSaveDir())
			sv.MirrorSaveDirSig.Set(mgr.DefaultSaveDir())
		}
	}
	if cfg.DefaultConnections >= 1 && cfg.DefaultConnections <= 32 {
		app.NewConnSig.Set(cfg.DefaultConnections)
	}
	if cfg.MaxActiveTasks != nil && *cfg.MaxActiveTasks >= 0 && *cfg.MaxActiveTasks <= 16 {
		sv.MaxActiveSig.Set(*cfg.MaxActiveTasks)
		mgr.SetMaxActiveTasks(*cfg.MaxActiveTasks)
	}
	sv.AutoCategorySig.Set(cfg.AutoCategoryDirs)
	mgr.SetAutoCategoryDirs(cfg.AutoCategoryDirs)
	if cfg.ProxyMode != "" {
		sv.ProxyModeSig.Set(cfg.ProxyMode)
	}
	sv.ProxyURLSig.Set(cfg.ProxyURL)
	if vault != nil {
		_ = vault.SetProxy(sv.ProxyModeSig.Peek(), cfg.ProxyURL)
	}
	sv.ExtraTrackersSig.Set(cfg.ExtraTrackers)
	if bt != nil && strings.TrimSpace(cfg.ExtraTrackers) != "" {
		bt.SetExtraTrackers(strings.Split(cfg.ExtraTrackers, "\n"))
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

// AutostartConfig builds the cross-platform OS login registration spec for Siphon.
func (a *App) AutostartConfig() autostart.Config {
	var extra []string
	if a.StartSilentSig != nil && a.StartSilentSig.Peek() {
		extra = []string{"--silent"}
	}
	return autostart.Config{
		AppID:       appicon.AppReverseID,
		DisplayName: "Siphon",
		Description: "High-speed download and offline site workbench",
		ExtraArgs:   extra,
	}
}

// SyncAutostartState aligns LaunchAtLoginSig with the live OS autostart registration.
func (a *App) SyncAutostartState() {
	if a == nil || a.LaunchAtLoginSig == nil {
		return
	}
	enabled, _ := autostart.IsEnabled(a.AutostartConfig())
	if a.LaunchAtLoginSig.Peek() != enabled {
		a.LaunchAtLoginSig.Set(enabled)
	}
}

// SetLaunchAtLogin enables or disables OS launch-at-login and persists the preference.
func (a *App) SetLaunchAtLogin(enabled bool) error {
	cfg := a.AutostartConfig()
	var err error
	if enabled {
		err = autostart.Enable(cfg)
	} else {
		err = autostart.Disable(cfg)
	}
	if err != nil {
		cur, _ := autostart.IsEnabled(cfg)
		a.LaunchAtLoginSig.Set(cur)
		return err
	}
	a.LaunchAtLoginSig.Set(enabled)
	a.saveAppearance()
	return nil
}

// SetStartSilent toggles silent tray startup and refreshes the OS autostart entry when enabled.
func (a *App) SetStartSilent(enabled bool) error {
	a.StartSilentSig.Set(enabled)
	a.saveAppearance()
	if a.LaunchAtLoginSig != nil && a.LaunchAtLoginSig.Peek() {
		return autostart.Enable(a.AutostartConfig())
	}
	return nil
}

// HideToTray hides the main window to the system tray when a tray icon is active.
func (a *App) HideToTray() {
	if a != nil && a.NativeWin != nil && a.TrayAvailable {
		a.NativeWin.Hide()
	}
}

// ShowFromTray restores and focuses the main desktop window from the system tray.
func (a *App) ShowFromTray() {
	if a != nil && a.NativeWin != nil {
		a.NativeWin.Show()
		a.NativeWin.Focus()
	}
}

// HandleWindowClose hides to the system tray when enabled, otherwise quits cleanly.
func (a *App) HandleWindowClose() {
	if a == nil {
		return
	}
	if a.MinimizeToTraySig != nil && a.MinimizeToTraySig.Peek() && a.TrayAvailable && a.NativeWin != nil {
		a.NativeWin.Hide()
		return
	}
	if !a.RequestCloseWithGuard() {
		return
	}
	a.forceQuitNow()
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
	case TabSettings:
		openSettingsTab(a.Kernel)
	}
}

// RenderRoot renders the frameless chrome, slim vertical icon rail, modular workbench shell, overlays, and startup animation.
func (a *App) RenderRoot() {
	if ctx := ui.Current(); ctx != nil {
		a.Svc.SetWindowWake(func() {
			ctx.Post(a.Svc.SyncOnUIThread)
		})
	}
	a.Svc.SyncOnUIThread()
	theme.Bind(a.ThemeMgr)
	zoom.Bind(a.ZoomCtrl)
	ui.AfterFrame(func() {
		a.Svc.SyncOnUIThread()
	})

	ui.ZStack().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.TextColor(s.Palette.Text),
	).Draw(func(p *ui.Painter, _ ui.Rect) {
		// Never mutate reactive signals inside Draw(); schedule throttled repaints and let AfterFrame flush state cleanly.
		if a.Svc.HasImmediateWork() {
			p.RepaintAfter(16 * time.Millisecond)
			return
		}
		if a.Svc.HasPendingUI() || a.Svc.TorrentInspectingSig.Peek() {
			p.RepaintAfter(50 * time.Millisecond)
			return
		}
		act, _, _ := a.Svc.Mgr.AggregateTelemetry()
		if act > 0 || a.Svc.HasDirty() {
			p.RepaintAfter(taskRefreshThrottle)
		}
	}).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Gap(0),
		).Children(func() {
			// 1. Sleek Frameless Client-Side TitleBar
			ui.Dynamic(func() {
				_ = a.Svc.LangSig.Get()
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
						OnClose:   a.HandleWindowClose,
					},
					Menus: []window.MenuSpec{
						{
							Label: a.Svc.T("menu.tasks"),
							Populate: func(m *ui.Menu) {
								m.Item(a.Svc.TPeek("menu.tasks.new")).OnClick(func() { a.Svc.NewDialogOpen.Set(true) })
								m.Item(a.Svc.TPeek("menu.tasks.import_urls")).OnClick(func() {
									a.Svc.PickURLListFile(a.Svc.TPeek("picker.import_url_list"), func(txt string) {
										a.NewURLSig.Set(txt)
										a.Svc.NewDialogOpen.Set(true)
									})
								})
								m.Item(a.Svc.TPeek("transfers.action.export_links")).OnClick(func() {
									exp := core.ExportQueueURIs(a.Svc.Mgr.List())
									if exp == "" {
										a.Svc.Toast.Push(a.Svc.TPeek("toast.queue_empty.title"), a.Svc.TPeek("toast.queue_empty.msg"), feedback.ToneNeutral)
										return
									}
									a.Svc.CopyTextToClipboard(exp, a.Svc.TPeek("transfers.toast.link_copied"))
								})
								m.Item(a.Svc.TPeek("menu.tasks.open_torrent")).OnClick(func() { a.SwitchWorkspace(TabBitTorrent) })
								m.Item(a.Svc.TPeek("menu.tasks.mirror_site")).OnClick(func() { a.SwitchWorkspace(TabSiteMirror) })
								m.Separator()
								m.Item(a.Svc.TPeek("tray.pause_all")).OnClick(func() {
									a.Svc.RunTaskAction(func() {
										for _, t := range a.Svc.Mgr.List() {
											a.Svc.Mgr.Pause(t.Spec.ID)
										}
									})
								})
								m.Item(a.Svc.TPeek("tray.resume_all")).OnClick(func() {
									a.Svc.RunTaskAction(func() {
										for _, t := range a.Svc.Mgr.List() {
											a.Svc.Mgr.Resume(t.Spec.ID)
										}
									})
								})
								m.Item(a.Svc.TPeek("menu.tasks.clear_history")).OnClick(func() {
									n := a.Svc.Mgr.ClearCompleted()
									a.Svc.RefreshTasks()
									a.Svc.Toast.Push(a.Svc.TPeek("toast.history_cleaned.title"), a.Svc.TPeek("toast.history_cleaned.msg", n), feedback.ToneNeutral)
								})
								m.Separator()
								m.Item(a.Svc.TPeek("tray.quit")).OnClick(func() {
									if a.OnRequestQuit != nil {
										a.OnRequestQuit()
									} else if a.NativeWin != nil {
										a.NativeWin.Close()
									}
								})
							},
						},
						{
							Label: a.Svc.T("menu.appearance"),
							Populate: func(m *ui.Menu) {
								m.Item(a.Svc.TPeek("menu.appearance.toggle_theme")).OnClick(func() { a.ToggleLightDark() })
								m.Item(a.Svc.TPeek("menu.appearance.theme_studio")).OnClick(func() { a.SwitchWorkspace(TabCaptureRule) })
								m.Separator()
								for _, pr := range CuratedThemePresets() {
									target := pr
									m.Item(a.Svc.TPeek("menu.appearance.theme_prefix", target.Title)).OnClick(func() { a.ApplyThemePreset(target.ID) })
								}
								m.Separator()
								m.Item(a.Svc.TPeek("menu.appearance.corner_soft")).OnClick(func() { a.SetCornerGeometry(theme.RadiusRounded) })
								m.Item(a.Svc.TPeek("menu.appearance.corner_compact")).OnClick(func() { a.SetCornerGeometry(theme.RadiusCompact) })
								m.Item(a.Svc.TPeek("menu.appearance.corner_sharp")).OnClick(func() { a.SetCornerGeometry(theme.RadiusSharp) })
								m.Separator()
								for _, lang := range i18n.SupportedLanguages() {
									l := lang
									m.Item(a.Svc.TPeek("menu.appearance.language_prefix", l.NativeName)).OnClick(func() { a.SetLanguage(l.Code) })
								}
							},
						},
						{
							Label: a.Svc.T("menu.view"),
							Populate: func(m *ui.Menu) {
								m.Item(a.Svc.TPeek("menu.view.toggle_categories")).OnClick(func() { a.Kernel.ToggleSlot(wb.SlotLeft) })
								m.Item(a.Svc.TPeek("menu.view.toggle_inspector")).OnClick(func() { a.Kernel.ToggleSlot(wb.SlotBottom) })
								m.Item(a.Svc.TPeek("menu.view.toggle_dropzone")).OnClick(func() { a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek()) })
								m.Item(a.Svc.TPeek("menu.view.hide_tray")).OnClick(func() { a.HideToTray() })
								m.Item(a.Svc.TPeek("menu.view.command_palette")).OnClick(func() { a.PaletteCtrl.Open() })
							},
						},
						{
							Label: a.Svc.T("menu.help"),
							Populate: func(m *ui.Menu) {
								m.Item(a.Svc.TPeek("menu.help.replay_intro")).OnClick(func() { a.ReplayStartupSplash() })
								m.Item(a.Svc.TPeek("menu.help.settings")).OnClick(func() { a.SwitchWorkspace(TabSettings) })
								m.Item(a.Svc.TPeek("menu.help.about_updates")).OnClick(func() { a.OpenAboutAndCheckUpdates() })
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
									ui.Text(a.Svc.T("topbar.active_speed", act, transfer.FormatRate(spd))).Style(
										s.Font("monospace"),
										s.FontSize(10.5),
										s.FontWeight(s.Semibold),
										s.TextColor(spdColor),
									)
								})
							})

							a.renderSnifferPill()
							a.renderRecentNotificationsPill()
							// Quick Sun/Moon theme switch pill
							ui.Dynamic(func() {
								isLight := a.IsLightSig.Get()
								rt := theme.ActiveRadiusTokens()
								ic := IconSun
								tip := a.Svc.T("topbar.theme_light")
								if isLight {
									ic = IconMoon
									tip = a.Svc.T("topbar.theme_dark")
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
									ui.Icon(ic).Style(s.Width(13), s.Height(13), s.Shrink(0), s.TextColor(s.Palette.Text))
									ui.Text(tip).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
								})
							})

							ui.Dynamic(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
									button.SecondarySM(a.Svc.T("topbar.quick_drop"), func() {
										a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek())
									})
									button.PrimarySM("+ "+a.Svc.T("topbar.add_task"), func() {
										a.Svc.NewDialogOpen.Set(true)
									})
								})
							})
						})
					},
				})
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

				ui.Column().Style(
					s.Width(0),
					s.Grow(1),
					s.Height(s.Fill),
					s.MinWidth(0),
				).Children(func() {
					updater.RenderBanner(a.UpdateCtrl, func() { a.Svc.AboutDialogOpen.Set(true) })
					ui.Box().Style(s.Width(s.Fill), s.Height(0), s.Grow(1), s.MinHeight(0)).Children(func() {
						wb.RenderShell(a.Kernel, wb.ShellOptions{
							FillHeight:  true,
							HideTopBar:  true,
							LeftWidth:   220,
							BottomH:     154,
							WelcomeText: a.Svc.T("shell.welcome"),
						})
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
		a.renderSnifferModal()
		a.renderRecentNotificationsModal()
		a.renderConfirmActionModal()
		a.mountCommandPalette()
		feedback.RenderToastOverlay(a.Svc.Toast)

		// 5. Choreographed Startup Animation Overlay
		ui.Show(a.SplashActiveSig.Get, func() {
			a.renderStartupSplashOverlay()
		})
	})
}
