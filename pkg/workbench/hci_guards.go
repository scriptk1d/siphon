// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/ui"
)

// ConfirmActionState holds reactive state for consequence-aware confirmation dialogs (UI2).
type ConfirmActionState struct {
	Open            *ui.Signal[bool]
	Title           *ui.Signal[string]
	Message         *ui.Signal[string]
	Impact          *ui.Signal[string]
	Severity        *ui.Signal[dialog.Severity]
	ConfirmLabel    *ui.Signal[string]
	CancelLabel     *ui.Signal[string]
	CheckLabel      *ui.Signal[string]
	CheckImpact     *ui.Signal[string]
	Checked         *ui.Signal[bool]
	onConfirm       func()
	onConfirmOption func(checked bool)
}

func newConfirmActionState() *ConfirmActionState {
	return &ConfirmActionState{
		Open:         ui.NewSignal(false),
		Title:        ui.NewSignal(""),
		Message:      ui.NewSignal(""),
		Impact:       ui.NewSignal(""),
		Severity:     ui.NewSignal(dialog.SeverityWarning),
		ConfirmLabel: ui.NewSignal("Confirm"),
		CancelLabel:  ui.NewSignal("Cancel"),
		CheckLabel:   ui.NewSignal(""),
		CheckImpact:  ui.NewSignal(""),
		Checked:      ui.NewSignal(false),
	}
}

// RequestConfirm opens the workbench consequence-aware confirmation modal (UI2).
func (sv *Services) RequestConfirm(title, message, impact, confirmLabel string, sev dialog.Severity, onConfirm func()) {
	if sv == nil || sv.Confirm == nil {
		if onConfirm != nil {
			onConfirm()
		}
		return
	}
	if confirmLabel == "" {
		confirmLabel = sv.TPeek("modal.confirm.default_confirm")
	}
	sv.Confirm.Title.Set(title)
	sv.Confirm.Message.Set(message)
	sv.Confirm.Impact.Set(impact)
	sv.Confirm.Severity.Set(sev)
	sv.Confirm.ConfirmLabel.Set(confirmLabel)
	sv.Confirm.CancelLabel.Set(sv.TPeek("modal.add.cancel"))
	sv.Confirm.CheckLabel.Set("")
	sv.Confirm.CheckImpact.Set("")
	sv.Confirm.Checked.Set(false)
	sv.Confirm.onConfirm = onConfirm
	sv.Confirm.onConfirmOption = nil
	sv.Confirm.Open.Set(true)
}

// RequestConfirmWithOption opens a confirmation modal with an interactive checkbox option
// (such as deleting local files alongside a removed download task) and dynamic impact text.
func (sv *Services) RequestConfirmWithOption(
	title, message, impact, checkedImpact, checkLabel, confirmLabel string,
	defaultChecked bool,
	sev dialog.Severity,
	onConfirm func(checked bool),
) {
	if sv == nil || sv.Confirm == nil {
		if onConfirm != nil {
			onConfirm(defaultChecked)
		}
		return
	}
	if confirmLabel == "" {
		confirmLabel = sv.TPeek("modal.confirm.default_confirm")
	}
	sv.Confirm.Title.Set(title)
	sv.Confirm.Message.Set(message)
	sv.Confirm.Impact.Set(impact)
	sv.Confirm.CheckImpact.Set(checkedImpact)
	sv.Confirm.CheckLabel.Set(checkLabel)
	sv.Confirm.Checked.Set(defaultChecked)
	sv.Confirm.Severity.Set(sev)
	sv.Confirm.ConfirmLabel.Set(confirmLabel)
	sv.Confirm.CancelLabel.Set(sv.TPeek("modal.add.cancel"))
	sv.Confirm.onConfirm = nil
	sv.Confirm.onConfirmOption = onConfirm
	sv.Confirm.Open.Set(true)
}

func (a *App) renderConfirmActionModal() {
	if a == nil || a.Svc == nil || a.Svc.Confirm == nil {
		return
	}
	c := a.Svc.Confirm
	ui.Dynamic(func() {
		if !c.Open.Get() {
			return
		}
		checkLabel := c.CheckLabel.Get()
		if checkLabel == "" {
			dialog.Confirm(dialog.ConfirmConfig{
				Open:         c.Open,
				Title:        c.Title.Get(),
				Message:      c.Message.Get(),
				Impact:       c.Impact.Get(),
				Severity:     c.Severity.Get(),
				ConfirmLabel: c.ConfirmLabel.Get(),
				CancelLabel:  c.CancelLabel.Get(),
				OnConfirm: func() {
					fn := c.onConfirm
					c.onConfirm = nil
					if fn != nil {
						fn()
					}
				},
				OnCancel: func() {
					c.onConfirm = nil
				},
			})
			return
		}

		sev := c.Severity.Get()
		baseImpact := c.Impact.Get()
		checkedImpact := c.CheckImpact.Get()
		confirmLabel := c.ConfirmLabel.Get()
		cancelLabel := c.CancelLabel.Get()
		dialog.Render(dialog.Config{
			Open:  c.Open,
			Title: c.Title.Get(),
			Width: 460,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.Text(c.Message.Get()).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.Width(s.Fill))
					input.Checkbox(c.Checked, checkLabel, nil)
					ui.Dynamic(func() {
						checked := c.Checked.Get()
						impactText := baseImpact
						isDanger := sev == dialog.SeverityDanger
						if checked && checkedImpact != "" {
							impactText = checkedImpact
							isDanger = true
						}
						if impactText == "" {
							return
						}
						bg := s.Palette.Warning.Alpha(0.10)
						bd := s.Palette.Warning.Alpha(0.35)
						fg := s.Palette.Text
						if isDanger {
							bg = s.Palette.Danger.Alpha(0.10)
							bd = s.Palette.Danger.Alpha(0.40)
							fg = s.Palette.Danger
						}
						rad := theme.ActiveRadiusTokens()
						ui.Box().Style(
							s.Width(s.Fill),
							s.Padding(10, 12),
							s.Radius(rad.SM),
							s.Background(bg),
							s.BorderWidth(1),
							s.BorderColor(bd),
						).Children(func() {
							ui.Text(impactText).Style(s.FontSize(12), s.TextColor(fg), s.Width(s.Fill))
						})
					})
				})
			},
			Footer: func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					button.SecondarySM(cancelLabel, func() {
						c.onConfirm = nil
						c.onConfirmOption = nil
						c.Open.Set(false)
					})
					ui.Dynamic(func() {
						confirmVariant := button.VariantPrimary
						if sev == dialog.SeverityDanger || c.Checked.Get() {
							confirmVariant = button.VariantDanger
						}
						button.Render(button.Options{
							Label:   confirmLabel,
							Variant: confirmVariant,
							Size:    button.SizeSM,
							OnClick: func() {
								checked := c.Checked.Peek()
								fnOpt := c.onConfirmOption
								fn := c.onConfirm
								c.onConfirm = nil
								c.onConfirmOption = nil
								c.Open.Set(false)
								if fnOpt != nil {
									fnOpt(checked)
								} else if fn != nil {
									fn()
								}
							},
						})
					})
				})
			},
		})
	})
}

// RequestCloseWithGuard enforces UI3/UI5 close protection when active downloads would be interrupted.
// Returns true if the window may close immediately, or false if the close-guard confirmation was opened.
func (a *App) RequestCloseWithGuard() bool {
	if a == nil || a.Svc == nil || a.Svc.Mgr == nil {
		return true
	}
	if a.MinimizeToTraySig != nil && a.MinimizeToTraySig.Peek() && a.TrayAvailable && a.NativeWin != nil {
		return true
	}
	act, _, _ := a.Svc.Mgr.AggregateTelemetry()
	if act <= 0 {
		return true
	}
	a.Svc.RequestConfirm(
		a.Svc.TPeek("modal.quit.title"),
		a.Svc.TPeek("modal.quit.msg"),
		a.Svc.TPeek("modal.quit.impact", act),
		a.Svc.TPeek("modal.quit.confirm"),
		dialog.SeverityWarning,
		func() {
			a.forceQuitNow()
		},
	)
	return false
}

func (a *App) forceQuitNow() {
	if a.OnRequestQuit != nil {
		a.OnRequestQuit()
		return
	}
	if a.NativeWin != nil {
		a.NativeWin.Close()
	}
}

func (a *App) renderRecentNotificationsPill() {
	if a == nil || a.Svc == nil || a.Svc.Toast == nil {
		return
	}
	ui.Dynamic(func() {
		_ = a.Svc.Toast.Items.Get()
		_ = a.Svc.LangSig.Get()
		recent := a.Svc.Toast.Recent()
		if len(recent) == 0 {
			return
		}
		rt := theme.ActiveRadiusTokens()
		ui.ButtonBase().
			Label(a.Svc.T("modal.notifications.title")).
			Tooltip(a.Svc.T("modal.notifications.tooltip", len(recent))).
			Style(
				s.Height(24),
				s.MinWidth(24),
				s.Padding(0, 8),
				s.Align(s.Center),
				s.Gap(5),
				s.Radius(rt.SM),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Cursor(s.CursorPointer),
				s.Hover(s.BorderColor(s.Palette.Accent)),
			).
			OnClick(func() {
				a.Svc.RecentNotifOpen.Set(!a.Svc.RecentNotifOpen.Peek())
			}).
			Children(func() {
				ui.Icon(icons.Info).Style(s.Width(13), s.Height(13), s.Shrink(0), s.TextColor(s.Palette.Accent))
				ui.Text(fmt.Sprintf("%d", len(recent))).Style(
					s.Font("monospace"),
					s.FontSize(10.5),
					s.FontWeight(s.Bold),
					s.TextColor(s.Palette.Text),
				)
			})
	})
}

func (a *App) renderRecentNotificationsModal() {
	if a == nil || a.Svc == nil || a.Svc.RecentNotifOpen == nil {
		return
	}
	ui.Dynamic(func() {
		if !a.Svc.RecentNotifOpen.Get() {
			return
		}
		_ = a.Svc.LangSig.Get()
		dialog.Render(dialog.Config{
			Open:     a.Svc.RecentNotifOpen,
			Title:    a.Svc.T("modal.notifications.title"),
			Subtitle: a.Svc.T("modal.notifications.subtitle"),
			Width:    520,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.MaxHeight(320), s.Overflow(s.Scroll)).Children(func() {
					ui.Dynamic(func() {
						_ = a.Svc.Toast.Items.Get()
						recent := a.Svc.Toast.Recent()
						if len(recent) == 0 {
							ui.Text(a.Svc.T("modal.notifications.empty")).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
							return
						}
						for i := len(recent) - 1; i >= 0; i-- {
							item := recent[i]
							tone := badge.ToneNeutral
							toneLabel := a.Svc.T("modal.notifications.level.info")
							switch item.Tone {
							case feedback.ToneDanger:
								tone = badge.ToneDanger
								toneLabel = a.Svc.T("modal.notifications.level.error")
							case feedback.ToneWarning:
								tone = badge.ToneWarning
								toneLabel = a.Svc.T("modal.notifications.level.warn")
							case feedback.ToneSuccess:
								tone = badge.ToneSuccess
								toneLabel = a.Svc.T("modal.notifications.level.ok")
							case feedback.ToneAccent:
								tone = badge.ToneAccent
								toneLabel = a.Svc.T("modal.notifications.level.notice")
							}
							ui.Row().Style(
								s.Width(s.Fill),
								s.Padding(8, 10),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(10),
								s.Background(s.Palette.Background),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border),
							).Children(func() {
								ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(2)).Children(func() {
									ui.Text(item.Title).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
									if strings.TrimSpace(item.Message) != "" {
										ui.Text(item.Message).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
									}
								})
								badge.Status(toneLabel, tone)
							})
						}
					})
				})
			},
			Footer: func() {
				button.Primary(a.Svc.T("modal.notifications.close"), func() { a.Svc.RecentNotifOpen.Set(false) })
			},
		})
	})
}

// validateSHA256Input returns a user-facing inline validation error if raw is non-empty and not a 64-char hex digest.
func validateSHA256Input(raw string) string {
	return validateSHA256InputLocalized(nil, raw)
}

func validateSHA256InputLocalized(sv *Services, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) != 64 {
		if sv != nil {
			return sv.T("modal.add.sha256_err_len", len(trimmed))
		}
		return fmt.Sprintf("Expected 64 hex characters (got %d)", len(trimmed))
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		if sv != nil {
			return sv.T("modal.add.sha256_err_hex")
		}
		return "SHA-256 digest must contain only hexadecimal characters (0-9, a-f)"
	}
	return ""
}
