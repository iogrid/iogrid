#!/usr/bin/env bash
# The package for Macs with Apple's signature. .github/workflows/mac-release.yml runs it on a
# Mac, twice for each version. It needs gh with GH_TOKEN and GITHUB_REPOSITORY, and no key:
# the keys never leave the signing service, which gets files and gives signed files back.
# TEAM is the number of our account at Apple, from the variable APPLE_TEAM_ID of the
# repository. Whoever can change a file of a release may have an account there too, so
# nothing goes on that another one has signed.
# They wait in the release provider-v<version>:
#
#   Mac.tar.gz              installer-ci.yml: the two programs, unsigned
#   Mac-signed.tar.gz       the signing service made it of that
#   iogrid-unsigned.pkg     signed.sh package <version>: the package around the signed programs
#   iogrid-unsigned.pkg.order   and the sums of all that went into it
#   iogrid-signed.pkg       the signing service: signed, and accepted by Apple, with the ticket
#   iogrid.pkg              signed.sh publish <version>: the same file, for everybody
#
# Whatever is not signed as macOS wants it stops here, and nobody gets it.
set -euo pipefail

step=${1:-}
version=${2:-}
tag=provider-v$version
repo=$GITHUB_REPOSITORY
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
    echo "signed.sh: $*" >&2
    exit 1
}
get() { gh release download "$tag" --repo "$repo" --dir "$work" --pattern "$1"; }

# One program: whose it is, for both kinds of Mac, as notarization wants it.
check_program() { # <file> <identifier>
    local arch said its
    codesign --verify --strict --verbose=2 "$1"
    for arch in arm64 x86_64; do
        said=$(codesign -d --verbose=4 --arch "$arch" "$1" 2>&1)
        grep -qx "Identifier=$2" <<<"$said" || fail "$1 ($arch) is not $2: $said"
        grep -q '^CodeDirectory .*flags=0x[0-9a-f]*(.*runtime.*)' <<<"$said" || fail "$1 ($arch) has no hardened runtime: $said"
        grep -q '^Timestamp=' <<<"$said" || fail "$1 ($arch) has no time stamp of Apple: $said"
        grep -q '^Authority=Developer ID Application: ' <<<"$said" || fail "$1 ($arch) is signed with something else: $said"
        its=$(sed -n 's/^TeamIdentifier=//p' <<<"$said")
        [ "$its" = "$TEAM" ] || fail "$1 ($arch) is of the team '$its', and not of ours"
        [ -z "$(codesign -d --entitlements - --xml --arch "$arch" "$1" 2>/dev/null)" ] || fail "$1 ($arch) has entitlements"
    done
}

make_package() {
    get Mac.tar.gz
    get Mac-signed.tar.gz
    mkdir "$work/sent" "$work/mac"
    tar -xzf "$work/Mac.tar.gz" -C "$work/sent"
    tar -xzf "$work/Mac-signed.tar.gz" -C "$work/mac"
    python3 "$here/same.py" "$work/sent" "$work/mac" || fail "these are not the programs that were sent"
    check_program "$work/mac/iogridd" org.iogrid.daemon
    check_program "$work/mac/iogridd.app" org.iogrid.statusbar
    # Whoever releases the order for the package compares these with the programs in it.
    (cd "$work/mac" && shasum -a 256 iogridd iogridd.app/Contents/MacOS/iogridd-statusbar)
    "$work/mac/iogridd" version | grep -F "iogridd $version " || fail "the program is of another version"
    # Else no Mac that has this version ever gets the next one by itself.
    grep -aqF "$TEAM" <(strings -a "$work/sent/iogridd") || fail "the program was built without our number at Apple"
    mkdir -p "$here/dist"
    cp "$work/Mac-signed.tar.gz" "$here/dist/Mac.tar.gz"
    make -C "$here" package VERSION="$version"
    cp "$here/dist/iogrid.pkg" "$work/iogrid-unsigned.pkg"
    cp "$here/dist/iogrid.pkg.order" "$work/iogrid-unsigned.pkg.order"
    gh release upload "$tag" "$work/iogrid-unsigned.pkg" "$work/iogrid-unsigned.pkg.order" --repo "$repo" --clobber
    echo "signed.sh: iogrid-unsigned.pkg is in $tag, for the signing service"
}

publish_package() {
    local pkg=$work/iogrid-signed.pkg said rc=0
    get iogrid-signed.pkg
    get iogrid-unsigned.pkg
    said=$(pkgutil --check-signature "$pkg") || fail "the package is not signed: $said"
    grep -q "^ *1\. Developer ID Installer: .* ($TEAM)\$" <<<"$said" || fail "the package is not signed by us: $said"
    xcrun stapler validate "$pkg"
    # What macOS asks itself before it opens a downloaded package.
    said=$(spctl --assess --type install -vv "$pkg" 2>&1) || fail "macOS would refuse it: $said"
    grep -q 'source=Notarized Developer ID' <<<"$said" || fail "Apple has not accepted it: $said"
    # It is the package that was sent, and nothing else. Not unpacked any further: owners and
    # rights are in these files too.
    mkdir "$work/signed" "$work/unsigned"
    xar -xf "$pkg" -C "$work/signed"
    xar -xf "$work/iogrid-unsigned.pkg" -C "$work/unsigned"
    [ -s "$work/unsigned/iogrid-component.pkg/Payload" ] || fail "the package that was sent is empty"
    python3 "$here/same_package.py" "$work/unsigned" "$work/signed" || fail "the signed package holds something else"

    sudo installer -pkg "$pkg" -target / || { tail -n 60 /var/log/install.log; exit 1; }
    /usr/local/iogrid/iogridd status || rc=$?
    [ "$rc" = 4 ] || fail "the installed program does not run: $rc" # 4: it runs and is not paired

    mkdir "$work/files"
    mv "$pkg" "$work/files/iogrid.pkg"
    (cd "$work/files" && shasum -a 256 iogrid.pkg >iogrid.pkg.sha256)
    "$here/../publish.sh" "$version" "$work/files"
}

[ -n "$version" ] || step=
[[ -z "$step" || "${TEAM:-}" =~ ^[A-Z0-9]{10}$ ]] || fail "the variable APPLE_TEAM_ID of the repository does not say whose the signature has to be"
case "$step" in
    package) make_package ;;
    publish) publish_package ;;
    *)
        echo "usage: signed.sh package|publish <version>" >&2
        exit 2
        ;;
esac
