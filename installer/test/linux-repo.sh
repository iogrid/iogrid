#!/usr/bin/env bash
# What a person does with our repositories, on a new system of each kind: add ours, install,
# and get the next version with the updates of the system. A list that somebody has changed on
# the way is refused.
#
#   linux-repo.sh <folder with the old version> <folder with the new one> <image of a system>...
#
# Both folders come from linux/repo.sh. Needs docker.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
old=$(cd "$1" && pwd)
new=$(cd "$2" && pwd)
shift 2
work=$(mktemp -d)
servers=()
trap 'kill "${servers[@]}" 2>/dev/null || true; rm -rf "$work"' EXIT

cp -r "$new" "$work/changed"
sed -i 's/^Description: .*/Description: changed on the way/' "$work/changed/Packages"
gzip -9nc "$work/changed/Packages" >"$work/changed/Packages.gz"
sed -i 's/<revision>/<revision>1/' "$work/changed/repomd.xml"
port=18080
for folder in "$old" "$new" "$work/changed"; do
    python3 "$here/repo-server.py" "$folder" "$port" &
    servers+=($!)
    port=$((port + 1))
done

# In the container: the files that a person fetches, with the server of this test in them.
cat >"$work/walk.sh" <<'EOF'
set -eu
from() { # <port>
    for file in iogrid.sources iogrid.repo iogrid.asc; do
        curl -fsSL "http://127.0.0.1:$1/latest/$file" -o "/tmp/$file"
        sed -i "s|https://releases.iogrid.org|http://127.0.0.1:$1|" "/tmp/$file"
    done
    if command -v apt-get >/dev/null; then
        cp /tmp/iogrid.sources /etc/apt/sources.list.d/iogrid.sources
    else
        cp /tmp/iogrid.repo /etc/yum.repos.d/iogrid.repo
    fi
}
is() { iogridd version | grep -qF "iogridd $1 " || { iogridd version; echo "that is not version $1" >&2; exit 1; }; }
if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get -qq update
    apt-get -qqy install curl ca-certificates >/dev/null
    from 18080
    apt-get -qq update
    apt-get -qqy install iogrid >/tmp/said
    grep -q iogrid.org/onboard /tmp/said
    is "$OLD"
    from 18082
    if apt-get -qq update >/tmp/said 2>&1; then echo "apt says nothing about a changed list" >&2; exit 1; fi
    apt-get -qqy upgrade >/dev/null 2>&1 || true
    is "$OLD"
    from 18081
    apt-get -qq update
    apt-get -qqy upgrade >/tmp/said
else
    command -v curl >/dev/null || dnf -qy install curl
    from 18080
    dnf -qy install iogrid >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
    is "$OLD"
    from 18082
    # The lists of the system count on, so dnf may end well.
    dnf -qy --refresh upgrade iogrid >/tmp/said 2>&1 || true
    grep -qi "gpg" /tmp/said || { cat /tmp/said; echo "dnf says nothing about a changed list" >&2; exit 1; }
    is "$OLD"
    from 18081
    dnf -qy --refresh upgrade iogrid >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
fi
is "$NEW"
if grep -q iogrid.org/onboard /tmp/said; then echo "an update asks to pair again" >&2; exit 1; fi
EOF

version() { sed -n 's/^Version: //p' "$1/Packages" | head -n 1; }
mkdir "$work/said"
walks=()
for image in "$@"; do
    docker run --rm --network host -e OLD="$(version "$old")" -e NEW="$(version "$new")" \
        -v "$work/walk.sh:/walk.sh:ro" "$image" sh /walk.sh >"$work/said/${#walks[@]}" 2>&1 &
    walks+=($!)
done
bad=0 n=0
for image in "$@"; do
    if wait "${walks[$n]}"; then
        echo "passed: $image"
    else
        bad=1
        echo "FAILED: $image"
        tail -n 25 "$work/said/$n"
    fi
    n=$((n + 1))
done
exit $bad
