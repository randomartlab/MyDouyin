#!/bin/bash
# Regression test for #954: the engine's lib-unidbg must load on Linux.
# Uses the real Maven Central artifacts, so it needs network access.
set -euo pipefail

script_dir=$(cd "$(dirname "$0")" && pwd)
fix="$script_dir/tvbox-engine-unidbg.sh"
maven=${MAVEN_REPO:-https://repo1.maven.org/maven2}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/mydouyin-test-unidbg.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

fetch() { # maven-path dest-dir
  curl -fsSL --retry 3 -o "$2/${1##*/}" "$maven/$1"
}

# The upstream engine (xiugou-tv v1.3.3) ships exactly this set.
upstream="$tmp/upstream"
mkdir -p "$upstream"
fetch com/github/zhkl0228/unicorn/1.0.15/unicorn-1.0.15.jar "$upstream"
fetch com/github/zhkl0228/unidbg-api/0.9.9/unidbg-api-0.9.9.jar "$upstream"
fetch com/github/zhkl0228/unidbg-android/0.9.9/unidbg-android-0.9.9.jar "$upstream"

# 1. The upstream set is repaired to one that loads on Linux.
"$fix" "$upstream" >"$tmp/fix.log"
got=$(cd "$upstream" && ls *.jar | tr '\n' ' ')
want="commons-logging-1.2.jar unicorn-1.0.14.jar unidbg-android-0.9.8.jar unidbg-api-0.9.8.jar "
[[ $got == "$want" ]] || { echo "FAIL: repaired lib-unidbg = $got, want $want" >&2; exit 1; }
grep -q "Linux unicorn natives resolve" "$tmp/fix.log" || { echo "FAIL: repaired set not verified" >&2; cat "$tmp/fix.log" >&2; exit 1; }

# 2. A broken unicorn native under any other name still fails the build.
unknown="$tmp/unknown"
mkdir -p "$unknown"
fetch com/github/zhkl0228/unicorn/1.0.15/unicorn-1.0.15.jar "$tmp"
mv "$tmp/unicorn-1.0.15.jar" "$unknown/unicorn-rebuilt.jar"
if "$fix" "$unknown" >"$tmp/guard.log" 2>&1; then
  echo "FAIL: broken Linux natives were accepted" >&2
  exit 1
fi
grep -q "natives/linux_64/libunicorn_java.so leaves TCG helpers unresolved: .*helper_div_i32" "$tmp/guard.log" ||
  { echo "FAIL: guard did not name the unresolved helper" >&2; cat "$tmp/guard.log" >&2; exit 1; }

echo "PASS: tvbox-engine-unidbg"
