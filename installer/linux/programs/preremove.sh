#!/bin/sh
# Runs as root before the package goes, and before an update. After an update the new one starts again.
case "$1" in
    remove | 0) [ ! -d /run/systemd/system ] || systemctl disable --quiet --now iogrid-programs.service || true ;;
esac
exit 0
