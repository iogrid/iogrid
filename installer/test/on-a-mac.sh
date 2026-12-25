#!/usr/bin/env bash
# The Mac part of installer-ci on one Mac that is thrown away afterwards: builds
# iogridd and providers-svc, then goes the whole way of e2e.sh with them.
# .github/workflows/installer-on-iogrid.yml runs it in a virtual machine of ioGrid.
# Needs Apple silicon, Xcode and Homebrew. Leaves build/iogridd-darwin-arm64.
#
#   on-a-mac.sh [commit that "iogridd version" says]
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 CARGO_TERM_COLOR=never
export VERGEN_GIT_SHA=${1:-unknown}
start=$SECONDS
part() { echo "== $1: $((SECONDS - start)) s"; start=$SECONDS; }
# Long logs stay in files; the end of one is shown when its step fails.
quiet() { local log="build/$1.log"; shift; "$@" >"$log" 2>&1 || { tail -n 60 "$log"; exit 1; }; }

rm -rf build && mkdir build
sw_vers
quiet tools brew install go rustup protobuf
PATH="$(brew --prefix rustup)/bin:$PATH"
# In its folder, so that rust-toolchain.toml names the toolchain.
(cd daemon && rustup toolchain install) >build/rust.log 2>&1 || { tail -n 20 build/rust.log; exit 1; }
part "Go, Rust, protoc"
(cd daemon && cargo build --release --locked --bin iogridd) >build/iogridd.log 2>&1 ||
  { tail -n 60 build/iogridd.log; exit 1; }
cp daemon/target/release/iogridd build/iogridd-darwin-arm64
part "iogridd"
(cd coordinator/services/providers-svc && GOWORK=off go build -o ../../../build/providers-svc ./cmd/providers-svc)
part "providers-svc"
released=https://github.com/iogrid/iogrid/releases/download/provider-v0.1.3/iogridd-darwin-arm64
curl -fsSL --retry 3 -o build/older "$released"
curl -fsSL --retry 3 -o build/older.sh https://raw.githubusercontent.com/iogrid/iogrid/provider-v0.1.3/installer/install.sh
chmod +x build/older
installer/test/e2e.sh build/iogridd-darwin-arm64 build/providers-svc build/older build/older.sh
part "install, update, go back, uninstall"
