#!/usr/bin/env bash
# old-code-on-new-tables.sh — run the integration tests of main, with the programs
# of main, on the tables that the migrations of this branch make.
#
# That is what a roll-out does: the new version changes the tables while the one
# before still answers from them, and a step back runs the old one on them.
#
# Usage: scripts/old-code-on-new-tables.sh [<base>]      (default: origin/main)
#   needs what go-integration.sh needs, and the history up to <base>.
#
# Only the services that have a new migration are tested; without one there is
# nothing to do. The packages internal/db are left out: their tests are about the
# list of migrations itself, and that is another one here on purpose. For the same reason the tests that
# want to know every table and column (shared/erasetest) hear which ones are new.

set -euo pipefail
cd "$(dirname "$0")/.."

BASE="$(git merge-base "${1:-origin/main}" HEAD)"
mapfile -t NEW < <(git diff --name-only --diff-filter=d "$BASE" HEAD -- 'coordinator/services/*.sql' \
  | { grep -E '/[0-9]+_[^/]*\.sql$' || true; })
if [ "${#NEW[@]}" -eq 0 ]; then
  echo "no new migration since ${BASE:0:9}"
  exit 0
fi

OLD="$(mktemp -d)"
trap 'rm -rf "$OLD"' EXIT
git archive "$BASE" | tar -x -C "$OLD"
SERVICES=()
TABLES=
COLUMNS=
for file in "${NEW[@]}"; do
  service="$(cut -d/ -f3 <<<"$file")"
  if [ ! -d "$OLD/$(dirname "$file")" ]; then
    echo "$file: the version before has no migrations there, so nothing of it is on these tables"
    continue
  fi
  echo "the programs of ${BASE:0:9} run on $file"
  git show "HEAD:$file" >"$OLD/$file"
  TABLES+=" $(sed -nE 's/^[[:space:]]*create table (if not exists )?([a-z0-9_]+).*/\2/Ip' "$OLD/$file" | paste -sd ' ')"
  COLUMNS+=" $(sed -nE 's/^.*add column (if not exists )?([a-z0-9_]+).*/\2/Ip' "$OLD/$file" | paste -sd ' ')"
  SERVICES+=("$service")
done
if [ "${#SERVICES[@]}" -eq 0 ]; then
  exit 0
fi

# Those checks as they are here, with the list of what a person gets that they look at.
for known in coordinator/shared/erasetest/{erasetest,shows,words}.go coordinator/shared/kept/kept.go; do
  if [ -f "$OLD/$known" ]; then
    git show "HEAD:$known" >"$OLD/$known"
  fi
done

one_of="$(printf '%s\n' "${SERVICES[@]}" | sort -u | paste -sd '|')"
ONLY="^services/($one_of)/(?!internal/db\$)" \
  IOGRID_NEW_TABLES="$TABLES" IOGRID_NEW_COLUMNS="$COLUMNS" COORDINATOR_DIR="$OLD/coordinator" NOT_GATED="$OLD/scripts/go-integration-not-gated.txt" \
  bash scripts/go-integration.sh
