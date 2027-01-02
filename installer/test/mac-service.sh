#!/usr/bin/env bash
# The whole of install.sh as it goes on a Mac, but on Linux: the commands of macOS, sudo,
# the download server and the program are stand-ins, and the folders of the system lie in
# a folder of this test. It looks at what a person cannot see in the output: the account,
# the owners, the four services, what moves from an older version, and what is left when
# something fails. e2e.sh goes the same way on a real Mac.
# Usage: mac-service.sh [part]
# Without a part all of them run, four at a time: that is what the machines of the checks have
# processors for. A part is a function part_... below. It has a folder and a Mac of its own and
# needs nothing of another part.
# shellcheck disable=SC2016 # much here is for other shells
set -euo pipefail
umask 022
if [ $# = 0 ]; then
    parts=$(sed -n 's/^part_\([^(]*\)() {$/\1/p' "$0")
    [ -n "$parts" ] || { echo "FAILED: there are no parts" >&2; exit 1; }
    # What a part says comes in one piece, when it has ended.
    echo "$parts" | xargs -P 4 -I '{}' "$BASH" -c '
        rc=0
        said=$("$BASH" "$0" "$1" 2>&1) || rc=$?
        printf "%s\n" "$said" "$1: exit $rc after $SECONDS s"
        exit "$rc"' "$0" '{}'
    exit
fi
here=$(cd "$(dirname "$0")" && pwd)
work=$(cd "$(mktemp -d)" && pwd -P)
work=$(cd "$work" && pwd -P)
export MAC=$work/mac
stop_all() {
    local file
    for file in "$MAC"/procs/*; do kill "$(basename "$file")" 2>/dev/null || true; done
}
trap 'stop_all; chmod -R u+rwx "$MAC" 2>/dev/null; rm -rf "$work"' EXIT
fail() {
    echo "FAILED: $*" >&2
    sed 's/^/  | /' "$work/out" >&2 || true
    exit 1
}
same() { [ "$1" = "$2" ] || fail "$3: expected '$2', got '$1'"; }

# ---- the script, with the folders of the system in $MAC ----
mkdir -p "$work/bin" "$work/www/latest" "$work/tmp"
sed -e "s|=/Library/LaunchDaemons\$|=$MAC/Library/LaunchDaemons|" \
    -e "s|\"/Library/LaunchAgents/|\"$MAC/Library/LaunchAgents/|" \
    -e "s|\"/Library/Application Support/iogrid\"|\"$MAC/Library/Application Support/iogrid\"|" \
    -e "s|=/private/var/log/|=$MAC/private/var/log/|" \
    -e "s|=/private/var/iogrid\$|=$MAC/private/var/iogrid|" \
    -e "s|=/private/var/root\$|=$MAC/private/var/root|" \
    -e "s|:-/usr/local/iogrid}|:-$MAC/usr/local/iogrid}|" \
    -e "s|=/usr/local/libexec/iogrid\$|=$MAC/usr/local/libexec/iogrid|" \
    -e "s|=/Applications/|=$MAC/Applications/|" \
    -e "s|/usr/local/bin/iogridd|$MAC/usr/local/bin/iogridd|g" \
    -e "s|mkdir -p /usr/local/bin|mkdir -p $MAC/usr/local/bin|" \
    -e "s|is_writable /usr/local/bin|is_writable $MAC/usr/local/bin|" \
    -e "s|find_foreign /usr/local/bin|find_foreign $MAC/usr/local/bin|" \
    -e "s|=/opt/homebrew/|=$MAC/opt/homebrew/|" \
    -e "s|^PATH=/usr/bin:/bin:/usr/sbin:/sbin\$|PATH=$work/bin:/usr/bin:/bin|" \
    -e "s| PATH=/usr/bin:/bin:/usr/sbin:/sbin ;;| PATH=$work/bin:/usr/bin:/bin ;;|" \
    "$here/../install.sh" >"$work/install.sh"
if grep -nE '["=]/(private|Library|Applications)/' "$work/install.sh"; then fail "this test does not know these folders"; fi

# ---- the stand-ins ----
# $MAC/users and $MAC/groups are what the directory of macOS knows: <name> <number>, and
# for a user <group> <shell>, and for one that the installer made <hidden> <password> <home>
# <full name>. $MAC/procs/<pid> is an iogridd: <uid> <program> <state
# folder>. $ME_NOW is the account that a command runs in. $MAC/closed names files that only
# one account can open, and root: <account> <file>. $MAC/of-a-person names the folders that
# belong to a person.
stand_in() { cat >"$work/bin/$1" && chmod 755 "$work/bin/$1"; }
stand_in uname <<'EOF'
#!/bin/sh
case "$1" in -s) echo Darwin ;; -m) echo arm64 ;; esac
EOF
stand_in sw_vers <<'EOF'
#!/bin/sh
echo 26.5.1
EOF
stand_in sysctl <<'EOF'
#!/bin/sh
[ ! -e "$MAC/small" ] || { echo $(($(cat "$MAC/small") * 1073741824)); exit; }
echo 17179869184
EOF
stand_in sleep <<'EOF'
#!/bin/sh
exec /bin/sleep 0.02
EOF
# The folder of the service, the one of root, and those that $MAC/closed names are closed for
# a person, as on a Mac. All of this test runs in one account. So they are open only as long
# as root or the account of the service does something: the-folders open|close <process>
stand_in the-folders <<'EOF'
#!/bin/bash
[ -d "$MAC/inside" ] || exit 0
exec 9>>"$MAC/lock"
flock 9
echo "$1" >"$MAC/inside/$2"
used=
for file in "$MAC"/inside/*; do
    read -r is <"$file"
    if [ "$is" = open ] && kill -0 "${file##*/}" 2>/dev/null; then used=1; break; fi
done
folders=("$MAC/private/var/iogrid" "$MAC/private/var/root")
while read -r who file; do
    if [ "$who" = root ] && [ -d "$file" ]; then folders+=("$file"); fi
done <"$MAC/closed"
/usr/bin/stat -c '%a %n' "${folders[@]}" 2>/dev/null | while read -r rights folder; do
    note=$MAC/rights${folder//\//_}
    case "$used-$rights" in
        1-0) /bin/chmod "$(<"$note")" "$folder" ;;
        -*00) echo "$rights" >"$note"; /bin/chmod 0 "$folder" ;;
    esac
done
EOF
stand_in sudo <<'EOF'
#!/bin/sh
printf 'sudo %s\n' "$(echo "$*" | tr '\n' ' ')" >>"$MAC/calls"
the-notes
[ ! -e "$MAC/no-sudo" ] || { echo "sudo: a password is required" >&2; exit 1; }
to=root
if [ "$1" = -n ]; then shift; fi
if [ "$1" = -u ]; then to=$2; shift 2; fi
if [ "$1" = -H ]; then shift; fi
if [ "$1" = -- ]; then shift; fi
state=$MAC/private/var/iogrid
case "$to" in root | _iogrid) the-folders open $$ ;; esac
# The files that a command names, also in a folder and in a line for a shell.
named() {
    set -f
    for word in $(printf '%s ' "$@" | tr "'\"=;<>\n" '       '); do
        set +f
        case "$word" in /*) for file in "$word" "${word%/}"/*; do [ ! -f "$file" ] || echo "$file"; done ;; esac
        set -f
    done
}
# Whose a file is that not everybody can open. A link leads to the file of somebody else.
account_of() {
    case "$1" in */private/var/root/*) echo root; return ;; esac
    while read -r who file; do
        if [ "$1" -ef "$file" ]; then echo "$who"; return; fi
    done <"$MAC/closed"
}
rights() { # <account> <files>: what it can open now
    now=$1
    shift
    for file in "$@"; do
        who=$(account_of "$file")
        case "$now $who" in
            *" ") ;;
            "root $who" | "$who $who") chmod 600 "$file" ;;
            *) chmod 0 "$file" ;;
        esac
    done
}
# A Mac that loses its power before or after the key has moved.
cut=
case "$to $*" in
    *'mv -f "$1.back"'*"$state/key.pem"*) if [ -e "$MAC/cut" ]; then read -r cut <"$MAC/cut"; fi ;;
esac
[ "$cut" != before ] || kill -KILL 0
rights "$to" $(named "$@")
notes=$MAC/notes.$$
case "$to $*" in "root "*"$state"*) /usr/bin/stat -c '%i %z %n' "$state"/* >"$notes" 2>/dev/null ;; esac
rc=0
# It passes on none of the variables that the person has set.
env -i "PATH=$PATH" "HOME=$HOME" "MAC=$MAC" "ME_NOW=$to" "$@" || rc=$?
[ "$cut" != after ] || kill -KILL 0
# What root has written into the folder of the service is root's.
if [ -e "$notes" ]; then
    /usr/bin/stat -c '%i %z %n' "$state"/* 2>/dev/null | grep -vxF -f "$notes" | sed 's/.* /root /' >>"$MAC/closed"
    /bin/rm "$notes"
fi
rights "$ME_NOW" $(named "$@")
the-folders close $$
exit "$rc"
EOF
# What lies in the temporary folder of the installer, which is the person's: the-notes.
stand_in the-notes <<'EOF'
#!/bin/sh
for file in "$MAC"/../tmp/tmp.*/iogridd; do
    [ -e "$file" ] || continue
    ls "${file%/*}" >>"$MAC/notes-seen"
done
EOF
stand_in id <<'EOF'
#!/bin/sh
what=$1 name=${2:-$ME_NOW}
set -f
case "$what" in -*) ;; *) name=${what:-$ME_NOW} what= ;; esac
if [ "$what" = -nu ]; then awk -v n="$name" '$2 == n { print $1 }' "$MAC/users"; exit; fi
grep -q "^$name [0-9]" "$MAC/users" || { echo "id: $name: no such user" >&2; exit 1; }
set -- $(grep "^$name " "$MAC/users")
case "$what" in
    -un) echo "$1" ;;
    -u) echo "$2" ;;
    -g) echo "$3" ;;
    -gn) awk -v n="$3" '$2 == n { print $1 }' "$MAC/groups" ;;
    -G) echo "$3 12 61$(awk -v n="$1" '$3 == n { printf " %s", $2 }' "$MAC/groups")" ;;
    *) echo "uid=$2($1) gid=$3" ;;
esac
EOF
# What other accounts may do with a folder is in its last digit.
stand_in test <<'EOF'
#!/bin/sh
[ "$ME_NOW $1" = "_iogrid -x" ] || exec /usr/bin/test "$@"
case "$(/usr/bin/stat -c %a "$2")" in *[1357]) exit 0 ;; esac
exit 1
EOF
stand_in fdesetup <<'EOF'
#!/bin/sh
if [ -e "$MAC/encrypted" ]; then echo "FileVault is On."; else echo "FileVault is Off."; fi
EOF
# A new account has no number until somebody writes it. Without the right to administer the
# computer nobody changes one that is there, and nobody deletes an account: that is a Mac with a
# file $MAC/no-right. With $MAC/says-no macOS refuses the first one too and writes it all the
# same, with $MAC/no-number it does not write it, and with $MAC/no-account there is no account.
stand_in dscl <<'EOF'
#!/bin/sh
set -f
echo "dscl $*" >>"$MAC/calls"
refused() { echo "<dscl_cmd> DS Error: -14120 (eDSPermissionError)" >&2; exit 40; }
file=$MAC/users
case "$3" in /Groups*) file=$MAC/groups ;; esac
name=$(basename "$3")
case "$2" in
    -list) cut -d' ' -f1,2 "$file" ;;
    -read)
        grep -q "^$name " "$file" || exit 56
        set -- "$4" $(grep "^$name " "$file")
        case "$1-$file" in
            RecordName-*) echo "$1: $2" ;;
            UniqueID-*) if [ "$3" != - ]; then echo "$1: $3"; else echo "No such key: $1"; fi ;;
            PrimaryGroupID-*/groups) echo "$1: $3" ;;
            PrimaryGroupID-*) echo "$1: $4" ;;
            UserShell-*) echo "$1: $5" ;;
            NFSHomeDirectory-*) echo "$1: $MAC/Users/$2" ;;
        esac ;;
    -create)
        [ "$ME_NOW" = root ] || exit 40
        if [ $# = 3 ]; then
            [ ! -e "$MAC/no-account" ] || refused
            if grep -q "^$name " "$file"; then exit 40; fi
            echo "$name - 20 - - - - -" >>"$file"
            exit
        fi
        case "$4" in
            UniqueID)
                at=2
                [ ! -e "$MAC/no-number" ] || refused
                if [ -e "$MAC/no-right" ] && ! grep -q "^$name - " "$file"; then refused; fi ;;
            PrimaryGroupID) at=3 ;;
            UserShell) at=4 ;;
            IsHidden) at=5 ;;
            Password) at=6 ;;
            NFSHomeDirectory) at=7 ;;
            RealName) at=8 ;;
            *) exit 1 ;;
        esac
        awk -v n="$name" -v at="$at" -v to="$5" '$1 == n { $at = to } 1' "$file" >"$file.new" && mv "$file.new" "$file"
        if [ "$4" = UniqueID ] && [ -e "$MAC/says-no" ]; then refused; fi ;;
    -delete)
        [ "$ME_NOW" = root ] || exit 40
        case "$file" in */users) [ ! -e "$MAC/no-right" ] || refused ;; esac
        grep -v "^$name " "$file" >"$file.new"; mv "$file.new" "$file" ;;
esac
EOF
stand_in dseditgroup <<'EOF'
#!/bin/sh
[ "$ME_NOW" = root ] && [ "$1 $2 $3" = "-o create -i" ] || exit 1
echo "$5 $4" >>"$MAC/groups"
EOF
stand_in chown <<'EOF'
#!/bin/sh
[ "$ME_NOW" = root ] || { echo "chown: not permitted" >&2; exit 1; }
case "$1" in -R | -h) shift ;; esac
owner=$1
shift
for file in "$@"; do
    case "$file" in .) file=$PWD ;; ./*) file=$PWD/${file#./} ;; esac
    printf '%s\t%s\n' "$file" "$owner" >>"$MAC/owners"
    grep -vx "[^ ]* $file" "$MAC/closed" >"$MAC/closed.new"
    /bin/mv "$MAC/closed.new" "$MAC/closed"
    if [ "$owner" = me ] && [ -d "$file" ]; then /bin/chmod 700 "$file"; fi
done
EOF
# What the account of the service writes belongs to it.
# With a file $MAC/full there is no space for the copy that root keeps.
stand_in mv <<'EOF'
#!/bin/sh
for to in "$@"; do :; done
case "$to" in */private/var/root/*) if [ -e "$MAC/full" ]; then echo "mv: no space" >&2; exit 1; fi ;; esac
/bin/mv "$@" || exit 1
[ "$ME_NOW" = _iogrid ] || exit 0
printf '%s\t_iogrid:_iogrid\n' "$to" >>"$MAC/owners"
grep -vx "[^ ]* $to" "$MAC/closed" >"$MAC/closed.mine"
/bin/mv "$MAC/closed.mine" "$MAC/closed"
EOF
# With a file $MAC/half the way back of the key breaks off, after as many bytes as it says.
# $MAC/copied gets the rights of the new program when root reads it, to check it.
stand_in cat <<'EOF'
#!/bin/sh
case "$1" in */iogridd.new) /usr/bin/stat -c %a "$1" >"$MAC/copied" ;; esac
case "$1" in */private/var/root/*/key.pem) if [ -e "$MAC/half" ]; then read -r n <"$MAC/half"; head -c "$n" "$1"; exit 1; fi ;; esac
exec /bin/cat "$@"
EOF
# With a file $MAC/swap somebody changes the program right after it was checked.
stand_in sha256sum <<'EOF'
#!/bin/sh
/usr/bin/sha256sum "$@"
case "${1:-}" in */tmp/*/iogridd) if [ -e "$MAC/swap" ]; then echo "# something else" >>"$1"; fi ;; esac
EOF
# The folders above $MAC are of root.
stand_in stat <<'EOF'
#!/bin/sh
case "$2-$3" in
    %Lp-"$MAC"*) ;;
    %Lp-*) echo 755; exit ;;
esac
owner() { awk -F'\t' -v f="$3" '$1 == f { is = $2 } END { print is ? is : "0:0" }' "$MAC/owners"; }
case "$2" in
    "%u %Lp") echo "$("$0" -f %u "$3") $("$0" -f %Lp "$3")" ;;
    %u)
        if grep -qsx "$3" "$MAC/of-a-person"; then echo 501
        elif grep -qsx "$3" "$MAC/of-the-service"; then id -u _iogrid
        else echo 0; fi ;;
    %u:%g) owner "$@" | sed "s/^_iogrid:_iogrid\$/$(id -u _iogrid 2>/dev/null):$(id -g _iogrid 2>/dev/null)/" ;;
    %Su) owner "$@" | cut -d: -f1 ;;
    %Lp) if [ -L "$3" ]; then echo 755; else /usr/bin/stat -c %a "$3"; fi ;; # as macOS makes links
esac
EOF
stand_in shasum <<'EOF'
#!/bin/sh
exec sha256sum "$3"
EOF
# With a file $MAC/swap-both another program of the person puts one of its own in the place of
# the download, and its checksum in the place of ours, if that lies there too.
stand_in curl <<'EOF'
#!/bin/sh
while [ $# -gt 1 ]; do
    [ "$1" != -o ] || to=$2
    shift
done
if [ "$to" = - ]; then /bin/cat "$WWW/${1#https://*/}"; else cp "$WWW/${1#https://*/}" "$to"; fi || exit 1
case "$1" in *.sha256) [ -e "$MAC/swap-both" ] || exit 0 ;; *) exit 0 ;; esac
for file in "$MAC"/../tmp/tmp.*/iogridd; do
    echo "# something else" >>"$file"
    [ "$to" = - ] || /usr/bin/sha256sum "$file" >"$to"
done
EOF
# pgrep -x -U <numbers> <iogridd>, or pgrep -U <number>
stand_in pgrep <<'EOF'
#!/bin/sh
only=
[ "$1" != -x ] || { only=iogridd; shift; }
rc=1
for file in "$MAC"/procs/*; do
    pid=$(basename "$file")
    kill -0 "$pid" 2>/dev/null || continue
    read -r uid program state <"$file"
    case "$(basename "$program")" in $only*) ;; *) continue ;; esac
    case ",$2," in *",$uid,"*) echo "$pid"; rc=0 ;; esac
done
exit "$rc"
EOF
stand_in pkill <<'EOF'
#!/bin/sh
case "$ME_NOW $1 $2" in
    "root -KILL -U") for pid in $(pgrep -U "$3"); do kill -KILL "$pid"; done ;;
    "root -KILL -f")
        for file in $(grep -l "^0 $3" "$MAC"/procs/*); do kill -KILL "$(basename "$file")"; done ;;
    *) exit 1 ;;
esac
EOF
stand_in ps <<'EOF'
#!/bin/sh
for pid in "$@"; do :; done
kill -0 "$pid" 2>/dev/null || exit 1
read -r uid program state <"$MAC/procs/$pid"
case "$*" in
    *stat=*) echo S ;;
    *uid=*) echo "$uid" ;;
    *comm=*) echo "$program" ;;
    *-E*) echo "$program run IOGRID_STATE_DIR=$state" ;;
    *) echo "$program run" ;;
esac
EOF
stand_in lsof <<'EOF'
#!/bin/sh
case "$1" in
    -nP) for pid in $(pgrep -x -U 0,501,502,450,451,503); do echo "p$pid"; done ;;
    -a) read -r uid program state <"$MAC/procs/$3"
        printf 'p%s\nfcwd\nn/\nftxt\nn%s\n' "$3" "$program" ;;
esac
EOF
stand_in launchctl <<'EOF'
#!/bin/sh
echo "launchctl $*" >>"$MAC/calls"
job() { echo "$MAC/jobs/$(echo "$1" | tr / _)"; }
case "$1" in
    print)
        [ -e "$(job "$2")" ] || exit 113
        pid=$(cat "$(job "$2")")
        if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then printf '\tpid = %s\n' "$pid"; fi ;;
    bootstrap)
        case "$2" in
            system) [ "$ME_NOW" = root ] || { echo "Bootstrap failed: 5" >&2; exit 5; } ;;
            # With a file $MAC/nobody no person is signed in at the screen.
            *) [ ! -e "$MAC/nobody" ] || { echo "Bootstrap failed: 125" >&2; exit 125; } ;;
        esac
        python3 "$MAC/../bin/bootstrap.py" "$3" "$(job "$2/")" ;;
    bootout)
        file=$(job "$2")
        [ -e "$file" ] || exit 3
        pid=$(cat "$file")
        [ -z "$pid" ] || kill "$pid" 2>/dev/null
        rm "$file" ;;
esac
EOF
cat >"$work/bin/bootstrap.py" <<'EOF'
# What launchd does with a service file.
import os, plistlib, subprocess, sys
with open(sys.argv[1], "rb") as file:
    job = plistlib.load(file)
to = sys.argv[2] + job["Label"]
if os.path.exists(to):
    sys.exit("Bootstrap failed: 37: already in progress")
if "Sockets" in job or job["Label"] == "io.iogrid.statusbar":
    open(to, "w").close()
    sys.exit()
who = job.get("UserName", "root" if "/system_" in to else "me")
with open(os.environ["MAC"] + "/users") as users:
    uid = next(line.split()[1] for line in users if line.startswith(who + " "))
log = open(job["StandardOutPath"], "a")
env = {**os.environ, **job["EnvironmentVariables"], "ME_NOW": who}
env["PATH"] = os.environ["PATH"]
program = subprocess.Popen(job["ProgramArguments"], env=env, stdout=log, stderr=log,
                           stdin=subprocess.DEVNULL, start_new_session=True)
with open("%s/procs/%d" % (os.environ["MAC"], program.pid), "w") as file:
    print(uid, job["ProgramArguments"][0], env["IOGRID_STATE_DIR"], file=file)
with open(to, "w") as file:
    print(program.pid, file=file)
EOF
# The program. VERSION and whether it comes up are filled in. $MAC/here says what runs for customers, a
# line for each time that somebody asks. With a file $MAC/older it does not know the question 'free'.
cat >"$work/iogridd" <<'EOF'
#!/bin/sh
state=$IOGRID_STATE_DIR
next() { /bin/sed -n 1p "$MAC/here" 2>/dev/null && /bin/sed -i 1d "$MAC/here"; }
# A person asks the service over its socket.
if [ "$state" = "$MAC/private/var/iogrid" ]; then the-folders open $$; trap 'the-folders close $$' EXIT; fi
case "$1" in
    version) echo "iogridd VERSION (test)" ;;
    free)
        [ ! -e "$MAC/older" ] || exit 2
        echo "$ME_NOW" >>"$MAC/asked"
        words=$(next)
        [ -n "$words" ] || exit 0
        echo "$words"
        exit 5 ;;
    tools-host | update-host)
        case VERSION in 0.1.6) exit 2 ;; esac
        [ "$2" = --help ] || echo "$ME_NOW: ${0##*/} VERSION" >>"$MAC/updates" ;;
    ai-host) case VERSION in 0.1.*) exit 2 ;; esac ;;
    run)
        # It ends when it cannot read its key.
        if [ -e "$state/key.pem" ] && ! /bin/cat "$state/key.pem" >/dev/null; then exit 1; fi
        echo '{"timestamp":"2026-12-24T12:42:34.126321Z","level":"ERROR","fields":{"message":"it says \"no\"","why":"too hot","tries":3},"target":"iogridd"}'
        BROKEN
        trap - EXIT
        the-folders close $$
        exec /bin/sleep 1000 ;;
    status)
        for file in "$MAC"/procs/*; do
            kill -0 "$(basename "$file")" 2>/dev/null || continue
            cat "$MAC/says" 2>/dev/null
            next
            [ ! -e "$state/cert.pem" ] || exit 0
            exit 4
        done
        echo "iogridd does not run" >&2
        exit 3 ;;
    pair)
        read -r code
        [ "$code" = good ] || { echo "this code is wrong"; exit 4; }
        case "$*" in *--check*) exit 0 ;; esac
        [ -e "$state/key.pem" ] || echo "a new key" >"$state/key.pem"
        echo "a certificate" >"$state/cert.pem" ;;
    configure)
        echo "ios_runner = \"$IOGRID_IOS_RUNNER\"" >"$state/config.toml"
        [ -z "$IOGRID_PROGRAMS" ] || echo "programs = \"$IOGRID_PROGRAMS\"" >>"$state/config.toml" ;;
esac
EOF
offer() { # <version> [broken, quiet or empty]: what the download server has
    case "${2:-}" in
        "") broken=: ;;
        # It leaves something behind before it ends.
        broken) broken='echo changed >"$state/key.pem"; echo new >"$state/wg.key"; echo new >"$state/signing.key"; exit 1' ;;
        quiet) broken='exit 1' ;;
        empty) broken=': >"$state/key.pem"; exit 1' ;;
    esac
    sed -e "s/VERSION/$1/" -e "s|BROKEN|$broken|" "$work/iogridd" >"$work/www/latest/iogridd-darwin-arm64"
    sha256sum "$work/www/latest/iogridd-darwin-arm64" >"$work/www/latest/iogridd-darwin-arm64.sha256"
}
mkdir -p "$work/make/tart.app/Contents/MacOS"
printf '#!/bin/sh\necho 2.32.1\n' >"$work/make/tart.app/Contents/MacOS/tart"
printf '#!/bin/sh\necho softnet\n' >"$work/make/softnet"
chmod 755 "$work/make/softnet" "$work/make/tart.app/Contents/MacOS/tart"
for tool in tart:2.32.1:tart.app:TART_SUM softnet:0.25.0:softnet:SOFTNET_SUM; do
    IFS=: read -r name version files variable <<<"$tool"
    folder=$work/www/openai/$name/releases/download/$version
    mkdir -p "$folder"
    tar -czf "$folder/$name.tar.gz" -C "$work/make" "$files"
    sum=$(sha256sum "$folder/$name.tar.gz" | cut -c1-64)
    sed -i "s/^\( *$variable\)=.*/\1=$sum/" "$work/install.sh"
done

# ---- a Mac ----
state=$MAC/private/var/iogrid
daemons=$MAC/Library/LaunchDaemons
public="$MAC/Library/Application Support/iogrid"
home=$MAC/Users/me
old=$home/.iogrid
new_mac() {
    stop_all
    rm -rf "$MAC"
    mkdir -p "$MAC"/{procs,jobs,inside,private/var/root,private/var/log,usr/local} "$daemons" "$MAC/Library/LaunchAgents" \
        "$home/Library/LaunchAgents" "$home/Library/Logs/iogrid" "$MAC/Users/other" "$MAC/Users/Shared" \
        "$MAC/opt/brew/bin"
    printf '%s\n' "$MAC/opt/brew" "$home" "$old" "$work/tmp" >"$MAC/of-a-person"
    chmod 750 "$home" "$MAC/Users/other"
    chmod 700 "$MAC/private/var/root"
    echo open >"$MAC/inside/$$" # for this test, but not for the installer
    printf '%s\n' "root 0 0 /bin/sh" "me 501 20 /bin/zsh" "other 502 20 /bin/zsh" "_taken 450 450 /usr/bin/false" >"$MAC/users"
    printf '%s\n' "wheel 0" "staff 20" "admin 80 me" "_taken 450" >"$MAC/groups"
    : >"$MAC/calls"
    : >"$MAC/owners"
    : >"$MAC/closed"
}
belongs() { # <account> <file>...: nobody else can open it, but root
    local file who=$1
    shift
    for file in "$@"; do
        sed -i "\\|^[^ ]* $file\$|d" "$MAC/closed"
        echo "$who $file" >>"$MAC/closed"
        [ "$who" = me ] || chmod 0 "$file"
    done
}
vm_of_ours=iogridd-ios-11111111-1111-4111-8111-111111111111
# One with 0.1.3: an agent of the person, and files of somebody else in the same folder.
old_mac() { # [name of its service]
    label=${1:-org.iogrid.daemon}
    agent=$home/Library/LaunchAgents/$label.plist
    new_mac
    mkdir -p "$old/run" "$old/ios-builds/half" "$MAC/usr/local/iogrid" "$home/.tart/vms/$vm_of_ours" "$home/.tart/vms/mine"
    echo 'provider_id = "p1"' >"$old/config.toml"
    for file in key.pem cert.pem bearer.txt signing.key id_ed25519 tunnel.sh; do echo "old $file" >"$old/$file"; done
    chmod 600 "$old/key.pem" "$old/id_ed25519"
    belongs me "$old/key.pem" "$old/bearer.txt" "$old/id_ed25519"
    offer 0.1.3
    install -m 755 "$work/www/latest/iogridd-darwin-arm64" "$MAC/usr/local/iogrid/iogridd"
    python3 - "$agent" "$MAC/usr/local/iogrid/iogridd" "$old" "$home/Library/Logs/iogrid/iogridd.log" "$label" <<'EOF'
import plistlib, sys
file, program, state, log, label = sys.argv[1:]
job = {"Label": label, "ProgramArguments": [program, "run"],
       "EnvironmentVariables": {"IOGRID_STATE_DIR": state}, "StandardOutPath": log}
with open(file, "wb") as to:
    plistlib.dump(job, to)
EOF
    # install.sh reads the folder from a line of this form.
    grep -q '<key>IOGRID_STATE_DIR</key>' "$agent"
    python3 - "$agent" <<'EOF'
import re, sys
text = open(sys.argv[1]).read()
open(sys.argv[1], "w").write(re.sub(r"</key>\s+<string>", "</key><string>", text))
EOF
    ME_NOW=me run_with launchctl bootstrap gui/501 "$agent"
    snapshot "$old" >"$work/before"
    cp "$agent" "$work/agent"
}
first= # a folder that comes before all others in the PATH of the person
run_with() { env "PATH=$first$work/bin:$PATH" "$@"; }
snapshot() { (cd "$1" && find . -type f -exec sha256sum {} + -o -type d -print | sort -k2); }
# go <account> NAME=value...: the installer; $rc and $work/out say how it went.
go() {
    rc=0
    person=$1
    shift
    : >"$MAC/calls"
    kept=$(copies)
    [ "$person" = root ] || run_with the-folders close $$
    # sh of macOS is bash in its POSIX mode.
    run_with env "ME_NOW=$person" "HOME=$MAC/Users/$person" "WWW=$work/www" "TMPDIR=$work/tmp" "$@" \
        timeout 120 bash --posix <"$work/install.sh" >"$work/out" 2>&1 || rc=$?
    run_with the-folders open $$
    root_writes_nothing "$person $*"
    # The downloads and what a command has said, and nothing that is believed later.
    same "$(sort -u "$MAC/notes-seen" 2>/dev/null \
        | grep -vxE 'iogridd|account|launchctl|(tart|softnet)\.tar\.gz' | tr '\n' ' ')" "" "$person $*: notes"
    if [ "$rc" != 137 ] && ! grep -q "could not be put back" "$work/out"; then
        same "$(copies)" "$kept" "$person $*: copies and downloads that are left"
    fi
}
copies() { ls "$MAC/private/var/root" "$work/tmp"; }
owner() { run_with stat -f %u:%g "$1" | sed 's/^451:451$/_iogrid:_iogrid/'; }
# In the folder of the service and in those of a person another account may put a link, at
# any moment. So whatever root does there is a fault, but for its questions, for what it does
# with the folder of the service itself, and for the downloads: root checks its own copies.
root_writes_nothing() {
    local there='test "\$1" ("\$2"|-ef "\$2") && echo yes' text='cat "\$1" 2>/dev/null'
    local names='if test -d "\$1"; then ls -A "\$1" 2>/dev/null \|\| echo /unreadable; else echo /none; fi'
    local same='one=\$\(cksum <"\$1"\) && two=\$\(cksum <"\$2"\) && test "\$one" = "\$two" && echo yes'
    local whose='stat -f "%u %Lp" "\$1" 2>/dev/null'
    whose+='|left=40 way\(\) \{ [^/]*/?[^/]*/?[^/]* \} way "\$1"'
    local asks="sh -c ($there|$text|$names|$same|$whose)( printf \.)?( -)?( -[desfL])?( /[^ ]*){1,2}"
    local loads='/bin/sh -c set -eu PATH=.*'
    local folder="rm -rf $state|mkdir -p $state|chmod 700 $state|chown (_iogrid:_iogrid|0:0) $state"
    # What was kept, when the folder is still root's and nobody else can come in.
    local takes='/bin/sh -c cd "\$1" \|\| exit 1 who=\$2 .*'
    if grep '^sudo ' "$MAC/calls" | grep -F "$state" | grep -v '^sudo -u _iogrid ' \
        | grep -vE "^sudo (-u root -H -- )?($asks|rm -f $state/[^ /]+|$folder|$takes) *\$"; then
        fail "$1: root does something in the folder of the service"
    fi
    [ -s "$MAC/of-a-person" ] || return 0
    if grep '^sudo ' "$MAC/calls" | grep -F "$(sed 's|$|/|' "$MAC/of-a-person")" \
        | grep -E '^sudo (-u root |[^-])' | grep -vE "^sudo (-u root -H -- )?($asks|$loads) *\$"; then
        fail "$1: root does something in a folder of a person"
    fi
}
job() { [ -e "$MAC/jobs/$1" ]; }
no_trace() {
    if grep -q '^_iogrid ' "$MAC/users" "$MAC/groups"; then fail "$1: the account is still there"; fi
    for path in "$state" "$public" "$MAC/private/var/log/iogrid" "$daemons"/* "$MAC/usr/local/libexec/iogrid" \
        "$MAC/usr/local/iogrid/iogridd.new"; do
        [ ! -e "$path" ] || fail "$1: $path is still there"
    done
}

by_root() { # <words for the script>
    rc=0
    : >"$MAC/calls"
    # As it comes from launchd: with no variable but the PATH, and those of the stand-ins.
    env -i "PATH=$work/bin:/usr/bin:/bin" "MAC=$MAC" "WWW=$work/www" "ME_NOW=${who:-root}" "TMPDIR=$work/tmp" \
        "IOGRID_BIN_DIR=$MAC/usr/local/iogrid" ${for_person:+"SUDO_USER=$for_person"} \
        ${its_program:+"IOGRID_PROGRAM_FILE=$its_program"} \
        timeout 60 bash --posix -s "$@" <"$work/install.sh" >"$work/out" 2>&1 || rc=$?
    same "$(ls "$work/tmp")" "" "$*: what is left"
}
within() { # <tenths of a second> <command>: until it works
    local i=$1
    shift
    until "$@"; do
        i=$((i - 1))
        [ "$i" -gt 0 ] || return 1
        /bin/sleep 0.1
    done
}
updater=$MAC/usr/local/iogrid/iogrid-update
# A service that is there, and the next version does not come up.
a_service() {
    new_mac
    offer 0.1.4
    go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
    same "$rc" 0 "the first installation"
    offer 0.1.5 broken
}
the_service() { sha256sum "$daemons"/*; }
account() { grep -h '^_iogrid ' "$MAC/users" "$MAC/groups" | tr '\n' ';'; }
# Closed: no shell, hidden, a password that nobody can type, no home, a group of its own.
closed="_iogrid 451 451 /usr/bin/false 1 * /var/empty ioGrid;_iogrid 451;"
by_hand="sudo dscl . -delete /Users/_iogrid; sudo dscl . -delete /Groups/_iogrid"
untouched() { /usr/bin/stat -c '%i %z' "$state/key.pem"; }
a_secret() { echo "only root reads this" >"$MAC/secret"; belongs root "$MAC/secret"; }

# ------------------------------------------------------------------ the ways, in parts
# With Homebrew these folders belong to a person. Apple's installer starts this script as root, and
# there every program of that person can put a link that leads root somewhere else.
part_homebrew() {
for name in ln rm; do
    stand_in "$name" <<'EOF'
#!/bin/sh
echo "$ME_NOW: ${0##*/} $*" >>"$MAC/calls"
exec "/bin/${0##*/}" "$@"
EOF
done
new_mac
bin=$MAC/usr/local/bin brew=$MAC/opt/homebrew/bin
mkdir -p "$bin" "$brew"
offer 0.1.4
go root SUDO_USER=me IOGRID_PAIR_CODE=good
same "$rc" 0 "a Mac without Homebrew"
grep -q "^root: ln .* $bin/iogridd\$" "$MAC/calls" || fail "a folder of root is not the person's to write"
printf '%s\n' "$bin" "$MAC/opt/homebrew" "$brew" >>"$MAC/of-a-person"
for who in root me; do
    rm "$bin/iogridd"
    echo "an older program" >"$brew/iogridd"
    go "$who" SUDO_USER=me
    same "$rc" 0 "$who installs it on a Mac with Homebrew"
    if grep -E "^root: .*($bin|$brew)" "$MAC/calls"; then fail "$who: root does something in a folder of a person"; fi
    same "$(readlink "$bin/iogridd")" "$MAC/usr/local/iogrid/iogridd" "$who: the link to the program"
    [ ! -e "$brew/iogridd" ] || fail "$who: the older program is still there"
done
echo "passed: what belongs to a person is written by nobody else"
}

part_new() {
new_mac
offer 0.1.4
# What a person has in his folders does not run in the place of what macOS has.
mkdir "$work/theirs"
for name in stat install mkdir awk launchctl sudo; do
    printf '#!/bin/sh\necho "%s of the person" >>"$MAC/theirs"\nexit 1\n' "$name" >"$work/theirs/$name"
    chmod 755 "$work/theirs/$name"
done
first=$work/theirs:
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=tart
first=
[ ! -e "$MAC/theirs" ] || fail "it runs what the person has in his folders: $(cat "$MAC/theirs")"
same "$rc" 0 "a new Mac"
grep -q "gets ready for builds and phones by itself" "$work/out" || fail "it does not say what comes now"
same "$(sed -n '/Done\./,$p' "$work/out" | sed -n 1p)" "[iogrid] Done. This Mac is connected to ioGrid." "the first line of the end"
if grep -q '^sudo [^ ]*iogridd.new version' "$MAC/calls"; then fail "root starts the program to see which one it is"; fi
same "$(account)" "$closed" "the account and its group"
job system_org.iogrid.daemon || fail "the service is not loaded"
job system_org.iogrid.vm-host || fail "the service that starts virtual machines is not loaded"
job system_org.iogrid.tools || fail "the service that gets the tools is not loaded"
same "$(owner "$state")" _iogrid:_iogrid "owner of the state folder"
same "$(/usr/bin/stat -c %a "$state")" 700 "rights of the state folder"
same "$(owner "$public/run")" _iogrid:_iogrid "owner of the folder with the socket"
same "$(owner "$public")" 0:0 "owner of the folder that everybody sees"
same "$(cat "$public/installed-by")" 501 "who installed it"
same "$(owner "$MAC/private/var/log/iogrid/iogridd.log")" _iogrid:admin "owner of the log"
same "$(/usr/bin/stat -c %a "$MAC/private/var/log/iogrid/iogridd.log")" 640 "rights of the log"
same "$(owner "$MAC/usr/local/iogrid")" root:wheel "owner of the folder with the program"
softnet=$MAC/usr/local/libexec/iogrid/softnet
same "$(owner "$MAC/usr/local/libexec/iogrid.new/softnet")" root:451 "owner of Softnet"
same "$(/usr/bin/stat -c %a "$softnet")" 4750 "rights of Softnet"
if grep -q 'IOGRID_PAIR_CODE\|good' "$MAC/calls"; then fail "sudo writes the code into its log"; fi
python3 - "$daemons" "$MAC" <<'EOF' || fail "the service files"
import plistlib, sys
folder, mac = sys.argv[1:]
state = mac + "/private/var/iogrid"
program = mac + "/usr/local/iogrid/iogridd"
jobs = {}
for label in "org.iogrid.daemon", "org.iogrid.vm-host", "org.iogrid.tools", "org.iogrid.update":
    with open(f"{folder}/{label}.plist", "rb") as file:
        jobs[label] = job = plistlib.load(file)
    assert job.pop("Label") == label
    if label in ("org.iogrid.tools", "org.iogrid.update"):
        continue
    assert job.pop("UserName") == job.pop("GroupName") == "_iogrid"
    variables = job.pop("EnvironmentVariables")
    # Nothing in it that a person or Homebrew can write.
    path = mac + "/usr/local/libexec/iogrid:/usr/bin:/bin:/usr/sbin:/sbin"
    assert variables.pop("PATH") == path, "PATH"
    assert variables == {"HOME": state, "IOGRID_STATE_DIR": state}, variables
    assert job.pop("WorkingDirectory") == state
log = mac + "/private/var/log/iogrid/iogridd.log"
assert jobs["org.iogrid.daemon"] == {
    "ProgramArguments": [program, "run"], "RunAtLoad": True, "ThrottleInterval": 30,
    "KeepAlive": {"SuccessfulExit": False}, "ExitTimeOut": 45, "ProcessType": "Standard",
    "StandardOutPath": log, "StandardErrorPath": log}, jobs["org.iogrid.daemon"]
def for_the_service(name):
    # In a folder of root: launchd makes the socket with the rights of root.
    return {"inetdCompatibility": {"Wait": False},
            "Sockets": {"Listeners": {"SockPathName": mac + "/Library/Application Support/iogrid/" + name,
                                      "SockPathMode": 0o600,
                                      "SockPathOwner": 451, "SockPathGroup": 451}}}
assert jobs["org.iogrid.vm-host"] == {
    "ProgramArguments": [program, "vm-host"], "ProcessType": "Interactive", "SessionCreate": True,
    **for_the_service("vm.sock")}, jobs["org.iogrid.vm-host"]
# Root: no account, and nothing that could come from another one.
assert jobs["org.iogrid.tools"] == {
    "ProgramArguments": [program, "tools-host"], **for_the_service("tools.sock")}, jobs["org.iogrid.tools"]
assert jobs["org.iogrid.update"] == {
    "ProgramArguments": [mac + "/usr/local/iogrid/iogrid-update", "update-host"], "RunAtLoad": True,
    "EnvironmentVariables": {"IOGRID_STATE_DIR": state}, "WatchPaths": [state + "/update-wanted"],
    "StartInterval": 600,
    "StandardOutPath": log, "StandardErrorPath": log}, jobs["org.iogrid.update"]
EOF
[ "$updater" -ef "$MAC/usr/local/iogrid/iogridd" ] || fail "root gets new versions with another program"
within 5 test -e "$MAC/updates" || fail "the service that gets new versions does not start"
same "$(cat "$MAC/updates")" "root: iogrid-update 0.1.4" "what gets new versions"
echo "passed: a new Mac gets the account, the four services and the tools"
if grep -q "After a restart\|look into" "$work/out"; then fail "it warns of what is not so"; fi

touch "$MAC/encrypted"
echo "Traffic waits now: its memory is in use (memory_cap_pct)" >"$MAC/says"
chmod 755 "$home"
# A virtual machine that has outlived the service, and one of another account.
for uid in 451 450; do
    /bin/sleep 1000 &
    echo "$uid $MAC/usr/local/libexec/iogrid/tart.app/Contents/MacOS/tart $state" >"$MAC/procs/$!"
done
# The person has another machine's identity in his folder.
mkdir -p "$old/ios-builds"
echo "another key" >"$old/key.pem"
snapshot "$old" >"$work/before"
go other
same "$(run_with pgrep -U 451 | wc -l)" 1 "what runs in the account of the service after the update"
same "$(run_with pgrep -U 450 | wc -l)" 1 "what runs in another account"
same "$(grep "^\[iogrid\]" "$work/out" | tail -n 1)" "[iogrid] No restart is needed. If this Mac is ever restarted, log in once and ioGrid starts again." "what FileVault means"
if grep -qi "encrypt\|FileVault\|memory_cap\|provider" "$work/out"; then fail "words that nobody needs at the end: $(cat "$work/out")"; fi
same "$(grep -c "can look into" "$work/out")" 1 "open home folders"
grep -q "can look into $MAC/Users/me," "$work/out" || fail "it does not name the open home folder"
same "$rc" 0 "an update by another administrator"
same "$(cat "$public/installed-by")" 501 "who installed it, after the update"
same "$(cat "$state/key.pem")" "a new key" "the key after the update"
go me
same "$rc" 0 "an update by the person"
# The link on the PATH led to a folder. It is replaced, and nothing comes into that folder.
mkdir "$MAC/a-folder"
ln -sfn "$MAC/a-folder" "$MAC/usr/local/bin/iogridd"
go me
same "$rc" 0 "an update, and the link leads to a folder"
same "$(readlink "$MAC/usr/local/bin/iogridd")" "$MAC/usr/local/iogrid/iogridd" "the link to the program"
same "$(ls "$MAC/a-folder")" "" "what is in the folder that the link led to"
same "$(snapshot "$old")" "$(cat "$work/before")" "another identity in the folder of the person"
same "$(grep -c '^_iogrid ' "$MAC/users")" 1 "accounts after the update"
if grep -q 'sudo chown -R [^ ]* [^ ]*private' "$MAC/calls"; then fail "root gives files away in a folder that is not its own"; fi
echo "iOS builds: none: too little memory" >"$MAC/says"
go me IOGRID_IOS_RUNNER=tart
same "$rc" 0 "a Mac that cannot build"
grep -q "too little memory" "$work/out" || fail "it does not say why the Mac does not build"
if grep -q "gets ready for builds" "$work/out"; then fail "it promises a system for builds"; fi
# The program does not know that switching builds on does not help here.
echo "iOS builds: off; the install command with IOGRID_IOS_RUNNER=tart turns them on" >"$MAC/says"
echo 8 >"$MAC/small"
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "a Mac for Android phones, and a program from before"
grep -q "has 8 GB: it runs Android phones, from version 0.1.9 of the program on. This one is older" "$work/out" \
    || fail "it does not say that the program is too old for a small Mac"
if grep -q "turns them on" "$work/out"; then fail "it says how to switch on what this Mac cannot do"; fi
echo 4 >"$MAC/small"
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "a Mac that is too small"
grep -q "needs 8 GB of memory, and this Mac has 4. It is ready for sharing its network" "$work/out" || fail "it does not say that the Mac is too small"
if grep -q "turns them on" "$work/out"; then fail "it says how to switch on what this Mac cannot do"; fi
grep -q "<string>Background</string>" "$daemons/org.iogrid.daemon.plist" || fail "a Mac that cannot build has no need for speed"
echo 8 >"$MAC/small"
offer 0.1.9
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "a Mac for Android phones"
grep -q "has 8 GB: it runs Android phones. Building apps and iPhones need 16. .* To switch the phones on: iogridd connect" "$work/out" \
    || fail "it does not say what a small Mac can do: $(cat "$work/out")"
if grep -q "turns them on" "$work/out"; then fail "it says how to switch on what this Mac cannot do"; fi
grep -q "<string>Standard</string>" "$daemons/org.iogrid.daemon.plist" || fail "macOS slows down the phones of a small Mac"
rm "$MAC/small"
echo "passed: an update changes neither the machine nor who installed it"

}

# ioGrid's own AI models: the owner's yes goes into the settings, and iogridd does the rest.
part_models() {
new_mac
echo 4 >"$MAC/small"
offer 0.2.0
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off IOGRID_PROGRAMS=1
same "$rc" 1 "AI models on a Mac that is too small"
grep -q "ioGrid's AI models need 8 GB of memory, and this Mac has 4. Nothing was changed" "$work/out" || fail "it does not say why"
no_trace "AI models on a Mac that is too small"
rm "$MAC/small"
offer 0.1.9
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off IOGRID_PROGRAMS=1
same "$rc" 1 "AI models, and a program from before"
grep -q "has no AI models for a Mac. Nothing was changed" "$work/out" || fail "it does not say that the program is too old"
no_trace "AI models, and a program from before"
for memory in 8 16; do
    new_mac
    echo "$memory" >"$MAC/small"
    offer 0.2.0
    go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off IOGRID_PROGRAMS=1
    same "$rc" 0 "AI models on a Mac with $memory GB"
    gb=2
    [ "$memory" = 8 ] || gb=5
    grep -q "will take about $gb GB of this Mac's disk. They are fetched only if enough stays free after that: 40 GB, or what you have set" "$work/out" || fail "it does not say what they take"
    grep -q "It now fetches ioGrid's AI models by itself (about $gb GB)" "$work/out" || fail "it does not say what comes now"
    if grep -q "earns nothing" "$work/out"; then fail "it says that a Mac with AI models does nothing"; fi
    grep -qx 'programs = "1"' "$state/config.toml" || fail "the settings do not say it"
    grep -q "<string>Standard</string>" "$daemons/org.iogrid.daemon.plist" || fail "macOS slows down the AI models"
done
go me IOGRID_IOS_RUNNER=off IOGRID_PROGRAMS=0
same "$rc" 0 "AI models switched off"
grep -qx 'programs = "0"' "$state/config.toml" || fail "the settings do not say that they are off"
if grep -q "fetches ioGrid's AI models" "$work/out"; then fail "it promises AI models that are switched off"; fi
echo "passed: AI models of ioGrid on a Mac"
}

# The owner says yes later, in his browser. Then the third service gets the tools: iogridd
# starts this script as root, with one of three words.
part_tools() {
stand_in arch <<'EOF'
#!/bin/sh
[ "$*" = "-x86_64 /usr/bin/true" ] && [ -e "$MAC/rosetta" ]
EOF
stand_in softwareupdate <<'EOF'
#!/bin/sh
echo "softwareupdate $*" >>"$MAC/calls"
[ ! -e "$MAC/no-rosetta" ] || { echo "Installing"; echo "no connection to Apple"; exit 1; }
touch "$MAC/rosetta"
EOF
tools=$MAC/usr/local/libexec/iogrid
new_mac
offer 0.1.4
by_root vm-tools put
same "$rc" 1 "the tools on a Mac without iogrid"
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
same "$rc" 0 "a new Mac without builds"
[ ! -e "$tools" ] || fail "nobody has asked for the tools"
who=me by_root vm-tools put
same "$rc" 1 "the tools, and it is not root"
for words in vm-tools "vm-tools uninstall" "vm-tools /etc"; do
    # shellcheck disable=SC2086 # two words
    by_root $words
    same "$rc" 1 "$words"
done
if [ -e "$tools" ] || [ -s "$MAC/calls" ]; then fail "it does something without a word that it knows"; fi
the_service >"$work/service"
by_root vm-tools put
same "$rc" 0 "the tools after a yes in the browser"
same "$(/usr/bin/stat -c %a "$tools/softnet")" 4750 "rights of Softnet"
same "$(owner "$tools.new/softnet")" root:451 "owner of Softnet"
[ ! -e "$MAC/rosetta" ] || fail "nobody has asked for Rosetta"
by_root vm-tools put
same "$rc $(cat "$work/out")" "0 " "the tools are here already"
touch "$MAC/no-rosetta"
by_root vm-tools put-with-rosetta
same "$rc $(tail -n 1 "$work/out")" "1 [iogrid] Apple's Rosetta could not be installed: no connection to Apple" "no Rosetta"
rm "$MAC/no-rosetta"
by_root vm-tools put-with-rosetta
same "$rc" 0 "the tools for Android"
[ -e "$MAC/rosetta" ] || fail "no Rosetta"
by_root vm-tools put-with-rosetta
if grep -q softwareupdate "$MAC/calls"; then fail "it gets Rosetta again"; fi
# Whoever can change the folder above could let it lead to something else.
chmod 775 "$MAC/usr/local/libexec"
by_root vm-tools remove
same "$rc" 1 "a folder above the tools that others can change"
grep -q "libexec can be changed by others than root" "$work/out" || fail "it does not say why the tools stay"
[ -e "$tools/softnet" ] || fail "root has deleted in a folder that others can change"
chmod 755 "$MAC/usr/local/libexec"
by_root vm-tools remove
same "$rc" 0 "without the tools, after all was switched off"
[ ! -e "$tools" ] || fail "the tools are still here"
by_root vm-tools remove
same "$rc" 0 "there are no tools to delete"
by_root vm-tools put
same "$rc" 0 "the tools after another yes"
the_service | cmp -s - "$work/service" || fail "the tools change the services"
job system_org.iogrid.daemon || fail "the service has ended"
# With 8 GB a yes to builds does nothing, so root gets nothing for it. A yes to phones needs the same tools.
# e2e.sh does this on a real Mac.
new_mac
echo 8 >"$MAC/small"
offer 0.1.9
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=tart
same "$rc" 0 "a small Mac, and a yes to builds"
[ ! -e "$tools" ] || fail "a small Mac gets the tools for builds that it cannot run"
grep -q "This Mac has 8 GB: it runs Android phones\. Building apps and iPhones need 16\. .* To switch the phones on: iogridd connect" "$work/out" \
    || fail "it does not say what a small Mac can do"
same "$(cat "$state/config.toml")" 'ios_runner = "tart"' "what a small Mac keeps of the answer"
by_root vm-tools put-with-rosetta
same "$rc" 0 "a small Mac, and a yes to phones in the browser"
grep -q "Getting the tools for Android phones: " "$work/out" || fail "it does not say what the tools of a small Mac are for"
same "$(/usr/bin/stat -c %a "$tools/softnet")" 4750 "rights of Softnet on a small Mac"
same "$(owner "$tools.new/softnet")" root:451 "owner of Softnet on a small Mac"
echo "passed: after a yes in the browser root gets the tools, deletes them after a no, and does nothing else"
}

# A program that does not know the two services of root gets none, and keeps none.
part_two_services() {
has_two() { # <what>
    same "$rc" 0 "$1"
    job system_org.iogrid.vm-host || fail "$1: no virtual machines"
    for name in tools update; do
        if job "system_org.iogrid.$name" || [ -e "$daemons/org.iogrid.$name.plist" ]; then fail "$1: a service that its program does not know"; fi
    done
    [ ! -e "$MAC/usr/local/iogrid/iogrid-update" ] || fail "$1: a program that nobody starts"
}
new_mac
offer 0.1.6
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
has_two "a new Mac"
offer 0.1.7
go me
same "$rc" 0 "an update"
job system_org.iogrid.tools || fail "the update does not bring the service that gets the tools"
job system_org.iogrid.update || fail "the update does not bring the service that gets new versions"
offer 0.1.6
go me
has_two "back to the older program"
echo "passed: the services of root come only with a program that knows them"
}

programs=$MAC/usr/local/iogrid
payload=$programs/update/new/iogrid-component.pkg/Payload
app=$MAC/Applications/iogridd.app
fetched() { # <version> [how it is broken]: what lies there when the script starts
    offer "$@"
    mkdir -p "$payload/usr/local/iogrid/package" "$payload/Applications/iogridd.app/Contents" "$payload/../Scripts"
    install -m 755 "$work/www/latest/iogridd-darwin-arm64" "$payload/usr/local/iogrid/package/iogridd"
    echo "$1" >"$payload/Applications/iogridd.app/Contents/of"
    chmod a+w "$payload/Applications/iogridd.app/Contents/of"
    # No signature is on it, so it must not get anywhere.
    echo "of somebody else" >"$payload/../Scripts/io.iogrid.statusbar.plist"
    echo "{}" >"$programs/update/journal"
}
# The service of root has got a new version, and puts it in with the script that this carries.
part_by_itself() {
update_job() { cat "$MAC/jobs/system_org.iogrid.update"; }
new_mac
offer 0.1.7
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
same "$rc" 0 "a new Mac"
mkdir -p "$app/Contents"
echo 0.1.7 >"$app/Contents/of"
echo "signs results" >"$state/signing.key"
snapshot "$state" >"$work/before"
the_service >"$work/service"
fetched 0.1.8 broken
job_before=$(update_job)
who=me by_root update "$payload"
same "$rc" 1 "an update, and it is not root"
by_root update "$MAC/nothing"
same "$rc" 1 "an update without a new version"
the_service | cmp -s - "$work/service" || fail "it does something without a new version"

# The new one does not come up. The job that has started this is still there, with its files.
by_root update "$payload"
same "$rc" 3 "an update to a program that does not come up"
same "$("$programs/iogridd" version)" "iogridd 0.1.7 (test)" "the program after going back"
same "$(snapshot "$state")" "$(cat "$work/before")" "the state folder after going back"
the_service | cmp -s - "$work/service" || fail "other services after going back"
job system_org.iogrid.daemon || fail "the service does not run after going back"
same "$(cat "$app/Contents/of")" 0.1.7 "the icon after going back"
grep -q "launchctl boot.* system/org.iogrid.update\|org.iogrid.update.plist" "$MAC/calls" \
    && fail "it stops the service that has started it"
[ -e "$programs/update/journal" ] || fail "it touches what that service has noted"

# The next one works. Nobody is asked, nothing is switched on, and it says so.
fetched 0.1.9
by_root update "$payload"
same "$rc" 0 "an update by itself"
same "$("$programs/iogridd" version)" "iogridd 0.1.9 (test)" "the program"
same "$("$updater" version)" "iogridd 0.1.7 (test)" "what gets new versions, until the new one has proved itself"
same "$(update_job)" "$job_before" "the service that gets new versions, meanwhile"
same "$(cat "$state/key.pem")" "a new key" "the key after the update"
same "$(cat "$state/config.toml")" 'ios_runner = "off"' "the settings after the update"
same "$(cat "$public/installed-by")" 501 "who installed it, after the update"
same "$(cat "$app/Contents/of")" 0.1.9 "the icon"
grep -q "launchctl kickstart -k gui/.*/io.iogrid.statusbar" "$MAC/calls" || fail "the old icon still shows"
# An administrator can put anything into /Applications without a password.
! grep "^$MAC/Applications/" "$MAC/owners" || fail "root takes over what somebody has put into /Applications"
grep -q "/iogridd.app.root:wheel\$" "$MAC/owners" || fail "the icon is not root's"
[ -e "$programs/update/journal" ] || fail "it touches what the other service has noted"

# By hand meanwhile: not two at a time. After that one by hand counts, and forgets the rest.
offer 0.1.10
/bin/sleep 1000 &
other=$!
echo "$other" >"$MAC/jobs/system_org.iogrid.update"
the_service >"$work/service"
go me
same "$rc" 1 "the command while an update runs"
grep -q "is updating itself right now. Nothing was changed" "$work/out" || fail "it does not say why"
the_service | cmp -s - "$work/service" || fail "it changes something while an update runs"
kill "$other"
wait "$other" || true
# It begins while the command asks and fetches: that of root goes on.
rm "$programs/update/journal"
/bin/sh -c 'trap "echo {} >\"$1/journal\"; exit" TERM; while :; do /bin/sleep 0.1; done' job "$programs/update" &
other=$!
echo "$other" >"$MAC/jobs/system_org.iogrid.update"
/bin/sleep 1000 &
script=$!
echo "0 $programs/update/install.sh $state" >"$MAC/procs/$script"
: >"$MAC/updates"
go me
same "$rc" 1 "the command when an update has just begun"
grep -q "is updating itself right now. Nothing was changed" "$work/out" || fail "it does not say why"
same "$("$programs/iogridd" version)" "iogridd 0.1.9 (test)" "the program, when an update has just begun"
job system_org.iogrid.daemon || fail "iogridd does not run any more"
! kill -0 "$script" 2>/dev/null || fail "two installers at a time"
job system_org.iogrid.update || fail "nobody ends what has begun"
same "$(cat "$MAC/updates")" "root: iogrid-update 0.1.7" "who ends what has begun"
go me
same "$rc" 0 "the command after an update that broke off"
[ ! -e "$programs/update" ] || fail "what is noted of the versions before is still there"
[ "$updater" -ef "$programs/iogridd" ] || fail "root gets new versions with another program"
offer 0.1.11 broken
go me
same "$rc" 3 "the command, and the program does not come up"
[ "$updater" -ef "$programs/iogridd" ] || fail "going back leaves the program of root behind"
job system_org.iogrid.update || fail "after going back nothing gets new versions"

# Somebody is quicker, and puts a folder there. The new version works without the icon.
stand_in rm <<'EOF'
#!/bin/sh
/bin/rm "$@" || exit
for last in "$@"; do :; done
[ "$last" != "$MAC/Applications/iogridd.app" ] || /bin/mkdir "$last"
EOF
fetched 0.1.12
: >"$MAC/calls"
by_root update "$payload"
same "$rc" 0 "an update when somebody is quicker with the icon"
grep -q "The icon at the top of the screen is not the new one" "$work/out" || fail "it does not say that the icon is missing"
! grep -q "launchctl kickstart -k gui/" "$MAC/calls" || fail "it starts an icon that is not there"
echo "passed: a new version comes without a person, and goes when it does not come up"
}

# A Mac that was set up in the Terminal has no icon. A new version that comes by itself brings it, once.
part_icon() {
icon=$home/Library/LaunchAgents/io.iogrid.statusbar.plist
runs=$MAC/jobs/gui_501_io.iogrid.statusbar
has_no_icon() {
    for path in "$app" "$icon" "$runs"; do [ ! -e "$path" ] || fail "$1: $path is there"; done
}
a_mac() { # one that has never had the icon
    new_mac
    mkdir -p "$MAC/Applications"
    offer 0.1.7
    go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
    same "$rc" 0 "a new Mac"
    has_no_icon "a Mac that was set up in the Terminal"
}
updated() { # <version> <what this is>
    fetched "$1"
    by_root update "$payload"
    same "$rc" 0 "$2"
    same "$("$programs/iogridd" version)" "iogridd $1 (test)" "$2: the program"
}
a_mac
updated 0.1.8 "the first update"
same "$(cat "$app/Contents/of")" 0.1.8 "the icon that the first update brings"
[ -e "$runs" ] || fail "the icon does not start in the session of the person"
sed "s|__USER_HOME__|$home|g" "$here/../macos/launchagents/io.iogrid.statusbar.plist" | cmp - "$icon" || fail "not the file of the package (macos/launchagents), with the home folder of the person"
case "$(ls -l "$app/Contents/of")" in -rw-r--r--*) ;; *) fail "others can write to the icon" ;; esac
! grep -q "<string>[^<]*__USER_HOME__" "$icon" || fail "nobody has filled in the home folder"
grep -q "^sudo -u me -H -- tee $icon" "$MAC/calls" || fail "root writes into the folder of the person"
grep -q "^sudo -u me -H -- launchctl bootstrap gui/501 $icon" "$MAC/calls" || fail "root starts the icon"
grep -q "/iogridd.app.root:wheel\$" "$MAC/owners" || fail "the icon is not root's"
updated 0.1.9 "the second update"
same "$(cat "$app/Contents/of")" 0.1.9 "the icon after the second update"
# He throws the app away, and later its file for launchd too.
rm -r "$app"
updated 0.1.10 "an update after the app was thrown away"
[ ! -e "$app" ] || fail "the app comes back"
rm "$icon" "$runs"
updated 0.1.11 "an update after all of it was thrown away"
has_no_icon "all of it was thrown away"

# Nobody is signed in at the screen: it is there at the next login.
a_mac
touch "$MAC/nobody"
updated 0.1.8 "an update while nobody is signed in"
[ -e "$icon" ] || fail "nothing starts the icon at the next login"
grep -q "appears at the next login" "$work/out" || fail "it does not say when the icon appears"

# A version before this one had brought it, which nobody has noted, and he has thrown the app away.
a_mac
echo "of an older version" >"$icon"
updated 0.1.8 "an update of a Mac that has had the icon"
[ ! -e "$app" ] || fail "the app comes back to somebody who has thrown it away"
same "$(cat "$icon")" "of an older version" "the file for launchd"
rm "$icon"
updated 0.1.9 "one more"
has_no_icon "an older version had brought it, and he has thrown all of it away"

# Nobody knows who has installed it: no icon, and all else works.
a_mac
echo 777 >"$public/installed-by"
updated 0.1.8 "an update of a Mac whose person is gone"
has_no_icon "there is no person"
echo 501 >"$public/installed-by"
updated 0.1.9 "the next update"
[ -e "$runs" ] || fail "the icon does not come with the next update"

# By hand in the Terminal it never comes, and one that does not come up brings none.
a_mac
offer 0.1.8
go me
same "$rc" 0 "an update by hand"
has_no_icon "an update by hand"
fetched 0.1.9 broken
by_root update "$payload"
same "$rc" 3 "an update to a program that does not come up"
has_no_icon "going back"

# The script of the package does it with the same lines.
a_mac
for_person=me by_root icon "$here/../macos/launchagents/io.iogrid.statusbar.plist"
same "$rc" 0 "the icon of the package"
[ -e "$runs" ] || fail "the icon of the package does not start"
rm "$icon" "$runs"
updated 0.1.8 "an update after the icon of the package was thrown away"
has_no_icon "the package had brought it, and he has thrown it away"
echo "passed: the icon comes with an update, once, and only with what has our signature"
}

# An update that fails: all is as it was.
part_back() {
a_service
echo "a token" >"$state/bearer.txt"
echo "signs results" >"$state/signing.key"
snapshot "$state" >"$work/before"
go me
same "$rc" 3 "an update to a program that does not come up"
same "$(snapshot "$state")" "$(cat "$work/before")" "the state folder after going back"
for file in key.pem signing.key; do
    same "$(owner "$state/$file")" _iogrid:_iogrid "owner of $file after going back"
    same "$(/usr/bin/stat -c %a "$state/$file")" 600 "rights of $file after going back"
done
# The service files come back, and where there were none, none comes.
the_service >"$work/service"
go me
same "$rc" 3 "going back once more"
the_service | cmp -s - "$work/service" || fail "another service file has come back"
job system_org.iogrid.daemon || fail "the service does not run after going back"
# The service makes its first key for the results while the update runs. That one stays.
a_service
[ ! -e "$state/signing.key" ] || fail "there is a key for the results already"
go me
same "$rc" 3 "an update that fails and leaves a first key"
same "$(cat "$state/signing.key")" new "the key that was made meanwhile"
[ ! -e "$state/wg.key" ] || fail "something else of the new program is left"
new_mac
offer 0.1.5 broken
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
same "$rc" 3 "a first installation, and the program does not come up"
no_trace "a first installation, and the program does not come up"
echo "passed: an update that fails leaves the service as it was"
}

part_half() {
a_service
# The key does not come back whole. Then none takes the place of the one that is there.
echo 4 >"$MAC/half"
go me
same "$rc" 3 "a way back that breaks off"
same "$(cat "$state/key.pem")" changed "the key after a way back that broke off"
by_hand=$(sed -n 's/.*could not be put back.* Copy them: //p' "$work/out")
[ -n "$by_hand" ] || fail "it does not say what to do"
rm "$MAC/half"
ME_NOW=me run_with bash -c "$by_hand"
root_writes_nothing "what it says is to be done by hand"
same "$(cat "$state/key.pem")" "a new key" "the key after what it says was done"
# The new program has emptied the key, and then nothing comes back.
a_service
offer 0.1.5 empty
echo 0 >"$MAC/half"
go me
same "$rc" 3 "a way back on which nothing comes"
grep -q "could not be put back" "$work/out" || fail "it does not say that the key is gone"
echo "passed: when a way back breaks off, it says what is to be done"
}

part_quiet() {
# What did not change is not written again: the same file, with the same times.
a_service
offer 0.1.5 quiet
touched=$(untouched)
go me IOGRID_IOS_RUNNER=native
same "$rc" 3 "a program that ends at once"
same "$(untouched)" "$touched" "the file with the key"
if grep '^sudo sh .* cmp ' "$MAC/calls"; then fail "root opens the files of the service"; fi
offer 0.1.6
go me
same "$rc" 0 "an update after one that failed"
same "$(cat "$state/config.toml")" 'ios_runner = "off"' "the settings after going back"
# A link is not the file that was saved, whatever it leads to.
a_service
mv "$state/cert.pem" "$MAC/elsewhere"
ln -s "$MAC/elsewhere" "$state/cert.pem"
go me
same "$rc" 3 "an update with a link"
[ ! -L "$state/cert.pem" ] || fail "a link counts as the file that was saved"
same "$(cat "$state/cert.pem")" "a certificate" "the certificate after going back"
# More than a pipe holds.
a_service
head -c 300000 /dev/zero | tr '\0' k >"$state/key.pem"
echo "the key for the results" >"$state/signing.key"
snapshot "$state" >"$work/before"
go me
same "$rc" 3 "an update with a large file"
same "$(snapshot "$state")" "$(cat "$work/before")" "the state folder with a large file"
if grep -i "cat: .*broken pipe" "$work/out"; then fail "it stops reading before the end"; fi
echo "passed: an update that fails leaves the identity as it was"

}

# Whoever was in the account of the service has left a link to a file of root, and hopes
# that root reads it for him.
part_links() {
for link in "ln -s" ln; do
    a_service
    a_secret
    $link "$MAC/secret" "$state/wg.key"
    go me
    same "$rc" 1 "$link, and an update"
    grep -q "$state/wg.key could not be saved.*_iogrid cannot read it" "$work/out" || fail "it does not name the file"
    [ "$state/wg.key" -ef "$MAC/secret" ] || fail "$link: root has read its file for the account of the service"
    same "$(cat "$state/key.pem")" "a new key" "the key beside a link"
    job system_org.iogrid.daemon || fail "the service does not run any more"
done
# And something that never ends when somebody reads it.
a_service
mkfifo "$state/paused"
go me
same "$rc" 1 "a pipe in the folder of the service"
# A file of root, and what the installer says is to be done then.
a_service
echo "since today" >"$state/paused"
belongs root "$state/paused"
offer 0.1.6
go me
same "$rc" 1 "a file of root in the folder of the service"
by_hand=$(sed -n 's/.*give the file to the service and run this again: //p' "$work/out")
case "$by_hand" in "sudo chown -h _iogrid "*) ;; *) fail "it does not say what to do, or follows a link: $by_hand" ;; esac
ME_NOW=me run_with bash -c "$by_hand"
go me
same "$rc" 0 "an update after what it says was done"
same "$(cat "$state/paused")" "since today" "a file that was root's"
a_service
touch "$MAC/full"
go me
same "$rc" 1 "no space for the copy"
grep -q "Root cannot write the copy in " "$work/out" || fail "it does not say that the disk is full"
echo "passed: root reads nothing for the account of the service"
}

# A phone or a build runs here for a customer, and a new program would end it.
part_customers() {
says() { grep -qF -- "$1" "$work/out" || fail "it does not say: $1"; }
new_mac
offer 0.1.4
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
[ ! -e "$MAC/asked" ] || fail "a new Mac is asked for customers"
offer 0.1.5
printf '%s\n' "an iOS build since 14:05, a phone since 14:10" "a phone since 14:10" >"$MAC/here"
go me
same "$rc" 0 "it waits for the end"
says "This Mac works for customers right now: an iOS build since 14:05, a phone since 14:10. This waits until nothing of it runs, for up to 60 minutes. Nothing new begins here meanwhile. A phone tells its user and closes within some minutes, and everything else goes on to its end."
says "IOGRID_WAIT=0 in front of 'sh'. That cuts all of that, and what is not saved or finished is lost for them."
says "Still running for customers: a phone since 14:10."
says "Nothing runs for a customer any more. The installation goes on."
same "$(cat "$MAC/here")" "" "what still ran when it stopped the old program"
same "$(sort -u "$MAC/asked")" me "who asks"

# It does not end in time. All is as it was, and the program has gone on.
snapshot "$state" >"$work/before"
ran=$(ls "$MAC/procs")
for _ in $(seq 20); do echo "a phone since 14:10"; done >"$MAC/here"
offer 0.1.6
go me IOGRID_WAIT=1 IOGRID_IOS_RUNNER=tart
same "$rc" 1 "it does not end in time"
says "This has waited for 1 min, and this Mac still works for customers: a phone since 14:10. Nothing was changed."
same "$(ls "$MAC/procs")" "$ran" "the program after a wait for nothing"
same "$(snapshot "$state")" "$(cat "$work/before")" "the state folder after a wait for nothing"
same "$("$MAC/usr/local/iogrid/iogridd" version)" "iogridd 0.1.5 (test)" "the program after a wait for nothing"

# The package has nobody at a keyboard. Its script asks first who is here, for a window.
its_program=$work/www/latest/iogridd-darwin-arm64
chmod 755 "$its_program"
for_person=me by_root customers
same "$rc $(sed -n 1p "$work/out")" "0 This Mac works for customers right now: a phone since 14:10." "what the package hears"
says "goes on by itself when nothing of it runs any more. Nothing new begins here meanwhile. A phone tells its user and closes within some minutes"
says "Not to wait cuts all of that, and what is not saved or finished is lost for them."
rm "$MAC/here"
for_person=me by_root customers
same "$rc $(cat "$work/out")" "0 " "what the package hears when nobody is here"

# An older program only says how many there are. The owner has said that it must not wait.
touch "$MAC/older"
printf '%s\n' "iOS builds: building (2 at the moment); no more now" >"$MAC/here"
for_person=me by_root customers
same "$rc $(sed -n 1p "$work/out")" "0 This Mac works for customers right now: builds or phones (2)." "what the package hears from an older program"
says "The program that runs can still take something new meanwhile."
! grep -q "tells its user" "$work/out" || fail "an older program tells nobody, and it says so"
its_program=
echo "Android phones: in use (1 at the moment)" >"$MAC/here"
go me IOGRID_WAIT=0
same "$rc" 0 "it does not wait"
says "This cuts what runs on this Mac for customers: phones (1)."
same "$("$MAC/usr/local/iogrid/iogridd" version)" "iogridd 0.1.6 (test)" "the program that does not wait"
echo "passed: nobody cuts a customer without a word"
}

part_person() {
# The same in the folder of the person.
old_mac
a_secret
ln -s "$MAC/secret" "$old/wg.key"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 1 "a link in the folder of the person"
no_trace "a link in the folder of the person"
# 0.1.3 that was once started with sudo: the files in the folder of the person are root's.
old_mac
belongs root "$old/key.pem" "$old/cert.pem" "$old/bearer.txt"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 1 "files of root in the folder of the person"
no_trace "files of root in the folder of the person"
job gui_501_org.iogrid.daemon || fail "the old program does not run any more"
grep -q "with -rw and then a 1, give them to me" "$work/out" || fail "it does not warn of a second name"
by_hand=$(sed -n 's/.*then run this again: //p' "$work/out")
same "$(echo "$by_hand" | tr ' ' '\n' | LC_ALL=C sort | tr '\n' ' ')" \
    "'$old/bearer.txt' '$old/cert.pem' '$old/key.pem' -h chown me sudo " "what is to be done"
ME_NOW=me run_with bash -c "$by_hand"
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "after what it says was done"
same "$(cat "$state/key.pem")" "old key.pem" "the key that was root's"
# And the folder is root's too: closed, or so that the person can only read in it.
for rights in 700 555; do
    old_mac
    [ "$rights" != 700 ] || echo "root $old" >>"$MAC/closed"
    chmod "$rights" "$old"
    offer 0.1.4
    go me IOGRID_IOS_RUNNER=off
    same "$rc" 1 "a folder of root in the home folder, rights $rights"
    by_hand=$(sed -n 's/.*then run this again: //p' "$work/out")
    case "$by_hand " in "sudo chown -h me '$old' "*) ;; *) fail "it does not name the folder, rights $rights: $by_hand" ;; esac
    ME_NOW=me run_with bash -c "$by_hand"
    go me IOGRID_IOS_RUNNER=off
    same "$rc" 0 "after what it says was done, rights $rights"
    same "$(cd "$old" && echo *)" "id_ed25519 tunnel.sh" "what is left there, rights $rights"
done
# In the folder of the service is a key already, without a certificate. A person cannot see it.
old_mac
mkdir -m 700 "$state"
echo "another key" >"$state/key.pem"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 1 "a key in the folder of the service"
grep -q "$state holds other files" "$work/out" || fail "it does not say that the folder of the service is in use"
same "$(cat "$state/key.pem")" "another key" "the key that was there"
same "$(snapshot "$old")" "$(cat "$work/before")" "the machine that did not move"
echo "passed: files of root in the folder of the person stay, and it says what is to be done"
}

part_roots() {
# The folder of the person is a link to one that only root can change.
old_mac
mkdir -p "$MAC/var"
mv "$old" "$MAC/var/roots"
ln -s "$MAC/var/roots" "$old"
belongs root "$MAC/var/roots"/*.*
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 1 "a link of the person to a folder of root"
grep -q "me cannot read and delete all of it" "$work/out" || fail "a link of the person to a folder of root: another reason"
no_trace "a link of the person to a folder of root"
# The folder of root is a link to one of the person, and there is a link to a file of root.
new_mac
mkdir -p "$MAC/var/root" "$MAC/hand"
echo "$MAC/hand" >>"$MAC/of-a-person"
ln -s "$MAC/hand" "$MAC/var/root/.iogrid"
echo 'coordinator_url = "https://api.iogrid.org"' >"$MAC/hand/config.toml"
for file in key.pem cert.pem; do echo "its $file" >"$MAC/hand/$file"; done
a_secret
ln -s "$MAC/secret" "$MAC/hand/wg.key"
/bin/sleep 1000 &
echo "0 $MAC/opt/iogridd $MAC/var/root/.iogrid" >"$MAC/procs/$!"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off IOGRID_VPN=0
same "$rc" 1 "a link of root to a folder of the person"
grep -q "me cannot read and delete all of it" "$work/out" || fail "a link of root to a folder of the person: another reason"
no_trace "a link of root to a folder of the person"
# A program that root has started, with a folder that only root can change.
new_mac
roots=$MAC/var/root/.iogrid
mkdir -p "$roots"
chmod 700 "$roots"
echo 'coordinator_url = "https://api.iogrid.org"' >"$roots/config.toml"
for file in key.pem cert.pem; do echo "root's $file" >"$roots/$file"; done
belongs root "$roots"/*
/bin/sleep 1000 &
echo "0 $MAC/opt/iogridd $roots" >"$MAC/procs/$!"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "a program that root has started"
same "$(cat "$state/key.pem")" "root's key.pem" "the key of a program that root has started"
[ ! -e "$roots/key.pem" ] || fail "the machine is in two places"
# The same folder, but a program of the person names it.
new_mac
mkdir -p "$roots"
chmod 700 "$roots"
echo 'coordinator_url = "https://api.iogrid.org"' >"$roots/config.toml"
for file in key.pem cert.pem; do echo "root's $file" >"$roots/$file"; done
belongs root "$roots"/*
/bin/sleep 1000 &
echo "501 $home/iogridd $roots" >"$MAC/procs/$!"
go me IOGRID_IOS_RUNNER=off
same "$rc" 1 "a folder of root that a program of the person names"
grep -q "me cannot read and delete all of it" "$work/out" || fail "a folder of root that a program of the person names: another reason"
no_trace "a folder of root that a program of the person names"
# A program of root names it, but by a link of the person, who can let it lead elsewhere.
new_mac
mkdir -p "$roots"
chmod 700 "$roots"
echo 'coordinator_url = "https://api.iogrid.org"' >"$roots/config.toml"
for file in key.pem cert.pem; do echo "root's $file" >"$roots/$file"; done
belongs root "$roots"/*
ln -s "$roots" "$home/link"
/bin/sleep 1000 &
echo "0 $MAC/opt/iogridd $home/link" >"$MAC/procs/$!"
go me IOGRID_IOS_RUNNER=off
same "$rc" 1 "a link of the person that a program of root names"
grep -q "me cannot read and delete all of it" "$work/out" || fail "a link of the person that a program of root names: another reason"
no_trace "a link of the person that a program of root names"
# The service has had its folder in another place. It reads there itself.
a_service
mv "$state" "$MAC/before"
sed -i "s|>$state<|>$MAC/before<|" "$daemons/org.iogrid.daemon.plist"
printf '%s\t_iogrid:_iogrid\n' "$MAC/before" >>"$MAC/owners"
echo "$MAC/before" >"$MAC/of-the-service"
belongs _iogrid "$MAC/before"/*
sed -i "s|$state\$|$MAC/before|" "$MAC"/procs/*
offer 0.1.6
go me "IOGRID_STATE_DIR=$MAC/after"
same "$rc" 0 "a service that gets another folder"
same "$(cat "$MAC/after/key.pem")" "a new key" "the key in the other folder of the service"
echo "passed: root reads nothing for another account"

}

part_failed() {
new_mac
offer 0.1.4 broken
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=tart
same "$rc" 3 "a program that does not come up"
grep -qx '12:42:34 UTC ERROR it says "no", why: too hot, tries: 3' "$work/out" || fail "nobody can read its log"
no_trace "a program that does not come up"
[ ! -e "$MAC/usr/local/iogrid/iogridd" ] || fail "the program is still there"
offer 0.1.4
echo 0000 >"$work/www/latest/iogridd-darwin-arm64.sha256"
go me IOGRID_PAIR_CODE=good
same "$rc" 2 "a wrong checksum"
grep -q "The checksum is wrong" "$work/out" || fail "it does not say that the checksum is wrong"
offer 0.1.4
touch "$MAC/swap"
go me IOGRID_PAIR_CODE=good
same "$rc" 2 "another program after the check"
grep -q "not the one that was checked" "$work/out" || fail "it does not say that the program is another one"
same "$(cat "$MAC/copied")" 600 "the rights of a copy that is not checked yet"
rm "$MAC/swap"
touch "$MAC/swap-both"
go me IOGRID_PAIR_CODE=good
same "$rc" 2 "another program with a checksum of its own"
rm "$MAC/swap-both"
no_trace "a program that is not the right one"
[ ! -e "$MAC/usr/local/iogrid/iogridd" ] || fail "it installs a program that is not the right one"
touch "$MAC/no-account"
go me IOGRID_PAIR_CODE=good
same "$rc" 1 "macOS makes no account"
no_trace "macOS makes no account"
echo "passed: nothing stays of an installation that failed"

}

part_move() {
for name in io.iogrid.daemon org.iogrid.daemon; do
    old_mac $name
    offer 0.1.4
    echo "a line of before" >>"$home/Library/Logs/iogrid/iogridd.log"
    go me IOGRID_IOS_RUNNER=off
    same "$rc" 0 "a Mac with 0.1.3, $name"
    grep -q "a line of before" "$home/Library/Logs/iogrid/iogridd.log" || fail "the log of 0.1.3 is gone"
    grep -q "The one until now stays: $home/Library/Logs/iogrid/iogridd.log\." "$work/out" || fail "it does not say where the log of 0.1.3 is"
    for file in key.pem cert.pem bearer.txt signing.key; do
        same "$(cat "$state/$file")" "old $file" "$file in the new folder"
        same "$(owner "$state/$file")" _iogrid:_iogrid "owner of $file"
        same "$(/usr/bin/stat -c %a "$state/$file")" 600 "rights of $file"
    done
    [ ! -e "$old/ios-builds" ] || fail "the builds of 0.1.3 are still there"
    same "$(ls "$home/.tart/vms")" mine "the virtual machines of the person"
    [ ! -e "$agent" ] || fail "the agent of the person is still there"
    if job "gui_501_$name"; then fail "the agent of the person is still loaded"; fi
    job system_org.iogrid.daemon || fail "the service is not loaded"
    same "$(cd "$old" && find . -type f | sort | tr '\n' ' ')" "./id_ed25519 ./tunnel.sh " "what is left in the folder of the person"
    same "$(cat "$old/id_ed25519")" "old id_ed25519" "a file of somebody else"
    for file in id_ed25519 tunnel.sh; do [ ! -e "$state/$file" ] || fail "$file was copied"; done
done
echo "passed: the machine moves out of the person's account, and other files stay"

# The folder of the person leads to the one of the service. Nothing goes from there.
a_service
offer 0.1.6
ln -s "$state" "$old"
go me
same "$rc" 0 "an update when the old folder leads to the new one"
same "$(cat "$state/key.pem" "$state/cert.pem")" "a new key
a certificate" "the identity when the old folder leads to the new one"
if grep -q "Not all that" "$work/out"; then fail "it takes the state folder for an old one"; fi
go me
same "$rc" 0 "one more update"
echo "passed: a link in the home folder does not cost the machine its identity"

}

part_closed() {
# The same machine is still in the folder of the person, and he may only read there.
a_service
offer 0.1.6
mkdir "$old"
cp "$state/key.pem" "$old/key.pem"
chmod 555 "$old"
go me
same "$rc" 0 "an update when the old folder is closed"
grep -q "Not all that the older version left in $old could be deleted" "$work/out" || fail "it does not say what stays"
chmod 755 "$old"
go me
same "$rc" 0 "an update when the old folder is open again"
[ ! -e "$old" ] || fail "the machine is still in the folder of the person"
echo "passed: it says what it cannot delete"

# The Mac loses its power in the middle of the move, and the command runs again.
for cut in before after; do
    old_mac
    offer 0.1.4
    echo "$cut" >"$MAC/cut"
    go me IOGRID_IOS_RUNNER=off
    same "$rc" 137 "a move that is cut $cut the key"
    rm "$MAC/cut"
    go me IOGRID_IOS_RUNNER=off
    same "$rc" 0 "after a move that was cut $cut the key"
    for file in key.pem cert.pem bearer.txt signing.key; do
        same "$(cat "$state/$file")" "old $file" "$file after a move that was cut $cut the key"
    done
    same "$(cat "$old"/key.pem "$old"/bearer.txt 2>/dev/null)" "" "what is left of a move that was cut $cut the key"
done
echo "passed: a move that is cut goes on"

}

part_older() {
old_mac
offer 0.1.4 broken
go me IOGRID_IOS_RUNNER=tart
same "$rc" 3 "a Mac with 0.1.3, and the new program does not come up"
no_trace "after going back"
same "$(snapshot "$old")" "$(cat "$work/before")" "the folder of the person"
cmp "$agent" "$work/agent" || fail "the service file of the person"
job gui_501_org.iogrid.daemon || fail "the old program does not run again"
same "$("$MAC/usr/local/iogrid/iogridd" version)" "iogridd 0.1.3 (test)" "the program after going back"
echo "passed: when it breaks off half way, the old one runs as before"

}

part_log() {
# The service has had its log in another place. That log stays, and the installer says so once.
a_service
log=$MAC/private/var/log/iogrid
before=$MAC/Library/Logs/iogrid/iogridd.log
mkdir -p "$(dirname "$before")"
mv "$log/iogridd.log" "$before"
rmdir "$log"
echo "a line of before" >>"$before"
sed -i "s|>$log/iogridd.log<|>$before<|" "$daemons/org.iogrid.daemon.plist"
go me
same "$rc" 3 "an update with another log that does not come up"
[ ! -e "$log" ] || fail "the new folder for the log is still there after going back"
grep -q "a line of before" "$before" || fail "the older log is gone after going back"
if grep -q "The one until now stays" "$work/out"; then fail "it names a new log after going back"; fi
offer 0.1.6
go me
same "$rc" 0 "an update of a service with another log"
grep -q "The log is $log/iogridd.log from now on. The one until now stays: $before\." "$work/out" || fail "it does not say where the older log is"
grep -q "a line of before" "$before" || fail "the older log is gone"
[ -f "$log/iogridd.log" ] || fail "there is no new log"
go me
same "$rc" 0 "one more update of a service that had another log"
if grep -q "The one until now stays" "$work/out"; then fail "it names the older log again"; fi
# A log that is there before the first installation is no part of one that fails.
new_mac
mkdir -p "$log"
echo "a line of before" >"$log/iogridd.log"
offer 0.1.4 broken
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
same "$rc" 3 "a first installation where a log is already"
grep -q "a line of before" "$log/iogridd.log" || fail "a log that was there is gone"
echo "passed: an older log stays, and it says where"

}

part_begun() {
# Somebody has begun by hand: account, folder and an image are there.
old_mac
mkdir -p "$state/tart/vms/image"
echo "_iogrid 455 20 /usr/bin/false" >>"$MAC/users"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "an account and a folder that are there"
same "$(grep '^_iogrid ' "$MAC/users" "$MAC/groups" | cut -d: -f2 | tr '\n' ' ')" "_iogrid 455 455 /usr/bin/false _iogrid 455 " "the account"
[ -d "$state/tart/vms/image" ] || fail "the image is gone"
echo "passed: a half made account is finished, and an image stays"

# Its builds run without a virtual machine, and now in another account.
old_mac
echo 'ios_runner = "native"' >>"$old/config.toml"
offer 0.1.4
go me
same "$rc" 0 "a Mac that builds without virtual machines"
grep -q "none of the certificates in your keychain" "$work/out" || fail "it does not say what a native build lacks"

for account in "_iogrid 503 20 /bin/zsh" "_iogrid 460 460 /bin/zsh" "_iogrid 300 300 /usr/bin/false" \
    "_iogrid 460 460 /usr/bin/false administrator"; do
    old_mac
    echo "${account% administrator}" >>"$MAC/users"
    case "$account" in *administrator) echo "admin 80 _iogrid" >>"$MAC/groups" ;; esac
    offer 0.1.4
    cp "$MAC/users" "$work/users"
    go me IOGRID_IOS_RUNNER=off
    same "$rc" 1 "a foreign account: $account"
    grep -q "is not the one of iogrid" "$work/out" || fail "it does not say why"
    cmp "$MAC/users" "$work/users" || fail "it changed a foreign account"
    same "$(snapshot "$old")" "$(cat "$work/before")" "the folder of the person"
done
}

part_rights() {
# A Mac on which root may not write the number of an account, and not delete one.
new_mac
touch "$MAC/no-right"
offer 0.1.4 broken
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=tart
same "$rc" 3 "a program that does not come up"
grep -qF "$by_hand" "$work/out" || fail "it does not say how the account goes"
same "$(account)" "$closed" "the account that stays, with its group"
for path in "$state" "$public" "$daemons"/* "$MAC/usr/local/libexec/iogrid" "$MAC/usr/local/iogrid/iogridd"; do
    [ ! -e "$path" ] || fail "$path is still there"
done
offer 0.1.4
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=tart
same "$rc" 0 "the next try, in the account that is there"
same "$(account)" "$closed" "the account"
if grep -qF "one for a person" "$work/out"; then fail "it complains about a good number"; fi
new_mac
touch "$MAC/no-right" "$MAC/says-no"
go me IOGRID_PAIR_CODE=good
same "$rc" 0 "a new Mac that refuses the number and has it"
same "$(account)" "$closed" "the account"
echo "passed: an account gets the number of a service, also where nobody can change it"

# It is an account only when it has its number, and that is the last thing it gets.
same "$(grep -F 'dscl . -create /Users/_iogrid' "$MAC/calls" | grep -v '^sudo' | tail -n 1)" \
    "dscl . -create /Users/_iogrid UniqueID 451" "the last thing that the account gets"

# macOS gives it no number. Nothing goes on, and what macOS keeps does no harm to the next try.
new_mac
touch "$MAC/no-right" "$MAC/no-number"
go me IOGRID_PAIR_CODE=good
same "$rc" 1 "an account without a number"
grep -qF "(the number 451 and a group of its own): <dscl_cmd> DS Error: -14120 (eDSPermissionError)" "$work/out" \
    || fail "it does not say what macOS said"
grep -qF "$by_hand" "$work/out" || fail "it does not say how the account goes"
[ ! -e "$state" ] || fail "it made a folder for this account"
same "$(account)" "_iogrid - 451 /usr/bin/false 1 * /var/empty ioGrid;_iogrid 451;" "what macOS keeps"
rm "$MAC/no-number"
go me IOGRID_PAIR_CODE=good
same "$rc" 0 "the next try"
same "$(account)" "$closed" "the account of the next try"

# All numbers of services are in use.
new_mac
for number in $(seq 451 499); do echo "_other$number $number $number /usr/bin/false" >>"$MAC/users"; done
go me IOGRID_PAIR_CODE=good
same "$rc" 1 "no free number"
grep -qF "no free number" "$work/out" || fail "it does not say what is missing"
no_trace "no free number"

# An account with the number of a person, which nobody can change or delete.
new_mac
touch "$MAC/no-right"
echo "_iogrid 503 503 /usr/bin/false 1 * /var/empty ioGrid" >>"$MAC/users"
echo "_iogrid 503" >>"$MAC/groups"
go me IOGRID_PAIR_CODE=good
same "$rc" 1 "an account with the number of a person"
grep -qF "with the number 503, which is one for a person" "$work/out" || fail "it does not say what is wrong with it"
grep -qF "$by_hand" "$work/out" || fail "it does not say how it goes"
[ ! -e "$state" ] || fail "it made a folder for this account"
echo "passed: no service gets the number of a person"

# A service that runs in such an account goes on with it.
a_service
sed -i 's/^_iogrid 451 451 /_iogrid 503 503 /' "$MAC/users"
sed -i 's/^_iogrid 451/_iogrid 503/' "$MAC/groups"
sed -i 's/^451 /503 /' "$MAC"/procs/*
touch "$MAC/no-right"
before=$(account)
go me
same "$rc" 3 "an update that does not come up"
same "$(account)" "$before" "the account after it"
if grep -qF "$by_hand" "$work/out"; then fail "it wants the account of the service that runs to be deleted"; fi
offer 0.1.5
go me
same "$rc" 0 "an update"
same "$(account)" "$before" "the account after the update"
same "$(grep -c "has the number 503, which is one for a person" "$work/out")" 1 "how often it says so"
echo "passed: an update keeps an account with the number of a person"
}

part_others() {
offer 0.1.4
new_mac
go me IOGRID_PAIR_CODE=good IOGRID_STATE_DIR=/Users/me/somewhere
same "$rc" 1 "a state folder in a home folder"
no_trace "a state folder in a home folder"
# The service gets its state folder for itself, and the uninstall empties it.
disk=$MAC/disk
mkdir -p "$disk/photos" "$disk/tart"
snapshot "$disk" >"$work/before"
go me IOGRID_PAIR_CODE=good "IOGRID_STATE_DIR=$disk"
same "$rc" 1 "a state folder with photos in it"
grep -q "things that are not iogridd's: photos Nothing" "$work/out" || fail "it does not name what is in it"
grep -q "IOGRID_STATE_DIR=$disk/iogrid" "$work/out" || fail "it names no other folder"
same "$(snapshot "$disk")" "$(cat "$work/before")" "the folder with photos"
[ ! -s "$MAC/owners" ] || fail "it gave something away: $(cat "$MAC/owners")"
no_trace "a state folder with photos in it"
for _ in first update; do
    go me IOGRID_PAIR_CODE=good "IOGRID_STATE_DIR=$disk/iogrid"
    same "$rc" 0 "a state folder of its own"
    same "$(cat "$disk/iogrid/key.pem")" "a new key" "the key in the other folder"
    echo "a remark" >"$disk/iogrid/remark" # the folder is the service's by now
done
# Names that iogridd has too, and all of it belongs to a person.
mkdir -p "$MAC/big/tart/vms/mine" "$MAC/big/Library"
snapshot "$MAC/big" >"$work/before"
go me IOGRID_PAIR_CODE=good "IOGRID_STATE_DIR=$MAC/big"
same "$rc" 1 "a folder with machines of the person"
grep -q "things that are not iogridd's: Library tart Nothing" "$work/out" || fail "it does not name what is in it"
same "$(snapshot "$MAC/big")" "$(cat "$work/before")" "the folder with machines of the person"
same "$(owner "$MAC/big")" 0:0 "owner of the folder with machines of the person"
# The machine of a person, which the account of the service could not read. It moves while
# its program runs.
new_mac
mkdir "$MAC/hand"
echo "$MAC/hand" >>"$MAC/of-a-person"
printf '%s\tme:staff\n' "$MAC/hand" >>"$MAC/owners"
echo 'coordinator_url = "https://api.iogrid.org"' >"$MAC/hand/config.toml"
for file in key.pem cert.pem notes; do echo "its $file" >"$MAC/hand/$file"; done
belongs me "$MAC"/hand/*
snapshot "$MAC/hand" >"$work/before"
go me "IOGRID_STATE_DIR=$MAC/hand"
same "$rc" 1 "a machine of a person as the state folder"
grep -q "run this again without IOGRID_STATE_DIR" "$work/out" || fail "it does not say how the machine moves"
if grep -q "Name a new one" "$work/out"; then fail "it proposes to give the machine up"; fi
same "$(snapshot "$MAC/hand")" "$(cat "$work/before")" "the folder of the machine of a person"
/bin/sleep 1000 &
echo "501 $MAC/hand/iogridd $MAC/hand" >"$MAC/procs/$!"
go me
same "$rc" 0 "a machine that was started by hand"
same "$(cat "$state/key.pem")" "its key.pem" "the key of a machine that was started by hand"
same "$(ls "$MAC/hand")" notes "what is left of a machine that was started by hand"
# One of the service, with something beside it. A new folder would be a new machine.
new_mac
mkdir "$MAC/own"
printf '%s\t_iogrid:_iogrid\n' "$MAC/own" >>"$MAC/owners"
echo 'coordinator_url = "https://api.iogrid.org"' >"$MAC/own/config.toml"
for file in key.pem cert.pem config.toml.bak; do echo "its $file" >"$MAC/own/$file"; done
go me "IOGRID_STATE_DIR=$MAC/own"
same "$rc" 1 "a machine with something beside it"
grep -q "not iogridd's: config.toml.bak Nothing.*Move these things away" "$work/out" || fail "it does not say what to move"
if grep -q "Name a new one" "$work/out"; then fail "it proposes to give the machine up"; fi
rm "$MAC/own/config.toml.bak"
go me "IOGRID_STATE_DIR=$MAC/own"
same "$rc" 0 "a machine of the service in another folder"
same "$(cat "$MAC/own/key.pem")" "its key.pem" "the key of a machine in another folder"
echo "passed: a folder with other things in it does not become the state folder"

}

part_kept() {
# As 'iogridd uninstall --keep' leaves it: the folder is root's, and the program and the account are gone.
kept_mac() { # [file of the settings]...
    local file
    new_mac
    mkdir -p "$state/ios-image/golden" "$state/ai/models" "$public"
    echo "a big image" >"$state/ios-image/golden/disk.img"
    echo "a model" >"$state/ai/models/one"
    echo '{"kept":[]}' | tee "$state/kept.json" >"$public/kept.json"
    for file in "$@"; do echo "kept $file" >"$state/$file"; done
    chmod 700 "$state"
}
what_is_big() { cat "$state/ios-image/golden/disk.img" "$state/ai/models/one"; }
big="a big image
a model"
kept_mac key.pem cert.pem bearer.txt config.toml
echo "of somebody else" >"$state/theirs"
echo "only root reads this" >"$MAC/secret"
ln -s "$MAC/secret" "$state/ai/models/link"
ln "$MAC/secret" "$state/ai/second"
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "a new installation finds what was kept"
grep -q "Found in $state what was kept" "$work/out" || fail "it does not say that it has found it"
same "$(what_is_big)" "$big" "what was kept"
same "$(cat "$state/key.pem")" "kept key.pem" "this Mac is still the one in the account"
for file in "" /ios-image/golden/disk.img /ai/models /ai/models/one /key.pem; do
    same "$(owner "$state$file")" _iogrid:_iogrid "owner of $state$file"
done
for file in theirs ai/second; do same "$(owner "$state/$file")" 0:0 "what is not ours: $file"; done
if grep -qF "$MAC/secret" "$MAC/owners"; then fail "a link leads root to a file of the system"; fi
go me
same "$rc" 0 "the same again"
if grep -q "what was kept" "$work/out"; then fail "it takes it over a second time"; fi

# It goes back, and then the folder is root's again: the number of the account can be given to somebody else.
kept_mac key.pem cert.pem
offer 0.1.5 broken
go me IOGRID_IOS_RUNNER=off
same "$rc" 3 "the program does not come up on a Mac where something was kept"
same "$(what_is_big)" "$big" "what was kept, after going back"
same "$(cat "$state/key.pem")" "kept key.pem" "the key, after going back"
[ -f "$state/kept.json" ] || fail "nobody knows any more that something was kept"
same "$(owner "$state")" 0:0 "the folder after going back"
if grep -q '^_iogrid ' "$MAC/users"; then fail "the account is still there after going back"; fi
offer 0.1.6
go me IOGRID_IOS_RUNNER=off
same "$rc" 0 "the next one works"
same "$(what_is_big)" "$big" "what was kept, after the next one"

# Without the settings this Mac is a new one in the account, and the downloads stay.
kept_mac
offer 0.1.4
go me IOGRID_IOS_RUNNER=off
same "$(what_is_big)" "$big" "what was kept, without a code"
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
same "$rc" 0 "only downloads were kept"
same "$(cat "$state/key.pem")" "a new key" "the identity when the settings were not kept"
same "$(what_is_big)" "$big" "what was kept, with a new identity"
echo "passed: what somebody kept is found again, and no link leads root out of the folder"
}

part_above() {
offer 0.1.4
new_mac
ln -s "$MAC/opt/brew/bin" "$MAC/opt/link"
go me IOGRID_PAIR_CODE=good "IOGRID_BIN_DIR=$MAC/opt/brew/bin"
same "$rc" 1 "a folder of the person for the program"
grep -q "Others than root can change $MAC/opt/brew," "$work/out" || fail "it does not name the folder"
no_trace "a folder of the person for the program"
mkdir "$MAC/opt/open"
chmod 777 "$MAC/opt/open"
go me IOGRID_PAIR_CODE=good "IOGRID_BIN_DIR=$MAC/opt/open/iogrid"
same "$rc" 1 "a folder of root that everybody can change"
grep -q "Others than root can change $MAC/opt/open," "$work/out" || fail "it does not look at the rights of the folder"
no_trace "a folder of root that everybody can change"
go me IOGRID_PAIR_CODE=good "IOGRID_BIN_DIR=$MAC/opt/link/iogrid"
same "$rc" 1 "a link to the folder of the program"
grep -q "a link to $MAC/opt/brew/bin" "$work/out" || fail "it does not say where the link leads"
no_trace "a link to the folder of the program"
go me IOGRID_PAIR_CODE=good IOGRID_BIN_DIR=bin
same "$rc" 1 "a folder without its whole path"
go me IOGRID_PAIR_CODE=good "IOGRID_BIN_DIR=$MAC/opt/iogrid"
same "$rc" 0 "a folder of root for the program"
[ -x "$MAC/opt/iogrid/iogridd" ] || fail "the program is not where it should be"
# The usual folder too: root starts the program from there.
for how in others person link; do
    new_mac
    case "$how" in
        others) chmod 775 "$MAC/usr/local" ;;
        person) echo "$MAC/usr/local" >>"$MAC/of-a-person" ;;
        link)
            mv "$MAC/usr/local" "$MAC/usr/elsewhere"
            ln -s "$MAC/usr/elsewhere" "$MAC/usr/local" ;;
    esac
    go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
    same "$rc" 1 "/usr/local, $how"
    case "$how" in
        link) says="$MAC/usr/local leads through a link to $MAC/usr/elsewhere. .*needs a folder there" ;;
        *) says="Others than root can change $MAC/usr/local, .*Repair it: sudo chown root '$MAC/usr/local'; sudo chmod go-w '$MAC/usr/local'" ;;
    esac
    grep -q "$says" "$work/out" || fail "/usr/local, $how: it does not say what to do"
    no_trace "/usr/local, $how"
done
new_mac
echo "passed: the program goes only where nobody else can change it"

# The service gets no folder where others than root can change one of those above it.
mkdir "$MAC/shared"
chmod 777 "$MAC/shared"
go me IOGRID_PAIR_CODE=good "IOGRID_STATE_DIR=$MAC/shared/new/iogrid"
same "$rc" 1 "a state folder below one that everybody can change"
grep -q "Others than root can change $MAC/shared, .*Leave IOGRID_STATE_DIR out" "$work/out" || fail "it does not say what to do"
[ ! -e "$MAC/shared/new" ] || fail "it makes a folder there"
echo "$MAC/theirs" >>"$MAC/of-a-person"
mkdir "$MAC/theirs"
go me IOGRID_PAIR_CODE=good "IOGRID_STATE_DIR=$MAC/theirs/iogrid"
same "$rc" 1 "a state folder below one of the person"
ln -s "$MAC/theirs/later" "$MAC/to-later"
for folder in to-later/iogrid to-later; do
    go me IOGRID_PAIR_CODE=good "IOGRID_STATE_DIR=$MAC/$folder"
    same "$rc" 1 "a state folder by a link that leads to nothing yet: $folder"
    grep -q "Others than root can change $MAC/theirs\|$MAC/$folder is a link, and what it leads to is not there" "$work/out" \
        || fail "$folder: it does not say what to do"
    [ ! -e "$MAC/theirs/later" ] || fail "$folder: it makes a folder there"
done
for folder in "$MAC/private/var/log" "$MAC/Library/Application Support" "$MAC/private/var"; do
    new_mac
    mkdir -p "$folder"
    chmod 775 "$folder"
    go me IOGRID_PAIR_CODE=good
    same "$rc" 1 "others can change $folder"
    grep -q "Others than root can change $folder, .*Repair it: sudo chown root '$folder'; sudo chmod go-w '$folder'" "$work/out" \
        || fail "it does not say how to repair $folder"
    no_trace "others can change $folder"
done
# A group that may only read there is no reason to refuse: macOS has the first one like this.
new_mac
printf '%s\t0:80\n' "$MAC/Library/Application Support" "$MAC/private/var/log" >>"$MAC/owners"
mkdir -p "$MAC/Library/Application Support"
chmod 755 "$MAC/Library/Application Support" "$MAC/private/var/log"
offer 0.1.4
go me IOGRID_PAIR_CODE=good IOGRID_IOS_RUNNER=off
same "$rc" 0 "folders of root whose group may only read"
echo "passed: the service gets its folders only where nobody else can change them"

new_mac
touch "$MAC/no-sudo"
go me IOGRID_PAIR_CODE=good
same "$rc" 1 "no administrator"
grep -q "must be an administrator" "$work/out" || fail "it does not say who may install it"
no_trace "no administrator"
echo "passed: foreign accounts, home folders and persons without rights are refused"
}

"part_$1"
