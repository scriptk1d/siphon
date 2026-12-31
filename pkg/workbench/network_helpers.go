// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"os"
	"strings"

	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/ui"
)

// ParseMirrorInput splits comma, whitespace, or newline-delimited mirror URLs into clean HTTP(S) strings.
func ParseMirrorInput(raw string) []string {
	cleaned := strings.ReplaceAll(raw, ",", " ")
	var out []string
	seen := make(map[string]struct{})
	for _, tok := range strings.Fields(cleaned) {
		u := strings.TrimSpace(tok)
		l := strings.ToLower(u)
		if !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

// ComputeTaskSHA256Async calculates a completed task's SHA-256 digest off the UI thread and updates state.
func (sv *Services) ComputeTaskSHA256Async(taskID string) {
	if sv == nil || sv.Mgr == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	if sv.HashingTaskSig != nil && sv.HashingTaskSig.Peek() == taskID {
		return
	}
	if sv.HashingTaskSig != nil {
		sv.HashingTaskSig.Set(taskID)
	}
	sv.opActive.Add(1)
	go func() {
		defer sv.opActive.Add(-1)
		sum, err := sv.Mgr.ComputeTaskSHA256(taskID)
		sv.EnqueueUI(func() {
			if sv.HashingTaskSig != nil && sv.HashingTaskSig.Peek() == taskID {
				sv.HashingTaskSig.Set("")
			}
			sv.RefreshTasks()
			if err != nil {
				sv.Toast.Push(sv.TPeek("inspector.sha256_error"), err.Error(), feedback.ToneDanger)
				return
			}
			sv.Toast.Push(sv.TPeek("inspector.sha256_computed"), sum, feedback.ToneSuccess)
		})
	}()
}

// PickURLListFile opens a native OS file picker for .txt link lists and delivers the text on the UI thread.
func (sv *Services) PickURLListFile(title string, onLoad func(string)) {
	if sv == nil || onLoad == nil {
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
	filterName := sv.TPeek("picker.filter.urllist")
	sv.dialogActive.Add(1)
	go func() {
		defer sv.dialogActive.Add(-1)
		paths, err := desktop.Dialog.Open(desktop.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defaultPath,
			Filters: []desktop.FileFilter{
				{Name: filterName, Extensions: []string{"txt", "urls", "lst"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		const maxURLListBytes = 2 * 1024 * 1024
		if st, sErr := os.Stat(paths[0]); sErr == nil && st.Size() > maxURLListBytes {
			sv.EnqueueUI(func() {
				sv.Toast.Push(sv.TPeek("picker.import_error"), sv.TPeek("picker.import_too_large"), feedback.ToneDanger)
			})
			return
		}
		raw, rErr := os.ReadFile(paths[0])
		if rErr != nil {
			sv.EnqueueUI(func() {
				sv.Toast.Push(sv.TPeek("picker.import_error"), rErr.Error(), feedback.ToneDanger)
			})
			return
		}
		content := strings.TrimSpace(string(raw))
		if content == "" {
			return
		}
		sv.EnqueueUI(func() { onLoad(content) })
	}()
}

func (a *App) renderRailItem(item WorkspaceEntry) {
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
				ui.Icon(item.Icon).Style(s.Width(19), s.Height(19), s.Shrink(0), s.TextColor(fg))
				ui.Text(a.localizedRailLabel(item.ID)).Style(
					s.FontSize(9.5),
					s.FontWeight(s.Semibold),
					s.TextColor(fg),
					s.SingleLine(true),
				)
			})
		})
	})
}

func (a *App) renderSlimPrimaryRail() {
	entries := DefaultWorkspaceEntries()
	settingsEntry := WorkspaceEntry{
		ID:          TabSettings,
		ShortLabel:  "Settings",
		Title:       "Settings",
		Description: "Download folder, speed limits, capture, and updates",
		Icon:        icons.Settings,
		Order:       60,
	}

	ui.Column().Style(
		s.Width(68),
		s.Height(s.Fill),
		s.Shrink(0),
		s.Padding(10, 6),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 1, 0, 0),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			for _, ent := range entries {
				a.renderRailItem(ent)
			}
		})

		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			a.renderRailItem(settingsEntry)
		})
	})
}
