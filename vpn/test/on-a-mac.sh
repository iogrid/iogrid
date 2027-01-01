#!/usr/bin/env bash
# The VPN for a whole computer, tried on a Mac that is thrown away afterwards, against the live service.
# It changes the system and uses less than 100 MB of somebody's line at home, so never on a Mac that is used.
# Needs Homebrew and sudo without a password. The addresses that it sees are homes: it says "same" or "another" and the
# country, and hides every address in what it prints.
#
#   on-a-mac.sh [place] [other place]
# shellcheck disable=SC2024 # what root says goes into files of whoever runs this
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit
mkdir -p build
if [ -z "${HIDDEN:-}" ]; then
  HIDDEN=1 bash "$0" "$@" 2>&1 | perl -pe '$|=1; s/(?<![\d.])(?!10\.66\.|192\.168\.|127\.|1\.1\.1\.1|1\.0\.0\.1|0\.0\.0\.0|224\.|255\.)\d+\.\d+\.\d+\.\d+/<address>/g; s/\b(?:[0-9a-f]{1,4}:){3,7}[0-9a-f:]*/<address>/g'
  exit "${PIPESTATUS[0]}"
fi
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1
unset SSH_CONNECTION # over ssh "on" would ask
bad=0
part() { echo; echo "== $(date +%H:%M:%S) $1"; }
check() { # <what should be> <command...>
  if "${@:2}"; then echo "ok    $1"; else echo "WRONG $1"; bad=$((bad + 1)); fi
}
is() { [ "$1" = "$2" ]; }
same() { [ -n "$1" ] && [ "$1" = "$2" ]; }
isnt() { [ -n "$1" ] && [ "$1" != "$2" ]; }
now() { perl -MTime::HiRes=time -e 'printf "%.2f", time'; }
since() { perl -MTime::HiRes=time -e 'printf "%.2f s", time - $ARGV[0]' "$1"; }
asks() { sudo -n -u "$1" curl -s -m "${2:-8}" "${@:3}" https://www.cloudflare.com/cdn-cgi/trace | awk -F= '/^ip=/{a=$2} /^loc=/{l=$2} END{print a, l}'; }
field() { iogrid-vpn status --json | sed -E "s/.*\"$1\":\"?([^\",}]*).*/\1/"; }
comes() { # <seconds> <state and reason>: waits for them
  local n; for ((n = 0; n < $1 * 2; n++)); do [ "$(field state) $(field reason)" = "$2" ] && echo "after $((n / 2)) s" && return; sleep 0.5; done; return 1
}
own_connection() { [ "$(field state) $(field since)" = "connecting " ] && [ -n "$(field reason)" ]; } # it is wanted, and for now it is not there
# What another VPN may take a copy of, to put it back when it ends: the name servers that the person or the network has set.
settings() {
  local all s; s=$(scutil <<<"show State:/Network/Global/IPv4" | awk '/PrimaryService/{print $3}')
  for all in "State:/Network/Service/$s/DNS" "Setup:/Network/Service/$s/DNS"; do scutil <<<"show $all"; done
  networksetup -listallnetworkservices | tail -n +2 | while read -r s; do networksetup -getdnsservers "${s#\*}"; done
  sudo shasum /Library/Preferences/SystemConfiguration/preferences.plist /etc/hosts
}
our_rules() { sudo pfctl -a com.apple/iogrid-vpn -s rules 2>/dev/null; } # in the firewall
serves() { sudo pkill "-$1" -f 'io.iogrid.vpn serve'; }
me=$(id -un)
card=$(route -n get default | awk '/interface:/{print $2}'); router=$(route -n get default | awk '/gateway:/{print $2}')
# Everything about the network that the VPN might change.
network() {
  netstat -rn | awk '$1 != "" && $NF !~ /^[0-9]+$/' | grep -v -E 'UHLW|expire' | awk '{print $1, $2, $3, $4}' | sort
  scutil --dns; sudo pfctl -s rules 2>/dev/null; sudo pfctl -s nat 2>/dev/null; sudo pfctl -a com.apple/iogrid-vpn -s rules 2>/dev/null
  sudo pfctl -a com.apple/iogrid-vpn -s nat 2>/dev/null; sudo pfctl -a com.apple/iogrid-vpn -s Tables 2>/dev/null; sudo pfctl -s info 2>/dev/null | awk '/^Status/{print $2}'; ifconfig -l
}
watch() { # <file> <filter> [card]
  sudo tcpdump -n -tt -i "${3:-$card}" -l "$2" >"build/$1" 2>build/tcpdump.txt &
  for _ in 1 2 3 4 5 6 7 8 9 10; do sleep 0.5; grep -q listening build/tcpdump.txt && return; done
  echo "tcpdump does not begin"
}
unwatch() { sleep 2; sudo pkill tcpdump; sleep 0.5; } # it gets its packets once a second
# macOS runs the QUIC of some programs outside its own network code, and the firewall sees none of that. With our rules
# there a program gets no new connection of that kind, but one from before can still say goodbye. So that is counted alone.
begun_since() { grep -E ' (IP|ARP)' "build/$1" | grep -v -E 'quic, protected|api\.iogrid\.org'; }

large() { # what name servers answer over UDP to questions with a long answer, in bytes: two of them need more than one packet
  { for ask in '@ns2.apnic.net apnic.net TXT' '@ns5.psu.edu psu.edu TXT' '@a.root-servers.net . DNSKEY +dnssec'; do
    # shellcheck disable=SC2086 # the words of one question
    dig +bufsize=4096 +ignore +notcp +time=3 +tries=3 $ask
  done; } | awk '/MSG SIZE/{print $NF}'
}
in_pieces() { awk '$1 > 1500 {n++} END {print n + 0}' "$1"; }

part "where"
sw_vers; uname -m; echo "card $card router $router; the screen belongs to $(stat -f %Su /dev/console), this is $me"
part "the program"
brew install go >build/brew.log 2>&1 || tail -n 20 build/brew.log
for kind in amd64 arm64; do
  CGO_ENABLED=0 GOARCH=$kind go build -trimpath -ldflags "-X main.version=trial" -o build/iogrid-vpn-$kind ./cmd/iogrid-vpn || exit 1
done
sudo dscl . -create /Groups/_iogrid PrimaryGroupID 451; sudo dscl . -create /Users/_iogrid UniqueID 451
sudo dscl . -create /Users/_iogrid PrimaryGroupID 451; sudo dscl . -create /Users/_iogrid UserShell /usr/bin/false
sudo dscl . -create /Users/_iogrid NFSHomeDirectory /var/empty; sudo dscacheutil -flushcache; id _iogrid
read -r home from < <(asks "$me"); echo "this computer goes out in $from"
check "there is internet" test -n "$home"
ping -c 2 -t 4 "$router" >/dev/null; pings=$?; echo "the router answers a ping: exit $pings"
# macOS asks a name server that can do it over https, on a connection that it has kept from before the VPN.
servers=$(scutil --dns | awk '/nameserver\[/{print $3}' | sort -u | awk '{printf "%sdst host %s", (NR == 1 ? "" : " or "), $1}')
names="dst port 53 or dst port 853 or (dst port 443 and (${servers:-dst host 1.1.1.1}))"
watch names.txt "$names"; dscacheutil -q host -a name "a$RANDOM.example.org" >/dev/null; unwatch
check "without the VPN a name is seen at the card, so the look below can see one" grep -q ' IP' build/names.txt
network >build/before.txt; settings >build/settings.txt
large >build/large.txt; echo "large answers without the VPN: $(tr '\n' ' ' <build/large.txt)bytes"

part "what needs a tunnel of the test's own"
CGO_ENABLED=0 go test -c -o build/on-a-mac ./computer && sudo env ON_A_MAC_TO_THROW_AWAY=yes build/on-a-mac -test.v -test.run OnAMac
check "nobody comes in through the tunnel, and the rest of system_darwin_test.go" is $? 0

part "install"
sudo "build/iogrid-vpn-$(uname -m | sed s/x86_64/amd64/)" install; echo "exit $?"; sleep 1; hash -r
iogrid-vpn status --json; ls -l /var/run/iogrid-vpn.sock /usr/local/bin/iogrid-vpn
check "it is off" is "$(field state)" off
check "the log is for the system alone" is "$(stat -f '%Su %Lp' /var/log/iogrid-vpn.log)" "root 600"
network >build/installed.txt
check "nothing of the network has changed" diff build/before.txt build/installed.txt
iogrid-vpn places | head -50
first=${1:-} second=${2:-}

part "on"
begun=$(now); iogrid-vpn on ${first:+"$first"}; rc=$?; echo "after $(since "$begun")"
check "on" is $rc 0
if [ $rc != 0 ]; then sudo tail -n 30 /var/log/iogrid-vpn.log; network | diff build/before.txt - | head -40; exit 1; fi
sleep 1; iogrid-vpn status >/dev/null; sleep 2; iogrid-vpn status --json
first=$(field place)
read -r there in < <(asks "$me"); echo "a website sees $([ "$there" = "$home" ] && echo "the same address" || echo "another address"), in $in"
check "a website sees another address" isnt "$there" "$home"
read -r root _ < <(asks root); check "root goes out there too" same "$root" "$there"
read -r beside _ < <(asks _iogrid); check "the account of ioGrid's program keeps its own address" same "$beside" "$home"
network | diff build/before.txt - | head -60; sudo pfctl -a com.apple/iogrid-vpn -s nat 2>/dev/null; sudo pfctl -a com.apple/iogrid-vpn -s rules -v 2>/dev/null

part "the code of a month that nobody has paid"
iogrid-vpn month >build/month.txt 2>&1 <<<AAAA-BBBB-CCCC-DDDD-EEEE; cat build/month.txt
check "our real server is asked, and it says so" grep -q 'No paid month has this code' build/month.txt
check "it is still on" is "$(field state)" on

part "the settings of the person"
settings >build/settings-on.txt
check "the name servers in them are those of before, for whoever takes a copy now" cmp build/settings.txt build/settings-on.txt
diff build/settings.txt build/settings-on.txt

part "nothing goes past the tunnel"
watch past.txt "src host $(ipconfig getifaddr "$card") and not dst host $router and (tcp[tcpflags] & tcp-syn != 0 or udp dst port 443)"
watch names.txt "$names"
for n in 1 2 3; do dscacheutil -q host -a name "a$RANDOM.example.org" >/dev/null; done
curl -s -m 8 -o /dev/null -w 'a page by its name: %{http_code}, its name after %{time_namelookup} s\n' https://example.com/
begun=$(now); curl -6 -s -m 8 -o /dev/null 'https://[2606:4700:4700::1111]/'; rc=$?; echo "over IPv6: exit $rc after $(since "$begun")"
check "IPv6 is closed" test $rc != 0
curl -s -m 60 -o /dev/null -w '20 MB through the tunnel: %{http_code}, %{size_download} bytes, %{speed_download} bytes a second\n' 'https://speed.cloudflare.com/__down?bytes=20000000'
ping -c 2 -t 4 "$router" >/dev/null; check "the router answers as before" is $? "$pings"
unwatch
check "no name is asked past the tunnel" is "$(begun_since names.txt | wc -l | tr -d ' ')" 0; head -5 build/names.txt
check "no connection begins beside the tunnel" is "$(begun_since past.txt | wc -l | tr -d ' ')" 0; head -5 build/past.txt

part "packets that are larger than the tunnel takes at once"
tunnel=$(route -n get 1.1.1.1 | awk '/interface:/{print $2}'); watch pieces.txt "udp src port 53 or ip[6:2] & 0x1fff != 0" "$tunnel"
large >build/large-on.txt; unwatch; echo "large answers through it: $(tr '\n' ' ' <build/large-on.txt)bytes"; cut -d' ' -f2- build/pieces.txt | head -12
check "as in a game or a call, all arrive that arrive without it" test "$(in_pieces build/large-on.txt)" -ge "$(in_pieces build/large.txt)"

part "a network that means ill"
sudo route -n add 1.0.0.1/32 "$router" >/dev/null; sleep 6
watch ill.txt "host 1.0.0.1 or port 53"
curl -s -m 4 -o /dev/null https://1.0.0.1/; check "a route of its own for one address: refused" is $? 7
curl -s -m 4 -o /dev/null --interface "$card" https://1.1.1.1/; check "a program that asks for the card: refused" test $? != 0
ping -c 1 -t 2 1.0.0.1 >/dev/null; dig +time=2 +tries=1 "@$router" example.com >/dev/null; nc -u -w 1 1.0.0.1 443 </dev/null; unwatch
check "nothing has gone out at the card" is "$(grep ' IP' build/ill.txt | grep -v -c api.iogrid.org)" 0; head -5 build/ill.txt
check "it is still on" is "$(field state)" on
sudo route -n delete 1.0.0.1/32 >/dev/null
sudo route -n delete -inet6 2000::/3 >/dev/null; sleep 7
check "IPv6 was opened, and is closed again" grep -q REJECT <(route -n get -inet6 2001:db8::1)

part "a second network card"
sudo ifconfig bridge77 create; sudo ifconfig bridge77 inet 10.77.0.1 netmask 255.255.255.0 up
sudo route -n add -net 198.51.100.0/24 10.77.0.2 >/dev/null; sleep 7
check "its network leads to some of the internet, and it is on all the same" is "$(field state)" on
route -n get 198.51.100.1 | grep -E 'gateway|interface'; watch second.txt "host 198.51.100.1 or arp" bridge77
curl -s -m 4 -o /dev/null https://198.51.100.1/; rc=$?; nc -u -w 1 198.51.100.1 443 </dev/null; unwatch; echo "a program there: exit $rc"
check "nothing goes out there, not even the question for its router" is "$rc $(grep -c . build/second.txt)" "$((rc ? rc : 1)) 0"; head -5 build/second.txt
check "the rules are for that card too" grep -q 'on bridge77' <(sudo pfctl -a com.apple/iogrid-vpn -s rules 2>/dev/null)
sudo route -n delete -net 198.51.100.0/24 >/dev/null; sudo ifconfig bridge77 destroy; sleep 7
check "the card has gone, and it is on" is "$(field state)" on

part "another program changes the firewall"
sudo pfctl -d 2>/dev/null; sleep 7
check "switched off: it is on again" grep -q 'Status: Enabled' <(sudo pfctl -s info 2>/dev/null)
sudo pfctl -a com.apple/iogrid-vpn -F rules 2>/dev/null; sleep 7
check "our rules taken away: they are there again" grep -q block <(sudo pfctl -a com.apple/iogrid-vpn -s rules 2>/dev/null)
check "the VPN is on" is "$(field state)" on
sudo pfctl -f /dev/null 2>/dev/null; sleep 7
check "its own rules in the place of Apple's: it does not say on" is "$(field state) $(field reason)" "connecting no_way_beside"
sudo pfctl -f /etc/pf.conf 2>/dev/null; sleep 7
check "Apple's again: on" is "$(field state)" on

part "the account of ioGrid's program"
sudo -u _iogrid scutil <<<"show State:/Network/Service/io.iogrid.vpn/DNS" >build/seen.txt
check "it sees that the VPN is on, and takes no builds then" grep -q ServerAddresses build/seen.txt
sudo -u _iogrid curl -s -m 30 -r 0-4999999 -o /dev/null -w '5 MB: %{http_code}, %{size_download} bytes, %{speed_download} bytes a second\n' https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.6.tar.xz | tee build/5mb.txt
check "5 MB come to it" grep -q '206, 5000000 bytes' build/5mb.txt
watch port.txt "udp and host 8.8.8.8"
sudo -u _iogrid dig -b 0.0.0.0#45678 +time=3 +tries=1 +short @8.8.8.8 example.com >build/dig.txt; sleep 1; unwatch
check "UDP works for it" grep -q '^[0-9]' build/dig.txt
check "and keeps its port" grep -q '\.45678 > ' build/port.txt

part "somebody else at the socket"
for who in _iogrid nobody; do
  sudo -u $who iogrid-vpn off 2>&1 | tee build/who.txt; check "$who may not switch it off, and hears why" grep -q 'Only the person' build/who.txt
done
check "it is still on" is "$(field state)" on
printf '{"do":"on","place":"../x"}\n{"do":"x"}\n' | nc -U -w 2 /var/run/iogrid-vpn.sock

part "an account that knocks without an end"
for _ in {1..12}; do
  sudo -u nobody perl -MSocket -e 'while (1) { socket(S, AF_UNIX, SOCK_STREAM, 0); connect(S, sockaddr_un("/var/run/iogrid-vpn.sock")); close(S) }' &
done; sleep 2
unheard() { local n no=0; for ((n = 0; n < 20; n++)); do "$@" status >/dev/null 2>&1 || no=$((no + 1)); done; echo "$no of 20 not heard"; }
check "the person is heard each time" is "$(unheard iogrid-vpn | tee build/person.txt)" "0 of 20 not heard"; cat build/person.txt
check "and root too" is "$(unheard sudo iogrid-vpn | tee build/root.txt)" "0 of 20 not heard"; cat build/root.txt
iogrid-vpn off; check "it goes off" is $? 0
sudo pkill -u nobody perl; sleep 1; iogrid-vpn on "$first"; check "and on again" comes 40 "on "

part "another person at the screen"
screen=$(stat -f %Su /dev/console)
sudo chown nobody /dev/console; sleep 7; sudo iogrid-vpn status --json | tee build/person.txt
check "it goes off for them" grep -q '"state":"failed".*"reason":"other_person"' build/person.txt
check "they can ask now" sudo -u nobody iogrid-vpn status
iogrid-vpn status; check "and the one before cannot any more" is $? 1
sudo chown "$me" /dev/console; sleep 2; iogrid-vpn on "$first"; check "the first one is back, and switches it on" is "$? $(field state)" "0 on"
sudo chown root /dev/console; sleep 7; check "signed out: it stays on" grep -q '"state":"on"' <(sudo iogrid-vpn status --json)
sudo chown "$screen" /dev/console; sleep 2

look() { # one line for each request, as fast as they come: whose address a website sees
  while [ ! -e build/stop ]; do
    a=$(curl -s -m 2 https://1.1.1.1/cdn-cgi/trace | awk -F= '/^ip=/{print $2}')
    case "$a" in "$home") a=own;; "$there") a=first;; "") a=none;; *) a=other;; esac
    echo "$(perl -MTime::HiRes=time -e 'printf "%.1f", time - $ARGV[0]' "$1") $a"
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
read -r two in < <(asks "$me"); echo "now in $in"; check "another address again" isnt "$two" "$home"
read -r beside _ < <(asks _iogrid); check "the account of ioGrid's program keeps its own address" same "$beside" "$home"
iogrid-vpn on xx-nowhere; check "a place that is not there: it says so, and stays" is "$? $(field state) $(field place)" "1 on $second"

part "the network goes away and comes back"
sudo route -n delete default >/dev/null; sleep 7; iogrid-vpn status
check "it says so" is "$(field state) $(field reason)" "connecting offline"
sudo route -n add default "$router" >/dev/null; sleep 7; iogrid-vpn status
check "it is on again" is "$(field state)" on
read -r again _ < <(asks "$me"); check "at the same address" same "$again" "$two"

part "a hotel"
# Its rules are asked before ours, and ours count where both fit. Nothing gets out or in, and each page is that of the hotel.
mkdir -p build/hotel; echo '<title>Sign in</title>Welcome to the hotel' | tee build/hotel/index.html >build/hotel/hotspot-detect.html
opens() { python3 -m http.server 8099 --bind 127.0.0.1 --directory build/hotel >build/hotel.log 2>&1 & hotel=$!; } # its page
opens
given=$(scutil --dns | awk '/nameserver\[/ && $3 !~ /:/ {print $3}' | sort -u | tr '\n' ' ') # it has name servers
inside="{ 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 $given }"
checks_in() { printf '%s\n' 'rdr pass on lo0 inet proto tcp from any to any port 80 -> 127.0.0.1 port 8099' \
  "block drop on $card inet proto { tcp udp } all" "pass out on $card inet proto { tcp udp } from any to $inside no state" \
  "pass in on $card inet proto { tcp udp } from $inside to any no state" \
  "pass out on $card route-to (lo0 127.0.0.1) inet proto tcp from any to any port 80" | sudo pfctl -a com.apple/hotel -f - 2>/dev/null
  wants=$(sudo pfctl -E 2>&1 | awk '/^Token/{print $3}'); } # pf is off while nobody wants it
signs_in() { sudo pfctl -a com.apple/hotel -F all 2>/dev/null; sudo pfctl -X "$wants" 2>/dev/null; }
page() { curl -s -m 5 http://example.com/ | grep -q 'Welcome to the hotel'; }
falls_silent() { printf '%s\n' "block drop on $card inet proto { tcp udp } all" | sudo pfctl -a com.apple/hotel -f - 2>/dev/null; }
named() { for ((n = 0; n < 30; n++)); do read -r got _ < <(asks "$me" 3); [ -n "$got" ] && break; sleep 0.3; done; }
comes_out() { # a website sees another address, and how long that takes, with its name and without one
  local begun n got waited
  begun=$(now)
  for ((n = 0; n < 30; n++)); do got=$(curl -s -m 3 https://1.1.1.1/cdn-cgi/trace | awk -F= '/^ip=/{print $2}'); [ -n "$got" ] && break; sleep 0.3; done
  waited=$(since "$begun"); echo "without a name after $waited"
  named; echo "with its name after $(since "$begun")"
  [ "${waited%%.*}" -lt 4 ] && isnt "$got" "$home"
}
# The network card stays the same, so only somebody who wants something finds the tunnel silent.
wants_out() { { for _ in {1..90}; do curl -s -m 2 http://example.com/ >/dev/null; sleep 1; done; } & wanting=$!; }
checks_in; wants_out
check "it is on, and the hotel begins: it says so" comes 60 "connecting sign_in"; iogrid-vpn status; kill $wanting 2>/dev/null
check "the page of the hotel opens" page
check "nothing of ours is in the firewall" is "$(our_rules)" ""
signs_in; check "signed in: it goes on by itself" comes 40 "on "
read -r again _ < <(asks "$me"); check "not at the own address" isnt "$again" "$home"
iogrid-vpn off; checks_in; begun=$(now); iogrid-vpn on "$second"; echo "exit $? after $(since "$begun")"
check "switched on in the hotel: it says so" is "$(field state) $(field reason)" "connecting sign_in"
check "the page of the hotel opens" page
iogrid-vpn off; check "off in the hotel" is "$? $(field state)" "0 off"; iogrid-vpn on "$second"
signs_in; check "signed in: it goes on by itself" comes 40 "on "

# macOS may take the router for everybody only after the sign-in. Until then just who asks for the card gets out there.
sudo route -n delete default >/dev/null; sudo route -n add -ifscope "$card" default "$router" >/dev/null; checks_in; wants_out
check "a hotel whose router counts for nobody yet: it says so" comes 60 "connecting sign_in"; kill $wanting 2>/dev/null
check "its page opens for who asks at the card" grep -q 'Welcome to the hotel' <(curl -s -m 5 --interface "$card" http://1.1.1.1/)
sudo route -n delete -ifscope "$card" default >/dev/null; sudo route -n add default "$router" >/dev/null; signs_in
check "signed in: it goes on by itself" comes 40 "on "

part "a network that stops the tunnel once, and has a page for good"
checks_in; wants_out; check "the tunnel is stopped: it says so" comes 60 "connecting sign_in"; kill $wanting 2>/dev/null
# From now on it stops nothing any more, and still answers in the place of every website without https, Apple's page too.
printf '%s\n' 'rdr pass on lo0 inet proto tcp from any to any port 80 -> 127.0.0.1 port 8099' \
  "pass out on $card route-to (lo0 127.0.0.1) inet proto tcp from any to any port 80" | sudo pfctl -a com.apple/hotel -f - 2>/dev/null
check "its page is still there" page
check "the VPN goes on all the same" comes 45 "on "; sleep 10; check "and stays" is "$(field state)" on
check "a page without https is not that of the hotel" grep -q 'Example Domain' <(curl -s -m 8 http://example.com/)
read -r again _ < <(asks "$me"); check "not at the own address" isnt "$again" "$home"
signs_in; kill $hotel; awk '{print $6, $7, $9}' build/hotel.log | sort | uniq -c

part "a hotel that says nothing any more for two minutes"
opens; checks_in; wants_out; check "its page first" comes 60 "connecting sign_in"; kill $wanting 2>/dev/null
falls_silent; begun=$(now)
for _ in 1 2 3 4; do sleep 30; check "after $(since "$begun") it still tries, and this Mac is on its own connection" own_connection; done
check "nothing of ours is in the firewall" is "$(our_rules)" ""; iogrid-vpn status
signs_in; check "the network speaks again: it goes on by itself" comes 150 "on "; check "a website comes at once, and not at the own address" comes_out
checks_in; wants_out; check "the hotel once more" comes 60 "connecting sign_in"; kill $wanting 2>/dev/null; falls_silent; sleep 115
iogrid-vpn off; check "the person ends it" is "$? $(field state)" "0 off"; signs_in
# To compare: how long macOS itself takes for a name after such a silence.
begun=$(now); named; echo "without the VPN, a website with its name after $(since "$begun")"; sleep 15; check "and then it stays off" is "$(field state)" off

part "a network that says nothing any more, not even with a page"
iogrid-vpn on "$second"; falls_silent; wants=$(sudo pfctl -E 2>&1 | awk '/^Token/{print $3}'); wants_out
check "it says so" comes 60 "connecting service_down"; begun=$(now); said=""
while sleep 1; do
  said="$said $(field state)"; perl -e 'exit($ARGV[0] + 90 < time)' "${begun%.*}" || break
done
check "for $(since "$begun") it says nothing else" is "$(tr ' ' '\n' <<<"$said" | sort -u | tr -d '\n')" connecting
check "and nothing leaves: our rules are in the firewall" test -n "$(our_rules)"; kill $wanting 2>/dev/null
signs_in; check "the network speaks again: it goes on by itself" comes 40 "on "; check "a website comes at once, and not at the own address" comes_out

part "asleep at one place, awake at another"
# No sleep of the whole Mac: the service alone stands still, and the clock on the wall goes on.
iogrid-vpn on "$second"; serves STOP; checks_in; sleep 20; serves CONT; wants_out
check "awake in a hotel: it says so" comes 60 "connecting sign_in"; kill $wanting 2>/dev/null
serves STOP; signs_in; sleep 20; serves CONT
check "awake at home: it goes on at once" comes 8 "on "; kill $hotel

part "kill -9"
rm -f build/stop; begun=$(now); there=$two; look "$begun" >build/kill.txt & sleep 1
serves 9; for n in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16; do sleep 1; [ "$(field state)" = on ] && break; done
sleep 2; touch build/stop; wait %% 2>/dev/null
echo "what a website saw, killed at 1 s: $(looked build/kill.txt)"
check "it goes on by itself" is "$(field state)" on
serves 9; sleep 0.3; read -r back _ < <(asks "$me"); check "killed again: the own internet is there at once" same "$back" "$home"
sleep 3; iogrid-vpn status
check "and it stays off" is "$(field state) $(field reason)" "failed interrupted"
network >build/killed.txt; check "everything is as before" diff build/before.txt build/killed.txt

part "off, and a program that had a connection open all the time"
swiftc -O -o build/open test/open.swift && { OWN=$home build/open 16 >build/open.txt & sleep 4; }
ours=$(dig +short +time=3 api.iogrid.org | awk '/^[0-9.]+$/{printf " and not host %s", $1}')
watch open-past.txt "src host $(ipconfig getifaddr "$card") and port 443 and not host $router$ours"
iogrid-vpn on "$first"; begun=$(now)
read -r there _ < <(asks "$me") && check "on once more" isnt "$there" "$home"
sleep 4; unwatch; check "the program goes out there too" is "$(tail -1 build/open.txt | awk '{print $2}')" another
echo "at the card: $(grep -c ' IP' build/open-past.txt) packets, and of them after it was on:"
awk -v on="$begun" '$1 > on {printf "%.2f s %s\n", $1 - on, $0}' build/open-past.txt | cut -d' ' -f1,2,4- | tee build/goodbye.txt | head -20
check "a connection from before says no more than goodbye there" test "$(grep -c . build/goodbye.txt)" -lt 6
check "and none begins there" is "$(grep -c -v 'quic, protected' build/goodbye.txt)" 0
begun=$(now); iogrid-vpn off; echo "after $(since "$begun")"; sleep 5
echo "what its website saw: $(looked build/open.txt)"; grep "a new connection" build/open.txt
check "and is back at the own address" is "$(tail -1 build/open.txt | awk '{print $2}')" own
read -r back _ < <(asks "$me"); check "the own address" same "$back" "$home"
network >build/off.txt; check "everything is as before" diff build/before.txt build/off.txt

part "the folder of the service is deleted while it is on"
mine="/Library/Application Support/iogrid-vpn"
iogrid-vpn on "$first"; sudo rm -r "$mine"; iogrid-vpn off; check "off" is "$? $(field state)" "0 off"; sleep 1
read -r back _ < <(asks "$me"); check "the own address" same "$back" "$home"
network >build/folder.txt; check "everything is as before" diff build/before.txt build/folder.txt
iogrid-vpn on "$first"; sudo rm -r "$mine"; serves 9; sleep 3
read -r back _ < <(asks "$me"); check "killed in that state: the own address too" same "$back" "$home"
check "it is off, as a new computer" is "$(field state)" off
grep -q '^Enabled' build/before.txt || sudo pfctl -d 2>/dev/null # its token was in the folder
network >build/folder.txt; check "everything is as before" diff build/before.txt build/folder.txt

part "beside another VPN"
sudo ifconfig feth77 create; sudo ifconfig feth77 inet 10.77.0.1 netmask 255.255.255.0 up
sudo route -n add -net 128.0.0.0/1 -interface feth77; sleep 1
exec 3<>/dev/tcp/1.1.1.1/80 # a connection of the person
iogrid-vpn on "$first"; check "it does not go on, and says why" is "$? $(field state) $(field reason)" "1 failed no_way_beside"
printf 'HEAD / HTTP/1.1\r\nHost: 1.1.1.1\r\n\r\n' >&3; read -r -t 5 answer <&3; exec 3>&-
check "a connection from before is still there" grep -q '^HTTP/1.1' <(echo "$answer")
check "the other one has its route as before" grep -q feth77 <(route -n get 203.0.113.1)
sudo route -n delete -net 128.0.0.0/1 >/dev/null; sudo ifconfig feth77 destroy; sleep 1

part "an update for a service that hangs, and the new one does not start"
new=build/iogrid-vpn-$(uname -m | sed s/x86_64/amd64/)
iogrid-vpn on "$first"; sudo launchctl disable system/io.iogrid.vpn; serves STOP
begun=$(now); sudo "$new" install; check "it says so" is $? 1; echo "after $(since "$begun")"
check "no service runs" is "$(pgrep -f 'io.iogrid.vpn serve' | wc -l | tr -d ' ')" 0
read -r back _ < <(asks "$me"); check "this Mac has its own internet" same "$back" "$home"
network >build/update.txt; check "everything is as before" diff build/before.txt build/update.txt
sudo launchctl enable system/io.iogrid.vpn; sudo "$new" install; check "the next one" is $? 0
check "goes on where the old one was" comes 20 "on "

part "as after a restart of the Mac"
# A real one ends this trial. So launchd ends the service and starts it as it does then, and in between the run of the
# system becomes another one.
sudo launchctl bootout system/io.iogrid.vpn; for n in 1 2 3 4 5 6 7 8 9 10; do sudo launchctl print system/io.iogrid.vpn >/dev/null 2>&1 || break; sleep 0.5; done
network >build/ended.txt; check "the service has ended, and everything is as before" diff build/before.txt build/ended.txt
sudo sed -i '' -E 's/"boot":"[^"]*"/"boot":"the one before"/' "$mine/state.json"
sudo launchctl bootstrap system /Library/LaunchDaemons/io.iogrid.vpn.plist; sleep 3; iogrid-vpn status
check "it runs, and it is off" is "$(field state) $(field reason)" "off "
read -r back _ < <(asks "$me"); check "the own address" same "$back" "$home"
network >build/restarted.txt; check "everything is as before" diff build/before.txt build/restarted.txt

part "uninstall while it is on"
number() { sudo sed -E 's/.*"number":"([0-9]*)".*/\1/' "/Library/Application Support/iogrid-vpn/state.json" | shasum; }
was=$(number); iogrid-vpn on "$first"; sudo cat /var/log/iogrid-vpn.log >build/service.log
token="/Library/Application Support/iogrid-vpn/firewall"; sudo mv "$token" build/token; sudo mkdir -p "$token/in-its-place" # it cannot be taken away
sudo iogrid-vpn uninstall; check "what cannot be put back: it says so" is $? 1; sleep 1
check "and the program stays, and says so too" is "$(field state) $(field reason)" "failed broken"
sudo rm -r "$token"; sudo mv build/token "$token"; check "nothing is in the way any more: off" comes 10 "off "; sudo iogrid-vpn uninstall; check "uninstalled" is $? 0
read -r back _ < <(asks "$me"); check "the own address" same "$back" "$home"
network >build/gone.txt; check "everything is as before" diff build/before.txt build/gone.txt
check "only the number is left" is "$(sudo ls /Library/Application\ Support/iogrid-vpn)" state.json
check "without its key, and without the code of a month" sudo grep -qE '^\{"number":"[0-9]{16}"\}$' "$mine/state.json"
sudo "$new" install; sleep 1
check "installed again: the same number, and off" is "$(number) $(field state)" "$was off"
iogrid-vpn on "$first"; check "and our server takes its new key" is "$? $(field state)" "0 on"
sudo iogrid-vpn uninstall --forget; check "uninstalled, with the number" is $? 0
find /Library /usr/local /var/run /var/log -iname '*iogrid*vpn*' -o -iname '*iogrid.vpn*' 2>/dev/null >build/left.txt
check "no file is left" test ! -s build/left.txt; cat build/left.txt
check "no process is left" is "$(pgrep -f io.iogrid.vpn | wc -l | tr -d ' ')" 0

part "what the service has said"
cat build/service.log
check "no place is in it" is "$(grep -c -E -- "$first|$second" build/service.log)" 0
# Each run of the service knows only its own last line, and it was killed three times while it was on.
check "it does not repeat itself" test "$(awk '{$1 = $2 = ""; n += $0 == was; was = $0} END {print n + 0}' build/service.log)" -le 3
part "$bad wrong"
echo "$bad wrong" >build/result.txt
[ "$bad" = 0 ]
