#!/usr/bin/env bash
# test-admin-auth-bootstrap.sh — proves a bad operator seed cannot leave admin/
# with a rotated database password and an old Secret: bad input stops the
# bootstrap before it changes anything, and a conflict in the database is only
# met after the Secret and the pods have the new password.
#
# Uses stand-ins for kubectl, curl and sleep: no cluster, no network.
#
# Run: scripts/test-admin-auth-bootstrap.sh   (exit 0 = all pass)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
cat >"$WORK/kubectl" <<'K'
#!/usr/bin/env bash
case "$*" in
  *"ALTER USER"* | *"CREATE USER"*) echo rotate-password >>"$CALLS" ;;
  *"create secret generic admin-db-secrets"*) echo write-secret >>"$CALLS" ;;
  *"rollout status"*) echo pods-ready >>"$CALLS" ;;
  *"-v id="*) echo seed >>"$CALLS"; cat >/dev/null; echo "$SEED_ROWS" ;;
  *) echo other >>"$CALLS"; [[ "$*" != *" -f -"* && "$*" != *"exec -i"* ]] || cat >/dev/null ;;
esac
K
printf '#!/usr/bin/env bash\nprintf 200\n' >"$WORK/curl"
printf '#!/usr/bin/env bash\n' >"$WORK/sleep"
chmod +x "$WORK/kubectl" "$WORK/curl" "$WORK/sleep"
export CALLS="$WORK/calls"
fail=0

check() { # <want exit code> <want calls> <name> <seed id> <seed email> <rows the seed finds>
  local rc=0 calls
  : >"$CALLS"
  ADMIN_SEED_USER_ID="$4" ADMIN_SEED_USER_EMAIL="$5" SEED_ROWS="$6" PATH="$WORK:$PATH" \
    "$HERE/admin-auth-bootstrap.sh" >"$WORK/out" 2>&1 || rc=$?
  calls="$(sort -u "$CALLS" | grep -qx other && [[ "$2" == none ]] && echo unexpected || true)"
  calls+="$(grep -vx other "$CALLS" | paste -sd' ' || true)"
  if [[ "$rc" == "$1" && "${calls:-none}" == "$2" ]]; then
    echo "PASS  $3"
  else
    echo "FAIL  $3 (exit $rc, want $1; calls '${calls:-none}', want '$2')"
    sed 's/^/        /' "$WORK/out"
    fail=1
  fi
}

id=11111111-2222-3333-4444-555555555555
all="rotate-password write-secret pods-ready"
check 0 "$all" "no seed" "" "" ""
check 0 "$all seed" "seed" "$id" op@example.com 1
check 1 "$all seed" "email already has another id" "$id" op@example.com 0
check 1 none "id is not a UUID" not-a-uuid op@example.com 1
check 1 none "email is not an address" "$id" not-an-email 1
check 1 none "id without email" "$id" "" 1
check 1 none "email without id" "" op@example.com 1

exit "$fail"
