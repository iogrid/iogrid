#!/usr/bin/env bash
# The small package of the VPN on a Mac: made, installed from its DMG, switched, updated, uninstalled, and nothing of it
# is left. Then both packages together, in both orders. Only on a Mac that can be thrown away, and sudo may not ask.
#
#   vpn-package.sh [address of a released iogrid.pkg]
#
# ARM64 and AMD64 are the files of the real iogrid-vpn, with their whole paths. Without them the package carries the
# stand-in.
set -euo pipefail
cd "$(dirname "$0")/../.."
big=${1:-https://releases.iogrid.org/v0.1.21/iogrid.pkg}
out=$PWD/build/out
mkdir -p "$out"
me=$(id -un) number=$(id -u)
folder="/Library/Application Support/iogrid-vpn"
app=/Applications/iogridd.app
bad=0

part() { printf '\n== %s %s\n' "$(date +%H:%M:%S)" "$1"; }
check() { # <what should be> <command...>
    if "${@:2}"; then echo "ok    $1"; else
        echo "WRONG $1"
        bad=$((bad + 1))
    fi
}
not() { ! "$@"; }
soon() { # <command...>: within 20 seconds
    local i
    for ((i = 0; i < 40; i++)); do
        if "$@"; then return 0; fi
        sleep 0.5
    done
    return 1
}
# One line to the service, and its answer, as the menu does it.
says() { printf '{"do":"%s"}\n' "$1" | nc -U -w 3 /var/run/iogrid-vpn.sock; }
state_is() { says status 2>/dev/null | grep -q "\"state\" *: *\"$1\""; }
sign_runs() { launchctl print "gui/$number/io.iogrid.statusbar" 2>/dev/null | grep -q 'state = running'; }
vpn_runs() { sudo launchctl print system/io.iogrid.vpn 2>/dev/null | grep -q 'state = running'; }
vpn_is_known() { sudo launchctl print system/io.iogrid.vpn >/dev/null 2>&1; }
has_receipt() { pkgutil --pkg-info io.iogrid.vpn >/dev/null 2>&1; }
has_settings() { defaults read org.iogrid.statusbar >/dev/null 2>&1; }
# 4: it runs and is not paired.
big_runs() {
    local rc=0
    iogridd status >/dev/null 2>&1 || rc=$?
    [ "$rc" = 4 ]
}
put() { sudo installer -pkg "$1" -target / || { tail -n 60 /var/log/install.log; exit 1; }; }
# All that the VPN could leave, wherever it is.
left() {
    sudo find /Library /usr/local /private/var/log /private/var/run /private/etc /Applications "$HOME/Library" \
        \( -path "$HOME/Library/Developer" -o -path /Library/Developer -o -path '/Applications/Xcode*' \) -prune -o \
        \( -iname '*iogrid*' -o -iname '*statusbar*' \) -print 2>/dev/null |
        grep -v -e '/SwiftPM/' -e '/org.swift.swiftpm/' -e '/Logs/DiagnosticReports/' || true
}
# The menu notes that once.
has_opened() { [ "$(defaults read org.iogrid.statusbar opened 2>/dev/null)" = 1 ]; }

part "make it"
version=$(sed -n 's/^version = "\(.*\)"/\1/p' daemon/Cargo.toml | head -n 1)
# Newer than the big one that is released, so the app in it stays.
version=${version%.*}.$((${version##*.} + 1))
# Only the app of the big one is needed here. Something else takes the place of iogridd beside it.
for arch in arm64 x86_64; do
    swiftc -O -target "$arch-apple-macos13.0" installer/macos/vpn/stand-in.swift -o "build/other-$arch"
done
make -C installer/macos programs VERSION="$version" ARM64="$PWD/build/other-arm64" AMD64="$PWD/build/other-x86_64"
make -C installer/macos/vpn program package dmg VERSION="$version" COMMIT="${COMMIT:-$(printf '0%.0s' {1..40})}"
cp installer/macos/vpn/dist/iogrid-vpn.pkg.order "$out/"
pkgutil --payload-files installer/macos/vpn/dist/iogrid-vpn.pkg
left >"$out/before.txt"
cat "$out/before.txt"

part "install it from the DMG"
hdiutil attach -nobrowse -readonly installer/macos/vpn/dist/iogrid-vpn.dmg
ls -l "/Volumes/ioGrid VPN"
check "one thing is in the DMG" [ "$(ls "/Volumes/ioGrid VPN")" = "ioGrid VPN.pkg" ]
put "/Volumes/ioGrid VPN/ioGrid VPN.pkg"
hdiutil detach "/Volumes/ioGrid VPN"
check "the service runs" soon vpn_runs
check "it is off" soon state_is off
check "the sign is there" soon sign_runs
check "iogridd is not" [ ! -e /usr/local/iogrid ]
check "the program lies where only root can change it" [ "$(stat -f %Su:%Sg:%Lp /Library/PrivilegedHelperTools/io.iogrid.vpn)" = root:wheel:755 ]
check "the script for its end too" [ "$(stat -f %Su:%Lp "$folder/uninstall")" = root:755 ]
check "nothing of the package lies around" [ ! -e "$folder/package" ]
ls -ld /Library/PrivilegedHelperTools "/Library/Application Support" /usr/local "$folder" "$app"
check "its panel has opened once" soon has_opened
says on
check "it goes on" soon state_is on
check "the sign is still there" sign_runs

part "the same once more, as an update"
put installer/macos/vpn/dist/iogrid-vpn.pkg
check "the service runs" soon vpn_runs
check "the sign is there" soon sign_runs

part "take it away"
sudo "$folder/uninstall"
sleep 2
left >"$out/after.txt"
check "nothing is left" diff "$out/before.txt" "$out/after.txt"
check "the sign is gone" not sign_runs
check "the service is gone" not vpn_is_known
check "macOS does not know the package" not has_receipt
check "nor what the menu has kept" not has_settings

part "first the small one, then the big one"
curl -fsSL -o build/iogrid.pkg "$big"
put installer/macos/vpn/dist/iogrid-vpn.pkg
put build/iogrid.pkg
check "ioGrid runs" soon big_runs
check "the VPN too" soon vpn_runs
check "and one sign" soon sign_runs
check "with the newer app" [ "$(plutil -extract CFBundleShortVersionString raw "$app/Contents/Info.plist")" = "$version" ]
sudo "$folder/uninstall"
check "without the VPN ioGrid still runs" big_runs
check "and has its sign" sign_runs
check "and its app" [ -x "$app/Contents/MacOS/iogridd-statusbar" ]

part "now the small one again, over the big one"
put installer/macos/vpn/dist/iogrid-vpn.pkg
check "ioGrid runs" soon big_runs
check "the VPN too" soon vpn_runs
check "and the sign" soon sign_runs

echo
[ "$bad" = 0 ] || { echo "== $bad WRONG"; exit 1; }
echo "== the package of the VPN is well ($me)"
