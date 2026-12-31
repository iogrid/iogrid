#!/usr/bin/env bash
# The whole way on a new Alpine, as a person goes it: the real install.sh out of a pipe, the
# real program, the real providers-svc, a code from it, the service of OpenRC, a restart of
# the machine, a second run of the command, uninstall. The machine is one of its own (QEMU),
# made here from the files of Alpine, so nothing changes on this one and no root is needed.
#
#   alpine.sh <iogridd-linux-musl-arm64> <providers-svc file>
#
# It needs qemu-system-aarch64 with its firmware, curl, jq, python3 and the internet. The
# machine is emulated in software; all of it takes about ten minutes.
set -euo pipefail
umask 022 # these folders become those of the machine, and root trusts no file where others can write

iogridd=$(realpath "$1")
providers_svc=$(realpath "$2")
here=$(cd "$(dirname "$0")" && pwd)
firmware=${QEMU_EFI_AARCH64:-/usr/share/qemu-efi-aarch64/QEMU_EFI.fd}

release=3.25.1
mirror=http://dl-cdn.alpinelinux.org/alpine/v3.25 # everything is checked: these by their sums, packages by Alpine
sums="76c75d9e2f489ff3616ab70108891d4a5966e5dd96065a4bd17f0738c213e85a  vmlinuz-virt
bcb5d2b6662334fe1aaa75b1d04e0a7f66215bc8594b6f25e2c112c1b28dc2be  initramfs-virt
6d7a213d43840d95379fc57b8ff9eb23ad054029776cc3f95c9cae10e76aa3e9  modloop-virt"

# This machine, as the one of the test sees it.
host=10.0.2.2
service_token=only-for-this-test
owner=00000000-0000-0000-0000-0000000e2e00

work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT
step() { printf '\n=== %s\n' "$*"; }
fail() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

# ------------------------------------------------------------------ servers
# Two doors that are free here.
read -r web api <<<"$(python3 -c "import socket; both = [socket.create_server(('127.0.0.1', 0)) for _ in 'ab']; print(*[s.getsockname()[1] for s in both])")"
www=$work/www
mkdir -p "$www/latest"
cp "$here/../install.sh" "$www/install"
cp "$iogridd" "$www/latest/iogridd-linux-musl-arm64"
(cd "$www/latest" && sha256sum iogridd-linux-musl-arm64 >iogridd-linux-musl-arm64.sha256)
for file in vmlinuz-virt initramfs-virt modloop-virt; do
    curl -fsS --retry 3 -o "$www/$file" "$mirror/releases/aarch64/netboot-$release/$file"
done
(cd "$www" && sha256sum --quiet -c <<<"$sums")
python3 -m http.server "$web" --bind 127.0.0.1 --directory "$www" >"$work/www.log" 2>&1 &
LISTEN_ADDR=127.0.0.1:$api IOGRID_SERVICE_TOKEN=$service_token "$providers_svc" >"$work/providers.log" 2>&1 &
for url in http://127.0.0.1:$web/install http://127.0.0.1:$api/readyz; do
    curl -fs --retry 30 --retry-delay 1 --retry-connrefused -o /dev/null "$url" || fail "$url does not answer: $(cat "$work"/*.log)"
done
rpc() { # <method> <json>
    curl -fsS -H "Authorization: Bearer $service_token" -H "Content-Type: application/json" \
        --data "$2" "http://127.0.0.1:$api/iogrid.providers.v1.ProviderRegistrationService/$1"
}
code() { rpc IssuePairingToken "{\"owner_user_id\":{\"value\":\"$owner\"}}" | jq -er .pairingToken; }

# ------------------------------------------------------------------ the machine
# At each start it fetches one script from here, runs it, and switches itself off.
own=$work/own
mkdir -p "$own/etc/local.d" "$own/etc/network" "$own/etc/apk" "$own/etc/runlevels/default" "$own/etc/runlevels/boot"
echo alpine >"$own/etc/hostname"
echo alpine-base >"$own/etc/apk/world"
printf '%s/main\n%s/community\n' "$mirror" "$mirror" >"$own/etc/apk/repositories"
printf 'auto lo\niface lo inet loopback\nauto eth0\niface eth0 inet dhcp\n' >"$own/etc/network/interfaces"
: >"$own/etc/.default_boot_services"
ln -s /etc/init.d/local "$own/etc/runlevels/default/local"
ln -s /etc/init.d/networking "$own/etc/runlevels/boot/networking"
cat >"$own/etc/local.d/test.start" <<EOF
#!/bin/sh
{
    wget -qO /run/step http://$host:$web/step && sh /run/step
    echo "END OF STEP \$?"
} >/dev/console 2>&1 </dev/null
sync
poweroff
EOF
chmod 755 "$own/etc/local.d/test.start"
tar -czf "$www/own.apkovl.tar.gz" --owner=0 --group=0 -C "$own" etc

truncate -s 3G "$work/disk"
machine() { # <name> <file with the script> [options for qemu]: starts it, waits until it is off
    local name=$1
    cp "$2" "$www/step"
    shift 2
    timeout 1200 qemu-system-aarch64 -machine virt -cpu cortex-a72 -accel tcg -smp 2 -m 1024 \
        -display none -monitor none -serial "file:$work/$name.log" \
        -drive "if=none,id=disk,format=raw,file=$work/disk" -device virtio-blk-pci,drive=disk,bootindex=0 \
        -netdev user,id=net -device virtio-net-pci,netdev=net,romfile= "$@" </dev/null || fail "$name: the machine did not switch itself off: $(tail -n 60 "$work/$name.log")"
    # The machine has said its lines on a serial line, among those of the system.
    tr -d '\r' <"$work/$name.log" >"$work/$name.txt"
    if [ "$name" != disk ]; then sed -n '/BEGIN OF STEP/,/END OF STEP/s/^/  | /p' "$work/$name.txt"; fi
    grep -q "^END OF STEP 0" "$work/$name.txt" || fail "$name: $(tail -n 60 "$work/$name.txt")"
}
said() { sed -n "s/^$2=//p" "$work/$1.txt" | tail -n 1; }

step "A new Alpine $release on a disk"
cat >"$work/disk.sh" <<EOF
echo BEGIN OF STEP
export ERASE_DISKS=/dev/vda USE_EFI=1
apk update -q && setup-disk -m sys -s 0 /dev/vda
EOF
machine disk "$work/disk.sh" -kernel "$www/vmlinuz-virt" -initrd "$www/initramfs-virt" \
    -append "console=ttyAMA0 quiet ip=dhcp modules=loop,squashfs,virtio_net alpine_repo=$mirror/main modloop=http://$host:$web/modloop-virt apkovl=http://$host:$web/own.apkovl.tar.gz"

# What each step looks at. The program calls its server at home: this one is reached through 127.0.0.1.
cat >"$work/look.sh" <<EOF
fail() { echo "FAIL: \$*"; /usr/local/bin/iogridd status; grep iogridd /var/log/messages | grep -v 401 | tail -n 12; exit 1; }
nc -lk -p 18080 -s 127.0.0.1 -e nc $host $api &
wait_up() {
    for i in \$(seq 90); do
        if /usr/local/bin/iogridd status >/run/status 2>&1; then return 0; fi
        sleep 2
    done
    cat /run/status
    fail "\$1"
}
the_program() { pgrep -x -U iogrid iogridd; }
look() {
    wait_up "\$1: it does not run"
    cat /run/status
    [ "\$(the_program | wc -l)" = 1 ] || fail "\$1: running programs: \$(the_program)"
    [ "\$(ps -o user= -p "\$(the_program)")" = iogrid ] || fail "\$1: it runs in another account"
    rc-service iogridd status || fail "\$1: OpenRC does not know that it runs"
    rc-update show default | grep iogridd || fail "\$1: it does not start with the machine"
    echo "rights=\$(sed -n 's/^CapEff:[^0-9a-f]*//p' "/proc/\$(the_program)/status")"
    echo "id=\$(sed -n 's/^provider_id = "\\(.*\\)"/\\1/p' /var/lib/iogrid/config.toml)"
}
EOF

step "The one command, for a VPN exit"
cat "$work/look.sh" - >"$work/install.sh" <<EOF
echo BEGIN OF STEP
ls -ld / /etc /etc/init.d
if command -v curl; then fail "this Alpine is not new"; fi
wget -qO- http://$host:$web/install | IOGRID_PAIR_CODE=$(code) IOGRID_VPN=1 IOGRID_REGION=test \
    IOGRID_RELEASE_URL=http://$host:$web IOGRID_COORDINATOR_URL=http://127.0.0.1:18080 sh || fail "exit code \$?"
look "after the installation"
for i in \$(seq 30); do [ ! -e /sys/class/net/iogrid0 ] || break; sleep 1; done
ip -brief link
cat /proc/sys/net/ipv4/ip_forward
iptables -t nat -S | grep -i iogrid
ls -l /dev/net/tun /etc/init.d/iogridd
first=\$(the_program)
kill -KILL "\$first"
sleep 15
look "after a crash"
[ "\$(the_program)" != "\$first" ] || fail "it is the old one"
tail -n 25 /var/log/messages | grep iogridd | tail -n 5
EOF
machine install "$work/install.sh" -bios "$firmware"
id=$(said install id)
[ -n "$id" ] || fail "it has no number"
[ "$(said install rights)" = 0000000000003000 ] || fail "its rights are $(said install rights), and not only the two for the network"

step "After a restart it runs again by itself; the command a second time keeps the machine; uninstall"
cat "$work/look.sh" - >"$work/again.sh" <<EOF
echo BEGIN OF STEP
look "after the restart"
[ "\$(sed -n 's/^provider_id = "\\(.*\\)"/\\1/p' /var/lib/iogrid/config.toml)" = "$id" ] || fail "it is another machine now"
wget -qO- http://$host:$web/install | IOGRID_RELEASE_URL=http://$host:$web sh || fail "exit code \$?"
look "after the second time"
/usr/local/bin/iogridd uninstall || fail "uninstall"
sleep 2
[ -z "\$(pgrep iogridd)" ] || fail "it runs still"
for left in /etc/init.d/iogridd /etc/runlevels/default/iogridd /var/lib/iogrid /run/iogridd.pid; do
    [ ! -e "\$left" ] && [ ! -L "\$left" ] || fail "\$left is still there"
done
EOF
machine again "$work/again.sh" -bios "$firmware"
[ "$(said again id)" = "$id" ] || fail "it is another machine now: $(said again id), not $id"
[ "$(said again rights)" = 0000000000003000 ] || fail "after the second time its rights are $(said again rights)"

echo
echo "all of it passed"
