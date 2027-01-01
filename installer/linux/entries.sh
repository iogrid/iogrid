#!/usr/bin/env bash
# The files that lead a computer to our repository: iogrid.sources for apt, with the key in it, and iogrid.repo for dnf.
# releases.iogrid.org has them, and the package iogrid-vpn carries them (docs/adr/0036).
#
#   entries.sh <folder> <file with the public key> <address of the key, for dnf>
#
# A test sets URL to a server of its own.
set -euo pipefail

folder=$1
public=$2
key=$3
url=${URL:-https://releases.iogrid.org}

{
    printf 'Types: deb\nURIs: %s\nSuites: latest/\nSigned-By:\n' "$url"
    sed -e 's/^$/./' -e 's/^/ /' "$public"
} >"$folder/iogrid.sources"
# A fault of ours must not stop the updates of the whole system.
cat >"$folder/iogrid.repo" <<EOF
[iogrid]
name=ioGrid
baseurl=$url/latest
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=$key
skip_if_unavailable=1
EOF
