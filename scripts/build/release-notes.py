#!/usr/bin/env python3
"""Generate a concise categorized download table for GitHub Release notes."""

from __future__ import annotations

import argparse
from pathlib import Path


def render_notes(version: str, dist_dir: Path) -> str:
    files = sorted(p.name for p in dist_dir.iterdir() if p.is_file() and not p.name.endswith(".sha256"))

    def pick(*suffixes: str, prefix: str = "") -> str:
        matched = [f"`{f}`" for f in files if f.startswith(prefix) and any(f.endswith(s) for s in suffixes)]
        return " / ".join(matched) if matched else "—"

    deb = pick(".deb", prefix="roami_")
    linux_tar = pick(".tar.gz", prefix="roami-linux-")
    dmg = pick(".dmg", prefix="Roami-")
    darwin_tar = pick(".tar.gz", prefix="roami-darwin-")
    msi = pick(".msi", prefix="Roami-")
    win_zip = pick(".zip", prefix="roami-windows-")
    apk = pick(".apk", prefix="roami")

    return (
        f"## Roami {version}\n\n"
        "All desktop/server packages bundle `roami`, `roami-term`, and a self-contained Python 3.12 runtime "
        "with hash-pinned offline wheels (no pre-installed Python, Go, or Node required).\n\n"
        "| Platform | Installer (Recommended) | Portable Archive (with startup script) |\n"
        "| --- | --- | --- |\n"
        f"| **Ubuntu / Debian** | {deb} | {linux_tar} (`./start.sh`) |\n"
        f"| **Other Linux** | `curl -fsSL https://raw.githubusercontent.com/ybz21/Roami/main/install.sh \\| bash` | {linux_tar} (`./start.sh`) |\n"
        f"| **macOS (Apple Silicon / Intel)** | {dmg} (`Roami.app` menu bar) | {darwin_tar} (`./start.sh`) |\n"
        f"| **Windows 10 / 11 (x64)** | {msi} (Per-User, no UAC) | {win_zip} (`start.cmd` / `start.ps1`) |\n"
        f"| **Android** | {apk} | — |\n\n"
        "> **Checksum & Unsigned Build Notice:** Every archive and installer ships with a matching `.sha256` file. "
        "Before commercial signing/notarization certificates are configured: on macOS, drag `Roami.app` to `/Applications` "
        "and allow it via System Settings → Privacy & Security (or run `xattr -dr com.apple.quarantine /Applications/Roami.app`); "
        "on Windows, choose **More info → Run anyway** in SmartScreen after verifying SHA-256.\n"
    )


def main() -> int:
    parser = argparse.ArgumentParser(description="Render categorized GitHub Release notes")
    parser.add_argument("version")
    parser.add_argument("dist_dir", type=Path)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    body = render_notes(args.version, args.dist_dir)
    if args.output:
        args.output.write_text(body, encoding="utf-8")
    else:
        print(body)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
