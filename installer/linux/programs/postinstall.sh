#!/bin/sh
# Runs as root after the files are in place. What runs goes on with the new ones; nothing starts here that did not run.
[ ! -d /run/systemd/system ] || systemctl try-restart iogrid-programs.service \
    || echo "[iogrid] The place for programs of customers could not start again. Look at: journalctl -u iogrid-programs"
exit 0
