#!/bin/sh
# Runs as root after the files are in place. dpkg says "configure <old version>", rpm says how
# many versions are there now.
case "$1:${2:-}" in
    configure: | 1:*)
        # It does not know who will use the program. The command from the website pairs the
        # machine and starts the service.
        echo "[iogrid] The program is installed. Last step: sign in at https://iogrid.org/onboard"
        echo "[iogrid] and run the command it shows. It pairs this machine and starts the service."
        exit 0 ;;
esac

# An update: what runs is the old program until its service starts again.
[ -d /run/systemd/system ] || exit 0
systemctl try-restart iogridd.service 2>/dev/null || true
for folder in /run/user/*; do
    [ -S "$folder/systemd/private" ] || continue
    systemctl --user --machine="$(stat -c %U "$folder")@.host" try-restart iogridd.service 2>/dev/null || true
done
