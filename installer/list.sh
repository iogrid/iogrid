#!/usr/bin/env bash
# Prints the list of the programs of one version: for each system the name, the size and the
# SHA-256 of its file. Our signature over it lets a computer take this version by itself
# (docs/adr/0029; daemon/crates/update/src/signed.rs reads it).
#
#   list.sh <version> <folder with the programs> >iogridd.json
#
# The programs for a Mac are not in it: there Apple's signature says whose they are.
set -euo pipefail

version=$1
folder=$2

files=
for file in "$folder"/iogridd-* "$folder"/iogrid-vpn-linux-{amd64,arm64}; do
    [ -e "$file" ] || continue
    name=${file##*/}
    case "$name" in
        *.sha256 | iogridd-darwin-*) continue ;;
    esac
    system=${name#iogridd-}
    system=${system#iogrid-} # the VPN for a container (docs/adr/0035) is vpn-linux-amd64
    system=${system%.exe}
    # Nothing here has to be escaped in JSON.
    [[ "$version $system" =~ ^[0-9a-z.+-]+\ [0-9a-z-]+$ && -s "$file" ]] || { echo "not a program of a version: $version, $file" >&2; exit 1; }
    sum=$(sha256sum <"$file")
    files+=${files:+,}$'\n'"  {\"system\":\"$system\",\"name\":\"$name\",\"size\":$(stat -c %s "$file"),\"sha256\":\"${sum%% *}\"}"
done
[ -n "$files" ] || { echo "no program is in $folder" >&2; exit 1; }
printf '{"version":"%s","files":[%s\n]}\n' "$version" "$files"
