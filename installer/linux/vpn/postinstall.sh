#!/bin/sh
# Runs as root after the files are in place, at the first installation and at each update.
set -eu
service=iogrid-vpn.service

# Who is in it may use the VPN on a computer without a screen. Nobody is in it by itself.
getent group iogrid-vpn >/dev/null || groupadd --system iogrid-vpn

# What "iogrid-vpn install" has put there by hand would go before the package. The number of this computer stays.
own=/etc/systemd/system/$service
starts=/etc/systemd/system/multi-user.target.wants/$service
again=
if [ -f "$own" ] && grep -q '^ExecStart=/usr/local/bin/iogrid-vpn ' "$own"; then
    [ ! -L "$starts" ] || again=yes
    rm -f "$own" "$starts" /usr/local/bin/iogrid-vpn
fi

command -v systemctl >/dev/null || exit 0
[ -z "$again" ] || systemctl enable --quiet "$service"
# dpkg says "configure <old version>", rpm says how many versions are there now. Later nobody switches on again what the
# administrator has switched off.
case "$1:${2:-}" in
    configure: | 1:*)
        systemctl enable --quiet "$service"
        echo "[iogrid] The VPN is installed, and off. To switch it on: iogrid-vpn on"
        echo "[iogrid] On a desktop: open \"ioGrid VPN\" from the list of programs. After the next sign-in it is beside the clock."
        echo "[iogrid] Who sees what while it is on: https://iogrid.org/vpn#who-sees-what"
        ;;
esac
[ -d /run/systemd/system ] || exit 0
systemctl daemon-reload
# What is on goes on after that.
if systemctl is-enabled --quiet "$service"; then
    systemctl restart "$service"
else
    systemctl try-restart "$service"
fi || echo "[iogrid] The VPN could not start. Look at: journalctl -u iogrid-vpn"
