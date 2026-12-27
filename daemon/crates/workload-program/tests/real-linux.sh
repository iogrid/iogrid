#!/usr/bin/env bash
# The place for programs of customers on a real computer: it starts an image under gVisor as the service of
# root does it for a customer, and tries from inside what nobody may be able to do.
#
#   sudo bash daemon/crates/workload-program/tests/real-linux.sh [the example "trial", built elsewhere]
#
# For a computer that is thrown away: Ubuntu 24.04 with root, 2 processors, 4 GB of memory, 45 GB free on /var,
# amd64 or arm64. Without the file it installs Rust and builds it, which takes some minutes. A graphics
# card is not needed; one that is there is named with what ioGrid says of it, and no more.
#
# The last line is "REAL LINUX: all N hold" with exit code 0, or "REAL LINUX: FAILED, ..." with 1. After a
# failure everything stays as it is, to look at. Otherwise it takes away all that it has made.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../../.." && pwd)
tools=/usr/local/lib/iogrid-programs
disk=/var/lib/iogrid-programs
unit=/etc/systemd/system/iogrid-programs.service
account=iogrid
end() {
    echo "REAL LINUX: $1"
    trap - EXIT
    exit "${2:-1}"
}
trap 'end "FAILED, it broke off in line $LINENO"' EXIT

[ "$(id -u)" = 0 ] || end "FAILED, it needs root"
[ -d /run/systemd/system ] || end "FAILED, it needs a computer that runs systemd"
for file in "$unit" "$tools" "$disk"; do
    [ ! -e "$file" ] || end "FAILED, $file is there already: this is for a fresh computer"
done
free=$(df -BG --output=avail /var | tail -n 1 | tr -dc 0-9)
[ "$free" -ge 40 ] || end "FAILED, it needs 40 GB free on /var, and there are $free"

echo "== what it needs"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq bzip2 ca-certificates curl iproute2 tar >/dev/null
trial=${1:-}
if [ -z "$trial" ]; then
    apt-get install -y -qq build-essential pkg-config >/dev/null
    export PATH=$PATH:/root/.cargo/bin
    command -v cargo >/dev/null \
        || curl -fsS --proto '=https' https://sh.rustup.rs | sh -s -- -y --profile minimal --default-toolchain none
    (cd "$repo/daemon" && cargo build --locked -p iogrid-workload-program --example trial)
    trial=${CARGO_TARGET_DIR:-$repo/daemon/target}/debug/examples/trial
fi
# The same files, checksums and service as with the install command.
sh "$repo/installer/install.sh" place-tools
install -m 755 "$trial" "$tools/iogrid-place"
made_account=0
if ! id "$account" >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$account"
    made_account=1
fi
sh "$repo/installer/install.sh" place-unit >"$unit"
systemctl daemon-reload
systemctl start iogrid-programs.service
for _ in $(seq 60); do
    [ ! -S /run/iogrid-programs/place.sock ] || break
    sleep 1
done

echo "== who may ask"
wrong=
may() { runuser -u "$1" -- "$tools/iogrid-place" cards; }
may "$account" || wrong="the account of the program may not ask; "
if may nobody 2>/dev/null; then wrong="${wrong}another account may ask; "; fi

echo "== the trial"
said=$("$tools/iogrid-place" check 2>&1 | tee /dev/stderr) || wrong="$wrong$(tail -n 1 <<<"$said"); "
[ -z "$wrong" ] || {
    echo "== the last lines of the service"
    journalctl -u iogrid-programs.service -n 40 --no-pager
    end "FAILED, ${wrong%; }"
}

echo "== taking it away"
systemctl stop iogrid-programs.service
if pgrep -f "$tools" >/dev/null; then end "FAILED, something still runs after the service has ended"; fi
if grep -q "$disk\|/run/iogrid-programs" /proc/self/mountinfo; then end "FAILED, something is still mounted"; fi
rm -rf "$unit" "$tools" "$disk"
systemctl daemon-reload
ip netns delete iogrid-programs
[ "$made_account" = 0 ] || userdel "$account"
end "$(tail -n 1 <<<"$said")" 0
