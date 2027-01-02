#!/usr/bin/env bash
# publish.sh <version> <code> [folder]: puts the package, its checksum and its list where our page and the apps read them. Without a
# folder it only says whether this version may go out. It needs gh with GH_TOKEN, GITHUB_REPOSITORY and GITHUB_REF_NAME, the tag.
#
# They go into the release of the tag, and into provider-latest, where https://releases.iogrid.org/latest/ leads to.
set -euo pipefail
shopt -s inherit_errexit
version=$1 code=$2 folder=${3:-}
tag=$GITHUB_REF_NAME latest=provider-latest repo=$GITHUB_REPOSITORY page=https://releases.iogrid.org/latest
package=iogrid-vpn.apk list=iogrid-vpn-android.json
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
stop() { echo "publish.sh: $*" >&2; exit 1; }
fetch() { mkdir -p "$work/$1"; gh release download "$1" --repo "$repo" --dir "$work/$1" --pattern "$2"; }

# What GitHub has for this tag: is it a draft, its number, by whom.
all=$(gh api --paginate "repos/$repo/releases?per_page=100" --jq ".[] | select(.tag_name == \"$tag\") | \"\(.draft) \(.id) \(.author.login)\"")
made=$(sed -n 's/^false //p' <<<"$all") drafts=$(sed -n 's/^true //p' <<<"$all")
there=0
names=$(gh release view "$latest" --repo "$repo" --json assets --jq '.assets[].name')
if grep -qx "$list" <<<"$names"; then
  fetch "$latest" "$list"
  there=$(sed -n 's/^{"code":\([0-9]*\),.*/\1/p' "$work/$latest/$list")
  [ -n "$there" ] || stop "the list of today cannot be read"
fi
# Android never goes back, and two packages with one number are the same one to it.
[ "$code" -gt "$there" ] || { [ "$code" = "$there" ] && [ -n "$made" ]; } || stop "people have version code $there, and this is $code: count versionCode up (RELEASE.md)"
[ -n "$folder" ] || { echo "version $version ($code) may go out after $there"; exit 0; }

# A version has one package for ever. The same one may come again, when a job is started a second time.
if [ -n "$made" ]; then
  fetch "$tag" "$package"
  cmp "$folder/$package" "$work/$tag/$package" || stop "$tag has another package already: start the failed jobs alone again, or publish a new version"
else
  # gh makes a draft, loads the files up, and publishes it. A job that was ended in between has left its draft, which nobody saw and
  # no list names: this version has a higher number than the list of today.
  while read -r draft who; do
    [ -n "$draft" ] || continue
    [ "$who" = "github-actions[bot]" ] || stop "$who has made a draft for $tag, and this job does not delete it"
    gh api --method DELETE "repos/$repo/releases/$draft" --silent
  done <<<"$drafts"
  # Not the "latest" one of GitHub: installer/install-cli.sh takes the command-line tool from there.
  gh release create "$tag" "$folder"/* --repo "$repo" --verify-tag --latest=false --title "ioGrid VPN for Android $version" \
    --notes "The VPN for Android 10 and later, without a store. Newer versions offer themselves in the app."
fi

release=$(gh api "repos/$repo/releases/tags/$latest" --jq .id)
asset() { gh api --paginate "repos/$repo/releases/$release/assets?per_page=100" --jq ".[] | select(.name == \"$1\") | .id"; }
# GitHub cannot put a file in the place of another one. So the new one arrives under another name, and then only the name changes.
replace() {
  local new old pause
  cp "$folder/$1" "$work/next-$1"
  gh release upload "$latest" "$work/next-$1" --repo "$repo" --clobber
  new=$(asset "next-$1")
  [ -n "$new" ] || stop "GitHub does not show next-$1 yet: start this job again"
  trap '' INT TERM # a job that is cancelled ends between two files
  for pause in 2 5 10 20 0; do
    old=$(asset "$1") || old=
    [ "$old" != "$new" ] || break
    [ -z "$old" ] || gh api --method DELETE "repos/$repo/releases/assets/$old" --silent || true
    if gh api --method PATCH "repos/$repo/releases/assets/$new" -f name="$1" --silent; then break; fi
    sleep "$pause"
    # The name must not stay free.
    [ "$pause" != 0 ] || gh release upload "$latest" "$folder/$1" --repo "$repo" --clobber
  done
  trap - INT TERM
}
arrives() {
  local pause
  for pause in 2 5 10 20 40 60 0; do
    if curl -fsSL --max-time 300 -o "$work/got" "$page/$1" && cmp -s "$folder/$1" "$work/got"; then return; fi
    sleep "$pause"
  done
  stop "$page/$1 is not the file of this version"
}
# The list comes last. An app that reads of a newer version and then gets the old package does not look again before the next day.
replace "$package"
replace "$package.sha256"
arrives "$package"
arrives "$package.sha256"
replace "$list"
arrives "$list"
echo "$tag and $page/$package are version $version ($code)"
