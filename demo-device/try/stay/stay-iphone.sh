#!/bin/bash
# On a Mac, in the machine of an iOS order, as its command: bash stay.sh. The results are in out/. No key, no address of ours.
# Made by: bash kit.sh --stay <folder>
# All that is in the simulated iPhone of the machine is taken away for it, so only for a machine that is thrown away.
# env SHORT=1 bash stay.sh: three openings only, about 5 minutes.
# env SHORT=zone bash stay.sh: only that the phone has the time zone of its visitor, about 3 minutes.
# env WHOLE=1 bash stay.sh: the phone of its owner, with two apps and its home screen, about 8 minutes.
# env WHOLE=1 SHORT=pauses bash stay.sh: used and paused three times in a row, then off by itself twice, about 10 minutes.
# env WHOLE=1 WEB=1 bash stay.sh: only its browser: a web page by a link, and a long address that is pasted, about 3 minutes.
# env WHOLE=1 SHORT=bare bash stay.sh: a phone without any app, the first one that comes and goes, about 6 minutes. With WEB=1 also its browser.
# env WHOLE=1 SHORT=settings bash stay.sh: only whether the settings of an app that he does not open stay as they are, about 4 minutes.
# env WHOLE=1 SHORT=sizes SIZES="normal tablet normal" bash stay.sh: a phone that comes back in another size, about 10 minutes. Without SIZES all of them.
# env WHOLE=1 SHORT=agent bash stay.sh: a program uses it with our tool "iogrid phone", about 6 minutes. With WEB=1 also a web page.
# A phone.data beside it (from the results of this on another Mac) is the first phone that is opened.
cd "$(dirname "$0")" || exit 1
mkdir -p out build work

# apps makes the test app in its two versions, and one that nobody has signed, which has no shared folder.
apps() {
  local name
  for name in keeper keeper-2 keeper-unsigned; do
    mkdir -p "work/$name/Keeper.app"
    cp keeper/Info.plist "work/$name/Keeper.app/"
  done
  plutil -replace CFBundleVersion -string 2 work/keeper-2/Keeper.app/Info.plist || return 1
  compile work/keeper/Keeper.app/Keeper -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __entitlements -Xlinker keeper/rights.plist || return 1
  cp work/keeper/Keeper.app/Keeper work/keeper-2/Keeper.app/Keeper
  compile work/keeper-unsigned/Keeper.app/Keeper || return 1
  codesign --force --sign - --timestamp=none work/keeper/Keeper.app && codesign --force --sign - --timestamp=none work/keeper-2/Keeper.app || return 1
  # The second app of a whole phone: the same under another name.
  mkdir -p work/second && cp -R work/keeper/Keeper.app work/second/ || return 1
  plutil -replace CFBundleIdentifier -string io.iogrid.second work/second/Keeper.app/Info.plist && plutil -replace CFBundleName -string Second work/second/Keeper.app/Info.plist || return 1
  codesign --force --sign - --timestamp=none work/second/Keeper.app || return 1
  for name in keeper keeper-2 keeper-unsigned second; do
    ditto -c -k --keepParent "work/$name/Keeper.app" "$name.zip" || return 1
  done
}
compile() { # <program> <more for the compiler...>
  local program=$1
  shift
  xcrun --sdk iphonesimulator swiftc -O -parse-as-library -target arm64-apple-ios17.0-simulator -module-cache-path work/modules "$@" keeper/Keeper.swift -o "$program"
}

{
  echo "machine: macOS $(sw_vers -productVersion), $(xcodebuild -version | tr '\n' ' '), $(sysctl -n hw.ncpu) processors, $(($(sysctl -n hw.memsize) / 1048576)) MB"
  ls -l phone.data 2> /dev/null
  if apps; then
    ./stay . out bash demo/run.sh
    echo "stay: exit $?"
  else
    echo "BAD  the test app could not be built"
  fi
} 2>&1 | tee out/log.txt
cp build/closed.txt out/ 2> /dev/null
[ ! -d out/pictures ] || (cd out && zip -q -r -m pictures.zip pictures) # an order returns 50 files at most
echo "=== the cases"
grep -E '^(GOOD|BAD )' out/log.txt
tail -2 out/log.txt
grep '^ALL ' out/log.txt
exit 0 # results come back only from an order that ends so
