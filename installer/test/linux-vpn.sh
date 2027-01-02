#!/usr/bin/env bash
# The package of the VPN on a system with systemd that is thrown away afterwards: install, update, take away, purge, and
# over what "iogrid-vpn install" has put there by hand. The VPN stays off all the time: vpn/test/on-linux.sh tries that.
# The switch for a desktop has tests of its own in vpn/app; here are its files, and who may open its panel.
#
#   linux-vpn.sh <the .deb or .rpm>
#
# As root. The program asks the live service nothing while it is off.
set -euo pipefail
set +h # the program is in /usr/bin at one time and in /usr/local/bin at another
package=$(realpath "$1")
service=iogrid-vpn.service
number=/var/lib/iogrid-vpn/state.json
said=$(mktemp)
fail() {
    echo "FAIL: $*" >&2
    cat "$said"
    systemctl status --no-pager "$service" || true
    exit 1
}
case "$package" in
    *.deb)
        put() { dpkg --install "$package" >"$said" 2>&1 || fail "the package cannot be installed"; }
        take() { dpkg --remove iogrid-vpn >"$said" 2>&1 || fail "the package cannot be taken away"; }
        list() { dpkg -L iogrid-vpn; }
        ;;
    *)
        put() { rpm --upgrade --force "$package" >"$said" 2>&1 || fail "the package cannot be installed"; }
        take() { rpm --erase iogrid-vpn >"$said" 2>&1 || fail "the package cannot be taken away"; }
        list() { rpm -ql iogrid-vpn; }
        ;;
esac
process() { systemctl show -p MainPID --value "$service"; }
runs() { # <what>
    for _ in {1..30}; do
        if iogrid-vpn status --json 2>/dev/null | tee "$said" | grep -q '"state":"off"'; then return 0; fi
        sleep 1
    done
    fail "$1: it does not run"
}
who() { grep -o '"number": *"[0-9]\{16\}"' "$number"; }
same() { [ "$(who)" = "$was" ] || fail "$1: it is another computer now"; }

put
runs "after the installation"
iogrid-vpn version
systemctl is-enabled --quiet "$service" || fail "it does not start with the computer"
[ "$(getent group iogrid-vpn | cut -d : -f 4)" = "" ] || fail "somebody is in the group"
[ "$(stat -c '%U %a' "$number")" = "root 600" ] || fail "the number is for others too"
was=$(who)
if runuser -u nobody -- iogrid-vpn off; then fail "anybody may switch it"; fi

switch=(/usr/bin/iogrid-vpn-app /usr/share/applications/iogrid-vpn.desktop /etc/xdg/autostart/iogrid-vpn.desktop
    /usr/share/icons/hicolor/256x256/apps/iogrid-vpn.png)
for file in "${switch[@]}"; do
    [ "$(stat -c %U:%G "$file")" = root:root ] || fail "$file is not of root"
    runuser -u nobody -- test -r "$file" || fail "$file is not for everybody"
done
list >"$said" # some systems leave out what goes to /usr/share/doc
for file in THIRD_PARTY.md licenses/gvisor-Apache-2.0.txt licenses/dbus-BSD-2-Clause.txt; do
    grep -qx "/usr/share/doc/iogrid-vpn/$file" "$said" || fail "the package has no $file"
done
[ "$(iogrid-vpn-app --version)" = "$(iogrid-vpn version)" ] || fail "the switch is of another version"
if pgrep -f /usr/bin/iogrid-vpn-app; then fail "the switch runs without a desktop"; fi
if env -u DISPLAY -u WAYLAND_DISPLAY runuser -u nobody -- iogrid-vpn-app --sign 2>"$said"; then fail "it starts without a screen"; fi
grep -q "no screen" "$said" || fail "without a screen it does not say so"

# The panel opens for the account that has started it, once, and for no other one, not even for root. The xdg-open here only
# writes the address down, and the xdg-settings names no browser: a real Chrome without a screen can take more than three
# seconds to give up, and until then the switch believes that it shows the panel.
there=$(mktemp -d)
# shellcheck disable=SC2016 # its own $1
printf '#!/bin/sh\necho "$1" >"%s/address"\n' "$there" >"$there/xdg-open"
printf '#!/bin/sh\nexit 1\n' >"$there/xdg-settings"
chmod 755 "$there" "$there/xdg-open" "$there/xdg-settings"
chown nobody "$there"
DISPLAY=:77 HOME=$there PATH=$there:$PATH runuser -u nobody -- /usr/bin/iogrid-vpn-app 2>"$said" &
for _ in {1..30}; do
    [ ! -s "$there/address" ] || break
    sleep 1
done
[ -s "$there/address" ] || fail "the panel does not open"
opens() { runuser -u "$1" -- curl -sL -b "" -o - "$(cat "$there/address")" >"$said" 2>&1 && grep -q "<title>ioGrid VPN" "$said"; }
for who in root daemon; do
    if opens "$who"; then fail "the panel opens for $who"; fi
done
opens nobody || fail "the panel does not open for the one who has started it"
if opens nobody; then fail "the address opens twice"; fi
pkill -f /usr/bin/iogrid-vpn-app
wait
rm -r "$there"

before=$(process)
put
runs "after an update"
[ "$(process)" != "$before" ] || fail "after an update the old one runs"
same "after an update"

systemctl disable --quiet --now "$service"
put
if systemctl is-active --quiet "$service"; then fail "an update starts what the administrator has switched off"; fi
systemctl enable --quiet --now "$service"
runs "switched on again"

take
if pgrep -x iogrid-vpn; then fail "it runs still"; fi
if [ -e /usr/bin/iogrid-vpn ] || [ -e /run/iogrid-vpn ]; then fail "something has stayed"; fi
for file in "${switch[@]}"; do
    case "$package:$file" in *.deb:/etc/*) continue ;; esac # a setting, which goes with "purge"
    [ ! -e "$file" ] || fail "$file has stayed"
done
same "taken away"
if grep -q '"key"\|"month"' "$number"; then fail "taken away: more than the number has stayed"; fi
put
if [ "${package%.deb}" = "$package" ]; then systemctl is-enabled --quiet "$service" || fail "it does not start with the computer"; fi
runs "back again"
same "back again"

# By hand before, and then the package, which was there once.
take
case "$package" in *.deb) dpkg --purge iogrid-vpn >"$said" 2>&1 || fail "purge" ;; *) rm -r /var/lib/iogrid-vpn ;; esac
[ ! -e /var/lib/iogrid-vpn ] || fail "purge leaves the number"
[ ! -e /etc/xdg/autostart/iogrid-vpn.desktop ] || fail "purge leaves a setting"
put
cp /usr/bin/iogrid-vpn /root/by-hand
if /root/by-hand install 2>"$said"; then fail "a second one beside the package"; fi
take
/root/by-hand install
runs "by hand"
was=$(who)
put
runs "the package over it"
same "the package over it"
systemctl is-enabled --quiet "$service" || fail "the package over it does not start with the computer"
[ "$(readlink "/proc/$(process)/exe")" = /usr/bin/iogrid-vpn ] || fail "the one from before runs"
if [ -e /usr/local/bin/iogrid-vpn ] || [ -e "/etc/systemd/system/$service" ]; then fail "the one from before is still there"; fi
take
rm "$said" /root/by-hand
echo "the package of the VPN is right"
