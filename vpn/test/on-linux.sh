#!/usr/bin/env bash
# The VPN for a whole computer, tried on a Linux that is thrown away afterwards, against the live service.
# It changes the system and uses less than 100 MB of somebody's line at home, so never on a computer that is used. As root.
# A connection from outside, as of ssh, ends when the VPN goes on: start it as a service there, and read build/result.txt.
# on-qemu.sh runs it in a machine of its own. The addresses that it sees are homes: it says "same" or "another" and the
# country, and hides every address in what it prints.
#
#   [NAMES=file] [SIGN_IN=file] on-linux.sh [place] [other place]      NAMES=file: without systemd-resolved
#
# SIGN_IN is a file with the line with which a test account of ours signs in to the service ({"do":"sign-in",...}). The
# mail and its digits are played (test/standin), the key is real. Without it the VPN cannot go on, and only what comes
# before that is tried.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit
mkdir -p build
if [ -z "${HIDDEN:-}" ]; then
  # Those of a network inside a house or a computer stay, and a few that everybody knows.
  known='(10|127|224|255)\.|192\.168\.|172\.30\.|1\.1\.1\.1|1\.0\.0\.1|0\.0\.0\.0|8\.8\.8\.8|203\.0\.113\.'
  HIDDEN=1 bash "$0" "$@" 2>&1 | sed -u -E "s/(^|[^0-9.])($known)/\1\x01\2/g; s/(^|[^0-9.\x01])[0-9]+(\.[0-9]+){3}/\1<address>/g; s/\x01//g
    s/\b([0-9a-f]{1,4}:){3,7}[0-9a-f:]*/<address>/g; s/\b[23][0-9a-f]{3}:[0-9a-f:]+/<address>/g" | tee build/said.txt
  exit "${PIPESTATUS[0]}"
fi
bad=0
part() { echo; echo "== $(date +%H:%M:%S) $1"; }
check() { # <what should be> <command...>
  if "${@:2}"; then echo "ok    $1"; else echo "WRONG $1"; bad=$((bad + 1)); fi
}
is() { [ "$1" = "$2" ]; }
same() { [ -n "$1" ] && [ "$1" = "$2" ]; }
isnt() { [ -n "$1" ] && [ "$1" != "$2" ]; }
now() { date +%s.%N; }
since() { awk -v a="$1" -v b="$(now)" 'BEGIN {printf "%.2f s", b - a}'; }
trace=https://www.cloudflare.com/cdn-cgi/trace
seen() { awk -F= '/^ip=/{a=$2} /^loc=/{l=$2} END{print a, l}'; }
asks() { runuser -u "$1" -- curl -s -m 15 "${@:2}" $trace | seen; }
box() { ip netns exec box "$@"; } # a container
field() { iogrid-vpn status --json | sed -E "s/.*\"$1\":\"?([^\",}]*).*/\1/"; }
until_() { for _ in {1..40}; do sleep 1; [ "$(field state 2>/dev/null)" = "$1" ] && return; done; } # a slow computer needs its time
has() { command -v "$1" >/dev/null; }
systemd() { [ -d /run/systemd/system ]; }
provider() { # as ioGrid's program, a service of the system. The VPN needs a moment to hear of it. SELinux: only into a pipe
  if systemd; then
    systemd-run --quiet --pipe --wait --collect --unit=iogridd -p User=iogrid bash -c 'sleep 5; "$@"' - "$@"
  else
    runuser -u iogrid -- "$@"
  fi
}
log=/var/log/iogrid-vpn.log
said() { if systemd; then journalctl -u iogrid-vpn --no-pager -o cat _COMM=iogrid-vpn; else cat $log; fi; }
me=person
# Everything about the network that the VPN might change.
network() {
  local family
  for family in -4 -6; do
    ip $family rule
    ip $family route show table all | sed -E 's/ (nhid|expires) [0-9]+(sec)?//g; s/ +$//' | sort
  done
  ip -o link | awk -F': ' '{print $2}'
  nft list ruleset
  stat -c '%N %a %U %i' /etc/resolv.conf; cat /etc/resolv.conf; ls /etc/resolv.conf*
  if has resolvectl; then resolvectl dns | sort; resolvectl domain | sort; fi 2>&1 # the newest ones change the order
}
watch() { # <file> <filter>
  tcpdump -nn -i "$card" -l "$2" >"build/$1" 2>build/tcpdump.txt &
  for _ in {1..20}; do sleep 0.5; grep -q listening build/tcpdump.txt && return; done
  echo "tcpdump does not begin"; cat build/tcpdump.txt
}
unwatch() { sleep 2; pkill tcpdump; sleep 0.5; } # it gets its packets once a second
went() { grep -E ' IP6? ' "build/$1" | grep -v -c -F -- "$server"; }
name() { getent ahosts "a$RANDOM$RANDOM.example.org" >/dev/null; }

part "where"
[ "$(id -u)" = 0 ] || { echo "It needs root."; exit 2; }
grep PRETTY_NAME /etc/os-release; uname -rm
if has apt-get; then
  for _ in {1..60}; do flock -n /var/lib/dpkg/lock-frontend true && break; sleep 2; done
  { apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y curl tcpdump bind9-dnsutils nftables python3; } >build/tools.txt 2>&1 || tail build/tools.txt
elif has dnf; then
  dnf install -y curl tcpdump bind-utils nftables iproute python3 >build/tools.txt 2>&1 || tail build/tools.txt
elif has apk; then
  apk add coreutils findutils diffutils curl tcpdump bind-tools nftables iproute2 iputils-ping python3 runuser shadow sed gawk grep procps-ng >build/tools.txt 2>&1 || tail build/tools.txt
  [ -e /dev/net/tun ] || modprobe tun # its service does that too, and here the tests come first
elif has pacman; then
  pacman -Sy --noconfirm curl tcpdump bind nftables iproute2 python >build/tools.txt 2>&1 || tail build/tools.txt
fi
default() { ip "$1" route show default | head -1 | sed -E 's/ (nhid|expires) [0-9]+(sec)?//g'; }
way=$(default -4) way6=$(default -6)
card=$(sed -E 's/.* dev ([^ ]+).*/\1/' <<<"$way") router=$(sed -E 's/.* via ([^ ]+).*/\1/' <<<"$way")
servers=$({ resolvectl dns 2>/dev/null; grep ^nameserver /etc/resolv.conf; } | grep -oE '([0-9]+\.){3}[0-9]+' | grep -v '^127\.' | sort -u)
if [ "${NAMES:-}" = file ] && systemctl is-active --quiet systemd-resolved; then
  systemctl disable --now systemd-resolved 2>/dev/null
  rm /etc/resolv.conf
  # shellcheck disable=SC2086 # one line for each
  printf 'nameserver %s\n' $servers >/etc/resolv.conf
fi
echo "card $card router $router, IPv6 ${way6:+is there}; names: $(systemctl is-active systemd-resolved 2>/dev/null || true) $(stat -c %N /etc/resolv.conf)"

part "the program"
kind=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
if has go; then
  CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=trial" -o "build/iogrid-vpn-$kind" ./cmd/iogrid-vpn || exit 1
  CGO_ENABLED=0 go build -o "build/open-$kind" test/open.go && CGO_ENABLED=0 go test -c -o "build/on-linux-$kind" ./computer || exit 1
  CGO_ENABLED=0 go build -o "build/standin-$kind" ./test/standin || exit 1
fi
ls build/{iogrid-vpn,open,on-linux}-"$kind" || exit 1
id iogrid 2>/dev/null || useradd --system --shell /usr/sbin/nologin iogrid
useradd --create-home --shell /bin/bash $me
uid=$(id -u $me)
# A container as Docker makes one.
sysctl -qw net.ipv4.ip_forward=1
cp /etc/resolv.conf build/resolv.conf
ip netns add box && ip link add br-box type bridge && ip link add box0 type veth peer name eth0 netns box
ip link set box0 master br-box up; ip addr add 172.30.0.1/24 dev br-box; ip link set br-box up
ip -n box addr add 172.30.0.2/24 dev eth0; ip -n box link set eth0 up; ip -n box route add default via 172.30.0.1
mkdir -p /etc/netns/box; echo "nameserver $(head -1 <<<"$servers")" >/etc/netns/box/resolv.conf
boxRules() { nft "add table ip box; add chain ip box out { type nat hook postrouting priority 100; }; add rule ip box out ip saddr 172.30.0.0/24 oifname != br-box masquerade"; }
boxRules
server=$(getent ahosts api.iogrid.org | awk '{print "> " $1 ".443:"}' | sort -u) # the service talks to it at the card
read -r home from < <(asks $me); echo "this computer goes out in $from"
check "there is internet" test -n "$home"
read -r beside _ < <(box curl -s -m 15 $trace | seen); check "the container goes out there" same "$beside" "$home"
ping -c 2 -W 4 "$router" >/dev/null; pings=$?; echo "the router answers a ping: exit $pings"
names="port 53 or port 853"
for s in $servers; do names+=" or (dst host $s and dst port 443)"; done
watch names.txt "$names"; name; unwatch
check "without the VPN a name is seen at the card, so the look below can see one" test "$(went names.txt)" != 0
network >build/before.txt

part "what needs a tunnel of the test's own"
"build/on-linux-$kind" -test.v -test.run OnLinux >build/kernel.txt 2>&1
check "nobody comes in through the tunnel, and the rest of system_linux_test.go" is $? 0
grep -E '^(--- |PASS|FAIL)|FAIL:|_test\.go:[0-9]+: [^=]' build/kernel.txt
network >build/tests.txt; check "nothing of the network has changed" diff build/before.txt build/tests.txt

part "install"
"build/iogrid-vpn-$kind" install; echo "exit $?"; hash -r; until_ off
iogrid-vpn status --json; ls -l /run/iogrid-vpn /usr/local/bin/iogrid-vpn
check "it is off" is "$(field state)" off
check "its folder is for the system alone" is "$(stat -c '%U %a' /var/lib/iogrid-vpn /var/lib/iogrid-vpn/state.json | tr '\n' ' ')" "root 700 root 600 "
systemd || check "the log is for the system alone" is "$(stat -c '%U %a' $log)" "root 600"
check "it may change the network, and nothing else of the system" is "$(awk '/^Cap(Eff|Bnd)/{print $2}' "/proc/$(pgrep -f 'iogrid-vpn serve$' | tail -1)/status" | sort -u)" 0000000000001000
network >build/installed.txt
check "nothing of the network has changed" diff build/before.txt build/installed.txt
iogrid-vpn places | head -50
first=${1:-} second=${2:-}

part "the sign-in, with our server played here"
state() { echo "$(field state) $(field reason)"; }
email=somebody@example.org session=/root/.local/state/iogrid-vpn/session
sign_in() { printf '%s\n' "$@" | iogrid-vpn sign-in >build/signin.txt 2>&1; }
so() { curl -fs -m 5 -o /dev/null "$IOGRID_VPN_SERVER/trial/$1"; }
devices() { curl -fs -m 5 "$IOGRID_VPN_SERVER/trial/devices"; }
as_me() { runuser -u $me -- env HOME=/home/$me iogrid-vpn "$@"; }
ask_played() { # the service asks the one who plays our server, until it is installed again
  local file
  for file in /etc/systemd/system/iogrid-vpn.service /etc/init.d/iogrid-vpn; do
    [ ! -e $file ] || sed -i "s|=serve\$|=\"serve --server http://$played\"|; s|iogrid-vpn serve\$|& --server http://$played|" $file
  done
  if systemd; then systemctl daemon-reload; systemctl restart iogrid-vpn; else rc-service iogrid-vpn restart; fi
  sleep 2; until_ off
}
# The service asks past the tunnel, at the card of the network, so the one who plays our server is there.
played=$(ip -4 -o addr show "$card" | awk '{sub("/.*", "", $4); print $4; exit}'):8790
export IOGRID_VPN_SERVER=http://$played # for the command
"build/standin-$kind" "$played" >build/standin.txt 2>&1 & plays=$!
ask_played
iogrid-vpn on; check "nobody is signed in: it does not go on, and says so" is "$? $(state)" "1 failed signed_out"
sign_in somebody $email 000000 "" 123456; rc=$?; cat build/signin.txt; echo
check "a wrong address and a wrong code have their sentence" is "$(grep -c -e 'not an email address' -e 'That is not the code' build/signin.txt)" 2
check "then somebody is signed in, and has 2 GRID" is "$rc $(grep -c -e "Signed in as $email" -e '2\.00 GRID' build/signin.txt) $(field signed_in)" "0 2 true"
check "nobody else reads the key" is "$(stat -c '%U %a' /var/lib/iogrid-vpn /var/lib/iogrid-vpn/state.json | tr '\n' ' ')" "root 700 root 600 "
check "nor the sign-in" is "$(stat -c '%U %a' "$(dirname $session)" $session | tr '\n' ' ')" "root 700 root 600 "
if said | grep -e iog_ -e renews- -e opens- -e $email; then false; fi; check "and the log has none of it" is $? 0
usermod -aG iogrid-vpn $me
check "another account is not signed in by that, and hears that somebody else is" grep -q '"signed_in":false,.*"other":"uses"' <(as_me status --json)
as_me status; check "also in words" is $? 0
as_me on; check "and does not use it" is $? 1
gpasswd -d $me iogrid-vpn >/dev/null
so used-up; iogrid-vpn on; check "the GRID is used up: it says so, and does not go on" is "$? $(state) $(field signed_in)" "1 failed balance_empty true"
so given; so signed-out; iogrid-vpn on; check "signed out on another device: it says so, and goes on with nothing else" is "$? $(state) $(field signed_in)" "1 failed signed_out false"
sign_in $email 123456; check "signed in again" is "$? $(field signed_in)" "0 true"
if systemd; then systemctl restart iogrid-vpn; else rc-service iogrid-vpn restart; fi
sleep 2; until_ off; check "the service starts anew: still, and off" is "$(field state) $(field signed_in)" "off true"
iogrid-vpn sign-out; check "signed out, and nothing of it is left" is "$? $(field signed_in) $(ls $session 2>/dev/null)" "0 false "
mine=/home/$me/.local/state/iogrid-vpn/session
usermod -aG iogrid-vpn $me
printf '%s\n' $email 123456 | as_me sign-in >build/signin.txt 2>&1; check "another account signs in for itself" is "$? $(devices) $(stat -c %U $mine)" "0 1 $me"
iogrid-vpn uninstall; check "uninstalled by root: this computer is out of their account too" is "$? $(devices) $(ls $mine 2>/dev/null)" "0 0 "
"build/iogrid-vpn-$kind" install; hash -r; ask_played
printf '%s\n' $email 123456 | as_me sign-in >build/signin.txt 2>&1; check "installed and signed in again" is "$? $(devices)" "0 1"
kill $plays; wait $plays 2>/dev/null
iogrid-vpn uninstall >build/gone.txt 2>&1; rc=$?; cat build/gone.txt
check "uninstalled while our server is away: it says what is left, and keeps the sign-in for the next time" is "$rc $(grep -c 'still in the ioGrid account' build/gone.txt) $(stat -c %U $mine)" "0 1 $me"
rm -r "$(dirname $mine)"; gpasswd -d $me iogrid-vpn >/dev/null
"build/iogrid-vpn-$kind" install; hash -r; until_ off; check "the service asks our real server again" test "$(pgrep -fc 'iogrid-vpn serve$')" != 0
network >build/signin-after.txt; check "nothing of the network has changed by that" diff build/before.txt build/signin-after.txt
if [ -z "${SIGN_IN:-}" ]; then
  iogrid-vpn uninstall; check "uninstalled, and nothing is left" is "$? $(ls -A /var/lib/iogrid-vpn 2>/dev/null)" "0 "
  echo "NOT RUN: everything with the VPN on, without SIGN_IN"
  part "$bad wrong"; echo "$bad wrong" >build/result.txt; [ "$bad" = 0 ]; exit
fi
export IOGRID_VPN_SERVER=http://127.0.0.1:8791
"build/standin-$kind" 127.0.0.1:8791 "$SIGN_IN" >build/standin.txt 2>&1 & disown; sleep 1
sign_in $email 123456; check "signed in, with the key of a test account" is "$? $(field signed_in)" "0 true"

part "on"
# shellcheck disable=SC2086 # no place is no word
begun=$(now); iogrid-vpn on "$first"; rc=$?; echo "after $(since "$begun")"
check "on" is $rc 0
if [ $rc != 0 ]; then said | tail -n 30; network | diff build/before.txt - | head -60; exit 1; fi
iogrid-vpn status --json
first=$(field place)
read -r there in < <(asks $me); echo "a website sees $([ "$there" = "$home" ] && echo "the same address" || echo "another address"), in $in"
check "a website sees another address" isnt "$there" "$home"
read -r root _ < <(asks root); check "root goes out there too" same "$root" "$there"
read -r inside _ < <(box curl -s -m 15 $trace | seen); check "the container goes out there too" same "$inside" "$there"
read -r beside _ < <(provider curl -s -m 15 $trace | seen); check "ioGrid's program keeps its own address" same "$beside" "$home"
network | diff build/before.txt - | head -150

part "nothing goes past the tunnel"
watch past.txt "not dst host $router and ((ip and tcp[tcpflags] & tcp-syn != 0 and src host $(ip -4 -o addr show "$card" | awk '{sub("/.*", "", $4); print $4; exit}')) or udp dst port 443 or (ip6 and (tcp or icmp6[0] = 128)))"
watch names.txt "$names"
for _ in 1 2 3; do name; box getent ahosts "b$RANDOM.example.org" >/dev/null; done
curl -s -m 15 -o /dev/null -w 'a page by its name: %{http_code}, its name after %{time_namelookup} s\n' https://example.com/
begun=$(now); curl -6 -s -m 8 -o /dev/null 'https://[2606:4700:4700::1111]/'; rc=$?; echo "over IPv6: exit $rc after $(since "$begun")"
check "IPv6 is closed" test $rc != 0
ping -6 -c 1 -W 2 2606:4700:4700::1111 >/dev/null 2>&1
curl -s -m 90 -o /dev/null -w '20 MB through the tunnel: %{http_code}, %{size_download} bytes, %{speed_download} bytes a second\n' 'https://speed.cloudflare.com/__down?bytes=20000000'
box curl -s -m 60 -o /dev/null -w '2 MB for the container: %{http_code}, %{size_download} bytes\n' 'https://speed.cloudflare.com/__down?bytes=2000000' | tee build/2mb.txt
check "2 MB come to the container" grep -q '200, 2000000 bytes' build/2mb.txt
ping -c 2 -W 4 "$router" >/dev/null; check "the router answers as before" is $? "$pings"
unwatch
check "no name is asked past the tunnel" is "$(went names.txt)" 0; head -5 build/names.txt
check "no connection begins beside the tunnel" is "$(went past.txt)" 0; head -5 build/past.txt

part "a network that means ill"
ip route add 1.0.0.1/32 via "$router"; sleep 2
watch ill.txt "host 1.0.0.1 or host 1.1.1.1 or host 8.8.8.8 or port 53"
read -r ill _ < <(curl -s -m 8 https://1.0.0.1/cdn-cgi/trace | seen); check "a route of its own for one address changes nothing" same "$ill" "$there"
curl -s -m 4 -o /dev/null --interface "$card" https://1.1.1.1/; check "a program that asks for the card: refused" test $? != 0
box curl -s -m 4 -o /dev/null https://1.0.0.1/
dig +time=2 +tries=1 "@$router" example.com >/dev/null; dig -b "$(ip -4 -o addr show "$card" | awk '{sub("/.*", "", $4); print $4; exit}')" +time=2 +tries=1 @8.8.8.8 example.com >/dev/null; unwatch
check "nothing has gone out at the card" is "$(went ill.txt)" 0; head -5 build/ill.txt
check "it is still on" is "$(field state)" on
ip route del 1.0.0.1/32

part "another program changes the network"
watch past.txt "host 1.1.1.1 or port 53"
ip rule del pref 5208; ip -6 rule del pref 5208; ip route flush table 26983
for _ in {1..8}; do curl -s -m 1 -o /dev/null https://1.1.1.1/; sleep 0.5; done; sleep 4
check "our rules and routes taken away: they are there again" is "$(ip rule show pref 5208; ip -6 rule show pref 5208; ip route show table 26983 default | awk '{print $1, $3}')" "$(grep -h ^5208 <(ip rule) <(ip -6 rule); echo "default $(ip -o link | grep -o 'iogrid-vpn[0-9]*' | head -1)")"
nft flush ruleset; sleep 1
check "the firewall emptied: ours is still there" grep -q refuse <(nft list table inet iogrid-vpn)
nft delete table inet iogrid-vpn 2>/dev/null; check "nobody else can take it away" test $? != 0
boxRules; sleep 6
if systemctl is-active --quiet systemd-resolved; then
  resolvectl revert "$(ip -o link | grep -o 'iogrid-vpn[0-9]*' | head -1)"
else
  cat build/resolv.conf >/etc/resolv.conf.new
  sed -i "s/^\('.etc.resolv.conf' .*\) [0-9]*$/\1 $(stat -c %i /etc/resolv.conf.new)/" build/before.txt # from now on it is this file
  mv /etc/resolv.conf.new /etc/resolv.conf
fi
sleep 7; unwatch
check "nothing has gone out at the card" is "$(went past.txt)" 0; head -5 build/past.txt
check "names are answered" grep -q . <(getent ahosts example.com)
check "the VPN is on" is "$(field state)" on
read -r again _ < <(asks $me); check "at the same address" same "$again" "$there"

part "ioGrid's program"
provider curl -s -m 60 -o /dev/null -w '5 MB: %{http_code}, %{size_download} bytes, %{speed_download} bytes a second\n' 'https://speed.cloudflare.com/__down?bytes=5000000' | tee build/5mb.txt
check "5 MB come to it" grep -q '200, 5000000 bytes' build/5mb.txt
watch port.txt "udp and host 8.8.8.8"
provider dig -b 0.0.0.0#45678 +time=5 +tries=2 +short @8.8.8.8 example.com | cat >build/dig.txt; sleep 1; unwatch
check "UDP works for it" grep -q '^[0-9]' build/dig.txt
check "and keeps its port" grep -q '\.45678 > ' build/port.txt
if systemd; then
  read -r beside _ < <(asks iogrid); check "who only has the number of its account, as a container can, does not go past" test "$beside" != "$home"
  loginctl enable-linger $me; for _ in {1..30}; do [ -S "/run/user/$uid/systemd/private" ] && break; sleep 1; done
  # The service of a person, which has the account of that person.
  asPerson() {
    local units=/home/$me/.config/systemd/user
    runuser -u $me -- mkdir -p $units
    printf '[Service]\nType=oneshot\nExecStart=/bin/bash -c "sleep 5; curl -s -m 15 -o /home/%s/%s.txt %s"\n' $me "$1" $trace >"$units/$1.service"
    for what in daemon-reload "start $1.service"; do
      # shellcheck disable=SC2086 # two words
      runuser -u $me -- env "XDG_RUNTIME_DIR=/run/user/$uid" systemctl --user $what
    done
    seen <"/home/$me/$1.txt"
  }
  read -r beside _ < <(asPerson iogridd); check "as the service of a person it keeps its own address too" same "$beside" "$home"
  read -r beside _ < <(asPerson another); check "another service of that person does not" same "$beside" "$there"
  read -r beside _ < <(systemd-run --quiet --pipe --wait --collect --unit=iogrid-programs bash -c "sleep 5; curl -s -m 15 $trace" | seen)
  check "what it starts for customers goes straight out" same "$beside" "$home"
fi

part "who may ask"
for who in iogrid nobody $me; do runuser -u "$who" -- iogrid-vpn off; check "$who may not switch it off" is $? 1; done
check "it is still on" is "$(field state)" on
# Eight accounts that may not ask connect again and again, each as fast as it can, and keep what they have got.
python3 -c '
import os, resource, socket
resource.setrlimit(resource.RLIMIT_NOFILE, (1024, 1024))
for number in range(65534, 65542):
    if os.fork() == 0:
        os.setgroups([]); os.setgid(number); os.setuid(number)
        held = []
        while True:
            s = socket.socket(socket.AF_UNIX); s.settimeout(5)
            try: s.connect("/run/iogrid-vpn/iogrid-vpn.sock")
            except OSError: pass
            held = held[-900:] + [s]
os.wait()' &
sleep 10; begun=$(now); through=0
for _ in 1 2 3 4 5; do iogrid-vpn status >/dev/null && through=$((through + 1)); done
echo "asked five times while eight accounts knock: $(since "$begun")"
check "root gets through" is $through 5
if systemd && [ -e /dev/tty1 ]; then
  # shellcheck disable=SC2016 # expanded by the shell of that session
  systemd-run --quiet --pipe --wait --collect -p User=$me -p PAMName=login -p TTYPath=/dev/tty1 \
    -E XDG_SEAT=seat0 -E XDG_VTNR=1 -E XDG_SESSION_TYPE=tty -E XDG_SESSION_CLASS=user bash -c 'loginctl show-session "$XDG_SESSION_ID" -p Seat -p Active -p Class -p Type; iogrid-vpn status'
  check "who sits at this computer may" is $? 0
  sleep 3; iogrid-vpn on "$first" # somebody else sat down, and then it ends: it is not their account
fi
usermod -aG iogrid-vpn $me
runuser -u $me -- iogrid-vpn status; check "without a screen: who is in the group may" is $? 0
check "and the eight still knock" is "$(pgrep -fc 'range[(]65534')" 9; pkill -f 'range[(]65534'; wait %% 2>/dev/null
python3 -c 'import socket; s = socket.socket(socket.AF_UNIX); s.settimeout(3); s.connect("/run/iogrid-vpn/iogrid-vpn.sock"); s.sendall(b"{\"do\":\"on\",\"place\":\"../x\"}\n{\"do\":\"x\"}\n"); print(s.recv(4096).decode())'

look() { # one line for each request, as fast as they come: whose address a website sees
  while [ ! -e build/stop ]; do
    a=$(curl -s -m 2 https://1.1.1.1/cdn-cgi/trace | awk -F= '/^ip=/{print $2}')
    case "$a" in "$home") a=own;; "$there") a=first;; "") a=none;; *) a=other;; esac
    awk -v a="$1" -v b="$(now)" -v w=$a 'BEGIN {printf "%.1f %s\n", b - a, w}'
  done
}
looked() { awk '$2 != was {printf "%s%s from %s s", (NR > 1 ? ", " : ""), $2, $1; was = $2} END {print ""}' "$1"; }

part "another place"
[ -n "$second" ] || second=$(iogrid-vpn places | awk '{print $1}' | grep -v "^$first$" | grep -E 'frankfurt|london|paris|milan|stockholm|virginia|california' | head -1)
rm -f build/stop; begun=$(now); look "$begun" >build/move.txt & sleep 1
iogrid-vpn on "$second"; rc=$?; echo "after $(since "$begun"), 1 s of it waiting"; sleep 2; touch build/stop; wait %% 2>/dev/null
check "moved to $second" is $rc 0
echo "what a website saw: $(looked build/move.txt)"
check "never the own address" is "$(grep -c own build/move.txt)" 0
read -r two in < <(asks $me); echo "now in $in"; check "another address again" isnt "$two" "$home"
read -r beside _ < <(provider curl -s -m 15 $trace | seen); check "ioGrid's program keeps its own address" same "$beside" "$home"
iogrid-vpn on xx-nowhere; check "a place that is not there: it says so, and stays" is "$? $(field state) $(field place)" "1 on $second"

part "an update while it is on"
rm -f build/stop; begun=$(now); there=$two; look "$begun" >build/update.txt & sleep 1
"build/iogrid-vpn-$kind" install; check "installed" is $? 0; echo "after $(since "$begun"), 1 s of it waiting"
until_ on
sleep 2; touch build/stop; wait %% 2>/dev/null
echo "what a website saw: $(looked build/update.txt)"
check "it goes on by itself" is "$(field state) $(field place)" "on $second"
read -r two _ < <(asks $me); check "another address" isnt "$two" "$home"

part "the network goes away and comes back"
# shellcheck disable=SC2086 # the words of a route
{ ip route del $way; [ -z "$way6" ] || ip -6 route del $way6; sleep 7; iogrid-vpn status; }
check "it says so" is "$(field state) $(field reason)" "connecting offline"
# shellcheck disable=SC2086
{ ip route add $way; [ -z "$way6" ] || ip -6 route add $way6 2>/dev/null; sleep 7; iogrid-vpn status; }
check "it is on again" is "$(field state)" on
read -r again _ < <(asks $me); check "at the same address" same "$again" "$two"

part "kill -9"
# Once in ten minutes it goes on by itself, and the update was such a time.
iogrid-vpn off; iogrid-vpn on "$second"; read -r two _ < <(asks $me)
rm -f build/stop; begun=$(now); there=$two; look "$begun" >build/kill.txt & sleep 1
pkill -9 -f 'iogrid-vpn serve$'; until_ on
sleep 2; touch build/stop; wait %% 2>/dev/null
echo "what a website saw, killed at 1 s: $(looked build/kill.txt)"
check "it goes on by itself" is "$(field state)" on
pkill -9 -f 'iogrid-vpn serve$'; sleep 0.5; read -r back _ < <(asks $me); check "killed again: the own internet is there at once" same "$back" "$home"
until_ failed; iogrid-vpn status
check "and it stays off" is "$(field state) $(field reason)" "failed interrupted"
network >build/killed.txt; check "everything is as before" diff build/before.txt build/killed.txt

part "off, and a program that had a connection open all the time"
OWN=$home "build/open-$kind" 30 >build/open.txt & sleep 4
iogrid-vpn on "$first" && read -r there _ < <(asks $me) && check "on once more" isnt "$there" "$home"
sleep 4; check "the program goes out there too" is "$(tail -1 build/open.txt | awk '{print $2}')" another
begun=$(now); iogrid-vpn off; echo "after $(since "$begun")"; sleep 5
echo "what its website saw: $(looked build/open.txt)"; grep "a new connection" build/open.txt
if grep -qs 'INET_DIAG_DESTROY is not set' "/boot/config-$(uname -r)"; then
  echo "this kernel cannot end a connection of somebody else, so the program waits for its old one"
else
  check "and is back at the own address" is "$(tail -1 build/open.txt | awk '{print $2}')" own
fi
read -r back _ < <(asks $me); check "the own address" same "$back" "$home"
network >build/off.txt; check "everything is as before" diff build/before.txt build/off.txt

part "the folder of the service is deleted while it is on"
iogrid-vpn on "$first"; rm -r /var/lib/iogrid-vpn; iogrid-vpn off; check "off" is "$? $(field state)" "0 off"
read -r back _ < <(asks $me); check "the own address" same "$back" "$home"
network >build/folder.txt; check "everything is as before" diff build/before.txt build/folder.txt
iogrid-vpn on "$first"; rm -rf /var/lib/iogrid-vpn; pkill -9 -f 'iogrid-vpn serve$'; until_ off
read -r back _ < <(asks $me); check "killed in that state: the own address too" same "$back" "$home"
check "it is off, as a new computer" is "$(field state)" off
network >build/folder.txt; check "everything is as before" diff build/before.txt build/folder.txt

part "beside another VPN"
# As wg-quick does it.
ip link add wg77 type wireguard || ip tuntap add wg77 mode tun
ip addr add 10.77.0.1/24 dev wg77; ip link set wg77 up; ip route add default dev wg77 table 51820
# It leads nowhere, but to our server: a real one does that.
for s in $(getent ahostsv4 api.iogrid.org | awk '{print $1}' | sort -u); do ip route add "$s" via "$router" dev "$card" table 51820; done
ip rule add not fwmark 51820 table 51820; ip rule add table main suppress_prefixlength 0; sleep 1
network >build/other.txt
iogrid-vpn on "$first"; check "it does not go on, and says why" is "$? $(field state) $(field reason)" "1 failed no_way_beside"
network >build/other-after.txt; check "the other one has everything as before" diff build/other.txt build/other-after.txt
ip rule del not fwmark 51820 table 51820; ip rule del table main suppress_prefixlength 0; ip route flush table 51820; ip link del wg77; sleep 1

part "uninstall while it is on"
number() { sed -E 's/.*"number":"([0-9]*)".*/\1/' /var/lib/iogrid-vpn/state.json | sha256sum; }
was=$(number); iogrid-vpn on "$first"; systemd || said >build/service.log # it goes too
iogrid-vpn uninstall; check "uninstalled" is $? 0
systemd && said >build/service.log
read -r back _ < <(asks $me); check "the own address" same "$back" "$home"
network >build/gone.txt; check "everything is as before" diff build/before.txt build/gone.txt
check "the key is gone, and the number with it" test ! -e /var/lib/iogrid-vpn
"build/iogrid-vpn-$kind" install; hash -r; until_ off
check "installed again: off, and signed out" is "$(field state) $(field signed_in)" "off false"
check "with another number" isnt "$(number)" "$was"
was=$(number)
if systemd; then systemctl stop iogrid-vpn; else rc-service iogrid-vpn stop; fi
sed -i '0,/{/s//{"paid":"2999-01-01T00:00:00Z",/' /var/lib/iogrid-vpn/state.json # a month from before there were accounts
iogrid-vpn uninstall; check "what was paid stays" is "$? $(ls -A /var/lib/iogrid-vpn) $(number)" "0 state.json $was"
"build/iogrid-vpn-$kind" install; hash -r; until_ off
check "installed again: the same number, and off" is "$(number) $(field state)" "$was off"
iogrid-vpn uninstall --forget; check "uninstalled, with the number" is $? 0
# Until version 255 systemd leaves an empty folder for each closed service in a place of its own, until the next start.
find /etc /usr/local /usr/lib/systemd /run /var/lib /var/log -path /run/systemd/propagate -prune -o -iname '*iogrid*vpn*' -print 2>/dev/null >build/left.txt
check "no file is left" test ! -s build/left.txt; cat build/left.txt
check "no process is left" is "$(pgrep -f 'iogrid-vpn serve$' | wc -l)" 0

part "what the service has said"
if [ -e build/service.log ]; then
  tail -n 60 build/service.log
  check "no place is in it" is "$(grep -c -E -- "$first|$second" build/service.log)" 0
  # Each run of the service knows only its own last line, and it was started anew a few times.
  check "it does not repeat itself" test "$(awk '{$1 = $2 = ""; n += $0 == was; was = $0} END {print n + 0}' build/service.log)" -le 3
fi
part "$bad wrong"
echo "$bad wrong" >build/result.txt
[ "$bad" = 0 ]
