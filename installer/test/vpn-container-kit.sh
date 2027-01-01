#!/usr/bin/env bash
# Builds what vpn-container.sh needs, so that the machine of that trial builds nothing: versions of the VPN's container that
# take each other by themselves, with a key of this trial.
#
#   vpn-container-kit.sh <version> <amd64|arm64> <folder>
#
# The image of the release, of container/build.sh, goes into the same folder. Needed: Go, openssl, curl and python3, on Linux
# with an Intel or AMD processor.
set -euo pipefail

old=$1
arch=$2
mkdir -p "$3"
kit=$(realpath "$3")
cd "$(dirname "$0")/../.."
later() { echo "${old%.*}.$((${old##*.} + $1))"; }
bad=$(later 1)
new=$(later 2)

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
openssl genpkey -algorithm ed25519 -out "$work/key.pem"
key=$(openssl pkey -in "$work/key.pem" -pubout -outform DER | tail -c 32 | base64)
go_build() { # <version> <what>
    GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -C vpn -trimpath \
        -ldflags "-X main.version=$1 -X main.updateKey=$key" -o "$work/$1" "$2"
}
go_build "$old" ./cmd/iogrid-vpn
go_build "$new" ./cmd/iogrid-vpn
# It is ours and whole, and does not start.
go_build "$bad" ../installer/test/stand-in.go

# As a release has it.
for version in "$bad" "$new"; do
    folder=$kit/www/v$version
    mkdir -p "$folder"
    cp "$work/$version" "$folder/iogrid-vpn-linux-$arch"
    installer/list.sh "$version" "$folder" >"$folder/iogridd.json"
    openssl pkeyutl -sign -rawin -inkey "$work/key.pem" -in "$folder/iogridd.json" | base64 -w 0 >"$folder/iogridd.json.sig"
done
installer/container/build.sh "$old" "$arch" "$work/$old" "$kit/updates" vpn
