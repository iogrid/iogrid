#!/bin/sh
# Runs as root when the package has gone.
set -eu
case "$1" in
    remove | 0) [ ! -d /run/systemd/system ] || systemctl daemon-reload || true ;;
    purge)
        # The number of this computer, and a paid month with it.
        rm -rf /var/lib/iogrid-vpn
        rm -f /etc/systemd/system/multi-user.target.wants/iogrid-vpn.service
        ;;
esac
