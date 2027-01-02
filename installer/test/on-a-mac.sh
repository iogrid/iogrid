#!/usr/bin/env bash
# The Mac part of installer-ci on one Mac that is thrown away afterwards: builds iogridd for
# both kinds of Mac and providers-svc, goes the whole way of e2e.sh with them, and makes the
# programs and the package. For a release .github/workflows/installer-ci.yml orders this from
# ioGrid; installer-on-iogrid.yml does it by hand, for any branch.
# Needs Apple silicon, Xcode and Homebrew. Leaves in build/: iogridd-darwin-arm64,
# iogridd-darwin-amd64, Mac.tar.gz, iogrid.pkg and iogrid.pkg.order, and the program of the VPN: VPN.tar.gz and
# VPN.tar.gz.order.
#
#   on-a-mac.sh <commit>       what is built here, as "iogridd version" says it
#
# For a release APPLE_TEAM, UPDATE_KEY, UPDATE_KEY_NEXT, PHONE_SHA256 and PHONE_URL say what the programs are built
# with. An order cannot set the names that they know: ioGrid keeps those with IOGRID_ for itself.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 CARGO_TERM_COLOR=never
export VERGEN_GIT_SHA=$1
start=$SECONDS
part() { echo "== $1: $((SECONDS - start)) s"; start=$SECONDS; }
# Long logs stay in files; the end of one is shown when its step fails.
quiet() { local log="build/$1.log"; shift; "$@" >"$log" 2>&1 || { tail -n 60 "$log"; exit 1; }; }

rm -rf build && mkdir build
sw_vers
quiet tools brew install go rustup protobuf
PATH="$(brew --prefix rustup)/bin:$PATH"
macs=(aarch64-apple-darwin x86_64-apple-darwin)
# In its folder, so that rust-toolchain.toml names the toolchain.
(cd daemon && rustup toolchain install && rustup target add "${macs[@]}") >build/rust.log 2>&1 ||
  { tail -n 20 build/rust.log; exit 1; }
part "Go, Rust, protoc"
program() {
  cd daemon
  if [ -n "${APPLE_TEAM:-}" ]; then export IOGRID_APPLE_TEAM=$APPLE_TEAM; fi
  if [ -n "${PHONE_SHA256:-}" ]; then export IOGRID_PHONE_SHA256=$PHONE_SHA256 IOGRID_PHONE_URL=${PHONE_URL:?}; fi
  cargo build --release --locked --bin iogridd --target "${macs[0]}" --target "${macs[1]}"
}
(program) >build/iogridd.log 2>&1 || { tail -n 60 build/iogridd.log; exit 1; }
cp "daemon/target/${macs[0]}/release/iogridd" build/iogridd-darwin-arm64
cp "daemon/target/${macs[1]}/release/iogridd" build/iogridd-darwin-amd64
part "iogridd"
(cd coordinator/services/providers-svc && GOWORK=off go build -o ../../../build/providers-svc ./cmd/providers-svc)
part "providers-svc"
released=https://github.com/iogrid/iogrid/releases/download/provider-v0.1.3/iogridd-darwin-arm64
curl -fsSL --retry 3 -o build/older "$released"
curl -fsSL --retry 3 -o build/older.sh https://raw.githubusercontent.com/iogrid/iogrid/provider-v0.1.3/installer/install.sh
chmod +x build/older
installer/test/e2e.sh build/iogridd-darwin-arm64 build/providers-svc build/older build/older.sh
part "install, update, go back, uninstall"
quiet programs make -C installer/macos programs ARM64="$PWD/build/iogridd-darwin-arm64" AMD64="$PWD/build/iogridd-darwin-amd64"
grep '^build/mac/.*or newer$' build/programs.log
quiet package make -C installer/macos package COMMIT="$VERGEN_GIT_SHA"
installer/test/mac-package.sh installer/macos/dist/iogrid.pkg
cp installer/macos/dist/Mac.tar.gz installer/macos/dist/iogrid.pkg installer/macos/dist/iogrid.pkg.order build/
part "programs and package"
quiet vpn env IOGRID_APPLE_TEAM="${APPLE_TEAM:-}" IOGRID_UPDATE_KEY="${UPDATE_KEY:-}" IOGRID_UPDATE_KEY_NEXT="${UPDATE_KEY_NEXT:-}" \
  installer/macos/vpn/programs.sh "$VERGEN_GIT_SHA"
cp installer/macos/vpn/dist/VPN.tar.gz installer/macos/vpn/dist/VPN.tar.gz.order build/
part "the program of the VPN"
(cd build && shasum -a 256 iogridd-darwin-* Mac.tar.gz iogrid.pkg iogrid.pkg.order VPN.tar.gz VPN.tar.gz.order)
