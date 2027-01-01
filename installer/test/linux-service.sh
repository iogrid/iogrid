#!/usr/bin/env bash
# The whole of install.sh on Linux, with stand-ins for systemd, sudo, the accounts, the
# download server and the program; the folders of the system lie in a folder of this test.
# It looks at what e2e.sh cannot see on a real machine: which account does what, above all
# when the installer runs with sudo, and what is there again when the new program does not
# come up. Usage: linux-service.sh
# shellcheck disable=SC2016 # much here is for other shells
set -euo pipefail
umask 022
here=$(cd "$(dirname "$0")" && pwd)
work=$(cd "$(mktemp -d)" && pwd -P)
export L=$work/linux
stop_all() {
    local file
    for file in "$L"/procs/*; do
        # shellcheck disable=SC2046 # the process and its child
        [ ! -e "$file" ] || kill -KILL "${file##*/}" $(cut -d' ' -f2 "$file") 2>/dev/null || true
    done
    [ ! -e "$L/units/place/pid" ] || kill -KILL "$(cat "$L/units/place/pid")" 2>/dev/null || true
}
trap 'stop_all; rm -rf "$work"' EXIT
fail() {
    echo "FAILED: $*" >&2
    sed 's/^/  | /' "$work/out" >&2 || true
    exit 1
}
same() { [ "$1" = "$2" ] || fail "$3: expected '$2', got '$1'"; }

# ---- the script, with the folders of the system in $L ----
mkdir -p "$work/bin" "$work/www/latest"
# The tools for programs of customers are two small archives here, as their makers pack them.
gvisor=$work/www/gvisor/releases/release/20261221.0/x86_64
containerd=$work/www/containerd/containerd/releases/download/v2.4.4
mkdir -p "$work/pack/gvisor-bin" "$work/pack/bin" "$gvisor" "$containerd"
for name in runsc gvisor-bin/gvisor_sentry containerd-shim-runsc-v1 bin/containerd bin/ctr bin/containerd-stress; do
    echo "this is $name" >"$work/pack/$name"
    chmod 755 "$work/pack/$name"
done
tar -cjf "$gvisor/gvisor.tar.bz2" -C "$work/pack" runsc gvisor-bin containerd-shim-runsc-v1
tar -czf "$containerd/containerd-static-2.4.4-linux-amd64.tar.gz" -C "$work/pack" bin
sum_of() { sha256sum "$1" | cut -c1-64; }
sed -e "s|GVISOR_SUM=e05d.*|GVISOR_SUM=$(sum_of "$gvisor/gvisor.tar.bz2")|" \
    -e "s|CONTAINERD_SUM=5524.*|CONTAINERD_SUM=$(sum_of "$containerd/"*.tar.gz)|" \
    -e "s|/usr/local/lib/iogrid-programs|$L/usr/local/lib/iogrid-programs|" \
    -e "s|=/run/iogrid-programs|=$L/run/iogrid-programs|" \
    -e "s|/sys/fs/cgroup/|$L/sys/fs/cgroup/|" \
    -e "s|=/etc/systemd/system/|=$L/etc/systemd/system/|" \
    -e "s|=/usr/local/lib/iogrid-update|=$L/usr/local/lib/iogrid-update|" \
    -e "s|=/usr/lib/systemd/user/|=$L/usr/lib/systemd/user/|" \
    -e "s|/var/lib/iogrid|$L/var/lib/iogrid|g" \
    -e "s|=/root\$|=$L/root|" \
    -e "s|/run/systemd/system|$L/run/systemd/system|" \
    -e "s#^        /home/\* | /root/\* | /run/\*)#        $L/home/* | $L/root/* | $L/run/*)#" \
    -e "s|:-/usr/local/bin}|:-$L/usr/local/bin}|" \
    -e "s|= /usr/local/bin |= $L/usr/local/bin |" \
    -e "s|/dev/net/tun|$L/tun|" \
    -e "s|find /lib/modules/|find $L/lib/modules/|" \
    -e "s|for tool in ip iptables|for tool in stand-in-ip stand-in-iptables|" \
    "$here/../install.sh" >"$work/install.sh"

# ---- the stand-ins ----
# $ME_NOW is the account that a command runs in: root 0, me 501, or iogrid 998 when it is
# there ($L/service-account). $L/procs/<pid> is an iogridd: <account> <process of its sleep>.
# $L/started-by-me names those that the person has started, whatever rights they have.
# $L/persons names the folders of the person, and $L/roots those of root in them.
stand_in() { cat >"$work/bin/$1" && chmod 755 "$work/bin/$1"; }
# Does it run? One that has ended counts as gone, also when nobody has asked for its end yet.
stand_in stand-in-ip <<'EOF'
EOF
stand_in alive <<'EOF'
#!/bin/sh
grep -qs '^State:.[^XZ]' "/proc/$1/status"
EOF
alive() { "$work/bin/alive" "$1"; }
stand_in uname <<'EOF'
#!/bin/sh
case "$1" in -s) echo Linux ;; -m) echo x86_64 ;; esac
EOF
stand_in sleep <<'EOF'
#!/bin/sh
exec /bin/sleep 0.02
EOF
stand_in sudo <<'EOF'
#!/bin/sh
to=root
if [ "$1" = -u ]; then to=$2; shift 2; fi
if [ "$1" = -H ]; then shift; fi
if [ "$1" = -- ]; then shift; fi
home=$L/home/me
[ "$to" = me ] || home=$L/$to
the-notes
exec env -i "PATH=$PATH" "HOME=$home" "TMPDIR=$L/tmp" "L=$L" "ME_NOW=$to" "$@"
EOF
# What lies in the temporary folder of the installer: the-notes.
stand_in the-notes <<'EOF'
#!/bin/sh
for file in "$L"/tmp/tmp.*/iogridd; do
    [ -e "$file" ] || continue
    ls "${file%/*}" >>"$L/notes-seen"
done
EOF
# What root does with a file. Everything else is as it is.
for name in sh cat cp mv rm mkdir rmdir chmod chown tee touch ln install; do
    stand_in "$name" <<EOF
#!/bin/sh
[ "\$ME_NOW" != root ] || printf '%s\n' "$name \$(echo "\$*" | tr '\n' ' ')" >>"\$L/by-root"
case "$name \$*" in
    chown*) exit 0 ;;
    "mv "*.back*) if [ -e "\$L/full" ]; then echo "mv: no space" >&2; exit 1; fi ;;
    # A program here is a script. So the shell comes first, which nobody has typed.
    "cat /proc/"*/cmdline) exec sed -z 1d "\$1" ;;
    "tee "*/service.1) if [ -e "\$L/half" ]; then head -c 40 >"\$1"; exit 0; fi ;;
esac
exec $(command -v "$name") "\$@"
EOF
done
stand_in id <<'EOF'
#!/bin/sh
what=$1 name=${2:-$ME_NOW}
case "$what" in -*) ;; *) name=${what:-$ME_NOW} what= ;; esac
case "$name" in
    root | 0) name=root number=0 ;;
    me | 501) name=me number=501 ;;
    iogrid | 998) name=iogrid number=998; [ -e "$L/service-account" ] || exit 1 ;;
    *) exit 1 ;;
esac
case "$what" in -un | -nu | -gn) echo "$name" ;; *) echo "$number" ;; esac
EOF
stand_in getent <<'EOF'
#!/bin/sh
case "$2" in me) echo "me:x:501:501::$L/home/me:/bin/sh" ;; root) echo "root:x:0:0::$L/root:/bin/sh" ;; esac
EOF
stand_in useradd <<'EOF'
#!/bin/sh
[ "$ME_NOW" = root ] && touch "$L/service-account"
EOF
stand_in userdel <<'EOF'
#!/bin/sh
[ "$ME_NOW" = root ] && rm "$L/service-account"
EOF
# All is of root here, but the folders of the person and that of the service. A person can
# write only in his own.
stand_in stat <<'EOF'
#!/bin/sh
rights=$(/usr/bin/stat -c %a "$3")
case "$3" in "$L"/*) ;; *) rights=755 ;; esac
owner=0
case "$3/" in "$L"/var/lib/iogrid*) if [ -e "$L/service-account" ]; then owner=998; fi ;; esac
while read -r folder; do case "$3/" in "$folder"/*) owner=501 ;; esac; done <"$L/persons"
while read -r folder; do case "$3/" in "$folder"/*) owner=0 ;; esac; done <"$L/roots"
case "$2" in
    "%u 0") echo "$owner 0" ;;
    "%u %a") echo "$owner $rights" ;;
    %u:%g) echo "$owner:$owner" ;;
esac
EOF
stand_in test <<'EOF'
#!/bin/sh
[ "$ME_NOW $1" = "me -w" ] || exec /usr/bin/test "$@"
while read -r folder; do case "$2/" in "$folder"/*) exit 1 ;; esac; done <"$L/roots"
while read -r folder; do case "$2/" in "$folder"/*) exec /usr/bin/test -w "$2" ;; esac; done <"$L/persons"
exit 1
EOF
stand_in pgrep <<'EOF'
#!/bin/sh
rc=1
for file in "$L"/procs/*; do
    [ -e "$file" ] || continue
    read -r who child <"$file"
    number=$(id -u "$who")
    alive "${file##*/}" || continue
    case ",$3," in *",$number,"*) echo "${file##*/}"; rc=0 ;; esac
done
exit "$rc"
EOF
stand_in ps <<'EOF'
#!/bin/sh
for pid in "$@"; do :; done
case "$*" in
    *ruid=*) if grep -qsx "$pid" "$L/started-by-me"; then id -u me; else read -r who child <"$L/procs/$pid" && id -u "$who"; fi ;;
    *uid=*) read -r who child <"$L/procs/$pid" && id -u "$who" ;;
    *) exec /usr/bin/ps "$@" ;;
esac
EOF
# Which file a program is. $L/another-file says it for one that only has the name.
stand_in readlink <<'EOF'
#!/bin/sh
case "$1" in
    /proc/*/exe) cat "$L/another-file" 2>/dev/null || tr '\000' '\n' <"${1%exe}cmdline" | sed -n 2p ;;
    *) exec /usr/bin/readlink "$@" ;;
esac
EOF
for name in ss loginctl journalctl ip; do stand_in "$name" </dev/null; done
stand_in curl <<'EOF'
#!/bin/sh
while [ $# -gt 1 ]; do
    [ "$1" != -o ] || to=$2
    shift
done
[ "$to" != - ] || exec /bin/cat "$WWW/${1#https://*/}"
exec cp "$WWW/${1#https://*/}" "$to"
EOF
# What starts the job that gets new versions: $L/units/update has a file for each that is enabled
# and for each that runs. $L/update-pid is the job itself while it is at work.
stand_in systemctl <<'EOF'
#!/bin/bash
case "$*" in *iogrid-update.*)
    [ "$1" != show ] || { cat "$L/update-pid" 2>/dev/null || echo 0; exit; }
    [ "$ME_NOW" = root ] || { echo "Interactive authentication required" >&2; exit 1; }
    echo "$*" >>"$L/update-calls"
    [ "$1" != enable ] || [ ! -e "$L/no-enable" ] || exit 1
    for name in "$@"; do
        case "$1 $name" in
            *" iogrid-update.service")
                pid=$(cat "$L/update-pid") && kill "$pid"
                while alive "$pid"; do /bin/sleep 0.02; done
                /bin/rm -f "$L/update-pid" ;;
            "stop iogrid-update."*) /bin/rm -f "$L/units/update/$name.runs" ;;
            "disable iogrid-update."*) /bin/rm -f "$L/units/update/$name."* ;;
            "enable iogrid-update."*) [ -e "$L/etc/systemd/system/$name" ] && : >"$L/units/update/$name.enabled" || exit 1 ;;
            *"start iogrid-update."*) [ -e "$L/etc/systemd/system/$name" ] && : >"$L/units/update/$name.runs" || exit 5 ;;
        esac
    done
    exit ;;
esac
scope=system who=root file=$L/etc/systemd/system/iogridd.service
if [ "$1" = --user ]; then shift; scope=user who=me file=$L/home/me/.config/systemd/user/iogridd.service; fi
the-notes
is=$L/units/$scope
for name in "$@"; do :; done
if [ "$name" = iogrid-programs.service ]; then is=$L/units/place file=$L/etc/systemd/system/$name; fi
pid=$(cat "$is/pid" 2>/dev/null)
runs() { [ -n "$pid" ] && alive "$pid"; }
case "$1" in
    is-enabled) [ -e "$is/enabled" ] && [ -e "$file" ]; exit ;;
    is-active) runs; exit ;;
    show) if runs; then echo "$pid"; else echo 0; fi; exit ;;
esac
[ "$ME_NOW" = "$who" ] || { echo "Interactive authentication required" >&2; exit 1; }
stop() { if runs; then kill "$pid"; while runs; do /bin/sleep 0.02; done; fi; }
case "$1 $*" in
    "enable "*)
        [ -e "$file" ] && touch "$is/enabled" || exit 1
        case "$*" in *--now*) runs || exec "$0" start "$name" ;; esac ;;
    "disable "*) rm -f "$is/enabled"; case "$*" in *--now*) stop ;; esac ;;
    "stop "*) stop ;;
    "start "* | "restart "*)
        [ -e "$file" ] || exit 5
        stop
        account=$(sed -n 's/^User=//p' "$file")
        state=$(sed -n 's/^Environment="IOGRID_STATE_DIR=\(.*\)"$/\1/p' "$file")
        program=$(sed -n 's/^ExecStart=\([^ ]*\) .*/\1/p' "$file")
        words=$(sed -n 's/^ExecStart=[^ ]* //p' "$file")
        # The installer ignores some signals here. What systemd starts knows nothing of that.
        env -i --default-signal=HUP,INT,TERM,PIPE "PATH=$PATH" "L=$L" "ME_NOW=${account:-$who}" \
            "IOGRID_STATE_DIR=$state" setsid "$program" $words \
            </dev/null >/dev/null 2>&1 &
        echo "$!" >"$is/pid" ;;
esac
EOF
# Somebody sits at the keyboard and types one answer: at-keyboard <answer> <command>. What the terminal shows
# goes into the file $TERMINAL.
stand_in at-keyboard <<'EOF'
#!/usr/bin/env python3
import fcntl, os, select, sys, termios
here, there = os.openpty()
pid = os.fork()
if pid == 0:
    os.setsid()
    fcntl.ioctl(there, termios.TIOCSCTTY, 0)
    os.execvp(sys.argv[2], sys.argv[2:])
seen = b""
ended = 0
while not ended:
    if select.select([here], [], [], 0.05)[0]:
        seen += os.read(here, 1024)
        if seen.endswith(b"] "):
            os.write(here, sys.argv[1].encode() + b"\n")
    else:
        ended, code = os.waitpid(pid, os.WNOHANG)
with open(os.environ["TERMINAL"], "wb") as file:
    file.write(seen.replace(b"\r", b""))
sys.exit(os.waitstatus_to_exitcode(code))
EOF
# The program. VERSION and whether it comes up are filled in. It stays as long as its sleep. $L/here says
# what runs for customers, a line for each time that somebody asks; "?" is an answer that is not sure yet.
# With a file $L/older it does not know the question 'free'.
cat >"$work/iogridd" <<'EOF'
#!/bin/sh
state=${IOGRID_STATE_DIR:-$HOME/.iogrid}
if [ "$1" = --state-dir ]; then state=$2; shift 2; fi
next() { sed -n 1p "$L/here" 2>/dev/null && sed -i 1d "$L/here"; }
case "$1" in
    version) echo "iogridd VERSION (test)" ;;
    free)
        [ ! -e "$L/older" ] || exit 2
        echo "$ME_NOW $state" >>"$L/asked"
        words=$(next)
        [ -n "$words" ] || exit 0
        [ "$words" = "?" ] || echo "$words"
        exit 5 ;;
    run)
        BROKEN
        /bin/sleep 1000 &
        trap "kill $!; exit" TERM
        echo "$ME_NOW $!" >"$L/procs/$$"
        wait ;;
    status)
        for file in "$L"/procs/*; do
            [ -e "$file" ] && alive "${file##*/}" || continue
            next
            [ ! -e "$state/cert.pem" ] || exit 0
            exit 4
        done
        echo "iogridd does not run" >&2
        exit 3 ;;
    place-host)
        PLACE
        [ "$2" != --help ] || exit 0
        [ "$*" = "place-host --account iogrid" ] || exit 1
        [ -e "$L/service-account" ] || exit 1
        [ -x "${0%/*}/runsc" ] || exit 1
        echo "$ME_NOW" >"$L/place-is"
        mkdir -p "$L/run/iogrid-programs"
        cd "$L/run/iogrid-programs"
        rm -f place.sock
        exec python3 -c 'import socket, time
here = socket.socket(socket.AF_UNIX)
here.bind("place.sock")
time.sleep(1000)' ;;
    update-host)
        KEY
        [ "$*" = "update-host --can" ] ;;
    pair)
        read -r code
        [ "$code" = good ] || { echo "this code is wrong"; exit 4; }
        case "$*" in *--check*) exit 0 ;; esac
        mkdir -p "$state"
        [ -e "$state/key.pem" ] || echo "a new key" >"$state/key.pem"
        echo "a certificate" >"$state/cert.pem" ;;
    configure)
        mkdir -p "$state"
        { echo "region = \"$IOGRID_REGION\""; echo "share_connection = \"$IOGRID_SHARE_CONNECTION\""
            echo "programs = \"$IOGRID_PROGRAMS\""; } >"$state/config.toml" ;;
esac
EOF
# offer <version> [broken, no-place, broken-place or no-key]: what the download server has
offer() {
    broken=: place=: key=:
    case "${2:-}" in
        no-key) key='exit 1' ;;
        broken) broken='echo changed >"$state/key.pem"; exit 1' ;;
        no-place) place='exit 2' ;;
        broken-place) place='[ "$2" = --help ] || exit 1' ;;
    esac
    sed -e "s/VERSION/$1/" -e "s|BROKEN|$broken|" -e "s/^        PLACE$/        $place/" -e "s/^        KEY$/        $key/" "$work/iogridd" >"$work/www/latest/iogridd-linux-amd64"
    sha256sum "$work/www/latest/iogridd-linux-amd64" >"$work/www/latest/iogridd-linux-amd64.sha256"
}

# ---- a machine ----
home=$L/home/me
state=$home/.iogrid
unit=$home/.config/systemd/user/iogridd.service
system_unit=$L/etc/systemd/system/iogridd.service
bin=$L/usr/local/bin
new_machine() {
    stop_all
    rm -rf "$L"
    mkdir -p "$L"/{procs,tmp,root,var/lib,run/systemd/system,etc/systemd/system,opt,units/{system,user,place,update}} "$home" "$bin"
    mkdir -p "$L/sys/fs/cgroup" "$L/usr/local/lib"
    touch "$L/sys/fs/cgroup/cgroup.controllers"
    echo "$home" >"$L/persons"
    : >"$L/roots"
}
run_with() { env "PATH=$work/bin:$PATH" "$@"; }
# go <me, root or sudo> NAME=value...: the installer; $rc and $work/out say how it went. With
# sudo it runs as root for the person.
go() {
    rc=0
    how=$1
    shift
    limit=(timeout 120)
    [ -z "${typed+x}" ] || limit=(env "TERMINAL=$L/terminal" at-keyboard "$typed" timeout --foreground 120)
    : >"$L/by-root"
    left=$(ls "$L/tmp" "$L/root")
    case "$how" in
        me) set -- ME_NOW=me "HOME=$home" "$@" ;;
        sudo) set -- ME_NOW=root "HOME=$L/root" SUDO_USER=me "$@" ;;
    esac
    run_with env "L=$L" "WWW=$work/www" "TMPDIR=$L/tmp" "$@" "${limit[@]}" /bin/sh <"$work/install.sh" >"$work/out" 2>&1 || rc=$?
    root_stays_out "$how $*"
    same "$(sort -u "$L/notes-seen" 2>/dev/null | grep -vxE 'iogridd|systemctl|gvisor|containerd' | tr '\n' ' ')" "" "$how $*: notes"
    grep -q "could not be put back" "$work/out" || same "$(ls "$L/tmp" "$L/root")" "$left" "$how $*: copies that are left"
}
# Root asks what is in a folder of the person, and does nothing there.
root_stays_out() { # <what> [another folder]
    local asks='test "\$1" "\$2" && echo yes|cat "\$1" 2>/dev/null|one=\$\(cksum <"\$1"\) && two=.*'
    asks+='|\{ test -L "\$1" && stat -c .*|left=40 way\(\) \{ .* \} way "\$1"|cd "\$1" 2>/dev/null && pwd -P'
    asks+='|if test -d "\$1"; then ls -A "\$1" 2>/dev/null .*'
    if grep -F "$(sed 's|$|/|' "$L/persons"; [ -z "${2:-}" ] || echo "$2/")" "$L/by-root" | grep -vE "^sh -c ($asks) printf \. " \
        | grep -vE '^cat [^ ]*/config\.toml *$'; then
        fail "$1: root does something in a folder of the person"
    fi
}
snapshot() { (cd "$1" && find . -type f -exec sha256sum {} + | sort -k2); }
runs_as() { # <account> <what>
    local file count=0
    for file in "$L"/procs/*; do
        alive "${file##*/}" || continue
        count=$((count + 1))
        same "$(cut -d' ' -f1 "$file")" "$1" "$2: the account of the program"
    done
    same "$count" 1 "$2: programs"
}
# by_hand <account> <words...>: somebody starts it in /, without a service.
by_hand() {
    local who=$1
    shift
    (cd / && exec env -i "PATH=$work/bin:$PATH" "L=$L" "ME_NOW=$who" "HOME=$L/of-$who" "REMARK=two
lines" "$@" </dev/null >/dev/null 2>&1) &
    disown
    for _ in $(seq 100); do
        [ ! -e "$L/procs/$!" ] || return 0
        sleep 0.05
    done
    fail "the program that somebody starts by hand does not run"
}
an_identity() { # <folder>
    mkdir -p "$1"
    echo 'coordinator_url = "https://api.iogrid.org"' >"$1/config.toml"
    for name in key.pem cert.pem bearer.txt notes; do echo "its $name" >"$1/$name"; done
}

# A machine that is paired gets a code that is not taken. It gets the new program all the same, and the end is an error.
a_bad_code() { # <how>
    local had
    had=$(cat "$state/key.pem")
    offer 0.1.5a
    go "$1" IOGRID_PAIR_CODE=over
    same "$rc" 4 "$1: a code that is not taken"
    grep -q "runs as the machine that it was, but the code was not used, .* this code is wrong" "$work/out" || fail "$1: it does not say that the code was not used"
    if grep -q "Done\." "$work/out"; then fail "$1: it says that all is done"; fi
    same "$("$bin/iogridd" version)" "iogridd 0.1.5a (test)" "$1: the program after a code that is not taken"
    same "$(cat "$state/key.pem")" "$had" "$1: the key after a code that is not taken"
    runs_as me "$1: after a code that is not taken"
    offer 0.1.5
    go "$1"
    same "$rc" 0 "$1: the same without the code"
}

# ------------------------------------------------------------------ the ways
for how in me sudo; do
    new_machine
    offer 0.1.4
    go "$how" IOGRID_PAIR_CODE=good IOGRID_REGION=here
    same "$rc" 0 "$how: a new machine"
    runs_as me "$how: a new machine"
    same "$(cat "$state/key.pem")" "a new key" "$how: the key"
    [ ! -e "$system_unit" ] || fail "$how: it makes a service of the system"
    cmp -s "$bin/iogridd" "$work/www/latest/iogridd-linux-amd64" || fail "$how: this is another program"
    same "$(/usr/bin/stat -c %a "$bin/iogridd")" 755 "$how: rights of the program"
    offer 0.1.5
    go "$how"
    same "$rc" 0 "$how: an update"
    same "$("$bin/iogridd" version)" "iogridd 0.1.5 (test)" "$how: the program after the update"
    a_bad_code "$how"

    # The new one does not come up. The service file is of an older version, so it has to come
    # back too.
    echo "# older" >>"$unit"
    snapshot "$home" >"$work/before"
    offer 0.1.6 broken
    go "$how" IOGRID_REGION=elsewhere
    same "$rc" 3 "$how: an update to a program that does not come up"
    same "$(snapshot "$home")" "$(cat "$work/before")" "$how: the folder of the person after going back"
    same "$("$bin/iogridd" version)" "iogridd 0.1.5 (test)" "$how: the program after going back"
    runs_as me "$how: after going back"
    [ -e "$L/units/user/enabled" ] || fail "$how: the service does not start by itself any more"

    # The service file cannot be saved whole. Then nothing stops.
    ran=$(ls "$L/procs")
    touch "$L/half"
    go "$how"
    same "$rc" 1 "$how: a service file that is saved by half"
    grep -q "$unit could not be saved. Nothing was changed" "$work/out" || fail "$how: another reason"
    same "$(ls "$L/procs")" "$ran" "$how: the program meanwhile"
    rm "$L/half"

    # The settings cannot be put back. What it says is to be done needs no rights of root.
    touch "$L/full"
    go "$how" IOGRID_REGION=elsewhere
    same "$rc" 3 "$how: a way back that breaks off"
    rm "$L/full"
    by_yourself=$(sed -n 's/.*could not be put back.* Copy them: //p' "$work/out")
    case "$by_yourself" in *sudo* | '') fail "$how: what it says is to be done: $by_yourself" ;; esac
    run_with env ME_NOW=me "L=$L" /bin/sh -c "$by_yourself"
    same "$(snapshot "$home")" "$(cat "$work/before")" "$how: after what it says was done"
done
echo "passed: the person's own service, also when the installer runs with sudo"

# Something runs here for a customer, and a new program would end it.
says() { grep -qF -- "$1" "$work/out" || fail "$how: it does not say: $1"; }
is_version() { same "$("$bin/iogridd" version)" "iogridd $1 (test)" "$how: the program $2"; }
for how in me sudo; do
    new_machine
    offer 0.1.4
    go "$how" IOGRID_PAIR_CODE=good
    [ ! -e "$L/asked" ] || fail "$how: a new machine is asked for customers"

    # Nobody sits at the keyboard. It says once what runs, and waits for the end.
    offer 0.1.5
    printf '%s\n' "?" "a program since 14:05" "a program since 14:05" "an AI model since 14:07" >"$L/here"
    go "$how"
    same "$rc" 0 "$how: it waits for the end"
    says "This computer works for customers right now: a program since 14:05. This waits until nothing of it runs, for up to 60 minutes. Nothing new begins here meanwhile. A phone tells its user and closes within some minutes, and everything else goes on to its end."
    says "IOGRID_WAIT=0 in front of 'sh'. That cuts all of that, and what is not saved or finished is lost for them."
    says "Still running for customers: an AI model since 14:07."
    same "$(grep -c "since 14:05" "$work/out")" 1 "$how: how often it says the same"
    says "Nothing runs for a customer any more. The installation goes on."
    same "$(cat "$L/here")" "" "$how: what still ran when it stopped the old program"
    same "$(sort -u "$L/asked")" "me $state" "$how: who asks, and whose program"
    is_version 0.1.5 "after the wait"

    # It does not end in time.
    offer 0.1.6
    ran=$(ls "$L/procs")
    snapshot "$home" >"$work/before"
    for _ in $(seq 20); do echo "a program since 14:05"; done >"$L/here"
    go "$how" IOGRID_WAIT=1 IOGRID_REGION=elsewhere
    same "$rc" 1 "$how: it does not end in time"
    says "This has waited for 1 min, and this computer still works for customers: a program since 14:05. Nothing was changed."
    same "$(ls "$L/procs")" "$ran" "$how: the program after a wait for nothing"
    same "$(snapshot "$home")" "$(cat "$work/before")" "$how: the folder of the person after a wait for nothing"
    is_version 0.1.5 "after a wait for nothing"

    # The owner has said that it must not wait.
    go "$how" IOGRID_WAIT=0
    same "$rc" 0 "$how: it does not wait"
    says "This cuts what runs on this computer for customers: a program since 14:05."
    is_version 0.1.6 "that does not wait"

    # An older program only says how many there are.
    touch "$L/older"
    offer 0.1.7
    printf '%s\n' "programs: 2 programs run" "programs: 1 program runs" "programs: ready" >"$L/here"
    go "$how"
    same "$rc" 0 "$how: an older program"
    says "right now: programs (2)."
    says "The program that runs can still take something new meanwhile."
    ! grep -q "tells its user" "$work/out" || fail "$how: an older program tells nobody, and it says so"
    says "Still running for customers: programs (1)."
    is_version 0.1.7 "after an older one"
    rm "$L/older"
    go "$how" IOGRID_WAIT=soon
    same "$rc" 1 "$how: a time that is none"
done
# Somebody sits there. He is asked once, also when the machine is asked twice.
how="at the keyboard"
for typed in "" y n; do
    offer "0.2.$((${#typed} + 1))"
    printf '%s\n' "a program since 14:05" "a program since 14:05" "a program since 14:05" >"$L/here"
    go me
    same "$rc" 0 "$how, '$typed'"
    same "$(grep -c "Wait? \[Y/n\]" "$L/terminal")" 1 "$how, '$typed': questions"
    grep -q "right now: a program since 14:05.$" "$L/terminal" || fail "$how: it does not say what runs"
    grep -q "^Not to wait cuts all of that, and what is not saved or finished is lost for them.$" "$L/terminal" || fail "$how: it does not say what a no does"
    if [ "$typed" = n ]; then
        says "This cuts what runs on this computer for customers: a program since 14:05."
    else
        says "Waiting. Ctrl-C ends this and changes nothing here."
        says "Nothing runs for a customer any more."
    fi
done
unset typed
rm "$L/here" "$L/asked"
# The person's own service becomes one of the system. The person asks the old one.
offer 0.2.3
echo "a program since 14:05" >"$L/here"
go me IOGRID_PROGRAMS=1
same "$rc" 0 "to a service of the system"
same "$(sort -u "$L/asked")" "me $state" "who asks the program of the person"
rm "$L/asked"
go me
same "$(sort -u "$L/asked")" "root $L/var/lib/iogrid" "who asks the service of the system"
echo "passed: nobody cuts a customer without a word"

for how in me sudo; do
    # The person has started it by hand, with another folder.
    new_machine
    an_identity "$home/hand"
    offer 0.1.3
    /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$home/iogridd"
    by_hand me "$home/iogridd" --state-dir "$home/hand" run
    snapshot "$home/hand" >"$work/before"
    offer 0.1.4 broken
    go "$how"
    same "$rc" 3 "$how: a program that was started by hand, and the new one does not come up"
    [ ! -e "$state" ] || fail "$how: $state is still there"
    [ ! -e "$unit" ] || fail "$how: the service is still there"
    runs_as me "$how: the program that was started by hand, after going back"
    offer 0.1.4
    go "$how"
    same "$rc" 0 "$how: a program that was started by hand"
    same "$(cat "$state/key.pem" "$state/bearer.txt")" "its key.pem
its bearer.txt" "$how: the identity"
    same "$(cat "$state/adopted-from")" "$home/hand" "$how: where the identity is from"
    same "$(snapshot "$home/hand")" "$(cat "$work/before")" "$how: the folder that the identity is from"
    [ ! -e "$state/notes" ] || fail "$how: it copies what is not iogridd's"
    runs_as me "$how: after a program that was started by hand"

    # What the person cannot read, this does not read for him.
    for whose in a-file a-folder; do
        new_machine
        folder=$home/hand
        [ "$whose" = a-file ] || folder=$L/opt/roots
        an_identity "$folder"
        /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$home/iogridd"
        by_hand me "$home/iogridd" --state-dir "$folder" run
        echo "only root reads this" >"$L/secret"
        chmod 0 "$L/secret"
        if [ "$whose" = a-file ]; then ln -s "$L/secret" "$folder/wg.key"; else chmod 0 "$folder"/*; fi
        go "$how" IOGRID_VPN=0
        same "$rc" 1 "$how, $whose: an identity that the person cannot read"
        grep -q "me cannot read all of it" "$work/out" || fail "$how, $whose: another reason"
        [ ! -e "$state" ] || fail "$how, $whose: $state is there"
        runs_as me "$how, $whose: the old program"
    done
done
echo "passed: an identity is read by the account that has used it"

# Root has started it by hand, and the person installs. It comes back as it was: as root, with its
# words and variables.
for how in me sudo; do
    new_machine
    an_identity "$L/opt/roots"
    offer 0.1.3
    /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$L/opt/iogridd"
    by_hand root "$L/opt/iogridd" --state-dir "$L/opt/roots" run "" "a word
of two lines" ""
    what_runs() { for file in "$L"/procs/*; do alive "${file##*/}" && cat "/proc/${file##*/}/cmdline"; done | od -c; }
    variables() { for file in "$L"/procs/*; do alive "${file##*/}" && grep -z '^REMARK=\|^HOME=' "/proc/${file##*/}/environ"; done | od -c; }
    ran="$(what_runs) $(variables)"
    offer 0.1.4 broken
    go "$how"
    same "$rc" 3 "$how: a program of root, and the new one does not come up"
    runs_as root "$how: the program of root after going back"
    # It has its variables back, also the one that says the account here. So look who started it.
    grep -q '^sh -c cd "$1"; xargs ' "$L/by-root" || fail "$how: not root has started the program of root"
    same "$(what_runs) $(variables)" "$ran" "$how: its words and variables"
    offer 0.1.4
    go "$how"
    same "$rc" 0 "$how: a program of root"
    same "$(cat "$state/key.pem")" "its key.pem" "$how: the key of a program of root"
done
# Its file lies where the person can change it. Then it says how it ran, and root does not start it.
for how in me sudo; do
    new_machine
    mkdir "$L/opt/roots"
    offer 0.1.3
    /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$home/iogridd"
    by_hand root "$home/iogridd" --state-dir "$L/opt/roots" run
    offer 0.1.4 broken
    go "$how" IOGRID_PAIR_CODE=good
    same "$rc" 3 "$how: a program of root in a folder of the person"
    if run_with pgrep -x -U 501,0 x >/dev/null; then fail "$how: root starts a program that the person can change"; fi
    grep -q "Others than root can change $home/iogridd, so" "$work/out" || fail "$how: it does not say why"
    grep -q "It ran in / as: $home/iogridd --state-dir $L/opt/roots run" "$work/out" || fail "$how: it does not say how it ran"
done
# The person has started it, and it has rights of root. It counts as the person's: root neither
# starts it nor reads for it.
for how in me sudo; do
    new_machine
    mkdir "$home/hand"
    offer 0.1.3
    /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$home/iogridd"
    by_hand root "$home/iogridd" --state-dir "$home/hand" run
    ls "$L/procs" >"$L/started-by-me"
    offer 0.1.4 broken
    go "$how" IOGRID_PAIR_CODE=good
    same "$rc" 3 "$how: a program that the person has started"
    if grep '^sh -c cd "$1"; xargs ' "$L/by-root"; then fail "$how: root starts it again"; fi
    grep -qz '^REMARK=' "/proc/$(run_with pgrep -x -U 501,0 x)/environ" || fail "$how: it does not run again"

    new_machine
    an_identity "$L/opt/roots"
    chmod 0 "$L/opt/roots"/*
    offer 0.1.3
    /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$home/iogridd"
    by_hand root "$home/iogridd" --state-dir "$L/opt/roots" run
    ls "$L/procs" >"$L/started-by-me"
    offer 0.1.4
    go "$how" IOGRID_VPN=0
    same "$rc" 1 "$how: an identity of root, and a program that the person has started"
    grep -q "me cannot read all of it" "$work/out" || fail "$how: another reason"
    [ ! -e "$state" ] || fail "$how: $state is there"
done
# A program of root that only has the name.
new_machine
offer 0.1.3
/usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$L/opt/iogridd"
mkdir "$L/opt/roots"
by_hand root "$L/opt/iogridd" --state-dir "$L/opt/roots" run
echo /usr/bin/another >"$L/another-file"
offer 0.1.4
go me IOGRID_PAIR_CODE=good
same "$rc" 1 "a program of root that is not iogridd"
grep -q "and its program is /usr/bin/another. Nothing was changed. Stop it" "$work/out" || fail "it does not say what to do"
runs_as root "a program of root that is not iogridd"
echo "passed: what somebody started by hand runs again as it was"

# The person has the program in a folder of his own.
new_machine
offer 0.1.4
go sudo IOGRID_PAIR_CODE=good "IOGRID_BIN_DIR=$home/bin"
same "$rc" 0 "a folder of the person for the program"
same "$("$home/bin/iogridd" version)" "iogridd 0.1.4 (test)" "the program in a folder of the person"
offer 0.1.5 broken
go sudo "IOGRID_BIN_DIR=$home/bin"
same "$rc" 3 "going back in a folder of the person"
same "$("$home/bin/iogridd" version)" "iogridd 0.1.4 (test)" "the program there after going back"
# Also by a link of root, and by one of the person that leads back to root.
offer 0.1.6
ln -s "$home/bin" "$L/opt/bin"
ln -s "$L/opt" "$home/back"
ln -s "$home/back/tools" "$L/opt/round"
mkdir "$L/opt/tools"
for folder in "$L/opt/bin" "$L/opt/round"; do
    go sudo "IOGRID_BIN_DIR=$folder"
    same "$rc" 0 "$folder for the program"
    if grep -F "$folder/iogridd" "$L/by-root"; then fail "root writes in $folder"; fi
done
# The person can change only the folder above. So root does nothing there, and it says what helps.
mkdir "$home/roots"
chmod 555 "$home/roots"
echo "$home/roots" >"$L/roots"
go sudo "IOGRID_BIN_DIR=$home/roots"
same "$rc" 1 "a folder of root in one of the person"
grep -q "has to belong to me: sudo chown -h me '$home/roots'" "$work/out" || fail "it does not say what to do"
echo "passed: the program in a folder of the person is his own business"

# A service of the system.
new_machine
state=$L/var/lib/iogrid
an_identity "$state"
rm "$state/notes"
offer 0.1.4
go me
same "$rc" 0 "a service of the system"
runs_as iogrid "a service of the system"
snapshot "$state" >"$work/before"
echo "# older" >>"$system_unit"
cp "$system_unit" "$work/unit"
offer 0.1.5 broken
go me
same "$rc" 3 "a service of the system, and the new program does not come up"
cmp "$system_unit" "$work/unit" || fail "another service file has come back"
same "$(snapshot "$state")" "$(cat "$work/before")" "the state folder of the service after going back"
runs_as iogrid "the service after going back"
grep -q "^mktemp\|^cat $L/root/iogrid\.[^ ]*/service\.1 " "$L/by-root" || fail "the copy is not in the folder of root"
# A run that was cut off has left one.
mkdir "$L/root/iogrid.abc123"
go me
same "$rc" 3 "the same once more"
grep -q "is still there: $L/root/iogrid.abc123 Only root can read it" "$work/out" || fail "it does not name the copy of another run"
rm -r "$L/root/iogrid.abc123"
# It gets another folder.
offer 0.1.6
go me "IOGRID_STATE_DIR=$L/var/lib/iogrid-2"
same "$rc" 0 "a service that gets another folder"
same "$(cat "$L/var/lib/iogrid-2/key.pem")" "its key.pem" "the key in the other folder"
runs_as iogrid "a service that gets another folder"
# But not below one that the person can change.
echo "$L/opt/mine" >>"$L/persons"
mkdir "$L/opt/mine"
go me "IOGRID_STATE_DIR=$L/opt/mine/iogrid"
same "$rc" 1 "a state folder below one of the person"
grep -q "Others than root can change $L/opt/mine, .*Leave IOGRID_STATE_DIR out" "$work/out" || fail "it does not say what to do"
go me "IOGRID_BIN_DIR=$L/opt/mine/bin"
same "$rc" 1 "the program of the service in a folder of the person"
grep -q "Leave IOGRID_BIN_DIR out" "$work/out" || fail "it does not say what to do"
# Nor the folder of the person itself or one of root in it, by its name or by a link. Nothing is
# written there.
mkdir -p "$L/opt/mine-too/roots"
echo "$L/opt/mine-too" >>"$L/persons"
echo "$L/opt/mine-too/roots" >>"$L/roots"
ln -s "$L/opt/mine" "$L/opt/to-mine"
ln -s "$L/opt/mine-too/roots" "$L/opt/through-mine"
for how in me sudo; do
    for folder in mine to-mine through-mine; do
        go "$how" "IOGRID_STATE_DIR=$L/opt/$folder"
        same "$rc" 1 "$how: the state folder is $folder of the person"
        grep -q "Leave IOGRID_STATE_DIR out, or name a folder" "$work/out" || fail "$how: it does not say what to do"
        same "$(find "$L/opt/mine" "$L/opt/mine-too" -type f)" "" "$how: what is in the folder of the person"
    done
done
# Some systems let a group write in the usual folder of the program. It is the same one by its name.
chmod 775 "$bin"
for folder in "$bin" "$bin/"; do
    go me "IOGRID_BIN_DIR=$folder"
    same "$rc" 0 "the usual folder of the program by its name"
done
chmod 755 "$bin"
# A link of root may lead to another disk, and an update goes on there.
mkdir -p "$L/opt/disk"
ln -s "$L/opt/disk" "$L/opt/link"
for version in 7 8; do
    offer "0.1.$version"
    go me "IOGRID_STATE_DIR=$L/opt/link/iogrid"
    same "$rc" 0 "a state folder by a link of root, 0.1.$version"
done
same "$(cat "$L/opt/disk/iogrid/key.pem")" "its key.pem" "the key on the other disk"
# But not to a folder that somebody else can still make, nor to one that is not there.
ln -s "$L/opt/mine/later" "$L/opt/to-later"
ln -s "$L/opt/later" "$L/opt/to-nothing"
ln -s "$L/opt/circle" "$L/opt/round"
ln -s "$L/opt/round" "$L/opt/circle"
for folder in to-later/iogrid to-later to-nothing circle; do
    go me "IOGRID_STATE_DIR=$L/opt/$folder"
    same "$rc" 1 "the state folder is $folder"
    case "$folder" in
        */*) reason="Others than root can change $L/opt/mine" ;;
        *) reason="$L/opt/$folder is a link, and what it leads to is not there. .*connect that disk .*sudo rm '$L/opt/$folder'" ;;
    esac
    grep -q "$reason" "$work/out" || fail "$folder: it does not say what to do"
    for made in "$L/opt/mine/later" "$L/opt/later"; do
        [ ! -e "$made" ] || fail "$folder: it makes $made"
    done
done
# By now the person can change a folder above the one that the service has: not even an update.
mkdir "$L/opt/plain"
go me "IOGRID_STATE_DIR=$L/opt/plain/iogrid"
same "$rc" 0 "a state folder in one of root"
echo "$L/opt/plain" >>"$L/persons"
go me
same "$rc" 1 "an update, and the person can change a folder above the state folder"
grep -q "Others than root can change $L/opt/plain, .*Repair it: sudo chown root '$L/opt/plain'" "$work/out" || fail "it does not say what to do"
runs_as iogrid "after that"
echo "passed: a service of the system comes back as it was"

# The connection of a machine is its owner's own word, and no command without it brings one.
settings() { find "$L" -name config.toml -exec cat {} +; }
new_machine
offer 0.1.4
go me IOGRID_PAIR_CODE=good
same "$rc" 0 "a machine without options"
same "$(settings)" "" "the settings that nobody has asked for"
go me IOGRID_VPN=0
same "$rc" 0 "a machine that is no VPN exit"
settings | grep -qx 'share_connection = "no"' || fail "IOGRID_VPN=0 does not stop sharing the connection"
echo "passed: only its owner shares the connection of a machine"

# ---- a VPN exit on a Linux that comes without iptables ----
stand_in apt-get <<'EOF'
#!/bin/sh
[ "$ME_NOW" = root ] || { echo "only root may do that"; exit 100; }
printf '%s\n' "$*" >>"$L/packages"
case "$*" in
    *install*)
        [ ! -e "$L/no-package" ] || { echo "E: Unable to locate package"; exit 100; }
        printf '#!/bin/sh\n' >"${0%/*}/stand-in-iptables"
        chmod 755 "${0%/*}/stand-in-iptables" ;;
esac
EOF
# A kernel that has what iptables needs, or not ($L/old-kernel).
stand_in modprobe <<'EOF'
#!/bin/sh
[ "$ME_NOW" = root ] && [ ! -e "$L/old-kernel" ]
EOF
new_machine
touch "$L/tun" "$L/no-package"
offer 0.1.4
go me IOGRID_PAIR_CODE=good IOGRID_VPN=1 IOGRID_WAN_IFACE=eth0 IOGRID_PUBLIC_IP=203.0.113.7
same "$rc" 1 "a system that has no such package"
grep -q "Your system could not get iptables. Install that and run this again" "$work/out" || fail "it does not say what is missing"
[ ! -e "$system_unit" ] || fail "there is a service, and nothing should have changed"
rm "$L/no-package" "$L/packages"
# Without HOME, as at the first start of a machine that sets itself up.
go me IOGRID_PAIR_CODE=good IOGRID_VPN=1 IOGRID_WAN_IFACE=eth0 IOGRID_PUBLIC_IP=203.0.113.7 HOME=
same "$rc" 0 "a VPN exit on a system without iptables"
same "$(tr '\n' ',' <"$L/packages")" "-q update,-qy install iptables," "what the system was asked for"
grep -q "A VPN exit needs iptables. Your system gets that now: apt-get -qy install iptables" "$work/out" || fail "it does not say what it gets"
grep -q "^AmbientCapabilities=CAP_NET_ADMIN" "$system_unit" || fail "the service is no VPN exit"
! grep -q "Restart this machine" "$work/out" || fail "it wants a restart that changes nothing"
rm "$L/packages"
# The package came with a newer kernel, and the one that runs lacks what iptables needs.
touch "$L/old-kernel"
mkdir -p "$L/lib/modules/6.12/extra"
touch "$L/lib/modules/6.12/extra/xt_MASQUERADE.ko.xz"
go me
same "$rc" 0 "an update of it"
[ ! -e "$L/packages" ] || fail "an update asks the system for packages again"
grep -q "Restart this machine once" "$work/out" || fail "it does not say that only a restart opens the VPN"
# No kernel here has it: a restart would not help, so nobody is sent to do one.
rm -r "$L/lib/modules"
go me
same "$rc" 0 "a kernel of its own"
! grep -q "Restart this machine" "$work/out" || fail "it wants a restart that does not help"
rm "$L/old-kernel" "$work/bin/modprobe"
rm "$work/bin/stand-in-iptables"
echo "passed: a VPN exit gets what its Linux comes without"

# ---- programs of customers ----
place_unit=$L/etc/systemd/system/iogrid-programs.service
tools=$L/usr/local/lib/iogrid-programs
place_runs() { # <what>
    alive "$(cat "$L/units/place/pid")" || fail "$1: the place does not run"
    [ -e "$L/units/place/enabled" ] || fail "$1: the place does not start by itself"
    same "$(cat "$L/place-is")" root "$1: the account of the place"
    same "$(ls -d "$tools"*)" "$tools" "$1: folders of tools"
    # What customers bring stays in its memory.
    for line in MemorySwapMax=0 LimitCORE=1; do grep -qx "$line" "$place_unit" || fail "$1: the unit has no $line"; done
}
# Who has the program already gets a service of the system and stays the same provider.
new_machine
offer 0.1.4
go me IOGRID_PAIR_CODE=good
same "$rc" 0 "a provider"
for file in "$place_unit" "$tools"; do [ ! -e "$file" ] || fail "$file is there, and nobody has said yes"; done
offer 0.1.5 no-place
go me IOGRID_PROGRAMS=1
same "$rc" 1 "a program that has no place"
grep -q "does not run programs of customers. Nothing was changed" "$work/out" || fail "it does not say why"
runs_as me "after a program that has no place"
offer 0.1.6
cp "$gvisor/gvisor.tar.bz2" "$work/good"
echo more >>"$gvisor/gvisor.tar.bz2"
go me IOGRID_PROGRAMS=1
same "$rc" 2 "another file than that of the maker"
grep -q "a checksum is wrong" "$work/out" || fail "it does not say why"
same "$(ls "$L/usr/local/lib")" "" "what a wrong file leaves"
runs_as me "after a wrong file"
cp "$work/good" "$gvisor/gvisor.tar.bz2"
go me IOGRID_PROGRAMS=1
same "$rc" 0 "programs switched on"
runs_as iogrid "programs switched on"
place_runs "programs switched on"
same "$(cat "$L/var/lib/iogrid/key.pem")" "a new key" "the key of a provider who switches programs on"
settings | grep -qx 'programs = "1"' || fail "the settings do not say it"
same "$(cat "$tools/gvisor-bin/gvisor_sentry" "$tools/containerd" "$tools/ctr")" "this is gvisor-bin/gvisor_sentry
this is bin/containerd
this is bin/ctr" "the tools"
same "$(cd "$tools" && echo *)" "containerd ctr gvisor-bin iogrid-place made-of runsc" "all that is there"
same "$(/usr/bin/readlink "$tools/iogrid-place")" "$bin/iogridd" "the program of the place"

# An update needs no option and does not fetch the same tools again.
mv "$work/www/gvisor" "$work/www/away"
offer 0.1.7
go sudo
same "$rc" 0 "an update with programs"
place_runs "an update with programs"
runs_as iogrid "an update with programs"
mv "$work/www/away" "$work/www/gvisor"

# With other tools, and the new program or its place does not come up: the old ones run again.
for what in broken broken-place; do
    echo "gvisor of before" >"$tools/made-of"
    echo "# older" >>"$place_unit"
    snapshot "$L/usr/local" >"$work/before"
    cp "$place_unit" "$work/unit"
    offer 0.1.8 "$what"
    go me
    same "$rc" 3 "$what: an update with programs"
    same "$(snapshot "$L/usr/local" | grep -v iogridd.old)" "$(grep -v iogridd.old "$work/before")" "$what: program and tools after going back"
    cmp "$place_unit" "$work/unit" || fail "$what: another service file of the place has come back"
    place_runs "$what: after going back"
    runs_as iogrid "$what: after going back"
done

# On a computer that never had it nothing is left.
new_machine
offer 0.1.4 broken-place
go me IOGRID_PAIR_CODE=good IOGRID_PROGRAMS=1
same "$rc" 3 "a new machine, and the place does not come up"
same "$(find "$L/usr" "$L/etc" "$L/var" -type f; ls "$L/usr/local/lib")" "" "what is left"
[ ! -e "$L/service-account" ] || fail "the account is left"

# A system without what holds a program to its limits.
rm "$L/sys/fs/cgroup/cgroup.controllers"
go me IOGRID_PAIR_CODE=good IOGRID_PROGRAMS=1
same "$rc" 1 "a system without control groups of version 2"
touch "$L/sys/fs/cgroup/cgroup.controllers"

# The owner ends it.
offer 0.1.9
go me IOGRID_PAIR_CODE=good IOGRID_PROGRAMS=1
same "$rc" 0 "a new machine with programs"
pid=$(cat "$L/units/place/pid")
mkdir "$L/var/lib/iogrid-programs"
go me IOGRID_PROGRAMS=0
same "$rc" 0 "programs switched off"
! alive "$pid" || fail "the place still runs"
for left in "$place_unit" "$tools" "$L/var/lib/iogrid-programs" "$L/units/place/enabled"; do
    [ ! -e "$left" ] || fail "$left is still there"
done
settings | grep -qx 'programs = "0"' || fail "the settings do not say it"
runs_as iogrid "programs switched off"
echo "passed: programs of customers, from the owner's yes to his no"

# ---- new versions that come by themselves ----
updater=$bin/iogrid-update
update_unit=$L/etc/systemd/system/iogrid-update
notes=$L/usr/local/lib/iogrid-update
version_is() { same "$("$bin/iogridd" version)" "iogridd $1 (test)" "$2: the program"; }
job_waits() { # <what>
    same "$(cd "$L/units/update" && echo *)" "iogrid-update.path.enabled iogrid-update.path.runs iogrid-update.timer.enabled iogrid-update.timer.runs" \
        "$1: what starts the job"
}
no_job() { # <what>
    same "$rc" 0 "$1"
    same "$(ls -d "$update_unit".* "$notes" "$updater" "$L/units/update/"* 2>/dev/null)" "" "$1: what is there of the job"
}
job_files() { sha256sum "$update_unit".* "$updater" "$notes/job/journal"; }
# As that job calls it, when it has got a version: fetched <version> [broken], by_itself NAME=value...
fetched() {
    offer "$@"
    mkdir -p "$notes/job/new"
    /usr/bin/install -m 755 "$work/www/latest/iogridd-linux-amd64" "$notes/job/new/iogridd"
    echo "{}" >"$notes/job/journal"
}
by_itself() {
    rc=0
    : >"$L/by-root"
    : >"$L/update-calls"
    env -i "PATH=$work/bin:$PATH" "L=$L" ME_NOW=root "TMPDIR=$L/tmp" "HOME=$L/root" "IOGRID_BIN_DIR=$bin" "IOGRID_STATE_DIR=$state" "$@" \
        timeout 120 /bin/sh "$work/install.sh" update "$notes/job/new" </dev/null >"$work/out" 2>&1 || rc=$?
    root_stays_out "by itself, $*"
    same "$(find "$L/tmp" "$L/root" -mindepth 1 -maxdepth 1 ! -name '.*')" "" "by itself, $*: copies that are left"
    same "$(cat "$L/update-calls")" "" "by itself, $*: what it does with the job that has started it"
}

for kind in person system; do
    new_machine
    state=$home/.iogrid account=me whose=SUDO_USER=me
    if [ "$kind" = system ]; then
        state=$L/var/lib/iogrid account=iogrid whose=ANOTHER=1
        an_identity "$state"
        rm "$state/notes"
    fi
    offer 0.1.7
    go me IOGRID_PAIR_CODE=good
    same "$rc" 0 "$kind: a new machine"
    runs_as "$account" "$kind: a new machine"
    job_waits "$kind: a new machine"
    [ "$updater" -ef "$bin/iogridd" ] || fail "$kind: root gets new versions with another program"
    grep -qx "PathChanged=$state/update-wanted" "$update_unit.path" || fail "$kind: the job looks for the wish elsewhere"
    for line in "ExecStart=$updater update-host" "Environment=\"IOGRID_STATE_DIR=$state\"" "Environment=\"IOGRID_BIN_DIR=$bin\""; do
        grep -qxF "$line" "$update_unit.service" || fail "$kind: the unit of the job has no $line"
    done
    same "$(grep -c '^Environment="SUDO_USER=me"$' "$update_unit.service")" "$([ "$kind" = system ] && echo 0 || echo 1)" "$kind: whose service it is"

    # The new one does not come up. The job that has started this is still there, with its files.
    snapshot "$state" >"$work/before"
    fetched 0.1.8 broken
    job_files >"$work/job"
    by_itself "$whose"
    same "$rc" 3 "$kind: a version that does not come up"
    version_is 0.1.7 "$kind: after going back"
    same "$(snapshot "$state")" "$(cat "$work/before")" "$kind: the state folder after going back"
    runs_as "$account" "$kind: after going back"
    same "$(job_files)" "$(cat "$work/job")" "$kind: the files of the job after going back"

    # The next one works. In the folder of the service root does nothing: what lies there may lead
    # anywhere. It only takes away what the version that failed has made.
    fetched 0.1.9
    by_itself "$whose"
    same "$rc" 0 "$kind: a new version"
    version_is 0.1.9 "$kind: a new version"
    same "$("$updater" version)" "iogridd 0.1.7 (test)" "$kind: what gets new versions, until the new one has proved itself"
    same "$(snapshot "$state")" "$(cat "$work/before")" "$kind: the state folder after a new version"
    runs_as "$account" "$kind: a new version"
    job_waits "$kind: a new version"
    root_stays_out "$kind: a new version" "$state"
    [ ! -e "$L/asked" ] || fail "$kind: it asks for customers, and the job has waited for their end"

    # What somebody has started by hand would end with the job, so it comes later.
    fetched 0.1.10
    /usr/bin/install -m 755 "$bin/iogridd" "$L/opt/iogridd"
    by_hand root "$L/opt/iogridd" --state-dir "$state" run
    ran=$(ls "$L/procs")
    by_itself "$whose"
    same "$rc" 1 "$kind: another program that somebody has started"
    grep -q "started another iogridd by hand (process .*Nothing was changed" "$work/out" || fail "$kind: it does not say why"
    same "$(ls "$L/procs")" "$ran" "$kind: what runs meanwhile"
    version_is 0.1.9 "$kind: another program that somebody has started"
    stop_all
    # Nor does it take the identity of anybody else.
    rm "$state/cert.pem"
    an_identity "$home/hand"
    by_itself "$whose"
    same "$rc" 1 "$kind: a machine that is not paired"
    grep -q "This machine is not paired. Nothing was changed" "$work/out" || fail "$kind: it does not say why"
done
echo "passed: a new version comes by itself, and one that does not come up goes"

# By hand meanwhile: not two at a time. After that the one by hand counts, and forgets the rest.
new_machine
state=$home/.iogrid
offer 0.1.7
go me IOGRID_PAIR_CODE=good
fetched 0.1.8
/bin/sleep 1000 &
echo "$!" >"$L/update-pid"
disown
job_files >"$work/job"
for how in me sudo; do
    go "$how"
    same "$rc" 1 "$how: the command while a new version comes"
    grep -q "This computer is updating itself right now. Nothing was changed" "$work/out" || fail "$how: it does not say why"
    same "$(job_files)" "$(cat "$work/job")" "$how: the files of the job meanwhile"
    job_waits "$how: the command while a new version comes"
done
kill "$(cat "$L/update-pid")"
# It begins while the command asks and fetches: that of root goes on.
rm "$notes/job/journal"
/bin/sh -c 'trap "echo {} >\"$1\"; exit" TERM; while :; do /bin/sleep 0.1; done' job "$notes/job/journal" &
echo "$!" >"$L/update-pid"
disown
go me
same "$rc" 1 "the command when a new version has just begun"
grep -q "This computer is updating itself right now. Nothing was changed" "$work/out" || fail "it does not say why"
version_is 0.1.7 "when a new version has just begun"
runs_as me "when a new version has just begun"
job_waits "when a new version has just begun"
# It only fetches: that is ended.
rm "$notes/job/journal"
/bin/sleep 1000 &
other=$!
echo "$other" >"$L/update-pid"
disown
go me
same "$rc" 0 "the command while a new version is fetched"
! alive "$other" || fail "two at a time"
version_is 0.1.8 "the command while a new version is fetched"
[ ! -e "$notes" ] || fail "what is noted of the versions before is still there"
[ "$updater" -ef "$bin/iogridd" ] || fail "root gets new versions with another program"
job_waits "the command while a new version is fetched"
offer 0.1.9 broken
go me
same "$rc" 3 "the command, and the program does not come up"
cmp -s "$updater" "$bin/iogridd" || fail "going back leaves another program of root"
job_waits "the command, and the program does not come up"
# The program works without it.
offer 0.1.9
touch "$L/no-enable"
go me
same "$rc" 0 "a system that does not take the job"
grep -q "New versions of the program will not come by themselves" "$work/out" || fail "it does not say so"
rm "$L/no-enable"
echo "passed: the command and the job of root are never at work together"

# Where it cannot be, nothing of it stays: a build without our key, a program of the package
# manager, and a folder that others can change.
go me
job_waits "once more"
offer 0.1.10 no-key
go me
no_job "a build without our key"
offer 0.1.11
go me
job_waits "a build with our key"
mkdir -p "$L/usr/lib/systemd/user"
touch "$L/usr/lib/systemd/user/iogridd.service"
go me
no_job "a program of the package manager"
for folder in "$L/opt/shared" "$home/bin"; do
    new_machine
    mkdir -p "$L/opt/shared"
    chmod 775 "$L/opt/shared"
    go me IOGRID_PAIR_CODE=good "IOGRID_BIN_DIR=$folder"
    no_job "the program in $folder"
    [ ! -e "$folder/iogrid-update" ] || fail "root would start what lies in $folder"
    [ "$folder" = "$home/bin" ] \
        || grep -q "do not come by themselves, because others than root can change $folder. Leave IOGRID_BIN_DIR out" "$work/out" \
        || fail "$folder: it does not say why"
done
# The usual folder is no exception, but the service itself runs from there.
for kind in person system; do
    new_machine
    [ "$kind" = person ] || an_identity "$L/var/lib/iogrid"
    go me IOGRID_PAIR_CODE=good
    job_waits "$kind: the usual folder"
    chmod 775 "$bin"
    go me
    no_job "$kind: a group can write in the usual folder"
    grep -q "others than root can change $bin. Repair it: sudo chown root '$bin'; sudo chmod go-w '$bin'. Then run this" "$work/out" \
        || fail "$kind: it does not say what to do"
    chmod 755 "$bin"
    go me
    job_waits "$kind: the usual folder after the repair"
done
echo "passed: only a program that is root's alone is changed by root"

# The unit of a person's own service is the person's. Whatever it names as the state folder, no word and no line of it gets
# into the unit that root runs.
new_machine
offer 0.1.12
go me IOGRID_PAIR_CODE=good
same "$rc" 0 "before somebody writes into the unit of the person"
sha256sum "$update_unit".* >"$work/job"
cp "$unit" "$work/unit"
one="$home/.iogrid\" \"LD_PRELOAD=$home/e.so"
two=$(printf '%s"\nEnvironment="IOGRID_STATE_DIR=ExecStartPre=%s"\nEnvironment="IOGRID_STATE_DIR=x' "$home/.iogrid" "$home/e")
for name in "$one" "$two" "$home/%h" "$home/\`id\`" "$home/\$HOME" "of-nobody"; do
    { grep -v IOGRID_STATE_DIR "$work/unit"; printf 'Environment="IOGRID_STATE_DIR=%s"\n' "$name"; } >"$unit"
    for how in me sudo; do
        go "$how"
        same "$rc" 1 "$how: the unit of the person names $name"
        grep -qF "$unit names" "$work/out" || fail "$how: $name: another reason"
        same "$(sha256sum "$update_unit".*)" "$(cat "$work/job")" "$how: $name: the job of root"
    done
done
go me "IOGRID_STATE_DIR=$one"
same "$rc" 1 "a name like that said by hand"
# It says what helps: the line corrected, or the file gone.
for help in corrected gone; do
    if [ "$help" = corrected ]; then cp "$work/unit" "$unit"; else rm "$unit"; fi
    go sudo
    same "$rc" 0 "the file of the person is $help"
    runs_as me "the file of the person is $help"
    grep -qxF "Environment=\"IOGRID_STATE_DIR=$state\"" "$update_unit.service" || fail "the job of root has another folder: $help"
    ! grep -q "LD_PRELOAD\|ExecStartPre" "$update_unit.service" || fail "a line of the person in the unit of root: $help"
done
echo "passed: what the person writes into his own unit gets nothing into the one of root"
