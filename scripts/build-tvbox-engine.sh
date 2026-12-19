#!/usr/bin/env bash
# Build or install the standalone local TVBox T3 companion engine (GPL-3.0 upstream)
# from qfw66/xiugou-tv into an external directory or portable .zip archive.
#
# MyDouyin itself stays Apache-2.0 pure Go and never embeds upstream GPL sources;
# this script builds the out-of-process HTTP companion JAR on demand.
#
# Usage:
#   ./scripts/build-tvbox-engine.sh [--install] [--bundle-jre] [--jre-arch x64|aarch64] [--out-dir DIR] [--zip FILE] [--repo URL] [--ref REF]
#
# --jre-arch builds the bundled macOS JRE for another CPU (Intel: x64) by
# linking the jmods of a matching Temurin JDK, downloaded on demand.
set -euo pipefail

REPO="${TVBOX_ENGINE_REPO:-https://github.com/qfw66/xiugou-tv.git}"
REF="${TVBOX_ENGINE_REF:-main}"
INSTALL=0
BUNDLE_JRE=0
JRE_ARCH=""
OUT_DIR=""
ZIP_PATH=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --install) INSTALL=1; shift ;;
    --bundle-jre) BUNDLE_JRE=1; shift ;;
    --jre-arch) JRE_ARCH="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --zip) ZIP_PATH="$2"; shift 2 ;;
    --repo) REPO="$2"; shift 2 ;;
    --ref) REF="$2"; shift 2 ;;
    -h|--help)
      sed -n '2,15p' "$0"
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 1
      ;;
  esac
done

default_install_dir() {
  case "$(uname -s)" in
    Darwin) echo "$HOME/Library/Application Support/Douyin/tvbox/engine" ;;
    *) echo "${XDG_CONFIG_HOME:-$HOME/.config}/Douyin/tvbox/engine" ;;
  esac
}

if [[ "$INSTALL" -eq 1 && -z "$OUT_DIR" ]]; then
  OUT_DIR="$(default_install_dir)"
fi
if [[ -z "$OUT_DIR" && -z "$ZIP_PATH" ]]; then
  OUT_DIR="$(default_install_dir)"
fi

find_jdk_home() {
  if [[ -n "${JAVA_HOME:-}" && -x "$JAVA_HOME/bin/javac" ]]; then
    echo "$JAVA_HOME"
    return 0
  fi
  for cand in \
    /opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home \
    /opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home \
    /usr/local/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home \
    /usr/local/opt/openjdk/libexec/openjdk.jdk/Contents/Home; do
    if [[ -x "$cand/bin/javac" ]]; then
      echo "$cand"
      return 0
    fi
  done
  if [[ "$(uname -s)" == "Darwin" ]] && jh="$(/usr/libexec/java_home -v 17+ 2>/dev/null)" && [[ -x "$jh/bin/javac" ]]; then
    echo "$jh"
    return 0
  fi
  if command -v javac >/dev/null 2>&1; then
    local bin
    bin="$(command -v javac)"
    if [[ "$bin" != "/usr/bin/javac" ]]; then
      dirname "$(dirname "$(readlink -f "$bin" 2>/dev/null || echo "$bin")")"
      return 0
    fi
  fi
  return 1
}

JDK_HOME="$(find_jdk_home)" || {
  echo "Error: JDK 17+ (javac) not found. Install OpenJDK 21 (e.g. brew install openjdk@21) or set JAVA_HOME." >&2
  exit 1
}
export PATH="$JDK_HOME/bin:$PATH"
echo "Using JDK: $JDK_HOME ($(javac -version 2>&1))"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/mydouyin-tvbox-engine.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

SRC="$WORK/src"
BUILD="$WORK/build"
DIST="$WORK/dist"
mkdir -p "$BUILD" "$DIST"

echo "==> Cloning $REPO ($REF)..."
git clone --depth 1 --branch "$REF" "$REPO" "$SRC"

"$(cd "$(dirname "$0")" && pwd)/tvbox-engine-unidbg.sh" "$SRC/companion/lib-unidbg"

CP="$(find "$SRC/companion/lib" "$SRC/companion/lib-unidbg" -name '*.jar' ! -name 'json-2*.jar' | sort | tr '\n' ':')"

echo "==> Compiling android-bridge..."
find "$SRC/android-bridge/src" -name '*.java' > "$WORK/bridge.list"
javac -J-Dfile.encoding=UTF-8 -encoding UTF-8 -d "$BUILD" -cp "$CP" @"$WORK/bridge.list"

echo "==> Compiling companion..."
find "$SRC/companion/src" -name '*.java' > "$WORK/comp.list"
javac -J-Dfile.encoding=UTF-8 -encoding UTF-8 -d "$BUILD" -cp "$BUILD:$CP" @"$WORK/comp.list"

echo "==> Merging runtime library classes..."
python3 - "$SRC/companion/lib" "$BUILD" << 'PYEOF'
import glob, os, sys, zipfile

lib_dir, out_dir = sys.argv[1], sys.argv[2]
services = {}
jars = sorted(glob.glob(os.path.join(lib_dir, "*.jar")))
for jp in jars:
    name = os.path.basename(jp)
    skip_org = name.startswith("json-2")
    with zipfile.ZipFile(jp) as zf:
        for info in zf.infolist():
            if info.is_dir():
                continue
            fn = info.filename
            if skip_org and (fn.startswith("org/") or fn == "org"):
                continue
            if fn.startswith("META-INF/services/") and len(fn) > len("META-INF/services/"):
                sname = os.path.basename(fn)
                lst = services.setdefault(sname, [])
                for line in zf.read(info).decode("utf-8", errors="ignore").splitlines():
                    line = line.strip()
                    if line and line not in lst:
                        lst.append(line)
                continue
            if fn.startswith("META-INF/") and (
                fn.endswith((".SF", ".DSA", ".RSA")) or fn == "META-INF/MANIFEST.MF"
            ):
                continue
            dest = os.path.join(out_dir, fn)
            os.makedirs(os.path.dirname(dest), exist_ok=True)
            with open(dest, "wb") as f:
                f.write(zf.read(info))

os.makedirs(os.path.join(out_dir, "META-INF", "services"), exist_ok=True)
for sname, lines in services.items():
    with open(os.path.join(out_dir, "META-INF", "services", sname), "w") as f:
        f.write("\n".join(lines) + "\n")
print(f"Merged {len(jars)} jars and {len(services)} META-INF/services descriptors")
PYEOF

if [[ -f "$BUILD/okhttp3/OkHttpClient\$Builder.class" ]]; then
  java -cp "$BUILD:$CP" com.fongmi.companion.agent.PatchOkHttp "$BUILD/okhttp3/OkHttpClient\$Builder.class" || true
fi

cp -R "$SRC/android-bridge/resources/"* "$BUILD/"

cat > "$WORK/MANIFEST.MF" << 'MF'
Manifest-Version: 1.0
Main-Class: com.fongmi.companion.Main
Premain-Class: com.fongmi.companion.agent.HttpLogAgent
Agent-Class: com.fongmi.companion.agent.HttpLogAgent
Can-Retransform-Classes: true

MF

echo "==> Packaging companion-service.jar..."
jar cfm "$DIST/companion-service.jar" "$WORK/MANIFEST.MF" -C "$BUILD" .
cp "$SRC/companion/libs/"*.jar "$DIST/"
cp -R "$SRC/companion/lib-unidbg" "$DIST/lib-unidbg"
cp -R "$SRC/companion/pyshell" "$DIST/pyshell"
for doc in LICENSE THIRD_PARTY_LICENSES.md; do
  [[ -f "$SRC/$doc" ]] && cp "$SRC/$doc" "$DIST/"
done

if [[ "$BUNDLE_JRE" -eq 1 ]]; then
  JLINK_MODS=()
  if [[ -n "$JRE_ARCH" ]]; then
    feature="$(sed -n 's/^JAVA_VERSION="\([0-9]*\).*/\1/p' "$JDK_HOME/release")"
    echo "==> Fetching Temurin $feature macOS $JRE_ARCH jmods..."
    mkdir -p "$WORK/target-jdk"
    curl -fsSL "https://api.adoptium.net/v3/binary/latest/$feature/ga/mac/$JRE_ARCH/jdk/hotspot/normal/eclipse" |
      tar -xzf - -C "$WORK/target-jdk"
    JLINK_MODS=(--module-path "$(echo "$WORK"/target-jdk/*/Contents/Home/jmods)")
  fi
  echo "==> Building minimal private JRE via jlink..."
  jlink ${JLINK_MODS[@]+"${JLINK_MODS[@]}"} \
    --add-modules java.base,java.logging,java.xml,java.sql,java.naming,java.management,java.desktop,java.net.http,jdk.httpserver,jdk.crypto.ec,jdk.unsupported,jdk.zipfs \
    --strip-debug --no-man-pages --no-header-files --compress=zip-6 \
    --output "$DIST/jre"
  du -sh "$DIST/jre"
fi

if [[ -n "$OUT_DIR" ]]; then
  echo "==> Installing engine to $OUT_DIR..."
  mkdir -p "$OUT_DIR"
  rm -rf "$OUT_DIR/lib-unidbg" "$OUT_DIR/pyshell" "$OUT_DIR/jre"
  cp -R "$DIST/"* "$OUT_DIR/"
  du -sh "$OUT_DIR"
fi

if [[ -n "$ZIP_PATH" ]]; then
  echo "==> Writing archive $ZIP_PATH..."
  mkdir -p "$(dirname "$ZIP_PATH")"
  rm -f "$ZIP_PATH"
  (cd "$DIST" && zip -qr "$ZIP_PATH" .)
  ls -lh "$ZIP_PATH"
fi

echo "Done."
