#!/bin/bash
# bash android/look/look.sh <folder>: how a phone with Android looks, as one small file for each program of Android that looks different.
#
# Android can lay such a file over the pictures, names and numbers of another program (a runtime resource overlay). There is no code in
# it, and the program itself stays as it is. The phone finds the files among those of its own system when it starts (internal/android/style.go),
# so the look is there from the first moment, also in a phone whose data is older than the look.
#
# Each file has a piece of its checksum in its name: Android remembers what it has read under a name, also in a phone that is kept, and all
# files of a kit have the same age.
#
# With three of the tools of an Android kit that is there (ANDROID_HOME) and a JDK, as apk.sh.
set -euo pipefail
to=${1:?usage: look.sh <folder>}
mkdir -p "$to" && to=$(cd "$to" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
: "${ANDROID_HOME:?no Android kit}"
newest() { find "$ANDROID_HOME/$1" -mindepth 1 -maxdepth 1 -name "$2" | sort -V | tail -1; }
tools=$(newest build-tools '3[4-9].*')
platform=$(newest platforms 'android-3[4-9]*')/android.jar
[ -x "$tools/aapt2" ] && [ -f "$platform" ] || { echo "look.sh: the kit in ANDROID_HOME has no build tools or no platform of 34 or newer" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

keytool -genkeypair -keystore "$work/key" -storepass android -keypass android -alias look -dname "CN=iogrid-look" \
  -keyalg EC -groupname secp256r1 -validity 3650 2> /dev/null
# Android has another wallpaper for a tablet, and that one goes before each that is for no size.
draws() { # <for which> <width> <height>
  mkdir -p "$work/drawn/$1"
  java -Djava.awt.headless=true "$here/Wallpaper.java" "$work/drawn/$1/default_wallpaper.jpg" "$2" "$3"
}
draws drawable-nodpi-v34 1080 1920
draws drawable-sw720dp-nodpi-v34 1200 1920

over() { # <folder here> <the program of Android>
  local w="$work/$1"
  mkdir "$w"
  # A size or picture for "v34" goes before each one that the program has itself. With a higher minSdkVersion aapt2 would cut that word off.
  cat > "$w/AndroidManifest.xml" << END
<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="org.iogrid.look.$1" android:versionCode="1" android:versionName="1">
    <uses-sdk android:minSdkVersion="29" android:targetSdkVersion="34" />
    <overlay android:targetPackage="$2" android:isStatic="true" android:priority="100" />
    <application android:hasCode="false" android:label="ioGrid" />
</manifest>
END
  "$tools/aapt2" compile --dir "$here/$1/res" -o "$w/things.zip"
  local all=("$w/things.zip")
  if [ "$1" = frame ]; then
    "$tools/aapt2" compile --dir "$work/drawn" -o "$w/drawn.zip"
    all+=("$w/drawn.zip")
  fi
  "$tools/aapt2" link --auto-add-overlay --no-resource-deduping --keep-raw-values -I "$platform" --manifest "$w/AndroidManifest.xml" -o "$w/plain.apk" "${all[@]}"
  "$tools/zipalign" -f 4 "$w/plain.apk" "$w/aligned.apk"
  "$tools/apksigner" sign --ks "$work/key" --ks-pass pass:android --out "$w/signed.apk" "$w/aligned.apk"
  local sum
  sum=$(sha256sum "$w/signed.apk")
  install -m 0644 "$w/signed.apk" "$to/$1-${sum:0:12}.apk"
}

over frame android
over home com.android.launcher3
over bar com.android.systemui
over browser org.chromium.webview_shell
over contacts com.android.contacts
over calendar com.android.calendar
over clock com.android.deskclock
over gallery com.android.gallery3d
over settings com.android.settings
# "Files" (com.android.documentsui) names what may be laid over it, and its icon is not among that. Its own is round and of today.
