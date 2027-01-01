#!/usr/bin/env bash
# sign.sh <folder with what Gradle built> <folder for what people get> [signer.txt]: signs the app, and lets nothing pass that is not
# signed by who signer.txt names. In the environment: APP_KEY and UPLOAD_KEY (PKCS#12 in base64), KEY_PASSWORD, and VERSION (1.0).
set -euo pipefail
shopt -s inherit_errexit
umask 077
built=$1 out=$2 signer=${3:-$(dirname "$0")/signer.txt}
stop() { echo "sign.sh: $*" >&2; exit 1; }
named() { sed -n "s/^$1 //p" "$signer"; }
[ -s "$signer" ] || stop "$signer is missing. It comes with the key (RELEASE.md)"
want=$(named certificate)
[[ $want =~ ^[0-9a-f]{64}$ ]] || stop "$signer names no certificate"

kit=$(find "$ANDROID_HOME/build-tools" -mindepth 1 -maxdepth 1 | sort -V | tail -n 1)
work=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/sign.XXXXXX")
trap 'rm -rf "$work"' EXIT
base64 -d <<<"$APP_KEY" >"$work/app.p12"
base64 -d <<<"$UPLOAD_KEY" >"$work/upload.p12"
unset APP_KEY UPLOAD_KEY

package=$built/app-page-release-unsigned.apk bundle=$built/app-store-release.aab list=$built/iogrid-vpn-android.json
"$kit/aapt2" dump badging "$package" >"$work/about"
code=$(sed -n 's/^{"code":\([0-9]*\),"sdk":[0-9]*}$/\1/p' "$list")
grep -q "^package: name='io.iogrid.vpn' versionCode='$code' versionName='$VERSION' " "$work/about" || stop "this is not version $VERSION with the list beside it"
! grep -q '^application-debuggable' "$work/about" || stop "this is a package for trials"

how=(--v4-signing-enabled false)
if [ -n "$(named before)" ]; then
  # The key has changed (docs/RUNBOOKS.md, section 14), and this one signs alone: the one before may be lost. Only the third kind of
  # signature knows a proof, and every phone that the app runs on reads it. Without 28 apksigner would want the key before, too.
  named proof | base64 -d >"$work/proof"
  how+=(--lineage "$work/proof" --rotation-min-sdk-version 28 --v1-signing-enabled false --v2-signing-enabled false)
fi
"$kit/apksigner" sign --ks "$work/app.p12" --ks-pass env:KEY_PASSWORD "${how[@]}" --out "$work/iogrid-vpn.apk" "$package"
"$kit/zipalign" -c -P 16 4 "$work/iogrid-vpn.apk"
"$kit/apksigner" verify --verbose --print-certs "$work/iogrid-vpn.apk" >"$work/signed"
got=$(sed -n 's/.*certificate SHA-256 digest: //p' "$work/signed" | sort -u)
[ "$got" = "$want" ] || stop "signed by ${got//$'\n'/ and }, and $signer says $want"

"${JAVA_HOME:+$JAVA_HOME/bin/}jarsigner" -keystore "$work/upload.p12" -storepass:env KEY_PASSWORD -sigalg SHA256withRSA -digestalg SHA-256 \
  -signedjar "$work/iogrid-vpn-store.aab" "$bundle" iogrid >"$work/bundle" || { cat "$work/bundle" >&2; stop "the one for the store is not signed"; }

umask 022
mkdir -p "$out/page" "$out/store"
cp "$work/iogrid-vpn.apk" "$list" "$out/page/"
(cd "$out/page" && sha256sum iogrid-vpn.apk >iogrid-vpn.apk.sha256)
cp "$work/iogrid-vpn-store.aab" "$out/store/"
chmod 644 "$out"/page/* "$out"/store/*
echo "version $VERSION ($code), signed by $got"
