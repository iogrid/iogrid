#!/usr/bin/env bash
# The one app of a Mac grows, and goes again (docs/adr/0036): first the VPN alone, then the whole ioGrid on a click, a part on
# and off, all of it away with something kept, a new installation that finds it, and nothing left at the end. It asks the same
# program as the app, with the same words. Only on a Mac that can be thrown away, and sudo may not ask.
#
#   mac-parts.sh [a version whose packages people have]
#   REAL=0.1.25 mac-parts.sh [the version before]
#
# With REAL it makes nothing, and nobody stands in for Apple or for our servers: these are the packages of that version that
# people download. Then it also looks at what macOS says of them, and how often the window comes when 0.1.24 had the VPN on.
#
# Without REAL it needs Xcode and Go, and Rust unless IOGRIDD_ARM64 and IOGRIDD_AMD64 are the iogridd of this tree, with their whole paths.
# Apple signs nothing for a trial. So the programs here fetch from this Mac itself, and Apple's part of the proof is answered
# by a folder of this test. What macOS itself says of a package is tried in mac-wrong-packages.sh.
#
# Without these two it says what it has not tried. No secret is printed or named in a command.
#   SIGN_IN   a file with the line with which the app signs in to the VPN: the VPN is on while the package comes
#   TOKEN     a file with {"token":"…"}, a pairing token for an account of a trial: this Mac joins it
# shellcheck disable=SC2024 # what root says goes into files of whoever runs this
set -euo pipefail
# The program names the account of this Mac. Everybody can read this log.
if [ -z "${HIDDEN:-}" ]; then
    HIDDEN=1 bash "$0" "$@" 2>&1 | perl -pe '$|=1; s/[\w.+-]+@[\w-]+(\.[\w-]+)+/<address>/g' || exit 1
    exit 0
fi
cd "$(dirname "$0")/../.."
published=${1:-0.1.24}
real=${REAL:-}
[[ -z $real || $real =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "REAL is a version, as 0.1.25"; exit 2; }
made=$PWD/build/parts
P=/Library/PrivilegedHelperTools/io.iogrid.vpn
folder="/Library/Application Support/iogrid-vpn"
public="/Library/Application Support/iogrid"
state=/private/var/iogrid
app=/Applications/iogridd.app
here=127.0.0.1:8765
number=$(id -u)
bad=0
skipped=0

part() { printf '\n== %s %s\n' "$(date +%H:%M:%S)" "$1"; }
check() { # <what should be> <command...>
    if "${@:2}"; then echo "ok    $1"; else
        echo "WRONG $1"
        bad=$((bad + 1))
    fi
}
skip() {
    echo "NOT TRIED $1"
    skipped=$((skipped + 1))
}
not() { ! "$@"; }
is() { [ "$1" = "$2" ]; }
soon() { # <command...>: within 90 seconds
    local i
    for ((i = 0; i < 180; i++)); do
        if "$@"; then return 0; fi
        sleep 0.5
    done
    return 1
}
# What Python says about the answer `a` of "parts ...", with its parts by their name in `p`.
reads() { # <python> <words...>
    "$P" parts "${@:2}" 2>/dev/null | /usr/bin/python3 -I -c '
import json, sys
a = json.load(sys.stdin)
p = {one["id"]: one for one in a.get("parts", a.get("kept_can", []))}
print(eval(sys.argv[1]))' "$1" 2>/dev/null || echo "no answer"
}
holds() { [ "$(reads "$@")" = True ]; }
refuses() { # <code> <command...>
    local code=$1 said
    shift
    if said=$("$@" 2>&1 </dev/null); then return 1; fi
    echo "$said" | grep -q "\"error\":\"$code\""
}
vpn_is() { "$P" status --json 2>/dev/null | sed -E 's/.*"state":"([^"]*)".*/\1/'; }
vpn_runs() { [ "$(vpn_is)" = "$1" ]; }
sign() { launchctl print "gui/$number/io.iogrid.statusbar" 2>/dev/null | awk '$1 == "pid" { print $3 }'; }
sign_runs() { [ -n "$(sign)" ]; }
big_pid() { sudo launchctl print system/org.iogrid.daemon | awk '$1 == "pid" { print $3; exit }'; }
known() { sudo launchctl print "system/$1" >/dev/null 2>&1; }
ends() { # <why it cannot go on>
    echo "WRONG $1"
    echo "== it ends here, $((bad + 1)) WRONG"
    exit 1
}
put() { sudo installer -pkg "$1" -target / >/dev/null || { tail -n 60 /var/log/install.log; ends "macOS does not install $1"; }; }
get() { # <file> <version> <package>
    curl -fsSL --retry 3 -o "$made/$1" "https://releases.iogrid.org/v$2/$3" || ends "$3 of $2 does not come"
}
# What macOS says, as it is. Where that question is switched off, it says yes to everything and names no source.
macos_likes() { # <command...>
    local said code=0
    said=$("$@" 2>&1) || code=$?
    printf '$ %s\n%s\n' "$*" "$said"
    [ "$code" = 0 ] && { [ "$1" = codesign ] || grep -qx 'source=Notarized Developer ID' <<<"$said"; }
}
vpn_says() {
    "$P" status --json 2>/dev/null | /usr/bin/python3 -I -c '
import json, sys
a = json.load(sys.stdin)
print(*(f"{k}={a[k]}" for k in ("version", "state", "reason", "signed_in", "was_on") if k in a))' 2>/dev/null || echo "no answer"
}
vpn_was_on() { [ "$(vpn_says)" = "version=$version state=off reason=signed_out signed_in=False was_on=True" ]; }
windows() { grep -c comes "$made/windows.seen" || true; }
# Everything of ioGrid, wherever it is.
left() {
    sudo find /Library /usr/local /private/var/log /private/var/run /private/var/iogrid /private/etc /Applications "$HOME/Library" \
        \( -path "$HOME/Library/Developer" -o -path /Library/Developer -o -path '/Applications/Xcode*' -o -path "$state/*" -o -path "$public/*" \) \
        -prune -o \( -iname '*iogrid*' -o -iname '*statusbar*' \) -print 2>/dev/null |
        grep -v -e '/SwiftPM/' -e '/org.swift.swiftpm/' -e '/Logs/DiagnosticReports/' || true
}
# What took a day to come: the same bytes, in the same file, so that nothing was copied or came again.
downloads=("$state/ai/models/trial/weights" "$state/tart/vms/iogridd-image-trial/disk.img")
downloads_come() {
    sudo -u _iogrid mkdir -p "$state/ai/models/trial" "$state/tart/vms/iogridd-image-trial"
    for file in "${downloads[@]}"; do sudo -u _iogrid dd if=/dev/urandom of="$file" bs=1m count=40 2>/dev/null; done
    for file in config.json nvram.bin; do sudo -u _iogrid touch "$state/tart/vms/iogridd-image-trial/$file"; done
    # As one that was made here: without that, or with an Xcode that the catalogue does not have, no build could start with it.
    echo '{"xcode":"26.6","build":"17G1","gb":1}' | sudo -u _iogrid tee "$state/tart/vms/iogridd-image-trial/iogrid.json" >/dev/null
    sudo stat -f '%i %z %N' "${downloads[@]}" >"$made/downloads"
    sudo shasum -a 256 "${downloads[@]}" >"$made/sums"
}
same_downloads() {
    sudo stat -f '%i %z %N' "${downloads[@]}" | sudo diff "$made/downloads" - && sudo shasum -a 256 -c "$made/sums" >/dev/null
}
# As the app does it, with the same line for macOS (Helper.script in Parts.swift). launchd starts it, so macOS sees neither the
# Terminal nor the program that runs this trial behind it, and what they may do counts for nothing.
by_macos() { # <program> <words...>
    local line="'$1'" word job="gui/$number/trial.by-macos" i code=
    for word in "${@:2}"; do line="$line '$word'"; done
    launchctl bootout "$job" 2>/dev/null || true
    /usr/bin/python3 -I -c '
import plistlib, sys
script = "do shell script \"" + sys.argv[2] + "\" with prompt \"A trial.\" with administrator privileges"
plistlib.dump({"Label": "trial.by-macos", "ProgramArguments": ["/usr/bin/osascript", "-e", script], "RunAtLoad": True,
               "StandardOutPath": sys.argv[1] + ".out", "StandardErrorPath": sys.argv[1] + ".out"},
              open(sys.argv[1] + ".plist", "wb"))' "$made/by-macos" "$line"
    : >"$made/by-macos.out"
    launchctl bootstrap "gui/$number" "$made/by-macos.plist"
    for ((i = 0; i < ${patience:-600}; i++)); do
        code=$(launchctl print "$job" 2>/dev/null | sed -n 's/^[[:space:]]*last exit code = \([0-9]*\).*/\1/p')
        if [ -n "$code" ]; then break; fi
        sleep 1
    done
    launchctl bootout "$job" 2>/dev/null || true
    cat "$made/by-macos.out"
    return "${code:-99}"
}
# Nobody is here to give a password: where macOS asks for one, that is no answer about ioGrid.
root_by_macos() { [ "$(patience=60 by_macos /usr/bin/id -u)" = 0 ]; }
# The sign ends itself, as the app does when it has shown that all is gone, and takes its settings along: as long as it runs it
# writes them again.
sign_ends() {
    launchctl bootout "gui/$number/io.iogrid.statusbar" 2>/dev/null || true
    defaults delete org.iogrid.statusbar 2>/dev/null || true
    rm -f "$HOME/Library/Preferences/org.iogrid.statusbar.plist"
}
# What macOS has written down about programs of ours that ended by a fault.
faults() {
    sudo find "$HOME/Library/Logs/DiagnosticReports" /Library/Logs/DiagnosticReports -iname '*iogrid*' -newer "$made/before" 2>/dev/null || true
}

part "make it"
rm -rf "$made"
mkdir -p "$made/kit" "$made/www/api/v1/earn"
# What macOS says of a package that is ours, with our number at Apple.
get published.pkg "$published" iogrid.pkg
get published-vpn.pkg "$published" iogrid-vpn.pkg
pkgutil --check-signature "$made/published.pkg" >"$made/kit/says"
team=$(sed -n 's/.*1\. Developer ID Installer: .* (\([A-Z0-9]*\))$/\1/p' "$made/kit/says")
check "the package that people have is signed" [ -n "$team" ]
small=$made/small.pkg
if [ -n "$real" ]; then
    version=$real
    get small.pkg "$real" iogrid-vpn.pkg
    get whole.pkg "$real" iogrid.pkg
    # It says each time that a window of the app comes to the screen. The panel under the sign and a question are smaller.
    cat >"$made/windows.swift" <<'EOF'
import AppKit

var there: Set<Int> = []
while true {
    var now: Set<Int> = []
    for one in CGWindowListCopyWindowInfo([.optionOnScreenOnly], kCGNullWindowID) as? [[String: Any]] ?? [] {
        guard let id = one[kCGWindowNumber as String] as? Int, let owner = one[kCGWindowOwnerPID as String] as? Int,
              NSRunningApplication(processIdentifier: pid_t(owner))?.bundleIdentifier == "org.iogrid.statusbar",
              let place = one[kCGWindowBounds as String] as? [String: Any], let width = place["Width"] as? Double, width >= 700
        else { continue }
        now.insert(id)
        if !there.contains(id) {
            FileHandle.standardOutput.write(Data("window \(id) of process \(owner) comes, \(Int(width)) wide, \(Date())\n".utf8))
        }
    }
    there = now
    usleep(100_000)
}
EOF
    swiftc "$made/windows.swift" -o "$made/windows"
else
    version=$(sed -n 's/^version = "\(.*\)"/\1/p' daemon/Cargo.toml | head -n 1)
    for kind in arm64:aarch64 amd64:x86_64; do
        arch=${kind%:*}
        target=${kind#*:}-apple-darwin
        name=IOGRIDD_$(echo "$arch" | tr '[:lower:]' '[:upper:]')
        its=${!name:-}
        if [ -z "$its" ]; then
            (cd daemon && rustup target add "$target" && cargo build --release --locked --target "$target" -p iogrid-core)
            its=daemon/target/$target/release/iogridd
        fi
        cp "$its" "$made/iogridd-$arch"
        codesign -f -s - -i org.iogrid.daemon "$made/iogridd-$arch"
    done
    cat >"$made/kit/pkgutil" <<'EOF'
#!/bin/sh
case $1 in --check-signature) exec cat "$(dirname "$0")/says" ;; esac
exec /usr/sbin/pkgutil "$@"
EOF
    cat >"$made/kit/spctl" <<'EOF'
#!/bin/sh
echo "$5: accepted"
echo "source=Notarized Developer ID"
EOF
    cat >"$made/kit/codesign" <<'EOF'
#!/bin/sh
# The name that is asked for, without Apple and the team behind it.
name=$(echo "$3" | sed 's/^-R=\(identifier "[^"]*"\).*/\1/')
exec /usr/bin/codesign --verify --strict "-R=$name" "$4"
EOF
    chmod 755 "$made"/kit/{pkgutil,spctl,codesign}
    its=github.com/iogrid/iogrid/vpn
    for arch in arm64 amd64; do
        (cd vpn && GOWORK=off CGO_ENABLED=0 GOARCH=$arch go build -trimpath -o "$made/vpn-$arch" \
            -ldflags "-X main.version=$version -X $its/computer.team=$team -X $its/computer.kit=$made/kit \
            -X $its/computer.versions=http://$here -X $its/earn.Service=http://$here" ./cmd/iogrid-vpn)
        codesign -f -s - -i io.iogrid.vpn "$made/vpn-$arch"
    done
    make -C installer/macos programs VERSION="$version" ARM64="$made/iogridd-arm64" AMD64="$made/iogridd-amd64"
    # The signature of the app is not Apple's either.
    mkdir "$made/mac"
    tar -xzf installer/macos/dist/Mac.tar.gz -C "$made/mac"
    codesign -f -s - "$made/mac/iogridd.app"
    COPYFILE_DISABLE=1 tar --format ustar --no-xattrs -czf installer/macos/dist/Mac.tar.gz -C "$made/mac" iogridd iogridd.app
    none=$(printf '0%.0s' {1..40})
    make -C installer/macos/vpn program package VERSION="$version" COMMIT="$none" ARM64="$made/vpn-arm64" AMD64="$made/vpn-amd64"
    # As we publish it: without the VPN in it.
    make -C installer/macos package VERSION="$version" COMMIT="$none"
    cp installer/macos/vpn/dist/iogrid-vpn.pkg "$small"
    mkdir "$made/www/v$version"
    cp installer/macos/dist/iogrid.pkg "$made/www/v$version/"
    echo '{"open":["internet","models","programs","iphone","android"]}' >"$made/www/api/v1/earn/open"
    /usr/bin/python3 -I -m http.server 8765 --bind 127.0.0.1 --directory "$made/www" >"$made/asked" 2>&1 &
    server=$!
    trap 'kill "$server" 2>/dev/null || true' EXIT
fi
left >"$made/before"
cat "$made/before"

if [ -n "$real" ]; then
    part "the VPN of before is on, and the new app comes over it"
    put "$made/published-vpn.pkg"
    check "the VPN of $published runs" soon vpn_runs off
    check "and its sign" soon sign_runs
    "$P" on >/dev/null || true
    check "it is on, without an account" soon vpn_runs on
    echo "      the VPN before: $(vpn_says)"
    : >"$made/windows.seen"
    "$made/windows" >"$made/windows.seen" &
    watches=$!
    trap 'kill "$watches" 2>/dev/null || true' EXIT
    put "$small"
    check "the window comes" soon grep -q comes "$made/windows.seen"
    check "the VPN is off until somebody signs in, and says that it was on" soon vpn_was_on
    echo "      the VPN after: $(vpn_says)"
    sleep 45 # the app looks at this Mac every 20 seconds
    check "the window has come once" is "$(windows)" 1
    its_sign=$(sign)
    launchctl kickstart -k "gui/$number/io.iogrid.statusbar"
    sign_is_new() { sign_runs && not is "$(sign)" "$its_sign"; }
    check "the app starts again, as at the next login" soon sign_is_new
    sleep 30
    check "and its window does not come again" is "$(windows)" 1
    open "$app"
    sleep 5
    check "it does when somebody opens the app, so this trial sees windows" is "$(windows)" 2
    cat "$made/windows.seen"
    kill "$watches" || true
    wait "$watches" 2>/dev/null || true

    part "what macOS says of what people download"
    # A Mac of GitHub may have that question switched off. People have it on.
    sudo spctl --global-enable || true
    check "macOS asks who has made a program" grep -q "assessments enabled" <<<"$(spctl --status 2>&1)"
    check "the signature of the app" macos_likes codesign --verify --strict --verbose=2 "$app"
    check "macOS starts the app" macos_likes spctl --assess --type execute --verbose=4 "$app"
    check "macOS installs the package of the VPN" macos_likes spctl --assess --type install --verbose=4 "$small"
    check "and that of the whole ioGrid" macos_likes spctl --assess --type install --verbose=4 "$made/whole.pkg"
    icon=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIconFile' "$app/Contents/Info.plist" || true)
    echo "      its icon in Finder: ${icon:-none}"
    check "the app names its icon" [ -n "$icon" ]
    check "and the file is there" grep -q "Mac OS X icon" <<<"$(file "$app/Contents/Resources/${icon%.icns}.icns" | tee /dev/stderr)"

    if answer=$(sudo "$P" parts remove --forget); then code=0; else code=$?; fi
    echo "$answer"
    check "all of it goes" is "$code" 0
    sign_ends
    left >"$made/after"
    check "nothing is left" diff "$made/before" "$made/after"
fi

# The walk of somebody who has the version before: the new app comes over it, everything goes but the downloads, and the next one
# finds them. The whole ioGrid of then cannot keep anything by itself.
part "the version before, and the new app over it"
put "$made/published.pkg"
put "$made/published-vpn.pkg"
check "the whole ioGrid runs" soon known org.iogrid.daemon
check "and the VPN" soon vpn_runs off
# One that is off would give its space back at the next start.
sudo sed -i '' 's/^programs = false$/programs = true/' "$state/config.toml"
check "its AI models are on" sudo grep -q '^programs = true$' "$state/config.toml"
sudo launchctl kickstart -k system/org.iogrid.daemon
sleep 10
downloads_come
put "$small"
check "the new app is there" is "$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$app/Contents/Info.plist")" "$version"
check "beside the ioGrid of before" is "$(/usr/local/iogrid/iogridd version | awk '{ print $2 }')" "$published"
"$P" parts || true
check "the app can offer to keep the downloads" holds '{"iphone", "models"} <= set(p)' sizes
if answer=$(sudo "$P" parts remove --keep iphone,models,settings); then code=0; else code=$?; fi
echo "$answer"
check "it has gone" is "$code" 0
[ "$code" = 0 ] || sudo cat "$folder/earn/log"
check "what took a day is there, and was not moved" same_downloads
for job in io.iogrid.vpn org.iogrid.daemon org.iogrid.update org.iogrid.vm-host org.iogrid.tools; do check "$job is gone" not known "$job"; done
check "the app is gone" [ ! -e "$app" ]
sign_ends
left | grep -v -x -F -e "$state" -e "$public" -e "$folder" >"$made/after" || true
check "nothing else is left" diff "$made/before" "$made/after"
put "$small"
check "the next one finds them" soon holds 'p["models"]["there"] and p["models"]["download_bytes"] == 0 and p["iphone"]["there"]'
check "it comes again" sudo "$P" parts add
check "ioGrid answers" soon holds 'a["whole"]["there"] and not a["whole"]["awaited"]'
sleep 10
check "what took a day did not come again" same_downloads
check "nothing is on, whatever was on before" holds 'not any(x["on"] for x in a["parts"])'
if answer=$(sudo "$P" parts remove --forget); then code=0; else code=$?; fi
echo "$answer"
check "all of it goes" is "$code" 0
sign_ends
check "the downloads too" not sudo test -e "$state"
left >"$made/after"
check "nothing is left" diff "$made/before" "$made/after"

part "the VPN alone"
put "$small"
check "the VPN runs" soon vpn_runs off
check "and its sign" soon sign_runs
if [ -n "${SIGN_IN:-}" ]; then
    nc -U -w 3 /var/run/iogrid-vpn.sock <"$SIGN_IN" >/dev/null
    "$P" on >/dev/null || true
    check "it is on" soon vpn_runs on
else skip "the VPN is on while the whole ioGrid comes: no SIGN_IN"; fi
was=$(vpn_is)
its_sign=$(sign)
check "nothing else is here" holds 'not a["whole"]["there"] and not any(x["there"] or x["on"] for x in a["parts"])'
check "nothing can be kept" is "$(reads 'a["kept_can"]' sizes)" "[]"
check "without the administrator nothing comes" refuses not_allowed "$P" parts add
check "and nothing goes" refuses not_allowed "$P" parts remove

part "the whole ioGrid comes on a click"
sudo "$P" parts add >"$made/added" 2>&1 &
adds=$!
: >"$made/steps"
while kill -0 "$adds" 2>/dev/null; do
    reads 'a["work"]["step"]' >>"$made/steps"
    sleep 0.3
done
if wait "$adds"; then code=0; else code=$?; fi
check "it has come" is "$code" 0
[ "$code" = 0 ] || { cat "$made/added"; sudo cat "$folder/earn/log"; tail -n 60 /var/log/install.log; }
echo "      the app has seen: $(grep . "$made/steps" | uniq | tr '\n' ' ')"
check "the app saw how far it is" grep -q install "$made/steps"
check "it answers" soon holds 'a["whole"]["there"] and not a["whole"]["awaited"] and a["whole"]["mine"]'
check "nothing is on" holds 'not any(x["on"] for x in a["parts"])'
check "there is one app" is "$(find /Applications -maxdepth 1 -iname '*iogrid*' | wc -l | tr -d ' ')" 1
check "it was not started again" is "$(sign)" "$its_sign"
check "the VPN is as it was: $was" is "$(vpn_is)" "$was"
check "nothing of the package lies around" not sudo test -e "$folder/earn/update"
its_pid=$(big_pid)
check "once more changes nothing" sudo "$P" parts add
check "and ioGrid was not started again" is "$(big_pid)" "$its_pid"

part "into an account, and a part on and off"
if [ -n "${TOKEN:-}" ]; then
    "$P" parts join <"$TOKEN" >/dev/null && code=0 || code=$?
    check "this Mac is in the account" is "$code" 0
    check "and says so" soon holds 'a["account"] != "" and a["whole"]["connected"]'
else skip "the way into an account: no TOKEN"; fi
one=$(reads 'next((x["id"] for x in a["parts"] if x["open"] and not x["cannot"] and x["id"] != "internet"), "")')
if [ -n "$one" ]; then
    check "$one is not switched on unread" refuses read_first "$P" parts on "$one"
    check "$one can be switched on" "$P" parts on "$one" --agreed
    check "$one is on" soon holds "p['$one']['on']"
    check "$one can be switched off" "$P" parts off "$one"
    check "$one is off" soon holds "not p['$one']['on'] and not a['whole']['awaited']"
    check "off once more is no fault" "$P" parts off "$one"
else skip "a part on and off: this Mac can have none that is open today"; fi
if [ -n "$real" ] && [ -z "$one" ] && [ -n "${TOKEN:-}" ]; then
    # Then the half of it: whoever had the AI models on before this version can switch them off in the app.
    sudo sed -i '' 's/^programs = false$/programs = true/' "$state/config.toml"
    check "the settings have AI models on" sudo grep -q '^programs = true$' "$state/config.toml"
    sudo launchctl kickstart -k system/org.iogrid.daemon
    check "AI models that were on before are on" soon holds 'p["models"]["on"]'
    check "the app switches them off" "$P" parts off models
    check "they are off" soon holds 'not p["models"]["on"] and not a["whole"]["awaited"]'
    if holds 'not p["internet"]["open"]'; then
        check "a part that is not open yet is not switched on, and says so" refuses coming "$P" parts on internet --agreed
    fi
fi
"$P" parts || true

part "something took a day to come"
# What is off gives its space back when iogridd starts, and after a change it starts again within some fifteen seconds. So the last
# start is this one, and it has done that.
sudo launchctl kickstart -k system/org.iogrid.daemon
check "it answers after one more start" soon holds 'a["whole"]["there"] and not a["whole"]["awaited"]'
sleep 10
downloads_come
keep=iphone,models
if sudo test -s "$state/cert.pem"; then keep=$keep,settings; else skip "the settings stay: this Mac is in no account"; fi
identity() { sudo shasum -a 256 "$state/key.pem" 2>/dev/null | cut -d ' ' -f 1 || true; }
its_identity=$(identity)
"$P" parts sizes || true
for what in iphone models; do
    check "the app can offer to keep $what, with its size" holds "40e6 < p['$what']['bytes'] < 60e6" sizes
done
check "these are all that can be kept: $keep" is "$(reads '",".join(p)' sizes)" "$keep"
"$P" parts remove --keep iphone,everything 2>/dev/null && code=0 || code=$?
check "a word that nobody knows changes nothing" is "$code $(reads 'a["whole"]["there"]')" "1 True"

part "it is stopped in the middle"
sudo "$P" parts remove --keep "$keep" >"$made/stopped" 2>&1 &
removes=$!
for ((i = 0; i < 3000; i++)); do
    if [ -e "$public/kept.json" ]; then break; fi
    sleep 0.02
done
sudo pkill -KILL -f 'io.iogrid.vpn parts remove' || true
sudo pkill -KILL -f 'iogridd remove-service' || true
wait "$removes" 2>/dev/null || true
check "what took a day is there" same_downloads
check "the app is there to ask again" [ -x "$app/Contents/MacOS/iogridd-statusbar" ]
check "and the VPN" "$P" parts

part "the same once more"
if answer=$(sudo "$P" parts remove --keep "$keep"); then code=0; else code=$?; fi
check "it has gone" is "$code" 0
echo "$answer"
[ "$code" = 0 ] || sudo cat "$folder/earn/log"
check "what took a day is there, and was not moved" same_downloads
check "for the system alone" is "$(stat -f '%Su:%Sg %Lp' "$state")" "root:wheel 700"
check "everybody can read what it is" grep -q '"id":"models"' "$public/kept.json"
[ "$keep" = iphone,models ] || check "the key of this Mac is there" is "$(identity)" "$its_identity"
for job in io.iogrid.vpn org.iogrid.daemon org.iogrid.update org.iogrid.vm-host org.iogrid.tools; do check "$job is gone" not known "$job"; done
check "the account of ioGrid is gone" not id _iogrid
check "the app is gone" [ ! -e "$app" ]
check "but it was not ended" is "$(sign)" "$its_sign"
sign_ends
for one in io.iogrid.vpn org.iogrid.daemon; do check "macOS does not know $one" not pkgutil --pkg-info "$one"; done
left | grep -v -x -F -e "$state" -e "$public" -e "$folder" >"$made/after" || true
check "nothing else is left" diff "$made/before" "$made/after"

part "the next one finds it"
put "$small"
check "the app says so before anything comes" soon holds 'p["models"]["there"] and p["models"]["download_bytes"] == 0 and p["iphone"]["there"]'
check "and offers again to keep it" holds '{"iphone", "models"} <= set(p)' sizes
check "it comes again" sudo "$P" parts add
check "ioGrid answers" soon holds 'a["whole"]["there"] and not a["whole"]["awaited"]'
sleep 10 # it clears away in its first seconds
check "what took a day is there, and did not come again" same_downloads
check "it belongs to the new ioGrid" is "$(sudo stat -f %Su "${downloads[0]}")" _iogrid
check "and counts" holds 'p["models"]["there"] and p["models"]["download_bytes"] == 0 and p["iphone"]["there"] and p["iphone"]["download_bytes"] == 0'
check "nothing is on, whatever was on before" holds 'not any(x["on"] for x in a["parts"])'
if [ "$keep" != iphone,models ]; then
    check "it is the same Mac in the account" is "$(identity)" "$its_identity"
    check "and is in it" soon holds 'a["whole"]["connected"]'
fi

part "without a word nothing that took a day goes"
# A Mac of GitHub is thrown away after this, and nobody sits there: it gives root without a question.
if [ "${GITHUB_ACTIONS:-}" = true ]; then sudo security authorizationdb write system.privilege.admin allow || true; fi
as_app=
if root_by_macos; then
    as_app=1
    echo "what this Mac lets osascript do, where others are asked: $(sudo sqlite3 "/Library/Application Support/com.apple.TCC/TCC.db" \
        "select service from access where client like '%osascript' and auth_value = 2" 2>&1 | tr '\n' ' ')"
else
    skip "the removals as the app does it, by osascript: macOS gives no root here without a person"
    cat "$made/by-macos.out"
fi
remove() { if [ -n "$as_app" ]; then by_macos "$P" parts remove "$@"; else sudo "$P" parts remove "$@"; fi; }
if answer=$(remove 2>&1); then code=0; else code=$?; fi
echo "$answer"
check "it has gone${as_app:+, as the app does it}" is "$code" 0
sign_ends
if [ -z "$as_app" ]; then
    check "the account of ioGrid is gone" not id _iogrid
elif id _iogrid >/dev/null 2>&1; then
    echo "MEASURED by osascript the account _iogrid stays"
    check "and the answer has the line that deletes it" grep -q 'dscl . -delete /Users/_iogrid' <<<"$answer"
else
    echo "MEASURED by osascript the account _iogrid goes too"
fi
check "what took a day is there" same_downloads
check "and its note" grep -q '"id":"models"' "$public/kept.json"

part "the note for everybody is lost"
put "$small"
check "the VPN answers" soon holds 'not a["whole"]["there"]'
sudo rm "$public/kept.json"
check "nobody says that there is nothing" is "$(reads 'len(p)' sizes)" 4
if answer=$(remove 2>&1); then code=0; else code=$?; fi
echo "$answer"
check "it has gone without a word" is "$code" 0
sign_ends
check "what took a day is still there" same_downloads
check "and there is a note again" grep -q '"id":"models"' "$public/kept.json"

part "all of it goes"
put "$small"
check "the VPN answers" soon holds 'not a["whole"]["there"]'
if answer=$(remove --forget 2>&1); then code=0; else code=$?; fi
echo "$answer"
check "it has gone${as_app:+, as the app does it}" is "$code" 0
sign_ends
check "what was downloaded too" not sudo test -e "$state"
check "and its note" [ ! -e "$public" ]
check "nothing of ioGrid has ended by a fault" [ -z "$(faults)" ]
faults | while IFS= read -r report; do
    echo "$report"
    sudo head -c 6000 "$report"
done
left >"$made/after"
check "nothing is left" diff "$made/before" "$made/after"

echo
[ "$bad" = 0 ] || { echo "== $bad WRONG"; exit 1; }
echo "== the app grows and goes as it should, $skipped not tried"
