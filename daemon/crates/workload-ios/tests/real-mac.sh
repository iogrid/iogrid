#!/bin/bash
# The programs of customers on a real Mac (real_mac.rs): one command, about ten minutes, and its last line says
# how it went. The Mac has iogridd as a service, with Android phones switched on and their image made.
#
#   real-mac.sh             builds the test with cargo, for an administrator of the Mac
#   real-mac.sh <program>   takes one that was built elsewhere: cargo test --test real_mac --no-run
#
# It hurts nobody who uses the Mac: it pauses the service, so that nothing new comes, and waits until the
# builds and phones that run have ended. Only then it stops the service and makes the trial, and afterwards all
# is as before. If somebody still works after WAIT_MINUTES (30), it changes nothing and ends with 75.
set -uo pipefail
cd "$(dirname "$0")" || exit 2

label=org.iogrid.daemon
plist=/Library/LaunchDaemons/$label.plist
account=_iogrid
iogridd=/usr/local/bin/iogridd
tart=/usr/local/libexec/iogrid/tart.app/Contents/MacOS/tart
wait_minutes=${WAIT_MINUTES:-30}
paused='' stopped='' copy='' said=''

may() { if [ "$(id -u)" = 0 ]; then "$@"; else sudo "$@"; fi; }
end() { echo "REAL MAC: $2"; exit "$1"; }
# Is there no machine of a build, a phone or a program, and none of an image in the making? Who cannot look
# must not take that for a yes.
is_free() {
  local there
  there=$(may ls "$state/tart/vms") || end 2 "did not run: nobody can see what runs on this Mac"
  ! grep -qE '^iogridd-(ios-|android-|making)' <<< "$there"
}

as_before() {
  if [ -n "$copy" ]; then may rm -f "$copy"; fi
  if [ -n "$said" ]; then rm -f "$said"; fi
  if [ -n "$stopped" ]; then
    stopped=''
    for _ in $(seq 60); do
      if may launchctl bootstrap system "$plist" 2> /dev/null; then break; fi
      if may launchctl print "system/$label" > /dev/null 2>&1; then break; fi
      sleep 1
    done
    may launchctl print "system/$label" > /dev/null 2>&1 ||
      echo "The service does not run. Start it: sudo launchctl bootstrap system $plist"
  fi
  if [ -n "$paused" ]; then
    paused=''
    for _ in $(seq 60); do
      if "$iogridd" resume > /dev/null 2>&1; then return; fi
      sleep 1
    done
    echo "The service is still paused. Let it go on: iogridd resume"
  fi
}
trap as_before EXIT
trap 'exit 130' INT TERM

[ "$(uname -sm)" = "Darwin arm64" ] || end 2 "did not run: this is no Mac with Apple silicon"
if [ ! -e "$plist" ] || [ ! -x "$iogridd" ]; then end 2 "did not run: iogridd is no service on this Mac"; fi
state=$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:IOGRID_STATE_DIR' "$plist") ||
  end 2 "did not run: the service names no folder"
"$iogridd" ios-image list | grep -q 'iogrid-android:1' ||
  end 2 "did not run: this Mac has no image for Android phones"

program=${1:-}
if [ -z "$program" ]; then
  echo "Building the test"
  built=$(cd ../../.. && cargo test --locked -p iogrid-workload-ios --test real_mac --no-run 2>&1) ||
    { echo "$built" | tail -n 40; end 2 "did not run: the test cannot be built"; }
  program=$(sed -n 's/^ *Executable .*(\(.*\))$/\1/p' <<< "$built" | tail -n 1)
  case "$program" in /*) ;; *) program=../../../$program ;; esac
fi
[ -f "$program" ] || end 2 "did not run: there is no program $program"

device=$(route -n get default | awk '/interface:/ {print $2}')
router=$(route -n get default | awk '/gateway:/ {print $2}')
address=$(ipconfig getifaddr "$device") || end 2 "did not run: this Mac has no address"

may true || end 2 "did not run: only an administrator can stop the service"
if ! may test -e "$state/paused"; then
  paused=yes
  "$iogridd" pause || end 2 "did not run: the service cannot be paused"
fi
SECONDS=0
until is_free; do
  if [ "$SECONDS" -ge $((wait_minutes * 60)) ]; then end 75 "did not run: somebody uses this Mac"; fi
  echo "Somebody uses this Mac. Waiting for the end"
  sleep 30
done
stopped=yes
may launchctl bootout "system/$label"
SECONDS=0
while may launchctl print "system/$label" > /dev/null 2>&1; do
  if [ "$SECONDS" -ge 120 ]; then end 2 "did not run: the service does not stop"; fi
  sleep 1
done
is_free || end 75 "did not run: somebody uses this Mac"

# The account of the service reads nothing in the home of somebody else.
copy=$state/real-mac-trial
may install -o "$account" -m 500 "$program" "$copy" || end 2 "did not run: no copy of the test"
said=$(mktemp) || exit 2
cd / || exit 2
sudo -u "$account" env HOME="$state" REAL_MAC_STATE="$state" REAL_MAC_TART="$tart" \
  REAL_MAC_ADDRESS="$address" REAL_MAC_ROUTER="$router" \
  "$copy" --ignored --exact programs_run_on_this_mac --nocapture 2>&1 | tee "$said"
code=${PIPESTATUS[0]}
good=$(grep -c '^GOOD ' "$said")
bad=$(grep -c '^BAD ' "$said")
as_before
if [ "$code" = 0 ] && [ "$bad" = 0 ] && [ "$good" -gt 0 ]; then end 0 "all $good looks are good"; fi
end 1 "NOT good: $bad of $((good + bad)) looks are bad, and the test ended with $code"
