#!/usr/bin/env bash
# Publishes the files of one version on GitHub. The job "publish" of
# .github/workflows/installer-ci.yml runs it; it needs gh with GH_TOKEN and
# GITHUB_REPOSITORY.
#
#   publish.sh <version> <folder with the files>
#
# They go into the release provider-v<version>, and into provider-latest, whose
# files always carry the same names: releases.iogrid.org/latest/ leads there.
set -euo pipefail

version=$1
folder=$2
tag=provider-v$version
latest=provider-latest
repo=$GITHUB_REPOSITORY

for file in "$folder"/*; do
    case "$file" in
        *.sha256 | */SHA256SUMS) ;;
        *) [ -s "$file.sha256" ] || { echo "$file has no checksum" >&2; exit 1; } ;;
    esac
done

# Neither release may become the "latest" one of GitHub: installer/install-cli.sh
# takes the command-line tool from there.
if gh release view "$tag" --repo "$repo" >/dev/null 2>&1; then
    # The signing service signs ONE list for a version and refuses any other one for ever, so another
    # list here would take the signature from that version, and no computer would take it by itself.
    # A job that runs again with the same programs has the same list. The VPN alone has one of its own.
    for list in iogridd.json iogrid-vpn.json; do
        [ -f "$folder/$list" ] || continue
        was=$(mktemp -d)
        names=$(gh release view "$tag" --repo "$repo" --json assets --jq ".assets[].name")
        if grep -qx "$list" <<<"$names"; then
            gh release download "$tag" --repo "$repo" --dir "$was" --pattern "$list"
            cmp "$folder/$list" "$was/$list" ||
                { echo "$tag has another list of programs already, which may be signed: publish a new version" >&2; exit 1; }
        fi
        rm -r "$was"
    done
    gh release upload "$tag" "$folder"/* --repo "$repo" --clobber
else
    gh release create "$tag" "$folder"/* --repo "$repo" --verify-tag --latest=false \
        --title "iogrid provider $version" \
        --notes "The provider program. Install or update it with the command on https://iogrid.org/onboard."
fi

case "$version" in
    *-*)
        echo "$version is a trial version: $latest stays as it is."
        exit 0 ;;
esac
if title=$(gh release view "$latest" --repo "$repo" --json name --jq .name 2>/dev/null); then
    there=${title##* }
    newest=$(printf '%s\n%s\n' "$there" "$version" | grep '^[0-9]' | sort -V | tail -n 1)
    if [ "$newest" != "$version" ]; then
        echo "$latest holds the newer version $there: left as it is."
        exit 0
    fi
else
    gh release create "$latest" --repo "$repo" --target "$GITHUB_SHA" --latest=false \
        --title "iogrid provider, newest version: none" \
        --notes "Always the files of the newest provider-v<version> release."
fi

# GitHub cannot replace a file: it deletes the old one and then takes the upload,
# and in between the download is gone. So everything is uploaded under other
# names first, and then each file changes its name, which takes a moment. An
# installer that hits that moment tries again.
next=$(mktemp -d)
trap 'rm -rf "$next"' EXIT
for file in "$folder"/*; do
    cp "$file" "$next/next-$(basename "$file")"
done
gh release upload "$latest" "$next"/* --repo "$repo" --clobber

release=$(gh api "repos/$repo/releases/tags/$latest" --jq .id)
gh api --paginate "repos/$repo/releases/$release/assets?per_page=100" \
    --jq '.[] | "\(.id) \(.name)"' >"$next/.assets"
asset() { awk -v name="$1" '$2 == name { print $1 }' "$next/.assets"; }

remove() { gh api --method DELETE "repos/$repo/releases/assets/$1" --silent; }
# The name must not stay free: when the change of the name fails again and again,
# the file is uploaded under its own name.
put_in_place() { # <file> <name> <old asset, or nothing> <new asset>
    for pause in 2 5 10 20 0; do
        [ -z "$3" ] || remove "$3" || true
        if gh api --method PATCH "repos/$repo/releases/assets/$4" -f name="$2" --silent; then return 0; fi
        sleep "$pause"
    done
    echo "next-$2 could not be renamed: uploading $2" >&2
    gh release upload "$latest" "$1" --repo "$repo" --clobber && { remove "$4" || true; }
}

for file in "$folder"/*; do
    name=$(basename "$file")
    new=$(asset "next-$name")
    [ -n "$new" ] || { echo "next-$name was not uploaded" >&2; exit 1; }
    trap '' INT TERM # a job that is cancelled ends between two files
    put_in_place "$file" "$name" "$(asset "$name")" "$new"
    trap - INT TERM
done

# Up to 0.1.6 there was one package for each kind of Mac. Nobody makes them any more, and
# they would stay here with an old program.
for old in iogrid-darwin-arm64.pkg iogrid-darwin-amd64.pkg; do
    for name in "$old" "$old.sha256"; do
        id=$(asset "$name")
        [ -z "$id" ] || remove "$id"
    done
done

# What people get now must be these files.
gh release download "$latest" --repo "$repo" --dir "$next/check"
for file in "$folder"/*; do
    cmp "$file" "$next/check/$(basename "$file")"
done
gh release edit "$latest" --repo "$repo" --title "iogrid provider, newest version: $version"
echo "$tag and $latest hold version $version"
