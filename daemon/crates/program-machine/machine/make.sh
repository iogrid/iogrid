#!/usr/bin/env bash
# Makes the disk that the small machine of a customer's program starts from (docs/adr/0025).
#
#   make.sh <iogrid-machine, static, for arm64> <the disk to write>
#
# Needs curl, dpkg-deb, xz, cpio, zstd, sfdisk, mkfs.vfat and mtools, and no root. Packages that are there
# already are taken from IOGRID_MACHINE_CACHE.
set -euo pipefail
# The rights and the times of the files are part of what is made, and every computer has another habit.
umask 022
export TZ=UTC

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
program=$(realpath "$1")
disk=$(realpath -m "$2")
work=$(mktemp -d "$(dirname "$disk")/machine.XXXXXX")
trap 'rm -rf "$work"' EXIT
cache=${IOGRID_MACHINE_CACHE:-$work/packages}
files=$work/files
mkdir -p "$cache" "$files" "$work/debian"

# The first process has nothing beside itself, so it brings all of it.
file -b "$program" | grep -q 'ARM aarch64.*static' || { echo "$program is not static for arm64" >&2; exit 1; }

while read -r sum path; do
    case "$sum" in '#'* | '') continue ;; esac
    package=$cache/$(basename "$path")
    [ -s "$package" ] || curl -fsSL --retry 5 --retry-all-errors -o "$package" \
        "https://snapshot.debian.org/archive/${path//+/%2b}"
    echo "$sum  $package" | sha256sum -c --quiet -
    dpkg-deb -x "$package" "$work/debian"
done <"$here/debian.txt"
debian=$work/debian

install -m 755 "$program" "$files/init"

# In this order, each after what it needs. There is none for the network card, on purpose: Tart cannot start a
# machine without one.
mkdir "$files/drivers"
number=10
for driver in virtio-rng virtio_blk dm-mod dm-crypt xts aes-ce-cipher aes-ce-blk \
    vsock vmw_vsock_virtio_transport_common vmw_vsock_virtio_transport; do
    from=$(find "$debian/usr/lib/modules" -name "$driver.ko.xz")
    xz -dc "$from" >"$files/drivers/$number-$driver.ko"
    number=$((number + 1))
done

mkdir "$files/tools" "$files/lib"
lib=$debian/usr/lib/aarch64-linux-gnu
cp -L "$debian/usr/sbin/mke2fs" "$debian/usr/sbin/dmsetup" "$files/tools/"
cp -L "$lib/ld-linux-aarch64.so.1" "$files/lib/"
for name in libc.so.6 libm.so.6 libext2fs.so.2 libe2p.so.2 libcom_err.so.2 libblkid.so.1 libuuid.so.1 \
    libdevmapper.so.1.02.1 libselinux.so.1 libpcre2-8.so.0 libudev.so.1 libcap.so.2; do
    cp -L "$lib/$name" "$files/tools/"
done
# Whatever a new package needs more, is found here and not on somebody's Mac.
for one in "$files"/tools/*; do
    for needs in $(readelf -d "$one" | sed -n 's/.*(NEEDED).*\[\(.*\)\]/\1/p'); do
        [ -e "$files/tools/$needs" ] || [ -e "$files/lib/$needs" ] \
            || { echo "$one needs $needs" >&2; exit 1; }
    done
done

chmod -R u=rwX,go=rX "$files"
find "$files" -exec touch -h -d @0 {} +
(cd "$files" && find . | LC_ALL=C sort | cpio --quiet --reproducible -o -H newc -R 0:0) | zstd -q -19 -o "$work/initrd"

cat >"$work/grub.cfg" <<'END'
set timeout=0
linux /linux quiet loglevel=0 panic=-1
initrd /initrd
boot
END

# One part, from which the machine starts, in the only file system that its start can read.
size=$(du -cB1M --apparent-size "$debian"/boot/vmlinuz-* "$work/initrd" | tail -1 | cut -f1)
size=$((size + 40))
rm -f "$disk"
truncate -s "$((size + 2))M" "$disk"
sfdisk -q "$disk" <<END
label: gpt
label-id: 00000000-0000-4000-8000-000000000001
start=1MiB, size=${size}MiB, type=uefi, uuid=00000000-0000-4000-8000-000000000002
END
mkfs.vfat -F 32 -i 00000001 --invariant --offset 2048 "$disk" "$((size * 1024))" >/dev/null
export MTOOLS_SKIP_CHECK=1 SOURCE_DATE_EPOCH=0
to="$disk@@1M"
mmd -i "$to" ::/EFI ::/EFI/BOOT ::/EFI/debian
mcopy -i "$to" "$debian/usr/lib/grub/arm64-efi-signed/grubaa64.efi.signed" ::/EFI/BOOT/BOOTAA64.EFI
mcopy -i "$to" "$work/grub.cfg" ::/EFI/debian/grub.cfg
mcopy -i "$to" "$debian"/boot/vmlinuz-* ::/linux
mcopy -i "$to" "$work/initrd" ::/initrd
echo "$(basename "$disk"): $(stat -c %s "$disk") bytes, the start of it $(stat -c %s "$work/initrd")"
