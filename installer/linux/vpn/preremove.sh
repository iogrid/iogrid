#!/bin/sh
# Runs as root before the package goes, and before an update. After an update the new one starts again.
set -eu
case "$1" in
    remove) what=stop ;;            # dpkg. Whether it starts with the computer is a setting, which stays until "purge"
    0) what="disable --quiet --now" ;; # rpm, which keeps no settings
    *) exit 0 ;;
esac
# This computer leaves the account that is signed in here. The service says whose that is, so it comes before its end.
/usr/bin/iogrid-vpn take-out || true
if [ -d /run/systemd/system ]; then
    # shellcheck disable=SC2086 # one word or three
    systemctl $what iogrid-vpn.service || true
fi
# Whoever takes the application away does not want a part of it to go on without a word. A service that somebody else has
# written lies in /etc and stays as it is.
if [ -f /var/lib/iogrid-vpn/added.json ] && [ -d /run/systemd/system ]; then
    stopped=
    for earns in iogridd.service iogrid-programs.service; do
        [ "$(systemctl show -p FragmentPath --value "$earns")" = "/usr/lib/systemd/system/$earns" ] || continue
        systemctl disable --quiet --now "$earns" || true
        stopped=yes
    done
    [ "$1" = remove ] && tool=apt || tool=dnf
    [ -z "$stopped" ] || echo "[iogrid] This computer does not earn any more. To take the programs for that away too: sudo $tool remove iogrid-programs iogrid"
fi
# The computer is on its own internet again, whatever the service has managed itself. The key of who is
# signed in goes; the number of this computer stays where a month was paid on it before there were accounts.
/usr/bin/iogrid-vpn put-back --off || true
