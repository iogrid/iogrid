#!/bin/sh
# Runs as root after the files are in place, at the first installation and at each update.
# What runs is the old program until its service starts again.
runs=no
again() { # <service> <systemctl, and how to reach it>...
    service=$1
    shift
    case "$("$@" is-active "$service" 2>/dev/null)" in
        active | activating | reloading) ;;
        *) return 0 ;;
    esac
    runs=yes
    if ! "$@" daemon-reload || ! "$@" restart "$service"; then
        echo "[iogrid] $service could not start again. Restart this computer, so that the new program runs."
    fi
}

if [ -d /run/systemd/system ]; then
    # The part that locks in the programs of customers comes first: iogridd talks to it.
    again iogrid-programs.service systemctl
    again iogridd.service systemctl
    for folder in /run/user/*; do
        [ -S "$folder/systemd/private" ] || continue
        again iogridd.service runuser -u "$(stat -c %U "$folder")" -- \
            env "XDG_RUNTIME_DIR=$folder" systemctl --user
    done
fi

# dpkg says "configure <old version>", rpm says how many versions are there now.
case "$runs:$1:${2:-}" in
    no:configure: | no:1:*)
        # It does not know who will use the program. The command from the website pairs the
        # machine and starts the service.
        echo "[iogrid] The program is installed. Last step: sign in at https://iogrid.org/onboard"
        echo "[iogrid] and run the command it shows. It pairs this machine and starts the service."
        ;;
esac
exit 0
