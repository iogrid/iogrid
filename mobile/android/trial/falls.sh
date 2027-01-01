#!/usr/bin/env bash
# The app on our Android phone when something falls: what goes past the tunnel meanwhile, and what does the app say?
# Another app knocks at a server ten times a second. What of it leaves by the network of the phone is counted there.
set -uo pipefail
mkdir -p out
exec > >(tee out/falls.txt) 2>&1
app=io.iogrid.vpn
# A website, asked by its address: the other app knocks there.
knock=104.16.123.96
ADB=$(type -P adb)
adb() { timeout 25 "$ADB" "$@"; }
inside() { timeout "${2:-25}" docker exec iogrid-phone /system/bin/sh -c "$1"; }
pic() { timeout 25 docker exec iogrid-phone /system/bin/screencap -p >"out/$1.png"; }
hand() { timeout 60 python3 -I hand.py "$@"; }
short() { sed -E 's/([0-9]{1,3}\.[0-9]{1,3})\.[0-9]{1,3}\.[0-9]{1,3}/\1…/g'; }
uid() { inside "pm list packages -U $1" | sed -n "s/^package:$1 uid:\([0-9]*\).*/\1/p" | head -1; }
words() { hand see | sed 's/&#[0-9]*;//g' | short | cut -c1-"${1:-330}"; }
trace() {
  echo "   another app comes out at: $(timeout 20 docker exec -u "$other:3003" iogrid-phone /system/bin/sh -c "(printf 'GET /cdn-cgi/trace HTTP/1.0\r\nHost: www.cloudflare.com\r\n\r\n'; sleep 3) | /system/bin/nc -w 5 $knock 80" 2>&1 | grep -E '^(ip|loc)=|nc:|rror' | tr -d '\r' | short | tr '\n' ' ')"
}
front() { inside "am start -W -n $app/.MainActivity" >/dev/null; sleep "${1:-2}"; }
home() { inside 'input keyevent KEYCODE_HOME'; sleep 1; }
# The phone's own iptables finds no tables in this kernel. That of the machine works in the phone's network too, but it
# cannot tell the apps apart: what counts is where a packet wants to go.
table() { sudo -n nsenter -t "$phone" -n iptables -w "$@"; }
passed() { table -L OUTPUT 1 -nvx | awk '{ print $1 }'; }
up() { local t; read -r t _ </proc/uptime; echo "${t%.*}${t#*.}0"; }
# Knocks for so many seconds, does what is asked after the first two, and says each change: how many knocks went past the
# tunnel, whether there is a tunnel, and which process the app has.
falls() {
  local seconds=$1 what=$2
  docker exec -d -u "$other:3003" iogrid-phone /system/bin/sh -c "i=0; while [ \$i -lt $((seconds * 10)) ]; do /system/bin/nc -w 1 $knock 80 </dev/null >/dev/null 2>&1 & sleep 0.1; i=\$((i+1)); done"
  local first begun ms=0 past=0 now last='' did=''
  first=$(passed); begun=$(up)
  while [ $ms -lt $((seconds * 1000)) ]; do
    if [ -z "$did" ] && [ $ms -gt 2000 ]; then
      did=1; if [ "$what" = update ]; then adb install -r app.apk & else inside "$what"; fi
      echo "   $ms ms: done: ${3:-it}"
    fi
    past=$(($(passed) - first))
    now="$past past the tunnel, tunnels: $(grep -c tun "/proc/$phone/net/dev"), process: $(pgrep -x "$app" | tr '\n' ' ')"
    [ "$now" = "$last" ] || echo "   $ms ms: $now"; last=$now
    sleep 0.05; ms=$(($(up) - begun))
  done | tail -n "${4:-40}"
  echo "PAST THE TUNNEL: $(($(passed) - first)) knocks of $((seconds * 10))"
}
# Nobody answers any more: "all", or only the "computers" of the network. Our server and the names of websites go on then.
# What the phone sends still goes out, as with a computer that was switched off.
cut_app() {
  table -N GONE; table -A GONE -s "$gate" -j RETURN
  [ "$1" = all ] || { table -A GONE -s "$server" -j RETURN; table -A GONE -p udp --sport 53 -j RETURN; }
  table -A GONE -j DROP && table -I INPUT 1 -i eth0 -j GONE
}
mend_app() { table -D INPUT -i eth0 -j GONE; table -F GONE; table -X GONE; }
says() { inside 'dumpsys notification --noredact' | grep -A25 "pkg=$app" | grep -E "android.title=|android.text=" | head -2; }
settle() { for _ in $(seq 1 "${1:-12}"); do sleep 3; words 160 | grep -q "You are in" && return; done; echo "   not on after all that time"; }

iogrid-phone start --width 1080 --height 2400 --dpi 420 || exit 1
inside 'getprop ro.build.version.release; getprop ro.build.version.sdk'
grep -qw tun /proc/misc || sudo -n modprobe tun
phone=$(docker inspect -f '{{.State.Pid}}' iogrid-phone)
table -L OUTPUT -n >/dev/null || { echo "no iptables: nothing can be counted"; exit 1; }
inside 'mknod /dev/tun c 10 200; chmod 666 /dev/tun; logcat -G 16M' 2>/dev/null
# It asks for names the plain way, so that they still come while the computers of the network are cut off.
inside 'settings put global private_dns_mode off'
gate=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
inside "ip route add $gate/32 dev eth0 table 77; ip rule add to $gate/32 lookup 77 pref 9000"
serial=$(adb get-serialno)

echo "== a stand-in for our server, for later: only this phone believes it"
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=api.iogrid.org -addext subjectAltName=DNS:api.iogrid.org -keyout stand-in.key -out stand-in.pem 2>/dev/null
believed=$(openssl x509 -subject_hash_old -noout -in stand-in.pem).0
inside 'mkdir -p /data/local/tmp/ca; cp /apex/com.android.conscrypt/cacerts/* /data/local/tmp/ca/'
docker cp -q stand-in.pem "iogrid-phone:/data/local/tmp/ca/$believed" 2>/dev/null || docker exec -i iogrid-phone /system/bin/sh -c "cat >/data/local/tmp/ca/$believed" <stand-in.pem
# Its nsenter takes every option for its own.
inside 'chmod 755 /data/local/tmp/ca; chmod 644 /data/local/tmp/ca/*
  echo "mount --bind /data/local/tmp/ca /apex/com.android.conscrypt/cacerts" >/data/local/tmp/believe.sh
  for p in $(pidof zygote64) $(pidof zygote); do nsenter --mount=/proc/$p/ns/mnt /system/bin/sh /data/local/tmp/believe.sh && echo "believed by what $p starts"; done'
curl -s -m 20 https://api.iogrid.org/v1/vpn/regions >regions.json; wc -c regions.json
server=$(python3 -I -c 'import socket; print(socket.gethostbyname("api.iogrid.org"))')
sudo -n nsenter -t "$phone" -n python3 -I "$PWD/stand-in.py" "$PWD" >stand-in.log 2>&1 &
stand_in() { table -t nat "$1" OUTPUT -p tcp -d "$server" --dport 443 -j DNAT --to-destination 127.0.0.1:8443; }

adb install -r app.apk
other=$(uid org.chromium.webview_shell); echo "another app: $other, our app: $(uid $app)"
table -I OUTPUT 1 -o eth0 -p tcp -d $knock --dport 80 --tcp-flags SYN,ACK SYN || exit 1
inside "pm grant $app android.permission.POST_NOTIFICATIONS; appops set $app ACTIVATE_VPN allow; logcat -c"
echo "== without the VPN: the counter counts"; falls 5 : "nothing" 1; trace
front 4; hand tap Start; sleep 2; hand tap Connect; settle; words; trace
echo "== with the VPN"; falls 5 : "nothing" 1

echo "== killed, with another app in front"
home; falls 20 "kill -9 \$(pidof $app)" killed; trace
echo "== killed once more, its page in front"
sleep 12; front; falls 20 "kill -9 \$(pidof $app)" killed; trace; front; words; says
echo "== killed while nobody answers"
sleep 12; home; cut_app all; falls 60 "kill -9 \$(pidof $app)" killed; trace
front; words; says; pic 1-nobody; mend_app; settle; words 200; trace
echo "== another choice of what is blocked: the one change that needs another tunnel"
tunnels() { echo "   tunnels that Android has opened up to now: $(inside "logcat -d -v time" 2>/dev/null | grep -c "Established by $app")"; }
tunnels; front; hand tap Protection; sleep 1; hand tap "Ads and trackers"; falls 12 : nothing 6; tunnels
hand tap Nothing; sleep 1; inside 'input keyevent KEYCODE_BACK'; settle; trace
echo "== both processes killed at once: Android starts nothing, and its clock does so after about a minute"
both="kill -9 \$(pidof $app) \$(pidof $app:keeper)"
sleep 12; home; falls 150 "$both" killed 5; says; trace
echo "-- once more, and somebody opens the page"
sleep 5; home; inside "$both"; sleep 3; says; front 5; words 200; settle; words 200; says; trace
echo "-- once more, and somebody taps Disconnect on the line that Android has left standing"
sleep 5; home; inside "$both"; sleep 3; says; inside "am broadcast -n $app/.tunnel.EndReceiver"; sleep 3; echo "-- now"; says
sleep 90; echo "-- after the clock has looked"; says; front; words 200; hand tap Connect; settle
echo "== the app is updated"
sleep 12; home; falls 25 update "the update begins"; front; words 200; says; trace
hand has Disconnect >/dev/null || { hand tap Connect; settle; }

echo "== a change to Extra privacy whose computers do not answer"
cut_app computers; hand tap Protection; sleep 1; hand tap "Extra privacy*"; falls 30 : nothing 6
inside 'input keyevent KEYCODE_BACK'; sleep 2; words; says; pic 2-double; trace
mend_app; settle; words; trace; tunnels
echo "-- killed while it goes through two"; home; falls 20 "kill -9 \$(pidof $app)" killed; front; settle; words; tunnels; trace
hand tap Protection; sleep 1; hand tap "Extra privacy*"; sleep 1; inside 'input keyevent KEYCODE_BACK'; settle; words 200; tunnels

echo "== what is free is used up (the stand-in says so), and the computer goes"
stand_in -I; cut_app computers; falls 75 : nothing 6; words; says; pic 3-used; trace
inside "logcat -d -v time" 2>/dev/null >out/log-used.txt; tail -5 stand-in.log
echo "-- killed then"; home; falls 20 "kill -9 \$(pidof $app)" killed; front; words; says; trace
mend_app; stand_in -D
hand tap Disconnect; sleep 4; words 200; trace
echo "-- another app asks for the VPN by the name of the page"
inside "am start -W -n $app/.MainActivity -a $app.CONNECT" >/dev/null; sleep 5; words 200
echo "-- the number of the phone, hidden and shown"
hand tap Protection; sleep 1
for _ in 1 2 3 4; do inside 'input swipe 540 1900 540 500 200'; sleep 1; done
number() { words 900 | grep -o 'Your number.*' | sed -E 's/[0-9]{4} /#### /g'; }
number; pic 5-number; hand tap Show; sleep 1; number; pic 6-shown
inside 'input keyevent KEYCODE_BACK'; sleep 1
hand tap Connect; settle; words 200; trace

echo "== a phone without a network"
inside 'ip addr show eth0; ip route show table all | grep eth0; ip rule' >out/network.txt
inside 'dumpsys connectivity' | grep -E "NetworkAgentInfo|NetworkRequest.*VPN" | cut -c1-200 | short | head -6
# adb needs the network too: here only the picture and the notification speak.
inside 'ip link set eth0 down'; sleep 3; says; sleep 6; says; pic 4-offline; sleep 12; says
inside 'dumpsys connectivity' | grep -E "NetworkAgentInfo" | cut -c1-200 | short | head -6
inside "ip link set eth0 up; ip route add $gate/32 dev eth0 table 77"; sleep 8; says; pic 7-back
adb disconnect "$serial" >/dev/null; adb connect "$serial"
inside 'dumpsys connectivity' | grep -E "NetworkAgentInfo" | cut -c1-200 | short | head -6
settle 10; words; trace
inside "logcat -d -v time" 2>/dev/null >out/log-end.txt
grep -E "FATAL|AndroidRuntime: |Vpn  |Vpn\(|ioGrid|ActivityManager.*$app" out/log-end.txt | tail -60 | cut -c1-230 | short
echo "== end"
