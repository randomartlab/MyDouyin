#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/ops/diff-guard.sh [--base <ref>] [--head <ref>] [--max-files <N>] [--max-lines <N>] [--json]

Zero-token deterministic mechanical guardrail before auto-merging an agent fix branch.

Options:
  --base <ref>       Base git ref (default: origin/main)
  --head <ref>       Head git ref (default: HEAD)
  --max-files <N>    Maximum changed files allowed (default: 15)
  --max-lines <N>    Maximum added+deleted lines allowed (default: 800)
  --json             Print only JSON summary to stdout
  -h, --help         Show this help

Exit codes:
  0  PASS (safe for automatic merge once unit tests pass)
  2  NEEDS_HUMAN (flagged by mechanical rule)
  1  ERROR (bad arguments or git failure)
EOF
}

BASE="origin/main"
HEAD_REF="HEAD"
MAX_FILES="15"
MAX_LINES="800"
JSON_ONLY="0"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --base)
      [[ $# -ge 2 ]] || { echo "error: --base requires a value" >&2; exit 1; }
      BASE="$2"
      shift 2
      ;;
    --head)
      [[ $# -ge 2 ]] || { echo "error: --head requires a value" >&2; exit 1; }
      HEAD_REF="$2"
      shift 2
      ;;
    --max-files)
      [[ $# -ge 2 ]] || { echo "error: --max-files requires a value" >&2; exit 1; }
      MAX_FILES="$2"
      shift 2
      ;;
    --max-lines)
      [[ $# -ge 2 ]] || { echo "error: --max-lines requires a value" >&2; exit 1; }
      MAX_LINES="$2"
      shift 2
      ;;
    --json)
      JSON_ONLY="1"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if ! [[ "$MAX_FILES" =~ ^[0-9]+$ ]]; then
  echo "error: --max-files must be a non-negative integer: $MAX_FILES" >&2
  exit 1
fi
if ! [[ "$MAX_LINES" =~ ^[0-9]+$ ]]; then
  echo "error: --max-lines must be a non-negative integer: $MAX_LINES" >&2
  exit 1
fi

python3 - "$BASE" "$HEAD_REF" "$MAX_FILES" "$MAX_LINES" "$JSON_ONLY" <<'PY'
import fnmatch
import json
import os
import re
import subprocess
import sys

base_ref = sys.argv[1]
head_ref = sys.argv[2]
max_files = int(sys.argv[3])
max_lines = int(sys.argv[4])
json_only = sys.argv[5] == "1"

HIGH_RISK_PREFIXES = (
    "internal/media/",
    "internal/netproxy/",
    ".github/workflows/",
)
HIGH_RISK_EXACT = {
    "scripts/publish-release.sh",
    "scripts/prune-r2.go",
    "mygo.json",
    "mobile-version.txt",
}
HIGH_RISK_RE = re.compile(r"(auth|login|cookie|keystore|secret)", re.IGNORECASE)

FORBIDDEN_PATTERNS = (
    "ffmpeg*",
    "ffprobe*",
    "avcodec*",
    "*.keystore",
    "*.jks",
    "*.key",
)


def run_git(args):
    proc = subprocess.run(
        ["git", "-c", "core.quotepath=false", *args],
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        msg = (proc.stderr or proc.stdout).strip()
        raise RuntimeError(f"git {' '.join(args)} failed: {msg}")
    return proc.stdout


def is_test_file(path):
    base = os.path.basename(path)
    if base.endswith("_test.go") or base.endswith("Test.kt") or base.endswith("Tests.swift"):
        return True
    if fnmatch.fnmatch(path, "scripts/test-*.sh") or fnmatch.fnmatch(path, "scripts/ops/test-*.sh"):
        return True
    return False


def is_blank_or_comment(line, path):
    s = line.strip()
    if not s:
        return True
    if path.endswith(".sh"):
        return s.startswith("#")
    # Go, Kotlin, Swift comments
    if s.startswith("//") or s.startswith("/*") or s == "*/" or s == "*" or s.startswith("* "):
        return True
    return False


def is_high_risk_path(path):
    if path in HIGH_RISK_EXACT:
        return True
    for prefix in HIGH_RISK_PREFIXES:
        if path.startswith(prefix):
            return True
    if HIGH_RISK_RE.search(path):
        return True
    return False


def is_forbidden_file(path):
    base = os.path.basename(path).lower()
    return any(fnmatch.fnmatch(base, pat) for pat in FORBIDDEN_PATTERNS)


try:
    base_sha = run_git(["rev-parse", "--verify", f"{base_ref}^{{commit}}"]).strip()
    head_sha = run_git(["rev-parse", "--verify", f"{head_ref}^{{commit}}"]).strip()
    merge_base = run_git(["merge-base", base_sha, head_sha]).strip()
    diff_range = f"{merge_base}..{head_sha}"

    name_status_out = run_git(["diff", "--no-renames", "--name-status", diff_range])
    numstat_out = run_git(["diff", "--no-renames", "--numstat", diff_range])
except RuntimeError as exc:
    print(f"error: {exc}", file=sys.stderr)
    sys.exit(1)

entries = []
for raw in name_status_out.splitlines():
    if not raw.strip():
        continue
    parts = raw.split("\t", 1)
    if len(parts) != 2:
        continue
    status, path = parts[0].strip(), parts[1]
    entries.append((status, path))

total_lines = 0
for raw in numstat_out.splitlines():
    if not raw.strip():
        continue
    parts = raw.split("\t", 2)
    if len(parts) < 3:
        continue
    added_s, deleted_s = parts[0], parts[1]
    if added_s.isdigit():
        total_lines += int(added_s)
    if deleted_s.isdigit():
        total_lines += int(deleted_s)

total_files = len(entries)
reasons = []
details = []


def add_reason(code, detail):
    if code not in reasons:
        reasons.append(code)
    details.append(f"{code}: {detail}")


# Rule (a): Modified/deleted existing test assertions
checked_test_files = [
    path for status, path in entries
    if status in ("M", "D", "T") and is_test_file(path)
]
if checked_test_files:
    try:
        patch_out = run_git(["diff", "--no-renames", "-U0", diff_range, "--", *checked_test_files])
    except RuntimeError as exc:
        print(f"error: {exc}", file=sys.stderr)
        sys.exit(1)

    removed_counts = {}
    current_file = None
    in_hunk = False
    for line in patch_out.splitlines():
        if line.startswith("diff --git "):
            current_file = None
            in_hunk = False
            continue
        if not in_hunk and line.startswith("--- a/"):
            current_file = line[6:].rstrip("\t")
            continue
        if line.startswith("@@ "):
            in_hunk = True
            continue
        if in_hunk and current_file is not None:
            if line.startswith("\\ "):
                continue
            if line.startswith("-"):
                if not is_blank_or_comment(line[1:], current_file):
                    removed_counts[current_file] = removed_counts.get(current_file, 0) + 1

    for path in checked_test_files:
        cnt = removed_counts.get(path, 0)
        if cnt > 0:
            add_reason("modified_existing_test", f"{path} ({cnt} removed code line(s))")

# Rule (b): High-risk path gate
for _status, path in entries:
    if is_high_risk_path(path):
        add_reason("high_risk_path", path)

# Rule (c): Diff size gate
if total_files > max_files or total_lines > max_lines:
    parts = []
    if total_files > max_files:
        parts.append(f"files={total_files} > {max_files}")
    if total_lines > max_lines:
        parts.append(f"lines={total_lines} > {max_lines}")
    add_reason("oversized_diff", ", ".join(parts))

# Rule (d): Forbidden binary / FFmpeg / key files
for status, path in entries:
    if status != "D" and is_forbidden_file(path):
        add_reason("forbidden_file", path)

status_str = "needs_human" if reasons else "pass"
summary = {
    "status": status_str,
    "reasons": reasons,
    "files": total_files,
    "lines": total_lines,
    "details": details,
}

if json_only:
    print(json.dumps(summary, ensure_ascii=False))
else:
    print(f"diff-guard: {status_str.upper()} (range={diff_range}, files={total_files}/{max_files}, lines={total_lines}/{max_lines})")
    for item in details:
        print(f"  - {item}")
    print(json.dumps(summary, ensure_ascii=False))

sys.exit(2 if reasons else 0)
PY
