#!/usr/bin/env bash
# The package for Macs with Apple's signature. .github/workflows/mac-release.yml runs it,
# twice for each version. The keys that sign never leave the signing service, which gets
# files and gives signed files back. The one key here is for App Store Connect. It has wide
# rights in our account at Apple and is lent to the step "notarize" alone. A key with fewer
# rights is better: that step needs no more than the role Developer.
# TEAM is the number of our account at Apple, from the variable APPLE_TEAM_ID of the
# repository. Whoever can change a file of a release may have an account there too, so
# nothing goes on that another one has signed.
# They wait in the release provider-v<version>:
#
#   Mac.tar.gz              installer-ci.yml: the two programs, unsigned
#   Mac-signed.tar.gz       the signing service made it of that
#   programs.json           and what it says of that order
#   iogrid-unsigned.pkg     the package around the signed programs
#   iogrid-unsigned.pkg.order   and the sums of all that went into it
#   iogrid-signed.pkg       the signing service made it of that
#   iogrid-signed.json      and what it says of that order, with its seal, iogrid-signed.json.p7s
#   iogrid.pkg              the same with Apple's ticket behind it, for everybody
#
# PACKAGE says which package it is: "iogrid", also without it, or "iogrid-vpn", the small one of vpn/ with the VPN
# alone. That one goes the same way with names of its own, and takes its app out of Mac-signed.tar.gz:
#
#   VPN.tar.gz              installer-ci.yml: the program of the VPN, unsigned, and VPN.tar.gz.order
#   VPN-signed.tar.gz       the signing service made it of that
#   vpn.json                and what it says of that order
#   iogrid-vpn-unsigned.pkg, iogrid-vpn-signed.pkg and the files beside them, iogrid-vpn.pkg    as above
#   iogrid-vpn.json         the size and the sum of iogrid-vpn.pkg. The signing service puts iogrid-vpn.json.sig beside it, and
#                           from then on Macs with the VPN alone take this version by themselves (docs/adr/0035)
#
# This script runs as it is on main. SOURCE is another folder, with the source of the release:
# "order" takes it from there, and "check" compares with it. A tag can be put on any commit and moved,
# so both refuse one that is not on main, before they touch anything in there.
#
# The package around the programs takes three calls, because the Mac that makes it may not write into the release:
#
#   signed.sh order <version>      puts all that the Mac needs into the folder OUT: the programs, the
#                                  source of the release, and this script. Needs gh
#   signed.sh package <version>    in that folder, on the Mac: are these the programs that were sent,
#                                  and signed by us? Then it makes the package. Needs no gh
#   signed.sh add <version>        puts what came back to OUT into the release. Needs gh
#
# The last file takes three calls, and that of the VPN four. They hand it on in the folder OUT:
#
#   signed.sh check <version>      is it the package that was ordered? SHA256 is its sum in the
#                                  log of the signing service. Needs gh
#   signed.sh notarize <version>   Apple looks at it, and its ticket goes behind it. Needs
#                                  APP_STORE_CONNECT_KEY_ID, _ISSUER_ID and _PRIVATE_KEY, the
#                                  .p8 file as base64. Gives the sum of iogrid.pkg to the
#                                  workflow as sha256
#   signed.sh list <version>       iogrid-vpn alone: writes iogrid-vpn.json. SHA256 as for "publish"
#   signed.sh publish <version>    installs it here, and gives it to everybody. SHA256 is the
#                                  sum that "notarize" gave. Needs gh
#
# And one that needs no version of its own and changes nothing:
#
#   signed.sh look <version>       does Apple's look at packages answer us at all? Needs the same three
#                                  as "notarize"
#
# gh needs GH_TOKEN and GITHUB_REPOSITORY. Whatever is not signed as macOS wants it stops here,
# and nobody gets it.
set -euo pipefail

# Before anything else is started: no other program gets it with its settings.
secret=${APP_STORE_CONNECT_PRIVATE_KEY:-}
unset APP_STORE_CONNECT_PRIVATE_KEY

step=${1:-}
version=${2:-}
tag=provider-v$version
repo=${GITHUB_REPOSITORY:-}
here=$(cd "$(dirname "$0")" && pwd)
# The workflow removes this folder once more, for a job that is cut off: the key may be in it.
work=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/signed.XXXXXX")
trap 'rm -rf "$work"' EXIT

fail() {
    echo "signed.sh: $*" >&2
    exit 1
}
get() { gh release download "$tag" --repo "$repo" --dir "$work" --pattern "$1"; }

sum_of() { shasum -a 256 "$1" | cut -c1-64; }

release_is_on_main() {
    local commit
    commit=$(git -C "$SOURCE" rev-parse HEAD)
    git -C "$here" merge-base --is-ancestor "$commit" HEAD || fail "$tag is $commit, and that is not on main"
}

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

make_order() {
    local one
    release_is_on_main
    for one in "${programs[@]}"; do
        get "$one.tar.gz"
        get "$one-signed.tar.gz"
    done
    mkdir -p "$OUT/macos" "$OUT/release"
    mv "$work"/*.tar.gz "$OUT/"
    cp "$here/signed.sh" "$here/same.py" "$OUT/macos/"
    git -C "$SOURCE" rev-parse HEAD >"$OUT/commit"
    git -C "$SOURCE" archive HEAD installer | tar -xf - -C "$OUT/release"
}

knows_us() { LC_ALL=C grep -aqF "$TEAM" "$work/sent/$1" || fail "$1 was built without our number at Apple"; }

make_package() {
    local order=${here%/macos}
    local its=$order/release/installer/macos one
    mkdir "$work/sent" "$work/mac"
    for one in "${programs[@]}"; do
        tar -xzf "$order/$one.tar.gz" -C "$work/sent"
        tar -xzf "$order/$one-signed.tar.gz" -C "$work/mac"
    done
    python3 "$here/same.py" "$work/sent" "$work/mac" || fail "these are not the programs that were sent"
    check_program "$work/mac/iogridd" org.iogrid.daemon
    check_program "$work/mac/iogridd.app" org.iogrid.statusbar
    # Whoever releases the order for the package compares these with the programs in it.
    (cd "$work/mac" && shasum -a 256 iogridd iogridd.app/Contents/MacOS/iogridd-statusbar)
    "$work/mac/iogridd" version | grep -F "iogridd $version " || fail "the program is of another version"
    # Else no Mac that has this version ever gets the next one by itself. The whole file: strings looks only at the half
    # for the Mac that it runs on, and in the one for Intel the compiler has put the number into an instruction.
    knows_us iogridd
    mkdir -p "$its/dist"
    cp "$order/Mac-signed.tar.gz" "$its/dist/Mac.tar.gz"
    if [ "$package" = iogrid ]; then
        make -C "$its" package VERSION="$version" COMMIT="$(cat "$order/commit")"
    else
        check_program "$work/mac/io.iogrid.vpn" io.iogrid.vpn
        one=$("$work/mac/io.iogrid.vpn" version)
        [ "$one" = "$version" ] || fail "the program of the VPN is of another version: $one"
        knows_us io.iogrid.vpn
        its=$its/vpn
        mkdir -p "$its/dist"
        cp "$order/VPN-signed.tar.gz" "$its/dist/VPN.tar.gz"
        make -C "$its" package package-order VERSION="$version" COMMIT="$(cat "$order/commit")"
    fi
    cp "$its/dist/$package.pkg" "$order/$package-unsigned.pkg"
    cp "$its/dist/$package.pkg.order" "$order/$package-unsigned.pkg.order"
}

add_package() {
    gh release upload "$tag" "$OUT/$package-unsigned.pkg" "$OUT/$package-unsigned.pkg.order" --repo "$repo" --clobber
    echo "signed.sh: $package-unsigned.pkg is in $tag, for the signing service"
}

signed_by_us() { # <package>
    local said
    said=$(pkgutil --check-signature "$1") || fail "the package is not signed: $said"
    grep -q '^ *Status: signed by a developer certificate issued by Apple' <<<"$said" || fail "macOS does not trust the certificate: $said"
    grep -q "^ *1\. Developer ID Installer: .* ($TEAM)\$" <<<"$said" || fail "the package is not signed by us: $said"
}

# What macOS asks itself before it opens a downloaded package.
would_open() { # <package>
    local said
    xcrun stapler validate "$1" || fail "Apple's ticket is not behind it"
    said=$(spctl --assess --type install -vv "$1" 2>&1) || fail "macOS would refuse it: $said"
    grep -q 'source=Notarized Developer ID' <<<"$said" || fail "Apple has not accepted it: $said"
    signed_by_us "$1"
}

check_package() {
    local one pkg=$work/$package-signed.pkg
    release_is_on_main
    for one in "$package-signed.pkg" "$package-signed.json" "$package-signed.json.p7s" "$package-unsigned.pkg" "$told"; do
        get "$one"
    done
    # The app in the small package was signed for the other one.
    [ "$told" = programs.json ] || get programs.json
    signed_by_us "$pkg"
    python3 "$here/sealed.py" "$work" "$SOURCE" "${SHA256:-}" "$package" || fail "this is not the package that was ordered"
    # It holds what was sent, and nothing else. Not unpacked any further: owners and rights are in
    # these files too.
    mkdir "$work/signed" "$work/unsigned"
    xar -xf "$pkg" -C "$work/signed"
    xar -xf "$work/$package-unsigned.pkg" -C "$work/unsigned"
    [ -s "$work/unsigned/$package-component.pkg/Payload" ] || fail "the package that was sent is empty"
    python3 "$here/same_package.py" "$work/unsigned" "$work/signed" "$package" || fail "the signed package holds something else"
    mkdir -p "$OUT"
    mv "$pkg" "$OUT/$package-signed.pkg"
}

# Puts Apple's ticket behind a copy. Apple gives one out only for a package that it has accepted.
staple() {
    cp "$OUT/$package-signed.pkg" "$work/$package.pkg"
    xcrun stapler staple "$work/$package.pkg"
}

notary() { xcrun notarytool "$@" --key "$work/key.p8" --key-id "$APP_STORE_CONNECT_KEY_ID" --issuer "$APP_STORE_CONNECT_ISSUER_ID"; }

lay_key() {
    # A program that prints takes no argument here: printf belongs to the shell.
    (umask 077 && printf '%s' "$secret" | base64 --decode >"$work/key.p8" 2>/dev/null) || true
    secret=
    grep -q '^-----BEGIN PRIVATE KEY-----' "$work/key.p8" ||
        fail "the secret APP_STORE_CONNECT_PRIVATE_KEY is not the .p8 file as base64. Nothing was sent"
}

# An agreement that waits for the owner of the account, or a key without the right, shows here and not
# on the day of the first package.
look_at_apple() {
    local said
    lay_key
    said=$(notary history --output-format json) || fail "Apple does not answer us. Its words stand above"
    rm -f "$work/key.p8"
    echo "signed.sh: Apple answers us. Packages that it knows of us: $(jq '.history | length' <<<"$said")"
}

ask_apple() {
    local said id status
    lay_key
    said=$(notary submit "$OUT/$package-signed.pkg" --output-format json) || fail "Apple has not taken the package: $said"
    id=$(jq -r '.id // empty' <<<"$said")
    [[ "$id" =~ ^[0-9A-Fa-f-]{36}$ ]] || fail "Apple gives no number for it: $said"
    echo "signed.sh: Apple looks at the package, under the number $id"
    # This one only waits, and may lose the line. What counts is what Apple says then.
    notary wait "$id" --timeout 60m || true
    said=$(notary info "$id" --output-format json) || fail "Apple does not say how it stands: $said"
    status=$(jq -r '.status // empty' <<<"$said")
    case "$status" in
        Accepted) echo "signed.sh: Apple has accepted it" ;;
        "In Progress") fail "Apple is still looking. Start this step again later: once Apple has accepted the package, it is not sent again" ;;
        *)
            notary log "$id" "$OUT/notary-log.json" && cat "$OUT/notary-log.json"
            fail "Apple has not accepted it: ${status:-$said}"
            ;;
    esac
    rm -f "$work/key.p8"
}

notarize_package() {
    local pkg=$OUT/$package-signed.pkg new=$work/$package.pkg size pause sum
    rm -f "$OUT/$package.pkg" "$OUT/notary-log.json"
    signed_by_us "$pkg"
    # After a trial, or after a run that was cut off while Apple was looking, the ticket is there.
    echo "signed.sh: is there a ticket for it already? If not, this says an error, and that is right:"
    if staple; then
        echo "signed.sh: Apple has accepted this package before, so it is not sent again"
    else
        ask_apple
        # The ticket can come a little later than the word.
        for pause in 10 30 60 120 0; do
            if staple; then break; fi
            [ "$pause" != 0 ] || fail "Apple has accepted the package, and gives no ticket for it. Start this step again later"
            sleep "$pause"
        done
    fi
    # The ticket lies behind the package, and the package is still the one that was signed.
    size=$(($(wc -c <"$pkg")))
    [ "$(($(wc -c <"$new")))" -gt "$size" ] || fail "there is nothing behind the package"
    head -c "$size" "$new" | cmp - "$pkg" || fail "the package with the ticket is another one"
    would_open "$new"
    mv "$new" "$OUT/$package.pkg"
    sum=$(sum_of "$OUT/$package.pkg")
    echo "signed.sh: $package.pkg with the ticket has the SHA-256 $sum"
    echo "sha256=$sum" >>"${GITHUB_OUTPUT:-/dev/null}"
}

# One line to its service, as the menu sends it. It is off until somebody switches it on.
vpn_answers() {
    local pause said
    for pause in 1 2 5 10 0; do
        said=$(printf '{"do":"status"}\n' | nc -U -w 3 /var/run/iogrid-vpn.sock) || true
        if grep -q '"state" *: *"off"' <<<"$said"; then return 0; fi
        sleep "$pause"
    done
    return 1
}

has_the_ticket() { # <package>
    [ "$(sum_of "$1")" = "${SHA256:-}" ] || fail "this is not the package that Apple's ticket was put on: '${SHA256:-}'"
}

# Not earlier: the ticket belongs to the bytes that a Mac compares.
list_package() {
    [ "$package" = iogrid-vpn ] || fail "$package.pkg has no list"
    has_the_ticket "$OUT/$package.pkg"
    "$here/../list.sh" "$version" "$OUT/$package.pkg" >"$OUT/$package.json"
}

publish_package() {
    local pkg=$OUT/$package.pkg rc=0 one
    has_the_ticket "$pkg"
    would_open "$pkg"
    mkdir "$work/files"
    cp "$pkg" "$work/files/"
    if [ "$package" = iogrid-vpn ]; then
        "$here/../list.sh" "$version" "$pkg" | cmp - "$OUT/$package.json" || fail "this is not the list of this package"
        cp "$OUT/$package.json" "$work/files/"
    fi
    sudo installer -pkg "$pkg" -target / || { tail -n 60 /var/log/install.log; exit 1; }
    if [ "$package" = iogrid ]; then
        /usr/local/iogrid/iogridd status || rc=$?
        [ "$rc" = 4 ] || fail "the installed program does not run: $rc" # 4: it runs and is not paired
    else
        vpn_answers || fail "the installed VPN does not answer"
    fi

    (cd "$work/files" && for one in *; do shasum -a 256 "$one" >"$one.sha256"; done)
    "$here/../publish.sh" "$version" "$work/files"
}

[ -n "$version" ] || step=
[[ -z "$step" || "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || fail "'$version' is no version"
[[ -z "$step" || "${TEAM:-}" =~ ^[A-Z0-9]{10}$ ]] || fail "the variable APPLE_TEAM_ID of the repository does not say whose the signature has to be"
package=${PACKAGE:-iogrid}
case "$package" in
    iogrid) programs=(Mac) told=programs.json ;;
    iogrid-vpn) programs=(Mac VPN) told=vpn.json ;;
    *) fail "'$package' is no package of ours" ;;
esac
case "$step" in
    order) make_order ;;
    package) make_package ;;
    add) add_package ;;
    check) check_package ;;
    notarize) notarize_package ;;
    look) look_at_apple ;;
    list) list_package ;;
    publish) publish_package ;;
    *)
        echo "usage: signed.sh order|package|add|check|notarize|list|publish|look <version>" >&2
        exit 2
        ;;
esac
