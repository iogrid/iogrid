#!/usr/bin/env bash
# test-old-code-on-new-tables.sh — proves in a small repository that the tests of
# main run on the migrations of the branch, and only where there are new ones.
# Needs git, go and jq; psql is a stand-in and there is no database.
#
# Run: bash scripts/test-old-code-on-new-tables.sh

set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAILED=0

mkdir "$TMP/bin" "$TMP/repo"
printf '#!/bin/sh\nexit 0\n' >"$TMP/bin/psql"
chmod +x "$TMP/bin/psql"
export PATH="$TMP/bin:$PATH"
cd "$TMP/repo"
git init -q -b main
mkdir scripts
cp "$HERE/go-integration.sh" "$HERE/old-code-on-new-tables.sh" scripts/
touch scripts/go-integration-not-gated.txt

# package <folder> <test body> — a module whose test sees the migrations of its service as SQL.
package() {
  mkdir -p "coordinator/services/$1"
  printf 'module example.test/m\n\ngo 1.23\n' >"coordinator/services/$1/go.mod"
  printf '//go:build integration\n\npackage m\n\nimport (\n\t"os"\n\t"path/filepath"\n\t"strings"\n\t"testing"\n)\n\nfunc TestIt(t *testing.T) {\n\tfiles, _ := filepath.Glob("../db/migrations/*.sql")\n\tsql := ""\n\tfor _, f := range files {\n\t\tb, _ := os.ReadFile(f)\n\t\tsql += string(b)\n\t}\n\t_ = strings.Contains\n\t%s\n}\n' \
    "$2" >"coordinator/services/$1/it_test.go"
}
commit() {
  git add .
  git -c user.name=t -c user.email=t@example.org -c commit.gpgsign=false commit -qm x
}
# check <what> <expected exit> <text expected in the output> [<text that must not be there>]
check() {
  local rc=0 out
  out="$(bash scripts/old-code-on-new-tables.sh "${BASE:-main}" 2>&1)" || rc=$?
  if [ "$rc" -eq "$2" ] && grep -qF -- "$3" <<<"$out" && ! { [ -n "${4:-}" ] && grep -qF -- "$4" <<<"$out"; }; then
    echo "ok    $1"
  else
    echo "FAIL  $1: exit $rc (want $2), output must contain '$3'${4:+ and not '$4'}"
    sed 's/^/        /' <<<"$out"
    FAILED=1
  fi
}

package a-svc/internal/store 'if strings.Contains(sql, "DROP COLUMN name") { t.Fatal("no column name") }'
package a-svc/internal/db 'if len(files) != 1 { t.Fatal("another list of migrations") }'
package b-svc/internal/store 't.Fatal("has no new migration, must not be run")'
mkdir -p coordinator/services/{a,b}-svc/internal/db/migrations
echo 'CREATE TABLE x (name TEXT);' >coordinator/services/a-svc/internal/db/migrations/0001_init.sql
echo 'CREATE TABLE y (name TEXT);' >coordinator/services/b-svc/internal/db/migrations/0001_init.sql
commit
git checkout -q -b work
echo '# more' >README.md
commit
check nothing-new 0 'no new migration'

echo 'ALTER TABLE x ADD COLUMN more TEXT;' >coordinator/services/a-svc/internal/db/migrations/0002_more.sql
commit
check only-adds 0 'ok      services/a-svc/internal/store: 1 tests passed' b-svc

# The branch has taken the column out of its own programs and tests: those are green, the ones on main are not.
package a-svc/internal/store ''
echo 'ALTER TABLE x DROP COLUMN name;' >coordinator/services/a-svc/internal/db/migrations/0003_less.sql
commit
check takes-away 1 'no column name'

# A test that wants to know every table hears which ones are new.
git checkout -q -b new-tables main
package a-svc/internal/store 'if got := strings.Fields(os.Getenv("IOGRID_NEW_TABLES")); strings.Join(got, ",") != "v,w" { t.Fatal("new tables", got) }; if got := strings.Fields(os.Getenv("IOGRID_NEW_COLUMNS")); strings.Join(got, ",") != "c,d" { t.Fatal("new columns", got) }'
commit
git branch -q -f with-names
printf 'CREATE TABLE IF NOT EXISTS v (a TEXT);\n  create table w (b TEXT);\n-- CREATE TABLE no\nALTER TABLE x ADD COLUMN IF NOT EXISTS c TEXT;\nalter table x\n  add column d TEXT,\n  DROP COLUMN no;\n' >coordinator/services/a-svc/internal/db/migrations/0002_two.sql
commit
BASE=with-names check new-tables 0 'ok      services/a-svc/internal/store: 1 tests passed'

git checkout -q -b new-service main
mkdir -p coordinator/services/c-svc/internal/db/migrations
echo 'CREATE TABLE z (name TEXT);' >coordinator/services/c-svc/internal/db/migrations/0001_init.sql
commit
check a-new-service 0 'the version before has no migrations there'

exit "$FAILED"
