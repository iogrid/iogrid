#!/bin/bash
# On a Mac: the whole device, as in the order of a demo, against a stand-in for the relay and the
# visitor. bash try.sh; the results are in build/. No key, no network. Made by: bash kit.sh --try <folder>
# In an order: bash try.sh || true. A command that ends red brings no results back.
cd "$(dirname "$0")" || exit 1
rm -rf build work
mkdir -p build/again work/probe/Probe.app
{ sw_vers; xcodebuild -version; sysctl hw.ncpu hw.memsize; uptime; } > build/machine.txt 2>&1
wrong=0

# First everything that the compiler has against our Swift, of all files at once. The caches are its
# own, so that the device compiles as on a new machine.
types() { # <sdk> <options and file...>
  local from=$SECONDS sdk="$1" code
  shift
  echo "== $*"
  xcrun --sdk "$sdk" swiftc -typecheck -module-cache-path work/modules "$@" 2>&1
  code=$?
  echo "== exit $code, $((SECONDS - from)) s"
  return "$code"
}
types macosx demo/screen.swift > build/types.txt || wrong=1
types iphonesimulator -target arm64-apple-ios17.0-simulator demo/letters.swift >> build/types.txt || wrong=1
types iphonesimulator -parse-as-library -target arm64-apple-ios17.0-simulator probe/Probe.swift >> build/types.txt || wrong=1
{ echo "== sign.m"; xcrun --sdk iphonesimulator clang -fsyntax-only -Wall -fobjc-arc -target arm64-apple-ios17.0-simulator demo/sign.m; echo "== exit $?"; } >> build/types.txt 2>&1
grep -E '^(==|[^ ]+: error:)' build/types.txt

# The probe is built without a signature, as many apps come: the device has to repair its keychain.
xcrun --sdk iphonesimulator swiftc -O -parse-as-library -target arm64-apple-ios17.0-simulator \
  -module-cache-path work/modules probe/Probe.swift -o work/probe/Probe.app/Probe 2> build/probe.txt || { cat build/probe.txt; exit 1; }
cp probe/Info.plist work/probe/Probe.app/
ditto -c -k --keepParent work/probe/Probe.app work/app.zip || exit 1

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

# The image of the machine has a phone that was started once, when all programs of iOS were still there. So the covers of the
# demo before are taken away, and it starts without a demo.
as_in_the_image() {
  xcrun simctl shutdown all
  mount | sed -n 's/^.* on \(.*RuntimeRoot.*\) (tmpfs.*$/\1/p' | while IFS= read -r folder; do sudo -n umount -f "$folder" < /dev/null; done
  mount | grep -c 'RuntimeRoot.*(tmpfs'
  local udid
  udid="$(sed -n 's/^phone //p' build/closed.txt)"
  xcrun simctl boot "$udid" && xcrun simctl bootstatus "$udid" -b | tail -n 1
  sleep 5
  xcrun simctl shutdown all
}

./try work/app.zip build bash demo/run.sh 2>&1 | tee build/log.txt
[ "${PIPESTATUS[0]}" = 0 ] || wrong=1
xcrun simctl shutdown all
if grep -q 'the visitor has the phone' build/log.txt; then
  # Once more with a phone that was started before, as in an image of the machine that is prepared.
  cp build/closed.txt build/memory.txt build/again/ 2> /dev/null
  as_in_the_image > build/again/image.txt 2>&1
  TRY=start ./try work/app.zip build/again bash demo/run.sh 2>&1 | tee build/log-again.txt
  [ "${PIPESTATUS[0]}" = 0 ] || wrong=1
  if [ -f own.app.tar.gz ]; then
    # The app of this repository, built for the simulator (mobile/ios/scripts/build-for-simulator.sh).
    xcrun simctl shutdown all
    mkdir -p work/own build/own && tar -xzf own.app.tar.gz -C work/own && ditto -c -k --keepParent work/own/*.app work/own.zip
    TRY=own ./try work/own.zip build/own bash demo/run.sh 2>&1 | tee build/log-own.txt
    [ "${PIPESTATUS[0]}" = 0 ] || wrong=1
  fi
else
  # Then at least what needs no screen program.
  TRY_APP="$PWD/work/app.zip" ./phone.test -test.v -test.run '^TestOnMac$' -test.timeout 15m 2>&1 | tee build/phone.txt
fi
exit "$wrong"
