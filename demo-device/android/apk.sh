#!/bin/bash
# bash android/apk.sh <file.apk>: what we put into a phone with Android, from the sources beside this script. SOURCES=<folder>: another app.
#
# Without Gradle, with three of the tools of an Android kit that is there (ANDROID_HOME) and a JDK. The kit is Google's and stays where it
# is: nothing of it gets into the file. The key that signs it is made for this one file and thrown away, so an app of the same name
# can never take its place.
# For the app of a trial: KEY=<file> is a key that stays, made when it is not there; VERSION=<number>; UNSIGNED=<file> gets it without a signature.
set -euo pipefail
apk=${1:?usage: apk.sh <file.apk>}
here=$(cd "${SOURCES:-$(dirname "$0")}" && pwd)
: "${ANDROID_HOME:?no Android kit}"
newest() { find "$ANDROID_HOME/$1" -mindepth 1 -maxdepth 1 -name "$2" | sort -V | tail -1; }
tools=$(newest build-tools '3[4-9].*')
platform=$(newest platforms 'android-3[4-9]*')/android.jar
[ -x "$tools/aapt2" ] && [ -f "$platform" ] || { echo "apk.sh: the kit in ANDROID_HOME has no build tools or no platform of 34 or newer" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

mkdir -p "$work/classes" "$work/dex"
# Java's own classes are not in android.jar, and a phone has fewer than this JDK: with --release 17 Android 14 lacked
# MappedByteBuffer.clear() while the program ran. All of Java 8 is in every Android that we use.
javac -Xlint:all,-options -Werror --release 8 -encoding UTF-8 -classpath "$platform" -d "$work/classes" "$here"/src/org/iogrid/*/*.java
"$tools/d8" --release --min-api 34 --lib "$platform" --output "$work/dex" "$work"/classes/org/iogrid/*/*.class
things=()
if [ -d "$here/res" ]; then
  "$tools/aapt2" compile --dir "$here/res" -o "$work/things.zip"
  things=("$work/things.zip")
fi
"$tools/aapt2" link -I "$platform" --manifest "$here/AndroidManifest.xml" ${VERSION:+--version-code "$VERSION" --version-name "$VERSION" --replace-version} -o "$work/plain.apk" "${things[@]}"
(cd "$work/dex" && jar --update --file "$work/plain.apk" --no-manifest --date=2026-01-01T00:00:00Z classes.dex)
"$tools/zipalign" -f 4 "$work/plain.apk" "$work/aligned.apk"
[ -z "${UNSIGNED:-}" ] || cp "$work/aligned.apk" "$UNSIGNED"
key=${KEY:-$work/key}
[ -f "$key" ] || keytool -genkeypair -keystore "$key" -storepass android -keypass android -alias phone -dname "CN=iogrid-phone" \
  -keyalg EC -groupname secp256r1 -validity 3650 2>/dev/null
"$tools/apksigner" sign --ks "$key" --ks-pass pass:android --out "$work/signed.apk" "$work/aligned.apk"
"$tools/apksigner" verify "$work/signed.apk"
cp "$work/signed.apk" "$apk"
