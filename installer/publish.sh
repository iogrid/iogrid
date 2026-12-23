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

# Neither release may become the "latest" one of GitHub: installer/install-cli.sh
# takes the command-line tool from there.
if gh release view "$tag" --repo "$repo" >/dev/null 2>&1; then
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

for file in "$folder"/*; do
    name=$(basename "$file")
    old=$(asset "$name")
    new=$(asset "next-$name")
    [ -n "$new" ] || { echo "next-$name was not uploaded" >&2; exit 1; }
    [ -z "$old" ] || gh api --method DELETE "repos/$repo/releases/assets/$old"
    gh api --method PATCH "repos/$repo/releases/assets/$new" -f name="$name" --silent
done
gh release edit "$latest" --repo "$repo" --title "iogrid provider, newest version: $version"
echo "$tag and $latest hold version $version"
