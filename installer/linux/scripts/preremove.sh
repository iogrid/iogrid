#!/bin/sh
# Runs as root before the package goes, and before an update: then postinstall.sh starts again what runs.
case "$1" in remove | 0) ;; *) exit 0 ;; esac
[ -d /run/systemd/system ] || exit 0
# The services of this package. One that somebody else has written lies in /etc and stays as it is.
for service in iogridd.service iogrid-programs.service; do
    [ "$(systemctl show -p FragmentPath --value "$service")" != "/usr/lib/systemd/system/$service" ] \
        || systemctl disable --quiet --now "$service" || true
done
exit 0
