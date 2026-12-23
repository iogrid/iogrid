#!/usr/bin/env bash
# The whole way on this machine, as a person goes it: the real install.sh out of
# a pipe, the real program, the real providers-svc, a code from it, the service.
#
#   e2e.sh <iogridd file> <providers-svc file>
#
# It installs the program for you and removes it again, with ~/.iogrid. Run it
# only on a machine that can be thrown away; CI does (installer-ci.yml). On Linux
# with root it also turns the machine into a VPN exit.
set -euo pipefail

iogridd=$(realpath "$1")
providers_svc=$(realpath "$2")
here=$(cd "$(dirname "$0")" && pwd)

case "$(uname -s)" in
    Darwin) os=darwin program=${IOGRID_BIN_DIR:-/usr/local/iogrid}/iogridd sudo=() ;;
    Linux) os=linux program=${IOGRID_BIN_DIR:-/usr/local/bin}/iogridd sudo=(sudo) ;;
esac
case "$(uname -m)" in
    arm64 | aarch64) arch=arm64 ;;
    *) arch=amd64 ;;
esac
file=iogridd-$os-$arch
state=$HOME/.iogrid
domain=gui/$(id -u)
label=org.iogrid.daemon
XDG_RUNTIME_DIR=/run/user/$(id -u)
export XDG_RUNTIME_DIR

coordinator=http://127.0.0.1:18080
downloads=http://127.0.0.1:18090
service_token=only-for-this-test
owner=00000000-0000-0000-0000-0000000e2e00

work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT

step() { printf '\n=== %s\n' "$*"; }
fail() {
    printf 'FAIL: %s\n' "$*" >&2
    [ ! -f "$work/out" ] || sed 's/^/  | /' "$work/out" >&2
    exit 1
}
same() { [ "$1" = "$2" ] || fail "$3: expected '$2', got '$1'"; }

if [ -e "$state" ] || [ -e "$program" ]; then
    fail "this machine has iogrid already; the test would remove it"
fi

# ------------------------------------------------------------------ servers
mkdir -p "$work/www/latest"
cp "$here/../install.sh" "$work/www/install"
offer() { # <program file>: what the download server has from now on
    cp "$1" "$work/www/latest/$file"
    (cd "$work/www/latest" && { sha256sum "$file" 2>/dev/null || shasum -a 256 "$file"; } >"$file.sha256")
}
offer "$iogridd"
python3 -m http.server 18090 --bind 127.0.0.1 --directory "$work/www" >"$work/www.log" 2>&1 &
LISTEN_ADDR=127.0.0.1:18080 IOGRID_SERVICE_TOKEN=$service_token "$providers_svc" >"$work/providers.log" 2>&1 &
for url in "$downloads/install" "$coordinator/readyz"; do
    curl -fsS --retry 30 --retry-delay 1 --retry-connrefused -o /dev/null "$url" || fail "$url does not answer: $(cat "$work"/*.log)"
done

rpc() { # <method> <json>
    curl -fsS -H "Authorization: Bearer $service_token" -H 'Content-Type: application/json' \
        --data "$2" "$coordinator/iogrid.providers.v1.ProviderRegistrationService/$1"
}
code() { rpc IssuePairingToken "{\"owner_user_id\":{\"value\":\"$owner\"}}" | jq -er .pairingToken; }

# ------------------------------------------------------------------ helpers
install_with() { # NAME=value ...: runs the installer; $rc and $work/out say how it went
    rc=0
    curl -fsSL "$downloads/install" \
        | ${sudo[@]+"${sudo[@]}"} env "IOGRID_RELEASE_URL=$downloads" "IOGRID_COORDINATOR_URL=$coordinator" "$@" sh \
            >"$work/out" 2>&1 || rc=$?
    sed 's/^/  | /' "$work/out"
}
hash_of() { { sha256sum "$1" 2>/dev/null || shasum -a 256 "$1"; } | cut -c1-64; }
provider_id() { sed -n 's/^provider_id = "\(.*\)"/\1/p' "$state/config.toml"; }
# No option and no variable: the command and the service must use the same folder.
is_up() { "$program" status >"$work/status" 2>&1; }
wait_up() {
    for _ in $(seq 30); do
        if is_up; then return 0; fi
        sleep 1
    done
    fail "$1: $(cat "$work/status")"
}
processes() { pgrep -x iogridd | tr '\n' ' ' | sed 's/ $//' || true; }
service_pid() {
    if [ "$os" = darwin ]; then
        launchctl print "$domain/$label" | sed -n 's/^[[:space:]]*pid = //p' | head -n 1
    else
        systemctl --user show -p MainPID --value iogridd
    fi
}
stop_service() {
    if [ "$os" = darwin ]; then launchctl bootout "$domain/$label" || true; else systemctl --user stop iogridd; fi
    for _ in $(seq 20); do
        [ -n "$(processes)" ] || return 0
        sleep 1
    done
    fail "the program does not stop"
}
only_the_service() { same "$(processes)" "$(service_pid)" "$1: running programs"; }

# ------------------------------------------------------------------ the way
step "No code and not paired: nothing is installed"
install_with
same "$rc" 1 "exit code"
grep -q iogrid.org/onboard "$work/out" || fail "it does not say where to get the command"
if [ -e "$program" ] || [ -e "$state" ]; then fail "something was installed"; fi

step "Wrong code: nothing is installed"
install_with IOGRID_PAIR_CODE=0123456789abcdef
same "$rc" 4 "exit code"
if [ -e "$program" ] || [ -e "$state/key.pem" ]; then fail "something was installed"; fi

step "First installation"
token=$(code)
install_with "IOGRID_PAIR_CODE=$token" IOGRID_KEEP_AWAKE=1 IOGRID_IOS_RUNNER=tart
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after the installation"
id=$(provider_id)
key=$(hash_of "$state/key.pem")
[ -n "$id" ] || fail "no provider id in config.toml"
rpc ListProviders "{\"owner_user_id\":{\"value\":\"$owner\"}}" >"$work/list"
jq -e --arg id "$id" 'any(.providers[]?; .id.value == $id)' "$work/list" >/dev/null || fail "the machine is not in the list of its owner"
if [ "$os" = darwin ]; then
    pgrep -f "caffeinate -s -w $(service_pid)" >/dev/null || fail "IOGRID_KEEP_AWAKE=1 does not run caffeinate"
fi

step "Restart: up, same identity"
if [ "$os" = darwin ]; then launchctl kickstart -k "$domain/$label"; else systemctl --user restart iogridd; fi
wait_up "after a restart"
same "$(provider_id)" "$id" "provider id"

step "Update without a code: new program, same identity and settings"
cp "$iogridd" "$work/second"
if [ "$os" = darwin ]; then codesign --force --sign - --identifier second "$work/second"; else printf 'x' >>"$work/second"; fi
offer "$work/second"
install_with
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after the update"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
same "$(provider_id)" "$id" "provider id"
same "$(hash_of "$state/key.pem")" "$key" "key"
grep -q '^keep_awake = true' "$state/config.toml" || fail "the update lost keep_awake"
grep -q '^ios_runner = "tart"' "$state/config.toml" || fail "the update lost ios_runner"

step "Used code on a paired machine: the update goes on"
install_with "IOGRID_PAIR_CODE=$token"
same "$rc" 0 "exit code"
same "$(provider_id)" "$id" "provider id"

step "Wrong checksum: refused, the old program stays"
pid=$(service_pid)
offer "$iogridd"
printf '%064d  %s\n' 0 "$file" >"$work/www/latest/$file.sha256"
install_with
same "$rc" 2 "exit code"
rm "$work/www/latest/$file.sha256"
install_with
same "$rc" 2 "exit code without a checksum"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
same "$(service_pid)" "$pid" "process of the service"
is_up || fail "status: $(cat "$work/status")"

step "New program does not come up: the old one is back"
# shellcheck disable=SC2016 # it is the text of a script
printf '#!/bin/sh\n[ "$1" = version ] && echo broken && exit 0\nexit 1\n' >"$work/broken"
offer "$work/broken"
install_with
same "$rc" 3 "exit code"
wait_up "after going back"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
same "$(provider_id)" "$id" "provider id"
only_the_service "after going back"
offer "$iogridd"

step "A program that somebody started by hand is replaced"
stop_service
nohup "$program" run >"$work/hand.log" 2>&1 &
wait_up "started by hand"
install_with
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after a start by hand"

if [ "$os" = darwin ]; then
    step "The service of an older installer is replaced"
    stop_service
    old=$HOME/Library/LaunchAgents/io.iogrid.daemon.plist
    sed "s/$label/io.iogrid.daemon/" "$HOME/Library/LaunchAgents/$label.plist" >"$old"
    rm "$HOME/Library/LaunchAgents/$label.plist"
    launchctl bootstrap "$domain" "$old"
    wait_up "older service"
    install_with
    same "$rc" 0 "exit code"
    [ ! -e "$old" ] || fail "$old is still there"
    if launchctl print "$domain/io.iogrid.daemon" >/dev/null 2>&1; then fail "the older service is still loaded"; fi
    only_the_service "after the older service"
fi

if [ "$os" = linux ] && [ "$(sudo id -u)" != 0 ]; then
    step "SKIPPED, needs root: the VPN exit"
elif [ "$os" = linux ]; then
    step "The provider becomes a VPN exit and stays the same machine"
    install_with IOGRID_VPN=1
    same "$rc" 0 "exit code"
    state=/var/lib/iogrid
    same "$(sudo sed -n 's/^provider_id = "\(.*\)"/\1/p' $state/config.toml)" "$id" "provider id"
    if systemctl --user is-active --quiet iogridd; then fail "the service of the person still runs"; fi
    pid=$(systemctl show -p MainPID --value iogridd)
    same "$(processes)" "$pid" "running programs"
    same "$(ps -o user= -p "$pid" | tr -d ' ')" iogrid "account of the service"
    same "$(sudo sed -n 's/^CapEff:[[:space:]]*//p' "/proc/$pid/status")" 0000000000003000 "rights (network admin and raw)"
    for _ in $(seq 30); do
        if ip link show iogrid-tun0 >/dev/null 2>&1 && sudo ss -lunp | grep -q ':51820 .*iogridd'; then break; fi
        sleep 1
    done
    ip link show iogrid-tun0 >/dev/null || fail "no network device: $(sudo journalctl -u iogridd -n 40 --no-pager)"
    sudo ss -lunp | grep -q ':51820 .*iogridd' || fail "nothing listens on UDP 51820: $(sudo journalctl -u iogridd -n 40 --no-pager)"
    sudo iptables -t nat -S | grep -q MASQUERADE || fail "no forwarding rule: $(sudo journalctl -u iogridd -n 40 --no-pager)"
    same "$(cat /proc/sys/net/ipv4/ip_forward)" 1 "ip_forward"

    step "Update of the VPN exit without options"
    install_with
    same "$rc" 0 "exit code"
    systemctl cat iogridd | grep -q '^AmbientCapabilities=CAP_NET_ADMIN' || fail "the update made an ordinary provider of it"
    sudo "$program" --state-dir $state status || fail "status"
fi

step "Uninstall"
if [ "$os" = linux ]; then
    sudo "$program" --state-dir "$state" uninstall
    if systemctl is-active --quiet iogridd; then fail "the service still runs"; fi
else
    "$program" uninstall
    if launchctl print "$domain/$label" >/dev/null 2>&1; then fail "the service is still loaded"; fi
fi
for _ in $(seq 20); do
    [ -n "$(processes)" ] || break
    sleep 1
done
same "$(processes)" "" "running programs"
if sudo test -e "$state"; then fail "$state is still there"; fi

printf '\nPASS\n'
