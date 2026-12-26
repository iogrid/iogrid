#!/usr/bin/env bash
# mac-package.sh <iogrid.pkg>: installs the package on this Mac and looks whether all of it is there.
# Run it only on a Mac that can be thrown away.
set -euo pipefail

sudo installer -pkg "$1" -target / || { tail -n 60 /var/log/install.log; exit 1; }
rc=0
iogridd status || rc=$?
test "$rc" = 4 # it runs and is not paired
test -x /Applications/iogridd.app/Contents/MacOS/iogridd-statusbar
test ! -e /usr/local/iogrid/package
echo "mac-package.sh: it is installed, and it runs"
