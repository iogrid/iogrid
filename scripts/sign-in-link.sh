#!/usr/bin/env bash
# sign-in-link.sh — makes a ready sign-in link for an invited address, without a mail,
# and writes it into a new file that only you can read. Until it is used the link is a
# login: this script does not show it.
#
# Usage: scripts/sign-in-link.sh <address> <hours, at most 168> <page> <new file>
#   <page> is a path of the website, such as /customer
#   needs kubectl with the right to exec into web. See docs/RUNBOOKS.md, "Closed website".
set -euo pipefail

if [ $# -ne 4 ]; then
  echo "usage: $0 <address> <hours, at most 168> <page, such as /customer> <new file>" >&2
  exit 2
fi
file=$4
if [ -e "$file" ]; then
  echo "$file is there already: name a new file" >&2
  exit 1
fi

umask 077
set -o noclobber # nobody else can have made it in between
: > "$file"
trap 'rm -f -- "$file"' EXIT
kubectl -n iogrid exec deploy/web -c web -- node sign-in-link.cjs "$1" "$2" "$3" >> "$file"
grep -q '^https\{0,1\}://.*[?&]token=' "$file" || { echo "no link came" >&2; exit 1; }
trap - EXIT
echo "The link is in $file. Who has it signs in as $1."
