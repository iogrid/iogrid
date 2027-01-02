#!/usr/bin/env bash
# The whole ioGrid comes to a Mac on a click (docs/adr/0036), and macOS has to prove the package before Apple's installer
# starts. Here wrong packages lie in its place, one after the other, and each has to be refused before that. Then the right one
# goes in. Nothing stands in for Apple: these are packages that people have, and the program is the one of a release but for
# the address, which is this Mac. Only on a Mac that can be thrown away, and sudo may not ask. It needs Go.
#
#   mac-wrong-packages.sh [a version whose packages people have]
# shellcheck disable=SC2024 # what root says goes into files of whoever runs this
set -euo pipefail
cd "$(dirname "$0")/../.."
published=${1:-0.1.24}
next=0.1.99 # people have no such version
# Another one of ours for the case without a ticket: what macOS has once said of a package it says again for a while, with the
# ticket and without it.
older=0.1.23
made=$PWD/build/wrong
P=/Library/PrivilegedHelperTools/io.iogrid.vpn
log="/Library/Application Support/iogrid-vpn/earn/log"
app=/Applications/iogridd.app
here=127.0.0.1:8765
apple=api.apple-cloudkit.com # macOS asks there for the ticket of a package that does not bring it
bad=0

part() { printf '\n== %s %s\n' "$(date +%H:%M:%S)" "$1"; }
check() { # <what should be> <command...>
    if "${@:2}"; then echo "ok    $1"; else
        echo "WRONG $1"
        bad=$((bad + 1))
    fi
}
not() { ! "$@"; }
is() { [ "$1" = "$2" ]; }
get() { curl -fsSL --retry 3 -o "$made/$1" "$2"; }
# Apple's installer notes each of its starts.
starts() { sudo grep -c ' installer\[' /var/log/install.log || true; }
nothing_came() { [ ! -e /usr/local/iogrid ] && [ ! -e "$app" ] && not pkgutil --pkg-info org.iogrid.daemon >/dev/null 2>&1; }
forget_names() { sudo dscacheutil -flushcache && sudo killall -HUP mDNSResponder && sleep 2; }
# Everything of ioGrid, wherever it is.
left() {
    sudo find /Library /usr/local /private/var/log /private/var/run /private/var/iogrid /private/etc /Applications "$HOME/Library" \
        \( -path "$HOME/Library/Developer" -o -path /Library/Developer -o -path '/Applications/Xcode*' \) \
        -prune -o \( -iname '*iogrid*' -o -iname '*statusbar*' \) -print 2>/dev/null |
        grep -v -e '/Logs/DiagnosticReports/' || true
}
ours() { # <version>: our program of this version, with our number at Apple
    (cd vpn && GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$made/vpn-$1" -ldflags "-X main.version=$1 \
        -X github.com/iogrid/iogrid/vpn/computer.team=$team -X github.com/iogrid/iogrid/vpn/computer.versions=http://$here" ./cmd/iogrid-vpn)
    codesign -f -s - -i io.iogrid.vpn "$made/vpn-$1"
}
change() { # <part> <to>: our package with one other byte in the middle of this part
    /usr/bin/python3 -I - "$made/right.pkg" "$1" "$made/$2" <<'EOF'
import struct, sys, xml.etree.ElementTree as tree, zlib
source, part, to = sys.argv[1:]
data = bytearray(open(source, "rb").read())
_, head, _, packed, _, _ = struct.unpack(">4sHHQQI", data[:28])
at = head + packed // 2
if part != "list":
    files = tree.fromstring(zlib.decompress(bytes(data[head:head + packed]))).iter("file")
    its = next(one for one in files if one.findtext("name") == part).find("data")
    at = head + packed + int(its.findtext("offset")) + int(its.findtext("length")) // 2
data[at] ^= 1
open(to, "wb").write(data)
EOF
}
refused() { # <what comes> <the version that is asked for> <its file> <why, as the log says it>
    local before answer code why
    mkdir -p "$made/www/v$2"
    cp "$made/$3" "$made/www/v$2/iogrid.pkg"
    before=$(starts)
    if answer=$(sudo "$made/vpn-$2" parts add 2>&1); then code=0; else code=$?; fi
    why=$(sudo sed -n '/it ends: /,$p' "$log")
    printf '\n%s\n      says: %s\n      log:  %s\n' "$1" "$answer" "$why"
    check "it is refused" is "$code" 1
    check "because: $4" grep -q -e "$4" <<<"$why"
    check "the app hears that it is not ours" grep -q '"error":"not_signed"' <<<"$answer"
    check "Apple's installer has not started" is "$(starts)" "$before"
    check "nothing of it is there" nothing_came
}

part "make it"
rm -rf "$made"
mkdir -p "$made/www"
get right.pkg "https://releases.iogrid.org/v$published/iogrid.pkg"
get small.pkg "https://releases.iogrid.org/v$published/iogrid-vpn.pkg"
get ticket.pkg https://releases.iogrid.org/v0.1.22/iogrid.pkg
get no-ticket.pkg "https://github.com/iogrid/iogrid/releases/download/provider-v$older/iogrid-signed.pkg"
get unsigned.pkg "https://github.com/iogrid/iogrid/releases/download/provider-v$published/iogrid-unsigned.pkg"
get other.pkg https://github.com/scriptingosx/desktoppr/releases/download/v0.5/desktoppr-0.5-218.pkg
echo "1cfb67d7023bc6bc7b1e3c8ccf5c891a1bad22876df77f3fbc77d27877cc7b9d  $made/other.pkg" | shasum -a 256 -c -
change list list.pkg
change Scripts scripts.pkg
change Payload payload.pkg
for one in list scripts payload; do check "$one.pkg has one other byte" is "$(cmp -l "$made/right.pkg" "$made/$one.pkg" | wc -l | tr -d ' ')" 1; done
# Not of the right one: once macOS has seen its ticket, it knows the same package without it.
team=$(pkgutil --check-signature "$made/small.pkg" | sed -n 's/.*1\. Developer ID Installer: .* (\([A-Z0-9]*\))$/\1/p')
check "the package that people have is signed" [ -n "$team" ]
for one in "$older" "$published" "$next"; do ours "$one"; done
/usr/bin/python3 -I -m http.server 8765 --bind 127.0.0.1 --directory "$made/www" >"$made/asked" 2>&1 &
server=$!
trap 'kill "$server" 2>/dev/null || true' EXIT
left >"$made/before"
cat "$made/before"
sudo "$made/vpn-$published" install
check "nothing else is here" nothing_came

part "wrong packages"
# A Mac of GitHub may have that question of macOS switched off. People have it on.
spctl --status || true
sudo spctl --global-enable || true
check "macOS asks who has made a package" grep -q "assessments enabled" <<<"$(spctl --status 2>&1)"
sudo cp /etc/hosts "$made/hosts"
echo "127.0.0.1 $apple" | sudo tee -a /etc/hosts >/dev/null
forget_names
check "Apple cannot be asked" not curl -s -m 10 -o "$made/apple" "https://$apple/"
refused "ours without Apple's ticket, and Apple cannot be asked" "$older" no-ticket.pkg "macOS would not install the package"
# Who reads the ticket in a package: this is why the program asks spctl first.
apple_says() { pkgutil --check-signature "$made/ticket.pkg" | sed -n 's/^ *Notarization: //p'; }
echo "MEASURED pkgutil about ours with its ticket, before spctl: $(apple_says)"
echo "MEASURED spctl: $(spctl --assess --type install -vv "$made/ticket.pkg" 2>&1 | grep source=)"
echo "MEASURED pkgutil after it: $(apple_says)"
# This Mac has not seen the right package yet. The reason is from behind Apple's part, so the ticket in it is enough for macOS.
refused "our public $published in the place of $next, and Apple cannot be asked" "$next" right.pkg "there is something else in the package: .* \"$published\""
sudo cp "$made/hosts" /etc/hosts
forget_names
refused "the small package under the name iogrid.pkg" "$published" small.pkg "the whole ioGrid is not in the package"
refused "ours without a signature" "$published" unsigned.pkg "macOS would not install the package"
check "the package of another maker is good for macOS" spctl --assess --type install -vv "$made/other.pkg"
refused "a notarized package of another maker" "$published" other.pkg "not signed by us"
refused "ours with one other byte in its list" "$published" list.pkg .
refused "ours with one other byte in its scripts" "$published" scripts.pkg .
refused "ours with one other byte in its program" "$published" payload.pkg .
echo
echo "NOT TRIED ours with our signature that Apple has never seen: that needs our key"

part "the right one"
cp "$made/right.pkg" "$made/www/v$published/iogrid.pkg"
before=$(starts)
if sudo "$P" parts add >"$made/added" 2>&1; then code=0; else code=$?; fi
if [ "$published" = 0.1.24 ]; then
    # Its iogridd is from before the app had parts. In a release both are of the same version.
    check "it has come, and cannot answer this program yet" sudo grep -q 'it ends: this iogridd is too old' "$log"
else
    check "it has come" is "$code" 0
fi
cat "$made/added"
sudo cat "$log"
check "through Apple's installer" [ "$(starts)" -gt "$before" ]
check "macOS knows it" pkgutil --pkg-info org.iogrid.daemon
check "it is this version" grep -q "^iogridd $published " <<<"$(/usr/local/iogrid/iogridd version)"
if [ "$published" = 0.1.24 ]; then
    check "that one cannot keep anything, and says so" not sudo "$P" parts remove --keep models
    check "so nothing is gone" [ -x /usr/local/iogrid/iogridd ]
fi
check "it goes again" sudo "$P" parts remove --forget
launchctl bootout "gui/$(id -u)/io.iogrid.statusbar" 2>/dev/null || true
left >"$made/after"
check "nothing is left" diff "$made/before" "$made/after"

echo
[ "$bad" = 0 ] || { echo "== $bad WRONG"; exit 1; }
echo "== the wrong ones are refused before Apple's installer starts, and the right one goes in"
