#!/usr/bin/env bash
# Fails when OpenPhish comes back into a file of this repository: its address, its name or a setting for it. Its terms of use
# (openphish.com/terms.html, read on 1 January 2027) allow neither a business nor handing the list on, and we do both: it
# would stand before the customers of the proxy and go to the computers of those who share their internet.
# The lists that we may use are in coordinator/services/antiabuse-svc/README.md.
#
# usage: check-feed-terms.sh [repository]     (default: this one)
set -euo pipefail

cd "${1:-"$(dirname "${BASH_SOURCE[0]}")/.."}"
found=0
git grep -n -i -I openphish -- . ':(exclude)scripts/check-feed-terms.sh' || found=$?
case $found in
  0) echo "::error::these lines name OpenPhish, whose terms of use do not allow what we do with a list" && exit 1 ;;
  1) echo "No list whose terms forbid its use." ;;
  *) echo "::error::git grep failed ($found)" && exit "$found" ;;
esac
