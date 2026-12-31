#!/usr/bin/env bash
# Makes the folder of a release of the machine for customers' programs on a Mac (docs/adr/0027): the disk that every
# Mac fetches, and beside it what the licences of its parts ask to give on with it. All files of the folder go into the
# public release that daemon/crates/core/src/program_machine.rs names.
#
#   release.sh <folder>
#
# The disk is the same one byte for byte wherever this commit is, and the last line says whether it is the one that
# iogridd wants. For that it needs x86-64 Linux with the Rust of daemon/rust-toolchain.toml and the tools of Ubuntu
# 24.04 that make.sh names, above all its zstd 1.5.5. No root.
set -euo pipefail
# The rights of the files are part of what is made, and every computer has another habit.
umask 022

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
daemon=$(cd "$here/../../.." && pwd)
to=$(realpath -m "$1")
wanted=$daemon/crates/core/src/program_machine.rs
name=$(sed -n 's/^    name: "\(.*\)",$/\1/p' "$wanted")
sum=$(sed -n 's/^    sha256: "\(.*\)",$/\1/p' "$wanted")
mkdir -p "$to"
work=$(mktemp -d "$to.XXXXXX")
trap 'rm -rf "$work"' EXIT

# fetch <sha256> <address> <file>
fetch() {
    [ -s "$3" ] || curl -fsSL --retry 5 --retry-all-errors -o "$3" "$2"
    echo "$1  $3" | sha256sum -c --quiet -
}

echo "== iogrid-machine, static for arm64"
cd "$daemon"
host=x86_64-unknown-linux-gnu
target=aarch64-unknown-linux-musl
std=rust-std-1.95.0-$target
rustc --version | grep -q "^rustc 1.95.0 " || { echo "this needs Rust 1.95.0" >&2; exit 1; }
# Another version packs the same files into other bytes.
zstd --version | grep -qF " v1.5.5," || { echo "this needs zstd 1.5.5, and here is $(zstd --version)" >&2; exit 1; }
rust=$(rustc --print sysroot)
fetch f6710416ed9a7d5cf2a15efa761eb79a1deeb43f9961bbe05cc97bec4ef9064a "https://static.rust-lang.org/dist/$std.tar.xz" "$work/$std.tar.xz"
tar -xJf "$work/$std.tar.xz" -C "$work"
mkdir -p "$work/rust/lib/rustlib"
ln -s "$rust/lib/rustlib/$host" "$work/$std/rust-std-$target/lib/rustlib/$target" "$work/rust/lib/rustlib/"
# In front of the compiler and not in RUSTFLAGS: cargo mixes those into the names of everything, and then the program
# would depend on the folder that it is built in.
cat >"$work/rustc" <<END
#!/bin/sh
exec "\$@" --sysroot="$work/rust" --remap-path-prefix="$work=/work" --remap-path-prefix="$daemon=/daemon" \\
    --remap-path-prefix="${CARGO_HOME:-$HOME/.cargo}=/cargo"
END
chmod +x "$work/rustc"
env -u RUSTFLAGS -u CARGO_ENCODED_RUSTFLAGS -u CARGO_BUILD_RUSTFLAGS \
    RUSTC_WRAPPER="$work/rustc" CARGO_TARGET_DIR="$work/target" \
    CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER="$rust/lib/rustlib/$host/bin/rust-lld" \
    cargo build -q --release --locked -p iogrid-program-machine --bin iogrid-machine --target "$target"
program=$work/target/$target/release/iogrid-machine
if grep -aqF -e "$work" -e "$daemon" -e "${CARGO_HOME:-$HOME/.cargo}" "$program"; then
    echo "the name of a folder of this computer is in it" >&2
    exit 1
fi
sha256sum "$program" | sed "s|$work/||"

echo "== the disk"
bash "$here/make.sh" "$program" "$to/$name"

echo "== the sources of Debian's parts"
mkdir "$work/sources"
while read -r dsc path; do
    case "$dsc" in '#'* | '') continue ;; esac
    from=https://snapshot.debian.org/archive/$(dirname "$path")
    list=$work/sources/$(basename "$path")
    fetch "$dsc" "${from//+/%2b}/$(basename "${path//+/%2b}")" "$list"
    while read -r one _ file; do
        fetch "$one" "${from//+/%2b}/${file//+/%2b}" "$work/sources/$file"
    done < <(awk '/^Checksums-Sha256:/ { on = 1; next } /^[^ ]/ { on = 0 } on' "$list")
done <"$here/debian-sources.txt"
tar -C "$work" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf "$to/sources.tar" sources

cat >"$to/README.txt" <<END
$name is the small Linux machine in which a customer's program runs on a Mac with ioGrid. iogridd fetches it by
itself. What it is and what it keeps apart: docs/adr/0027-a-customers-program-on-a-mac.md in
https://github.com/iogrid/iogrid

The kernel, the boot loader, mke2fs, dmsetup and their libraries are those of Debian 13, unchanged. Their sources,
and in them their licences (GPL, LGPL, BSD and others), are in sources.tar. The program in it, iogrid-machine, is
ioGrid's own under Apache-2.0: daemon/crates/program-machine in the repository above.

To make the same disk again, at the commit of this release:
    bash daemon/crates/program-machine/machine/release.sh <folder>
END
cd "$to"
sha256sum "$name" sources.tar README.txt | tee SHA256SUMS
echo "$sum  $name" | sha256sum -c --quiet - \
    || { echo "$name is $(stat -c %s "$name") bytes long and not the one in $wanted" >&2; exit 1; }
echo "$name is the one that iogridd wants"
