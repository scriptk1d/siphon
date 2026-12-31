// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"
)

type integrationModule struct{}

func (m *integrationModule) ID() string { return "capture-rules" }

func (m *integrationModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.integration",
		ModuleID:      m.ID(),
		FallbackTitle: "Theme Studio",
		FallbackDesc:  "Curated dark and light themes, corner geometry, and custom palette designer",
		Order:         50,
		OnLaunch:      openIntegrationTab,
	})
	return nil
}

func openIntegrationTab(k *wb.Kernel) {
	title := "Theme Studio"
	if sv, ok := wb.Use[*Services](k); ok {
		title = sv.TabTitle(TabCaptureRule)
	}
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabCaptureRule),
		Kind:      "workspace",
		ModuleID:  "capture-rules",
		Title:     ui.NewSignal(title),
		AccentHex: "#38bdf8",
		Closable:  true,
		Render:    renderIntegrationWorkspace,
	})
}

func renderIntegrationWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(14), s.Overflow(s.Scroll)).Children(func() {
		if sv.AppRef != nil {
			sv.AppRef.renderThemeStudioCard()
		}
	})
}
