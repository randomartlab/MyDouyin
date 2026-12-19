#!/usr/bin/env bash
# Make an engine lib-unidbg/ directory loadable on Linux (#954).
#
# unidbg 0.9.9 depends on com.github.zhkl0228:unicorn 1.0.15, whose Maven
# Central natives/linux_64 and natives/linux_arm64 libunicorn_java.so were
# linked without QEMU's TCG runtime. The JVM refuses to load them
# ("undefined symbol: helper_div_i32"), so every guard-shell site fails to
# decrypt on Linux and in the Docker companion, while macOS works.
#
# When that unicorn 1.0.15 jar is present, replace the unidbg 0.9.9 set with
# unidbg 0.9.8 + unicorn 1.0.14 (its own published dependency set, plus the
# commons-logging 0.9.8 still uses), each pinned by sha256. Then fail if any
# Linux unicorn native in the directory still leaves TCG helpers unresolved.
#
# Usage: scripts/tvbox-engine-unidbg.sh LIB_UNIDBG_DIR
set -euo pipefail

dir=${1:?usage: $0 LIB_UNIDBG_DIR}
maven=${MAVEN_REPO:-https://repo1.maven.org/maven2}

if [[ -f $dir/unicorn-1.0.15.jar ]]; then
  echo "==> Replacing unidbg 0.9.9 + unicorn 1.0.15 (broken Linux natives) with unidbg 0.9.8 + unicorn 1.0.14"
  rm -f "$dir/unicorn-1.0.15.jar" "$dir/unidbg-api-0.9.9.jar" "$dir/unidbg-android-0.9.9.jar"
  while read -r path sum; do
    jar=$dir/${path##*/}
    curl -fsSL --retry 3 -o "$jar" "$maven/$path"
    echo "$sum  $jar" | shasum -a 256 -c - >/dev/null || { echo "sha256 mismatch: $maven/$path" >&2; exit 1; }
  done <<'EOF'
com/github/zhkl0228/unicorn/1.0.14/unicorn-1.0.14.jar a18596ac7a21e07b0dddaee8d7be4d70619383ecfdb217038539a679731e7fa2
com/github/zhkl0228/unidbg-api/0.9.8/unidbg-api-0.9.8.jar 972623b78dc13f8e1ab732998f89a3bdbf55e244de47df1034f11d75cfa7dbde
com/github/zhkl0228/unidbg-android/0.9.8/unidbg-android-0.9.8.jar e2f71ffc5fdec4d4aaed71e7a9a2b06a9a3c7cc86316c573d1ea5bb5da8ab1fd
commons-logging/commons-logging/1.2/commons-logging-1.2.jar daddea1ea0be0f56978ab3006b8ac92834afeefbd9b7e4e6316fca57df0fa636
EOF
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/mydouyin-unidbg-natives.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
broken=0
for jar in "$dir"/*.jar; do
  out=$tmp/${jar##*/}
  unzip -qo "$jar" 'natives/linux_*/libunicorn_java.so' -d "$out" 2>/dev/null || continue
  for so in "$out"/natives/linux_*/libunicorn_java.so; do
    missing=$(nm -D -u "$so" | awk '$2 ~ /^helper_/ {print $2}')
    if [[ -n $missing ]]; then
      echo "${jar##*/} ${so#"$out/"} leaves TCG helpers unresolved: $(echo $missing)" >&2
      broken=1
    fi
  done
done
[[ $broken -eq 0 ]] || { echo "lib-unidbg would fail to load on Linux (see #954)" >&2; exit 1; }
echo "lib-unidbg Linux unicorn natives resolve"
