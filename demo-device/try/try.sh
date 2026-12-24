#!/bin/bash
# On a Mac: the whole device, as in the order of a demo, against a stand-in for the relay and the
# visitor. bash try.sh; the results are in build/. No key, no network. Made by: bash kit.sh --try <folder>
cd "$(dirname "$0")" || exit 1
rm -rf build work
mkdir -p build/again work/probe/Probe.app
{ sw_vers; xcodebuild -version; sysctl hw.ncpu hw.memsize; uptime; } > build/machine.txt 2>&1

# The probe is built without a signature, as many apps come: the device has to repair its keychain.
xcrun -sdk iphonesimulator swiftc -O -parse-as-library -target arm64-apple-ios17.0-simulator \
  probe/Probe.swift -o work/probe/Probe.app/Probe 2> build/probe.txt || { cat build/probe.txt; exit 1; }
cp probe/Info.plist work/probe/Probe.app/
ditto -c -k --keepParent work/probe/Probe.app work/app.zip || exit 1

./try work/app.zip build bash demo/run.sh 2>&1 | tee build/log.txt
wrong="${PIPESTATUS[0]}"
# Once more with a phone that was started before, as in an image of the machine that is prepared.
xcrun simctl shutdown all
TRY=start ./try work/app.zip build/again bash demo/run.sh 2>&1 | tee build/log-again.txt
[ "${PIPESTATUS[0]}" = 0 ] || wrong=1
exit "$wrong"
