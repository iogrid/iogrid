#!/usr/bin/env bash
# Tests and builds the app on a Mac with Apple silicon, Xcode 26 and Go or Homebrew. No account at Apple and no secret.
#
#   bash scripts/build.sh pictures [scene[:place[:language]]...]
#                                                 for the simulator, and takes a picture of every scene (App/IoGridApp.swift)
#   COMMIT=<40 letters> bash scripts/build.sh phone
#                                                 for an iPhone, without a signature, and packs what whoever signs it
#                                                 needs: build/to-sign (docs/how-to/sign-ad-hoc.md)
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
export LANG=en_US.UTF-8 HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1
what=${1:-pictures}
shift || true
start=$SECONDS
part() { echo "== $1: $((SECONDS - start)) s"; start=$SECONDS; }
rm -rf build && mkdir -p build

case $what in
pictures) kind=iphonesimulator oldest=mios-simulator-version-min destination="generic/platform=iOS Simulator" sign=() ;;
phone)
  kind=iphoneos oldest=miphoneos-version-min destination="generic/platform=iOS" sign=(CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO CODE_SIGN_IDENTITY=)
  [[ "${COMMIT:-}" =~ ^[0-9a-f]{40}$ ]] || { echo "COMMIT has to name the commit"; exit 2; }
  ;;
*) sed -n 2,9p "$0"; exit 2 ;;
esac
out=$PWD/build/xcode/Build/Products/Release-$kind
number=$(date -u +%Y%m%d.%H%M)

# Beside each other: the simulator starts, WireGuard (Go) is built, the tests run.
if [ "$what" = pictures ]; then
  phone=$(xcrun simctl list devices available --json | python3 -c "
import json, sys
all = [d for some in json.load(sys.stdin)[\"devices\"].values() for d in some if \"iPhone\" in d[\"name\"]]
print(([d for d in all if d[\"name\"].endswith(\"Pro\")] or all)[-1][\"udid\"])")
  xcrun simctl bootstatus "$phone" -b >build/simulator.log 2>&1 &
  boot=$!
fi
{
  command -v go || brew install go
  (cd engine && go env GOVERSION)
  make -C ../ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo ENGINE="$PWD/engine" PLATFORM_NAME=$kind ARCHS=arm64 \
    DEPLOYMENT_TARGET_CLANG_FLAG_NAME=$oldest DEPLOYMENT_TARGET_CLANG_ENV_NAME=IPHONEOS_DEPLOYMENT_TARGET IPHONEOS_DEPLOYMENT_TARGET=18.0 \
    CONFIGURATION_BUILD_DIR="$out" CONFIGURATION_TEMP_DIR="$PWD/build/wireguard"
} >build/wireguard.log 2>&1 &
wireguard=$!
tests=(Shared/*.swift Common/Seen.swift App/Identity.swift App/Shop.swift App/Session.swift Tunnel/Ending.swift tests/main.swift)
xcrun --sdk macosx swiftc -o build/test "${tests[@]}"
build/test tests/answers
part "tests"
wait $wireguard || { tail -n 30 build/wireguard.log; exit 1; }
part "WireGuard"
xcodebuild build -project ioGrid.xcodeproj -scheme iogrid -configuration Release -sdk $kind -destination "$destination" \
  -derivedDataPath build/xcode ARCHS=arm64 CURRENT_PROJECT_VERSION="$number" ${sign[@]+"${sign[@]}"} >build/xcode.log 2>&1 ||
  { grep -E "error:|FAILED" build/xcode.log | sort -u | head -n 60 || true; tail -n 5 build/xcode.log; exit 1; }
grep -E "warning:" build/xcode.log | grep -v "/vendor/" | sort -u | head -n 20 || true
part "Xcode"
app=$out/iogrid.app
says() { plutil -extract "$1" raw "$2/Info.plist"; }

if [ "$what" = pictures ]; then
  wait $boot || { tail -n 20 build/simulator.log; exit 1; }
  # Once more in the system of an iPhone: what this Mac is too old for is tried there.
  xcrun --sdk iphonesimulator swiftc -target arm64-apple-ios18.0-simulator -o build/test-iphone "${tests[@]}"
  xcrun simctl spawn "$phone" "$PWD/build/test-iphone" "$PWD/tests/answers"
  part "tests on iOS"
  xcrun simctl status_bar "$phone" override --time 9:41 --batteryState charged --batteryLevel 100 --wifiBars 3 --cellularBars 4 || true
  xcrun simctl install "$phone" "$app"
  ditto -c -k --keepParent "$app" build/iogrid.app.zip # for a phone in the browser, on which somebody tries it
  part "simulator"
  xcrun simctl spawn "$phone" log stream --level error --predicate 'process == "iogrid"' >build/app.log 2>&1 &
  for scene in "${@:-off}"; do
    IFS=: read -r name at tongue look <<<"$scene"
    homes=()
    [[ "$at" != *-home ]] || homes=(-homes "(${at%-home},nl,us)")
    started=$(SIMCTL_CHILD_TZ=Asia/Dubai xcrun simctl launch --terminate-running-process "$phone" io.iogrid.app -AppleLanguages "(${tongue:-en})" -AppleLocale "${tongue:-en}_OM" -scene "$name" ${look:+-look "$look"} -at "${at:-ch-zurich}" -recent "(fr-paris,jp-tokyo)" -favourites "(ch-zurich,us-california)" ${homes[@]+"${homes[@]}"})
    sleep "${WAIT:-6}"
    xcrun simctl io "$phone" screenshot --type=jpeg "build/$name${at:+-$at}${tongue:+-$tongue}${look:+-look$look}.jpg" 2>/dev/null
    kill -0 "${started##*: }" || { echo "the app ended after its start: $started"; exit 1; }
  done
  part "pictures"
  exit
fi

for one in "$app" "$app"/PlugIns/*.appex; do
  [ "$(lipo -archs "$one/$(says CFBundleExecutable "$one")")" = arm64 ] || { echo "$one is not for an iPhone"; exit 1; }
  [ "$(says CFBundleVersion "$one")" = "$number" ] || { echo "$one has another number"; exit 1; }
done
[ -d "$app/PlugIns/PacketTunnelProvider.appex" ] || { echo "the app has no VPN"; exit 1; }
mkdir -p build/to-sign
cp Config/*.entitlements build/to-sign/
# Without what a Mac adds beside a file, and in the form that has no place for it.
COPYFILE_DISABLE=1 tar --format ustar -c -f build/to-sign/App.tar -C "$out" iogrid.app
! tar -tf build/to-sign/App.tar | grep -q "/\._" || { echo 'files with "._" in the archive'; exit 1; }
gzip -n build/to-sign/App.tar
echo "$COMMIT" >build/to-sign/COMMIT
(cd build/to-sign && shasum -a 256 App.tar.gz COMMIT ./*.entitlements >SHA256SUMS)
part "packed"
echo "ioGrid $(says CFBundleShortVersionString "$app") ($number), $(du -sh "$app" | cut -f1), $(ls "$app/PlugIns" | tr '\n' ' ')"
