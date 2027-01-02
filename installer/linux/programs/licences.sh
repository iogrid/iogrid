#!/usr/bin/env bash
# What others have written and gVisor and containerd have inside: each Go module with its licence, and Go itself.
#
#   licences.sh <folder> <version>     both from "install.sh place-files"
#
# Needs Go, jq and the network. containerd says which modules it has. gVisor does not, so all that its source names are here.
set -euo pipefail

folder=$1
gvisor=${2%%+*}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

go version -m "$folder/containerd" "$folder/ctr" >"$work/inside"
if grep -q '=>' "$work/inside"; then echo "containerd has a module in place of another one: say here whose it is" >&2; exit 1; fi
awk '$1 == "dep" { print $2 "@" $3 }' "$work/inside" >"$work/modules"
curl -sSfL --retry 3 -o "$work/go.mod" "https://raw.githubusercontent.com/google/gvisor/release-$gvisor/go.mod"
go mod edit -json "$work/go.mod" | jq -r '.Require[] | .Path + "@" + .Version' >>"$work/modules"
LC_ALL=C sort -uo "$work/modules" "$work/modules"
[ "$(wc -l <"$work/modules")" -ge 100 ] || { echo "that cannot be all of them" >&2; exit 1; }

# In a folder without a go.mod: these are not modules of ours.
cd "$work"
xargs env GOWORK=off GOFLAGS=-mod=mod go mod download -json <modules >down
jq -r '[.Path + " " + .Version, .Dir] | @tsv' down >folders
printf 'Go %s\t%s\n' "$(go env GOVERSION)" "$(go env GOROOT)" >>folders

# A text that many have stands here once, below the names of all of them.
mkdir texts
while IFS=$'\t' read -r name dir; do
    depth=()
    [ "$dir" != "$(go env GOROOT)" ] || depth=(-maxdepth 1)
    find "$dir" "${depth[@]}" -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) \
        ! -name '*.go' ! -path '*/testdata/*' | LC_ALL=C sort >found
    [ -s found ] || { echo "no licence: $name" >&2; exit 1; }
    while read -r file; do
        sum=$(tr -d '[:space:]' <"$file" | sha256sum | cut -c1-64)
        [ -e "texts/$sum" ] || cp "$file" "texts/$sum"
        echo "$name: ${file#"$dir"/}" >>"texts/$sum.names"
    done <found
done <folders

echo "What others have written and gVisor and containerd $2 have inside, and its licences."
echo "The name of a module is the address of its source, and the version says which one it is."
for names in texts/*.names; do
    printf '\n%s\n' "================================================================================"
    cat "$names"
    printf '%s\n\n' "--------------------------------------------------------------------------------"
    cat "${names%.names}"
done
