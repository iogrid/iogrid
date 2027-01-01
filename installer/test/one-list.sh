#!/usr/bin/env bash
# A version has one list of its programs (iogridd.json) and one of the VPN alone (iogrid-vpn.json), and each is signed once.
# installer/publish.sh leaves it alone: the same list may come again, another one may not. With a stand-in for gh that
# keeps the files of a release in a folder.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin"
cat >"$work/bin/gh" <<\EOF
#!/usr/bin/env bash
# gh release view|download|upload|create <tag> ...
there=$(dirname "$0")/../there
case "$1 $2" in
"release view")
    [ -e "$there/.made" ] || exit 1
    case "$*" in *assets*) ls "$there" ;; esac ;;
"release create") touch "$there/.made" ;&
"release upload")
    shift 3
    for file; do [ ! -f "$file" ] || cp "$file" "$there/"; done ;;
"release download")
    while [ "$1" != --dir ]; do shift; done
    cp "$there/$4" "$2/" ;;
*) echo "not known: $*" >&2; exit 9 ;;
esac
EOF
chmod +x "$work/bin/gh"
# A trial version: publish.sh ends before it touches provider-latest.
publish() { PATH="$work/bin:$PATH" GITHUB_REPOSITORY=a/b bash "$here/publish.sh" 9.9.9-trial "$work/files" >"$work/said" 2>&1; }
put() { echo "$2" >"$work/files/$1" && (cd "$work/files" && sha256sum "$1" >"$1.sha256"); }
fail() { echo "FAIL: $list: $1" >&2; cat "$work/said" >&2; exit 1; }

for list in iogridd.json iogrid-vpn.json; do
    rm -rf "$work/there" "$work/files"
    mkdir "$work/there" "$work/files"
    put "$list" "the first list"
    put program "the program"
    publish || fail "a new version is not published"
    publish || fail "the same files again are refused"
    [ "$(cat "$work/there/$list")" = "the first list" ] || fail "the list is not there"

    put "$list" "another list"
    put program "another program"
    ! publish || fail "a second list for the same version is taken"
    grep -q "publish a new version" "$work/said" || fail "it does not say what to do"
    [ "$(cat "$work/there/$list")" = "the first list" ] || fail "the first list is gone"
    [ "$(cat "$work/there/program")" = "the program" ] || fail "programs of another list are there"

    # A release that was made without a list, as before 0.1.21, may get one.
    rm "$work/there/$list"
    publish || fail "a release without a list does not take one"
done
echo "one list for each version"
