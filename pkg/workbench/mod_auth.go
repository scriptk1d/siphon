// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"strings"

	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/dialog"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"

	"github.com/scriptk1d/siphon/pkg/authvault"
)

type authModule struct{}

func (m *authModule) ID() string { return "auth-vault" }

func (m *authModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.auth",
		ModuleID:      m.ID(),
		FallbackTitle: "Credentials & Sessions",
		FallbackDesc:  "Domain login rules and inherited browser cookies",
		Order:         40,
		OnLaunch:      openAuthTab,
	})
	return nil
}

func openAuthTab(k *wb.Kernel) {
	title := "Credentials & Sessions"
	if sv, ok := wb.Use[*Services](k); ok {
		title = sv.TabTitle(TabAuthVault)
	}
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabAuthVault),
		Kind:      "workspace",
		ModuleID:  "auth-vault",
		Title:     ui.NewSignal(title),
		AccentHex: "#f59e0b",
		Closable:  true,
		Render:    renderAuthWorkspace,
	})
}

func renderAuthWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}

	rulesSig := sv.AuthRulesSig
	sessionsSig := sv.AuthSessionsSig

	labelSig := ui.NewSignal("")
	hostSig := ui.NewSignal("")
	pathSig := ui.NewSignal("/")
	schemeSig := ui.NewSignal(string(authvault.SchemeBearer))
	userSig := ui.NewSignal("")
	secretSig := ui.NewSignal("")

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(12), s.Overflow(s.Scroll)).Children(func() {
		ui.Dynamic(func() {
			_ = sv.LangSig.Get()
			card.Card(func() {
				card.Header(
					icons.Shield,
					sv.T("vault.add.title"),
					sv.T("vault.add.desc"),
					nil,
				)

				ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field(sv.T("vault.rule_name"), "", "", func() {
							input.Text(labelSig, input.TextOptions{Placeholder: sv.T("vault.rule_name_ph")})
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field(sv.T("vault.domain_label"), "", "", func() {
							input.Text(hostSig, input.TextOptions{Placeholder: "*.example.com"})
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field(sv.T("vault.path_label"), "", "", func() {
							input.Text(pathSig, input.TextOptions{Placeholder: "/"})
						})
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.End)).Children(func() {
					ui.Box().Style(s.Width(190)).Children(func() {
						input.Field(sv.T("vault.auth_type"), "", "", func() {
							input.Select([]input.SelectOption{
								{Key: string(authvault.SchemeBearer), Label: sv.T("vault.scheme.bearer")},
								{Key: string(authvault.SchemeBasic), Label: sv.T("vault.scheme.basic")},
								{Key: string(authvault.SchemeCookie), Label: sv.T("vault.scheme.cookie")},
								{Key: string(authvault.SchemeCustomHeader), Label: sv.T("vault.scheme.custom_header")},
							}, schemeSig, input.SelectOptions{Width: 185})
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						ui.Dynamic(func() {
							fieldLbl := sv.T("vault.username_label")
							ph := sv.T("vault.username_ph")
							if schemeSig.Get() == string(authvault.SchemeCustomHeader) {
								fieldLbl = sv.T("vault.header_name_label")
								ph = sv.T("vault.header_name_ph")
							}
							input.Field(fieldLbl, "", "", func() {
								input.Text(userSig, input.TextOptions{Placeholder: ph})
							})
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
						input.Field(sv.T("vault.secret_label"), "", "", func() {
							input.Password(secretSig, input.PasswordOptions{Placeholder: sv.T("vault.secret_ph")})
						})
					})
					ui.Dynamic(func() {
						missing := strings.TrimSpace(hostSig.Get()) == "" || strings.TrimSpace(secretSig.Get()) == ""
						button.Render(button.Options{
							Label:          sv.T("vault.save_rule"),
							Variant:        button.VariantPrimary,
							Disabled:       missing,
							DisabledReason: sv.T("vault.disabled_missing"),
							OnClick: func() {
								if hostSig.Peek() == "" || secretSig.Peek() == "" {
									sv.Toast.Push(sv.TPeek("vault.missing_title"), sv.TPeek("vault.missing_msg"), feedback.ToneWarning)
									return
								}
								hName := ""
								if schemeSig.Peek() == string(authvault.SchemeCustomHeader) {
									hName = fallbackStr(userSig.Peek(), "X-Api-Key")
								}
								sv.Vault.AddRule(authvault.DomainCredentialRule{
									Label:      fallbackStr(labelSig.Peek(), hostSig.Peek()),
									HostGlob:   hostSig.Peek(),
									PathPrefix: pathSig.Peek(),
									Scheme:     authvault.AuthScheme(schemeSig.Peek()),
									Username:   userSig.Peek(),
									HeaderName: hName,
									Secret:     secretSig.Peek(),
								})
								secretSig.Set("")
								rulesSig.Set(sv.Vault.ListRules())
								sv.Toast.Push(sv.TPeek("vault.saved_title"), sv.TPeek("vault.saved_msg"), feedback.ToneSuccess)
							},
						})
					})
				})
			})

			// Saved Rules List & Browser Session Handoffs
			ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					card.Card(func() {
						card.Header(icons.Key, sv.T("vault.rules.title"), sv.T("vault.rules.desc"), nil)
						ui.Dynamic(func() {
							rules := rulesSig.Get()
							if len(rules) == 0 {
								ui.Text(sv.T("vault.rules.empty")).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
								return
							}
							for _, rItem := range rules {
								r := rItem
								ui.Row().Style(
									s.Width(s.Fill),
									s.Padding(8, 10),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Background(s.Palette.Background),
									s.BorderWidth(1),
									s.BorderColor(s.Palette.Border),
								).Children(func() {
									ui.Column().Style(s.Gap(2)).Children(func() {
										ui.Text(r.Label+"  ("+r.HostGlob+r.PathPrefix+")").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
										ui.Text(sv.T("vault.rules.type_prefix", string(r.Scheme))).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.TextMuted))
									})
									button.DangerSM(sv.T("transfers.action.remove"), func() {
										sv.RequestConfirm(
											sv.TPeek("vault.confirm.remove_title"),
											sv.TPeek("vault.confirm.remove_msg", r.Label),
											sv.TPeek("vault.confirm.remove_impact", r.HostGlob, r.PathPrefix),
											sv.TPeek("vault.confirm.remove_btn"),
											dialog.SeverityDanger,
											func() {
												sv.Vault.RemoveRule(r.ID)
												rulesSig.Set(sv.Vault.ListRules())
											},
										)
									})
								})
							}
						})
					})
				})

				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					card.Card(func() {
						card.Header(icons.Lock, sv.T("vault.sessions.title"), sv.T("vault.sessions.desc"), func() {
							button.SecondarySM(sv.T("vault.sessions.refresh"), func() { sessionsSig.Set(sv.Vault.ListSessions()) })
						})
						ui.Dynamic(func() {
							sessions := sessionsSig.Get()
							if len(sessions) == 0 {
								ui.Text(sv.T("vault.sessions.empty")).
									Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
								return
							}
							for _, sess := range sessions {
								ui.Row().Style(
									s.Width(s.Fill),
									s.Padding(8, 10),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Background(s.Palette.Background),
									s.BorderWidth(1),
									s.BorderColor(s.Palette.Border),
								).Children(func() {
									ui.Column().Style(s.Gap(2)).Children(func() {
										ui.Text(sess.Host).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
										ui.Text(sess.OriginURL).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
									})
									badge.Status(sv.T("vault.sessions.active"), badge.ToneSuccess)
								})
							}
						})
					})
				})
			})
		})
	})
}
