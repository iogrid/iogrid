#!/usr/bin/env bash
# After an update of the package the new program runs, and nobody has to restart anything: the service of
# the person, the one of a VPN exit, and the one that locks in the programs of customers.
#
#   linux-restart.sh <the .deb that is installed already>
#
# For a machine with systemd that is thrown away: it makes services of these names that only sleep.
set -euo pipefail
deb=$(realpath "$1")
XDG_RUNTIME_DIR=/run/user/$(id -u)
export XDG_RUNTIME_DIR
own=$HOME/.config/systemd/user
said=$(mktemp)
sleeps=$'[Service]\nExecStart=/usr/bin/sleep infinity'

sudo loginctl enable-linger "$(id -un)"
for _ in {1..50}; do
    [ ! -S "$XDG_RUNTIME_DIR/systemd/private" ] || break
    sleep 0.2
done
mkdir -p "$own"
echo "$sleeps" >"$own/iogridd.service"
for name in iogridd iogrid-programs; do
    echo "$sleeps" | sudo tee "/etc/systemd/system/$name.service" >/dev/null
done
systemctl --user daemon-reload
sudo systemctl daemon-reload

processes() {
    systemctl --user show -p MainPID --value iogridd.service
    systemctl show -p MainPID --value iogridd.service
    systemctl show -p MainPID --value iogrid-programs.service
}
update() { sudo dpkg --install "$deb" | tee "$said"; }

update
[ "$(processes | sort -u)" = 0 ] || { echo "an update started what did not run" >&2; exit 1; }

systemctl --user start iogridd.service
sudo systemctl start iogridd.service iogrid-programs.service
mapfile -t before < <(processes)
update
mapfile -t after < <(processes)
echo "before: ${before[*]}, after: ${after[*]}"
for i in 0 1 2; do
    if [ "${before[$i]}" = 0 ] || [ "${after[$i]}" = 0 ] || [ "${before[$i]}" = "${after[$i]}" ]; then
        echo "service $i did not start again" >&2
        exit 1
    fi
done
if grep -F '[iogrid]' "$said"; then echo "it says something to a person who has nothing to do" >&2; exit 1; fi

# Whose service cannot start again hears it.
printf '[Service]\nType=oneshot\nExecStart=/usr/bin/false\n' >"$own/iogridd.service"
update
grep -q 'could not start again' "$said"

sudo systemctl stop iogridd.service iogrid-programs.service
sudo rm /etc/systemd/system/iogridd.service /etc/systemd/system/iogrid-programs.service
rm "$own/iogridd.service" "$said"
systemctl --user daemon-reload
sudo systemctl daemon-reload
echo "an update starts again what runs"
