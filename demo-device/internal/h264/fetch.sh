#!/bin/bash
# bash fetch.sh <amd64|arm64> <folder>: puts OpenH264 as Debian 13 builds it (libopenh264.so.8) and its licence into the folder.
#
# It is Debian's own package, known by its checksum, and nothing of it is changed. The library comes from here and not from the
# machine's packages, so that every machine has the one that was tested.
set -euo pipefail
[ $# = 2 ] || { sed -n '2p' "$0" >&2; exit 2; }
case $1 in
  amd64) sum=d1ced361cc6053f8b1eaf1cb3095085a1645491819131919d900ad1e1922643b ;;
  arm64) sum=dd40ffeeb006af3a610e015881340c704b8bb38627434a150b7d9e39e657dfbe ;;
  *) echo "fetch.sh: no library for $1" >&2; exit 2 ;;
esac
name=libopenh264-8_2.6.0+dfsg-2_$1.deb
to=$(mkdir -p "$2" && cd "$2" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 5 --retry-all-errors --max-time 120 -o "$work/$name" "https://deb.debian.org/debian/pool/main/o/openh264/$name"
echo "$sum  $work/$name" | sha256sum --check --quiet
cd "$work"
ar x "$name"
tar -xf data.tar.*
install -m 0644 "$(find usr/lib -name 'libopenh264.so.8' -exec readlink -f {} +)" "$to/libopenh264.so.8"
install -m 0644 usr/share/doc/libopenh264-8/copyright "$to/openh264-copyright.txt"
