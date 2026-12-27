#!/bin/bash
# bash kit-android.sh <kit.tar.gz>          the kit that build-gateway puts into the order of a demo of an Android app
# bash kit-android.sh --phone <file.tar.gz> iogrid-phone with its files, in one folder, for the machines of Android orders. It finds them
#                                           beside itself, also when a link on the PATH leads to it
# bash kit-android.sh --try <folder>        both, and a trial of them in such a machine (try/android/try.sh)
# bash kit-android.sh --stay <folder>       the kit, and a trial of a phone whose data is kept (try/stay/stay.sh)
#
# Runs on Linux for Intel with Go and a JDK. Google's kit comes from ANDROID_HOME, or it is fetched (android/kit.sh); nothing of it gets
# into the files.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
[ $# -gt 0 ] || { sed -n '2,6p' "$0" >&2; exit 2; }
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

build() { # <package> <to>
  (cd "$here" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags='-s -w' -o "$2" "$1")
}

# What the phone needs beside the program that starts it.
if [ -z "${ANDROID_HOME:-}" ]; then
  bash "$here/android/kit.sh" "$work/google"
  export ANDROID_HOME="$work/google"
fi
mkdir "$work/beside"
build ./cmd/inside "$work/beside/inside"
bash "$here/android/apk.sh" "$work/beside/phone.apk"
bash "$here/internal/h264/fetch.sh" arm64 "$work/beside"
chmod 0644 "$work/beside/phone.apk"

fill() { # <folder> <package> <name of the program>
  mkdir -p "$1/licenses"
  build "$2" "$1/$3"
  cp -p "$work/beside/"{inside,phone.apk,libopenh264.so.8} "$1/"
  install -m 0644 "$here/THIRD_PARTY.md" "$1/"
  install -m 0644 "$here"/licenses/* "$work/beside/openh264-copyright.txt" "$1/licenses/"
}

pack() { # <folder> <file> <what in the folder>...
  local from="$1" to="$2"
  shift 2
  tar -C "$from" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner --mode=u=rwX,go=rX --format=ustar -cf - "$@" | gzip -9 -n > "$to"
}

demo() { # <folder>: what the machine of the demo gets as demo/
  fill "$1" . demo-device
  install -m 0755 "$here/run.sh" "$1/run.sh"
  bash "$here/android/look/look.sh" "$1/look"
}

case "$1" in
  --phone)
    [ $# = 2 ] || exit 2
    fill "$work/iogrid-phone" ./cmd/iogrid-phone iogrid-phone
    pack "$work" "$2" iogrid-phone
    ;;
  --try)
    [ $# = 2 ] || exit 2
    to="$(mkdir -p "$2" && cd "$2" && pwd)"
    demo "$to/demo"
    fill "$to/phone" ./cmd/iogrid-phone iogrid-phone
    ln -f "$to/demo/"{inside,phone.apk,libopenh264.so.8} "$to/phone/" # once is enough to carry
    build ./try/android "$to/try"
    SOURCES="$here/try/android/probe" bash "$here/android/apk.sh" "$to/probe.apk"
    install -m 0755 "$here/try/android/try.sh" "$to/try.sh"
    ;;
  --stay)
    [ $# = 2 ] || exit 2
    to="$(mkdir -p "$2" && cd "$2" && pwd)"
    demo "$to/demo"
    build ./try/stay "$to/stay"
    (cd "$here/../cmd/iogrid" && GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags='-s -w' -o "$to/iogrid" .)
    export SOURCES="$here/try/stay/keeper" KEY="$work/key-of-the-trial"
    UNSIGNED="$to/keeper-unsigned.apk" bash "$here/android/apk.sh" "$to/keeper.apk"
    VERSION=2 bash "$here/android/apk.sh" "$to/keeper-2.apk"
    SOURCES="$here/try/android/probe" bash "$here/android/apk.sh" "$to/second.apk"
    bash "$here/android/look/look.sh" "$to/demo/look-of-the-next-kit" # each kit has files with other names and another key
    install -m 0755 "$here/try/stay/stay.sh" "$to/stay.sh"
    ;;
  -*) sed -n '2,6p' "$0" >&2; exit 2 ;;
  *)
    demo "$work/demo"
    pack "$work/demo" "$1" run.sh demo-device inside phone.apk look libopenh264.so.8 THIRD_PARTY.md licenses
    ;;
esac
