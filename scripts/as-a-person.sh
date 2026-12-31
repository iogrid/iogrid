#!/usr/bin/env bash
# as-a-person.sh <command...> : runs tests that close a file or a folder and look at what happens then.
# On our own machine a job is root, and to root nothing is closed. Without these two rights it is, as for a person.
set -euo pipefail
if [ "$(id -u)" = 0 ]; then
  exec setpriv --bounding-set=-dac_override,-dac_read_search "$@"
fi
exec "$@"
