#!/usr/bin/env bash
# Prints the list of the programs of one version: for each system the name, the size and the
# SHA-256 of its file. Our signature over it lets a computer take this version by itself
# (docs/adr/0029; daemon/crates/update/src/signed.rs reads it).
#
#   list.sh <version> <folder with the programs> >iogridd.json
#
# The programs for a Mac are not in it: there Apple's signature says whose they are. The VPN alone
# has a list of its own, because its package is made days later and elsewhere (docs/adr/0035;
# vpn/computer/release.go reads it):
#
#   list.sh <version> <iogrid-vpn.pkg> >iogrid-vpn.json
set -euo pipefail

version=$1
folder=$2

files=
add() { # <system> <file>
    local sum size
    # Nothing here has to be escaped in JSON.
    [[ "$version $1" =~ ^[0-9a-z.+-]+\ [0-9a-z-]+$ && -s "$2" ]] || { echo "not a program of a version: $version, $2" >&2; exit 1; }
    # Both are on a Mac too, which makes the second list.
    sum=$(shasum -a 256 <"$2")
    size=$(($(wc -c <"$2")))
    files+=${files:+,}$'\n'"  {\"system\":\"$1\",\"name\":\"${2##*/}\",\"size\":$size,\"sha256\":\"${sum%% *}\"}"
}

if [ "${folder##*/}" = iogrid-vpn.pkg ]; then
    add vpn-darwin "$folder"
else
    for file in "$folder"/iogridd-*; do
        system=${file##*/iogridd-}
        case "$system" in
            *.sha256 | darwin-*) continue ;;
        esac
        add "${system%.exe}" "$file"
    done
fi
[ -n "$files" ] || { echo "no program is in $folder" >&2; exit 1; }
printf '{"version":"%s","files":[%s\n]}\n' "$version" "$files"
