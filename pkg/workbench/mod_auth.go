// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"
	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"strings"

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
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabAuthVault),
		Kind:      "workspace",
		ModuleID:  "auth-vault",
		Title:     ui.NewSignal("Credentials & Sessions"),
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
		card.Card(func() {
			card.Header(
				icons.Shield,
				"Add Domain Authentication Rule",
				"Automatically authenticates downloads matching the specified domain pattern and path prefix",
				nil,
			)

			ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					input.Field("Rule Name", "", "", func() {
						input.Text(labelSig, input.TextOptions{Placeholder: "Artifact Portal"})
					})
				})
				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					input.Field("Domain Pattern", "", "", func() {
						input.Text(hostSig, input.TextOptions{Placeholder: "*.example.com"})
					})
				})
				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					input.Field("Path Prefix", "", "", func() {
						input.Text(pathSig, input.TextOptions{Placeholder: "/"})
					})
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.End)).Children(func() {
				ui.Box().Style(s.Width(190)).Children(func() {
					input.Field("Authentication Type", "", "", func() {
						input.Select([]input.SelectOption{
							{Key: string(authvault.SchemeBearer), Label: "Bearer Token"},
							{Key: string(authvault.SchemeBasic), Label: "Basic Username/Password"},
							{Key: string(authvault.SchemeCookie), Label: "Session Cookie"},
							{Key: string(authvault.SchemeCustomHeader), Label: "Custom Header"},
						}, schemeSig, input.SelectOptions{Width: 185})
					})
				})
				ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
					ui.Dynamic(func() {
						fieldLbl := "Username (Optional)"
						ph := "Optional username"
						if schemeSig.Get() == string(authvault.SchemeCustomHeader) {
							fieldLbl = "Header Name"
							ph = "e.g. X-Api-Key"
						}
						input.Field(fieldLbl, "", "", func() {
							input.Text(userSig, input.TextOptions{Placeholder: ph})
						})
					})
				})
				ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
					input.Field("Secret / Token / Cookie Value", "", "", func() {
						input.Password(secretSig, input.PasswordOptions{Placeholder: "Enter token, password, or cookie"})
					})
				})
				ui.Dynamic(func() {
					missing := strings.TrimSpace(hostSig.Get()) == "" || strings.TrimSpace(secretSig.Get()) == ""
					button.Render(button.Options{
						Label:          "Save Rule",
						Variant:        button.VariantPrimary,
						Disabled:       missing,
						DisabledReason: "Enter both a domain pattern and a secret value",
						OnClick: func() {
							if hostSig.Peek() == "" || secretSig.Peek() == "" {
								sv.Toast.Push("Missing Fields", "Provide both a domain pattern and secret value", feedback.ToneWarning)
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
							sv.Toast.Push("Credential Saved", "Domain rule is now active for matching downloads", feedback.ToneSuccess)
						},
					})
				})
			})
		})

		// Saved Rules List & Browser Session Handoffs
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
			ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
				card.Card(func() {
					card.Header(icons.Key, "Saved Domain Rules", "Persisted rules applied automatically by host and path", nil)
					ui.Dynamic(func() {
						rules := rulesSig.Get()
						if len(rules) == 0 {
							ui.Text("No saved domain rules yet.").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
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
									ui.Text("Type: "+string(r.Scheme)).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.TextMuted))
								})
								button.DangerSM("Remove", func() {
									sv.RequestConfirm(
										"Remove Saved Credential",
										fmt.Sprintf("Delete saved credential rule %q?", r.Label),
										fmt.Sprintf("Downloads matching %s%s will no longer authenticate automatically.", r.HostGlob, r.PathPrefix),
										"Remove Rule",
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
					card.Header(icons.Lock, "Inherited Browser Sessions", "Active login cookies handed off during browser download capture", func() {
						button.SecondarySM("Refresh", func() { sessionsSig.Set(sv.Vault.ListSessions()) })
					})
					ui.Dynamic(func() {
						sessions := sessionsSig.Get()
						if len(sessions) == 0 {
							ui.Text("No active browser sessions handed off yet. Signed-in downloads captured from the browser appear here automatically.").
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
								badge.Status("ACTIVE", badge.ToneSuccess)
							})
						}
					})
				})
			})
		})
	})
}
