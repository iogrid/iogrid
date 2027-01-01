#!/usr/bin/env bash
# Builds what container.sh needs, so that the machine of that trial builds nothing: our services, the phone, and
# versions of ioGrid that take each other by themselves, with a key of this trial.
#
#   container-kit.sh <amd64|arm64> <folder>
#
# The image of the release, of container/build.sh, goes into the same folder. Needed: Go, Rust with the target of Alpine
# for this processor, clang, openssl, curl and python3, on Linux with an Intel or AMD processor.
set -euo pipefail

arch=$1
mkdir -p "$2"
kit=$(realpath "$2")
cd "$(dirname "$0")/../.."
case "$arch" in
    amd64) target=x86_64-unknown-linux-musl ;;
    arm64) target=aarch64-unknown-linux-musl ;;
    *) echo "no such processor: $arch" >&2; exit 2 ;;
esac

go_build() { # <folder> <what> <output> [more]
    GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -C "$1" -o "$kit/$3" "${@:4}" "$2"
}
go_build coordinator/services/providers-svc ./cmd/providers-svc providers-svc
go_build coordinator/services/vpn-svc ./cmd/vpn-svc vpn-svc
go_build . installer/test/edge.go edge
go_build vpn ../installer/test/stand-in.go stand-in

work=$(mktemp -d)
cp daemon/Cargo.toml daemon/Cargo.lock "$work"
trap 'cp "$work"/Cargo.* daemon; rm -rf "$work"' EXIT
old=$(sed -n 's/^version = "\([0-9.]*\)".*/\1/p' daemon/Cargo.toml | head -n 1)
later() { echo "${old%.*}.$((${old##*.} + $1))"; }
bad=$(later 1)
new=$(later 2)

openssl genpkey -algorithm ed25519 -out "$work/key.pem"
IOGRID_UPDATE_KEY=$(openssl pkey -in "$work/key.pem" -pubout -outform DER | tail -c 32 | base64)
export IOGRID_UPDATE_KEY
export CARGO_PROFILE_DEV_DEBUG=0 CARGO_PROFILE_DEV_OPT_LEVEL=1
export CARGO_TARGET_X86_64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld CC_x86_64_unknown_linux_musl=clang
export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld CC_aarch64_unknown_linux_musl=clang
iogridd() { # <version>
    (cd daemon && sed -i "s/^version = \"$old\"/version = \"$1\"/" Cargo.toml &&
        cargo build --bin iogridd --features update-kit --target "$target")
    mv "daemon/target/$target/debug/iogridd" "$work/$1"
}
iogridd "$old"
iogridd "$new"
# It is ours and whole, and does not start.
go_build vpn ../installer/test/stand-in.go "$bad" -ldflags "-X main.version=$bad"
mv "$kit/$bad" "$work/$bad"

# As a release has it. The package for Macs is what providers-svc looks for.
for version in "$bad" "$new"; do
    folder=$kit/www/v$version
    mkdir -p "$folder"
    cp "$work/$version" "$folder/iogridd-linux-musl-$arch"
    : >"$folder/iogrid.pkg"
    installer/list.sh "$version" "$folder" >"$folder/iogridd.json"
    openssl pkeyutl -sign -rawin -inkey "$work/key.pem" -in "$folder/iogridd.json" | base64 -w 0 >"$folder/iogridd.json.sig"
done
installer/container/build.sh "$old" "$arch" "$work/$old" "$kit/updates"
