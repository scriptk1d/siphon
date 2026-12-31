// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/ui"

	"github.com/scriptk1d/siphon/pkg/core"
)

// ThemePreset describes a curated Dark or Light visual theme with color preview swatches.
type ThemePreset struct {
	ID         string
	Title      string
	Subtitle   string
	IsLight    bool
	BgHex      string
	SurfaceHex string
	AccentHex  string
	SecondHex  string
	CustomSpec *theme.CustomSpec
}

// AppearanceConfig persists user theme, corner geometry, zoom, and animation preferences.
type AppearanceConfig struct {
	ThemeID            string            `json:"theme_id"`
	LastDarkID         string            `json:"last_dark_id"`
	LastLightID        string            `json:"last_light_id"`
	CornerRadius       float32           `json:"corner_radius"`
	ZoomPercent        int               `json:"zoom_percent"`
	EnableEffects      bool              `json:"enable_effects"`
	StartupSplash      bool              `json:"startup_splash"`
	SpeedLimitBPS      int64             `json:"speed_limit_bps,omitempty"`
	Language           string            `json:"language,omitempty"`
	AutoIntercept      bool              `json:"auto_intercept"`
	StreamSniff        bool              `json:"stream_sniff"`
	ClipWatch          bool              `json:"clip_watch"`
	MinInterceptMB     int               `json:"min_intercept_mb"`
	ChromiumExtID      string            `json:"chromium_ext_id,omitempty"`
	DefaultSaveDir     string            `json:"default_save_dir,omitempty"`
	DefaultConnections int               `json:"default_connections,omitempty"`
	MaxActiveTasks     *int              `json:"max_active_tasks,omitempty"`
	AutoCategoryDirs   bool              `json:"auto_category_dirs"`
	ProxyMode          string            `json:"proxy_mode,omitempty"`
	ProxyURL           string            `json:"proxy_url,omitempty"`
	ExtraTrackers      string            `json:"extra_trackers,omitempty"`
	MinimizeToTray     bool              `json:"minimize_to_tray"`
	LaunchAtLogin      bool              `json:"launch_at_login"`
	StartSilent        bool              `json:"start_silent"`
	CustomTheme        *theme.CustomSpec `json:"custom_theme,omitempty"`
}

func defaultAppearanceConfig() AppearanceConfig {
	defMaxActive := 5
	return AppearanceConfig{
		ThemeID:            "Siphon Midnight",
		LastDarkID:         "Siphon Midnight",
		LastLightID:        "Siphon Daylight",
		CornerRadius:       theme.RadiusRounded, // Soft 8px modern ergonomic default
		ZoomPercent:        100,
		EnableEffects:      true,
		StartupSplash:      true,
		AutoIntercept:      true,
		StreamSniff:        true,
		ClipWatch:          true,
		MinInterceptMB:     1,
		DefaultConnections: 8,
		MaxActiveTasks:     &defMaxActive,
		MinimizeToTray:     true,
		LaunchAtLogin:      false,
		StartSilent:        false,
	}
}

// CuratedThemePresets returns 10 studio-tuned Dark and Light themes including Siphon's native dual palettes.
func CuratedThemePresets() []ThemePreset {
	midnightSpec := theme.CustomSpec{
		Name:       "Siphon Midnight",
		Background: "#0b1120",
		Foreground: "#e2e8f0",
		Cursor:     "#38bdf8",
		Selection:  "#1e3a5f",
		Palette: [16]string{
			"#0f172a", "#f43f5e", "#10b981", "#f59e0b", "#38bdf8", "#a78bfa", "#06b6d4", "#cbd5e1",
			"#334155", "#fb7185", "#34d399", "#fbbf24", "#7dd3fc", "#c4b5fd", "#22d3ee", "#f8fafc",
		},
	}
	daylightSpec := theme.CustomSpec{
		Name:       "Siphon Daylight",
		Background: "#f4f7fb",
		Foreground: "#0f172a",
		Cursor:     "#0284c7",
		Selection:  "#bae6fd",
		Palette: [16]string{
			"#e2e8f0", "#e11d48", "#059669", "#d97706", "#0284c7", "#7c3aed", "#0891b2", "#334155",
			"#94a3b8", "#f43f5e", "#10b981", "#f59e0b", "#0369a1", "#6d28d9", "#0e7490", "#020617",
		},
	}
	latteSpec := theme.CustomSpec{
		Name:       "Catppuccin Latte",
		Background: "#eff1f5",
		Foreground: "#1e293b",
		Cursor:     "#1e66f5",
		Selection:  "#ccd0da",
		Palette: [16]string{
			"#dce0e8", "#d20f39", "#40a02b", "#df8e1d", "#1e66f5", "#8839ef", "#179299", "#4c4f69",
			"#acb0be", "#e64553", "#10b981", "#fe640b", "#209fb5", "#ea76cb", "#04a5e5", "#11111b",
		},
	}
	solarizedLightSpec := theme.CustomSpec{
		Name:       "Solarized Light",
		Background: "#fdf6e3",
		Foreground: "#073642",
		Cursor:     "#268bd2",
		Selection:  "#eee8d5",
		Palette: [16]string{
			"#eee8d5", "#dc322f", "#859900", "#b58900", "#268bd2", "#d33682", "#2aa198", "#073642",
			"#93a1a1", "#cb4b16", "#2aa198", "#657b83", "#268bd2", "#6c71c4", "#2aa198", "#002b36",
		},
	}
	return []ThemePreset{
		{ID: "Siphon Midnight", Title: "Siphon Midnight", Subtitle: "Signature deep slate with cyan & emerald streams", IsLight: false, BgHex: "#0b1120", SurfaceHex: "#131c31", AccentHex: "#38bdf8", SecondHex: "#10b981", CustomSpec: &midnightSpec},
		{ID: "Siphon Daylight", Title: "Siphon Daylight", Subtitle: "Crisp frost alabaster with sky & emerald contrast", IsLight: true, BgHex: "#f4f7fb", SurfaceHex: "#ffffff", AccentHex: "#0284c7", SecondHex: "#059669", CustomSpec: &daylightSpec},
		{ID: "Tokyo Night", Title: "Tokyo Night", Subtitle: "Deep indigo studio dark", IsLight: false, BgHex: "#1a1b26", SurfaceHex: "#24283b", AccentHex: "#7aa2f7", SecondHex: "#73daca"},
		{ID: "Catppuccin Mocha", Title: "Catppuccin Mocha", Subtitle: "Warm velvety pastel dark", IsLight: false, BgHex: "#1e1e2e", SurfaceHex: "#313244", AccentHex: "#89b4fa", SecondHex: "#a6e3a1"},
		{ID: "Catppuccin Latte", Title: "Catppuccin Latte", Subtitle: "Warm paper daylight", IsLight: true, BgHex: "#eff1f5", SurfaceHex: "#ffffff", AccentHex: "#1e66f5", SecondHex: "#40a02b", CustomSpec: &latteSpec},
		{ID: "Nord", Title: "Nord Frost", Subtitle: "Arctic slate & glacier blue", IsLight: false, BgHex: "#2e3440", SurfaceHex: "#3b4252", AccentHex: "#88c0d0", SecondHex: "#a3be8c"},
		{ID: "Rose Pine", Title: "Rose Pine", Subtitle: "Soho pine & muted gold", IsLight: false, BgHex: "#191724", SurfaceHex: "#1f1d2e", AccentHex: "#c4a7e7", SecondHex: "#9ccfd8"},
		{ID: "Dracula", Title: "Dracula", Subtitle: "High-contrast neon dark", IsLight: false, BgHex: "#282a36", SurfaceHex: "#343746", AccentHex: "#bd93f9", SecondHex: "#50fa7b"},
		{ID: "Gruvbox Dark", Title: "Gruvbox Studio", Subtitle: "Warm retro amber & olive", IsLight: false, BgHex: "#282828", SurfaceHex: "#3c3836", AccentHex: "#83a598", SecondHex: "#b8bb26"},
		{ID: "Solarized Light", Title: "Solarized Light", Subtitle: "Precision editorial warm ivory", IsLight: true, BgHex: "#fdf6e3", SurfaceHex: "#eee8d5", AccentHex: "#268bd2", SecondHex: "#2aa198", CustomSpec: &solarizedLightSpec},
	}
}

// ApplyThemePreset activates themeID on App, updates signals, and persists appearance.json.
func (a *App) ApplyThemePreset(themeID string) {
	presets := CuratedThemePresets()
	var matched *ThemePreset
	for i := range presets {
		if presets[i].ID == themeID {
			matched = &presets[i]
			break
		}
	}
	if matched != nil && matched.CustomSpec != nil {
		a.ThemeMgr.SetPalette(matched.CustomSpec.ToPaletteTheme())
		a.IsLightSig.Set(matched.IsLight)
	} else {
		_, pal := a.ThemeMgr.SetByName(themeID)
		if pal != nil {
			a.IsLightSig.Set(!pal.IsDark())
		} else if matched != nil {
			a.IsLightSig.Set(matched.IsLight)
		}
	}
	a.ActiveThemeSig.Set(themeID)
	if a.IsLightSig.Peek() {
		a.lastLightTheme = themeID
	} else {
		a.lastDarkTheme = themeID
	}
	a.saveAppearance()
}

// ToggleLightDark switches instantaneously between the user's preferred Light and Dark themes.
func (a *App) ToggleLightDark() {
	if a.IsLightSig.Peek() {
		target := a.lastDarkTheme
		if target == "" {
			target = "Siphon Midnight"
		}
		a.ApplyThemePreset(target)
	} else {
		target := a.lastLightTheme
		if target == "" {
			target = "Siphon Daylight"
		}
		a.ApplyThemePreset(target)
	}
}

// SetCornerGeometry updates the live radius tokens across all controls and cards (0px, 4px, or 8px).
func (a *App) SetCornerGeometry(rad float32) {
	a.ThemeMgr.SetRadius(rad)
	a.RadiusSig.Set(rad)
	a.saveAppearance()
}

func (a *App) appearancePath() string {
	if a.storeDir == "" {
		return ""
	}
	return filepath.Join(a.storeDir, "appearance.json")
}

func (a *App) loadAppearance() AppearanceConfig {
	cfg := defaultAppearanceConfig()
	p := a.appearancePath()
	if p == "" {
		return cfg
	}
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

func (a *App) saveAppearance() {
	p := a.appearancePath()
	if p == "" {
		return
	}
	cfg := AppearanceConfig{
		ThemeID:        a.ActiveThemeSig.Peek(),
		LastDarkID:     a.lastDarkTheme,
		LastLightID:    a.lastLightTheme,
		CornerRadius:   a.RadiusSig.Peek(),
		ZoomPercent:    a.ZoomCtrl.Percent.Peek(),
		EnableEffects:  a.EffectsOnSig.Peek(),
		StartupSplash:  a.StartupAnimPrefSig.Peek(),
		MinimizeToTray: a.MinimizeToTraySig != nil && a.MinimizeToTraySig.Peek(),
		LaunchAtLogin:  a.LaunchAtLoginSig != nil && a.LaunchAtLoginSig.Peek(),
		StartSilent:    a.StartSilentSig != nil && a.StartSilentSig.Peek(),
		CustomTheme:    a.customTheme,
	}
	if a.Svc != nil {
		if a.Svc.Mgr != nil {
			cfg.SpeedLimitBPS = a.Svc.Mgr.Limiter().LimitBPS()
			cfg.DefaultSaveDir = a.Svc.Mgr.DefaultSaveDir()
		}
		if a.NewConnSig != nil {
			cfg.DefaultConnections = a.NewConnSig.Peek()
		}
		if a.Svc.AutoInterceptSig != nil {
			cfg.AutoIntercept = a.Svc.AutoInterceptSig.Peek()
		}
		if a.Svc.StreamSniffSig != nil {
			cfg.StreamSniff = a.Svc.StreamSniffSig.Peek()
		}
		if a.Svc.ClipWatchSig != nil {
			cfg.ClipWatch = a.Svc.ClipWatchSig.Peek()
		}
		if a.Svc.LangSig != nil {
			cfg.Language = a.Svc.LangSig.Peek()
		}
		if a.Svc.MinInterceptMBSig != nil {
			cfg.MinInterceptMB = a.Svc.MinInterceptMBSig.Peek()
		}
		if a.Svc.ChromiumExtIDSig != nil {
			cfg.ChromiumExtID = a.Svc.ChromiumExtIDSig.Peek()
		}
		if a.Svc.MaxActiveSig != nil {
			mv := a.Svc.MaxActiveSig.Peek()
			cfg.MaxActiveTasks = &mv
		}
		if a.Svc.AutoCategorySig != nil {
			cfg.AutoCategoryDirs = a.Svc.AutoCategorySig.Peek()
		}
		if a.Svc.ProxyModeSig != nil {
			cfg.ProxyMode = a.Svc.ProxyModeSig.Peek()
		}
		if a.Svc.ProxyURLSig != nil {
			cfg.ProxyURL = a.Svc.ProxyURLSig.Peek()
		}
		if a.Svc.ExtraTrackersSig != nil {
			cfg.ExtraTrackers = a.Svc.ExtraTrackersSig.Peek()
		}
	}
	if raw, err := json.MarshalIndent(cfg, "", "  "); err == nil {
		_ = core.WriteFileAtomic(p, raw, 0o600)
	}
}

func (a *App) renderThemeStudioCard() {
	ui.Dynamic(func() {
		_ = a.Svc.LangSig.Get()
		rad := theme.ActiveRadiusTokens()

		card.Card(func() {
			card.Header(
				IconPalette,
				a.Svc.T("themes.card.title"),
				a.Svc.T("themes.card.desc"),
				func() {
					ui.Dynamic(func() {
						modeLbl := a.Svc.T("themes.mode.dark")
						if a.IsLightSig.Get() {
							modeLbl = a.Svc.T("themes.mode.light")
						}
						badge.Pill(modeLbl+" · "+a.ActiveThemeSig.Get(), badge.ToneAccent)
					})
				},
			)

			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				// 1. Corner Geometry & Motion Bar
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Radius(rad.MD),
					s.Background(s.Palette.Background),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.Wrap(true),
					s.Gap(10),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(a.Svc.T("themes.corner.label")).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
						for _, opt := range []struct {
							Label string
							Rad   float32
						}{
							{a.Svc.T("themes.corner.soft"), theme.RadiusRounded},
							{a.Svc.T("themes.corner.compact"), theme.RadiusCompact},
							{a.Svc.T("themes.corner.sharp"), theme.RadiusSharp},
						} {
							choice := opt
							ui.Dynamic(func() {
								active := a.RadiusSig.Get() == choice.Rad
								if active {
									button.PrimarySM(choice.Label, func() { a.SetCornerGeometry(choice.Rad) })
								} else {
									button.SecondarySM(choice.Label, func() { a.SetCornerGeometry(choice.Rad) })
								}
							})
						}
					})

					ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
						input.Switch(a.EffectsOnSig, a.Svc.T("themes.effects_label"), func(_ bool) { a.saveAppearance() })
						button.SecondarySM(a.Svc.T("menu.help.replay_intro"), func() {
							a.ReplayStartupSplash()
						})
					})
				})

				// 2. Curated Theme Swatch Grid (2 rows x 5 columns)
				presets := CuratedThemePresets()
				for row := 0; row < len(presets); row += 5 {
					end := min(row+5, len(presets))
					slice := presets[row:end]
					ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						for _, pr := range slice {
							preset := pr
							ui.Dynamic(func() {
								selected := a.ActiveThemeSig.Get() == preset.ID
								rt := theme.ActiveRadiusTokens()
								bCol := s.Palette.Border
								bWidth := float32(1)
								if selected {
									bCol = s.Palette.Accent
									bWidth = 2
								}
								ui.Column().Style(
									s.Width(0),
									s.Grow(1),
									s.Padding(10),
									s.Gap(8),
									s.Radius(rt.MD),
									s.Background(s.Palette.Background),
									s.BorderWidth(bWidth),
									s.BorderColor(bCol),
									s.Cursor(s.CursorPointer),
									s.Hover(s.BorderColor(s.Palette.Accent)),
								).OnClick(func() {
									a.ApplyThemePreset(preset.ID)
									a.Svc.Toast.Push(a.Svc.TPeek("themes.applied"), preset.Title, feedback.ToneAccent)
								}).Children(func() {
									// Mini preview window swatch
									ui.Column().Style(
										s.Width(s.Fill),
										s.Height(44),
										s.Padding(6),
										s.Justify(s.SpaceBetween),
										s.Radius(rt.SM),
										s.Background(s.Hex(preset.BgHex)),
										s.BorderWidth(1),
										s.BorderColor(s.Palette.Border),
									).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
											ui.Box().Style(s.Width(8), s.Height(8), s.Radius(99), s.Background(s.Hex(preset.AccentHex)))
											ui.Box().Style(s.Width(8), s.Height(8), s.Radius(99), s.Background(s.Hex(preset.SecondHex)))
											ui.Box().Style(s.Width(0), s.Grow(1), s.Height(6), s.Radius(3), s.Background(s.Hex(preset.SurfaceHex)))
										})
										ui.Box().Style(
											s.Width(s.Percent(72)),
											s.Height(5),
											s.Radius(3),
											ui.GradientFill(ui.LinearGradient{
												From:  s.Hex(preset.AccentHex),
												To:    s.Hex(preset.SecondHex),
												Angle: 90,
												Oklab: true,
											}),
										)
									})

									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
										ui.Text(preset.Title).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
										if preset.IsLight {
											ui.Icon(IconSun).Style(s.Width(13), s.Height(13), s.Shrink(0), s.TextColor(s.Hex("#f59e0b")))
										} else {
											ui.Icon(IconMoon).Style(s.Width(13), s.Height(13), s.Shrink(0), s.TextColor(s.Palette.TextMuted))
										}
									})
								})
							})
						}
					})
				}

				// 3. Expandable Custom Palette Designer powered by nothing/theme
				ui.Collapsible(a.Svc.T("themes.custom_designer"), a.CustomPaletteOpenSig, func() {
					ui.Box().Style(s.Width(s.Fill), s.Padding(8, 0, 0, 0)).Children(func() {
						theme.RenderEditor(a.ThemeMgr, a.ThemeEditor, theme.EditorOptions{
							OnApply: func(spec theme.CustomSpec) {
								pal := spec.ToPaletteTheme()
								a.ThemeMgr.SetPalette(pal)
								isLight := !pal.IsDark()
								a.IsLightSig.Set(isLight)
								name := fallbackStr(spec.Name, a.Svc.TPeek("themes.custom_default"))
								spec.Name = name
								cp := spec
								a.customTheme = &cp
								a.ActiveThemeSig.Set(name)
								a.saveAppearance()
								a.Svc.Toast.Push(a.Svc.TPeek("themes.custom_active"), name, feedback.ToneSuccess)
							},
						})
					})
				})
			})
		})
	})
}
