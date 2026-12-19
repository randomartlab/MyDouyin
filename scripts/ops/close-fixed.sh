#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/ops/close-fixed.sh <desktop|mobile> <version> [--repo <owner/repo>] [--dry-run] [--input <json-file>]

Comment on and close open `fixed-in-main` issues matching a released track.

Arguments:
  desktop|mobile      Release track (desktop -> v<version>, mobile -> mobile-v<version>)
  version             Release version (e.g. 0.3.20 or 0.4.0)

Options:
  --repo <owner/repo> GitHub repository (defaults to origin remote or gh repo)
  --dry-run           Print planned comments & closures without mutating GitHub
  --input <json-file> Read open issues JSON array from local file instead of calling gh
  -h, --help          Show this help
EOF
}

TRACK=""
VERSION=""
REPO=""
DRY_RUN="0"
INPUT_FILE=""

POSITIONAL=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --repo)
      [[ $# -ge 2 ]] || { echo "error: --repo requires a value" >&2; exit 1; }
      REPO="$2"
      shift 2
      ;;
    --dry-run)
      DRY_RUN="1"
      shift
      ;;
    --input)
      [[ $# -ge 2 ]] || { echo "error: --input requires a value" >&2; exit 1; }
      INPUT_FILE="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      echo "error: unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
    *)
      POSITIONAL+=("$1")
      shift
      ;;
  esac
done

if [[ ${#POSITIONAL[@]} -ne 2 ]]; then
  echo "error: expected <desktop|mobile> <version>" >&2
  usage >&2
  exit 1
fi

TRACK="${POSITIONAL[0]}"
VERSION="${POSITIONAL[1]}"

if [[ "$TRACK" != "desktop" && "$TRACK" != "mobile" ]]; then
  echo "error: track must be 'desktop' or 'mobile', got: $TRACK" >&2
  exit 1
fi

python3 - "$TRACK" "$VERSION" "$REPO" "$DRY_RUN" "$INPUT_FILE" <<'PY'
import json
import re
import subprocess
import sys

target_track = sys.argv[1]
raw_version = sys.argv[2].strip()
repo = sys.argv[3].strip()
dry_run = sys.argv[4] == "1"
input_file = sys.argv[5].strip()

# Normalize version string
if target_track == "mobile":
    version = re.sub(r"^(?:mobile-v|v)", "", raw_version, flags=re.IGNORECASE)
else:
    version = re.sub(r"^v", "", raw_version, flags=re.IGNORECASE)

if not re.match(r"^\d+\.\d+\.\d+(?:[.-][0-9A-Za-z._-]+)?$", version):
    print(f"error: invalid version: {raw_version}", file=sys.stderr)
    sys.exit(1)

DESKTOP_LABELS = {
    "platform:windows",
    "platform:macos",
    "platform:linux",
}
MOBILE_LABELS = {
    "platform:android",
    "platform:android-tv",
    "platform:ios",
    "lane:android-tv",
}
MOBILE_TITLE_RE = re.compile(
    r"(?<![A-Za-z])(?:android|ios|iphone|ipad)(?![A-Za-z])|安卓|电视端|(?<![A-Za-z])tv端",
    re.IGNORECASE,
)


def infer_repo():
    if repo:
        return repo
    proc = subprocess.run(
        ["git", "remote", "get-url", "origin"],
        capture_output=True,
        text=True,
    )
    if proc.returncode == 0:
        url = proc.stdout.strip()
        m = re.search(r"github\.com[:/]([^/\s]+/[^/\s]+?)(?:\.git)?$", url)
        if m:
            return m.group(1)
    if not input_file:
        proc2 = subprocess.run(
            ["gh", "repo", "view", "--json", "nameWithOwner", "-q", ".nameWithOwner"],
            capture_output=True,
            text=True,
        )
        if proc2.returncode == 0 and proc2.stdout.strip():
            return proc2.stdout.strip()
    return "margbug01/MyDouyin"


def extract_labels(issue):
    raw_labels = issue.get("labels") or []
    names = []
    for item in raw_labels:
        if isinstance(item, dict):
            name = str(item.get("name") or "").strip()
        else:
            name = str(item).strip()
        if name:
            names.append(name)
    return names


def classify_track(labels_lower, title):
    if labels_lower & MOBILE_LABELS:
        return "mobile"
    if MOBILE_TITLE_RE.search(title or ""):
        return "mobile"
    return "desktop"


def load_issues(resolved_repo):
    if input_file:
        try:
            with open(input_file, "r", encoding="utf-8") as fh:
                data = json.load(fh)
        except Exception as exc:
            print(f"error: failed to read --input {input_file}: {exc}", file=sys.stderr)
            sys.exit(1)
        if not isinstance(data, list):
            print("error: --input JSON must be an array of issues", file=sys.stderr)
            sys.exit(1)
        return data

    cmd = [
        "gh", "issue", "list",
        "--state", "open",
        "--label", "fixed-in-main",
        "--limit", "200",
        "--json", "number,title,labels,state",
        "-R", resolved_repo,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True)
    if proc.returncode != 0:
        msg = (proc.stderr or proc.stdout).strip()
        print(f"error: gh issue list failed: {msg}", file=sys.stderr)
        sys.exit(1)
    try:
        return json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        print(f"error: invalid JSON from gh issue list: {exc}", file=sys.stderr)
        sys.exit(1)


resolved_repo = infer_repo()
tag = f"v{version}" if target_track == "desktop" else f"mobile-v{version}"
release_url = f"https://github.com/{resolved_repo}/releases/tag/{tag}"

if target_track == "desktop":
    comment_body = (
        f"已在桌面端正式版 [{tag}]({release_url}) 中修复并发布。"
        "请升级到最新版本验证；若仍有问题，欢迎补充复现信息或重新打开。"
    )
else:
    comment_body = (
        f"已在移动端正式版 [{tag}]({release_url}) 中修复并发布。"
        "请升级到最新版本验证；若仍有问题，欢迎补充复现信息或重新打开。"
    )

issues = load_issues(resolved_repo)
matched = []
dual_track_skipped = []

for issue in issues:
    state = str(issue.get("state") or "OPEN").upper()
    if state != "OPEN":
        continue
    labels = extract_labels(issue)
    labels_lower = {l.lower() for l in labels}
    if "fixed-in-main" not in labels_lower:
        continue

    number = issue.get("number")
    title = str(issue.get("title") or "").strip()
    has_desktop_lbl = bool(labels_lower & DESKTOP_LABELS)
    has_mobile_lbl = bool(labels_lower & MOBILE_LABELS)

    if has_desktop_lbl and has_mobile_lbl:
        dual_track_skipped.append((int(number), title, labels))
        continue

    issue_track = classify_track(labels_lower, title)
    if issue_track == target_track:
        matched.append((int(number), title))

matched.sort(key=lambda x: x[0])
dual_track_skipped.sort(key=lambda x: x[0])

mode_prefix = "[dry-run] " if dry_run else ""
print(f"{mode_prefix}track={target_track} tag={tag} release_url={release_url} matched={len(matched)}")

for number, title in matched:
    if dry_run:
        print(f"[dry-run] close #{number}: {title}")
        print(f"  comment: {comment_body}")
    else:
        for cmd in (
            ["gh", "issue", "comment", str(number), "-R", resolved_repo, "--body", comment_body],
            ["gh", "issue", "close", str(number), "-R", resolved_repo, "--reason", "completed"],
        ):
            proc = subprocess.run(cmd, capture_output=True, text=True)
            if proc.returncode != 0:
                msg = (proc.stderr or proc.stdout).strip()
                print(f"error: {' '.join(cmd)} failed: {msg}", file=sys.stderr)
                sys.exit(1)
        print(f"closed #{number}: {title}")

for number, title, _labels in dual_track_skipped:
    print(f"{mode_prefix}skip #{number} (both desktop and mobile platform labels present; verify both tracks released): {title}")

sys.exit(0)
PY
