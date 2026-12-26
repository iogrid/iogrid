#!/bin/bash
# On a Mac: the whole device, as in the order of a demo, against a stand-in for the relay and the
# visitor. bash try.sh; the results are in build/. No key; of the network only two STUN servers, for the direct way.
# Made by: bash kit.sh --try <folder>
# In an order: bash try.sh || true. A command that ends red brings no results back.
# bash try.sh prepare: only what has to be right before a phone starts: compile, link, cover. Then: bash try.sh go
# NEW_PHONE=1 bash try.sh go: the second run is with a phone that never ran. The simulated iPhone of the first run is deleted
# for it, with all that is in it, so only for a machine that is thrown away.
# ERASED=1: it is with a phone that was erased and never ran since. simctl says of it that it ran before.
# QUICK=1: without the step before the phone; compiler and covers have to be right already.
# PARTS="place upper_edge": the first run tries only these parts of the trial. PARTS_AGAIN: the second one.
# ONCE=1: there is no second run. OWN=1: but one with the app in own.app.tar.gz.
# HALF=1: it begins with a phone that ran before and has no list of its programs, as after a first start that was cut short.
# SHEETS="page share:4,5": of the choosers of iOS only these, and of the second only these taps.
# UPRIGHT="edges honest": before all of it one more run with these parts and an app that names upright positions only.
# OWN_FIRST=1: and before that one the run with the app in own.app.tar.gz.
cd "$(dirname "$0")" || exit 1
export TRY_ON_MAC=1

prepare() {
  rm -rf build work
  mkdir -p build/again work/probe/Probe.app
  { sw_vers; xcodebuild -version; sysctl hw.ncpu hw.memsize; uptime; xcrun simctl list devices available --json; } > build/machine.txt 2>&1
  if [ -z "${QUICK:-}" ]; then
    # The product's own call makes our programs, with its flags: compiled and linked.
    ./phone.test -test.v -test.run '^TestCompileOnMac$' 2>&1 | tee build/ours.txt
    [ "${PIPESTATUS[0]}" = 0 ] || return 1
  fi
  # The probe is built without a signature, as many apps come: the device has to repair its keychain.
  xcrun --sdk iphonesimulator swiftc -O -parse-as-library -target arm64-apple-ios17.0-simulator \
    -module-cache-path work/modules probe/Probe.swift -o work/probe/Probe.app/Probe 2> build/probe.txt || { grep -E 'error:|", referenced from:|^ld: ' build/probe.txt; return 1; }
  cp probe/Info.plist work/probe/Probe.app/
  ditto -c -k --keepParent work/probe/Probe.app work/app.zip || return 1
  # The same app, but its list of positions has no Landscape in it.
  mkdir -p work/upright && cp -R work/probe/Probe.app work/upright/ && sed '/Landscape/d' probe/Info.plist > work/upright/Probe.app/Info.plist || return 1
  ditto -c -k --keepParent work/upright/Probe.app work/upright.zip || return 1
  [ -z "${QUICK:-}" ] || return 0
  ./phone.test -test.v -test.run '^TestCoverOnMac$' 2>&1 | tee build/covers.txt
  local code="${PIPESTATUS[0]}"
  echo "covers after they were taken away: $(uncover)" | tee -a build/covers.txt # the demo has to do it by itself
  return "$code"
}

# uncover takes the covers away. No phone may run.
uncover() {
  mount | sed -n 's/^.* on \(.*RuntimeRoot.*\) (tmpfs.*$/\1/p' | while IFS= read -r folder; do sudo -n umount -f "$folder" < /dev/null; done
  mount | grep -c 'RuntimeRoot.*(tmpfs'
}

[ "${1:-}" = go ] || prepare || exit 1
[ "${1:-}" != prepare ] || exit 0
wrong=0

# What the machine does meanwhile: a line every few seconds with the programs that take most of it.
busy() {
  while :; do
    top -l 2 -s 2 -n 6 -o cpu -stats cpu,command | awk -v now="$(date +%H:%M:%S)" '
      /^Processes:/ { n++ } n < 2 { next } /^CPU usage/ { idle = $7 } /^%CPU/ { f = 1; next } f { line = line "  " $1 " " $2 }
      END { print now, "idle", idle line }'
    sleep 1
  done
}
busy > build/busy.txt 2>&1 &
looking=$!
trap 'kill "$looking"' EXIT

# new_phone deletes the phone of the first run and makes one like it. What simctl says of an erased and of a new one is kept.
new_phone() {
  local udid name
  udid="$(sed -n 's/^phone //p' build/closed.txt)"
  name="$(sed -n 's/^demo + *[0-9]*s \(iPhone .*\) is on: .*/\1/p' build/log.txt | head -n 1)"
  [ -n "$udid" ] && [ -n "$name" ] || return 1
  xcrun simctl list devices available --json
  xcrun simctl erase "$udid" && xcrun simctl list devices available --json
  xcrun simctl delete "$udid" && xcrun simctl create "$name" "$name" && xcrun simctl list devices available --json
}

if [ -n "${HALF:-}" ]; then
  half="$(xcrun simctl list devices available | sed -n 's/^ *iPhone 17 (\([0-9A-Z-]*\)) .*$/\1/p' | tail -n 1)"
  { xcrun simctl boot "$half"; sleep 5; xcrun simctl shutdown "$half"; xcrun simctl erase "$half"; xcrun simctl list devices available --json; } > build/half.txt 2>&1
fi
# The app of this repository, built for the simulator (mobile/ios/scripts/build-for-simulator.sh).
own() {
  xcrun simctl shutdown all
  mkdir -p work/own build/own && tar -xzf own.app.tar.gz -C work/own && ditto -c -k --keepParent work/own/*.app work/own.zip
  TRY=own ./try work/own.zip build/own bash demo/run.sh 2>&1 | tee build/log-own.txt
  [ "${PIPESTATUS[0]}" = 0 ] || wrong=1
}
if [ -n "${OWN_FIRST:-}" ]; then own; xcrun simctl shutdown all; fi
if [ -n "${UPRIGHT:-}" ]; then
  mkdir -p build/upright
  TRY=upright PARTS="$UPRIGHT" ./try work/upright.zip build/upright bash demo/run.sh 2>&1 | tee build/log-upright.txt
  [ "${PIPESTATUS[0]}" = 0 ] || wrong=1
  xcrun simctl shutdown all
fi
./try work/app.zip build bash demo/run.sh 2>&1 | tee build/log.txt
[ "${PIPESTATUS[0]}" = 0 ] || wrong=1
xcrun simctl shutdown all
if ! grep -q 'the visitor has the phone' build/log.txt; then
  # At least what needs no screen program.
  TRY_APP="$PWD/work/app.zip" ./phone.test -test.v -test.run '^TestOnMac$' -test.timeout 15m 2>&1 | tee build/phone.txt
fi
if grep -q 'the visitor has the phone' build/log.txt && [ -z "${ONCE:-}" ]; then
  # Once more, with new covers.
  cp build/closed.txt build/memory.txt build/again/ 2> /dev/null
  uncover
  if [ -n "${ERASED:-}" ]; then xcrun simctl erase "$(sed -n 's/^phone //p' build/closed.txt)" || wrong=1; fi
  if [ -n "${NEW_PHONE:-}" ]; then new_phone > build/again/new-phone.txt 2>&1 || { echo "try: WRONG: there is no new phone"; wrong=1; }; fi
  TRY=start PARTS="${PARTS_AGAIN:-}" ./try work/app.zip build/again bash demo/run.sh 2>&1 | tee build/log-again.txt
  [ "${PIPESTATUS[0]}" = 0 ] || wrong=1
fi
if grep -q 'the visitor has the phone' build/log.txt && [ -f own.app.tar.gz ] && { [ -z "${ONCE:-}" ] || [ -n "${OWN:-}" ]; }; then
  own
fi
# An order returns 50 files at most: what was said stays as it is, and all the rest, as the pictures, goes into one.
find build -type f ! -name results.json ! -name 'log*.txt' ! -name machine.txt ! -name closed.txt | zip -q -m -@ work/pictures.zip && mv work/pictures.zip build/
exit "$wrong"
