#!/usr/bin/env bash
# The program of the VPN as a release has it: builds vpn/ for both kinds of Mac, makes one file of them, and writes down
# what the signing service has to know of it. Leaves dist/VPN.tar.gz and dist/VPN.tar.gz.order.
#
#   programs.sh <commit>
#
# Needs a Mac with Xcode and Go. The version is that of daemon/Cargo.toml, as for the whole release.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
commit=${1:?which commit}
version=$(sed -n 's/^version = "\(.*\)"/\1/p' ../../../daemon/Cargo.toml | head -n 1)
mkdir -p build
for arch in arm64 amd64; do
    CGO_ENABLED=0 GOOS=darwin GOARCH=$arch GOWORK=off go build -C ../../../vpn -trimpath \
        -ldflags "-X main.version=$version" -o "$PWD/build/iogrid-vpn-$arch" ./cmd/iogrid-vpn
done
# The second step stops unless the program says this version.
make program program-order VERSION="$version" COMMIT="$commit" ARM64=build/iogrid-vpn-arm64 AMD64=build/iogrid-vpn-amd64
