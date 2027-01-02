#!/usr/bin/env bash
# "iogrid-vpn earn" on a system with systemd that is thrown away afterwards (docs/adr/0036): the system's own package
# manager brings the part for programs of customers, its person switches it, an update renews it, and all of it goes again.
# The VPN has to run on all the time.
#
#   linux-earn.sh <folder with the old version> <folder with the new one> <public key>
#
# Both folders come from linux/repo.sh with URL=http://releases.iogrid.org:18080, and the packages iogrid-vpn in them lead
# there too. As root. It needs the internet for what our packages need, and no account of ioGrid.
set -euo pipefail
# Nothing of a trial reaches the live service.
echo "127.0.0.1 iogrid.org www.iogrid.org api.iogrid.org coordinator.iogrid.org build.iogrid.org relay.iogrid.org releases.iogrid.org" >>/etc/hosts
here=$(cd "$(dirname "$0")" && pwd)
old=$(cd "$1" && pwd)
new=$(cd "$2" && pwd)
public=$(realpath "$3")
work=$(mktemp -d)
said=$work/said
server=
api=
clean() {
    for one in $server $api; do kill "$one" || true; done
    rm -rf "$work"
}
trap clean EXIT

fail() {
    echo "FAIL: $*" >&2
    cat "$said"
    cat "$work/api.log" 2>/dev/null || true
    systemctl status --no-pager iogridd iogrid-programs || true
    journalctl --no-pager -n 30 -u iogridd -u iogrid-programs || true
    exit 1
}
ok() { echo "ok    $*"; }

url=http://releases.iogrid.org:18080
now() { curl -fsS "$url/now/$1"; }
serve() {
    python3 "$here/repo-server.py" 18080 "$public" "$old" "$new" "$work/stranger" &
    server=$!
    curl -fsS --retry 20 --retry-delay 1 --retry-connrefused "$url/latest/iogrid.sources" >/dev/null
}
"$here/as-a-stranger.sh" "$new" "$work/stranger"
serve

# Our service says which parts are open today. This one stands in for it, and only the command trusts it.
chmod 711 "$work"
mkdir -p "$work/api/v1/earn"
trust=$work/api.pem
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj '/CN=a trial' -addext subjectAltName=DNS:api.iogrid.org \
    -keyout "$work/api.key" -out "$trust" 2>/dev/null
today() { echo "{\"open\":[$1]}" >"$work/api/v1/earn/open"; }

packages=(iogrid iogrid-programs)
if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive
    entries=(/etc/apt/sources.list.d/iogrid.sources)
    install() { apt-get -qy install "$@"; }
    version() { dpkg-query -W -f '${db:Status-Status} ${Version}' "$1" 2>/dev/null | sed -n 's/^installed //p'; }
    next() { apt-get -q update && apt-get -qy install --only-upgrade iogrid; }
    gone() { dpkg --remove "$@"; }
    vpn=$old/iogrid-vpn-linux-$(dpkg --print-architecture).deb
    # Somebody else has the lock of the system for some seconds.
    hold() { python3 -c 'import fcntl, time; f = open("/var/lib/dpkg/lock-frontend", "w"); fcntl.lockf(f, fcntl.LOCK_EX); time.sleep(20)' & }
else
    entries=(/etc/yum.repos.d/iogrid.repo /etc/pki/rpm-gpg/RPM-GPG-KEY-iogrid)
    install() { dnf -y install "$@"; }
    version() { if rpm -q "$1" >/dev/null 2>&1; then rpm -q --qf '%{VERSION}' "$1"; fi; } # rpm says "not installed" on stdout
    next() { dnf -y --refresh upgrade iogrid; }
    gone() { rpm --erase "$@"; }
    vpn=$old/iogrid-vpn-linux-$(uname -m).rpm
    hold() {
        sleep 20 &
        mkdir -p /var/cache/dnf
        echo $! >/var/cache/dnf/metadata_lock.pid
    }
fi
before=$(sed -n 's/^Version: //p' "$old/Packages" | sort | head -n 1)
after=$(sed -n 's/^Version: //p' "$new/Packages" | sort | head -n 1)

useradd --create-home person
useradd --create-home other
person=$(id -u person)
as() { runuser -u "$1" -- env SSL_CERT_FILE="$trust" "${@:2}"; }
earn() { SSL_CERT_FILE=$trust SUDO_UID=$person iogrid-vpn earn "$@" --lines >"$said" 2>&1; }
last() { tail -n 1 "$said"; }
because() { # <code> <what>; the sentence for people may come before or after its line
    grep -qxF "{\"error\":\"$1\"}" "$said" || fail "$2: another reason"
}
wrong() { # <code> <what>: it does not work, says why, and has left nothing running
    if earn programs on; then fail "$2: it works"; fi
    because "$1" "$2"
    [ -z "$(version iogrid)" ] || fail "$2: something is installed"
    for file in "${entries[@]}" /var/lib/iogrid-vpn/added.json; do [ ! -e "$file" ] || fail "$2: $file stays"; done
    ok "$2"
}
works() { # <what>
    [ "$(last)" = '{"step":"done","percent":100}' ] || fail "$1"
    for service in iogridd iogrid-programs; do
        systemctl is-active --quiet "$service" || fail "$1: $service does not run"
        systemctl is-enabled --quiet "$service" || fail "$1: $service does not start with the computer"
    done
    as person iogrid-vpn earn >"$said" 2>&1 || fail "$1: it does not answer"
    grep -q "^programs .*one step is left" "$said" || fail "$1: it does not wait for its account"
    same "$1"
    ok "$1"
}
coming='Coming: customers cannot order this yet\.'
waits() { # <what>: nobody can switch it on, and nobody is asked for a password before he hears that
    if earn programs on; then fail "$1: it works"; fi
    because coming "$1"
    if as person iogrid-vpn earn programs on --lines >"$said" 2>&1; then fail "$1: it works for anybody"; fi
    because coming "$1, for anybody"
    as person iogrid-vpn earn >"$said" 2>&1 || fail "$1: it does not say how it is"
    grep -qx "programs .*: off\. $coming" "$said" || fail "$1: it does not say that it is coming"
    same "$1"
    ok "$1"
}
process() { systemctl show -p MainPID --value iogrid-vpn.service; }
same() { [ "$(process)" = "$vpn_runs" ] || fail "$1: the VPN has started again"; }

install "$vpn" >"$said" 2>&1 || fail "the package of the VPN cannot be installed"
vpn_runs=$(process)
[ "$vpn_runs" != 0 ] || fail "the VPN does not run"

waits "without an answer of our service nothing is open"
today ''
(cd "$work" && exec openssl s_server -quiet -accept 443 -key api.key -cert api.pem -WWW) >"$work/api.log" 2>&1 &
api=$!
curl -fsS --retry 20 --retry-delay 1 --retry-connrefused --cacert "$trust" https://api.iogrid.org/api/v1/earn/open >"$said" || fail "no service"
grep -qxF '{"open":[]}' "$said" || fail "no service"
waits "what is not open yet is coming"
[ -z "$(version iogrid)" ] || fail "something is installed"
today '"programs"'

as person iogrid-vpn earn >"$said" 2>&1 || fail "it does not say what it could do"
grep -qx "programs .*: off" "$said" || fail "it does not say what it could do"
if as person iogrid-vpn earn programs on --lines >"$said" 2>&1; then fail "anybody may install"; fi
because not_allowed "anybody may install"
for file in "${entries[@]}"; do [ ! -e "$file" ] || fail "$file is there before anybody wants it"; done
ok "without an administrator nothing changes"

kill "$server"
wrong offline "without a network"
serve
now 2
wrong not_signed "with lists that a stranger has signed"
now 0

# Its first run is killed in the middle of the download. What it has started may go on, and the next one waits for that.
SSL_CERT_FILE=$trust SUDO_UID=$person iogrid-vpn earn programs on --lines >"$said" 2>&1 &
half=$!
for _ in {1..300}; do
    ! grep -q '"step":"fetch","percent":[1-6][0-9]' "$said" || break
    kill -0 "$half" 2>/dev/null || fail "it has ended before its download"
    sleep 0.2
done
kill -9 "$half"
wait "$half" 2>/dev/null || true
ok "killed at $(last)"
hold
earn programs on || fail "the second run"
grep -q '"step":"wait"' "$said" || fail "it does not say that it waits for somebody else"
[ "$(sed -n 's/.*"percent":\([0-9]*\).*/\1/p' "$said")" = "$(sed -n 's/.*"percent":\([0-9]*\).*/\1/p' "$said" | sort -n)" ] || fail "the bar goes back"
echo "      $(grep -c '"percent"' "$said") lines with a percentage"
works "added, after a run that was killed and another program that had the lock"
[ "$(version iogrid)" = "$before" ] || fail "not version $before"
[ "$(cat /etc/iogrid/installed-by)" = "$person" ] || fail "it does not know whose it is"
[ "$(stat -c '%U %a' /var/lib/iogrid)" = "iogrid 700" ] || fail "its folder is for others too"
for file in "${entries[@]}"; do [ "$(stat -c '%U:%G %a' "$file")" = "root:root 644" ] || fail "$file"; done

# A switch needs no password from whoever has set it up, and nobody else may use it.
if as other iogrid-vpn earn programs off >"$said" 2>&1; then fail "anybody may switch it"; fi
grep -q "Only an administrator" "$said" || fail "anybody may switch it: another reason"
as person iogrid-vpn earn programs off >"$said" 2>&1 || fail "its person cannot switch it off"
grep -qx "programs .*: off" "$said" || fail "it is not off"
if as person iogrid-vpn earn programs on </dev/null >"$said" 2>&1; then fail "without an account it says that all is well"; fi
grep -q "iogrid.org/connect?code" "$said" || fail "it does not say how the account comes"
grep -q "one step is left" <(as person iogrid-vpn earn) || fail "its person cannot switch it on"
ok "its person switches it, and nobody else"

today ''
earn programs on || fail "closed: what is on cannot be put right"
works "when it closes, what is on stays on"
as person iogrid-vpn earn programs off >"$said" 2>&1 || fail "closed: its person cannot switch it off"
waits "and once it is off it waits again"
today '"programs"'
earn programs on || fail "open again"

now 1
next >"$said" 2>&1 || fail "the update of the system"
[ "$(version iogrid)" = "$after" ] || fail "after the update: not version $after"
earn programs on || fail "on, when it is on already"
works "the update of the system renews it, and it stays on"

iogrid-vpn earn remove >"$said" 2>&1 || fail "it does not go"
nothing() { # <what>
    for package in "${packages[@]}"; do [ -z "$(version "$package")" ] || fail "$1: $package is still there"; done
    for file in "${entries[@]}" /etc/iogrid/installed-by /var/lib/iogrid /var/lib/iogrid-programs /var/lib/iogrid-vpn/added.json; do
        [ ! -e "$file" ] || fail "$1: $file is still there"
    done
    if getent passwd iogrid; then fail "$1: its account is still there"; fi
    if pgrep -x "iogridd|iogrid-place" >"$said" || pgrep -f "^/usr/local/lib/iogrid-programs/" >"$said"; then fail "$1: something runs"; fi
    same "$1"
    ok "$1"
}
nothing "all of it is gone again"
iogrid-vpn earn remove >"$said" 2>&1 || fail "nothing is there to take away, and that is no fault"

# Somebody has the package iogrid already, from our repository, for himself.
if [ -e /etc/apt ]; then
    curl -fsSLo "${entries[0]}" "$url/latest/iogrid.sources" && apt-get -q update >/dev/null 2>&1
else
    curl -fsSLo "${entries[0]}" "$url/latest/iogrid.repo"
fi
install iogrid >"$said" 2>&1 || fail "iogrid cannot be installed"
earn programs on || fail "beside a package that was there"
works "added to a package that was there"
iogrid-vpn earn remove >"$said" 2>&1 || fail "it does not go beside a package that was there"
[ "$(version iogrid)" = "$after" ] || fail "it has taken somebody's own package"
[ -e "${entries[0]}" ] || fail "it has taken somebody's own entry for the repository"
[ -z "$(version iogrid-programs)" ] || fail "iogrid-programs is still there"
if systemctl is-active --quiet iogridd; then fail "iogridd runs"; fi
ok "what was there before stays"
gone iogrid >"$said" 2>&1 || fail "iogrid"
rm -f "${entries[@]}"

# A service that somebody has made himself is his.
printf '[Service]\nExecStart=/usr/bin/sleep infinity\n' >/etc/systemd/system/iogridd.service
if earn programs on; then fail "over the service of somebody else"; fi
because other_iogrid "over the service of somebody else"
rm /etc/systemd/system/iogridd.service
systemctl daemon-reload
ok "another ioGrid stays as it is"

earn programs on || fail "once more"
works "added once more"
printf '[Service]\nExecStart=/usr/bin/sleep infinity\n' >/etc/systemd/system/iogridd.service
if earn remove; then fail "taken away beside the service of somebody else"; fi
because other_iogrid "taken away beside the service of somebody else"
[ -n "$(version iogrid)" ] || fail "taken away beside the service of somebody else"
rm /etc/systemd/system/iogridd.service
systemctl daemon-reload
ok "beside another ioGrid nothing is taken away"
gone iogrid-vpn >"$said" 2>&1 || fail "the package of the VPN does not go"
for service in iogridd iogrid-programs; do
    if systemctl is-active --quiet "$service" || systemctl is-enabled --quiet "$service"; then fail "$service goes on without the application"; fi
done
grep -q "remove iogrid-programs iogrid" "$said" || fail "it does not say how the rest goes"
ok "with the application the earning ends"
echo "the application grows and shrinks"
