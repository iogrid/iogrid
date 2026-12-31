#!/usr/bin/env python3
"""Tests of check-migrations.py: on our own migrations as they are, on made-up statements, and in a small repository."""

import importlib.util
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
SCRIPT = ROOT / "scripts/check-migrations.py"
spec = importlib.util.spec_from_file_location("check_migrations", SCRIPT)
tool = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tool)

PROVIDERS = "coordinator/services/providers-svc/internal/db/migrations"


def why(sql):
    """What is wrong with it in a migration that also makes the table `mine`."""
    text = f"-- +goose Up\nCREATE TABLE mine (id INT);\n{sql}\n-- +goose Down\nDROP TABLE mine; DROP TABLE old;\n"
    return [what for what, _ in tool.faults(text, tool.created(text) - {("table", "old")})]


class Statements(unittest.TestCase):
    def test_what_takes_something_from_the_version_before(self):
        for sql, word in (
            ("DROP TABLE old;", "takes away"),
            ("drop table if exists mine, public.old cascade;", "takes away"),
            ("DROP TYPE kind;", "takes away"),
            ("DROP INDEX CONCURRENTLY IF EXISTS old_idx;", "takes away"),
            ("DROP TRIGGER guard ON old;", "takes away"),
            ("DROP FUNCTION f(INT, TEXT);", "takes away"),
            ("ALTER TABLE old DROP COLUMN a;", "takes away"),
            ("ALTER TABLE old DROP a;", "takes away"),
            ("ALTER TABLE old ADD COLUMN b INT, DROP CONSTRAINT IF EXISTS k;", "takes away"),
            ("ALTER TABLE old ALTER COLUMN a DROP DEFAULT;", "takes away"),
            ("ALTER TABLE old RENAME COLUMN a TO b;", "renames"),
            ("ALTER TABLE IF EXISTS ONLY old RENAME TO older;", "renames"),
            ("ALTER TABLE old SET SCHEMA away;", "renames"),
            ("ALTER TYPE kind RENAME VALUE 'a' TO 'b';", "renames"),
            ("ALTER TABLE old ALTER COLUMN a TYPE BIGINT;", "changes a type"),
            ("ALTER TABLE old ALTER a SET DATA TYPE BIGINT;", "changes a type"),
            ("ALTER TABLE old ALTER COLUMN a SET NOT NULL;", "SET NOT NULL"),
            ("ALTER TABLE old ADD COLUMN b INT NOT NULL;", "NOT NULL without a default"),
            ("ALTER TABLE old ADD COLUMN IF NOT EXISTS b NUMERIC(8, 2) DEFAULT 0, ADD c TEXT NOT NULL;", "NOT NULL without a default"),
            ("ALTER TABLE old ADD COLUMN b INT UNIQUE;", "a constraint"),
            ("ALTER TABLE old ADD CONSTRAINT k CHECK (a IN ('x', 'y'));", "without NOT VALID"),
            ("ALTER TABLE old ADD PRIMARY KEY (a, b);", "without NOT VALID"),
            ("ALTER TABLE \"old\" ADD FOREIGN KEY (a) REFERENCES mine (id);", "without NOT VALID"),
            ("CREATE INDEX old_idx ON old (a);", "without CONCURRENTLY"),
            ("CREATE UNIQUE INDEX IF NOT EXISTS i ON public.old (a) WHERE a > 0;", "without CONCURRENTLY"),
            ("UPDATE old SET a = 1;", "changes rows"),
            ("UPDATE old o SET a = m.id FROM mine m;", "changes rows"),
            ("UPDATE ONLY old AS o SET a = 1;", "changes rows"),
            ("DELETE FROM old;", "changes rows"),
            ("TRUNCATE old;", "changes rows"),
            ("WITH gone AS (DELETE FROM old RETURNING *) INSERT INTO mine SELECT id FROM gone;", "changes rows"),
            ("INSERT INTO old (a) VALUES (1) ON CONFLICT (a) DO UPDATE SET a = 2;", "changes rows"),
            ("/* well; */ DO $$ BEGIN IF TRUE THEN UPDATE old SET a = 'x;y'; END IF; END $$;", "changes rows"),
            ("DO $do$ BEGIN FOR k IN SELECT 1 LOOP EXECUTE format('ALTER TABLE old DROP CONSTRAINT %I', k); END LOOP; END $do$;", "takes away"),
        ):
            with self.subTest(sql):
                self.assertEqual([word], re.findall(re.escape(word), " / ".join(why(sql))))

    def test_what_only_adds(self):
        for sql in (
            "CREATE TABLE IF NOT EXISTS more (a INT NOT NULL REFERENCES old (a) ON DELETE CASCADE); CREATE INDEX ON more (a);",
            "ALTER TABLE old ADD COLUMN b INT, ADD COLUMN IF NOT EXISTS c TEXT NOT NULL DEFAULT '' CHECK (c <> 'x');",
            "ALTER TABLE old ADD COLUMN n BIGINT GENERATED ALWAYS AS IDENTITY NOT NULL;",
            "ALTER TABLE old ADD CONSTRAINT k CHECK (a > 0) NOT VALID; ALTER TABLE old VALIDATE CONSTRAINT k;",
            "ALTER TABLE old ALTER COLUMN a SET DEFAULT 1;",
            "ALTER TYPE kind ADD VALUE IF NOT EXISTS 'dropped';",
            "CREATE INDEX CONCURRENTLY IF NOT EXISTS i ON old (a);",
            "DROP INDEX CONCURRENTLY IF EXISTS i; CREATE INDEX CONCURRENTLY i ON old (a);",
            "CREATE INDEX i ON mine (id); DROP INDEX i; UPDATE mine SET id = 1; ALTER TABLE mine DROP COLUMN id; DROP TABLE mine;",
            "INSERT INTO old (a) VALUES ('UPDATE old SET a = 1; DROP TABLE old') ON CONFLICT DO NOTHING;",
            "SELECT 1 FROM old FOR UPDATE;",
            "-- DROP TABLE old;\n/* DROP TABLE old; */",
            "DROP TRIGGER IF EXISTS g ON old; CREATE TRIGGER g BEFORE UPDATE OR DELETE ON old FOR EACH ROW EXECUTE FUNCTION f();",
            "CREATE OR REPLACE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN UPDATE old SET a = 1; RETURN NULL; END $$;",
        ):
            with self.subTest(sql):
                self.assertEqual([], why(sql))

    def test_a_trigger_that_comes_back_on_another_table_is_gone(self):
        self.assertEqual(["takes away"], why("DROP TRIGGER g ON old; CREATE TRIGGER g BEFORE UPDATE ON mine EXECUTE FUNCTION f();"))


class OurOwn(unittest.TestCase):
    def judged(self, *files):
        done = subprocess.run([sys.executable, SCRIPT, "--as-if-new", *files], cwd=ROOT, capture_output=True, text=True)
        return done.returncode, done.stdout

    def test_the_one_that_took_the_pairing_tokens_away(self):
        code, said = self.judged(f"{PROVIDERS}/0005_hash_pairing_tokens.sql")
        self.assertEqual(1, code, said)
        self.assertIn("changes rows that are there: update pairing_tokens set token", said)

    def test_what_came_after_it_there(self):
        after = [p for p in sorted((ROOT / PROVIDERS).glob("*.sql")) if "0006" <= p.name[:4] <= "0015"]
        self.assertEqual(10, len(after))
        code, said = self.judged(*after)
        self.assertEqual(0, code, said)


class Branch(unittest.TestCase):
    """The script in a repository of its own: what a pull request brings is held against main."""

    def setUp(self):
        self.root = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)
        (self.root / "scripts").mkdir()
        shutil.copy(SCRIPT, self.root / "scripts")
        self.git("init", "-q", "-b", "main")
        self.write("0001_init.sql", "CREATE TABLE old (a INT);")
        self.write("0002_was_bad.sql", "UPDATE old SET a = 1;")
        self.commit()
        self.git("checkout", "-q", "-b", "work")

    def git(self, *command):
        subprocess.run(["git", *command], cwd=self.root, check=True, capture_output=True)

    def write(self, name, up):
        path = self.root / PROVIDERS / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(f"-- +goose Up\n{up}\n\n-- +goose Down\nDROP TABLE old;\n")

    def commit(self):
        self.git("add", ".")
        self.git("-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false", "commit", "-qm", "x")

    def run_it(self, code, *words):
        done = subprocess.run([sys.executable, "scripts/check-migrations.py", "main"], cwd=self.root, capture_output=True, text=True)
        self.assertEqual(code, done.returncode, done.stdout + done.stderr)
        for word in words:
            self.assertIn(word, done.stdout + done.stderr)

    def test_nothing_new(self):
        self.run_it(0, "0 new or changed")

    def test_only_what_is_new_counts(self):
        self.write("0003_more.sql", "ALTER TABLE old ADD COLUMN b INT;")
        self.commit()
        self.run_it(0, "0003_more.sql: only adds", "1 new or changed")

    def test_red(self):
        self.write("0003_less.sql", "ALTER TABLE old DROP COLUMN a;")
        self.run_it(1, "0003_less.sql: takes away: alter table old drop column a")

    def test_two_that_belong_together(self):
        self.write("0003_new.sql", "CREATE TABLE fresh (a INT);")
        self.write("0004_index.sql", "CREATE INDEX i ON fresh (a);")
        self.run_it(0, "2 new or changed")

    def test_the_reason_in_the_file(self):
        self.write("0003_less.sql", "-- not-only-adding: nothing has read it since the last release\nALTER TABLE old DROP COLUMN a;")
        self.run_it(0, "the file says why: nothing has read it since the last release")
        self.write("0003_less.sql", "-- not-only-adding:\nALTER TABLE old DROP COLUMN a;")
        self.run_it(1, "takes away")

    def test_a_change_to_one_that_is_on_main(self):
        self.write("0002_was_bad.sql", "UPDATE old SET a = 1; -- a word more\n")
        self.run_it(0, "0002_was_bad.sql: only adds")
        self.write("0002_was_bad.sql", "UPDATE old SET a = 1;\nDROP TABLE old;")
        self.run_it(1, "0002_was_bad.sql: takes away: drop table old")

    def test_one_that_is_gone(self):
        (self.root / PROVIDERS / "0002_was_bad.sql").unlink()
        self.run_it(1, "one is gone")

    def test_main_went_on_meanwhile(self):
        self.write("0003_more.sql", "ALTER TABLE old ADD COLUMN b INT;")
        self.commit()
        self.git("checkout", "-q", "main")
        self.write("0004_other.sql", "CREATE TABLE other (a INT);")
        self.commit()
        self.git("checkout", "-q", "work")
        self.run_it(0, "1 new or changed")


if __name__ == "__main__":
    unittest.main()
