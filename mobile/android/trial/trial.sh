#!/usr/bin/env bash
# The app on our Android phone: does it connect, which country do other apps see, and what happens at the edges?
set -uo pipefail
mkdir -p out
exec > >(tee out/trial.txt) 2>&1
app=io.iogrid.vpn
ADB=$(type -P adb)
adb() { timeout 25 "$ADB" "$@"; }
# As root inside the phone, past its network: a VPN that is on cannot cut this way.
inside() { timeout 25 docker exec iogrid-phone /system/bin/sh -c "$1"; }
pic() { timeout 25 iogrid-phone picture "out/$1.png" >/dev/null 2>&1 || adb exec-out screencap -p >"out/$1.png"; }
hand() { timeout 60 python3 -I hand.py "$@"; }
short() { sed -E 's/([0-9]{1,3}\.[0-9]{1,3})\.[0-9]{1,3}\.[0-9]{1,3}/\1…/g'; }
uid() { inside "pm list packages -U $1" | sed -n "s/^package:$1 uid:\([0-9]*\).*/\1/p" | head -1; }
# What a website sees when the app with this number asks it. 3003 is the group of those who may use the internet.
net() {
  timeout 20 docker exec -u "$1:3003" iogrid-phone /system/bin/sh -c "(printf 'GET /cdn-cgi/trace HTTP/1.0\r\nHost: www.cloudflare.com\r\n\r\n'; sleep 3) | /system/bin/nc -w 6 $2 80" 2>&1 | grep -E '^(ip|loc|colo)=|nc:|rror' | head -4 | tr -d '\r' | short | tr '\n' ' '
}
trace() {
  echo "   another app, by name:    $(net "$other" www.cloudflare.com)"
  echo "   another app, by address: $(net "$other" 104.16.123.96)"
  [ "${1:-}" != both ] || echo "   our app:                 $(net "$own" www.cloudflare.com)"
}
tuns() { inside 'cat /sys/class/net/tun0/statistics/rx_bytes' 2>/dev/null | tr -d '\r'; }
# Five million bytes, fetched by another app and counted there; beside it what the tunnel counted meanwhile.
load() {
  local before after got
  before=$(tuns)
  got=$(timeout 45 docker exec -u "$other:3003" iogrid-phone /system/bin/sh -c "(printf 'GET /__down?bytes=5000000 HTTP/1.0\r\nHost: speed.cloudflare.com\r\n\r\n'; sleep 20) | /system/bin/nc -w 6 speed.cloudflare.com 80 | tail -c 5000000 | wc -c" 2>&1 | tr -d '\r')
  after=$(tuns)
  echo "PROOF: another app (uid $other) comes out at: $(net "$other" www.cloudflare.com)| it fetched $got bytes; through tun0 came $((${after:-0} - ${before:-0})) bytes"
}
front() { adb shell am start -W -n $app/.MainActivity >/dev/null; sleep "${1:-2}"; }
back() { adb shell input keyevent KEYCODE_BACK; sleep 1; }
words() { hand see | sed 's/&#[0-9]*;//g' | short | cut -c1-"${1:-420}"; }
log() { inside "logcat -d -v time" 2>/dev/null >"out/log-$1.txt"; }

iogrid-phone start --width 1080 --height 2400 --dpi 420 || exit 1
echo "== a tunnel in this phone"
grep -w tun /proc/misc || sudo -n modprobe tun
inside 'mknod /dev/tun c 10 200; chmod 666 /dev/tun; (exec 3<>/dev/tun) 2>&1 && echo "/dev/tun opens"; logcat -G 16M'
# adb comes over the network here. It has to find back to the machine while the VPN takes everything else.
gate=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
inside "ip route add $gate/32 dev eth0 table 77; ip rule add to $gate/32 lookup 77 pref 9000"
adb install -r app.apk
other=$(uid org.chromium.webview_shell); own=$(uid $app); echo "another app: $other, our app: $own"
echo "== without the VPN"; trace both
adb logcat -c
adb shell pm grant $app android.permission.POST_NOTIFICATIONS
adb shell am start -W -n $app/.MainActivity | grep Time
sleep 5; pic 1-open; hand tap Start; sleep 3; pic 2-home; words
echo "== the pages"
hand above Connect 190; sleep 2; pic 3-places; back
hand tap Protection; sleep 2; pic 4-protection; back
hand above Connect -1900; sleep 2; pic 5-share; back
front
echo "== switch on"
hand tap Connect; sleep 2; pic 6-asked
hand tap OK Allow || { adb shell appops set $app ACTIVATE_VPN allow; hand tap Connect; }
for n in 1 2 3; do sleep 2; [ $n != 1 ] || pic 7-moving; echo "-- $n: $(words)"; done
pic 8-on
echo "== with the VPN"; trace both; load
inside 'ip rule | grep tun0; ip addr show tun0 | grep inet; ip -6 route get 2620:fe::fe uid 10123' | short
log on
echo "== the proof"
front; hand above Disconnect 190; sleep 3; pic 9-proof; words 600; hand tap "Look again"; sleep 4; words 600; back
echo "== the notification"
adb shell cmd statusbar expand-notifications; sleep 2; pic 10-notice; adb shell cmd statusbar collapse
echo "== the tile"
adb shell cmd statusbar add-tile $app/.tunnel.SwitchTile; sleep 1; adb shell cmd statusbar expand-settings; sleep 2; pic 11-tile
adb shell cmd statusbar click-tile $app/.tunnel.SwitchTile; sleep 3; adb shell cmd statusbar collapse; echo "after the tile:"; trace
adb shell cmd statusbar click-tile $app/.tunnel.SwitchTile; sleep 6; echo "after the tile again:"; trace
log tile
front; words; hand has Disconnect || { hand tap Connect; sleep 10; }; echo "before the window goes:"; trace
echo "== out of the window"
adb shell input keyevent KEYCODE_HOME; sleep 1; adb shell am kill $app; sleep 2; trace
echo "== its process killed"
inside "pidof $app; kill -9 \$(pidof $app)"
for n in 1 2 3 4 5 6 7 8; do sleep 4; now=$(inside "pidof $app"); echo "-- after $((n * 4)) s: process ${now:-none}"; [ -z "$now" ] || break; done; inside "dumpsys activity services $app" | grep -iE "restart|isForeground|crash" | head -6
sleep 5; trace; log killed
grep -E "restart|TunnelService|FATAL|AndroidRuntime|ForegroundService|Vpn  |Vpn\(" out/log-killed.txt | tail -25 | cut -c1-260 | short
front; words
echo "== extra privacy"
hand tap Connect Disconnect >/dev/null; sleep 3; hand has Disconnect || { hand tap Connect; sleep 6; }
hand tap Protection; sleep 1; hand tap "Extra privacy*"; sleep 8; pic 12-double; back; sleep 2; words; pic 13-double-on; trace
echo "== always on, and nothing beside it"
adb shell am start -W -a android.settings.VPN_SETTINGS >/dev/null; sleep 2; hand tap Settings; sleep 2; hand tap "Always-on VPN"; sleep 2; hand tap "Block connections without VPN"; sleep 2
hand tap "Turn on" TURN\ ON; sleep 2; pic 14-always; hand see | cut -c1-400
inside "settings get secure always_on_vpn_app; settings get secure always_on_vpn_lockdown"; sleep 4; trace
echo "-- switched off in the app: nothing may go out"
front; hand tap Disconnect; sleep 4; words; trace
echo "-- and on again"
hand tap Connect; sleep 7; words; trace
echo "== another language, and on its side"
adb shell cmd locale set-app-locales $app --locales ar; sleep 2; front 4; pic 15-arabic
adb shell cmd locale set-app-locales $app --locales en; sleep 1
adb shell settings put system accelerometer_rotation 0; adb shell settings put system user_rotation 1; front 4; pic 16-side
adb shell settings put system user_rotation 0; front 3
echo "== taken away in the settings of the phone"
adb shell am start -W -a android.settings.VPN_SETTINGS >/dev/null; sleep 2; hand tap Settings; sleep 2; hand tap "Forget VPN"; sleep 2; hand tap Forget; sleep 3
front; pic 17-taken; words; trace
log end
echo "== end"
