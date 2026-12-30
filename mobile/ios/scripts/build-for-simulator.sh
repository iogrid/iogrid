#!/usr/bin/env bash
# Runs the Swift tests, builds the app for the iPhone simulator, starts it there and takes
# a picture. It needs no Apple account and no certificate: Xcode signs every app for the
# simulator with the local signature, whatever certificate the project names. Do not switch
# that off (CODE_SIGNING_ALLOWED=NO): such an app has no rights, its keychain refuses
# every call (-34018), and Connect ends with an error.
#
# Runs on any Mac with Apple silicon, Xcode, Node, CocoaPods and Go or Homebrew;
# .github/workflows/own-app.yml runs it on a Mac of ioGrid.
#
# It fails when a Swift test fails, or when the screen does not say what each state of the
# tunnel needs.
#
# ACCOUNTS=no builds the app as build-for-iphone.sh does.
#
# Leaves in build/: the app as a folder, iogrid.app (a demo in the browser needs it so), and pictures of
#   screenshot.png      the first start
#   vpn-off.png         the main screen, with what the live server says about homes
#   vpn-connected.png, vpn-no-connection.png, vpn-connected-again.png
#                       one run of a made-up tunnel (PlayedTunnel in modules/TunnelControl)
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
export CI=1 LANG=en_US.UTF-8 HOMEBREW_NO_AUTO_UPDATE=1
start=$SECONDS
part() { echo "== $1: $((SECONDS - start)) s"; start=$SECONDS; }
# Long logs stay in files; the end of one is shown when its step fails.
quiet() { local log="build/$1.log"; shift; "$@" >"$log" 2>&1 || { tail -n 40 "$log"; exit 1; }; }

rm -rf build && mkdir build
bash scripts/test-swift.sh
part "Swift tests"
command -v go >/dev/null || quiet brew brew install go
part "Go"
quiet npm npm install --legacy-peer-deps --no-audit --no-fund
part "packages"
[ "${ACCOUNTS:-yes}" = yes ] || node scripts/without-accounts.mjs
quiet expo npx expo prebuild --platform ios --no-install --clean
quiet extension ruby scripts/add-network-extension-target.rb
(cd ios && pod install) >build/pods.log 2>&1 || { tail -n 40 build/pods.log; exit 1; }
part "project and pods"

out="$PWD/build/xcode/Build/Products/Release-iphonesimulator"
quiet wireguard make -C vendor/wireguard-apple-swift6/Sources/WireGuardKitGo \
  PLATFORM_NAME=iphonesimulator ARCHS=arm64 \
  CONFIGURATION_BUILD_DIR="$out" CONFIGURATION_TEMP_DIR="$PWD/build/wireguard"
part "VPN library"
xcodebuild build -workspace ios/iogrid.xcworkspace -scheme iogrid -configuration Release \
  -sdk iphonesimulator -destination "generic/platform=iOS Simulator" \
  -derivedDataPath build/xcode ARCHS=arm64 >build/xcode.log 2>&1 ||
  { grep -E "error:|FAILED" build/xcode.log | head -n 20 || true; tail -n 5 build/xcode.log; exit 1; }
part "Xcode"

app="$(find "$out" -maxdepth 1 -name '*.app' | head -n 1)"
[ -d "$app" ] || { echo "Xcode left no app in $out"; exit 1; }
[ -d "$app/PlugIns/PacketTunnelProvider.appex" ] || { echo "the app has no VPN extension"; exit 1; }
cp -R "$app" "build/$(basename "$app")"

phone="$(xcrun simctl list devices available --json | python3 -c '
import json, sys
devices = json.load(sys.stdin)["devices"]
print(next(d["udid"] for all in devices.values() for d in all if "iPhone" in d["name"]))')"
xcrun simctl bootstatus "$phone" -b >/dev/null
part "simulator"
xcrun simctl install "$phone" "$app"
id="$(plutil -extract CFBundleIdentifier raw "$app/Info.plist")"
# launch <YES to play a tunnel, or NO>. simctl answers "<bundle id>: <process id>". The app
# is a process of this Mac, so an app that ends after its start is seen, and not only a
# picture of the home screen.
launch() {
  started="$(xcrun simctl launch --terminate-running-process "$phone" "$id" -playTunnel "$1")"
}
picture() { # <seconds to wait> <name>
  sleep "$1"
  xcrun simctl io "$phone" screenshot "build/$2.png"
  kill -0 "${started##*: }" || { echo "the app ended after its start: $started"; exit 1; }
}
# says <words>: they are on the screen, as a text of their own. PlayedTunnel notes the texts.
says() {
  grep -qxF "$1" "$texts" || { echo "The screen does not say \"$1\", but:"; cat "$texts"; exit 1; }
}
launch NO
picture 25 screenshot
part "app started, picture taken"

# The main screen comes after the welcome pages. Note that they were seen, where the app
# keeps such notes (AsyncStorage's file; the key is ONBOARDED_FLAG_KEY in src/app/_layout.tsx).
xcrun simctl terminate "$phone" "$id"
data="$(xcrun simctl get_app_container "$phone" "$id" data)"
texts="$data/tmp/words.txt"
notes="$data/Library/Application Support/$id"
mkdir -p "$notes/RCTAsyncLocalStorage_V1"
echo '{"iogrid.onboarded":"1"}' >"$notes/RCTAsyncLocalStorage_V1/manifest.json"
launch NO
picture 15 vpn-off
# The tunnel answers for 12 s, is silent until second 46 and answers again. The app says
# so 15 s after the last answer, and within 2 s when answers are back.
launch YES
picture 12 vpn-connected
says "SECURE CONNECTION"
picture 24 vpn-no-connection
says "NOTHING GETS THROUGH"
says "Switch the VPN off"
picture 24 vpn-connected-again
says "SECURE CONNECTION"
part "pictures of the VPN"
