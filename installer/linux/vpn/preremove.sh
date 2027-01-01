#!/bin/sh
# Runs as root before the package goes, and before an update. After an update the new one starts again.
set -eu
case "$1" in
    remove) what=stop ;;            # dpkg. Whether it starts with the computer is a setting, which stays until "purge"
    0) what="disable --quiet --now" ;; # rpm, which keeps no settings
    *) exit 0 ;;
esac
if [ -d /run/systemd/system ]; then
    # shellcheck disable=SC2086 # one word or three
    systemctl $what iogrid-vpn.service || true
fi
# The computer is on its own internet again, whatever the service has managed itself. The number of this computer stays.
/usr/bin/iogrid-vpn put-back --off || true
