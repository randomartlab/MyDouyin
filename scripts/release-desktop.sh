#!/usr/bin/env bash
# Desktop-only release wrapper: builds Desktop artifacts (never Android TV),
# publishes to Cloudflare R2 + GitHub Releases (+ optional Linux Companion and
# Cloudflare Pages site), and optionally closes fixed desktop issues.
#
# Usage:
#   scripts/release-desktop.sh [options]
#
# Options:
#   --dry-run             Print planned actions without mutating remotes
#   --skip-build          Skip build-release.sh and publish an existing release dir
#   --with-companion      Also build & publish Linux Companion (publish-companion-linux.sh)
#   --no-site             Skip Cloudflare Pages docs/ deployment
#   --platform <list>     Override target platforms passed to build-release.sh
#   --release-dir <dir>   Use an existing release directory (implies --skip-build)
#   --r2-only             Publish to Cloudflare R2 only
#   --github-only         Publish to GitHub Releases only
#   --no-prune            Skip R2 pruning after upload
#   --close-issues        Close fixed-in-main desktop issues via scripts/ops/close-fixed.sh
#   -h, --help            Show this help
set -euo pipefail

repo=${MYDOUYIN_REPO:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}
script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
build_root="$repo/build.noindex"

dry_run=0
skip_build=0
with_companion=0
no_site=0
r2_only=0
github_only=0
no_prune=0
close_issues=0
platform_override=""
release_dir=""

die() { printf 'release-desktop: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,20p' "$0"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --dry-run) dry_run=1 ;;
    --skip-build) skip_build=1 ;;
    --with-companion) with_companion=1 ;;
    --no-site) no_site=1 ;;
    --r2-only) r2_only=1 ;;
    --github-only) github_only=1 ;;
    --no-prune) no_prune=1 ;;
    --close-issues) close_issues=1 ;;
    --platform)
      [[ $# -ge 2 ]] || die "missing value for --platform"
      platform_override=$2; shift ;;
    --platform=*)
      platform_override=${1#*=} ;;
    --release-dir)
      [[ $# -ge 2 ]] || die "missing value for --release-dir"
      release_dir=$2; shift ;;
    --release-dir=*)
      release_dir=${1#*=} ;;
    *)
      die "unknown option: $1" ;;
  esac
  shift
done

if [[ $r2_only -eq 1 && $github_only -eq 1 ]]; then
  die "--r2-only and --github-only cannot be used together"
fi

if [[ -n $release_dir ]]; then
  skip_build=1
  if [[ $release_dir != /* ]]; then
    release_dir="$PWD/$release_dir"
  fi
fi

[[ -f "$repo/mygo.json" ]] || die "mygo.json not found in $repo"
version=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' "$repo/mygo.json")
[[ -n $version ]] || die "could not determine version from $repo/mygo.json"

printf '==> Desktop release v%s\n' "$version"

build_script="$script_dir/build-release.sh"
if [[ -x "$repo/scripts/build-release.sh" ]]; then
  build_script="$repo/scripts/build-release.sh"
fi

publish_script="$script_dir/publish-release.sh"
if [[ -x "$repo/scripts/publish-release.sh" ]]; then
  publish_script="$repo/scripts/publish-release.sh"
fi

companion_script="$script_dir/publish-companion-linux.sh"
if [[ -x "$repo/scripts/publish-companion-linux.sh" ]]; then
  companion_script="$repo/scripts/publish-companion-linux.sh"
fi

if [[ $skip_build -eq 0 ]]; then
  build_args=()
  if [[ -n $platform_override ]]; then
    build_args+=(--platform "$platform_override")
  fi
  if [[ $dry_run -eq 1 ]]; then
    printf '[dry-run] %s %s\n' "$build_script" "${build_args[*]:-(default desktop platforms)}"
  else
    "$build_script" ${build_args[@]+"${build_args[@]}"}
    release_dir=$(ls -dt "$build_root"/release-* 2>/dev/null | head -n 1 || true)
  fi
fi

pub_args=(--version "$version")
[[ $dry_run -eq 1 ]] && pub_args+=(--dry-run)
[[ $no_site -eq 1 ]] && pub_args+=(--no-site)
[[ $r2_only -eq 1 ]] && pub_args+=(--r2-only)
[[ $github_only -eq 1 ]] && pub_args+=(--github-only)
[[ $no_prune -eq 1 ]] && pub_args+=(--no-prune)

if [[ -z $release_dir ]]; then
  release_dir=$(ls -dt "$build_root"/release-* 2>/dev/null | head -n 1 || true)
fi

if [[ $dry_run -eq 1 && $skip_build -eq 0 && ( -z $release_dir || ! -d $release_dir ) ]]; then
  printf '[dry-run] %s %s <built-release-dir>\n' "$publish_script" "${pub_args[*]}"
else
  [[ -n $release_dir && -d $release_dir ]] || die "release directory not found (pass --release-dir or run without --skip-build)"
  "$publish_script" "${pub_args[@]}" "$release_dir"
fi

if [[ $with_companion -eq 1 ]]; then
  comp_args=(--version "$version")
  [[ $dry_run -eq 1 ]] && comp_args+=(--dry-run)
  [[ $r2_only -eq 1 ]] && comp_args+=(--r2-only)
  [[ $github_only -eq 1 ]] && comp_args+=(--github-only)
  if [[ $dry_run -eq 1 ]]; then
    printf '[dry-run] %s %s\n' "$companion_script" "${comp_args[*]}"
  else
    "$companion_script" "${comp_args[@]}"
  fi
fi

if [[ $close_issues -eq 1 ]]; then
  close_script="$repo/scripts/ops/close-fixed.sh"
  if [[ ! -x $close_script ]]; then
    close_script="$script_dir/ops/close-fixed.sh"
  fi
  if [[ -x $close_script ]]; then
    if [[ $dry_run -eq 1 ]]; then
      "$close_script" desktop "$version" --dry-run
    else
      "$close_script" desktop "$version"
    fi
  else
    printf 'release-desktop: skipping --close-issues (%s not found)\n' "$close_script" >&2
  fi
fi

printf '==> Desktop release v%s finished\n' "$version"
