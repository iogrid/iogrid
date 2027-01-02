#!/usr/bin/env bash
# Fills a folder with what on-windows.ps1, switch-on-windows.ps1 and msi-on-windows.ps1 need beside them. Needs Go, curl and
# unzip, and no Windows. There: powershell -File <that folder>\test\on-windows.ps1, as an administrator.
#
#   for-windows.sh <output folder>
set -euo pipefail

mkdir -p "$1"
out=$(cd "$1" && pwd)
cd "$(dirname "$0")/../.."
installer/windows/vpn/programs.sh 0.0.1 "$out/old"
installer/windows/vpn/programs.sh 0.0.2 "$out/new"
cp "$out"/old/{iogrid-vpn.exe,iogrid-vpn-app.exe,wintun.dll} "$out"
mkdir -p "$out/installer" "$out/vpn/app/panel"
cp -R vpn/test "$out"
cp -R installer/windows installer/test installer/install-vpn.ps1 installer/install.ps1 "$out/installer"
cp vpn/app/panel/icon.png "$out/vpn/app/panel"

cd vpn
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOWORK=off
go build -trimpath -o "$out/standin.exe" ./test/standin
for folder in computer account secret app; do
    go test -c -o "$out/$folder.test.exe" "./$folder"
done
