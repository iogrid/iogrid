#!/usr/bin/env bash
# What a person does with our repositories, on a new system of each kind: add ours, install,
# and get the next version with the updates of the system. Lists that a stranger has signed are refused.
# iogrid and iogrid-vpn are both there, and one goes without the other.
#
#   linux-repo.sh <folder with the old version> <folder with the new one> <public key> <image of a system>...
#
# Both folders come from linux/repo.sh with URL=http://releases.iogrid.org:18080. Needs docker.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
old=$(cd "$1" && pwd)
new=$(cd "$2" && pwd)
public=$(realpath "$3")
shift 3
work=$(mktemp -d)
server=
trap '[ -z "$server" ] || kill "$server"; rm -rf "$work"' EXIT

# The new version, right in everything but the signatures of its lists. Refused here and
# taken with the right ones means: refused for its signature.
cp -r "$new" "$work/stranger"
mkdir -m 700 "$work/keys"
(
    cd "$work/stranger"
    export GNUPGHOME=$work/keys
    gpg --batch --quiet --passphrase '' --quick-generate-key "a stranger" rsa4096 sign 1d
    gpg --batch --yes --quiet --clearsign --output InRelease Release
    gpg --batch --yes --quiet --armor --detach-sign --output Release.gpg Release
    gpg --batch --yes --quiet --armor --detach-sign --output repomd.xml.asc repomd.xml
    gpgconf --kill all
)
python3 "$here/repo-server.py" 18080 "$public" "$old" "$new" "$work/stranger" &
server=$!

# In the container. The address stays the same, as in life: what it leads to changes.
cat >"$work/walk.sh" <<'EOF'
set -eu
url=http://releases.iogrid.org:18080
now() { curl -fsS "$url/now/$1"; }
is() { iogridd version | grep -qF "iogridd $1 " || { iogridd version; cat /tmp/said; echo "$2: not version $1" >&2; exit 1; }; }
if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get -qq update
    apt-get -qqy install curl ca-certificates >/dev/null
    curl -fsSLo /etc/apt/sources.list.d/iogrid.sources "$url/latest/iogrid.sources"
    lists() { apt-get -q update; }
    first() { apt-get -qy install iogrid iogrid-vpn; }
    next() { apt-get -qy install --only-upgrade iogrid iogrid-vpn; }
    gone() { apt-get -qy remove iogrid-vpn; }
    forgotten() { apt-get -qy purge iogrid-vpn; }
else
    # Rocky Linux asks a service of its own for its mirrors. On a day when that names none, its main server has the same
    # files: it is our repository that is tried here, and not that service.
    if ls /etc/yum.repos.d/rocky*.repo >/dev/null 2>&1 && ! dnf -q makecache >/dev/null 2>&1; then
        echo "no mirrors of Rocky Linux, its main server instead"
        sed -i "s/^mirrorlist=/#mirrorlist=/; s/^#baseurl=/baseurl=/" /etc/yum.repos.d/rocky*.repo
    fi
    command -v curl >/dev/null || dnf -qy install curl
    curl -fsSLo /etc/yum.repos.d/iogrid.repo "$url/latest/iogrid.repo"
    lists() { dnf -y --refresh makecache; }
    first() { dnf -y install iogrid iogrid-vpn; }
    next() { dnf -y upgrade iogrid iogrid-vpn; }
    gone() { dnf -y remove iogrid-vpn; }
    forgotten() { rm -r /var/lib/iogrid-vpn; }
fi

# The new version comes out after this computer has read the lists. Its system installs all the same.
lists >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
if grep "^W:" /tmp/said; then echo "apt warns about our lists" >&2; exit 1; fi
now 1
first >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
is "$OLD" "with lists from before the release"
grep -q iogrid.org/onboard /tmp/said || { cat /tmp/said; echo "it does not say how to go on" >&2; exit 1; }

now 2
lists >/tmp/said 2>&1 || true
next >>/tmp/said 2>&1 || true
is "$OLD" "with lists that a stranger has signed"

now 1
lists >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
next >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
is "$NEW" "after the update"
if grep iogrid.org/onboard /tmp/said; then echo "an update asks to pair again" >&2; exit 1; fi
[ "$(iogrid-vpn version)" = "$NEW" ] || { cat /tmp/said; echo "iogrid-vpn is not version $NEW after the update" >&2; exit 1; }

# No service runs in here, so the number that it would have made is put there by hand.
grep -q "^iogrid-vpn:" /etc/group || { echo "the group is not there" >&2; exit 1; }
mkdir -p /var/lib/iogrid-vpn && echo {} >/var/lib/iogrid-vpn/state.json
gone >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
[ ! -e /usr/bin/iogrid-vpn ] && [ -e /var/lib/iogrid-vpn/state.json ] || { cat /tmp/said; echo "taken away: the program is still there, or the number is not" >&2; exit 1; }
is "$NEW" "without iogrid-vpn"
forgotten >/tmp/said 2>&1 || { cat /tmp/said; exit 1; }
[ ! -e /var/lib/iogrid-vpn ] || { cat /tmp/said; echo "the number is still there" >&2; exit 1; }
EOF

version() { sed -n 's/^Version: //p' "$1/Packages" | head -n 1; }
mkdir "$work/said"
walks=()
for image in "$@"; do
    docker run --rm --add-host releases.iogrid.org:host-gateway \
        -e OLD="$(version "$old")" -e NEW="$(version "$new")" \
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
        tail -n 40 "$work/said/$n"
    fi
    n=$((n + 1))
done
exit $bad
