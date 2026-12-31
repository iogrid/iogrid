#!/usr/bin/env bash
# Starts the real small machine (docs/adr/0025) in an emulator and tries what docs/contracts/programs-v1.md promises
# in section 8, points 1 to 5. It needs a Linux computer, no root and no /dev/kvm.
#
#   emulator.sh <iogrid-machine, static, for arm64> <vhost-device-vsock> <a folder for what it makes> [<one trial>...]
#
# vhost-device-vsock (rust-vmm, 0.4.0) gives the emulated machine its socket to the outside, as Tart does it on a Mac.
# QEMU_EFI_AARCH64 is the firmware for QEMU: the file QEMU_EFI.fd of the package qemu-efi-aarch64.
#
# Each line that is tried begins with GOOD or BAD. The last line is "EMULATOR: all N are GOOD" with exit code 0, or
# "EMULATOR: BAD, ..." with 1. In the folder stays what each machine has said.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
program=$(realpath "$1")
vsock=$(realpath "$2")
mkdir -p "$3"
work=$(realpath "$3")
export IOGRID_MACHINE_CACHE=${IOGRID_MACHINE_CACHE:-$work/packages}

bash "$here/machine/make.sh" "$program" "$work/machine.img"

busybox=busybox-static_1.37.0-6+b9_arm64.deb
[ -s "$IOGRID_MACHINE_CACHE/$busybox" ] || curl -fsSL --retry 5 --retry-all-errors -o "$IOGRID_MACHINE_CACHE/$busybox" \
    "https://snapshot.debian.org/archive/debian/20261229T083517Z/pool/main/b/busybox/${busybox//+/%2b}"
echo "c833be48abfa16bc19c4966ec93e289ff1ce5d2f1476cad3a57bd105378cd15c  $IOGRID_MACHINE_CACHE/$busybox" \
    | sha256sum -c --quiet -
dpkg-deb -x "$IOGRID_MACHINE_CACHE/$busybox" "$work/busybox"

cd "$here"
cargo run --quiet --locked --example trial -- \
    "$work/machine.img" "$work/busybox/usr/bin/busybox" "$vsock" "${QEMU_EFI_AARCH64:?}" "$work" "${@:4}"
