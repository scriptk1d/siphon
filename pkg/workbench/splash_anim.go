// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"math"
	"time"

	s "github.com/scriptk1d/nothing/style"
	"github.com/scriptk1d/nothing/theme"
	"github.com/scriptk1d/nothing/ui"
)

const startupSplashDuration = 1050 * time.Millisecond

func smoothStepCubic(t float32) float32 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return 1 - (1-t)*(1-t)*(1-t)
}

// ReplayStartupSplash restarts the animated Siphon convergence launch sequence.
func (a *App) ReplayStartupSplash() {
	a.splashStart = time.Now()
	a.SplashProgressOverride = -1
	a.SplashActiveSig.Set(true)
}

func (a *App) renderStartupSplashOverlay() {
	rad := theme.ActiveRadiusTokens()
	isLight := a.IsLightSig.Get()

	backdrop := s.Hex("#080d19")
	cardBg := s.Hex("#10192d")
	titleCol := s.Hex("#f8fafc")
	subCol := s.Hex("#94a3b8")
	if isLight {
		backdrop = s.Hex("#f1f5f9")
		cardBg = s.Hex("#ffffff")
		titleCol = s.Hex("#0f172a")
		subCol = s.Hex("#475569")
	}

	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.ZIndex(90),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(backdrop),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		a.SplashActiveSig.Set(false)
	}).Children(func() {
		ui.Column().Style(
			s.Width(440),
			s.Padding(32, 36),
			s.Align(s.Center),
			s.Gap(16),
			s.Radius(max(rad.LG, 12)),
			s.Background(cardBg),
			s.BorderWidth(1),
			s.BorderColor(s.Hex("#38bdf8").Alpha(0.38)),
			s.Shadow(s.BoxShadow{Y: 18, Blur: 48, Color: s.Hex("#06b6d4").Alpha(0.22)}),
		).Children(func() {
			// 60fps Animated Vector Siphon Convergence Emblem Canvas
			ui.Box().Style(
				s.Width(176),
				s.Height(156),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				var rawT float32
				if a.SplashProgressOverride >= 0 {
					rawT = a.SplashProgressOverride
				} else {
					if a.splashStart.IsZero() {
						a.splashStart = p.Now()
					}
					el := p.Now().Sub(a.splashStart)
					rawT = float32(el) / float32(startupSplashDuration)
					if rawT >= 1.0 {
						ui.AfterFrame(func() {
							a.SplashActiveSig.Set(false)
						})
						rawT = 1.0
					} else if !p.ReduceMotion() {
						p.AnimationFrame()
					}
				}

				t := smoothStepCubic(min(1.0, rawT*1.15))
				cx := r.X + r.W*0.5
				cy := r.Y + r.H*0.5

				cyan := s.Hex("#38bdf8")
				teal := s.Hex("#06b6d4")
				emerald := s.Hex("#10b981")

				// 1. Expanding convergence shockwave rings
				for ringIdx := 0; ringIdx < 2; ringIdx++ {
					phase := math.Mod(float64(rawT)*1.4+float64(ringIdx)*0.45, 1.0)
					ringR := float32(22.0 + phase*52.0)
					alpha := float32((1.0 - phase) * 0.36)
					var ring ui.Path
					ring.Circle(cx, cy+4, ringR)
					p.StrokePath(&ring, 2.0, cyan.Alpha(alpha))
				}

				// 2. Outer precision chassis frame
				frameS := float32(116.0)
				fx := cx - frameS*0.5
				fy := cy - frameS*0.5
				p.Fill(ui.Rect{X: fx - 2, Y: fy - 2, W: frameS + 4, H: frameS + 4}, cyan.Alpha(0.78), rad.MD+1)
				p.FillGradient(ui.Rect{X: fx, Y: fy, W: frameS, H: frameS}, ui.LinearGradient{
					From:  s.Hex("#0f1b33"),
					To:    s.Hex("#09101f"),
					Angle: 145,
					Oklab: true,
				}, rad.MD)

				// 3. Three animated converging siphon streams descending from top packets
				dropOffset := (1.0 - t) * -22.0
				pktY := fy + 16 + dropOffset*0.5
				xs := [3]float32{cx - 32, cx, cx + 32}
				for i, px := range xs {
					col := cyan
					if i == 1 {
						col = s.Hex("#bae6fd")
					}
					p.Fill(ui.Rect{X: px - 5.5, Y: pktY, W: 11, H: 8}, col.Alpha(0.35+0.65*t), 1.5)
				}

				// Central & flank 45-degree convergence tracks growing smoothly with t
				trackGrow := smoothStepCubic(min(1.0, max(0, (rawT-0.08)*1.35)))
				if trackGrow > 0.02 {
					p.Fill(ui.Rect{X: cx - 5.5, Y: fy + 28, W: 11, H: 36 * trackGrow}, teal, 1)

					var leftTrack ui.Path
					leftTrack.MoveTo(cx-37, fy+28)
					leftTrack.LineTo(cx-26, fy+28)
					leftTrack.LineTo(cx-26+20*trackGrow, fy+28+22*trackGrow)
					leftTrack.LineTo(cx-37+20*trackGrow, fy+28+22*trackGrow)
					leftTrack.Close()
					p.FillPath(&leftTrack, cyan.Alpha(0.92))

					var rightTrack ui.Path
					rightTrack.MoveTo(cx+26, fy+28)
					rightTrack.LineTo(cx+37, fy+28)
					rightTrack.LineTo(cx+37-20*trackGrow, fy+28+22*trackGrow)
					rightTrack.LineTo(cx+26-20*trackGrow, fy+28+22*trackGrow)
					rightTrack.Close()
					p.FillPath(&rightTrack, cyan.Alpha(0.92))
				}

				// 4. Emerald siphon spearhead & storage platen igniting at convergence
				spearT := smoothStepCubic(min(1.0, max(0, (rawT-0.22)*1.45)))
				if spearT > 0.01 {
					sy := fy + 64 + (1.0-spearT)*8
					var spear ui.Path
					spear.MoveTo(cx-24*spearT, sy)
					spear.LineTo(cx+24*spearT, sy)
					spear.LineTo(cx, sy+25*spearT)
					spear.Close()
					p.FillPathGradient(&spear, ui.LinearGradient{
						From:  s.Hex("#34d399"),
						To:    emerald,
						Angle: 180,
						Oklab: true,
					})

					p.Fill(ui.Rect{X: cx - 34, Y: fy + 95, W: 48 * spearT, H: 7}, emerald, 1.5)
					p.Fill(ui.Rect{X: cx + 18, Y: fy + 95, W: 16 * spearT, H: 7}, cyan, 1.5)
				}
			})

			// Wordmark & live status caption
			ui.Column().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text("S I P H O N").Style(
					s.FontSize(20),
					s.FontWeight(s.Bold),
					s.LetterSpacing(3.5),
					s.TextColor(titleCol),
				)
				ui.Text("Multi-Stream Transfers · Magnet Swarms · Offline Site Archives").Style(
					s.FontSize(11.5),
					s.TextColor(subCol),
				)
			})

			// Animated Sweep Progress Ribbon
			ui.Box().Style(
				s.Width(280),
				s.Height(5),
				s.Radius(99),
				s.Background(s.Hex("#38bdf8").Alpha(0.16)),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				var prog float32 = 0.72
				if a.SplashProgressOverride >= 0 {
					prog = a.SplashProgressOverride
				} else if !a.splashStart.IsZero() {
					prog = min(1.0, float32(p.Now().Sub(a.splashStart))/float32(startupSplashDuration))
					if prog < 1.0 && !p.ReduceMotion() {
						p.AnimationFrame()
					}
				}
				fillW := max(12, r.W*smoothStepCubic(prog))
				p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, ui.LinearGradient{
					From:  s.Hex("#38bdf8"),
					To:    s.Hex("#10b981"),
					Angle: 90,
					Oklab: true,
				}, 3)
			})

			ui.Text("Click anywhere to enter immediately").Style(
				s.FontSize(10),
				s.TextColor(subCol.Alpha(0.75)),
			)
		})
	})
}
