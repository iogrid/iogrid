#!/bin/sh
# The website serves the two installers as iogrid.org/install/{mac,linux,win}, the one of the
# VPN for Windows as iogrid.org/install/vpn-win, and the one of the command-line tool as
# iogrid.org/install-cli.sh. This copies them there; --check only says if a copy is old (CI
# runs that).
set -eu
cd "$(dirname "$0")"
web=../web/public/install

if [ "${1:-}" = --check ]; then
    if ! { cmp install.sh "$web/mac" && cmp install.sh "$web/linux" && cmp install.ps1 "$web/win" &&
        cmp install-vpn.ps1 "$web/vpn-win" && cmp install-cli.sh "$web-cli.sh"; }; then
        echo "Run installer/sync-web.sh and commit the result." >&2
        exit 1
    fi
else
    cp install.sh "$web/mac"
    cp install.sh "$web/linux"
    cp install.ps1 "$web/win"
    cp install-vpn.ps1 "$web/vpn-win"
    cp install-cli.sh "$web-cli.sh"
fi
