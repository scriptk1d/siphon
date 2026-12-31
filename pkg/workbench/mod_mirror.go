// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"github.com/scriptk1d/nothing/badge"
	"github.com/scriptk1d/nothing/button"
	"github.com/scriptk1d/nothing/card"
	"github.com/scriptk1d/nothing/feedback"
	"github.com/scriptk1d/nothing/icons"
	"github.com/scriptk1d/nothing/input"
	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/transfer"
	"github.com/scriptk1d/nothing/ui"
	wb "github.com/scriptk1d/nothing/workbench"

	"github.com/scriptk1d/siphon/pkg/core"
)

type mirrorModule struct{}

func (m *mirrorModule) ID() string { return "site-mirror" }

func (m *mirrorModule) Register(k *wb.Kernel) error {
	k.RegisterLauncher(wb.LauncherSpec{
		ID:            "launch.mirror",
		ModuleID:      m.ID(),
		FallbackTitle: "Site Mirror",
		FallbackDesc:  "Save complete websites for offline reading with automatic link rewriting",
		Order:         30,
		OnLaunch:      openMirrorTab,
	})
	return nil
}

func openMirrorTab(k *wb.Kernel) {
	k.OpenTab(&wb.TabSpec{
		ID:        string(TabSiteMirror),
		Kind:      "workspace",
		ModuleID:  "site-mirror",
		Title:     ui.NewSignal("Site Mirror"),
		AccentHex: "#06b6d4",
		Closable:  true,
		Render:    renderMirrorWorkspace,
	})
}

func renderMirrorWorkspace(k *wb.Kernel) {
	sv, ok := wb.Use[*Services](k)
	if !ok {
		return
	}

	siteURLSig := sv.MirrorURLSig
	saveDirSig := sv.MirrorSaveDirSig
	depthSig := sv.MirrorDepthSig
	workersSig := sv.MirrorWorkersSig
	bundleSig := sv.MirrorBundleSig

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(12), s.Overflow(s.Scroll)).Children(func() {
		card.Card(func() {
			card.Header(
				icons.Globe,
				"Complete Offline Website Mirror",
				"Crawls pages, stylesheets, scripts, and media within your chosen depth, rewrites links for offline browsing, and optionally exports a single archive",
				nil,
			)

			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				input.Field("Target Website URL", "All intra-site pages and assets reachable from this entry URL will be saved", "", func() {
					input.Text(siteURLSig, input.TextOptions{
						Placeholder: "https://docs.example.org/",
						Clearable:   true,
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.Box().Style(s.Width(0), s.Grow(2)).Children(func() {
						input.Field("Destination Directory", "", "", func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
									input.Text(saveDirSig, input.TextOptions{Placeholder: sv.Mgr.DefaultSaveDir()})
								})
								button.Secondary("Browse...", func() {
									sv.PickDirectory("Select Mirror Destination Folder", saveDirSig.Peek(), func(dir string) {
										saveDirSig.Set(dir)
									})
								})
							})
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field("Crawl Link Depth", "", "", func() {
							input.NumberStepper(depthSig, 1, 10, 1, nil)
						})
					})
					ui.Box().Style(s.Width(0), s.Grow(1)).Children(func() {
						input.Field("Parallel Workers", "", "", func() {
							input.NumberStepper(workersSig, 1, 16, 1, nil)
						})
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					input.Switch(bundleSig, "Export additional single-file offline archive (.zip)", nil)
					button.Primary("Start Offline Mirror", func() {
						snap, err := sv.Mgr.Submit(core.TaskSpec{
							URI:            siteURLSig.Peek(),
							Protocol:       core.ProtocolSiteMirror,
							SaveDir:        saveDirSig.Peek(),
							MaxDepth:       depthSig.Peek(),
							MaxConnections: workersSig.Peek(),
							BundleArchive:  bundleSig.Peek(),
						})
						if err != nil {
							sv.Toast.Push("Mirror Error", err.Error(), feedback.ToneDanger)
							return
						}
						sv.SelectedTaskSig.Set(snap.Spec.ID)
						sv.RefreshTasks()
						sv.Toast.Push("Site Mirror Started", snap.ResolvedName, feedback.ToneSuccess)
					})
				})
			})
		})

		// Active & Completed Mirror Runs
		card.Card(func() {
			card.Header(icons.ArchiveZip, "Recent Website Mirror Jobs", "Offline site snapshots and packaged archives", nil)
			ui.Dynamic(func() {
				tasks := sv.TasksSig.Get()
				count := 0
				for _, t := range tasks {
					if t.Spec.Protocol != core.ProtocolSiteMirror {
						continue
					}
					count++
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
							ui.Text(t.ResolvedName).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
							ui.Text(fallbackStr(t.Detail, t.DestPath)).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
						})
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(transfer.FormatBytes(t.BytesDone)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Hex("#34d399")))
							lbl, tone := statusBadgeFor(t.State)
							badge.Status(lbl, tone)
						})
					})
				}
				if count == 0 {
					ui.Text("No site mirror jobs yet. Enter a documentation or static website URL above to build an offline copy.").
						Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				}
			})
		})
	})
}
