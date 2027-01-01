#!/usr/bin/env bash
# The menu bar app on a Mac: it builds for both kinds of Mac, and its VPN switch follows the service, which is the
# stand-in here (installer/macos/vpn/stand-in.swift). Pictures of the panel go to build/pictures.
set -euo pipefail
cd "$(dirname "$0")/../.."
app=installer/macos/statusbar
mkdir -p build/pictures
swiftc -O installer/macos/vpn/stand-in.swift -o build/stand-in
for arch in arm64 x86_64; do swift build --package-path "$app" -c release --arch "$arch"; done
STAND_IN=$PWD/build/stand-in PICTURES=$PWD/build/pictures swift test --package-path "$app"
ls -l build/pictures
echo "== the menu is well"
