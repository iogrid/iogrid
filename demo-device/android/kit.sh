#!/bin/bash
# bash kit.sh <folder>: puts the two parts of Google's Android kit there that apk.sh needs. Then: ANDROID_HOME=<folder> bash apk.sh ...
#
# Only for the making of our own app, on Linux for Intel, under Google's licence for that kit
# (https://developer.android.com/studio/terms). It may not be handed on, so the folder never goes into an image or a kit of ours.
# Google publishes no SHA-256. These are of the files that have the size and the SHA-1 of Google's list (25 December 2026).
set -euo pipefail
[ $# = 1 ] || { sed -n '2p' "$0" >&2; exit 2; }
to=$(mkdir -p "$1" && cd "$1" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
part() { # <file> <checksum> <its folder in the file> <where it belongs>
  curl --fail --silent --show-error --location --proto '=https' --retry 5 --retry-all-errors --max-time 300 \
    -o "$work/$1" "https://dl.google.com/android/repository/$1"
  echo "$2  $work/$1" | sha256sum --check --quiet
  mkdir -p "$work/open" "$(dirname "$to/$4")"
  (cd "$work/open" && jar --extract --file "$work/$1") # a JDK has to be there anyway
  mv "$work/open/$3" "$to/$4"
}
part platform-36_r02.zip 37607369a28c5b640b3a7998868d45898ebcb777565a0e85f9acf36f29631d2e android-36 platforms/android-36
part build-tools_r36_linux.zip 5d9ac77fb6ff43d9da518a337b4fcf8f9097113df531d99ccefe80ef7ce8250b android-16 build-tools/36.0.0
chmod +x "$to"/build-tools/36.0.0/{aapt2,d8,zipalign,apksigner} # jar does not keep this
