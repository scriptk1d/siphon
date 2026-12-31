#!/usr/bin/env python3
# SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
# Copyright (c) 2026 scriptk1d

"""Package Chrome (.zip) and Firefox (.xpi) browser extensions with root-level manifest.json."""

import argparse
import json
import pathlib
import re
import sys
import zipfile


SHARED_FILES = [
    "background.js",
    "popup.html",
    "popup.css",
    "popup.js",
    "icons/icon_16.png",
    "icons/icon_24.png",
    "icons/icon_32.png",
    "icons/icon_48.png",
    "icons/icon_128.png",
]


def numeric_manifest_version(raw_ver: str) -> str:
    """Browser manifests require 1-4 dot-separated integers (strip leading v and prerelease tags)."""
    cleaned = raw_ver.strip().lstrip("vV")
    m = re.match(r"^(\d+(?:\.\d+){0,3})", cleaned)
    if not m:
        raise ValueError(f"cannot derive numeric manifest version from {raw_ver!r}")
    return m.group(1)


def build_extension_archive(
    src_dir: pathlib.Path,
    manifest_name: str,
    out_path: pathlib.Path,
    manifest_ver: str,
) -> None:
    manifest_path = src_dir / manifest_name
    manifest_data = json.loads(manifest_path.read_text(encoding="utf-8"))
    manifest_data["version"] = manifest_ver
    manifest_bytes = (json.dumps(manifest_data, indent=2) + "\n").encode("utf-8")

    out_path.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(out_path, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
        zf.writestr("manifest.json", manifest_bytes)
        for rel in SHARED_FILES:
            fp = src_dir / rel
            if not fp.is_file():
                raise FileNotFoundError(f"missing extension asset: {fp}")
            zf.write(fp, arcname=rel)


def verify_archive(path: pathlib.Path, expect_browser: str) -> None:
    with zipfile.ZipFile(path, "r") as zf:
        names = set(zf.namelist())
        if "manifest.json" not in names:
            raise AssertionError(f"{path.name}: manifest.json must be at archive root")
        for rel in SHARED_FILES:
            if rel not in names:
                raise AssertionError(f"{path.name}: missing {rel}")
        manifest = json.loads(zf.read("manifest.json").decode("utf-8"))
        bg = manifest.get("background", {})
        if expect_browser == "chrome":
            if bg.get("service_worker") != "background.js" or "scripts" in bg:
                raise AssertionError(f"{path.name}: invalid Chrome MV3 background: {bg}")
        elif expect_browser == "firefox":
            if bg.get("scripts") != ["background.js"] or "service_worker" in bg:
                raise AssertionError(f"{path.name}: invalid Firefox MV3 background: {bg}")
            gecko_id = manifest.get("browser_specific_settings", {}).get("gecko", {}).get("id", "")
            if not gecko_id:
                raise AssertionError(f"{path.name}: missing browser_specific_settings.gecko.id")


def main() -> int:
    ap = argparse.ArgumentParser(description="Package Siphon Chrome and Firefox browser extensions")
    ap.add_argument("--src", default="extensions/webext", help="Source webext directory")
    ap.add_argument("--out", default="release-assets", help="Output directory for archives")
    ap.add_argument("--version", required=True, help="Release version, e.g. 0.1.8")
    ap.add_argument("--tag", required=True, help="Release tag, e.g. v0.1.8")
    args = ap.parse_args()

    src_dir = pathlib.Path(args.src)
    out_dir = pathlib.Path(args.out)
    mver = numeric_manifest_version(args.version)

    chrome_zip = out_dir / f"siphon-{args.tag}-browser-chrome.zip"
    firefox_xpi = out_dir / f"siphon-{args.tag}-browser-firefox.xpi"

    build_extension_archive(src_dir, "manifest.json", chrome_zip, mver)
    build_extension_archive(src_dir, "manifest.firefox.json", firefox_xpi, mver)

    verify_archive(chrome_zip, "chrome")
    verify_archive(firefox_xpi, "firefox")

    print(f"Packaged & verified:\n  {chrome_zip}\n  {firefox_xpi}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
