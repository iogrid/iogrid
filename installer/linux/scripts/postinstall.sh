#!/bin/sh
# Runs as root after the files are in place, and does not know who will use the
# program. The command from the website pairs the machine and starts the service.
echo "[iogrid] The program is installed. Last step: sign in at https://iogrid.org/onboard"
echo "[iogrid] and run the command it shows. It pairs this machine and starts the service."
echo "[iogrid] After an update of a paired machine: systemctl --user restart iogridd"
