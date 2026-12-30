// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"

	"github.com/scriptk1d/nothing"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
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

// WorkspaceTabID identifies a top-level Main Workspace Tab exposed via a single unified entry point.
type WorkspaceTabID string

const (
	TabTransfers   WorkspaceTabID = "transfers"
	TabBitTorrent  WorkspaceTabID = "torrents"
	TabSiteMirror  WorkspaceTabID = "site-mirror"
	TabAuthVault   WorkspaceTabID = "auth-vault"
	TabCaptureRule WorkspaceTabID = "capture-rules"
)

// WorkspaceEntry describes a unified Main Workspace view without per-row duplicate action badges.
type WorkspaceEntry struct {
	ID          WorkspaceTabID
	Title       string
	Description string
	Order       int
}

// DefaultWorkspaceEntries returns the canonical primary views mounted into the 0px industrial shell.
func DefaultWorkspaceEntries() []WorkspaceEntry {
	return []WorkspaceEntry{
		{ID: TabTransfers, Title: "Transfers", Description: "Active, queued, and completed downloads", Order: 10},
		{ID: TabBitTorrent, Title: "Swarms & Torrents", Description: "Magnet links, torrent files, and selective file lists", Order: 20},
		{ID: TabSiteMirror, Title: "Site Mirror", Description: "Complete offline website download and link rewriting", Order: 30},
		{ID: TabAuthVault, Title: "Credentials & Sessions", Description: "Saved site logins and inherited browser sessions", Order: 40},
		{ID: TabCaptureRule, Title: "Integration & Rules", Description: "Browser extension bridge, clipboard monitor, and speed limits", Order: 50},
	}
}

// Services bundles core backend capabilities provided to modular workbench views via wb.Provide.
type Services struct {
	Mgr             *core.Manager
	Vault           *authvault.Vault
	BT              *bittorrent.Driver
	Toast           *feedback.ToastManager
	TasksSig        *ui.Signal[[]core.TaskStatusSnapshot]
	SelectedTaskSig *ui.Signal[string]
	NewDialogOpen   *ui.Signal[bool]
	DropZoneOpen    *ui.Signal[bool]
	ClipWatchSig    *ui.Signal[bool]
}

// RefreshTasks pulls the latest snapshot list from Manager into TasksSig.
func (sv *Services) RefreshTasks() {
	list := sv.Mgr.List()
	sv.TasksSig.Set(list)
	curSel := sv.SelectedTaskSig.Peek()
	if curSel == "" && len(list) > 0 {
		sv.SelectedTaskSig.Set(list[0].Spec.ID)
	}
}

// App encapsulates the 0px sharp flat industrial Siphon Workbench GUI.
type App struct {
	ThemeMgr     *theme.Manager
	ZoomCtrl     *zoom.Controller
	PaletteCtrl  *palette.Controller
	WinMgr       *window.Manager
	Kernel       *wb.Kernel
	Svc          *Services
	NativeWin    *desktop.Window
	WinMaximized *ui.Signal[bool]

	// New Download modal form signals
	NewURLSig      *ui.Signal[string]
	NewFileNameSig *ui.Signal[string]
	NewSaveDirSig  *ui.Signal[string]
	NewConnSig     *ui.Signal[int]
}

// NewApp wires all 5 independent Workbench feature modules onto nothing/workbench.Kernel.
func NewApp(mgr *core.Manager, vault *authvault.Vault, bt *bittorrent.Driver, storeDir string) (*App, error) {
	tm := nothing.NewThemeManager("TokyoNight")
	tm.SetRadius(theme.RadiusSharp) // Enforce pure 0px sharp flat industrial geometry

	sv := &Services{
		Mgr:             mgr,
		Vault:           vault,
		BT:              bt,
		Toast:           nothing.NewToastManager(4),
		TasksSig:        ui.NewSignalFunc(mgr.List(), nil),
		SelectedTaskSig: ui.NewSignal(""),
		NewDialogOpen:   ui.NewSignal(false),
		DropZoneOpen:    ui.NewSignal(false),
		ClipWatchSig:    ui.NewSignal(true),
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

	// Open the primary Transfers workspace tab on startup.
	openTransfersTab(kernel)

	app := &App{
		ThemeMgr:       tm,
		ZoomCtrl:       nothing.NewZoomController(100),
		PaletteCtrl:    nothing.NewPaletteController(),
		WinMgr:         nothing.NewWindowManager(),
		Kernel:         kernel,
		Svc:            sv,
		WinMaximized:   ui.NewSignal(false),
		NewURLSig:      ui.NewSignal(""),
		NewFileNameSig: ui.NewSignal(""),
		NewSaveDirSig:  ui.NewSignal(mgr.DefaultSaveDir()),
		NewConnSig:     ui.NewSignal(8),
	}

	// Keep UI signals synchronized with background download progress.
	mgr.Subscribe(func() {
		sv.RefreshTasks()
	})

	return app, nil
}

// SwitchWorkspace opens and focuses one of the 5 unified Main Workspace Tabs.
func (a *App) SwitchWorkspace(id WorkspaceTabID) {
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

// RenderRoot renders the complete 0px industrial window chrome, unified navigation bar, Workbench shell, and modals.
func (a *App) RenderRoot() {
	theme.Bind(a.ThemeMgr)
	zoom.Bind(a.ZoomCtrl)

	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.TextColor(s.Palette.Text),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Gap(0),
		).Children(func() {
			// 1. Frameless 0px Client-Side Industrial TitleBar
			window.RenderTitleBar(window.TitleBarConfig{
				BrandIcon:     appicon.BrandGlyph,
				BrandTitle:    "Siphon",
				VersionBadge:  "v" + updater.AppVersion,
				Height:        32,
				EnableOSDrag:  true,
				ShowWinChrome: a.NativeWin != nil,
				Controls: window.WindowControlsConfig{
					Window:    a.NativeWin,
					Maximized: a.WinMaximized,
				},
				Menus: []window.MenuSpec{
					{
						Label: "File",
						Populate: func(m *ui.Menu) {
							m.Item("New Download...").OnClick(func() { a.Svc.NewDialogOpen.Set(true) })
							m.Item("Mirror Website...").OnClick(func() { a.SwitchWorkspace(TabSiteMirror) })
							m.Item("Open Magnet / Torrent...").OnClick(func() { a.SwitchWorkspace(TabBitTorrent) })
						},
					},
					{
						Label: "Workspaces",
						Populate: func(m *ui.Menu) {
							for _, ent := range DefaultWorkspaceEntries() {
								target := ent.ID
								m.Item(ent.Title).OnClick(func() { a.SwitchWorkspace(target) })
							}
						},
					},
					{
						Label: "Tools",
						Populate: func(m *ui.Menu) {
							m.Item("Toggle Segment Map").OnClick(func() { a.Kernel.ToggleSlot(wb.SlotBottom) })
							m.Item("Toggle Quick Drop Panel").OnClick(func() { a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek()) })
							m.Item("Command Palette").OnClick(func() { a.PaletteCtrl.Open() })
						},
					},
				},
				RenderRight: func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(0, 8)).Children(func() {
						ui.Dynamic(func() {
							_ = a.Svc.TasksSig.Get()
							act, spd, _ := a.Svc.Mgr.AggregateTelemetry()
							lbl := fmt.Sprintf("%d active · %s", act, transfer.FormatRate(spd))
							ui.Text(lbl).Style(
								s.Font("monospace"),
								s.FontSize(10.5),
								s.TextColor(s.Hex("#34d399")),
							)
						})
						button.SecondarySM("Drop Zone", func() {
							a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek())
						})
						button.PrimarySM("+ New Download", func() {
							a.Svc.NewDialogOpen.Set(true)
						})
					})
				},
			})

			// 2. Single Unified Workspace Navigation Strip (Zero duplicate per-row entry clutter)
			a.renderUnifiedNavStrip()

			// 3. Modular Workbench Kernel Shell (Center tabs + Bottom Live Segment Matrix + Status bar)
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(0),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				wb.RenderShell(a.Kernel, wb.ShellOptions{
					FillHeight:  true,
					HideTopBar:  true,
					LeftWidth:   204,
					BottomH:     156,
					WelcomeText: "Choose a workspace above or click + New Download to begin.",
				})
			})
		})

		// 4. Floating Quick Drop-Zone Mini Panel (togglable 0px industrial overlay)
		ui.Show(a.Svc.DropZoneOpen.Get, func() {
			a.renderQuickDropOverlay()
		})

		// 5. New Download Modal Dialog
		a.renderNewDownloadModal()

		// 6. Command Palette & Toast Notifications
		a.mountCommandPalette()
		feedback.RenderToastViewport(a.Svc.Toast)
	})
}

func (a *App) renderUnifiedNavStrip() {
	entries := DefaultWorkspaceEntries()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(34),
		s.Shrink(0),
		s.Padding(0, 12),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			for _, ent := range entries {
				item := ent
				ui.Dynamic(func() {
					active := a.Kernel.ActiveTabID.Get() == string(item.ID)
					bg := s.Transparent
					fg := s.Palette.TextMuted
					bc := s.Transparent
					if active {
						bg = s.Palette.Accent.Alpha(0.16)
						fg = s.Palette.Text
						bc = s.Palette.Accent
					}
					ui.Button(item.Title).Style(
						s.Height(26),
						s.Padding(0, 12),
						s.Radius(0),
						s.FontSize(11.5),
						s.FontWeight(s.Semibold),
						s.Background(bg),
						s.BorderWidth(0, 0, 2, 0),
						s.BorderColor(bc),
						s.TextColor(fg),
						s.Cursor(s.CursorPointer),
					).OnClick(func() {
						a.SwitchWorkspace(item.ID)
					})
				})
			}
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Dynamic(func() {
				lim := a.Svc.Mgr.Limiter().LimitBPS()
				txt := "Limit: Unlimited"
				if lim > 0 {
					txt = "Limit: " + transfer.FormatRate(lim)
				}
				ui.Text(txt).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.Padding(0, 6))
			})
			button.SecondarySM("Categories", func() { a.Kernel.ToggleSlot(wb.SlotLeft) })
			button.SecondarySM("Segment Map", func() { a.Kernel.ToggleSlot(wb.SlotBottom) })
		})
	})
}

func (a *App) renderQuickDropOverlay() {
	dropURL := ui.NewSignal("")
	ui.Column().Style(
		s.Position(s.Absolute),
		s.Right(16),
		s.Top(72),
		s.Width(310),
		s.Padding(12),
		s.Gap(8),
		s.Radius(0),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Accent),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(icons.Download).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Accent))
				ui.Text("Quick Drop Zone").Style(s.FontSize(11.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
			})
			button.SecondarySM("Close", func() { a.Svc.DropZoneOpen.Set(false) })
		})
		ui.Text("Paste or drop any HTTP, Magnet, or Stream link for instant multi-connection capture.").
			Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		input.Text(dropURL, input.TextOptions{
			Placeholder: "https:// or magnet:?xt=...",
			Height:      28,
		})
		button.Primary("Start Instant Download", func() {
			u := dropURL.Peek()
			if u == "" {
				return
			}
			if _, err := a.Svc.Mgr.Submit(core.TaskSpec{URI: u, MaxConnections: 8}); err != nil {
				a.Svc.Toast.Push("Submission Failed", err.Error(), feedback.ToneDanger)
			} else {
				dropURL.Set("")
				a.Svc.RefreshTasks()
				a.SwitchWorkspace(TabTransfers)
				a.Svc.Toast.Push("Download Queued", "Started high-speed capture", feedback.ToneSuccess)
			}
		})
	})
}

func (a *App) renderNewDownloadModal() {
	dialog.Render(dialog.Config{
		Open:     a.Svc.NewDialogOpen,
		Title:    "New High-Speed Download",
		Subtitle: "Supports HTTP/HTTPS, HLS (.m3u8) streams, and Magnet / Torrent links",
		Width:    500,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				input.Field("Download Link", "Paste a direct URL, stream manifest, or magnet link", "", func() {
					input.Text(a.NewURLSig, input.TextOptions{
						Placeholder: "https://releases.example.com/archive.tar.zst",
						Clearable:   true,
					})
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
						input.Field("File Name (Optional)", "", "", func() {
							input.Text(a.NewFileNameSig, input.TextOptions{
								Placeholder: "Auto-detect",
							})
						})
					})
				})
				input.Field("Concurrent Connections", "Dynamic range splitting automatically balances slow connections", "", func() {
					input.NumberStepper(a.NewConnSig, 1, 32, 2, nil)
				})
			})
		},
		Footer: func() {
			button.Secondary("Cancel", func() { a.Svc.NewDialogOpen.Set(false) })
			button.Primary("Start Download", func() {
				rawURL := a.NewURLSig.Peek()
				snap, err := a.Svc.Mgr.Submit(core.TaskSpec{
					URI:            rawURL,
					SaveDir:        a.NewSaveDirSig.Peek(),
					FileName:       a.NewFileNameSig.Peek(),
					MaxConnections: a.NewConnSig.Peek(),
				})
				if err != nil {
					a.Svc.Toast.Push("Cannot Start Download", err.Error(), feedback.ToneDanger)
					return
				}
				a.NewURLSig.Set("")
				a.NewFileNameSig.Set("")
				a.Svc.NewDialogOpen.Set(false)
				a.Svc.SelectedTaskSig.Set(snap.Spec.ID)
				a.Svc.RefreshTasks()
				a.SwitchWorkspace(TabTransfers)
				a.Svc.Toast.Push("Download Started", snap.ResolvedName, feedback.ToneSuccess)
			})
		},
	})
}

func (a *App) mountCommandPalette() {
	palette.Mount(a.PaletteCtrl, func() []palette.Entry {
		entries := []palette.Entry{
			{
				ID: "act.new", Title: "Download: New High-Speed Download",
				Keywords: "new add grab url http magnet download",
				OnSelect: func() { a.Svc.NewDialogOpen.Set(true) },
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
				Title:    "Workspace: " + target.Title,
				Keywords: target.Title + " " + target.Description,
				OnSelect: func() { a.SwitchWorkspace(target.ID) },
			})
		}
		entries = append(entries, palette.ThemeEntries(a.ThemeMgr, true)...)
		return entries
	}, func(id string) {
		a.Kernel.StatusBanner.Set("Executed command: " + id)
	})
}
