#!/usr/bin/env bash
# test-check-no-personal-details.sh — proves check-no-personal-details.py catches
# each kind, lets the allowed ones pass and counts its exceptions.
# No network. The bad examples are put together here, so that this file is clean.
#
# Run: scripts/test-check-no-personal-details.sh   (exit 0 = all pass)
set -euo pipefail

GUARD="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-no-personal-details.py"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0

at=@ h=/home u=/Users
mail="someone${at}provider.zz"
home4="81.2.""69.142"
home6="2a02:2908:""4400:cbc::7"

repo() { # <file> <text> [<exceptions>] — a repository with that file, prints its folder
  local d
  d="$(mktemp -d "$WORK/XXXX")"
  git init -q "$d"
  mkdir -p "$d/$(dirname "$1")" "$d/scripts"
  printf '%s\n' "$2" >"$d/$1"
  [[ $# -lt 3 ]] || printf '%s\n' "$3" >"$d/scripts/personal-details-exceptions.txt"
  git -C "$d" add .
  echo "$d"
}

expect() { # <pass|fail> <name> <text the output must contain> <repository>
  local out rc=pass
  out="$("$GUARD" "$4" 2>&1)" || rc=fail
  if [[ "$rc" == "$1" && "$out" == *"$3"* && "$out" != *"$mail"* && "$out" != *"$home4"* ]]; then
    echo "PASS  $2"
  else
    echo "FAIL  $2 (expected $1 with '$3' and no value, got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

bad() { expect fail "$1" "a.txt: $2 in line 1" "$(repo a.txt "$3")"; }
good() { expect pass "$1" "No personal details" "$(repo a.txt "$2")"; }

bad "private mail address" mail "write to $mail."
bad "mail address behind a published domain's name" mail "x${at}iogrid.org.provider.zz"
bad "mail address at a domain that only ends like an example" mail "x${at}notexample.com"
bad "home folder" home "cd $h/someone/repos"
bad "home folder on a Mac" home "$u/someone/Library"
bad "home folder on Windows" home "C:${u//\//\\}\\someone\\AppData"
bad "home folder on Windows, in JSON" home "C:${u//\//\\\\}\\\\someone\\\\AppData"
bad "IPv4 address" address "seen from $home4:51820"
bad "IPv4 address as a default of a shell variable" address "\${HOST:-$home4}"
bad "IPv4 address with a mask" address "$home4/32"
bad "IPv6 address" address "[$home6]:51820"
bad "the network of a home" address "${home6%:cbc::7}:cb00::/56"
bad "the network of a home, without a mask" address "${home6%:cbc::7}:cb00::"
expect fail "every line is named" "a.txt: address in line 1, 3" "$(repo a.txt "$home4"$'\n\n'"$home4")"

good "published and example mail addresses" "a${at}iogrid.org b${at}mail.example.org c${at}work.example git${at}github.com:x https://user:token${at}host.zz/x foo/bar${at}2.git"
good "names with an @ that are no mail address" "AppIcon-20x20${at}2x.png wg-quick${at}wg0.service this${at}MainActivity.finish()"
good "folders of build machines and variables" "$h/runner/work $h/ubuntu/x $h/vscode/x $h/app/x $u/admin/x $u/_program/x \$HOME/x /srv$h/x \${root}$h/x"
good "documentation, private and shared addresses" "192.0.2.7 198.51.100.7 203.0.113.7 2001:db8::7 3fff:123::7 10.1.2.3 192.168.1.2 100.64.3.4 fd00::7"
good "resolvers and example.com" "1.1.1.1 8.8.8.8 9.9.9.9 2606:4700:4700::1111 93.184.216.34"
good "ranges" "0.0.0.0/1 128.0.0.0/1 64.0.0.0/2 2000::/3 2a02:2908::/32"
good "versions, times and sections" "Chrome/120.0.0.0 1.2.3.4.5 v1.22.33.44 12:30:45 §15.1.2.1 5.1.2.1"
expect pass "text of others" "No personal details in 1 files" "$(d="$(repo a.txt x)"; mkdir "$d/vendor"; echo "$mail" | tee "$d/pnpm-lock.yaml" >"$d/vendor/b.txt"; git -C "$d" add .; echo "$d")"
expect pass "a binary file" "No personal details in 1 files" "$(d="$(repo a.txt x)"; printf '\0%s' "$mail" >"$d/b.bin"; git -C "$d" add b.bin; echo "$d")"

expect fail "a file name that is not UTF-8" "e9.txt: mail in line 1" "$(repo $'caf\xe9.txt' "$mail")"

expect pass "an exception" "1 exceptions" "$(repo a.txt "$mail" 'a.txt mail 1 | why')"
expect fail "more places than the exception allows" "allows 1" "$(repo a.txt "$mail $mail" 'a.txt mail 1 | why')"
expect fail "an exception for another kind" "a.txt: address" "$(repo a.txt "$home4" 'a.txt mail 1 | why')"
expect pass "an exception that is not needed any more" "has 0 places now, not 1" "$(repo a.txt x 'a.txt mail 1 | why')"
expect fail "an exception without a reason" "want '<file>" "$(repo a.txt x 'a.txt mail 1')"
expect fail "a repository without files" "no tracked files" "$(d="$(mktemp -d "$WORK/XXXX")"; git init -q "$d"; echo "$d")"

exit "$fail"
