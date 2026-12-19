#!/usr/bin/env bash
# Derive the iOS app icon from the desktop icon (resources/icon.svg).
#
# The desktop icon draws its art inside a rounded square with a margin, a rim
# stroke and a drop shadow, as macOS icons do. iOS rounds the corners itself,
# so the same file used as-is shows a rounded tile inside a rounded tile. Here
# the art inside the tile is scaled to fill the whole 1024 canvas, clipped to a
# plain square, without the rim, and flattened to an opaque PNG (App Store
# icons may not have alpha).
#
# Usage: ./scripts/build-ios-icon.sh
# Needs only macOS: QuickLook (WebKit) renders the SVG, Swift drops the alpha.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="$ROOT/resources/icon.svg"
OUT="$ROOT/ios/MyDouyin/Resources/Assets.xcassets/AppIcon.appiconset/AppIcon.png"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# Each rewrite must hit exactly once: if icon.svg changes shape, stop rather
# than ship a half-converted icon.
rewrite() { # pattern replacement
	local count
	count="$(grep -c -F -- "$1" "$WORK/icon.svg" || true)"
	if [[ "$count" != 1 ]]; then
		echo "build-ios-icon: expected one \"$1\" in icon.svg, found $count" >&2
		exit 1
	fi
	FROM="$1" TO="$2" perl -0pi -e 's/\Q$ENV{FROM}\E/$ENV{TO}/' "$WORK/icon.svg"
}

cp "$SRC" "$WORK/icon.svg"
# The tile (64..960) fills the canvas: 1024 / 896 = 1.142857.
rewrite '<g transform="translate(100 100) scale(0.919643) translate(-64 -64)">' '<g transform="scale(1.142857) translate(-64 -64)">'
# A square clip; iOS draws the corners.
rewrite '<rect x="64" y="64" width="896" height="896" rx="206" />' '<rect x="64" y="64" width="896" height="896" />'
# No rim stroke around the tile.
rewrite '<rect x="66.5" y="66.5" width="891" height="891" rx="203.5" fill="none" stroke="url(#sqRim)" stroke-width="5" />' ''

qlmanage -t -s 1024 -o "$WORK" "$WORK/icon.svg" >/dev/null 2>&1
[[ -f "$WORK/icon.svg.png" ]] || { echo "build-ios-icon: QuickLook did not render icon.svg" >&2; exit 1; }

cat >"$WORK/flatten.swift" <<'EOF'
import AppKit
let args = CommandLine.arguments
guard let image = NSImage(contentsOfFile: args[1]),
      let cg = image.cgImage(forProposedRect: nil, context: nil, hints: nil) else { exit(1) }
let ctx = CGContext(data: nil, width: 1024, height: 1024, bitsPerComponent: 8, bytesPerRow: 0,
                    space: CGColorSpace(name: CGColorSpace.sRGB)!,
                    bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
ctx.setFillColor(CGColor(red: 1, green: 1, blue: 1, alpha: 1))
ctx.fill(CGRect(x: 0, y: 0, width: 1024, height: 1024))
ctx.draw(cg, in: CGRect(x: 0, y: 0, width: 1024, height: 1024))
let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: args[2]))
EOF
swift "$WORK/flatten.swift" "$WORK/icon.svg.png" "$OUT"

sips -g pixelWidth -g pixelHeight -g hasAlpha "$OUT" | tail -3
echo "-> ${OUT#"$ROOT/"}"
