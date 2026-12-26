#!/usr/bin/env bash
# oldest.sh <program>...: does each program start on the oldest macOS that the package takes, on
# both kinds of Mac? The Mac that built it is newer. A program that says it needs that one, or
# that needs a library which is no part of macOS, would start here and nowhere else.
set -euo pipefail

fail() {
    echo "oldest.sh: $*" >&2
    exit 1
}

oldest=$(sed -n 's/.*<os-version min="\([0-9.]*\)".*/\1/p' "$(dirname "$0")/distribution.xml")
[ -n "$oldest" ] || fail "distribution.xml does not name the oldest macOS"
for program in "$@"; do
    for arch in arm64 x86_64; do
        # A program for a very old macOS says it in another way, and tools have a "version", too.
        needs=$(vtool -arch "$arch" -show-build "$program" |
            awk '$1 == "cmd" { old = $2 == "LC_VERSION_MIN_MACOSX" } $1 == "minos" || old && $1 == "version" { print $2 }')
        [[ "$needs" =~ ^[0-9]+(\.[0-9]+)+$ ]] || fail "$program ($arch) does not say which macOS it needs: '$needs'"
        [ "$(printf '%s\n' "$needs" "$oldest" | sort -V | tail -n 1)" = "$oldest" ] ||
            fail "$program ($arch) needs macOS $needs, and the package takes $oldest"
        libraries=$(otool -arch "$arch" -L "$program" | awk '$2 == "(compatibility" { print $1 }')
        [ -n "$libraries" ] || fail "otool shows no library of $program ($arch)"
        if grep -v '^/usr/lib/\|^/System/Library/' <<<"$libraries"; then fail "$program ($arch) needs what is no part of macOS"; fi
        echo "$program ($arch): macOS $needs or newer"
    done
done
