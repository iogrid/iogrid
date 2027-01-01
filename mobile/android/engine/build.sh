#!/usr/bin/env bash
# build.sh <folder for the libraries> <folder to work in> <folder of the NDK> [arm64-v8a x86_64]: makes libiogrid.so. Gradle calls it.
set -euo pipefail
out=$1 work=$2 ndk=$3
shift 3
[ $# -gt 0 ] || set -- arm64-v8a x86_64
cd "$(dirname "$0")"
mkdir -p "$work"

# A library of an earlier build for more processors would still go into the package.
rm -rf "$out"/arm64-v8a "$out"/x86_64

# Go's clock stands still while a phone sleeps. Then WireGuard takes a key for young that the other end has thrown away
# hours ago, and says nothing for 15 seconds after waking up. So this copy of Go looks at the clock that goes on, as the
# iPhone app and WireGuard's own app for Android do.
go="$work/go-$(go env GOVERSION)"
if [ ! -x "$go/bin/go" ]; then
  mkdir -p "$go.new"
  cp -RL "$(go env GOROOT)/." "$go.new/"
  chmod -R u+w "$go.new"
  sed -i 's/^#define CLOCK_MONOTONIC 1$/#define CLOCK_MONOTONIC 7/' "$go.new/src/runtime/sys_linux_arm64.s"
  sed -i 's|MOVL	\$1, DI // CLOCK_MONOTONIC|MOVL	$7, DI // CLOCK_BOOTTIME|' "$go.new/src/runtime/sys_linux_amd64.s"
  grep -q '^#define CLOCK_MONOTONIC 7$' "$go.new/src/runtime/sys_linux_arm64.s"
  grep -q 'CLOCK_BOOTTIME' "$go.new/src/runtime/sys_linux_amd64.s"
  mv "$go.new" "$go"
fi

tools=$(echo "$ndk"/toolchains/llvm/prebuilt/*/bin)
for abi in "$@"; do
  case $abi in
    arm64-v8a) arch=arm64 clang=aarch64-linux-android29-clang ;;
    x86_64) arch=amd64 clang=x86_64-linux-android29-clang ;;
    *) echo "build.sh: no such processor: $abi" >&2; exit 2 ;;
  esac
  mkdir -p "$out/$abi"
  # 16384: new phones have memory in pages of that size, and refuse a library for smaller ones.
  env GOROOT="$go" GOTOOLCHAIN=local GOFLAGS=-mod=readonly GOOS=android GOARCH=$arch CGO_ENABLED=1 CC="$tools/$clang" "$go/bin/go" build \
    -trimpath -buildvcs=false -buildmode=c-shared -ldflags='-s -w -buildid= -extldflags=-Wl,-z,max-page-size=16384,-soname,libiogrid.so' \
    -o "$work/$abi/libiogrid.so" .
  cp "$work/$abi/libiogrid.so" "$out/$abi/"
done
