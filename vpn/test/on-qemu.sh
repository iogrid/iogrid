#!/usr/bin/env bash
# The trial of the VPN in a whole Linux of its own (QEMU), which is gone afterwards: nothing changes on this machine, and
# no root is needed. It is an arm64 one, emulated in software; all of it takes up to an hour.
#
#   on-qemu.sh <debian|ubuntu|ubuntu-22|ubuntu-26|alma-9|alma-10|fedora|alpine> [what root does there, in vpn/; test/on-linux.sh if nothing]
#
# Needed: qemu-system-aarch64 with its firmware, mtools, curl, python3, go and the internet.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
which=$1
shift
if [ $# = 0 ]; then
  set -- bash test/on-linux.sh
  [ "$which" != debian ] || set -- env NAMES=file "$@"
  [ -z "${SIGN_IN:-}" ] || set -- env SIGN_IN=/root/trial/sign-in "$@" # test/on-linux.sh says what that is
fi
firmware=${QEMU_EFI_AARCH64:-/usr/share/qemu-efi-aarch64/QEMU_EFI.fd}
host=10.0.2.2 # this machine, as the other one sees it

ubuntu=https://cloud-images.ubuntu.com/releases
alma=https://repo.almalinux.org/almalinux
case "$which" in
debian) # its trial is the one without systemd-resolved
  image=https://cloud.debian.org/images/cloud/trixie/20261217-2695/debian-13-genericcloud-arm64-20261217-2695.qcow2
  sum=d9edec26f04bb196caa6d49e351be5b2b1e34db01cfb954b4a70da605b4c64e2128b7520c8ca25e226da2c504ca56c35df186c3ee62368aa62b5a615c283135c ;;
ubuntu) image=$ubuntu/noble/release-20261213/ubuntu-24.04-server-cloudimg-arm64.img
  sum=ea34206e23c020547e9545654f3ac9369bfd6e02b5d29e0686b143a14cbe73a7 ;;
ubuntu-22) image=$ubuntu/jammy/release-20261213/ubuntu-22.04-server-cloudimg-arm64.img
  sum=da58081ede3524e4807735659f93c34e5ca15a329a382f720bbc4ea0b7d3b0fb ;;
ubuntu-26) image=$ubuntu/resolute/release-20261212/ubuntu-26.04-server-cloudimg-arm64.img
  sum=7fd0f52ad740e2ab1b174b3019eded655ed9334a5815098eb0e8c0056b9ee950 ;;
alma-9) image=$alma/9/cloud/aarch64/images/AlmaLinux-9-GenericCloud-9.9-20261130.aarch64.qcow2
  sum=8ca1c56cf119a8ace6e3cd2cbde42b9e71de6c60a2dd973ccce522137c00a0a2 ;;
alma-10) image=$alma/10/cloud/aarch64/images/AlmaLinux-10-GenericCloud-10.3-20261207.0.aarch64.qcow2
  sum=9c852bb1b5cedd205e267f160fb2ecfedcd179b68df78dfda69b1d291b5c8135 ;;
fedora) image=https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/aarch64/images/Fedora-Cloud-Base-Generic-45-1.4.aarch64.qcow2
  sum=1632acc8bc14d45b6c9596a0acc71b070d3748d1abdcf1a519be5c983bb0286c ;;
alpine) image=https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/cloud/alpine-3.25.1-aarch64-cloudinit-r0.qcow2
  sum=159a1f9902105e22e678798c7a5ab841c20373db275d5465ad7d9cef5b051673ade25f374c1a1c63ce7d75dd1f9e09b4b58158df9ad6a2a2582daa50ec48c8f1 ;;
*) echo "on-qemu.sh: which Linux?" >&2; exit 2 ;;
esac

work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT
mkdir -p build "$work/www"
CGO_ENABLED=0 GOARCH=arm64 go build -trimpath -ldflags "-X main.version=trial" -o build/iogrid-vpn-arm64 ./cmd/iogrid-vpn
CGO_ENABLED=0 GOARCH=arm64 go test -c -o build/on-linux-arm64 ./computer
CGO_ENABLED=0 GOARCH=arm64 go build -o build/open-arm64 test/open.go
CGO_ENABLED=0 GOARCH=arm64 go build -o build/standin-arm64 ./test/standin
if [ -n "${SIGN_IN:-}" ]; then (umask 077; cp "$SIGN_IN" "$work/sign-in"); fi
tar -czf "$work/www/trial.tar.gz" build/{iogrid-vpn,on-linux,open,standin}-arm64 test ${SIGN_IN:+-C "$work" sign-in}
curl -fsSL --retry 3 -o "$work/disk" "$image"
case ${#sum} in
64) sha256sum --quiet -c <<<"$sum  $work/disk" ;;
*) sha512sum --quiet -c <<<"$sum  $work/disk" ;;
esac

web=$(python3 -c "import socket; print(socket.create_server(('127.0.0.1', 0)).getsockname()[1])")
python3 -m http.server "$web" --bind 127.0.0.1 --directory "$work/www" >"$work/www.log" 2>&1 &
printf '%q ' "$@" >"$work/www/command"
echo "instance-id: vpn" >"$work/meta-data"
cat >"$work/user-data" <<EOF
#cloud-config
write_files:
  - path: /etc/systemd/system/trial.service
    content: |
      [Unit]
      Wants=network-online.target
      After=network-online.target cloud-final.service
      [Service]
      ExecStart=/bin/sh /usr/local/sbin/trial
      Environment=HOME=/root
      # As an administrator at the keyboard, where SELinux tells them apart.
      SELinuxContext=-unconfined_u:unconfined_r:unconfined_t:s0-s0:c0.c1023
  - path: /usr/local/sbin/trial
    content: |
      {
          dmesg -n 1; mkdir -p /root/trial && cd /root/trial
          echo "BEGIN OF THE TRIAL"
          curl -fsS --retry 30 --retry-delay 2 --retry-connrefused http://$host:$web/trial.tar.gz | tar -xz --no-same-owner
          curl -fsS http://$host:$web/command -o command && bash command
          echo "END OF THE TRIAL \$?"
      } >/dev/ttyAMA0 2>&1 </dev/null
      poweroff
runcmd:
  # The login there would take the line away from the trial, and whoever writes on it then fails.
  - |
    if [ -d /run/systemd/system ]; then
      systemctl mask --now serial-getty@ttyAMA0.service
      systemctl start --no-block trial.service
    else
      apk add bash curl sed
      sed -i /ttyAMA0/d /etc/inittab; kill -HUP 1
      setsid sh /usr/local/sbin/trial &
    fi
EOF
mformat -C -i "$work/seed" -v CIDATA -f 1440 ::
mcopy -i "$work/seed" "$work/user-data" "$work/meta-data" ::

: >"$work/said"
tail -f "$work/said" 2>/dev/null | sed -un 's/\r//g; /^BEGIN OF THE TRIAL/,/^END OF THE TRIAL/p' &
rc=0
timeout "${MINUTES:-60}m" qemu-system-aarch64 -machine virt -cpu cortex-a72 -accel tcg,thread=multi -smp 4 -m 2048 -bios "$firmware" \
  -display none -S -monitor stdio -serial "file:$work/said" -no-reboot \
  -drive "if=none,id=disk,format=qcow2,file=$work/disk" -device virtio-blk-pci,drive=disk,bootindex=0 \
  -drive "if=none,id=seed,format=raw,file=$work/seed,readonly=on" -device virtio-blk-pci,drive=seed \
  -netdev user,id=net -device virtio-net-pci,netdev=net,romfile= \
  <<<$'block_resize disk 20G\ncont' >"$work/monitor" || rc=$? # the disk of Ubuntu 22.04 is full after an "apt-get update"
sleep 2
[ $rc = 0 ] || { echo "the machine did not switch itself off: $rc"; tail -n 40 "$work/said"; exit 1; }
grep -q '^END OF THE TRIAL 0' "$work/said" || { grep -q '^END OF THE TRIAL' "$work/said" || tail -n 60 "$work/said"; exit 1; }
