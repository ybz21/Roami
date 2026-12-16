#!/usr/bin/env python3
"""Normalize a Git tag / release string into platform-specific package versions."""

from __future__ import annotations

import argparse
import datetime
import json
import re
import sys

SEMVER_RE = re.compile(
    r"^v?(?P<major>\d+)\.(?P<minor>\d+)\.(?P<patch>\d+)(?:-(?P<pre>[0-9A-Za-z.-]+))?$"
)


def parse_version(raw: str, run_number: int = 0) -> dict[str, str]:
    raw = raw.strip()
    if not raw:
        raise ValueError("version cannot be empty")
    match = SEMVER_RE.match(raw)
    if match:
        major = int(match.group("major"))
        minor = int(match.group("minor"))
        patch = int(match.group("patch"))
        pre = match.group("pre")
        base = f"{major}.{minor}.{patch}"
        if pre:
            deb = f"{base}~{re.sub(r'[^0-9A-Za-z.+~-]', '.', pre)}"
            macos_short = f"{base}-{pre}"
            digits = re.findall(r"\d+", pre)
            pre_num = int(digits[-1]) if digits else max(run_number, 1)
            pre_num = min(max(pre_num, 1), 65534)
            macos_bundle = f"{base}.{pre_num}"
            msi = f"{min(major, 255)}.{min(minor, 255)}.{min(patch, 65534)}.{pre_num}"
        else:
            deb = base
            macos_short = base
            macos_bundle = base
            msi = f"{min(major, 255)}.{min(minor, 255)}.{min(patch, 65534)}.0"
        return {
            "raw": raw,
            "file": raw.lstrip("v"),
            "deb": deb,
            "macos_short": macos_short,
            "macos_bundle": macos_bundle,
            "msi": msi,
        }

    # Non-semver manual dispatch (e.g. git SHA or custom label)
    today = datetime.datetime.now(datetime.timezone.utc)
    ymd = today.strftime("%Y%m%d")
    mmdd = int(today.strftime("%m%d"))
    slug = re.sub(r"[^0-9A-Za-z.-]", "", raw)[:12] or "dev"
    safe_run = min(max(run_number, 1), 65534)
    return {
        "raw": raw,
        "file": f"0.0.0-{slug}",
        "deb": f"0.0.0~git{ymd}.{slug}",
        "macos_short": f"0.0.0-{slug}",
        "macos_bundle": f"0.0.{mmdd}.{safe_run}",
        "msi": f"0.0.{mmdd}.{safe_run}",
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Compute platform package versions")
    parser.add_argument("version", help="Git tag or version string (e.g. v1.2.3)")
    parser.add_argument(
        "--field",
        choices=("raw", "file", "deb", "macos_short", "macos_bundle", "msi", "json"),
        default="json",
    )
    parser.add_argument("--run-number", type=int, default=0)
    args = parser.parse_args(argv)
    result = parse_version(args.version, run_number=args.run_number)
    if args.field == "json":
        print(json.dumps(result, indent=2))
    else:
        print(result[args.field])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
