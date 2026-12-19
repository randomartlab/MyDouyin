#!/usr/bin/env bash
# Build an unsigned MyDouyin iOS .ipa suitable for sideloading via TrollStore,
# SideStore, AltStore, or Sideloadly.
#
# Usage:
#   ./scripts/build-ios-ipa.sh [--version <ver>] [--skip-core] [--out <dir>] [--release-dir <dir>]
#
# Options:
#   --version <ver>     Override MARKETING_VERSION / output version
#                       (default: mobile-version.txt, fallback ios/project.yml)
#   --skip-core         Reuse existing ios/Frameworks/MyDouyinCore.xcframework
#   --out <dir>         Directory to write mydouyin-ios-<ver>-unsigned.ipa
#                       (default: build.noindex/ios-ipa)
#   --release-dir <dir> Also copy .ipa into <dir>/ios/ and update <dir>/SHA256SUMS
#   -h, --help          Show this help
set -euo pipefail

ROOT=${MYDOUYIN_REPO:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

VERSION=""
SKIP_CORE=0
OUT="$ROOT/build.noindex/ios-ipa"
RELEASE_DIR=""

die() { printf 'build-ios-ipa: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,15p' "$0"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      usage; exit 0 ;;
    --skip-core)
      SKIP_CORE=1 ;;
    --version)
      [[ $# -ge 2 ]] || die "missing value for --version"
      VERSION=$2; shift ;;
    --version=*)
      VERSION=${1#*=} ;;
    --out)
      [[ $# -ge 2 ]] || die "missing value for --out"
      OUT=$2; shift ;;
    --out=*)
      OUT=${1#*=} ;;
    --release-dir)
      [[ $# -ge 2 ]] || die "missing value for --release-dir"
      RELEASE_DIR=$2; shift ;;
    --release-dir=*)
      RELEASE_DIR=${1#*=} ;;
    *)
      die "unknown option: $1" ;;
  esac
  shift
done

if [[ $OUT != /* ]]; then
  OUT="$PWD/$OUT"
fi
if [[ -n $RELEASE_DIR && $RELEASE_DIR != /* ]]; then
  RELEASE_DIR="$PWD/$RELEASE_DIR"
fi

if [[ -n $VERSION ]]; then
  VERSION=${VERSION#v}
elif [[ -f "$ROOT/mobile-version.txt" ]]; then
  VERSION=$(tr -d '[:space:]' < "$ROOT/mobile-version.txt")
  VERSION=${VERSION#v}
elif [[ -f "$ROOT/ios/project.yml" ]]; then
  VERSION=$(python3 - "$ROOT/ios/project.yml" <<'PY'
import re, sys
text = open(sys.argv[1], encoding="utf-8").read()
m = re.search(r'^\s*MARKETING_VERSION:\s*"?([^"\s]+)"?', text, re.M)
print(m.group(1) if m else "")
PY
)
fi
[[ -n $VERSION ]] || die "could not determine iOS version (pass --version or provide mobile-version.txt)"

command -v xcodebuild >/dev/null 2>&1 || die "xcodebuild not found"
command -v zip >/dev/null 2>&1 || die "zip not found"
command -v unzip >/dev/null 2>&1 || die "unzip not found"
command -v plutil >/dev/null 2>&1 || die "plutil not found"

if [[ $SKIP_CORE -eq 0 ]]; then
  echo "==> Building iOS Go core (device slice)"
  "$SCRIPT_DIR/build-ios-core.sh" --slice device --copy-to "$ROOT/ios/Frameworks"
fi

xcf="$ROOT/ios/Frameworks/MyDouyinCore.xcframework"
[[ -d $xcf ]] || die "missing $xcf (run without --skip-core or run scripts/build-ios-core.sh --slice device --copy-to ios/Frameworks)"

work=$(mktemp -d "${TMPDIR:-/tmp}/mydouyin-ios-ipa.XXXXXX")
trap 'rm -rf "$work"' EXIT

derived="$work/DerivedData"
echo "==> Building MyDouyin.app (iphoneos Release, version $VERSION)"
xcodebuild \
  -project "$ROOT/ios/MyDouyin.xcodeproj" \
  -scheme MyDouyin \
  -sdk iphoneos \
  -configuration Release \
  -derivedDataPath "$derived" \
  "MARKETING_VERSION=$VERSION" \
  CODE_SIGNING_ALLOWED=NO \
  CODE_SIGNING_REQUIRED=NO \
  CODE_SIGN_IDENTITY="" \
  build

app="$derived/Build/Products/Release-iphoneos/MyDouyin.app"
[[ -d $app ]] || die "expected MyDouyin.app not found at $app"

stage="$work/stage"
mkdir -p "$stage/Payload"
ditto "$app" "$stage/Payload/MyDouyin.app"
find "$stage/Payload" -name '.DS_Store' -delete

mkdir -p "$OUT"
ipa_name="mydouyin-ios-${VERSION}-unsigned.ipa"
ipa_path="$OUT/$ipa_name"
rm -f "$ipa_path"

echo "==> Packaging $ipa_name"
(
  cd "$stage"
  zip -qry "$ipa_path" Payload
)

verify_dir="$work/verify"
mkdir -p "$verify_dir"
unzip -qq "$ipa_path" "Payload/MyDouyin.app/MyDouyin" "Payload/MyDouyin.app/Info.plist" -d "$verify_dir" \
  || die "IPA verification failed: missing Payload/MyDouyin.app/MyDouyin or Info.plist"
[[ -f "$verify_dir/Payload/MyDouyin.app/MyDouyin" ]] || die "missing Payload/MyDouyin.app/MyDouyin inside $ipa_path"
[[ -f "$verify_dir/Payload/MyDouyin.app/Info.plist" ]] || die "missing Payload/MyDouyin.app/Info.plist inside $ipa_path"

got_ver=$(plutil -extract CFBundleShortVersionString raw -o - "$verify_dir/Payload/MyDouyin.app/Info.plist")
if [[ $got_ver != "$VERSION" ]]; then
  die "Info.plist CFBundleShortVersionString=$got_ver, want $VERSION"
fi

sha=$(shasum -a 256 "$ipa_path" | awk '{print $1}')
size=$(du -h "$ipa_path" | awk '{print $1}')
printf '==> Verified %s (%s, CFBundleShortVersionString=%s, sha256=%s)\n' "$ipa_path" "$size" "$got_ver" "$sha"

if [[ -n $RELEASE_DIR ]]; then
  mkdir -p "$RELEASE_DIR/ios"
  cp "$ipa_path" "$RELEASE_DIR/ios/$ipa_name"
  if [[ -f "$RELEASE_DIR/SHA256SUMS" ]]; then
    grep -v "  ${ipa_name}\$" "$RELEASE_DIR/SHA256SUMS" > "$RELEASE_DIR/SHA256SUMS.tmp" || true
    printf '%s  %s\n' "$sha" "$ipa_name" >> "$RELEASE_DIR/SHA256SUMS.tmp"
    mv "$RELEASE_DIR/SHA256SUMS.tmp" "$RELEASE_DIR/SHA256SUMS"
  else
    printf '%s  %s\n' "$sha" "$ipa_name" > "$RELEASE_DIR/SHA256SUMS"
  fi
  printf '==> Copied into %s/ios/%s\n' "$RELEASE_DIR" "$ipa_name"
fi
