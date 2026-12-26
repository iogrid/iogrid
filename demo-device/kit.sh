#!/bin/bash
# bash kit.sh <kit.tar.gz>     the kit that build-gateway puts into the order of a demo
# bash kit.sh --try <folder>   an order that tries the same kit on a Mac, without a relay (try/try.sh)
# bash kit.sh --stay <folder>  the same kit, and a trial of a phone whose data is kept (try/stay/stay-iphone.sh)
#
# Runs on Linux with Go. The same source gives the same bytes, for the same version of Go.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
[ $# -gt 0 ] || { sed -n '2,4p' "$0" >&2; exit 2; }

build() { # <package> <to>
  (cd "$here" && CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ${inner:+-tags "$inner"} -trimpath -buildvcs=false -ldflags='-s -w' -o "$2" "$1")
}

# fill <folder>: what the machine of the demo gets as demo/
fill() {
  mkdir -p "$1"
  build . "$1/demo-device"
  install -m 0755 "$here/run.sh" "$1/run.sh"
  install -m 0644 "$here/screen/screen.swift" "$here/letters/letters.swift" "$here/sign/sign.m" "$here/THIRD_PARTY.md" "$1/"
  mkdir -p "$1/licenses"
  install -m 0644 "$here"/licenses/* "$1/licenses/"
}

if [ "$1" = --try ]; then
  to="$(mkdir -p "$2" && cd "$2" && pwd)"
  inner=demo_inner # the visitor of the direct way is on the same Mac
  fill "$to/demo"
  build ./try "$to/try"
  (cd "$here" && CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go test -c -trimpath -ldflags='-s -w' -o "$to/phone.test" .)
  mkdir -p "$to/probe"
  install -m 0644 "$here/try/probe/Probe.swift" "$here/try/probe/Info.plist" "$to/probe/"
  install -m 0755 "$here/try/try.sh" "$to/try.sh"
  exit 0
fi

if [ "$1" = --stay ]; then
  to="$(mkdir -p "$2" && cd "$2" && pwd)"
  fill "$to/demo"
  build ./try/stay "$to/stay"
  mkdir -p "$to/keeper"
  install -m 0644 "$here"/try/stay/keeper-ios/* "$to/keeper/"
  install -m 0755 "$here/try/stay/stay-iphone.sh" "$to/stay.sh"
  exit 0
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fill "$work"
tar -C "$work" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner --mode=u=rwX,go=rX --format=ustar -cf - run.sh demo-device screen.swift letters.swift sign.m THIRD_PARTY.md licenses |
  gzip -9 -n > "$1"
