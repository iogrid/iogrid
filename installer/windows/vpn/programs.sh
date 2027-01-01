#!/usr/bin/env bash
# What is in the package of the VPN for Windows (x64): our two programs, the library of the driver as its makers have signed
# it, and the licences. Needs Go, curl and unzip.
#
#   programs.sh <version> <output folder>
set -euo pipefail

version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/../../../vpn"
export CGO_ENABLED=0 GOWORK=off
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/iogrid-vpn.exe" ./cmd/iogrid-vpn
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=$version" \
    -o "$out/iogrid-vpn-app.exe" ./cmd/iogrid-vpn-app
bash ../installer/windows/resources.sh "$version" "$out/iogrid-vpn.exe" "$out/iogrid-vpn-app.exe"

curl -fsSL --retry 5 -o "$out/wintun.zip" https://www.wintun.net/builds/wintun-0.14.1.zip
echo "07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51  $out/wintun.zip" | sha256sum -c --quiet -
unzip -qojd "$out" "$out/wintun.zip" wintun/bin/amd64/wintun.dll
rm "$out/wintun.zip"

# One file that Notepad opens.
for file in ../LICENSE THIRD_PARTY.md licenses/*; do
    printf '\n\n==== %s ====\n\n' "$(basename "$file")"
    cat "$file"
done >"$out/Licences.txt"
