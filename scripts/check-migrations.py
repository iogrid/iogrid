#!/usr/bin/env python3
"""A new migration only adds.

A service is replaced while it answers: the new version changes the tables, and the one before still reads and writes them.
A step back runs the old version on the new tables as well. So nothing may go away or get another meaning under it.

    scripts/check-migrations.py [<base>]               what this branch adds to the migrations of <base>, or of origin/main
    scripts/check-migrations.py --as-if-new <file>...  each file as if it were the new one, on what those before it made

What is not only adding needs a line in the file that says why the version before can live with it:

    -- not-only-adding: <reason>

It reads the statements, also those in a DO block, not what a function does that they call, and no tables that a service makes
in Go (build-gateway). scripts/old-code-on-new-tables.sh runs the tests of main on the new tables. The rule for people:
docs/RUNBOOKS.md, section 5, "A new migration".
"""

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FOLDER = "coordinator/services"

PART = re.compile(
    r"(?P<space>--[^\n]*|/\*.*?\*/|\s+)"
    r"|[eE]'(?P<escaped>(?:[^'\\]|\\.|'')*)'|'(?P<quoted>(?:[^']|'')*)'|\$(?P<tag>\w*)\$(?P<body>.*?)\$(?P=tag)\$"
    r'|"(?P<name>[^"]+)"|(?P<rest>.)',
    re.S,
)
NAME = r"(?:[\w%]+\.)*(?P<name>[\w%]+)"
KIND = (
    r"(?P<kind>table|type|domain|(?:materialized )?view|index|trigger|function|procedure|sequence|schema|extension|policy|rule"
    r"|aggregate|role|owned)"
)
EXISTS = r"(?:if (?:not )?exists )?"
CREATE = re.compile(rf"create (?:or replace )?(?:(?:unique|constraint|unlogged|temp|temporary) )*{KIND} (?:concurrently )?{EXISTS}{NAME}")
INDEX = re.compile(rf"create (?:unique )?index (?P<how>.*?)\bon (?:only )?{NAME}")
ALTER = re.compile(rf"alter {KIND} {EXISTS}(?:only )?{NAME}(?P<what>.*)")
DROP = re.compile(rf"drop {KIND} (?:concurrently )?{EXISTS}(?P<names>.*)")
ROWS = re.compile(rf"\b(?:update|delete from|truncate(?: table)?|merge into) (?:only )?(?!set\b){NAME}(?P<after>.*)")


def statements(sql, program=False):
    """The statements in it, in small letters and without comments. A text in quotes is left out, but a DO block runs its text."""
    line, texts = "", []
    for part in PART.finditer(sql):
        if part["space"]:
            line += " "
        elif part["name"] or part["rest"]:
            line += (part["name"] or part["rest"]).lower()
        else:
            line += f"'{len(texts)}'"
            texts.append(part["body"] or (part["escaped"] or part["quoted"] or "").replace("''", "'"))
    for one in re.split(r";|\b(?:begin|then|else|loop)\b" if program else ";", line):
        one = " ".join(one.split())
        if not one:
            continue
        inside = [texts[int(n)] for n in re.findall(r"'(\d+)'", one)]
        if re.match(r"do\b", one):
            for text in inside:
                yield from statements(text, program=True)
            continue
        yield re.sub(r"'\d+'", "''", one)
        if program and re.search(r"\bexecute\b", one):
            for text in inside:
                yield from statements(text)


def actions(text):
    """ADD ..., DROP ...: the parts of an ALTER TABLE."""
    deep, one = 0, ""
    for sign in text:
        deep += (sign == "(") - (sign == ")")
        if sign == "," and not deep:
            yield one.strip()
            one = ""
        else:
            one += sign
    yield one.strip()


def up(text):
    return re.split(r"(?m)^--\s*\+goose\s+Down\b", text)[0]


def created(text):
    return {(m["kind"], m["name"]) for one in statements(up(text)) if (m := CREATE.match(one))}


def wrong_with_a_table(action):
    if re.match(r"rename\b|set schema\b", action):
        return "renames"
    if re.match(r"drop\b|alter .* drop\b", action):
        return "takes away"
    if re.match(r"alter (?:column )?[\w%]+ (?:set data )?type\b", action):
        return "changes a type"
    if re.match(r"alter .* set not null\b", action):
        return "SET NOT NULL, and the version before may leave it empty"
    if re.match(r"add (?:constraint|check|unique|primary|foreign|exclude)\b", action):
        return None if re.search(r"\bnot valid\b", action) else "a constraint on rows that are there, without NOT VALID"
    if re.match(r"add\b", action):
        if re.search(r"\bunique\b|\bprimary key\b", action):
            return "a constraint on rows that are there"
        if re.search(r"\bnot null\b", action) and not re.search(r"\bdefault\b|\bgenerated\b|\b(?:small|big)?serial\b", action):
            return "NOT NULL without a default, and the version before does not write it"
    return None


def faults(text, new):
    """What in it is not only adding, as (why, statement). `new` is what this change makes itself: nobody uses that yet."""
    todo = list(statements(up(text)))
    for at, one in enumerate(todo):
        why = None
        if m := DROP.match(one):
            names = re.sub(r"\([^)]*\)|\b(?:cascade|restrict)\b", "", m["names"])
            trigger = re.match(rf"{NAME} on (?:[\w%]+\.)*(?P<table>[\w%]+)", names) if m["kind"] == "trigger" else None
            if trigger:
                # Before PostgreSQL 14 this was the way to replace a trigger.
                again = re.compile(rf"create .*\btrigger {trigger['name']} .*\bon (?:\w+\.)*{trigger['table']}\b")
                gone = ("table", trigger["table"]) not in new and not any(map(again.match, todo[at:]))
            else:
                gone = any((m["kind"], name.strip().rpartition(".")[2]) not in new for name in names.split(","))
            why = "takes away" if gone else None
        elif m := ALTER.match(one):
            if (m["kind"], m["name"]) in new:
                pass
            elif m["kind"] == "table":
                why = next(filter(None, map(wrong_with_a_table, actions(m["what"]))), None)
            elif not re.match(r" add value\b", m["what"]) and (found := re.search(r"\b(rename|set schema|drop|type|add constraint)\b", m["what"])):
                why = {"rename": "renames", "set schema": "renames", "drop": "takes away"}.get(found[1], "changes a type")
        elif m := INDEX.match(one):
            if "concurrently" not in m["how"].split() and ("table", m["name"]) not in new:
                why = "an index without CONCURRENTLY: nobody can write to the table until it is made"
        elif re.match(r"(?:create|comment|grant|revoke|lock)\b", one):
            pass
        elif re.search(r"\bdo update\b", one) and (m := re.search(rf"\binsert into {NAME}", one)):
            why = None if ("table", m["name"]) in new else "changes rows that are there"
        else:
            for m in ROWS.finditer(one):
                if ("table", m["name"]) not in new and (not m[0].startswith("update") or re.match(r"(?: as)?(?: [\w%]+)? set\b", m["after"])):
                    why = "changes rows that are there"
        if why:
            yield why, one


def reason(text):
    said = re.search(r"(?m)^\s*--\s*not-only-adding:[ \t]*(\S.*)$", text)
    return said and said[1].strip()


def is_migration(path, text):
    return bool(re.match(r"\d+_", Path(path).name)) and bool(re.search(r"(?m)^--\s*\+goose\s+Up\b", text))


def judge(name, found, text):
    """Says what was found, and whether it is wrong."""
    if not found:
        print(f"{name}: only adds")
        return False
    if why := reason(text):
        print(f"{name}: not only adding, and the file says why: {why}")
        return False
    for what, one in found:
        print(f"::error file={name}::{name}: {what}: {one[:160]}")
    return True


def git(*command):
    return subprocess.run(["git", *command], cwd=ROOT, check=True, stdout=subprocess.PIPE, text=True).stdout


def against(base):
    base = git("merge-base", base, "HEAD").strip()
    before = {}
    for path in git("ls-tree", "-r", "--name-only", "-z", base, FOLDER).split("\0"):
        if path.endswith(".sql") and is_migration(path, text := git("show", f"{base}:{path}")):
            before[path] = text
    now = {p.relative_to(ROOT).as_posix(): p.read_text() for p in sorted((ROOT / FOLDER).rglob("*.sql"))}
    now = {path: text for path, text in now.items() if is_migration(path, text)}
    if len(now) < len(before) or not now:
        sys.exit(f"{len(before)} migrations at {base[:9]}, {len(now)} here: one is gone, or this check looks at the wrong place")
    bad = changed = 0
    for path, text in now.items():
        if text == before.get(path):
            continue
        changed += 1
        beside = Path(path).parent
        old = set().union(*(created(t) for p, t in before.items() if Path(p).parent == beside))
        new = set().union(*(created(t) for p, t in now.items() if Path(p).parent == beside)) - old
        # A migration that is on main already may have run: of a change to it counts what was not there.
        known = {one for _, one in faults(before.get(path, ""), set())}
        bad += judge(path, [(why, one) for why, one in faults(text, new) if one not in known], text)
    print(f"{changed} new or changed since {base[:9]}, {len(now)} in all.")
    return bad


def as_if_new(files):
    bad = 0
    for path in map(Path, files):
        text = path.read_text()
        number = int(path.name.partition("_")[0])
        older = [p for p in path.parent.glob("*.sql") if is_migration(p, p.read_text()) and int(p.name.partition("_")[0]) < number]
        old = set().union(*(created(p.read_text()) for p in older))
        bad += judge(path.as_posix(), list(faults(text, created(text) - old)), text)
    return bad


if __name__ == "__main__":
    if sys.argv[1:2] == ["--as-if-new"]:
        failed = as_if_new(sys.argv[2:])
    else:
        failed = against(sys.argv[1] if sys.argv[1:] else "origin/main")
    if failed:
        print(
            "A new migration only adds: the version before still runs on these tables. Take it apart into two releases"
            " (docs/RUNBOOKS.md, section 5), or say in the file why it can live with it: -- not-only-adding: <reason>"
        )
        sys.exit(1)
