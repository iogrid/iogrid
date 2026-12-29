#!/usr/bin/env bash
# Programs of customers on a real Linux computer: does the real iogridd run them, locked in, and take them away?
#
#   sudo bash daemon/crates/workload-program/tests/real-linux.sh            builds iogridd here and tries it
#   sudo bash daemon/crates/workload-program/tests/real-linux.sh <folder>   the same with the programs "iogridd"
#                                                                           and "trial" that lie in that folder
#   sudo bash daemon/crates/workload-program/tests/real-linux.sh clean      takes away what a trial has left
#
# For a fresh computer: Ubuntu 24.04 with root, 4 processors, 8 GB of memory, 30 GB free, amd64 or arm64. A graphics
# card is not needed; one that is there is named with what ioGrid says of it, and no more. To build takes a quarter
# of an hour, the trial itself some minutes.
#
# It does not show how an order comes from the queue to this computer: the tests in coordinator/tests/builds do that.
#
# Each line that is tried begins with GOOD or BAD. The last line is "REAL LINUX: all N are GOOD" with exit code 0,
# or "REAL LINUX: BAD, ..." with 1.
#
# It is safe there: it begins only where nothing of iogridd is, changes no setting of the network, of the firewall or of
# another service, and listens on one port that says one sentence while it runs. After all is GOOD it takes away
# what it has made. What stays are packages of Ubuntu and, when it has built here, Rust in /root and the folder
# daemon/target. After a BAD everything stays as it is, to look at, until "clean".
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../../.." && pwd)
tools=/usr/local/lib/iogrid-programs
disk=/var/lib/iogrid-programs
run=/run/iogrid-programs
unit=/etc/systemd/system/iogrid-programs.service
account=iogrid
marker=/var/lib/iogrid-real-linux
good=0
bad=0
line=0

good() {
    echo "GOOD  $1"
    good=$((good + 1))
}
bad() {
    echo "BAD   $1"
    bad=$((bad + 1))
}
end() {
    trap - EXIT
    echo "REAL LINUX: $1"
    exit "${2:-1}"
}
# shellcheck disable=SC2317 # the trap calls it
broke_off() {
    if [ -e "$marker" ]; then
        end "BAD, it broke off in line $line. To take away what is there: sudo bash $0 clean"
    fi
    end "BAD, it broke off in line $line"
}
set -E
trap 'line=$LINENO' ERR
trap broke_off EXIT

# Only what this script has made: the marker says so.
take_away() {
    systemctl stop iogrid-programs.service 2>/dev/null || true
    left=$(pgrep -af "$tools/" || true)
    if [ -z "$left" ]; then good "nothing runs after the service has ended"; else bad "after the service has ended there runs: $left"; fi
    left=$(grep -E "$disk|$run" /proc/self/mountinfo || true)
    if [ -z "$left" ]; then good "nothing is mounted any more"; else bad "still mounted: $left"; fi
    [ "$bad" = 0 ] || [ "${1:-}" = anyway ] || return 0
    pkill -KILL -f "$tools/" || true
    awk -v disk="$disk" -v run="$run" 'index($5, disk) == 1 || index($5, run) == 1 { print $5 }' /proc/self/mountinfo \
        | sort -r | while read -r at; do umount -l "$at"; done
    # Whatever is still mounted there is not touched.
    rm -rf --one-file-system "$unit" "$tools" "$disk" "$run"
    systemctl daemon-reload
    systemctl reset-failed iogrid-programs.service 2>/dev/null || true
    ip netns delete iogrid-programs 2>/dev/null || true
    if grep -qx "made the account" "$marker" && id "$account" >/dev/null 2>&1; then userdel "$account"; fi
    rm -f "$marker" "$marker.log"
    left=$(ls -d "$unit" "$tools" "$disk" "$run" /run/netns/iogrid-programs 2>/dev/null || true)
    if [ -z "$left" ]; then good "everything that this trial has made is taken away"; else bad "still there: $left"; fi
}

[ "$(id -u)" = 0 ] || end "BAD, it needs root"
[ -d /run/systemd/system ] || end "BAD, it needs a computer that runs systemd"
if [ "${1:-}" = clean ]; then
    [ -e "$marker" ] || end "there is nothing of an earlier trial here" 0
    take_away anyway
    [ "$bad" = 0 ] || end "BAD, see above"
    end "it is clean" 0
fi

echo "== whether this computer is fit for it"
[ ! -e "$marker" ] || end "BAD, an earlier trial is still here. To take it away: sudo bash $0 clean"
for file in "$unit" "$tools" "$disk" "$run" /etc/systemd/system/iogridd.service /var/lib/iogrid; do
    [ ! -e "$file" ] || end "BAD, $file is there already: this is for a fresh computer"
done
[ "$(stat -fc %T /sys/fs/cgroup)" = cgroup2fs ] || end "BAD, it needs control groups of version 2"
free=$(df -BG --output=avail /var | tail -n 1 | tr -dc 0-9)
[ "$free" -ge 30 ] || end "BAD, it needs 30 GB free on /var, and there are $free"
good "$(sed -n 's/^PRETTY_NAME="\(.*\)"$/\1/p' /etc/os-release), $(uname -r), $(nproc) processors, $(awk '/^MemTotal:/ { print int($2 / 1048576 + 0.5) }' /proc/meminfo) GB of memory, $free GB free"

echo "== what it needs"
# A new computer in a cloud still sets itself up, and that has the packages meanwhile.
if command -v cloud-init >/dev/null; then timeout 600 cloud-init status --wait >/dev/null 2>&1 || true; fi
export HOME=/root DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
get() { apt-get -o DPkg::Lock::Timeout=600 -qq "$@" >/dev/null; }
get update
get install -y bzip2 ca-certificates curl iproute2 procps tar
iogridd=${1:-}/iogridd trial=${1:-}/trial
if [ -z "${1:-}" ]; then
    get install -y build-essential libprotobuf-dev pkg-config protobuf-compiler
    export PATH=$PATH:/root/.cargo/bin
    command -v cargo >/dev/null \
        || curl -fsS --proto '=https' https://sh.rustup.rs | sh -s -- -y -q --profile minimal --default-toolchain none
    if command -v rustup >/dev/null; then (cd "$repo/daemon" && rustup -q toolchain install); fi
    # As it is released, for a fault of it ends there in another way than in a quick build.
    (cd "$repo/daemon" && cargo build -q --locked --release -p iogrid-core --bin iogridd \
        && cargo build -q --locked -p iogrid-workload-program --example trial)
    target=${CARGO_TARGET_DIR:-$repo/daemon/target}
    iogridd=$target/release/iogridd trial=$target/debug/examples/trial
fi
for file in "$iogridd" "$trial"; do
    [ -x "$file" ] || end "BAD, there is no program $file"
done
good "$("$iogridd" version)"

echo "== the service"
: >"$marker"
# The same files, checksums and service as with the install command.
sh "$repo/installer/install.sh" place-tools
install -m 755 "$iogridd" "$tools/iogrid-place"
if ! id "$account" >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$account"
    echo "made the account" >"$marker"
fi
install -m 755 "$trial" "$tools/trial"
sh "$repo/installer/install.sh" place-unit >"$unit"
systemctl daemon-reload
systemctl start iogrid-programs.service
for _ in $(seq 60); do
    [ ! -S "$run/place.sock" ] || break
    sleep 1
done
if systemctl is-active -q iogrid-programs.service && [ -S "$run/place.sock" ]; then
    good "it runs"
else
    bad "it does not run"
fi
may() { runuser -u "$1" -- "$tools/trial" cards >/dev/null 2>&1; }
if may "$account"; then good "the account of iogridd may ask it"; else bad "the account of iogridd may not ask it"; fi
if may nobody; then bad "another account may ask it"; else good "another account may not"; fi

echo "== the trial"
"$tools/trial" check 2>&1 | tee "$marker.log" || true
lines() { grep -c "^$1 " "$marker.log" || true; }
all=$(($(lines GOOD) + $(lines BAD)))
good=$((good + $(lines GOOD)))
bad=$((bad + $(lines BAD)))
case $(tail -n 1 "$marker.log") in
    "all $all are GOOD" | *" of $all are BAD") ;;
    *) bad "the trial broke off: $(tail -n 1 "$marker.log")" ;;
esac
rm -f "$marker.log"

if [ "$bad" != 0 ]; then
    echo "== the last lines of the service"
    journalctl -u iogrid-programs.service -n 80 --no-pager
    end "BAD, $bad lines above. Everything stays as it is. To take it away: sudo bash $0 clean"
fi
echo "== taking it away"
take_away
[ "$bad" = 0 ] || end "BAD, $bad lines above. To take the rest away: sudo bash $0 clean"
end "all $good are GOOD" 0
