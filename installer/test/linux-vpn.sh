#!/usr/bin/env bash
# The package of the VPN on a system with systemd that is thrown away afterwards: install, update, take away, purge, and
# over what "iogrid-vpn install" has put there by hand. The VPN stays off all the time: vpn/test/on-linux.sh tries that.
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
        ;;
    *)
        put() { rpm --upgrade --force "$package" >"$said" 2>&1 || fail "the package cannot be installed"; }
        take() { rpm --erase iogrid-vpn >"$said" 2>&1 || fail "the package cannot be taken away"; }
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
