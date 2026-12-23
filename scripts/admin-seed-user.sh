#!/usr/bin/env bash
# admin-seed-user.sh — idempotent seed of one operator in the admin/ user table.
#
#   ADMIN_SEED_USER_ID=<uuid> ADMIN_SEED_USER_EMAIL=<email> scripts/admin-seed-user.sh
#
# With --check it only validates the two values and touches nothing.
#
# Replaces the one-off SQL INSERT behind the operator view (#794). Signing in
# already creates the row with a random id; seed only to fix the id in advance.
# Safe to re-run. Never changes an existing row: if the email or the id is
# already taken by a different pair it exits 1.
#
# Needs the tables from admin-auth-bootstrap.sh.
set -euo pipefail

NS="${NS:-iogrid}"
PG_POD="${PG_POD:-iogrid-pg-1}"

id="$(tr '[:upper:]' '[:lower:]' <<<"${ADMIN_SEED_USER_ID:?set it to the operator UUID}")"
# NextAuth looks users up by lowercase email.
email="$(tr '[:upper:]' '[:lower:]' <<<"${ADMIN_SEED_USER_EMAIL:?set it to the operator email}")"

if [[ ! "$id" =~ ^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$ ]]; then
  echo "::error::ADMIN_SEED_USER_ID is not a UUID (gateway-bff rejects any other id)" >&2
  exit 1
fi
if [[ ! "$email" =~ ^[^@[:space:]]+@[^@[:space:]]+$ ]]; then
  echo "::error::ADMIN_SEED_USER_EMAIL is not an email address" >&2
  exit 1
fi
if [[ "${1:-}" == "--check" ]]; then exit 0; fi

found="$(kubectl -n "$NS" exec -i "$PG_POD" -c postgres -- \
  psql -U postgres -d admin -qtA -v ON_ERROR_STOP=1 -v id="$id" -v email="$email" <<'SQL'
INSERT INTO "user" (id, email) VALUES (:'id', :'email') ON CONFLICT DO NOTHING;
SELECT count(*) FROM "user" WHERE id = :'id' AND email = :'email';
SQL
)"
if [[ "$found" != "1" ]]; then
  echo "::error::not seeded: this email already has another id, or this id another email" >&2
  exit 1
fi
echo "  ✓ admin user $id present"
