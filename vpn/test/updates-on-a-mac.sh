#!/usr/bin/env bash
# The VPN of a Mac takes its next version by itself (docs/adr/0035), tried with real packages on a Mac that is thrown away
# afterwards, with the live VPN. Our key is not here, so the lists are signed with one that is made for this trial, and the
# versions come from this Mac itself. Apple signs nothing for a trial either: in the packages that are made here pkgutil
# and codesign are asked everything but Apple's part. That part is asked of a package that people have, in the first two.
#
# It changes the system, so never on a Mac that is used. Needs Homebrew, sudo without a password, and installer/ and
# daemon/Cargo.toml beside vpn/. Addresses are homes: none is printed.
#
#   updates-on-a-mac.sh [a version whose iogrid-vpn.pkg people have]
# shellcheck disable=SC2024 # what root says goes into files of whoever runs this
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit
mkdir -p build
if [ -z "${HIDDEN:-}" ]; then
  HIDDEN=1 bash "test/${0##*/}" "$@" 2>&1 | perl -pe '$|=1; s/(?<![\d.])(?!127\.|1\.1\.1\.1)\d+\.\d+\.\d+\.\d+/<address>/g; s/\b(?:[0-9a-f]{1,4}:){3,7}[0-9a-f:]*/<address>/g'
  exit "${PIPESTATUS[0]}"
fi
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1
unset SSH_CONNECTION # over ssh "on" would ask
published=${1:-0.1.22}
mine="/Library/Application Support/iogrid-vpn" journal=/var/log/iogrid-vpn.log app=/Applications/iogridd.app
whole=/Library/LaunchDaemons/org.iogrid.update.plist run="/Library/Application Support/iogrid/run" # of the whole ioGrid
made=../installer/macos/vpn here=127.0.0.1:8765 its=github.com/iogrid/iogrid/vpn/computer
bad=0
part() { echo; echo "== $(date +%H:%M:%S) $1"; }
check() { # <what should be> <command...>
  if "${@:2}"; then echo "ok    $1"; else echo "WRONG $1"; bad=$((bad + 1)); fi
}
not() { ! "$@"; }
is() { [ "$1" = "$2" ]; }
isnt() { [ -n "$1" ] && [ "$1" != "$2" ]; }
within() { # <seconds> <command...>
  local n; for ((n = 0; n < $1 * 4; n++)); do "${@:2}" && echo "      after $((n / 4)) s" && return; sleep 0.25; done; return 1
}
asks() { curl -s -m "${1:-8}" https://1.1.1.1/cdn-cgi/trace | sed -n 's/^ip=//p'; } # whose address a website sees
field() { iogrid-vpn status --json 2>/dev/null | sed -E "s/.*\"$1\":\"?([^\",}]*).*/\1/"; }
runs() { [ "$(field version) $(field state)" = "$1" ]; } # <version and state>
serves() { sudo pkill "-$1" -f 'io.iogrid.vpn serve'; }
# The log from here on.
mark() { from=$(sudo cat $journal | wc -c); }
logged() { sudo tail -c "+$((from + 1))" $journal | grep -qF -- "$1"; }
# The next look is now or in so many seconds, and not within hours or in a day. The service reads that when it begins.
look_in() {
  mark; serves STOP
  sudo sed -i '' -E "s/\"look\":\"[^\"]*\"/\"look\":\"$(date -u -v+"$1"S +%Y-%m-%dT%H:%M:%SZ)\"/" "$mine/state.json"
  serves KILL; within 10 field state >/dev/null
}
# That is a service that was killed, and it goes on by itself only once in ten minutes. So it is switched on anew.
on_and_look() { iogrid-vpn off >/dev/null; look_in "${1:-0}"; iogrid-vpn on >/dev/null || iogrid-vpn status; }
is_still() { # <version>: it works as before
  check "$1 is still here, and on" runs "$1 on"
  local a; a=$(asks); [ -n "$a" ] || echo "      it has not answered" # the own address would be worse
  check "a website sees another address" isnt "$a" "$home"
}
refused() { # <what> <what the log says>
  check "$1: it says so" within 30 logged "$2"; is_still "$now"
}
looking() { # one line for each request, as fast as they come
  while [ ! -e build/stop ]; do
    a=$(asks 2); case "$a" in "$home") a=own;; "") a=none;; *) a=another;; esac
    echo "$(perl -MTime::HiRes=time -e 'printf "%.1f", time - $ARGV[0]' "$1") $a"
    dscacheutil -q host -a name "a$RANDOM.example.org" >/dev/null &
    sleep 0.1
  done
}
# What leaves the Mac past the VPN while it changes hands. The service itself has to find our server and another computer.
watch() {
  card=$(route -n get default | awk '/interface:/{print $2}')
  rm -f build/stop
  sudo tcpdump -n -l -i "$card" "host 1.1.1.1 or port 53 or port 853" >build/past.txt 2>build/tcpdump.txt &
  within 5 grep -q listening build/tcpdump.txt >/dev/null || echo "tcpdump does not begin"
  looking "$(perl -MTime::HiRes=time -e 'printf "%.2f", time')" >build/seen.txt &
}
unwatch() {
  sleep 3; touch build/stop; sleep 2; sudo pkill tcpdump; sleep 0.5
  echo "      a website saw: $(awk '$2 != was {printf "%s%s from %s s", (NR > 1 ? ", " : ""), $2, $1; was = $2} END {print ""}' build/seen.txt)"
  check "never the own address" is "$(grep -c own build/seen.txt)" 0
  # The service itself asks for our server, and for the page with which macOS looks for a network with a sign-in.
  grep -E '> 1\.1\.1\.1\.[0-9]+: (Flags|UDP)|\? ' build/past.txt | grep -v -E '\? (captive\.apple\.com|[a-z]+\.iogrid\.org)\. ' >build/left.txt
  check "and nothing has left past it, not even a name" is "$(wc -l <build/left.txt | tr -d ' ')" 0
  head -5 build/left.txt
}
build() { # <file> <folder> <-X ...>: for both kinds of Mac, as programs.sh does it
  local kind
  for kind in arm64 amd64; do
    CGO_ENABLED=0 GOARCH=$kind go build -trimpath -ldflags "$3" -o "build/$1-$kind" "$2" || exit 1
    codesign -f -s - -i io.iogrid.vpn "build/$1-$kind" 2>/dev/null
  done
}
ours() { # <version> [-X ...]: our program, as a release has it but for a faster clock, and where it looks
  build "$1" ./cmd/iogrid-vpn "-X main.version=$1 -X $its.signer=$key -X $its.versions=http://$here -X $its.pace=6s ${2:--X $its.team=$team -X $its.kit=$PWD/build/kit}"
}
list() { # <version>: the published one under this number. The VPN is not in it
  sed "s/^{\"version\":\"$published\"/{\"version\":\"$1\"/" build/iogridd.json >"build/www/v$1/iogridd.json"
  build/versions sign build/key "build/www/v$1/iogridd.json"
}
newest() { mkdir -p build/www/latest; cp "build/www/v$1/iogridd.json" build/www/latest/; }
pack() { # <version>: its package, the list of the version and our signature, where the service looks for them
  mkdir -p "build/www/v$1" build/iogridd.app/Contents/MacOS
  cp build/versions build/iogridd.app/Contents/MacOS/iogridd-statusbar
  plutil -create xml1 build/iogridd.app/Contents/Info.plist
  plutil -insert CFBundleIdentifier -string org.iogrid.statusbar build/iogridd.app/Contents/Info.plist
  plutil -insert CFBundleExecutable -string iogridd-statusbar build/iogridd.app/Contents/Info.plist
  plutil -insert CFBundleShortVersionString -string "$1" build/iogridd.app/Contents/Info.plist
  codesign -f -s - build/iogridd.app 2>/dev/null
  tar -czf build/app.tar.gz -C build iogridd.app
  make -C $made program package VERSION="$1" ARM64="$PWD/build/$1-arm64" AMD64="$PWD/build/$1-amd64" APPS="$PWD/build/app.tar.gz" >build/make.log 2>&1 ||
    { tail -n 30 build/make.log; exit 1; }
  cp $made/dist/iogrid-vpn.pkg "build/www/v$1/"; list "$1"
}
place() { build/versions serve $here build/www >>build/asked.txt 2>&1 & place=$!; } # of the versions
install() { sudo installer -pkg "$1" -target / >/dev/null || { tail -n 40 /var/log/install.log; exit 1; }; }

part "what is needed"
sw_vers; uname -m
brew install go >build/brew.log 2>&1 || tail -n 20 build/brew.log
home=$(asks); check "there is internet" test -n "$home"
go build -o build/versions ./test/versions && key=$(build/versions key build/key) || exit 1
rm -rf build/www; mkdir -p "build/www/v$published" build/kit; : >build/asked.txt
curl -fsSL --retry 3 -o "build/www/v$published/iogrid-vpn.pkg" "https://releases.iogrid.org/v$published/iogrid-vpn.pkg" || exit 1
curl -fsSL --retry 3 -o build/iogridd.json "https://releases.iogrid.org/v$published/iogridd.json" || exit 1
# What macOS says of a package that is ours, and there is our number at Apple.
pkgutil --check-signature "build/www/v$published/iogrid-vpn.pkg" >build/kit/says; team=$(sed -n 's/.*1\. Developer ID Installer: .* (\([A-Z0-9]*\))$/\1/p' build/kit/says)
check "the package that people have is signed" test -n "$team"
cat >build/kit/pkgutil <<'END'
#!/bin/sh
case $1 in --check-signature) exec cat "$(dirname "$0")/says" ;; esac
exec /usr/sbin/pkgutil "$@"
END
cat >build/kit/codesign <<'END'
#!/bin/sh
# The name that is asked for, without Apple and the team behind it.
name=$(echo "$3" | sed 's/^-R=\(identifier "[^"]*"\).*/\1/')
exec /usr/bin/codesign --verify --strict "-R=$name" "$4"
END
chmod 755 build/kit/pkgutil build/kit/codesign
left() { sudo find /Library /usr/local /private/var/run /private/var/log /private/var/db/receipts /Applications "$HOME/Library/LaunchAgents" "$HOME/Library/Logs" \
  -path '/Applications/Xcode*' -prune -o -path /Library/Developer -prune -o -iname '*iogrid*' -print 2>/dev/null; }
left >build/before.txt
ours 0.1.90; pack 0.1.90
# In the next packages that script is another one. codesign has not seen it, so it must not get anywhere.
cp $made/uninstall build/uninstall; echo 'echo "this is not our script"' >>$made/uninstall
for v in 0.1.91 0.1.92 0.1.95; do ours $v; pack $v; done
for v in 0.1.93:ends 0.1.94:hangs; do build "${v%:*}" ./test/versions "-X main.is=${v%:*} -X main.does=${v#*:}"; pack "${v%:*}"; done
# Ours, and as a service it ends after a while, each time.
cat >cmd/iogrid-vpn/ends.go <<'END'
package main

import (
	"os"
	"time"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		time.AfterFunc(15*time.Second, func() { os.Exit(1) })
	}
}
END
ours 0.1.96; rm cmd/iogrid-vpn/ends.go; pack 0.1.96; cp build/uninstall $made/uninstall
place

part "a package that people have, and what macOS itself says of it"
list "$published"; newest "$published"
ours 0.0.1 "-X $its.team=ABCDE12345"; ours 0.0.2 "-X $its.team=$team"
kind=$(uname -m | sed s/x86_64/amd64/)
mark; sudo "build/0.0.1-$kind" install; hash -r
check "a program of another team does not take it" within 60 logged "the package is not signed by us"
check "and is still here" runs "0.0.1 off"
cp "build/www/v$published/iogrid-vpn.pkg" build/whole.pkg
perl -e 'open F, "+<", $ARGV[0]; seek F, 9e6, 0; read F, $b, 1; seek F, 9e6, 0; print F chr(ord($b) ^ 1)' "build/www/v$published/iogrid-vpn.pkg"
check "one byte of it is another one" is "$(cmp -l build/whole.pkg "build/www/v$published/iogrid-vpn.pkg" | wc -l | tr -d ' ')" 1
sudo "build/0.0.2-$kind" install; look_in 0
check "so ours does not take it" within 60 logged "macOS says: Status: package is invalid (checksum did not verify)"
check "and is still here" runs "0.0.2 off"
rm "build/www/v$published/iogrid-vpn.pkg"; look_in 0
check "the version is out and its package is not yet" within 60 logged "$published: the place of the versions answers 404 for /v$published/iogrid-vpn.pkg"
mv build/whole.pkg "build/www/v$published/iogrid-vpn.pkg"; look_in 0
check "ours does" within 60 runs "$published off"
check "it stays" within 240 codesign --verify --strict "-R=anchor apple generic and certificate leaf[subject.OU] = \"$team\"" /Library/PrivilegedHelperTools/io.iogrid.vpn
sudo cat $journal; sudo iogrid-vpn uninstall --forget; check "uninstalled" is $? 0

part "a new one is installed by hand"
now=0.1.90; newest $now; install build/www/v$now/iogrid-vpn.pkg; hash -r
check "it runs" within 10 runs "$now off"
sign() { launchctl print "gui/$(id -u)/io.iogrid.statusbar" 2>/dev/null | awk '$1 == "pid" {print $3}'; }
check "and the sign" within 10 test -n "$(sleep 2; sign)"
: >build/asked.txt; check "it looks for the newest" within 20 grep -q latest build/asked.txt
sleep 5; check "has it, and takes nothing" is "$(sort -u build/asked.txt)" /latest/iogridd.json

part "a package with another one in it"
newest 0.1.91; mv build/www/v0.1.91/iogrid-vpn.pkg build/whole.pkg
cp build/www/v0.1.90/iogrid-vpn.pkg build/www/v0.1.91/; on_and_look; refused "an older one of ours" "0.1.91: there is another version in it: 0.1.90"
mkfile 90m build/www/v0.1.91/iogrid-vpn.pkg; on_and_look; refused "one without an end" "0.1.91: its package is too long"
mv -f build/whole.pkg build/www/v0.1.91/iogrid-vpn.pkg

part "a list that we have not signed"
cp build/www/v0.1.91/iogridd.json.sig build/right.sig
build/versions key build/other >/dev/null; build/versions sign build/other build/www/v0.1.91/iogridd.json
on_and_look; refused "with another key" "0.1.91: its list is not signed by us"
rm build/www/v0.1.91/iogridd.json.sig; on_and_look; refused "not yet signed" "answers 404 for /v0.1.91/iogridd.json.sig"

part "an older version"
newest "$published"; : >build/asked.txt; on_and_look; check "it has looked" within 20 grep -q latest build/asked.txt
sleep 3; check "the newest is older than this one: nothing more is asked" not grep -q "/v" build/asked.txt; is_still $now
newest 0.1.91; cp build/www/v0.1.91/iogridd.json build/right.json
cp "build/www/v$published/iogridd.json" "build/www/v$published/iogridd.json.sig" build/www/v0.1.91/
on_and_look; refused "an older list of ours, under a new address" "0.1.91: its list is that of $published"
cp build/right.json build/www/v0.1.91/iogridd.json; cp build/right.sig build/www/v0.1.91/iogridd.json.sig

part "a package of another team"
cp build/kit/says build/says; sed "s/$team/ABCDE12345/" build/says >build/kit/says
on_and_look; refused "signed and accepted by Apple, but not ours" "0.1.91: the package is not signed by us"
cp build/says build/kit/says

part "no internet"
kill $place; on_and_look; refused "nobody answers" "the place of the versions does not answer"
touch build/www/cut; place; mark; refused "the line breaks in the middle" "0.1.91: the place of the versions does not answer"
newest $now; rm build/www/cut

part "a new version that does not start"
newest 0.1.93; on_and_look 15; watch
check "it was given the service" within 30 logged "0.1.90: 0.1.93 takes over"
check "the old one is back" within 60 logged "0.1.93 did not work here, so 0.1.90 goes on"
check "and on" within 60 runs "$now on"; unwatch; is_still $now
sleep 10; check "the next try is not today" is "$(sudo grep -c '0.1.90: 0.1.93 takes over' $journal)" 1

part "a new version that says nothing"
newest 0.1.94; on_and_look 15; watch
check "it was given the service" within 30 logged "0.1.90: 0.1.94 takes over"
check "the old one is back" within 90 logged "0.1.94 did not work here, so 0.1.90 goes on"
check "and on" within 60 runs "$now on"; unwatch; is_still $now

part "a new version that works, and ends after a while, each time"
newest 0.1.96; on_and_look 15; watch
check "it was given the service" within 30 logged "0.1.90: 0.1.96 takes over"
check "it works" within 12 runs "0.1.96 on"
check "the old one is back" within 60 logged "0.1.96 did not work here, so 0.1.90 goes on"
check "and on" within 60 runs "$now on"; unwatch; is_still $now
check "it is the one that the system starts" is "$(/Library/PrivilegedHelperTools/io.iogrid.vpn version)" $now
sleep 30; check "the next try is not today" is "$(sudo grep -c '0.1.90: 0.1.96 takes over' $journal)" 1; check "it stays" runs "$now on"

part "the disk is full"
newest 0.1.91; iogrid-vpn off; serves STOP
# The folder of the service gets a small disk of its own.
mkdir -p build/full; hdiutil create -quiet -size 260m -fs HFS+ -volname full build/full.dmg && sudo hdiutil attach build/full.dmg -quiet -nobrowse -owners on -mountpoint build/full
sudo cp -p "$mine/state.json" build/full/; sudo hdiutil detach -quiet build/full
sudo hdiutil attach build/full.dmg -quiet -nobrowse -owners on -mountpoint "$mine"; df -m "$mine" | tail -1
serves KILL; within 10 field state >/dev/null
sudo mkfile 80m "$mine/something"; on_and_look; refused "there is no room for it" "0.1.91: the disk is full"
touch build/www/slow; sudo rm "$mine/something"; on_and_look
check "there is room, and it begins" within 30 sudo test -s "$mine/update/iogrid-vpn.pkg"
sudo dd if=/dev/zero of="$mine/something" bs=1m 2>/dev/null; df -m "$mine" | tail -1
refused "the disk is full in the middle of it" "no space left on device"
check "what had come is gone" within 5 not sudo test -e "$mine/update"
newest $now; rm build/www/slow; iogrid-vpn off; check "it goes off on a full disk" runs "$now off"
serves STOP; sudo hdiutil detach -quiet -force "$mine"; serves KILL
check "the disk is its own again, and it runs" within 10 runs "$now off"

# macOS removes no file that is locked, also for root, and here is one in the app. (Its rm unlocks it first, so that one
# proves nothing.) And a link to one that is not ours.
lock() {
  sudo touch $app/Contents/locked; sudo chflags uchg $app/Contents/locked
  check "a file in the app is locked, also for root" not sudo perl -e 'exit !unlink shift' $app/Contents/locked
  [ -e build/far ] || touch build/far; chflags uchg build/far; sudo ln -s "$PWD/build/far" $app/Contents/far
}
far_is_locked() { check "what a link in the app leads to is still locked" is "$(stat -f %Sf build/far)" uchg; }
# The power goes: everything ends in the same moment, and what the firewall had is gone. A real restart would end this
# trial, so the run of the system gets another name in what the service has written.
power() {
  serves STOP; sudo pkill -9 -f 'io.iogrid.vpn guard'
  # It stands still, so it hears nothing of that, and macOS does not start another one.
  sudo launchctl bootout system/io.iogrid.vpn 2>/dev/null & sleep 1; serves KILL
  within 30 not sudo launchctl print system/io.iogrid.vpn >/dev/null 2>&1
  sudo pfctl -q -a com.apple/iogrid-vpn -F all 2>/dev/null
  for file in state.json update/handover.json; do sudo sed -i '' -E 's/"boot":"[^"]*"/"boot":"the one before"/' "$mine/$file" 2>/dev/null; done
  sudo launchctl bootstrap system /Library/LaunchDaemons/io.iogrid.vpn.plist
}
after_it() {
  check "the old one runs, and is off as after every restart" within 20 runs "$now off"
  check "this Mac has its own internet" is "$(asks)" "$home"
  check "nothing of the new one is left" within 5 not sudo test -e "$mine/update"
  iogrid-vpn on >/dev/null; is_still $now
}
part "the power goes while the package comes"
newest 0.1.91; touch build/www/slow; on_and_look
check "it begins" within 30 sudo test -s "$mine/update/iogrid-vpn.pkg"
newest $now; power; after_it; rm build/www/slow

part "the power goes while the new one shows that it works"
newest 0.1.91; on_and_look; check "the new one answers" within 40 runs "0.1.91 on"
check "and is not in its place yet" is "$(/Library/PrivilegedHelperTools/io.iogrid.vpn version)" $now
newest $now; power; after_it

part "the next version, with the VPN off"
lock; iogrid-vpn off; was=$(sign); rm -f build/stop
while [ ! -e build/stop ]; do echo "$(field state) $(perl -MTime::HiRes=time -e 'printf "%.2f", time')"; done >>build/away.txt &
newest 0.1.91; look_in 5; sleep 3; : >build/away.txt
check "it takes over" within 240 logged "0.1.91 has taken over from 0.1.90"
now=0.1.91; touch build/stop; awk '$1 == "off" {if (last && $2 - last > most) most = $2 - last; last = $2; n++} END {printf "      %d answers, and %.2f s at most between two\n", n, most}' build/away.txt
check "it is off, as before" runs "$now off"; check "this Mac has its own internet" is "$(asks)" "$home"
check "it is the one that the system starts" is "$(/Library/PrivilegedHelperTools/io.iogrid.vpn version)" $now
check "only the system can change it" is "$(stat -f %Su:%Sg:%Lp /Library/PrivilegedHelperTools/io.iogrid.vpn)" root:wheel:755
sleep 3; check "the app came with it" is "$(plutil -extract CFBundleShortVersionString raw $app/Contents/Info.plist)" $now
check "and runs" isnt "$(sign)" "$was"; check "with what it is signed with" codesign --verify --strict $app
check "the script that takes it away is ours, and not the other one in the package" sudo cmp build/uninstall "$mine/uninstall"
check "nothing lies around" is "$(sudo ls -A "$mine" | tr '\n' ' ')" "state.json uninstall "; far_is_locked
iogrid-vpn on >/dev/null; is_still $now; iogrid-vpn off; check "and off" is "$(asks)" "$home"

part "the next version, with the VPN on"
newest 0.1.92; on_and_look 15; place_was=$(field place); watch
check "it takes over" within 240 logged "0.1.92 has taken over from 0.1.91"
now=0.1.92; unwatch; is_still $now; check "at the same place" is "$(field place)" "$place_was"
check "nothing lies around" within 5 not sudo test -e "$mine/update"
sleep 15; check "it looks again, and stays" runs "$now on"
serves KILL; check "killed, it is still the new one" within 20 runs "$now on"

part "beside the whole ioGrid"
says() { printf '{"say":"a line"}\n{"ok":true,"machine":{"version":"%s","reached":true,"up":%s}}\n' "$1" "$2" >build/whole.json; }
says $now 9000; sudo mkdir -p "$run"; sudo build/versions whole "$run/iogridd.sock" build/whole.json >build/whole.txt 2>&1 &
sleep 1; sudo touch $whole; sleep 5; newest 0.1.95; : >build/asked.txt; on_and_look
check "it asks that one" within 20 grep -q status build/whole.txt; sleep 10
check "which has no newer one: nothing is asked of us" is "$(cat build/asked.txt)" ""
says 0.1.95 300; check "it has only begun: the VPN waits" within 20 logged "the whole ioGrid has only begun"; is_still $now
says 0.1.95 900; check "it has shown that it works: the VPN follows" within 240 logged "0.1.95 has taken over from 0.1.92"
now=0.1.95; is_still $now; check "the newest was never asked for" not grep -q latest build/asked.txt
sudo rm $whole; sudo pkill -f 'versions whole'; sudo rm -rf "/Library/Application Support/iogrid"

part "uninstall"
sudo cat $journal >build/service.log; lock
sudo "$mine/uninstall" --forget; check "uninstalled" is $? 0; kill $place
left >build/after.txt; check "no file is left" diff build/before.txt build/after.txt; far_is_locked
check "no process is left" not pgrep -f io.iogrid.vpn
check "the own address" is "$(asks)" "$home"

part "what the service has said"
cat build/service.log

part "$bad wrong"
echo "$bad wrong" >build/result.txt
[ "$bad" = 0 ]
