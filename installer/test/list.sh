#!/usr/bin/env bash
# What installer/list.sh says of the files of a release. Usage: list.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
fail() { echo "FAILED: $*" >&2; exit 1; }

mkdir files none
for system in darwin-arm64 linux-amd64 linux-musl-arm64 windows-amd64.exe; do
    printf abc >"files/iogridd-$system"
    echo sum >"files/iogridd-$system.sha256"
done
echo another >files/iogrid-linux-amd64.deb

"$here/../list.sh" 0.1.20 files >list
sum=ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
printf '{"version": "0.1.20", "files": [%s, %s, %s]}\n' \
    "{\"system\": \"linux-amd64\", \"name\": \"iogridd-linux-amd64\", \"size\": 3, \"sha256\": \"$sum\"}" \
    "{\"system\": \"linux-musl-arm64\", \"name\": \"iogridd-linux-musl-arm64\", \"size\": 3, \"sha256\": \"$sum\"}" \
    "{\"system\": \"windows-amd64\", \"name\": \"iogridd-windows-amd64.exe\", \"size\": 3, \"sha256\": \"$sum\"}" >should
python3 -c 'import json, sys; print(json.dumps(json.load(open("list"))))' >is
diff should is || fail "the list says something else"

if "$here/../list.sh" 0.1.20 none >list 2>/dev/null; then fail "a list without a program"; fi
if "$here/../list.sh" '0.1.20"' files >list 2>/dev/null; then fail "it takes any version"; fi
printf abc >files/iogrid-vpn.pkg
"$here/../list.sh" 0.1.20 files/iogrid-vpn.pkg >list
python3 -c 'import json; print(json.dumps(json.load(open("list"))))' >is
echo "{\"version\": \"0.1.20\", \"files\": [{\"system\": \"vpn-darwin\", \"name\": \"iogrid-vpn.pkg\", \"size\": 3, \"sha256\": \"$sum\"}]}" |
    diff - is || fail "the list of the VPN says something else"
if "$here/../list.sh" 0.1.20 none/iogrid-vpn.pkg >list 2>/dev/null; then fail "a list of a package that is not there"; fi

: >files/iogridd-linux-arm64
if "$here/../list.sh" 0.1.20 files >list 2>/dev/null; then fail "it takes an empty file"; fi
echo "The list of a release is right."
