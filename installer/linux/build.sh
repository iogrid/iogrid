#!/usr/bin/env bash
# Builds the .deb and the .rpm for one processor. Needs nfpm and envsubst, and for the last one what programs/licences.sh needs.
#
#   build.sh <version> <amd64|arm64> <iogridd file> <output folder>
#   build.sh <version> <amd64|arm64> <iogrid-vpn file> <output folder> vpn <iogrid-vpn-app file>
#   build.sh <version> <amd64|arm64> <folder> <output folder> programs
#
# The last one takes the folder, and the version, from "install.sh place-files".
# The package of the VPN leads its computer to our repository. A test gives it another one: URL, and PUBLIC_KEY, a file.
set -euo pipefail

version=$1
arch=$2
bin=$(realpath "$3")
mkdir -p "$4"
out=$(realpath "$4")
which=${5:-}
app=${6:+$(realpath "$6")}
public=$(realpath "${PUBLIC_KEY:-$(dirname "$0")/iogrid.asc}")
cd "$(dirname "$0")"

case "$arch" in
    amd64) rpm_arch=x86_64 ;;
    arm64) rpm_arch=aarch64 ;;
    *) echo "no such processor: $arch" >&2; exit 2 ;;
esac
[ -x "$bin" ] || { echo "not a program: $bin" >&2; exit 2; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
case "$which" in
    "")
        name=iogrid config=nfpm.yaml
        sh ../install.sh user-unit >"$work/unit"
        sh ../install.sh system-unit >"$work/system-unit"
        sh ../install.sh place-unit >"$work/place-unit"
        ;;
    vpn)
        name=iogrid-vpn config=vpn/nfpm.yaml
        [ -x "$app" ] || { echo "not a program: $app" >&2; exit 2; }
        cp ../../vpn/computer/iogrid-vpn.service "$work/unit"
        # dnf wants a file. "iogrid-vpn earn" puts it there, so no network brings the key.
        ./entries.sh "$work" "$public" file:///etc/pki/rpm-gpg/RPM-GPG-KEY-iogrid
        cp "$public" "$work/iogrid.asc"
        ;;
    programs)
        name=iogrid-programs config=programs/nfpm.yaml
        if [ ! -x "$bin/runsc" ] || [ ! -s "$bin/made-of" ]; then echo "not the tools for programs: $bin" >&2; exit 2; fi
        programs/licences.sh "$bin" "$version" >"$work/licences.txt"
        ;;
    *) echo "no such package: $which" >&2; exit 2 ;;
esac
export IOGRID_VERSION=$version IOGRID_ARCH=$arch IOGRID_BIN=$bin IOGRID_UNIT=$work/unit IOGRID_APP=$app IOGRID_WORK=$work
# nfpm does not fill in variables in every field itself.
envsubst <"$config" >"$work/nfpm.yaml"

nfpm pkg --config "$work/nfpm.yaml" --packager deb --target "$out/$name-linux-$arch.deb"
nfpm pkg --config "$work/nfpm.yaml" --packager rpm --target "$out/$name-linux-$rpm_arch.rpm"
