#!/usr/bin/env bash
# Builds the app for the iPhone simulator, starts it there and takes a picture.
# Signed locally, which needs no certificate and no Apple account, and without which the app's
# keychain refuses every call. Runs on any Mac with Apple silicon, Xcode, Node,
# CocoaPods and Go or Homebrew; .github/workflows/own-app.yml runs it on a Mac of ioGrid.
#
# Leaves in build/: ioGrid.app.tar.gz, screenshot.png.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
export CI=1 LANG=en_US.UTF-8 HOMEBREW_NO_AUTO_UPDATE=1
start=$SECONDS
part() { echo "== $1: $((SECONDS - start)) s"; start=$SECONDS; }
# Long logs stay in files; the end of one is shown when its step fails.
quiet() { local log="build/$1.log"; shift; "$@" >"$log" 2>&1 || { tail -n 40 "$log"; exit 1; }; }

rm -rf build && mkdir build
command -v go >/dev/null || quiet brew brew install go
part "Go"
quiet npm npm install --legacy-peer-deps --no-audit --no-fund
part "packages"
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
  -derivedDataPath build/xcode ARCHS=arm64 CODE_SIGN_IDENTITY=- >build/xcode.log 2>&1 ||
  { grep -E "error:|FAILED" build/xcode.log | head -n 20 || true; tail -n 5 build/xcode.log; exit 1; }
part "Xcode"

app="$(find "$out" -maxdepth 1 -name '*.app' | head -n 1)"
[ -d "$app" ] || { echo "Xcode left no app in $out"; exit 1; }
[ -d "$app/PlugIns/PacketTunnelProvider.appex" ] || { echo "the app has no VPN extension"; exit 1; }
tar -czf build/ioGrid.app.tar.gz -C "$out" "$(basename "$app")"

phone="$(xcrun simctl list devices available --json | python3 -c '
import json, sys
devices = json.load(sys.stdin)["devices"]
print(next(d["udid"] for all in devices.values() for d in all if "iPhone" in d["name"]))')"
xcrun simctl bootstatus "$phone" -b >/dev/null
part "simulator"
xcrun simctl install "$phone" "$app"
# "<bundle id>: <process id>". The app is a process of this Mac, so an app that ends
# after its start is seen, and not only a picture of the home screen.
started="$(xcrun simctl launch "$phone" "$(plutil -extract CFBundleIdentifier raw "$app/Info.plist")")"
sleep 25
xcrun simctl io "$phone" screenshot build/screenshot.png
kill -0 "${started##*: }" || { echo "the app ended after its start: $started"; exit 1; }
part "app started, picture taken"
