#!/usr/bin/env bash
# The app from our own page finds its newer version, and Android puts it in while the VPN is on. Beside app.apk lie the next version,
# signed with the same key, as iogrid-vpn.apk and its list as iogrid-vpn-android.json.
set -uo pipefail
mkdir -p out latest
exec > >(tee out/newer.txt) 2>&1
app=io.iogrid.vpn
ADB=$(type -P adb)
adb() { timeout 60 "$ADB" "$@"; }
inside() { timeout "${2:-25}" docker exec iogrid-phone /system/bin/sh -c "$1"; }
pic() { timeout 25 docker exec iogrid-phone /system/bin/screencap -p >"out/$1.png"; }
hand() { timeout 60 python3 -I hand.py "$@"; }
short() { sed -E 's/([0-9]{1,3}\.[0-9]{1,3})\.[0-9]{1,3}\.[0-9]{1,3}/\1…/g'; }
uid() { inside "pm list packages -U $1" | sed -n "s/^package:$1 uid:\([0-9]*\).*/\1/p" | head -1; }
words() { hand see | sed 's/&#[0-9]*;//g' | short | cut -c1-"${1:-330}"; }
front() { inside "am start -W -n $app/.MainActivity" >/dev/null; sleep "${1:-2}"; }
net() {
  timeout 20 docker exec -u "$other:3003" iogrid-phone /system/bin/sh -c "(printf 'GET /cdn-cgi/trace HTTP/1.0\r\nHost: www.cloudflare.com\r\n\r\n'; sleep 3) | /system/bin/nc -w 6 www.cloudflare.com 80" 2>&1 | grep -E '^(ip|loc)=|nc:|rror' | tr -d '\r' | short | tr '\n' ' '
}
trace() { echo "   another app comes out at: $(net)"; }
tuns() { inside 'cat /sys/class/net/tun0/statistics/rx_bytes' 2>/dev/null | tr -d '\r'; }
# Five million bytes, fetched by another app and counted there; beside it what the tunnel counted meanwhile.
load() {
  local before got
  before=$(tuns)
  got=$(timeout 45 docker exec -u "$other:3003" iogrid-phone /system/bin/sh -c "(printf 'GET /__down?bytes=5000000 HTTP/1.0\r\nHost: speed.cloudflare.com\r\n\r\n'; sleep 20) | /system/bin/nc -w 6 speed.cloudflare.com 80 | tail -c 5000000 | wc -c" 2>&1 | tr -d '\r')
  echo "   another app fetched $got bytes; through tun0 came $(($(tuns) - ${before:-0}))"
}
settle() { for _ in $(seq 1 "${1:-12}"); do sleep 3; words 160 | grep -q "You are in" && return; done; echo "   not on after all that time"; }
installed() { inside "dumpsys package $app" | grep -E "versionCode|versionName|lastUpdateTime" | tr -s ' ' | tr '\n' ' '; echo; }
# As on the next day: what it has looked up is forgotten.
tomorrow() { inside "am force-stop $app; rm -f /data/data/$app/shared_prefs/newer.xml"; }
offers() { for _ in 1 2 3 4 5 6; do sleep 2; words 600 | grep -o "Version [0-9.]* is here" && return; done; echo "   it offers nothing"; }

iogrid-phone start --width 1080 --height 2400 --dpi 420 || exit 1
grep -qw tun /proc/misc || sudo -n modprobe tun
inside 'mknod /dev/tun c 10 200; chmod 666 /dev/tun; logcat -G 16M' 2>/dev/null
inside 'settings put global private_dns_mode off'
gate=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
inside "ip route add $gate/32 dev eth0 table 77; ip rule add to $gate/32 lookup 77 pref 9000"
source ./believe.sh
adb install -r app.apk; installed
other=$(uid org.chromium.webview_shell); echo "another app: $other, our app: $(uid $app)"
inside "pm grant $app android.permission.POST_NOTIFICATIONS; appops set $app ACTIVATE_VPN allow; logcat -c"

echo "== the first page"
front 5; pic 1-first; words 900; inside 'input swipe 540 1900 540 900 200'; sleep 1; pic 2-first-below; words 900
hand tap Privacy; sleep 6; pic 3-privacy; inside 'input keyevent KEYCODE_BACK'; sleep 1; front 1
hand tap "Delete your number"; sleep 6; pic 4-delete; inside 'input keyevent KEYCODE_BACK'; sleep 1; front 1
hand tap Start; sleep 3
echo "== today's page has nothing for Android"; offers; words
echo "== a package that is broken on the way is not offered"
python3 -I -c 'd=bytearray(open("iogrid-vpn.apk","rb").read()); d[len(d)//2]^=255; open("latest/iogrid-vpn.apk","wb").write(d)'
cp iogrid-vpn-android.json latest/; cat latest/iogrid-vpn-android.json
stand_in -I; tomorrow; front 3; offers; cat stand-in.log | tail -5
echo "== the right one"
cp iogrid-vpn.apk latest/; tomorrow; front 3; offers; tail -5 stand-in.log; pic 5-newer
stand_in -D; front 3; hand tap Connect; settle; words 600; pic 6-on; trace; load
hand tap Protection; sleep 2; hand tap "Ads and trackers"; for _ in 1 2 3 4; do pic "7-changes-$(date +%S%N | cut -c1-4)"; words 300; done
inside 'input keyevent KEYCODE_BACK'; sleep 2; settle; words; trace
hand above Disconnect 190; sleep 3; pic 8-places; words 900; inside 'input keyevent KEYCODE_BACK'; sleep 1
echo "== a tap on Install"
front; hand tap Install; sleep 4; pic 9-asked; words 500
hand has Settings >/dev/null && { hand tap Settings; sleep 3; pic 10-allow; words 400; hand tap "Allow from this source"; sleep 2; inside 'input keyevent KEYCODE_BACK'; sleep 3; pic 11-asked; words 400; }
hand tap Update Install; for n in 1 2 3 4; do sleep 4; echo "-- $((n * 4)) s: $(words 200)"; done; pic 12-done; installed
trace; front 4; settle 6; words 600; pic 13-after; trace; offers
inside "ls -l /data/data/$app/files/newer"
inside "logcat -d -v time" 2>/dev/null >out/log-end.txt
grep -E "FATAL|AndroidRuntime: |ioGrid|PackageInstaller|ActivityManager.*$app" out/log-end.txt | tail -40 | cut -c1-230 | short
echo "== end"
