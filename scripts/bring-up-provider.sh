#!/usr/bin/env bash
# bring-up-provider.sh — stand up a real iogrid VPN/proxy provider on a Linux host.
#
# This is the ONE remaining action that turns the proven, deployed engineering
# (all 6 connection-path fixes: STUN fallback, no-egress gate, WG-key-at-register,
# FORWARD-ACCEPT, mobile-bind, multi-customer routing) into a prod-serving product
# — closing #694. Everything else is done, CI-green, and demonstrated end-to-end.
#
# The daemon self-configures the data plane (opens /dev/net/tun, assigns the inner
# CIDR, enables ip_forward, installs the MASQUERADE + FORWARD-ACCEPT iptables rules),
# so this script only handles prerequisites + pairing/launch + a readiness check.
#
# Prereqs: Linux, root (for the `ip`/`iptables` the daemon shells out to — file-caps
# do NOT pass to child processes, so run as root), /dev/net/tun, a public IP, and the
# `iogridd` binary (build: `cd daemon && cargo build --release --bin iogridd`).
#
# Usage (first time; how to get a token: docs/runbooks/vpn/operator-paired-daemon.md):
#   sudo PAIR_TOKEN=<token> ./scripts/bring-up-provider.sh
# Usage (afterwards; the pairing is kept in STATE_DIR):
#   sudo ./scripts/bring-up-provider.sh
# Optional: IOGRIDD=/path/to/iogridd  WAN_IFACE=<iface>  STATE_DIR=/var/lib/iogridd
#           VPN_SVC=https://api.iogrid.org  REGION=us-east-1
#
# An unpaired host cannot be a provider: vpn-svc accepts only the credential
# that comes out of pairing (docs/operator/public-api.md).
set -euo pipefail

IOGRIDD="${IOGRIDD:-$(command -v iogridd || echo ./daemon/target/release/iogridd)}"
STATE_DIR="${STATE_DIR:-/var/lib/iogridd}"
COORDINATOR="${VPN_SVC:-https://api.iogrid.org}"
REGION="${REGION:-us-east-1}"
WAN_IFACE="${WAN_IFACE:-$(ip route get 1.1.1.1 2>/dev/null | grep -oE 'dev [a-z0-9]+' | awk '{print $2}' | head -1)}"

echo "== iogrid provider bring-up =="
[ "$(id -u)" = "0" ] || { echo "ERROR: run as root (the daemon shells out to ip/iptables; file-caps don't pass to children)"; exit 1; }
[ -x "$IOGRIDD" ] || { echo "ERROR: iogridd not found/executable at '$IOGRIDD' — build it: (cd daemon && cargo build --release --bin iogridd)"; exit 1; }
[ -e /dev/net/tun ] || { echo "ERROR: /dev/net/tun missing — load the tun module: modprobe tun"; exit 1; }
[ -n "$WAN_IFACE" ] || { echo "ERROR: could not detect a WAN interface — set WAN_IFACE=<iface>"; exit 1; }
echo "  iogridd:     $IOGRIDD"
echo "  WAN iface:   $WAN_IFACE   (MASQUERADE + FORWARD-ACCEPT install here)"
echo "  coordinator: $COORDINATOR   region: $REGION"
mkdir -p "$STATE_DIR"

if [ -n "${PAIR_TOKEN:-}" ]; then
  echo "== pairing (exchanging the token for a provider id) =="
  "$IOGRIDD" --state-dir "$STATE_DIR" pair "$PAIR_TOKEN" --coordinator-url "$COORDINATOR"
fi
grep -qE '^provider_id = "[0-9a-f-]{36}"' "$STATE_DIR/config.toml" 2>/dev/null && [ -s "$STATE_DIR/key.pem" ] \
  || { echo "ERROR: this host is not paired — run again with PAIR_TOKEN=<token> (see docs/runbooks/vpn/operator-paired-daemon.md)"; exit 1; }
echo "== launching provider (Ctrl-C to stop; rules persist by design for restart continuity) =="
exec env IOGRID_VERBOSE=1 "$IOGRIDD" \
  --vpn-svc "$COORDINATOR" \
  --region "$REGION" \
  --wan-iface "$WAN_IFACE" \
  --state-dir "$STATE_DIR"
# Verify after it is up, as a customer (without a key you only see the count):
#   curl -s -H "X-API-Key: $API_KEY" $COORDINATOR/v1/vpn/regions/$REGION/providers   # your provider, WgPublicKey non-empty
# then a customer session (iogrid vpn run / the mobile app) -> tunnel -> egress as this host's IP.
