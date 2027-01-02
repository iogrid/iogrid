#!/usr/bin/env bash
# The small package of the VPN on a Mac: made, installed, switched, updated, uninstalled, and nothing of it
# is left. Then both packages together, in both orders, and the big one with the VPN in it. Only on a Mac that can be
# thrown away, and sudo may not ask.
#
#   vpn-package.sh [address of a release that has iogrid.pkg and iogridd for both kinds of Mac]
#
# ARM64 and AMD64 are the files of the real iogrid-vpn, with their whole paths. Without them the package carries the
# stand-in, which switches for everybody. The real one switches only for who has signed in: SIGN_IN is a file with the line
# that the app then sends, {"do":"sign-in",...}. With it the way out of this Mac has to change too, and the menu is tried
# with it. There is a key in that file, so nothing here prints it or names it in a command.
set -euo pipefail
cd "$(dirname "$0")/../.."
release=${1:-https://github.com/iogrid/iogrid/releases/download/provider-v0.1.21}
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
# The address that a website sees. Never print it: it is somebody's home.
address() { curl -s -m 10 https://www.cloudflare.com/cdn-cgi/trace | sed -n 's/^ip=//p'; }
goes_out_at_home() { [ "$(address)" = "$home" ]; }
goes_out_elsewhere() {
    local now
    now=$(address)
    [ -n "$now" ] && [ "$now" != "$home" ]
}
# One line to the service, and its answer, as the menu does it.
says() { printf '{"do":"%s"}\n' "$1" | nc -U -w 3 /var/run/iogrid-vpn.sock; }
is_real=${ARM64:-}
goes_on=1
[ -z "$is_real" ] || [ -n "${SIGN_IN:-}" ] || goes_on=
signs_in() { [ -z "${SIGN_IN:-}" ] || nc -U -w 3 /var/run/iogrid-vpn.sock <"$SIGN_IN" | grep -q '"signed_in" *: *true'; }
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
# What a paid month belongs to. Never print it. The stand-in has none.
its_number() { sudo plutil -extract number raw "$folder/state.json" 2>/dev/null || true; }
only_the_number_is_there() {
    [ "$(sudo ls -A "$folder" 2>/dev/null)" = state.json ] && [ "$(sudo stat -f %Su:%Lp "$folder/state.json")" = root:600 ] &&
        sudo grep -qE '^\{"number":"[0-9]{16}"\}$' "$folder/state.json"
}
# The menu notes that once.
has_opened() { [ "$(defaults read org.iogrid.statusbar opened 2>/dev/null)" = 1 ]; }

part "make it"
version=$(sed -n 's/^version = "\(.*\)"/\1/p' daemon/Cargo.toml | head -n 1)
# Newer than the big one that is released, so the app in it stays.
version=${version%.*}.$((${version##*.} + 1))
for arch in arm64 amd64; do curl -fsSL --retry 3 -o "build/iogridd-$arch" "$release/iogridd-darwin-$arch"; done
make -C installer/macos programs VERSION="$version" ARM64="$PWD/build/iogridd-arm64" AMD64="$PWD/build/iogridd-amd64"
small() { make -C installer/macos/vpn "$@" VERSION="$version" COMMIT="${COMMIT:-$(printf '0%.0s' {1..40})}"; }
small program package
if [ -n "${ARM64:-}" ]; then
    small program-order package-order
    cp installer/macos/vpn/dist/*.order "$out/"
else
    check "nobody can have the stand-in signed" not small program-order
    check "nor the package with it" not small package-order
fi
pkgutil --payload-files installer/macos/vpn/dist/iogrid-vpn.pkg
left >"$out/before.txt"
cat "$out/before.txt"
home=$(address)
check "this Mac is on the internet" [ -n "$home" ]

part "install it"
put installer/macos/vpn/dist/iogrid-vpn.pkg
check "the service runs" soon vpn_runs
check "it is off" soon state_is off
check "the sign is there" soon sign_runs
check "iogridd is not" [ ! -e /usr/local/iogrid ]
check "the program lies where only root can change it" [ "$(stat -f %Su:%Sg:%Lp /Library/PrivilegedHelperTools/io.iogrid.vpn)" = root:wheel:755 ]
check "the script for its end too" [ "$(stat -f %Su:%Lp "$folder/uninstall")" = root:755 ]
check "nothing of the package lies around" [ ! -e "$folder/package" ]
ls -ld /Library/PrivilegedHelperTools "/Library/Application Support" /usr/local "$folder" "$app"
check "its panel has opened once" soon has_opened
if [ -n "$is_real" ]; then
    says on | grep -q '"signed_out"' && asks=0 || asks=1
    check "nobody switches it on before they have signed in" [ "$asks" = 0 ]
fi
check "a person signs in" signs_in
if [ -n "$is_real" ] && [ -n "$goes_on" ]; then
    mkdir -p build/pictures
    check "the menu switches it: on, another place, off" env REAL=1 PICTURES="$PWD/build/pictures" \
        swift test --package-path installer/macos/statusbar --filter testTheRealService
    check "then this Mac goes out as before" goes_out_at_home
fi
if [ -n "$goes_on" ]; then
    says on
    check "it goes on" soon state_is on
fi
if [ -n "$is_real" ] && [ -n "$goes_on" ]; then check "a website sees another address" goes_out_elsewhere; fi
check "the sign is still there" sign_runs

part "the same once more, as an update"
put installer/macos/vpn/dist/iogrid-vpn.pkg
check "the service runs" soon vpn_runs
check "the sign is there" soon sign_runs
says status
says on

part "an update that macOS does not let start"
sudo launchctl disable system/io.iogrid.vpn
if [ -n "$is_real" ] && [ -n "$goes_on" ]; then
    # Nor does the old one end as it should, so its rules are still in the firewall.
    check "the VPN is on" soon state_is on
    sudo pkill -STOP -f 'io.iogrid.vpn serve'
fi
sudo installer -pkg installer/macos/vpn/dist/iogrid-vpn.pkg -target / && failed=0 || failed=1
check "the installer says that it has failed" [ "$failed" = 1 ]
check "and that the VPN does not run now" grep -q 'iogrid-vpn. The VPN does not run now' /var/log/install.log
check "so it is" not vpn_runs
if [ -n "$is_real" ] && [ -n "$goes_on" ]; then
    check "and this Mac goes out as before" goes_out_at_home
    check "as it has said" grep -q 'this computer is on its own connection' /var/log/install.log
fi
sudo launchctl enable system/io.iogrid.vpn
put installer/macos/vpn/dist/iogrid-vpn.pkg
check "the next one starts it" soon vpn_runs
says on

part "take it away"
was=$(its_number)
sudo mkdir -p "$folder/update/new" # as when it stops in the middle of an update
sudo "$folder/uninstall"
check "this Mac goes out as before" goes_out_at_home
sleep 2
if [ -n "${ARM64:-}" ]; then
    check "the number of this Mac stays" [ -n "$was" ]
    check "alone there, and for the system alone" only_the_number_is_there
else
    check "the folder is gone" not sudo test -e "$folder"
fi
left | grep -v -F "$folder" >"$out/after.txt" || true
check "nothing is left" diff "$out/before.txt" "$out/after.txt"
check "the sign is gone" not sign_runs
check "the service is gone" not vpn_is_known
check "macOS does not know the package" not has_receipt
check "nor what the menu has kept" not has_settings

part "first the small one, then the big one"
curl -fsSL --retry 3 -o build/iogrid.pkg "$release/iogrid.pkg"
put installer/macos/vpn/dist/iogrid-vpn.pkg
check "the VPN has the number that it had" [ "$(its_number)" = "$was" ]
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

part "the big one with the VPN in it, on a Mac with nothing of ioGrid"
sudo "$folder/uninstall"
sudo iogridd uninstall
make -C installer/macos package VERSION="$version" COMMIT="${COMMIT:-$(printf '0%.0s' {1..40})}" VPN=vpn/build/iogrid-vpn-component.pkg
check "no VPN is there" not vpn_is_known
put installer/macos/dist/iogrid.pkg
check "ioGrid runs" soon big_runs
check "the VPN too" soon vpn_runs
check "it is off" soon state_is off
check "and one sign" soon sign_runs
sudo "$folder/uninstall" --forget
check "without the VPN ioGrid still runs" big_runs
check "and has its sign" sign_runs
check "and nothing of the VPN stays when it is asked to forget" not sudo test -e "$folder"

echo
[ "$bad" = 0 ] || { echo "== $bad WRONG"; exit 1; }
echo "== the package of the VPN is well ($me)"
