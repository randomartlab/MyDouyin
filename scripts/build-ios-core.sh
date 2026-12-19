#!/usr/bin/env bash
# Build MyDouyinCore.xcframework, the iOS app's Go core (cmd/ioscore), from
# one libmydouyin_core.a per slice (-buildmode=c-archive) with the header
# mydouyin_core.h and its module map. Check that the iOS dependency graph has
# no macOS desktop packages (mygo, purego) and that each archive exports the
# six MyDouyinCore C functions.
#
# Usage:
#   ./scripts/build-ios-core.sh [--out DIR] [--slice device|simulator|maccatalyst]... [--copy-to DIR]
#
# device is iphoneos/arm64 (ios-arm64), simulator is iphonesimulator/arm64
# (ios-arm64-simulator), maccatalyst is the macOS SDK's iOS-on-Mac arm64
# (ios-arm64-maccatalyst); all three by default. The framework is written to
# DIR/MyDouyinCore.xcframework (default build.noindex/ios-core); --copy-to
# also copies it into that directory (e.g. ios/Frameworks).
#
# Environment: GO (default: go on PATH, else ~/.local/bin/go).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

SLICES=()
OUT="$ROOT/build.noindex/ios-core"
COPY_TO=""
while [[ $# -gt 0 ]]; do
	case "$1" in
	--slice) SLICES+=("$2"); shift 2 ;;
	--out) OUT="$2"; shift 2 ;;
	--copy-to) COPY_TO="$2"; shift 2 ;;
	-h|--help) sed -n '2,16p' "$0"; exit 0 ;;
	*) echo "unknown option: $1" >&2; exit 2 ;;
	esac
done
[[ ${#SLICES[@]} -gt 0 ]] || SLICES=(device simulator maccatalyst)
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

GO="${GO:-$(command -v go || true)}"
[[ -n "$GO" ]] || GO="$HOME/.local/bin/go"
[[ -x "$GO" ]] || { echo "go not found (set GO=...)" >&2; exit 1; }

MIN_IOS=17.0
SYMBOLS=(_MyDouyinCoreFreeString _MyDouyinCoreResume _MyDouyinCoreStart _MyDouyinCoreStop _MyDouyinCoreSuspend _MyDouyinCoreTrim)

echo "==> iOS dependency graph"
deps="$(CGO_ENABLED=1 GOOS=ios GOARCH=arm64 "$GO" list -deps ./cmd/ioscore)"
desktop="$(grep -E '^github\.com/(egoist/mygo|ebitengine/purego)(/|$)' <<<"$deps" || true)"
if [[ -n "$desktop" ]]; then
	echo "cmd/ioscore pulls macOS desktop packages into the iOS build:" >&2
	echo "$desktop" >&2
	exit 1
fi
echo "    $(wc -l <<<"$deps" | tr -d ' ') packages, 0 mygo, 0 purego"

HEADERS="$OUT/headers"
rm -rf "$HEADERS"
mkdir -p "$HEADERS"
cat >"$HEADERS/mydouyin_core.h" <<'EOF'
#ifndef MYDOUYIN_CORE_H
#define MYDOUYIN_CORE_H

#ifdef __cplusplus
extern "C" {
#endif

char* MyDouyinCoreStart(const char* dataDir, const char* cacheDir, const char* configJSON);
void MyDouyinCoreStop(void);
void MyDouyinCoreTrim(int level);
void MyDouyinCoreSuspend(void);
char* MyDouyinCoreResume(void);
void MyDouyinCoreFreeString(char* s);

#ifdef __cplusplus
}
#endif

#endif
EOF
cat >"$HEADERS/module.modulemap" <<'EOF'
module MyDouyinCore {
    header "mydouyin_core.h"
    export *
    link "resolv"
    link framework "CoreFoundation"
    link framework "Security"
}
EOF

XCF_ARGS=()
WANT_IDS=()
for slice in "${SLICES[@]}"; do
	case "$slice" in
	device) sdk=iphoneos; id=ios-arm64 ;;
	simulator) sdk=iphonesimulator; id=ios-arm64-simulator ;;
	maccatalyst) sdk=macosx; id=ios-arm64-maccatalyst ;;
	*) echo "unsupported slice $slice (device, simulator or maccatalyst)" >&2; exit 2 ;;
	esac
	dir="$OUT/$slice"
	lib="$dir/libmydouyin_core.a"
	sysroot="$(xcrun --sdk "$sdk" --show-sdk-path)"
	case "$slice" in
	device) flags="-arch arm64 -isysroot $sysroot -miphoneos-version-min=$MIN_IOS" ;;
	simulator) flags="-arch arm64 -isysroot $sysroot -mios-simulator-version-min=$MIN_IOS" ;;
	maccatalyst) flags="-target arm64-apple-ios$MIN_IOS-macabi -isysroot $sysroot -iframework $sysroot/System/iOSSupport/System/Library/Frameworks" ;;
	esac
	mkdir -p "$dir"
	echo "==> $slice ($sdk/arm64, iOS $MIN_IOS)"
	CGO_ENABLED=1 GOOS=ios GOARCH=arm64 \
		CC="$(xcrun --sdk "$sdk" --find clang)" CXX="$(xcrun --sdk "$sdk" --find clang++)" \
		CGO_CFLAGS="$flags" CGO_CXXFLAGS="$flags" CGO_LDFLAGS="$flags" \
		"$GO" build -trimpath -buildmode=c-archive -ldflags "-s -w" -o "$lib" ./cmd/ioscore
	rm -f "$dir/libmydouyin_core.h" # Go's _cgo_export.h; the framework ships mydouyin_core.h

	syms="$(nm -gU "$lib" 2>/dev/null | awk '{print $NF}' | grep '^_MyDouyinCore' | sort -u)"
	want="$(printf '%s\n' "${SYMBOLS[@]}")"
	if [[ "$syms" != "$want" ]]; then
		echo "$lib exports:" >&2; echo "$syms" >&2
		echo "want:" >&2; echo "$want" >&2
		exit 1
	fi
	echo "    $(du -h "$lib" | cut -f1 | tr -d ' ')  ${lib#$ROOT/}  (${#SYMBOLS[@]} symbols)"
	XCF_ARGS+=(-library "$lib" -headers "$HEADERS")
	WANT_IDS+=("$id")
done

XCF="$OUT/MyDouyinCore.xcframework"
rm -rf "$XCF"
xcodebuild -create-xcframework "${XCF_ARGS[@]}" -output "$XCF" >/dev/null
ids="$(plutil -extract AvailableLibraries json -o - "$XCF/Info.plist" | grep -o '"LibraryIdentifier":"[^"]*"' | cut -d'"' -f4 | sort)"
want="$(printf '%s\n' "${WANT_IDS[@]}" | sort)"
[[ "$ids" == "$want" ]] || { echo "$XCF has slices [$ids], want [$want]" >&2; exit 1; }
echo "==> $(du -sh "$XCF" | cut -f1 | tr -d ' ')  ${XCF#$ROOT/}  ($(tr '\n' ' ' <<<"$ids"| sed 's/ $//'))"

if [[ -n "$COPY_TO" ]]; then
	mkdir -p "$COPY_TO"
	rm -rf "$COPY_TO/MyDouyinCore.xcframework"
	cp -R "$XCF" "$COPY_TO/"
	echo "    -> $COPY_TO/MyDouyinCore.xcframework"
fi
