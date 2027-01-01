#!/usr/bin/env bash
# The program of the VPN as a release has it: builds vpn/ for both kinds of Mac, makes one file of them, and writes down
# what the signing service has to know of it. Leaves dist/VPN.tar.gz and dist/VPN.tar.gz.order.
#
#   programs.sh <commit>
#
# Needs a Mac with Xcode and Go. The version is that of daemon/Cargo.toml, as for the whole release. By IOGRID_UPDATE_KEY,
# IOGRID_UPDATE_KEY_NEXT and IOGRID_APPLE_TEAM the program knows its next version as ours, as iogridd does. Without them
# it never takes one (docs/adr/0035).
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
commit=${1:?which commit}
version=$(sed -n 's/^version = "\(.*\)"/\1/p' ../../../daemon/Cargo.toml | head -n 1)
its=github.com/iogrid/iogrid/vpn/computer
knows="-X main.version=$version -X $its.team=${IOGRID_APPLE_TEAM:-}"
knows+=" -X $its.signer=${IOGRID_UPDATE_KEY:-} -X $its.nextSigner=${IOGRID_UPDATE_KEY_NEXT:-}"
mkdir -p build
for arch in arm64 amd64; do
    CGO_ENABLED=0 GOOS=darwin GOARCH=$arch GOWORK=off go build -C ../../../vpn -trimpath \
        -ldflags "$knows" -o "$PWD/build/iogrid-vpn-$arch" ./cmd/iogrid-vpn
done
# The second step stops unless the program says this version.
make program program-order VERSION="$version" COMMIT="$commit" ARM64=build/iogrid-vpn-arm64 AMD64=build/iogrid-vpn-amd64
