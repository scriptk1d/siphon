#!/usr/bin/env python3
# SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
# Copyright (c) 2026 scriptk1d
"""Regenerates Siphon 0px sharp industrial SVG, PNG (16..1024), ICO, and ICNS icon assets."""

import io
import struct
from pathlib import Path
import numpy as np
from PIL import Image, ImageDraw

REPO_ROOT = Path(__file__).resolve().parent.parent

ICON_SVG_0PX = """<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024" width="1024" height="1024" shape-rendering="geometricPrecision">
  <defs>
    <linearGradient id="bgGrad" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%" stop-color="#131e36"/>
      <stop offset="55%" stop-color="#0b1222"/>
      <stop offset="100%" stop-color="#070b15"/>
    </linearGradient>
    <linearGradient id="rimGrad" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%" stop-color="#38bdf8"/>
      <stop offset="50%" stop-color="#06b6d4"/>
      <stop offset="100%" stop-color="#10b981"/>
    </linearGradient>
    <linearGradient id="chamberGrad" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#132644"/>
      <stop offset="100%" stop-color="#091324"/>
    </linearGradient>
    <linearGradient id="cyanGrad" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#7dd3fc"/>
      <stop offset="48%" stop-color="#38bdf8"/>
      <stop offset="100%" stop-color="#06b6d4"/>
    </linearGradient>
    <linearGradient id="emeraldGrad" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#34d399"/>
      <stop offset="100%" stop-color="#10b981"/>
    </linearGradient>
  </defs>

  <!-- 0px sharp flat industrial chassis -->
  <rect x="64" y="64" width="896" height="896" fill="url(#bgGrad)" stroke="url(#rimGrad)" stroke-width="32" stroke-linejoin="miter"/>

  <!-- Precision inner datum grid frame & 0px corner ticks -->
  <rect x="128" y="128" width="768" height="768" fill="none" stroke="#172a46" stroke-width="8"/>
  <path d="M144 208 L144 144 L208 144 M816 144 L880 144 L880 208 M144 816 L144 880 L208 880 M816 880 L880 880 L880 816"
        fill="none" stroke="#38bdf8" stroke-width="12" stroke-linecap="butt" stroke-linejoin="miter" opacity="0.48"/>

  <!-- Recessed central siphon throat chamber -->
  <rect x="408" y="424" width="208" height="176" fill="url(#chamberGrad)" stroke="#1e3a5f" stroke-width="12"/>

  <!-- Flank industrial aperture clamps -->
  <path d="M208 464 L256 512 L208 560" fill="none" stroke="#38bdf8" stroke-width="28" stroke-linecap="butt" stroke-linejoin="miter" opacity="0.68"/>
  <rect x="280" y="496" width="88" height="32" fill="#1e3a5f"/>
  <path d="M816 464 L768 512 L816 560" fill="none" stroke="#38bdf8" stroke-width="28" stroke-linecap="butt" stroke-linejoin="miter" opacity="0.68"/>
  <rect x="656" y="496" width="88" height="32" fill="#1e3a5f"/>

  <!-- Discrete top range-segment packet blocks (unified y=240 bottom datum) -->
  <rect x="240" y="176" width="80" height="64" fill="#7dd3fc"/>
  <rect x="472" y="160" width="80" height="80" fill="#e0f2fe"/>
  <rect x="704" y="176" width="80" height="64" fill="#7dd3fc"/>

  <!-- Three converging multi-stream siphon tracks (unified y=264 top datum & 80u optical width) -->
  <polygon points="240,264 320,264 320,320 480,480 480,584 432,584 432,544 240,352" fill="url(#cyanGrad)"/>
  <rect x="472" y="264" width="80" height="320" fill="url(#cyanGrad)"/>
  <polygon points="704,264 784,264 784,352 592,544 592,584 544,584 544,480 704,320" fill="url(#cyanGrad)"/>

  <!-- 0px sharp emerald vector spearhead with precision core lock slot -->
  <polygon points="312,568 712,568 712,592 512,792 312,592" fill="url(#emeraldGrad)"/>
  <rect x="472" y="600" width="80" height="44" fill="#0b1222"/>

  <!-- 0px segmented disk storage platen (y=824..880 flush with y=880 bottom datum ticks) -->
  <rect x="240" y="824" width="416" height="56" fill="url(#emeraldGrad)"/>
  <rect x="672" y="824" width="112" height="56" fill="#38bdf8"/>
</svg>
"""

ICON_SVG_SYMBOLIC = """<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" shape-rendering="crispEdges">
  <rect x="3" y="2" width="3" height="2" fill="currentColor"/>
  <rect x="10.5" y="2" width="3" height="2" fill="currentColor"/>
  <rect x="18" y="2" width="3" height="2" fill="currentColor"/>
  <polygon points="3,5 6,5 6,7.5 10.5,12 10.5,14 8.5,14 8.5,12.8 3,7.3" fill="currentColor"/>
  <rect x="10.5" y="5" width="3" height="9" fill="currentColor"/>
  <polygon points="18,5 21,5 21,7.3 15.5,12.8 15.5,14 13.5,14 13.5,12 18,7.5" fill="currentColor"/>
  <polygon points="6,13.5 18,13.5 18,14.5 12,20 6,14.5" fill="currentColor"/>
  <rect x="4" y="21" width="11" height="2" fill="currentColor"/>
  <rect x="16.5" y="21" width="3.5" height="2" fill="currentColor"/>
</svg>
"""


def hex_rgb(h: str):
    h = h.lstrip("#")
    return (int(h[0:2], 16), int(h[2:4], 16), int(h[4:6], 16))


def lerp_color(stops, t):
    t = np.clip(t, 0.0, 1.0)
    out = np.zeros(t.shape + (3,), dtype=np.float32)
    for i in range(len(stops) - 1):
        p0, c0 = stops[i]
        p1, c1 = stops[i + 1]
        mask = (t >= p0) & (t <= p1) if i < len(stops) - 2 else (t >= p0)
        local_t = np.where(p1 > p0, (t - p0) / (p1 - p0), 0.0)
        local_t = np.clip(local_t, 0.0, 1.0)[..., None]
        col = (1.0 - local_t) * np.array(c0, dtype=np.float32) + local_t * np.array(c1, dtype=np.float32)
        out = np.where(mask[..., None], col, out)
    return np.clip(np.round(out), 0, 255).astype(np.uint8)


def fill_gradient_masked(canvas_np, mask_img, x0, y0, x1, y1, stops):
    mask_np = np.array(mask_img, dtype=np.float32) / 255.0
    ys, xs = np.nonzero(mask_np > 0)
    if len(xs) == 0:
        return
    min_y, max_y = ys.min(), ys.max() + 1
    min_x, max_x = xs.min(), xs.max() + 1
    yy, xx = np.mgrid[min_y:max_y, min_x:max_x]
    dx, dy = float(x1 - x0), float(y1 - y0)
    denom = dx * dx + dy * dy
    t = ((xx - x0) * dx + (yy - y0) * dy) / denom if denom > 0 else np.zeros_like(xx, dtype=np.float32)
    grad_rgb = lerp_color(stops, t)
    sub_alpha = mask_np[min_y:max_y, min_x:max_x][..., None]
    dst = canvas_np[min_y:max_y, min_x:max_x]
    src_rgb = grad_rgb.astype(np.float32)
    dst_rgb = dst[..., :3].astype(np.float32)
    dst_a = dst[..., 3:4].astype(np.float32) / 255.0
    out_a = sub_alpha + dst_a * (1.0 - sub_alpha)
    safe_a = np.where(out_a > 1e-6, out_a, 1.0)
    out_rgb = (src_rgb * sub_alpha + dst_rgb * dst_a * (1.0 - sub_alpha)) / safe_a
    dst[..., :3] = np.clip(np.round(out_rgb), 0, 255).astype(np.uint8)
    dst[..., 3:4] = np.clip(np.round(out_a * 255.0), 0, 255).astype(np.uint8)


def fill_solid_masked(canvas_np, mask_img, rgb, opacity=1.0):
    mask_np = (np.array(mask_img, dtype=np.float32) / 255.0) * opacity
    ys, xs = np.nonzero(mask_np > 0)
    if len(xs) == 0:
        return
    min_y, max_y = ys.min(), ys.max() + 1
    min_x, max_x = xs.min(), xs.max() + 1
    sub_alpha = mask_np[min_y:max_y, min_x:max_x][..., None]
    dst = canvas_np[min_y:max_y, min_x:max_x]
    src_rgb = np.array(rgb, dtype=np.float32)
    dst_rgb = dst[..., :3].astype(np.float32)
    dst_a = dst[..., 3:4].astype(np.float32) / 255.0
    out_a = sub_alpha + dst_a * (1.0 - sub_alpha)
    safe_a = np.where(out_a > 1e-6, out_a, 1.0)
    out_rgb = (src_rgb * sub_alpha + dst_rgb * dst_a * (1.0 - sub_alpha)) / safe_a
    dst[..., :3] = np.clip(np.round(out_rgb), 0, 255).astype(np.uint8)
    dst[..., 3:4] = np.clip(np.round(out_a * 255.0), 0, 255).astype(np.uint8)


def render_master_rgba(scale=2):
    S = 1024 * scale
    c = lambda v: int(round(v * scale))
    pts = lambda seq: [(c(x), c(y)) for (x, y) in seq]
    canvas = np.zeros((S, S, 4), dtype=np.uint8)

    bg_stops = [(0.0, hex_rgb("#131e36")), (0.55, hex_rgb("#0b1222")), (1.0, hex_rgb("#070b15"))]
    rim_stops = [(0.0, hex_rgb("#38bdf8")), (0.50, hex_rgb("#06b6d4")), (1.0, hex_rgb("#10b981"))]
    chamber_stops = [(0.0, hex_rgb("#132644")), (1.0, hex_rgb("#091324"))]
    cyan_stops = [(0.0, hex_rgb("#7dd3fc")), (0.48, hex_rgb("#38bdf8")), (1.0, hex_rgb("#06b6d4"))]
    emerald_stops = [(0.0, hex_rgb("#34d399")), (1.0, hex_rgb("#10b981"))]

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(48), c(48), c(976) - 1, c(976) - 1], fill=255)
    fill_gradient_masked(canvas, m, c(48), c(48), c(976), c(976), rim_stops)

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(80), c(80), c(944) - 1, c(944) - 1], fill=255)
    fill_gradient_masked(canvas, m, c(64), c(64), c(960), c(960), bg_stops)

    m = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(m)
    d.rectangle([c(124), c(124), c(900) - 1, c(900) - 1], fill=255)
    d.rectangle([c(132), c(132), c(892) - 1, c(892) - 1], fill=0)
    fill_solid_masked(canvas, m, hex_rgb("#172a46"))

    m = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(m)
    for rx in ([138, 138, 150, 208], [138, 138, 208, 150], [874, 138, 886, 208], [816, 138, 886, 150],
               [138, 816, 150, 886], [138, 874, 208, 886], [874, 816, 886, 886], [816, 874, 886, 886]):
        d.rectangle([c(rx[0]), c(rx[1]), c(rx[2]) - 1, c(rx[3]) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#38bdf8"), opacity=0.48)

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(402), c(418), c(622) - 1, c(606) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#1e3a5f"))

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(414), c(430), c(610) - 1, c(594) - 1], fill=255)
    fill_gradient_masked(canvas, m, c(408), c(424), c(408), c(600), chamber_stops)

    m = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(m)
    d.rectangle([c(280), c(496), c(368) - 1, c(528) - 1], fill=255)
    d.rectangle([c(656), c(496), c(744) - 1, c(528) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#1e3a5f"))

    m = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(m)
    d.polygon(pts([(198, 474), (218, 454), (276, 512), (218, 570), (198, 550), (236, 512)]), fill=255)
    d.polygon(pts([(826, 474), (806, 454), (748, 512), (806, 570), (826, 550), (788, 512)]), fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#38bdf8"), opacity=0.68)

    m = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(m)
    d.rectangle([c(240), c(176), c(320) - 1, c(240) - 1], fill=255)
    d.rectangle([c(704), c(176), c(784) - 1, c(240) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#7dd3fc"))

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(472), c(160), c(552) - 1, c(240) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#e0f2fe"))

    m = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(m)
    d.polygon(pts([(240, 264), (320, 264), (320, 320), (480, 480), (480, 584), (432, 584), (432, 544), (240, 352)]), fill=255)
    d.rectangle([c(472), c(264), c(552) - 1, c(584) - 1], fill=255)
    d.polygon(pts([(704, 264), (784, 264), (784, 352), (592, 544), (592, 584), (544, 584), (544, 480), (704, 320)]), fill=255)
    fill_gradient_masked(canvas, m, c(512), c(264), c(512), c(584), cyan_stops)

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).polygon(pts([(312, 568), (712, 568), (712, 592), (512, 792), (312, 592)]), fill=255)
    fill_gradient_masked(canvas, m, c(512), c(568), c(512), c(792), emerald_stops)

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(472), c(600), c(552) - 1, c(644) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#0b1222"))

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(240), c(824), c(656) - 1, c(880) - 1], fill=255)
    fill_gradient_masked(canvas, m, c(240), c(824), c(240), c(880), emerald_stops)

    m = Image.new("L", (S, S), 0)
    ImageDraw.Draw(m).rectangle([c(672), c(824), c(784) - 1, c(880) - 1], fill=255)
    fill_solid_masked(canvas, m, hex_rgb("#38bdf8"))

    return Image.fromarray(canvas, mode="RGBA")


def build_icns(png_by_size: dict[int, bytes]) -> bytes:
    chunks = []
    for ostype, sz in [(b"icp4", 16), (b"icp5", 32), (b"icp6", 64), (b"ic07", 128), (b"ic08", 256), (b"ic09", 512), (b"ic10", 1024)]:
        data = png_by_size[sz]
        chunks.append(ostype + struct.pack(">I", 8 + len(data)) + data)
    body = b"".join(chunks)
    return b"icns" + struct.pack(">I", 8 + len(body)) + body


def build_ico(png_by_size: dict[int, bytes], sizes=(16, 24, 32, 48, 64, 128, 256)) -> bytes:
    header = struct.pack("<HHH", 0, 1, len(sizes))
    offset = 6 + 16 * len(sizes)
    entries, payloads = [], []
    for sz in sizes:
        data = png_by_size[sz]
        wb = 0 if sz >= 256 else sz
        entries.append(struct.pack("<BBBBHHII", wb, wb, 0, 0, 1, 32, len(data), offset))
        payloads.append(data)
        offset += len(data)
    return header + b"".join(entries) + b"".join(payloads)


def main() -> None:
    (REPO_ROOT / "assets/icon.svg").write_text(ICON_SVG_0PX, encoding="utf-8")
    (REPO_ROOT / "assets/icon_symbolic.svg").write_text(ICON_SVG_SYMBOLIC, encoding="utf-8")
    (REPO_ROOT / "pkg/appicon/icon.svg").write_text(ICON_SVG_0PX, encoding="utf-8")

    master = render_master_rgba(scale=2)
    png_bytes = {}
    for sz in [1024, 512, 256, 128, 64, 48, 32, 24, 16]:
        buf = io.BytesIO()
        master.resize((sz, sz), Image.Resampling.LANCZOS).save(buf, format="PNG", optimize=True)
        png_bytes[sz] = buf.getvalue()

    (REPO_ROOT / "assets/icon.png").write_bytes(png_bytes[1024])
    for sz in [512, 256, 128, 64, 48, 32, 24, 16]:
        (REPO_ROOT / f"assets/icon_{sz}.png").write_bytes(png_bytes[sz])
    (REPO_ROOT / "assets/icon.ico").write_bytes(build_ico(png_bytes))
    (REPO_ROOT / "assets/icon.icns").write_bytes(build_icns(png_bytes))

    for sz in [256, 64, 32]:
        (REPO_ROOT / f"pkg/appicon/icon_{sz}.png").write_bytes(png_bytes[sz])
    for sz in [16, 24, 32, 48, 128]:
        (REPO_ROOT / f"extensions/webext/icons/icon_{sz}.png").write_bytes(png_bytes[sz])


if __name__ == "__main__":
    main()
