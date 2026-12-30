#!/usr/bin/env bash
# Builds the app for a real iPhone, without a signature, and packs what whoever signs it needs:
#
#   build/to-sign/App.tar.gz            iogrid.app with the VPN extension in it
#   build/to-sign/App.entitlements      what the app may do: the tunnel, and nothing else
#   build/to-sign/Tunnel.entitlements   what the extension may do: the same
#   build/to-sign/COMMIT, SHA256SUMS
#
#   COMMIT=<40 letters> bash scripts/build-for-iphone.sh
#
# Such an app is for the registered iPhones of our own team (docs/how-to/sign-ad-hoc.md). It has
# no accounts: "Sign in with Apple" and links to iogrid.org need rights of their own, so both
# are taken out of app.json here, and the app leaves out every button that would need them.
#
# Runs on any Mac with Apple silicon, Xcode, Node, CocoaPods and Go or Homebrew. No secret.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
export CI=1 LANG=en_US.UTF-8 HOMEBREW_NO_AUTO_UPDATE=1
[[ "${COMMIT:-}" =~ ^[0-9a-f]{40}$ ]] || { echo "COMMIT has to name the commit"; exit 2; }
start=$SECONDS
part() { echo "== $1: $((SECONDS - start)) s"; start=$SECONDS; }
# Long logs stay in files; the end of one is shown when its step fails.
quiet() { local log="build/$1.log"; shift; "$@" >"$log" 2>&1 || { tail -n 40 "$log"; exit 1; }; }

rm -rf build && mkdir -p build/to-sign
bash scripts/test-swift.sh
part "Swift tests"
node -e "
const fs = require(\"fs\"), all = JSON.parse(fs.readFileSync(\"app.json\", \"utf8\")), app = all.expo;
app.extra.accounts = false;
delete app.ios.associatedDomains;
fs.writeFileSync(\"app.json\", JSON.stringify(all, null, 2) + \"\\n\");"
version="$(plutil -extract expo.version raw app.json)"
number="$(date -u +%Y%m%d.%H%M)"
command -v go >/dev/null || quiet brew brew install go
quiet npm npm install --legacy-peer-deps --no-audit --no-fund
part "Go and packages"
quiet expo npx expo prebuild --platform ios --no-install --clean
quiet extension ruby scripts/add-network-extension-target.rb
# Expo asks for this right whenever the package is installed; an app without accounts has no use for it.
/usr/libexec/PlistBuddy -c "Delete :com.apple.developer.applesignin" ios/iogrid/iogrid.entitlements
for info in ios/iogrid/Info.plist ios/PacketTunnelProvider/Info.plist; do
  plutil -replace CFBundleShortVersionString -string "$version" "$info"
  plutil -replace CFBundleVersion -string "$number" "$info"
done
(cd ios && pod install) >build/pods.log 2>&1 || { tail -n 40 build/pods.log; exit 1; }
part "project and pods"

out="$PWD/build/xcode/Build/Products/Release-iphoneos"
quiet wireguard make -C vendor/wireguard-apple-swift6/Sources/WireGuardKitGo \
  PLATFORM_NAME=iphoneos ARCHS=arm64 \
  CONFIGURATION_BUILD_DIR="$out" CONFIGURATION_TEMP_DIR="$PWD/build/wireguard"
part "VPN library"
xcodebuild build -workspace ios/iogrid.xcworkspace -scheme iogrid -configuration Release \
  -sdk iphoneos -destination "generic/platform=iOS" -derivedDataPath build/xcode ARCHS=arm64 \
  CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO CODE_SIGN_IDENTITY="" >build/xcode.log 2>&1 ||
  { grep -E "error:|FAILED" build/xcode.log | head -n 20 || true; tail -n 5 build/xcode.log; exit 1; }
part "Xcode"

app="$out/iogrid.app"
tunnel="$app/PlugIns/PacketTunnelProvider.appex"
[ -d "$tunnel" ] || { echo "the app has no VPN extension"; exit 1; }
for program in "$app/iogrid" "$tunnel/PacketTunnelProvider"; do
  [ "$(lipo -archs "$program")" = arm64 ] || { echo "$program is not for an iPhone"; exit 1; }
done
says() { plutil -extract "$1" raw "$2/Info.plist"; }
[ "$(says CFBundleIdentifier "$app") $(says CFBundleIdentifier "$tunnel")" = \
  "io.iogrid.app io.iogrid.app.PacketTunnelProvider" ] || { echo "other identifiers"; exit 1; }
[ "$(says CFBundleVersion "$app") $(says CFBundleVersion "$tunnel")" = "$number $number" ] ||
  { echo "app and extension have different numbers"; exit 1; }

# plutil leaves out the remarks in them.
plutil -convert xml1 -o build/to-sign/App.entitlements ios/iogrid/iogrid.entitlements
plutil -convert xml1 -o build/to-sign/Tunnel.entitlements \
  ios/PacketTunnelProvider/PacketTunnelProvider.entitlements
for rights in build/to-sign/*.entitlements; do
  [ "$(plutil -convert json -o - "$rights")" = \
    "{\"com.apple.developer.networking.networkextension\":[\"packet-tunnel-provider\"]}" ] ||
    { echo "$rights asks for something else than the tunnel:"; plutil -p "$rights"; exit 1; }
done
# Without what a Mac adds beside a file, and in the form that has no place for it.
COPYFILE_DISABLE=1 tar --format ustar -c -f build/to-sign/App.tar -C "$out" iogrid.app
! tar -tf build/to-sign/App.tar | grep -q "/\._" || { echo "files with \"._\" in the archive"; exit 1; }
gzip -n build/to-sign/App.tar
echo "$COMMIT" >build/to-sign/COMMIT
(cd build/to-sign && shasum -a 256 App.tar.gz COMMIT ./*.entitlements >SHA256SUMS)
part "packed"
echo "ioGrid VPN $version ($number), \"$(says CFBundleDisplayName "$app")\", $(du -sh "$app" | cut -f1)"
echo "Frameworks:"; ls "$app/Frameworks" 2>/dev/null || echo "none"
