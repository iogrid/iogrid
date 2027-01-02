#!/usr/bin/env bash
# What people get, from the first package to a changed key, as they get it. Beside this lie packages that ../release/sign.sh has signed with
# keys of a trial: first.apk (1.0), second.apk (1.1), foreign.apk (1.1, by somebody else), changed.apk (1.2, by the key that comes
# after ours), thief.apk (1.3, by our first key, which somebody has stolen), and the lists of 1.1, 1.2 and 1.3 (second.json ...).
set -uo pipefail
mkdir -p out latest
exec > >(tee out/release.txt) 2>&1
app=io.iogrid.vpn
ADB=$(type -P adb)
adb() { timeout 60 "$ADB" "$@"; }
inside() { timeout "${2:-25}" docker exec iogrid-phone /system/bin/sh -c "$1"; }
pic() { timeout 25 docker exec iogrid-phone /system/bin/screencap -p >"out/$1.png"; }
hand() { timeout 60 python3 -I hand.py "$@"; }
short() { sed -E 's/([0-9]{1,3}\.[0-9]{1,3})\.[0-9]{1,3}\.[0-9]{1,3}/\1…/g'; }
words() { hand see | sed 's/&#[0-9]*;//g' | short | cut -c1-"${1:-330}"; }
front() { inside "am start -W -n $app/.MainActivity" >/dev/null; sleep "${1:-2}"; }
version() { inside "dumpsys package $app" | sed -n 's/.*versionName=//p' | head -1 | tr -d '\r'; }
bad=0
is() { # <what has to be> <what is> <about what>
  if [ "$1" = "$2" ]; then echo "GOOD: $3: $2"; else echo "BAD: $3: $2, and not $1"; bad=$((bad + 1)); fi
}
# As on the next day: what it has looked up is forgotten.
tomorrow() { inside "am force-stop $app; rm -f /data/data/$app/shared_prefs/newer.xml"; front 3; }
offers() { local got; for _ in 1 2 3 4 5 6; do sleep 2; got=$(words 600 | grep -o "Version [0-9.]* is here") && break; done; echo "${got:-nothing}"; }
page() { cp "$1" latest/iogrid-vpn.apk; cp "$2" latest/iogrid-vpn-android.json; : >stand-in.log; tomorrow; }
# Whatever Android asks on the way is answered, until that version is there: once for each source whether it may install at all, and
# the way back from there ends at Android's question, at the file, or in the app.
put_in() { # <version>
  local allowed="" n
  for n in 1 2 3 4 5 6 7 8 9 10 11 12; do
    [ "$(version)" != "$1" ] || return 0
    case "$(hand has Update Settings "Allow from this source" Install iogrid-vpn.apk)" in
      "has Allow"*) if [ -z "$allowed" ]; then hand tap "Allow from this source"; allowed=yes; else inside 'input keyevent KEYCODE_BACK'; echo "back"; fi ;;
      "has "*) hand tap Update Settings Install iogrid-vpn.apk ;;
    esac
    sleep 4; pic "way-$1-$n"
  done
}
# The number of the phone, read on the page "Protection" as its owner reads it. It is never printed.
number() {
  hand tap Protection >/dev/null; sleep 2
  for _ in 1 2 3 4; do inside 'input swipe 540 1900 540 500 200'; sleep 1; done
  hand tap Show >/dev/null; sleep 1
  words 2000 | grep -oE 'Your number \| ([0-9]{4} ){3}[0-9]{4}'
  inside 'input keyevent KEYCODE_BACK'; sleep 1
}
refuses() { adb install -r "$1" 2>&1 | grep -oE "INSTALL_FAILED_[A-Z_]+|Success" | head -1; }

iogrid-phone start --width 1080 --height 2400 --dpi 420 || exit 1
grep -qw tun /proc/misc || sudo -n modprobe tun
inside 'mknod /dev/tun c 10 200; chmod 666 /dev/tun; logcat -G 16M' 2>/dev/null
inside 'settings put global private_dns_mode off'
gate=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
inside "ip route add $gate/32 dev eth0 table 77; ip rule add to $gate/32 lookup 77 pref 9000"
source ./believe.sh

echo "== the first package, out of the downloads, as somebody does it who got it from our page"
adb push first.apk /sdcard/Download/iogrid-vpn.apk
files=$(inside "pm list packages" | sed -n 's/^package:\(.*documentsui\).*/\1/p' | head -1 | tr -d '\r'); echo "the app Files: $files"
inside 'am start -W -a android.intent.action.VIEW -d content://com.android.providers.downloads.documents/root/downloads -t vnd.android.document/root' | grep -E "Status|Activity|rror"; sleep 4
words 300; pic 1-downloads
put_in 1.0; pic 2-installed; words 300
is 1.0 "$(version)" "installed"
inside "pm grant $app android.permission.POST_NOTIFICATIONS; appops set $app ACTIVATE_VPN allow; logcat -c"
front 5; words; hand tap Start; sleep 3
mine=$(number); [ -n "$mine" ] || { echo "BAD: no number"; bad=$((bad + 1)); }

stand_in -I
echo "== our page has a package of somebody else"
page foreign.apk second.json; is nothing "$(offers)" "offered"; grep -c "GET /latest/iogrid-vpn.apk" stand-in.log
is INSTALL_FAILED_UPDATE_INCOMPATIBLE "$(refuses foreign.apk)" "Android on the foreign one"
echo "== the next version"
page second.apk second.json; is "Version 1.1 is here" "$(offers)" "offered"; pic 3-newer
put_in 1.1; is 1.1 "$(version)" "installed"
echo "== our key was stolen, and the next one has taken its place"
page changed.apk changed.json; is "Version 1.2 is here" "$(offers)" "offered"
put_in 1.2; is 1.2 "$(version)" "installed"; pic 4-changed
inside "dumpsys package $app" | grep -iE "signatures|signing" | head -5
echo "== the thief has signed a newer one"
page thief.apk thief.json; is nothing "$(offers)" "offered"; grep -c "GET /latest/iogrid-vpn.apk" stand-in.log
is INSTALL_FAILED_UPDATE_INCOMPATIBLE "$(refuses thief.apk)" "Android on the one of the thief"
is 1.2 "$(version)" "still there"
stand_in -D
echo "== and it is the same phone as before, and connects"
tomorrow; words
is yes "$([ "$(number)" = "$mine" ] && echo yes || echo no)" "the number of before"
hand tap Connect; for _ in 1 2 3 4 5 6 7 8 9 10; do sleep 3; grep -q "You are in" <<<"$(words 160)" && break; done; words 300; pic 5-on
is yes "$(grep -q "You are in" <<<"$(words 160)" && echo yes || echo no)" "connected"
inside "logcat -d -v time" 2>/dev/null >out/log-end.txt
grep -E "FATAL|AndroidRuntime: |PackageInstaller|PackageManager.*$app" out/log-end.txt | tail -30 | cut -c1-230 | short
echo "== end, $bad bad"
