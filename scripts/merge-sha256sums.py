#!/usr/bin/env python3
"""Merge per-track SHA256SUMS entries without clobbering the other track.

Usage:
  scripts/merge-sha256sums.py --track desktop|mobile --new <path> [--existing <path>] --out <path>
"""

import argparse
import os
import re
import sys
import tempfile

MOBILE_APK_RE = re.compile(r"^mydouyin-tv-(?:api22-)?.+\.apk$")
MOBILE_IPA_RE = re.compile(r"^mydouyin-ios-.+\.ipa$")
DESKTOP_EXTS = (".tar.gz", ".delta", ".exe", ".dmg", ".deb", ".rpm", ".zip", ".msi", ".pkg")
SEMVER_TAIL_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+-.+$")
SEMVER_ONLY_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+$")
LINE_RE = re.compile(r"^([0-9a-fA-F]{8,128})(?:  | \*|\s+\*?)([^\s<>]+)\s*$")


def is_mobile_asset(name: str) -> bool:
    if "/" in name:
        return False
    return bool(MOBILE_APK_RE.match(name) or MOBILE_IPA_RE.match(name))


def split_desktop_ext(name: str) -> tuple[str, str]:
    for ext in DESKTOP_EXTS:
        if name.endswith(ext):
            stem = name[: -len(ext)]
            if stem:
                return stem, ext
    return "", ""


def is_desktop_asset(name: str) -> bool:
    if "/" in name or is_mobile_asset(name):
        return False
    if name.startswith(("mydouyin-tv-", "mydouyin-ios-", "mydouyin-companion-", "tvbox-engine-")):
        return False
    stem, ext = split_desktop_ext(name)
    if not ext:
        return False
    if ext == ".delta":
        if not stem.startswith("mydouyin-"):
            return False
        rest = stem[len("mydouyin-") :]
        idx = rest.find("-to-")
        if idx <= 0:
            return False
        return bool(SEMVER_TAIL_RE.match(rest[idx + len("-to-") :]))
    for prefix in ("mydouyin-setup-", "mydouyin-"):
        if stem.startswith(prefix):
            if SEMVER_TAIL_RE.match(stem[len(prefix) :]):
                return True
    if stem.startswith("mydouyin_"):
        rest = stem[len("mydouyin_") :]
        if "_" in rest:
            ver, arch = rest.split("_", 1)
            if arch and SEMVER_ONLY_RE.match(ver):
                return True
    return False


def parse_sums(path: str) -> dict[str, str]:
    entries: dict[str, str] = {}
    with open(path, "r", encoding="utf-8", errors="replace") as fh:
        for raw in fh:
            line = raw.strip()
            if not line:
                continue
            m = LINE_RE.match(line)
            if not m:
                continue
            entries[m.group(2)] = m.group(1).lower()
    return entries


def main() -> int:
    parser = argparse.ArgumentParser(description="Merge per-track SHA256SUMS entries cleanly.")
    parser.add_argument("--track", required=True, choices=("desktop", "mobile"), help="Track being updated")
    parser.add_argument("--new", required=True, dest="new_path", help="Path to new per-track SHA256SUMS")
    parser.add_argument("--existing", dest="existing_path", help="Path to existing combined SHA256SUMS")
    parser.add_argument("--out", required=True, dest="out_path", help="Destination path for merged SHA256SUMS")
    args = parser.parse_args()

    if not os.path.isfile(args.new_path):
        print(f"merge-sha256sums: --new file not found: {args.new_path}", file=sys.stderr)
        return 1

    replace_fn = is_desktop_asset if args.track == "desktop" else is_mobile_asset

    merged: dict[str, str] = {}
    if args.existing_path and os.path.isfile(args.existing_path):
        for name, digest in parse_sums(args.existing_path).items():
            if replace_fn(name):
                continue
            merged[name] = digest

    for name, digest in parse_sums(args.new_path).items():
        merged[name] = digest

    out_dir = os.path.dirname(os.path.abspath(args.out_path))
    os.makedirs(out_dir, exist_ok=True)
    fd, tmp_path = tempfile.mkstemp(prefix=".SHA256SUMS.", dir=out_dir)
    try:
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as fh:
            for name in sorted(merged):
                fh.write(f"{merged[name]}  {name}\n")
            fh.flush()
            os.fsync(fh.fileno())
        os.chmod(tmp_path, 0o644)
        os.replace(tmp_path, args.out_path)
    except Exception:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
        raise
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
