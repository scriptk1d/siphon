// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/palette"

	"github.com/scriptk1d/siphon/pkg/i18n"
)

// T translates key reactively using the active UI language signal.
func (sv *Services) T(key string, args ...any) string {
	lang := i18n.LangEN
	if sv != nil && sv.LangSig != nil {
		lang = sv.LangSig.Get()
	}
	return i18n.T(lang, key, args...)
}

// TPeek translates key without subscribing the current render scope to LangSig.
func (sv *Services) TPeek(key string, args ...any) string {
	lang := i18n.LangEN
	if sv != nil && sv.LangSig != nil {
		lang = sv.LangSig.Peek()
	}
	return i18n.T(lang, key, args...)
}

// TabTitle returns the localized title for a workspace tab without subscribing to LangSig.
func (sv *Services) TabTitle(id WorkspaceTabID) string {
	switch id {
	case TabTransfers:
		return sv.TPeek("nav.tasks.title")
	case TabBitTorrent:
		return sv.TPeek("nav.swarms.title")
	case TabSiteMirror:
		return sv.TPeek("nav.mirror.title")
	case TabAuthVault:
		return sv.TPeek("nav.vault.title")
	case TabCaptureRule:
		return sv.TPeek("nav.themes.title")
	case TabSettings:
		return sv.TPeek("nav.settings.title")
	default:
		return string(id)
	}
}

// SetLanguage changes the active UI language, updates open workbench chrome, persists appearance.json, and notifies the user.
func (a *App) SetLanguage(code string) {
	if a == nil || a.Svc == nil || a.Svc.LangSig == nil {
		return
	}
	norm := i18n.NormalizeLang(code)
	a.Svc.LangSig.Set(norm)
	if a.Kernel != nil {
		if a.Kernel.Locale != nil {
			a.Kernel.Locale.Set(norm)
		}
		if a.Kernel.Tabs != nil {
			for _, tab := range a.Kernel.Tabs.Peek() {
				if tab != nil && tab.Title != nil {
					tab.Title.Set(a.Svc.TabTitle(WorkspaceTabID(tab.ID)))
				}
			}
		}
		if a.Kernel.StatusBanner != nil {
			a.Kernel.StatusBanner.Set(i18n.T(norm, "status.ready"))
		}
	}
	a.saveAppearance()
	a.Svc.Toast.Push(
		i18n.T(norm, "settings.interface.language_updated"),
		i18n.NativeName(norm),
		feedback.ToneAccent,
	)
}

func (a *App) localizedRailLabel(id WorkspaceTabID) string {
	switch id {
	case TabTransfers:
		return a.Svc.T("nav.tasks")
	case TabBitTorrent:
		return a.Svc.T("nav.swarms")
	case TabSiteMirror:
		return a.Svc.T("nav.mirror")
	case TabAuthVault:
		return a.Svc.T("nav.vault")
	case TabCaptureRule:
		return a.Svc.T("nav.themes")
	case TabSettings:
		return a.Svc.T("nav.settings")
	default:
		return string(id)
	}
}

func (a *App) localizedTabTitle(id WorkspaceTabID) string {
	switch id {
	case TabTransfers:
		return a.Svc.T("nav.tasks.title")
	case TabBitTorrent:
		return a.Svc.T("nav.swarms.title")
	case TabSiteMirror:
		return a.Svc.T("nav.mirror.title")
	case TabAuthVault:
		return a.Svc.T("nav.vault.title")
	case TabCaptureRule:
		return a.Svc.T("nav.themes.title")
	case TabSettings:
		return a.Svc.T("nav.settings.title")
	default:
		return string(id)
	}
}

func (a *App) mountCommandPalette() {
	palette.MountWithOptions(a.PaletteCtrl, palette.Options{
		Label:       func() string { return a.Svc.T("topbar.command_palette") },
		Placeholder: func() string { return a.Svc.T("palette.placeholder") },
		EmptyText:   func() string { return a.Svc.T("palette.empty") },
	}, func() []palette.Entry {
		entries := []palette.Entry{
			{
				ID: "act.new", Title: a.Svc.T("palette.act.new"),
				Keywords: "new add grab url http magnet download batch",
				OnSelect: func() { a.Svc.NewDialogOpen.Set(true) },
			},
			{
				ID: "act.sniffer", Title: a.Svc.T("palette.act.sniffer"),
				Keywords: "sniff stream m3u8 video media browser capture",
				OnSelect: func() {
					a.Svc.RefreshSniffedResources()
					a.Svc.SnifferDialogOpen.Set(true)
				},
			},
			{
				ID: "act.theme.toggle", Title: a.Svc.T("palette.act.theme_toggle"),
				Keywords: "theme light dark daylight midnight switch",
				OnSelect: func() { a.ToggleLightDark() },
			},
			{
				ID: "act.splash", Title: a.Svc.T("palette.act.splash"),
				Keywords: "splash intro animation launch replay",
				OnSelect: func() { a.ReplayStartupSplash() },
			},
			{
				ID: "act.settings", Title: a.Svc.T("palette.act.settings"),
				Keywords: "settings preferences folder speed limit browser language updates",
				OnSelect: func() { a.SwitchWorkspace(TabSettings) },
			},
			{
				ID: "act.dropzone", Title: a.Svc.T("palette.act.dropzone"),
				Keywords: "drop zone floating mini panel",
				OnSelect: func() { a.Svc.DropZoneOpen.Set(!a.Svc.DropZoneOpen.Peek()) },
			},
		}
		for _, lang := range i18n.SupportedLanguages() {
			l := lang
			entries = append(entries, palette.Entry{
				ID:       "lang." + l.Code,
				Title:    a.Svc.T("palette.lang_prefix", l.NativeName, l.EnglishName),
				Keywords: "language locale i18n " + l.Code + " " + l.EnglishName + " " + l.NativeName,
				OnSelect: func() { a.SetLanguage(l.Code) },
			})
		}
		for _, ent := range DefaultWorkspaceEntries() {
			target := ent
			locTitle := a.localizedTabTitle(target.ID)
			entries = append(entries, palette.Entry{
				ID:       "nav." + string(target.ID),
				Title:    a.Svc.T("palette.goto_prefix", locTitle),
				Keywords: locTitle + " " + target.Title + " " + target.Description,
				OnSelect: func() { a.SwitchWorkspace(target.ID) },
			})
		}
		for _, pr := range CuratedThemePresets() {
			preset := pr
			entries = append(entries, palette.Entry{
				ID:       "preset." + preset.ID,
				Title:    a.Svc.T("palette.theme_prefix", preset.Title),
				Keywords: "theme palette " + preset.Title + " " + preset.Subtitle,
				OnSelect: func() { a.ApplyThemePreset(preset.ID) },
			})
		}
		return entries
	}, func(id string) {
		a.Kernel.StatusBanner.Set(a.Svc.TPeek("status.command_executed", id))
	})
}
