#!/usr/bin/env bash
# mac-package.sh <iogrid.pkg>: installs the package on this Mac and looks whether all of it is there.
# Run it only on a Mac that can be thrown away.
set -euo pipefail

sudo installer -pkg "$1" -target / || { tail -n 60 /var/log/install.log; exit 1; }
# launchd starts the program after the installer has ended; the first start on a new Mac takes a while.
for _ in $(seq 60); do
  rc=0
  iogridd status || rc=$?
  [ "$rc" = 4 ] && break # it runs and is not paired
  sleep 1
done
[ "$rc" = 4 ] || { sudo launchctl list | grep -i iogrid || true; sudo find /var/log /private/var/iogrid -name "*.log" -exec tail -n 60 {} +; exit 1; }
test -x /Applications/iogridd.app/Contents/MacOS/iogridd-statusbar
test ! -e /usr/local/iogrid/package
echo "mac-package.sh: it is installed, and it runs"
