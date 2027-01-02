#!/bin/sh
# Installs or updates the iogrid provider program (iogridd) on macOS and Linux.
#
#   first time   the command with your code, from https://iogrid.org/onboard:
#                  curl -fsSL https://iogrid.org/install/mac   | IOGRID_PAIR_CODE=<code> sh
#                  curl -fsSL https://iogrid.org/install/linux | IOGRID_PAIR_CODE=<code> sh
#                  wget -qO- https://iogrid.org/install/linux  | IOGRID_PAIR_CODE=<code> sh   (Alpine)
#   update       the same command without the code. On a Mac and on a Linux with systemd a new
#                version comes by itself (docs/adr/0012 and 0029)
#
# Run it as yourself. It calls sudo for the steps that need root, so that the code is
# on no command line and not in the environment of root. Where there is no sudo, root
# can run it. On a Mac you have to be an administrator: the program runs as a service of
# the system in an account of its own (_iogrid), which sees of your files only what every
# account of the Mac may see. An identity that an older version had in your ~/.iogrid
# moves there.
#
# It downloads the program, checks it, asks the server if the code is good, and
# starts the service. If the new program does not come up, the old one is put back.
# When it runs, the code is used and this machine is paired. An existing state folder
# is used as it is.
#
# Options, given like IOGRID_PAIR_CODE. The program keeps the ones marked with *
# in its settings, so an update does not need them again.
#   IOGRID_VERSION=0.1.4        this version instead of the newest one
#   IOGRID_KEEP_AWAKE=1       * Mac: do not sleep while on mains power. A Mac that
#                               takes builds does so without this line; 0 lets it
#                               sleep, and it hears of no order then. The switch is
#                               on the page of `iogridd services` too
#   IOGRID_IOS_RUNNER=tart    * Mac: build iOS apps for others, each build in a
#                               virtual machine of its own (tart), or straight
#                               on this Mac, without isolation (native), or not
#                               at all (off). Without it the installer asks once
#                               where somebody can answer, and otherwise it is off.
#                               A Mac with 8 GB of memory builds nothing: there the
#                               installer asks whether it may run Android phones
#   IOGRID_VPN=1              * Linux: be a VPN exit, so that customers use the
#                               internet through this machine's connection.
#                               Installs a system service; the machine needs a
#                               public address
#   IOGRID_WAN_IFACE, IOGRID_PUBLIC_IP
#                             * VPN exit: network interface and public address,
#                               if the installer finds the wrong ones
#   IOGRID_REGION             * VPN exit: region, normally us-east-1
#   IOGRID_PROGRAMS=1         * Linux: run programs of customers, each one locked in
#                               by gVisor and without any network. Installs two
#                               system services and about 300 MB of tools in
#                               /usr/local/lib/iogrid-programs; the owner's own Docker
#                               is not touched. 0 ends it and removes all of that.
#                               Mac with an Apple chip: answer with ioGrid's own AI
#                               models on its graphics chip, each program in a
#                               sandbox. They take about 2 GB of the disk, 5 GB on
#                               a Mac with 16 GB of memory. The program fetches
#                               them itself, if 40 GB stay free after that or what
#                               you have set; 0 ends it and deletes them
#   IOGRID_STATE_DIR            state folder, normally ~/.iogrid, on a Mac
#                               /private/var/iogrid; an update finds the one that
#                               the service uses
#   IOGRID_BIN_DIR              folder of the program
#   IOGRID_RELEASE_URL          other download server
#   IOGRID_COORDINATOR_URL      other iogrid server to pair with
#   IOGRID_CHANGE_ACCOUNT=1     the machine is paired, and the code comes from
#                               another account: move the machine there
#   IOGRID_WAIT=<minutes>       something runs here for a customer: wait so long for its
#                               end, normally 60 minutes, and then change nothing. A
#                               phone tells its user and closes within some minutes. 0
#                               does not wait and cuts it. Without this the installer
#                               asks where somebody can answer
#   IOGRID_PROGRAM_FILE         install this file instead of downloading one
#                               (the macOS package uses it)
#
# Exit codes: 0 done, 1 cannot install here, 2 download or checksum failed,
# 3 the new program did not come up, 4 the code was not accepted, 130 interrupted.
# Unless it is 0, the code is unused, and program, service, settings and what ran are
# as they were before. One exception: the pairing is the last step. If only that
# fails, or a machine that is paired already gets a code that is not taken, the new
# program stays, and the output says how to go on. On a Mac that had the
# service before, the two tools for IOGRID_IOS_RUNNER=tart stay in any case; 'iogridd
# uninstall' removes them.
#
# POSIX sh. installer/README.md says how it is tested.

set -eu

RELEASE_URL="${IOGRID_RELEASE_URL:-https://releases.iogrid.org}"
COORDINATOR_URL="${IOGRID_COORDINATOR_URL:-}"
VERSION="${IOGRID_VERSION:-latest}"
PROGRAM_FILE="${IOGRID_PROGRAM_FILE:-}"
CODE="${IOGRID_PAIR_CODE:-}"
WANT_VPN="${IOGRID_VPN:-}"
WANT_PROGRAMS="${IOGRID_PROGRAMS:-}"
ONBOARD_URL=https://iogrid.org/onboard

# Behind "linux" in the name of the file: empty, or -musl.
LIBC=
UNIT=iogridd.service
SYSTEM_UNIT=/etc/systemd/system/$UNIT
# systemd, or openrc: Alpine and others have that, with one file for each service. Its name is also in
# daemon/crates/platform-linux/src/lib.rs.
INIT=systemd
OPENRC_SERVICE=/etc/init.d/iogridd
SERVICE_USER=iogrid
# Linux: the place for programs of customers, a service of root (docs/adr/0014). Its tools, what it
# keeps on the disk, and where it answers. The same names are in
# daemon/crates/workload-program/src/host.rs.
PLACE=iogrid-programs.service
PLACE_UNIT=/etc/systemd/system/$PLACE
PLACE_TOOLS=/usr/local/lib/iogrid-programs
PLACE_DISK=/var/lib/iogrid-programs
PLACE_SOCKET=/run/iogrid-programs/place.sock
# Linux with systemd: the job of root that gets new versions of the program and puts them in, what
# starts it, and the folder with what it notes. The same names are in
# daemon/crates/platform-linux/src/update_host.rs.
UPDATE_JOB=iogrid-update
UPDATE_UNIT=/etc/systemd/system/$UPDATE_JOB
UPDATE_NOTES=/usr/local/lib/iogrid-update
# Only our .deb and .rpm bring this file. Their program is the package manager's.
PACKAGE_UNIT=/usr/lib/systemd/user/iogridd.service
# macOS: the service, and a second one that starts virtual machines for it. macOS gives
# those the keys of their hardware only if launchd itself has started them. The third one is
# root: it fetches the tools for them when the owner says yes later, in his browser. The same
# names are in daemon/crates/platform-mac/src.
LABEL=org.iogrid.daemon
VM_HOST=org.iogrid.vm-host
TOOLS_HOST=org.iogrid.tools
# The fourth one, root too, gets new versions of the program and puts them in.
UPDATE_HOST=org.iogrid.update
# 1: that one has started this script.
BY_ITSELF=0
DAEMONS=/Library/LaunchDaemons
# Everybody sees it: the socket for 'iogridd status' and 'iogridd pause', and who has
# installed this and may use them.
PUBLIC="/Library/Application Support/iogrid"
# What launchd knows of the icon at the top of the screen, in the home folder of the person.
ICON=Library/LaunchAgents/io.iogrid.statusbar.plist
# The tools for iOS builds. The folder belongs to root, and so do those above it.
TOOLS=/usr/local/libexec/iogrid
# The PATH of the service: Tart finds Softnet through it. No folder that may belong to a
# person, as those of Homebrew do: what is in there would run in the account of the service.
MAC_PATH=$TOOLS:/usr/bin:/bin:/usr/sbin:/sbin
# All that iogridd may have in its state folder. The same names are in service.rs.
STATE_NAMES='config.toml connect.json cert.pem key.pem bearer.txt wg.key signing.key provider_id adopted-from paused run ios-builds iogridd.log vm.sock program.sock update-wanted ios-image tart tart-incoming ai ai-marks share-internet-yes share-internet-limits.json share-internet-asks-again share-my-internet share-my-internet-limits.json share-my-internet-month.json kept.json sign-in-help.json Library .CFUserTextEncoding'

# Nobody may be reading any more (ssh is gone, "| tee" was stopped): go on. In a shell
# of its own, because the sh of macOS (bash 3.2) keeps a line that it could not write,
# and every later $( ) and pipe would begin with it.
say() { (printf '[iogrid] %s\n' "$*") || true; }
warn() { (printf '[iogrid] %s\n' "$*" >&2) || true; }
die() {
    code=$1
    shift
    warn "$*"
    exit "$code"
}

# ---------------------------------------------------------------------------
# Who and where
# ---------------------------------------------------------------------------

look_around() {
    case "$(uname -s)" in
        # All that this script needs is there. In other folders a person can put programs,
        # and root would run them.
        Darwin) OS=darwin PATH=/usr/bin:/bin:/usr/sbin:/sbin ;;
        Linux) OS=linux ;;
        MINGW* | MSYS* | CYGWIN*) die 1 "On Windows use PowerShell; the command is on $ONBOARD_URL" ;;
        *) die 1 "There is no iogrid program for $(uname -s)." ;;
    esac
    case "$(uname -m)" in
        arm64 | aarch64) ARCH=arm64 ;;
        x86_64 | amd64) ARCH=amd64 ;;
        *) die 1 "There is no iogrid program for the processor $(uname -m)." ;;
    esac

    # The program works for the person, also when this command runs with sudo.
    ME=$(id -un)
    PERSON=$ME
    if [ "$(id -u)" = 0 ] && [ -n "${SUDO_USER:-}" ]; then
        PERSON=$SUDO_USER
    fi
    OWNER=$PERSON
    PERSON_HOME=$(home_of "$PERSON")

    SYSTEM=0
    if [ "$OS" = linux ]; then
        # musl: another C library than the one that the usual program for Linux needs.
        if [ -e "/lib/ld-musl-$(uname -m).so.1" ] && [ ! -e /etc/ld.so.cache ]; then LIBC=-musl; fi
        if [ ! -d /run/systemd/system ] && [ -d /run/openrc ] && [ -x /sbin/openrc-run ]; then
            INIT=openrc SYSTEM_UNIT=$OPENRC_SERVICE
        fi
        [ "$INIT" = openrc ] || [ -d /run/systemd/system ] \
            || die 1 "This system runs neither systemd nor OpenRC. Take the program from https://iogrid.org/install, pair it with 'iogridd pair', which asks for the code, and let your own service manager start 'iogridd run'."
        PROGRAM=${IOGRID_BIN_DIR:-/usr/local/bin}/iogridd
        COPIES=/root
        # A link has no rights of its own on Linux.
        # shellcheck disable=SC2016 # expanded by the shell that answers
        WHOSE='{ test -L "$1" && stat -c "%u 0" "$1" || stat -c "%u %a" "$1"; } 2>/dev/null'
        if [ "$INIT" = openrc ] || [ "$WANT_VPN" = 1 ] || [ "$WANT_PROGRAMS" = 1 ] || [ "$PERSON" = root ] || [ -d /var/lib/iogrid ] \
            || [ -d /var/lib/iogridd ] || { [ -f "$SYSTEM_UNIT" ] && ! is_dead_unit; }; then
            SYSTEM=1
            OWNER=root
        fi
    else
        SYSTEM=1
        OWNER=root
        SERVICE_USER=_iogrid
        DELETE_ACCOUNT="sudo dscl . -delete /Users/$SERVICE_USER; sudo dscl . -delete /Groups/$SERVICE_USER"
        PROGRAM=${IOGRID_BIN_DIR:-/usr/local/iogrid}/iogridd
        LOG=/private/var/log/iogrid/iogridd.log
        UPDATE_NOTES=$(dirname "$PROGRAM")/update
        COPIES=/private/var/root
        # shellcheck disable=SC2016 # expanded by the shell that answers
        WHOSE='stat -f "%u %Lp" "$1" 2>/dev/null'
    fi
    NEW=$PROGRAM.new
    OLD=$PROGRAM.old
    # The program of the job of root that gets new versions. The journal is there while it changes this one.
    UPDATER=$(dirname "$PROGRAM")/iogrid-update
    JOURNAL=$UPDATE_NOTES/journal
    [ "$OS" = darwin ] || JOURNAL=$UPDATE_NOTES/job/journal

    # The service that is here names its state folder, and an older one of the person the
    # folder that this one takes over.
    named=$(state_in "$(service_files | sed -n 1p)")
    earlier=$(old_service_files | while read -r file; do state_in "$file"; done | sed -n 1p)
    if [ "$OS" = darwin ]; then
        STATE=/private/var/iogrid
    elif [ "$SYSTEM" = 1 ]; then
        STATE=/var/lib/iogrid
        if [ ! -d "$STATE" ] && [ -d /var/lib/iogridd ]; then
            STATE=/var/lib/iogridd
        fi
    else
        STATE=$PERSON_HOME/.iogrid
    fi
    STATE=${IOGRID_STATE_DIR:-${named:-$STATE}}
    if ! is_plain "$STATE"; then
        shown=$(printf '%s' "$STATE" | LC_ALL=C tr -cd ' -~')
        [ -z "${IOGRID_STATE_DIR:-}" ] || die 1 "IOGRID_STATE_DIR is a full path without quotes, % and the like, not '$shown'. Nothing was changed."
        die 1 "$(service_files | sed -n 1p) names '$shown' as the state folder, and that is no folder of iogridd. Nothing was changed. Correct the line with IOGRID_STATE_DIR there, or delete that file, and run this again."
    fi

    # A system service needs root, and so does the program, unless its folder is the
    # person's own. Then the person writes it, also when this runs with sudo.
    SUDO=sudo
    [ "$(id -u)" != 0 ] || SUDO=
    PROGRAM_OF=root
    if [ "$SYSTEM" = 0 ] && is_persons "$(dirname "$PROGRAM")"; then
        PROGRAM_OF=$PERSON
        SUDO=
    fi
}

# "sudo true" and not "sudo -v": -v asks for a password where the rules need none
# for any command, and there it often is that nobody has one.
get_sudo() {
    SUDO=sudo
    if [ "$OS" = darwin ]; then
        instead="The account must be an administrator of this Mac."
    else
        instead="Without sudo: become root with 'su -' and run the same command there."
    fi
    command -v sudo >/dev/null || die 1 "This needs root, and there is no sudo here. Nothing was changed. $instead"
    say "Your password may be needed: $1"
    sudo true || die 1 "Nothing was changed. Over ssh, sudo needs a terminal: ssh -t. $instead"
}

# A machine that sets itself up at its first start (cloud-init) has no HOME.
home_of() {
    if [ "$1" = "$ME" ] && [ -n "${HOME:-}" ]; then
        printf '%s\n' "$HOME"
    elif [ "$OS" = darwin ]; then
        dscl . -read "/Users/$1" NFSHomeDirectory | sed 's/^NFSHomeDirectory: //'
    else
        getent passwd "$1" | cut -d: -f6
    fi
}

# The folder, or the next one above it that exists.
nearest() {
    folder=$1
    while [ ! -d "$folder" ]; do folder=$(dirname "$folder"); done
    printf '%s\n' "$folder"
}

# sh -c "$WAY" - <folder or file>: it and all folders above it, also where each link on the way
# leads. Whoever can change one of them can put something else in its place, also at the end
# of a link that leads to nothing yet. One that leads in a circle has no end, so this counts.
# shellcheck disable=SC2016 # expanded by the shell that answers
WAY='left=40
way() {
    [ "$1" != "$(dirname "$1")" ] || return 0
    printf "%s\n" "$1"
    if [ -L "$1" ] && { [ -e "$1" ] || [ "$((left -= 1))" -ge 0 ]; }; then
        to=$(readlink "$1")
        [ "${to#/}" != "$to" ] || to=$(dirname "$1")/$to
        way "$to"
    fi
    way "$(dirname "$1")"
}
way "$1"'

# Can the person put something else in the place of this folder?
is_persons() {
    [ "$PERSON" != root ] || return 1
    may=$(as_person sh -c "$WAY" - "$1" | while IFS= read -r folder; do
        ! as_person env test -w "$folder" </dev/null || echo yes
    done)
    [ -n "$may" ]
}

# The state folder that a systemd unit or a file for launchd names.
state_in() {
    [ -f "$1" ] || return 0
    sed -n -e 's/^Environment="IOGRID_STATE_DIR=\(.*\)"$/\1/p' \
        -e 's/^export "IOGRID_STATE_DIR=\(.*\)"$/\1/p' \
        -e 's|.*<key>IOGRID_STATE_DIR</key><string>\(.*\)</string>.*|\1|p' "$1"
}

# A folder whose name goes into files that root reads: units of systemd, files of launchd. Nothing in it may end a value or a
# line there. The unit of a person's own service is the person's, so what it names is asked like what somebody has typed.
is_plain() {
    [ "$1" = "$(printf '%s' "$1" | LC_ALL=C tr -d '\000-\037\177"\\$`%<>&')" ] || return 1
    case "$1" in /*) ;; *) return 1 ;; esac
}

# macOS: where the program of a service file writes its log.
log_in() {
    [ -f "$1" ] || return 0
    sed -n 's|.*<key>StandardOutPath</key><string>\(.*\)</string>.*|\1|p' "$1"
}

# The system unit of an older installer. It named a variable that the program
# never read and started a command that the program did not have.
is_dead_unit() { grep -qs '^Environment=IOGRID_CONFIG=' "$SYSTEM_UNIT"; }

as_root() { $SUDO "$@"; }

as_user() {
    user=$1
    shift
    if [ "$user" = "$ME" ]; then
        "$@"
    elif command -v sudo >/dev/null; then
        sudo -u "$user" -H -- "$@"
    else
        runuser -u "$user" -- "$@"
    fi
}

as_owner() { as_user "$OWNER" "$@"; }
as_person() { as_user "$PERSON" "$@"; }
as_reader() { as_user "$READER" "$@"; }

# Whoever may see the state folder: root for a system service, otherwise the person, also
# when this runs with sudo. Each account works only in folders of its own.
at_state() {
    if [ "$SYSTEM" = 1 ]; then as_root "$@"; else as_person "$@"; fi
}

# Whoever writes the program.
at_program() {
    if [ "$PROGRAM_OF" = root ]; then as_root "$@"; else as_person "$@"; fi
}

# ask <as_root, as_owner or at_state> <line of shell> <its arguments>: $said becomes what the
# line prints. A sudo that refuses prints nothing either, and that must never read
# as "not there" or "empty". So every answer ends with a mark, and without it this
# stops. Not inside $( ), where it could not stop anything.
ask() {
    asked=$1
    question=$2
    shift 2
    said=$("$asked" sh -c "$question
printf ." - "$@") || true
    case "$said" in
        *.) said=$(printf '%s' "${said%.}") ;;
        *) die 1 "sudo was refused, so this machine could not be looked at. Nothing was changed. Run the same command again." ;;
    esac
}

# see <as_root, as_owner or at_state> <-d, -e, -L or -s> <path>
see() {
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask "$1" 'test "$1" "$2" && echo yes' "$2" "$3"
    [ "$said" = yes ]
}

# read_config <state folder>
read_config() {
    reads=as_root
    # Nobody sits in front of it: root follows no link in the folder of the service.
    [ "$OS$BY_ITSELF" != linux1 ] || reads=as_service
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask "$reads" 'cat "$1" 2>/dev/null' "$1/config.toml"
}

has_identity() { see as_owner -s "$1/key.pem" && see as_owner -s "$1/cert.pem"; }

# iogridd_with <program file> <arguments>: with the state folder of the service.
iogridd_with() {
    file=$1
    shift
    as_service env "IOGRID_STATE_DIR=$STATE" "$file" "$@"
}

# Linux: a new version comes by itself, and the service is one of the system.
is_alone() { [ "$OS$SYSTEM$BY_ITSELF" = linux11 ]; }

# Whoever writes into the state folder. On a Mac, and in an update that comes by itself, that is
# the account of the service, so that nothing in its folder can lead root to a file of somebody else.
as_service() {
    if [ "$OS" = darwin ] || is_alone; then as_user "$SERVICE_USER" "$@"; else as_owner "$@"; fi
}

# systemctl for the service of this installation. Everybody may ask, so a sudo that
# refuses is never taken for "not enabled".
ctl() {
    if [ "$SYSTEM" = 0 ]; then
        user_ctl "$@"
        return
    elif [ "$INIT" = openrc ]; then
        rc "$@"
        return
    fi
    case "$1" in
        is-active | is-enabled | show) systemctl "$@" ;;
        *) as_root systemctl "$@" ;;
    esac
}

# The words for systemctl that this script uses, said to OpenRC.
rc() {
    verb=$1 job=iogridd now=0
    for word in "$@"; do [ "$word" != --now ] || now=1; done
    case "$verb" in
        # It reads the file each time, and runs it.
        daemon-reload) [ ! -f "$SYSTEM_UNIT" ] || as_root chmod 755 "$SYSTEM_UNIT" ;;
        is-active) rc-service "$job" status >/dev/null 2>&1 ;;
        is-enabled) rc-update show default 2>/dev/null | grep -q "^ *$job " ;;
        # The process of the program. The file has the one that watches over it.
        show) pgrep -P "$(cat "/run/$job.pid" 2>/dev/null || echo 0)" | sed -n 1p ;;
        enable)
            as_root rc-update --quiet add "$job" default || return 1
            [ "$now" = 0 ] || as_root rc-service --quiet "$job" start
            ;;
        disable)
            [ "$now" = 0 ] || as_root rc-service --quiet --ifstarted "$job" stop || true
            as_root rc-update --quiet del "$job" default
            ;;
        *) as_root rc-service --quiet "$job" "$verb" ;;
    esac
}

# systemctl --user of the person, also from a sudo shell without their session.
user_ctl() {
    as_user "$PERSON" env "XDG_RUNTIME_DIR=/run/user/$(id -u "$PERSON")" systemctl --user "$@"
}

# ---------------------------------------------------------------------------
# Before anything changes
# ---------------------------------------------------------------------------

check_options() {
    case "$CODE" in
        *[!A-Za-z0-9._-]*) die 1 "IOGRID_PAIR_CODE is not a code. Copy the whole command from $ONBOARD_URL" ;;
    esac
    case "$VERSION" in
        latest | v[0-9]* | [0-9]*) ;;
        *) die 1 "IOGRID_VERSION is a version like 0.1.4, not '$VERSION'." ;;
    esac
    case "${IOGRID_IOS_RUNNER:-off}" in
        off | native | tart) ;;
        auto) IOGRID_IOS_RUNNER=off ;; # older instructions; it never was a yes
        *) die 1 "IOGRID_IOS_RUNNER is tart, native or off, not '$IOGRID_IOS_RUNNER'." ;;
    esac
    case "${IOGRID_KEEP_AWAKE:-0}" in
        0 | 1) ;;
        *) die 1 "IOGRID_KEEP_AWAKE is 0 or 1, not '$IOGRID_KEEP_AWAKE'." ;;
    esac
    case "${WANT_VPN:-0}" in
        0 | 1) ;;
        *) die 1 "IOGRID_VPN is 0 or 1, not '$WANT_VPN'." ;;
    esac
    case "${WANT_PROGRAMS:-0}" in
        0 | 1) ;;
        *) die 1 "IOGRID_PROGRAMS is 0 or 1, not '$WANT_PROGRAMS'." ;;
    esac
    case "${IOGRID_CHANGE_ACCOUNT:-0}" in
        0 | 1) ;;
        *) die 1 "IOGRID_CHANGE_ACCOUNT is 0 or 1, not '$IOGRID_CHANGE_ACCOUNT'." ;;
    esac
    case "${IOGRID_WAIT:-0}" in
        0 | [1-9] | [1-9][0-9] | [1-9][0-9][0-9] | [1-9][0-9][0-9][0-9]) ;;
        *) die 1 "IOGRID_WAIT is a number of minutes from 0 to 9999, not '$IOGRID_WAIT'." ;;
    esac
    for path in "${IOGRID_STATE_DIR:-/}" "${IOGRID_BIN_DIR:-/}" "${PROGRAM_FILE:-/}"; do
        case "$path" in
            /*) ;;
            *) die 1 "'$path' must be a full path." ;;
        esac
    done
}

# Everything about this machine that can be refused is refused here.
check_machine() {
    PAIRED=0
    ADOPT=    # the folder with the identity that this service takes over
    ADOPT_OF= # the account that has used it
    if [ "$SYSTEM" = 1 ]; then
        [ -z "$SUDO" ] || get_sudo "this machine has or gets a system service."
        name_old_copies
    fi
    if has_identity "$STATE"; then
        PAIRED=1
    elif [ "$OS$BY_ITSELF" = linux1 ]; then
        die 1 "This machine is not paired. Nothing was changed."
    elif [ "$SYSTEM" = 1 ]; then
        # A provider that becomes a system service stays the same provider.
        own=${earlier:-$PERSON_HOME/.iogrid}
        if has_identity "$own"; then
            ADOPT=$own
            ADOPT_OF=$PERSON
            PAIRED=1
        fi
    fi
    small_tools
    # Otherwise a program that runs may know who this machine is.
    [ -n "$(processes)" ] || need_identity

    command -v curl >/dev/null || die 1 "curl is missing. Install it and run this again."

    if [ "$SYSTEM" = 0 ] && [ -n "$SUDO" ]; then get_sudo "the program goes into $(dirname "$PROGRAM")."; fi

    check_service
    look_at_running
    need_identity
    ask_about_ios
    # Only a VPN exit has this key. One that was started by hand has no service.
    if [ -z "$named" ] && { [ "$OS" = linux ] || [ -z "$earlier" ]; } && [ "$VPN" = 0 ] && see as_root -e "${ADOPT:-$STATE}/wg.key"; then
        ask_about_vpn "The provider in ${ADOPT:-$STATE}"
    fi
    if [ -n "$ADOPT" ] && ! is_free "$STATE"; then
        die 1 "The identity of this machine is in $ADOPT, and $STATE holds other files. Move $STATE away, then run this again."
    fi
    if [ -n "$ADOPT" ]; then find_reader; fi
    get_tools
    if [ "$VPN" = 1 ] && [ "$WANT_VPN" = 1 ]; then find_network; fi
}

# $READER becomes the account that reads the identity which this service takes over, and on a
# Mac removes the old one. That is the account that has used it. Root does it only for a
# program of root, in a folder that only root can change.
find_reader() {
    READER=$ADOPT_OF
    if [ "$READER" = root ]; then
        find_whose "$ADOPT"
        READER=$whose
    fi
    [ "$READER" = "$PERSON" ] || return 0
    does="read and delete"
    [ "$OS" = darwin ] || does="read"
    theirs=
    { as_person test -x "$ADOPT" && { [ "$OS" = linux ] || as_person test -w "$ADOPT"; }; } || theirs=" '$ADOPT'"
    for file in $ALL_FILES; do
        see as_root -e "$ADOPT/$file" || continue
        as_person test -r "$ADOPT/$file" || theirs="$theirs '$ADOPT/$file'"
    done
    [ -z "$theirs" ] || die 1 "The identity of this machine is in $ADOPT, and $PERSON cannot $does all of it. Nothing was changed. Files there belong to root when the program was once started with sudo. Look at them: sudo ls -ld$theirs
If each line begins with d, or with -rw and then a 1, give them to $PERSON, then run this again: sudo chown -h $PERSON$theirs
Anything else does not belong there: move it away, and do not give it to anybody."
}

# $whose becomes the account that does what is to be done in a folder.
find_whose() {
    whose=root
    find_foreign "$1"
    [ -n "$foreign" ] || return 0
    whose=$PERSON
    [ "${said% *}" != "$(id -u "$SERVICE_USER" 2>/dev/null || echo none)" ] || whose=$SERVICE_USER
}

# find_foreign <folder or file> [who looks, normally as_root]: $foreign becomes what others than
# root can change on the way to it, itself or the next one above, and $said its owner and rights.
# Nothing: there is none.
find_foreign() {
    looks=${2:-as_root}
    ask "$looks" "$WAY" "$1"
    way=$said
    while IFS= read -r foreign; do
        [ -n "$foreign" ] || continue
        ask "$looks" "$WHOSE" "$foreign" </dev/null
        # Nothing is said of what is not there yet.
        if [ -n "$said" ] && is_foreign 0; then return 0; fi
    done <<EOF
$way
EOF
    foreign=
}

# is_foreign <number>: $said is another owner than this one, or rights for others too.
is_foreign() { [ "${said% *}" != "$1" ] || [ $((0${said#* } & 022)) != 0 ]; }

# Whoever loses the power in the middle of an installation finds here what was before.
name_old_copies() {
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask as_root 'ls -d "$1"/iogrid.?????? 2>/dev/null' "$COPIES"
    [ -z "$said" ] \
        || warn "An installation did not get to its end, and what it had saved of identity and settings is still there: $(echo "$said" | tr '\n' ' ')Only root can read it. When this machine is the one that it was, delete it with 'sudo rm -r'."
}

need_identity() {
    if [ "$PAIRED" = 1 ] || [ -n "$CODE" ] || [ -n "$PROGRAM_FILE" ]; then return 0; fi
    warn "This machine is not paired yet, and the command has no code. Nothing was installed."
    die 1 "Sign in at $ONBOARD_URL and run the command it shows."
}

# May an identity go into the folder? On a Mac only its files are copied. An image for
# builds may be there already, and files of a move that broke off before the key.
is_free() {
    if [ "$OS" != darwin ]; then
        is_empty "$1"
        return
    fi
    ! see as_root -e "$1/key.pem"
}

# What this account does not see may still lie where it may not look. Only root knows.
is_empty() {
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask at_state 'if test -d "$1"; then ls -A "$1" 2>/dev/null || echo /unreadable; else echo /none; fi' "$1"
    case "$said" in
        /none) ! see as_root -e "$1" || die 1 "$1 cannot be read. Nothing was changed." ;;
        */unreadable) die 1 "$1 cannot be read. Nothing was changed." ;;
        ?*) return 1 ;;
    esac
}

# The names that are not iogridd's, out of a list. A function, because the shell of
# macOS (bash 3.2) cannot read a case inside $( ).
not_ours() {
    while read -r name; do
        # A file that was being written has an ending.
        ours=${name%.tmp.*}
        case " $STATE_NAMES " in *" ${ours%.back} "*) ;; *) printf '%s ' "$name" ;; esac
    done
}

# The service gets its state folder for itself, and 'iogridd uninstall' empties it. So
# there must be nothing else in one that somebody names. Names alone do not say whose a
# folder is: anybody can have a Library.
check_state() {
    if [ -z "${IOGRID_STATE_DIR:-}" ] || [ "$STATE" = "$named" ] || is_empty "$STATE"; then return 0; fi
    names=$(printf '%s\n' "$said" | tr '\n' ' ')
    others=$(printf '%s\n' "$said" | not_ours)
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask at_state 'cat "$1" 2>/dev/null' "$STATE/config.toml"
    # The program writes this line when it starts for the first time.
    if printf '%s\n' "$said" | grep -q '^coordinator_url = '; then
        # The account of the service can use only files of its own.
        if [ "$OS" = darwin ] && [ "$(stat -f %Su "$STATE")" != "$SERVICE_USER" ]; then
            die 1 "In $STATE is a machine of iogridd that runs in another account. Nothing was changed. On a Mac the service has a folder of its own, and a machine moves there while its program runs. So start that program if it does not run, and run this again without IOGRID_STATE_DIR."
        fi
        [ -z "$others" ] || die 1 "In $STATE is a machine of iogridd, and things that are not iogridd's: ${others}Nothing was changed. The program has its state folder for itself. Move these things away, then run this again."
        return 0
    fi
    die 1 "In $STATE are things that are not iogridd's: ${others:-$names}Nothing was changed. The program gets its state folder for itself. Name a new one, for example IOGRID_STATE_DIR=${STATE%/}/iogrid"
}

same_file() {
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask as_root 'one=$(cksum <"$1") && two=$(cksum <"$2") && test "$one" = "$two" && echo yes' "$1" "$2"
    [ "$said" = yes ]
}

# A new Alpine has no curl, and its ps and pgrep know less than this script asks.
small_tools() {
    [ "$INIT" = openrc ] && command -v apk >/dev/null || return 0
    if command -v curl >/dev/null && pgrep -U 0 -x init >/dev/null 2>&1; then return 0; fi
    [ "$(id -u)" = 0 ] || get_sudo "the service is one of the system."
    say "This needs curl and procps-ng. Your system gets them now: apk add curl procps-ng"
    as_root apk add --quiet --no-progress curl procps-ng </dev/null \
        || die 1 "They did not come. Nothing was changed. Try it yourself: apk add curl procps-ng"
}

# The Linuxes of the Red Hat family come without iptables, and small images also without ip. Their
# own package manager has both. Here it is only looked up; get_tools gets it.
need_tool() {
    if command -v apt-get >/dev/null; then
        GET="env DEBIAN_FRONTEND=noninteractive apt-get -qy install" ip=iproute2 iptables=iptables
    elif command -v dnf >/dev/null; then
        GET="dnf -qy install" ip=iproute iptables=iptables-nft
    elif command -v zypper >/dev/null; then
        GET="zypper -qn install" ip=iproute2 iptables=iptables
    elif command -v apk >/dev/null; then
        GET="apk add --quiet --no-progress" ip=iproute2 iptables=iptables
    else
        die 1 "A VPN exit needs the command '$1' (package iproute2 or iptables). Install it and run this again."
    fi
    [ "$1" = ip ] || ip=$iptables
    PACKAGES="$PACKAGES $ip"
}

get_tools() {
    [ -n "$PACKAGES" ] || return 0
    say "A VPN exit needs$PACKAGES. Your system gets that now: ${GET#*noninteractive }$PACKAGES"
    # A new image of Debian or Ubuntu knows no package before it has the lists.
    case "$GET" in *apt-get*) as_root apt-get -q update >/dev/null 2>&1 || true ;; esac
    # shellcheck disable=SC2086 # several words
    as_root $GET $PACKAGES >"$WORK/packages" 2>&1 </dev/null || {
        tail -n 3 "$WORK/packages" >&2
        die 1 "Your system could not get$PACKAGES. Install that and run this again."
    }
    rm -f "$WORK/packages"
}

# Rocky and AlmaLinux 10 bring the part of the kernel that iptables needs together with a newer
# kernel. The one that runs does not have it, so nothing goes through the VPN before a restart.
waits_for_kernel() {
    [ "$VPN" = 1 ] && ! as_root modprobe -q xt_MASQUERADE 2>/dev/null \
        && find /lib/modules/ -name "xt_MASQUERADE.ko*" 2>/dev/null | grep -q .
}

# May the service be written, and is this machine a VPN exit or a place for programs?
check_service() {
    VPN=0
    PACKAGES= # what a VPN exit still needs, and
    GET=      # the command that gets it
    PROGRAMS=0
    check_state
    if [ "$OS" = darwin ]; then
        CANNOT=$(why_nothing)
        [ "$WANT_PROGRAMS" != 1 ] || [ -z "$CANNOT" ] \
            || die 1 "ioGrid's AI models need $CANNOT. Nothing was changed. To go on without them: IOGRID_PROGRAMS=0"
        [ "$WANT_VPN" != 1 ] || die 1 "A VPN exit needs Linux."
        [ "$WANT_PROGRAMS" != 1 ] \
            || say "ioGrid's AI models will take about $(ai_gb) GB of this Mac's disk. They are fetched only if enough stays free after that: 40 GB, or what you have set. To install without them: IOGRID_PROGRAMS=0"
        check_folder "$(dirname "$PROGRAM")"
        repair="Repair it"
        for folder in "$PUBLIC" "$(dirname "$LOG")"; do check_above "$folder" "$repair"; done
        for folder in "$STATE" "$(dirname "$PROGRAM")"; do
            case "$folder/" in
                /Users/*) die 1 "The service cannot use $folder: it runs in an account of its own, which reads nothing in a home folder. Leave IOGRID_STATE_DIR and IOGRID_BIN_DIR out." ;;
            esac
        done
        [ -z "${IOGRID_STATE_DIR:-}" ] || repair="Leave IOGRID_STATE_DIR out, or name a folder below one that only root can change. Or repair it"
        check_above "$STATE" "$repair"
        check_account
        if [ "$BY_ITSELF" = 0 ] && [ -n "$(update_pid)" ]; then not_two; fi
        return 0
    fi
    if [ "$BY_ITSELF" = 0 ] && [ -n "$(update_pid)" ]; then not_two; fi
    [ "$SYSTEM" = 1 ] || return 0
    case "$STATE/" in
        /home/* | /root/* | /run/*) die 1 "A system service cannot use the state folder $STATE. Leave IOGRID_STATE_DIR out." ;;
    esac
    check_own
    # Some systems let a group write in the usual folder of the program. The service runs from there all the
    # same, but root puts no new version there by itself (fetch).
    [ "$(dirname "$PROGRAM")" = /usr/local/bin ] || is_safe_place \
        || die 1 "Others than root can change $foreign, so the program of a system service is not safe in $IOGRID_BIN_DIR. Nothing was changed. Leave IOGRID_BIN_DIR out."
    if [ -f "$SYSTEM_UNIT" ] && ! is_dead_unit && ! grep -q IOGRID_STATE_DIR "$SYSTEM_UNIT" \
        && [ -z "$WANT_VPN" ]; then
        die 1 "$SYSTEM_UNIT was not written by this installer, and its options would be lost. Say what the machine is: IOGRID_VPN=1 for a VPN exit, IOGRID_VPN=0 for an ordinary provider. Its state folder goes into IOGRID_STATE_DIR."
    fi
    if [ "$WANT_VPN" = 1 ] || { [ -z "$WANT_VPN" ] && grep -qsi CAP_NET_ADMIN "$SYSTEM_UNIT"; }; then
        VPN=1
        for tool in ip iptables; do
            command -v "$tool" >/dev/null || need_tool "$tool"
        done
        [ -e /dev/net/tun ] || as_root modprobe tun 2>/dev/null || true
        [ -e /dev/net/tun ] || die 1 "A VPN exit needs /dev/net/tun, and this machine does not have it."
    fi
    if [ "$WANT_PROGRAMS" = 1 ] || { [ -z "$WANT_PROGRAMS" ] && [ -f "$PLACE_UNIT" ]; }; then check_place; fi
}

# Linux: is the program root's alone where it lies? Otherwise $foreign says what others can change.
is_safe_place() {
    find_foreign "$(dirname "$PROGRAM")"
    [ -z "$foreign" ]
}

# Everything that customers' programs need of this computer and that it may not have.
check_place() {
    PROGRAMS=1
    [ "$INIT$LIBC" = systemd ] \
        || die 1 "Programs of customers need a Linux with systemd and the GNU C library. Nothing was changed. Leave IOGRID_PROGRAMS out."
    for need in ip:iproute2 bzip2:bzip2 tar:tar; do
        command -v "${need%:*}" >/dev/null \
            || die 1 "Programs of customers need the command '${need%:*}' (package ${need#*:}). Install it and run this again. Nothing was changed."
    done
    [ -e /sys/fs/cgroup/cgroup.controllers ] \
        || die 1 "This system cannot hold a program to its limits: it needs control groups of version 2, as Ubuntu 22.04, Debian 11 and newer ones have them. Nothing was changed."
    find_foreign "$PLACE_TOOLS"
    [ -z "$foreign" ] \
        || die 1 "Others than root can change $foreign, so $PLACE_TOOLS is not a safe place for what locks the programs in. Nothing was changed. Repair it: sudo chown root '$foreign'; sudo chmod go-w '$foreign'"
}

# macOS: root and the service start the program from this folder. So nobody else may be
# able to put another one there, or another folder in the place of one above it.
check_folder() {
    case "$1" in /*) ;; *) die 1 "IOGRID_BIN_DIR must begin with a /." ;; esac
    folder=$(nearest "$1")
    real=$(cd "$folder" && pwd -P)
    if [ "$real" != "$folder" ]; then
        repair="Give IOGRID_BIN_DIR without links."
        [ -n "${IOGRID_BIN_DIR:-}" ] || repair="The program needs a folder there, not a link."
        die 1 "$folder leads through a link to $real. Nothing was changed. $repair"
    fi
    find_foreign "$folder"
    [ -n "$foreign" ] || return 0
    repair="Leave IOGRID_BIN_DIR out."
    [ -n "${IOGRID_BIN_DIR:-}" ] || repair="Repair it: sudo chown root '$foreign'; sudo chmod go-w '$foreign'"
    die 1 "Others than root can change $foreign, so the program is not safe in $1. Nothing was changed. $repair"
}

# check_above <folder> <what to do>: root makes this folder for the service, and gives it or
# what is in it to the account of the service. So nobody else may be able to put another one
# in the place of those above it.
check_above() {
    find_foreign "$(dirname "$1")"
    [ -z "$foreign" ] \
        || die 1 "Others than root can change $foreign, so $1 is not a safe place for the service. Nothing was changed. $2: sudo chown root '$foreign'; sudo chmod go-w '$foreign'"
    if see as_root -L "$1" && ! see as_root -e "$1"; then
        die 1 "$1 is a link, and what it leads to is not there. Nothing was changed. If it is on a disk that is not connected, connect that disk and run this again: what makes this machine the one that it is can lie there. If not, make that folder, or delete the link: sudo rm '$1'"
    fi
}

# Linux: root writes into the state folder of a system service. So that belongs to root or to
# the account of the service, or it is not there yet.
check_own() {
    repair="Repair it"
    instead="Look what is in it: sudo ls -la '$STATE'. If all of it is iogridd's: sudo chown -hR root '$STATE'; sudo chmod go-w '$STATE'"
    if [ -n "${IOGRID_STATE_DIR:-}" ]; then
        repair="Leave IOGRID_STATE_DIR out, or name a folder below one that only root can change. Or repair it"
        instead="Leave IOGRID_STATE_DIR out, or name a folder that is not there yet."
    fi
    check_above "$STATE" "$repair"
    # Root may have it on another disk, by a link.
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask as_root 'cd "$1" 2>/dev/null && pwd -P' "$STATE"
    real=${said:-$STATE}
    [ "$real" = "$STATE" ] || check_above "$real" "$repair"
    ask as_root "$WHOSE" "$real"
    if [ -n "$said" ] && is_foreign 0 && is_foreign "$(id -u "$SERVICE_USER" 2>/dev/null)"; then
        die 1 "$real belongs to another account, or others can change it, so it is not a safe place for the service. Nothing was changed. $instead"
    fi
}

# macOS: an account of that name which this installer did not make stays as it is.
check_account() {
    number=$(id -u "$SERVICE_USER" 2>/dev/null) || number=
    group=$(known "/Groups/$SERVICE_USER" PrimaryGroupID)
    [ -n "$number$group" ] || return 0
    if [ "${number:-$group}" -ge 450 ] && [ "${group:-$number}" = "${number:-$group}" ] && has_no_rights; then
        [ "${number:-$group}" -gt 499 ] || return 0
        # A number of a person, and macOS lets nobody change it.
        if grep -qsF "<string>$SERVICE_USER</string>" "$DAEMONS/$LABEL.plist"; then return 0; fi
        die 1 "This Mac has an account or a group $SERVICE_USER with the number ${number:-$group}, which is one for a person, and no service runs in it. Nothing was changed. If it is not in use, delete it in the Terminal of this Mac, then run this again: $DELETE_ACCOUNT"
    fi
    die 1 "This Mac has an account or a group $SERVICE_USER that is not the one of iogrid. Nothing was changed."
}

# Nobody can sign in with it, and it is no administrator.
has_no_rights() {
    [ -n "$number" ] || return 0
    [ "$(known "/Users/$SERVICE_USER" UserShell)" = /usr/bin/false ] && ! is_member 80
}

is_member() { id -G "$SERVICE_USER" | tr ' ' '\n' | grep -qx "$1"; }

# known <path> <key>: what the directory of macOS says, or nothing.
known() { dscl . -read "$1" "$2" 2>/dev/null | sed -n "s/^$2: //p"; }

ask_about_vpn() {
    [ -z "$WANT_VPN" ] || return 0
    die 1 "$1 is a VPN exit, and this command would make an ordinary provider of it. Say what you want: IOGRID_VPN=1 keeps it a VPN exit (on Linux, as a system service), IOGRID_VPN=0 ends that."
}

# The code of strangers runs on a Mac only after its owner has said yes. This asks once,
# where somebody can answer. Everybody else gets a line at the end, see ios_hint.
ask_about_ios() {
    IOS_HINT=
    CANNOT=
    ANDROID= # "true" is a yes to Android phones on a Mac that runs nothing else
    [ "$OS" = darwin ] || return 0
    CANNOT=$(why_nothing)
    [ -z "$CANNOT" ] || IOS_HINT=small
    [ "$ARCH" = arm64 ] || return 0
    runner=${IOGRID_IOS_RUNNER:-}
    if [ -z "$runner" ] || only_phones; then
        read_config "${ADOPT:-$STATE}"
        runner=${runner:-$(ios_runner_in "$said")}
        if only_phones && ! has_android "$said"; then IOS_HINT=phones; fi
    fi
    case "$runner" in
        native)
            IOS_HINT=native
            return 0
            ;;
        off) return 0 ;;
        # 'iogridd status' says why it cannot.
        tart)
            [ "$IOS_HINT" = phones ] || IOS_HINT=
            CANNOT=
            return 0
            ;;
        *) [ -z "${IOGRID_IOS_RUNNER:-}" ] || return 0 ;;
    esac
    # Older programs built straight on this Mac when it had Xcode and no Tart, and told
    # nobody. The new one does that for nobody who has not chosen it.
    IOGRID_IOS_RUNNER=off
    [ -z "$CANNOT" ] || return 0
    if only_phones; then
        ask_about_phones
        return 0
    fi
    IOS_HINT=off
    can_answer || return 0
    if has_own_xcode; then
        needed=90
        room="It takes 50 GB of the disk for good, 90 GB have to be free now, and about 36 GB
    are downloaded once."
    else
        needed=125
        room="It takes up to 85 GB of the disk for good, 125 GB have to be free now, and up to
    69 GB are downloaded once."
    fi
    free=$(df -Pk / 2>/dev/null | awk 'NR == 2 { print int($4 / 1048576) }')
    if [ -n "$free" ] && [ "$free" -lt "$needed" ]; then
        room="$room
    This Mac has $free GB free. Until you make room it builds nothing and earns nothing."
    fi
    question="
This Mac can build iPhone apps for other people, and run phones that they use in their
browser. You get 85 % of what a customer pays for it, in GRID. GRID is on a test network
and has no value today. Before you say yes:

  - Programs of people whom you do not know run on this Mac. Each one runs in a
    closed virtual machine that is deleted afterwards. It uses your internet line,
    but it reaches neither this Mac nor the other devices in your home.
  - $room
  - While a build or a phone runs, it takes 8 GB of memory and most of the processors.
  - First the Mac prepares itself, for an hour or more. It gets orders only while it is
    awake. While it is plugged in it stays awake by itself, and its screen goes dark as
    before. You can say no to that.
  - Private apps and phones come only after ioGrid has checked this Mac.
  - ioGrid keeps itself up to date on this Mac. An update never switches anything on.
  - Two tools are installed for it, Tart and Softnet. Softnet, which keeps the
    builds away from your home network, gets administrator rights.

You can end it at any time with IOGRID_IOS_RUNNER=off, or pause it.
Build iPhone apps for others on this Mac? [y/N] "
    answer_to "$question"
    case "$reply" in
        [yY] | [yY][eE][sS])
            IOGRID_IOS_RUNNER=tart
            IOS_HINT=
            ask_about_sleep
            ;;
    esac
}

# The same for a Mac with too little memory for builds and iPhones, and enough for one Android phone.
ask_about_phones() {
    [ "$IOS_HINT" = phones ] || return 0
    can_answer || return 0
    room=
    free=$(df -Pk / 2>/dev/null | awk 'NR == 2 { print int($4 / 1048576) }')
    if [ -n "$free" ] && [ "$free" -lt 45 ]; then
        room="
    This Mac has $free GB free. Until you make room it runs no phone and earns nothing."
    fi
    question="
This Mac has $memory GB: it runs Android phones. Building apps and iPhones need 16.
Other people use such a phone in their browser. You get 85 % of what a customer pays
for it, in GRID. GRID is on a test network and has no value today. Before you say yes:

  - Programs of people whom you do not know run on this Mac. Each one runs in a
    closed virtual machine that is deleted afterwards. It uses your internet line,
    but it reaches neither this Mac nor the other devices in your home.
  - It takes 5 GB of the disk for good, and 45 GB have to be free now. Apple's Rosetta is
    installed with it, under Apple's licence.$room
  - While a phone runs, it takes 4 GB of memory and up to 4 processors. One runs at a time,
    and no new one begins while macOS is short of memory.
  - First the Mac prepares itself, for an hour or more. It gets orders only while it is
    awake. While it is plugged in it stays awake by itself, and its screen goes dark as
    before. You can say no to that.
  - Phones come only after ioGrid has checked this Mac.
  - ioGrid keeps itself up to date on this Mac. An update never switches anything on.
  - Two tools are installed for it, Tart and Softnet. Softnet, which keeps the
    phones away from your home network, gets administrator rights.

You can end it at any time with 'iogridd connect', or pause it.
Run Android phones for others on this Mac? [y/N] "
    answer_to "$question"
    case "$reply" in
        [yY] | [yY][eE][sS])
            ANDROID=true
            IOS_HINT=
            ask_about_sleep
            ;;
    esac
}

# After his yes to builds or phones: may this Mac stay awake for them? What he has said before counts, and his
# yes changes nothing: it stays awake when it takes them, and only then.
ask_about_sleep() {
    if may_sleep; then
        say "This Mac may sleep, as you have said, and hears of no order then. To change that: iogridd services"
        return 0
    fi
    [ -z "${IOGRID_KEEP_AWAKE:-}" ] || return 0
    if printf '%s\n' "$said" | grep -qx 'keep_awake = true'; then return 0; fi
    answer_to "
May this Mac stay awake while it is plugged in? With a no it sleeps as before, and hears of
no order then. [Y/n] "
    case "$reply" in
        [nN] | [nN][oO]) IOGRID_KEEP_AWAKE=0 ;;
    esac
}

# Whether its owner lets a Mac sleep that takes builds. $said is its config.toml.
may_sleep() {
    case "${IOGRID_KEEP_AWAKE:-}" in
        0) return 0 ;;
        1) return 1 ;;
    esac
    printf '%s\n' "$said" | grep -qx 'may_sleep = true'
}

# The line for a Mac that builds nothing for others: why that is so, or how to switch it on.
# 'iogridd connect' and the switch for the network came with the service that gets the tools.
ios_hint() {
    hint=${IOS_HINT:-}
    # With these it does something.
    if [ "$WANT_PROGRAMS" = 1 ]; then case "$hint" in off | phones) hint= ;; esac; fi
    if [ "$KNOWS_PHONES" = 0 ] && { [ "$hint" = phones ] || [ -n "$ANDROID" ]; }; then hint=old; fi
    case "$hint-$KNOWS_TOOLS" in
        old-*) echo "This Mac has $memory GB: it runs Android phones, from version 0.1.9 of the program on. This one is older, so it earns nothing yet." ;;
        phones-*) echo "This Mac has $memory GB: it runs Android phones. Building apps and iPhones need 16. It does nothing for others yet, so it earns nothing. To switch the phones on: iogridd connect" ;;
        small-1) echo "Building apps and running phones needs $CANNOT. It is ready for sharing its network; that is not open yet, and you switch it on yourself when it is. Until then it earns nothing." ;;
        small-0) echo "Building apps and running phones needs $CANNOT. Today it earns nothing." ;;
        off-1) echo "It does nothing for others yet, so it earns nothing. To choose what it may do: iogridd connect" ;;
        off-0) echo "This Mac builds no iPhone apps for others, so it earns nothing today. To switch that on: IOGRID_IOS_RUNNER=tart in front of 'sh'." ;;
        native-*) echo "This Mac builds your own iPhone apps without a virtual machine (ios_runner is native). The program runs in the account $SERVICE_USER, which has none of the certificates in your keychain: a build that signs with them fails there. To build in virtual machines: IOGRID_IOS_RUNNER=tart in front of 'sh'." ;;
    esac
}

# <text of config.toml>
ios_runner_in() { printf '%s\n' "$1" | sed -n 's/^ios_runner = "\(.*\)"$/\1/p'; }
has_android() { printf '%s\n' "$1" | grep -qx 'android_builds = true'; }

# What it needs for any of it and this Mac has not, or nothing. The same limits as in the program
# (daemon/crates/workload-ios/src/lib.rs) and on the website (MAC_NEEDS).
why_nothing() {
    memory=$((($(sysctl -n hw.memsize) + 1073741823) / 1073741824))
    major=$(macos_major)
    if [ "$ARCH" != arm64 ]; then
        echo "an Apple chip, and this Mac has none"
    elif [ "$memory" -lt 8 ]; then
        echo "8 GB of memory, and this Mac has $memory"
    elif [ "$major" -lt 15 ]; then
        echo "macOS 15 or newer, and this Mac has $major"
    fi
}

# What ioGrid's AI models take of the disk, in GB. The program decides it in the same way (run_ai.rs).
ai_gb() {
    memory=$((($(sysctl -n hw.memsize) + 1073741823) / 1073741824))
    if [ "$memory" -lt 16 ]; then echo 2; else echo 5; fi
}

# Whether this Mac runs Android phones and neither iPhones nor builds. $memory is what it has.
only_phones() {
    [ "$OS" = darwin ] || return 1
    memory=$((($(sysctl -n hw.memsize) + 1073741823) / 1073741824))
    [ "$memory" -lt 16 ] && [ -z "$(why_nothing)" ]
}

# The versions of Xcode for which iogrid has builds. The program has the same ones
# (daemon/crates/workload-ios/src/images.rs).
XCODES='27.3 27.2 27.1 27 26.6 26.5 26.4.1 26.4 26.3 26.2 26.1.1 26.1 26.0.1 26 16.4 16.3 16.2 16.1 16 15.4'

# With such an Xcode a Mac makes its image itself. Any other one fetches a larger image, in
# which there is one. The program decides it in the same way (make.rs).
has_own_xcode() {
    [ "$(macos_major)" -ge 26 ] || return 1
    xcode=$(plutil -extract CFBundleShortVersionString raw \
        /Applications/Xcode.app/Contents/version.plist 2>/dev/null) || return 1
    case " $XCODES " in *" ${xcode%.0} "*) ;; *) return 1 ;; esac
}

macos_major() {
    major=$(sw_vers -productVersion | cut -d. -f1)
    printf '%s\n' "${major:-0}"
}

# The standard input is the script itself or nothing, so an answer comes from the
# terminal.
can_answer() { [ "$ME" = "$PERSON" ] && (: </dev/tty >/dev/tty) 2>/dev/null; }

# answer_to <question>: $reply becomes what somebody types.
answer_to() {
    reply=
    printf '%s' "$1" >/dev/tty
    read -r reply </dev/tty || true
}

# The network interface and the public address of a VPN exit.
find_network() {
    route=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 1p)
    if [ -z "${IOGRID_WAN_IFACE:-}" ]; then
        IOGRID_WAN_IFACE=$(printf '%s\n' "$route" | sed -n 's/.* dev \([^ ]*\).*/\1/p')
        [ -n "$IOGRID_WAN_IFACE" ] || die 1 "The network interface to the internet was not found. Give it with IOGRID_WAN_IFACE."
    fi
    if [ -z "${IOGRID_PUBLIC_IP:-}" ]; then
        IOGRID_PUBLIC_IP=$(printf '%s\n' "$route" | sed -n 's/.* src \([^ ]*\).*/\1/p')
        case "$IOGRID_PUBLIC_IP" in
            10.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].* | 169.254.* | \
                100.6[4-9].* | 100.[7-9][0-9].* | 100.1[01][0-9].* | 100.12[0-7].*)
                say "The machine is behind a router. The provider finds out its public address itself."
                IOGRID_PUBLIC_IP= ;;
        esac
    fi
}

# ---------------------------------------------------------------------------
# What runs now
# ---------------------------------------------------------------------------

# Every iogridd of this person, of root and of the system service, also under the
# file name of the download. Linux cuts the name of a process after 15 characters.
# pgrep also lists the ones that have ended and that their parent never collected.
# A new pgrep warns about a pattern that is longer than 15 characters itself.
processes() {
    ids=$(id -u "$PERSON"),0
    if id "$SERVICE_USER" >/dev/null 2>&1; then ids="$ids,$(id -u "$SERVICE_USER")"; fi
    pgrep -x -U "$ids" 'iogridd(-[dl].*)?' \
        | while read -r pid; do is_gone "$pid" || echo "$pid"; done
}

# The machine must stay the provider that it is, and a VPN exit must stay one. So
# each running program is asked for its state folder before anything changes.
look_at_running() {
    for pid in $(processes); do
        if ! remember "$pid"; then
            is_gone "$pid" || die 1 "Process $pid cannot be read. Stop it ('sudo kill $pid'), then run this again."
            continue
        fi
        theirs=$(state_of "$pid")
        if [ "$VPN" = 0 ] && is_vpn_exit "$pid" "$theirs"; then ask_about_vpn "Process $pid"; fi
        if [ "$WANT_VPN" = 1 ]; then
            IOGRID_REGION=${IOGRID_REGION:-$(option "$pid" --region IOGRID_REGION)}
            IOGRID_WAN_IFACE=${IOGRID_WAN_IFACE:-$(option "$pid" --wan-iface IOGRID_WAN_IFACE)}
            IOGRID_PUBLIC_IP=${IOGRID_PUBLIC_IP:-$(option "$pid" --public-ip IOGRID_PUBLIC_IP)}
        fi
        [ "$theirs" != "$STATE" ] || continue
        see as_root -d "$theirs" \
            || die 1 "Process $pid uses the state folder $theirs, which is not there. Stop that process ('kill $pid'), then run this again."
        if ! see as_root -s "$theirs/key.pem" || ! see as_root -s "$theirs/cert.pem"; then
            continue
        fi
        if [ "$PAIRED" = 0 ]; then
            ADOPT=$theirs
            ADOPT_OF=$(noted "$pid" user)
            PAIRED=1
        elif ! same_file "$theirs/key.pem" "${ADOPT:-$STATE}/key.pem"; then
            die 1 "This machine has two identities: process $pid runs with the one in $theirs, and the other one is in ${ADOPT:-$STATE}. Stop that process ('kill $pid') to keep the other one, or move ${ADOPT:-$STATE} away to keep the one that runs. Then run this again."
        fi
    done

    # A program that this installer does not know would make the new one fail.
    read_config "${ADOPT:-$STATE}"
    port=$(printf '%s\n' "$said" | sed -n 's/^ui_listen = ".*:\([0-9]*\)"$/\1/p' | sed -n 1p)
    port=${port:-7777}
    find_holder "$port"
    if [ -n "$holder" ] && ! processes | grep -qx "$holder"; then
        who="A process of another account"
        [ "$holder" = '?' ] || who="Process $holder ($(ps -ww -o args= -p "$holder"))"
        die 1 "$who uses port $port, which iogridd needs. If it is an iogridd, stop it. Then run this again."
    fi
}

# remember <process>: its account, folder, variables and command line, to look at them and to
# start it again as it was. They stay in this shell, and in no file. Of the last two, each
# line is one word. Where a word has an end of line in it, the character 1 stands for that.
# The account is the one that has started it.
remember() {
    uid=$(ps -o ruid= -p "$1" | tr -d ' ')
    [ -n "$uid" ] || return 1
    if [ -z "$SUDO" ] && [ "$(id -u)" != 0 ] && [ "$(id -u)" != "$uid" ]; then
        get_sudo "another account runs an iogridd (process $1)."
    fi
    its_user=$(id -nu "$uid")
    if [ "$OS" = linux ]; then
        its_folder=$(as_root readlink "/proc/$1/cwd" 2>/dev/null) || return 1
        program=$(as_root readlink "/proc/$1/exe" 2>/dev/null) || return 1
        # It says so of a file in whose place there is another one by now.
        program=${program% (deleted)}
        its_variables=$(words_of "/proc/$1/environ")
        its_command=$(words_of "/proc/$1/cmdline")
    else
        # macOS: ps shows words without their borders, so the file comes from lsof.
        files=$(as_root lsof -a -p "$1" -d cwd,txt -Ffn 2>/dev/null) || true
        # shellcheck disable=SC2034 # the first eval below reads it
        its_folder=$(printf '%s\n' "$files" | sed -n '/^fcwd$/{n;s/^n//p;}')
        program=$(printf '%s\n' "$files" | sed -n '/^ftxt$/{n;s/^n//p;}' | sed -n 1p)
        line=$(ps -ww -o args= -p "$1")
        first=$(ps -ww -o comm= -p "$1")
        more=$(as_root ps -E -ww -o command= -p "$1") || return 1
        [ -n "$line" ] && [ -n "$program" ] || return 1
        case "$line" in
            "$first"*) words=${line#"$first"} ;;
            *' '*) words=${line#* } ;;
            *) words= ;;
        esac
        its_command=$(
            printf '%s\n' "$program"
            printf '%s\n' "$words" | tr ' ' '\n' | sed '/^$/d'
            printf .
        )
        its_variables=$(
            printf '%s\n' "HOME=$(home_of "$its_user")" PATH=/usr/bin:/bin:/usr/sbin:/sbin
            printf '%s\n' "${more#"$line"}" | tr ' ' '\n' | sed -n '/^[A-Za-z_][A-Za-z0-9_]*=/p'
            printf .
        )
    fi
    # Without the mark at the end somebody refused, or the process is gone.
    case "$its_variables" in *.) ;; *) return 1 ;; esac
    case "$its_command" in ?*.) ;; *) return 1 ;; esac
    foreign=
    if [ "$uid" = 0 ]; then
        # What root runs is known by its file, by whatever name somebody has called it.
        case "${program##*/}" in
            iogridd*) ;;
            *) die 1 "Process $1 of root is called iogridd, and its program is $program. Nothing was changed. Stop it ('sudo kill $1'), then run this again." ;;
        esac
        its_command=$(
            printf '%s\n' "$program"
            printf '%s' "$its_command" | sed 1d
        )
        find_foreign "$program"
    fi
    eval "user_$1=\$its_user folder_$1=\$its_folder foreign_$1=\$foreign"
    eval "variables_$1=\${its_variables%.} command_$1=\${its_command%.}"
}

# words_of <file of /proc>: its words end with NUL. The mark at the end says that all of it is
# there.
words_of() { { as_root cat "$1" 2>/dev/null && printf .; } | LC_ALL=C tr '\n\000' '\001\n'; }

# noted <process> <user, folder, variables, command or foreign>. The last one is for a program
# of root: what others can change on the way to its file.
noted() { eval "printf '%s' \"\${$2_$1:-}\""; }

is_gone() {
    case "$(ps -o stat= -p "$1")" in
        "" | Z*) return 0 ;;
    esac
    return 1
}

# option <process> <flag> <variable>: what a running program was told, or nothing.
option() {
    value=$(noted "$1" command | sed -n -e "/^$2\$/{n;p;}" -e "s/^$2=//p" | sed -n 1p)
    [ -n "$value" ] || value=$(noted "$1" variables | sed -n "s/^$3=//p" | tail -n 1)
    printf '%s\n' "$value"
}

# The same rule as default_state_dir() in daemon/crates/core/src/main.rs.
state_of() {
    folder=$(option "$1" --state-dir IOGRID_STATE_DIR)
    if [ -z "$folder" ] && [ "$OS" = darwin ]; then folder=$named; fi
    if [ -z "$folder" ]; then
        folder=$(option "$1" - HOME)
        folder=${folder:-/var/lib/iogrid}/.iogrid
    fi
    case "$folder" in
        /*) printf '%s\n' "$folder" ;;
        *) printf '%s/%s\n' "$(noted "$1" folder)" "${folder#./}" ;;
    esac
}

is_vpn_exit() {
    [ -z "$(option "$1" --vpn-svc IOGRID_VPN_SVC_URL)" ] || return 0
    read_config "$2"
    printf '%s\n' "$said" | grep -q '^vpn_svc_url = "[^"]'
}

# $holder becomes the process that listens on a port: its number, ? if it may not be
# seen, or nothing.
# shellcheck disable=SC2016 # expanded by the shell that answers
find_holder() {
    holder=
    if [ "$OS" = darwin ]; then
        ask as_root 'lsof -nP -iTCP:"$1" -sTCP:LISTEN -Fp 2>/dev/null' "$1"
        holder=$(printf '%s\n' "$said" | sed -n 's/^p//p' | sed -n 1p)
    elif command -v ss >/dev/null; then
        ask as_root 'ss -ltnp "sport = :$1"' "$1"
        holder=$(printf '%s\n' "$said" | grep '^LISTEN' \
            | sed -e 's/.*pid=\([0-9]*\),.*/\1/' -e 's/^LISTEN.*/?/' | sed -n 1p)
    fi
}

# What a person sees of the command line of a remembered process.
command_of() { noted "$1" command | tr '\n' ' '; }

# ---------------------------------------------------------------------------
# Virtual machines for iOS builds
# ---------------------------------------------------------------------------

# Builds of others run in a virtual machine (Tart) that reaches the internet, but
# neither this Mac nor the home network (Softnet). Softnet needs administrator rights
# for that, so its file must be one that nobody but root can replace: a folder of
# Homebrew belongs to the person. That is why both come from the releases of their maker,
# with fixed versions and checksums, into a folder of root. A Tart of the owner is not
# touched. If something is missing, only the iOS builds stay off, and 'iogridd status'
# says why. So nothing here ends the installation.

# docs/adr/0001-ios-build-isolation.md, Addendum 14, says why these versions.
TOOLS_FROM=https://github.com/openai
TART=2.32.1
TART_SUM=8554ab4f7fc12afe52f9b7e3093a935673cbac737a83973d2db7a0683c814529

# macOS 15 cannot run a Softnet that refuses single ports.
choose_softnet() {
    if [ "$(macos_major)" -ge 26 ]; then
        SOFTNET=0.25.0
        SOFTNET_SUM=5a2e8ef779f0a2169b88d273ee806c0d64321ec7714c0dc99bf217523ae9b008
    else
        SOFTNET=0.23.0
        SOFTNET_SUM=b5daa4e5efaef3c2716f872dcda3961a35b2bddcdf03fe630ac3db0ab8156f3e
    fi
}

# What the settings say, with the options of this command.
wants_vms() {
    [ "$OS-$ARCH" = darwin-arm64 ] || return 1
    read_config "$STATE"
    has_android "$said" || { [ "$(ios_runner_in "$said")" = tart ] && ! only_phones; }
}

# What the tools are for, for a person.
what_for() { if only_phones; then echo "Android phones"; else echo "iOS builds"; fi; }

# What $TOOLS/made-of has to say. The group is in it, because Softnet starts for it only.
made_of() { printf 'tart %s\nsoftnet %s\nfor %s\n' "$TART_SUM" "$SOFTNET_SUM" "$(id -g "$SERVICE_USER")"; }

has_vm_tools() {
    [ "$(cat "$TOOLS/made-of" 2>/dev/null)" = "$(made_of)" ] \
        && [ -u "$TOOLS/softnet" ] && [ -x "$TOOLS/tart.app/Contents/MacOS/tart" ]
}

# What root does with the folder of the tools begins with this: sh -c "$..." - <folder> ...
# Whoever can change a folder above it could make it lead somewhere else.
# shellcheck disable=SC2016 # expanded by the shell of root
AT_TOOLS='set -eu
PATH=/usr/bin:/bin:/usr/sbin:/sbin
umask 022
folder=$1
above=$(dirname "$folder")
no() { echo "$1" >&2; exit 1; }
of_root() {
    [ "$(stat -f %u "$1")" = 0 ] && [ $((0$(stat -f %Lp "$1") & 022)) = 0 ] \
        || no "$1 can be changed by others than root. To repair it: sudo chown root:wheel $1; sudo chmod 755 $1"
}
safe() { of_root "$(dirname "$above")"; of_root "$above"; }
'
# shellcheck disable=SC2016 # expanded by the shell of root
REMOVE_TOOLS=$AT_TOOLS'[ -e "$above" ] || exit 0
safe
rm -rf "$folder"'
# sh -c "$PUT_TOOLS" - <folder> <group> <archive> <checksum> <archive> <checksum> <text of
# made-of>. The archives lie where the person can write, so root copies them first and looks at
# the copies.
# shellcheck disable=SC2016 # expanded by the shell of root
PUT_TOOLS=$AT_TOOLS'group=$2
new=$folder.new
mkdir -p "$above"
safe
rm -rf "$new"
mkdir "$new"
put() {
    (umask 077 && cp "$1" "$new/archive")
    sum=$(shasum -a 256 "$new/archive" | cut -c1-64)
    [ "$sum" = "$2" ] || no "the checksum of $3 is wrong: it has $sum, expected was $2"
    tar -xzf "$new/archive" -C "$new" "$3"
    rm "$new/archive"
}
put "$3" "$4" tart.app
put "$5" "$6" softnet
printf "%s\n" "$7" >"$new/made-of"
chown -R root:wheel "$new"
chmod -R go-w "$new"
# With the rights of root it starts for the account of the service only.
chown "root:$group" "$new/softnet"
chmod 4750 "$new/softnet"
rm -rf "$folder"
mv "$new" "$folder"'

# Before the old program stops: a download may need minutes, and sudo a new password.
get_vm_tools() {
    wants_vms || return 0
    fetch_vm_tools && return 0
    again="iogridd tries it again by itself."
    [ "$KNOWS_TOOLS" = 1 ] || again="Run this installer again."
    warn "So $(what_for) stay off. $again"
}

# It says why when it does not work.
fetch_vm_tools() {
    choose_softnet
    ! has_vm_tools || return 0
    say "Getting the tools for $(what_for): Tart $TART and Softnet $SOFTNET"
    if ! { download "$TOOLS_FROM/tart/releases/download/$TART/tart.tar.gz" "$WORK/tart.tar.gz" \
        && download "$TOOLS_FROM/softnet/releases/download/$SOFTNET/softnet.tar.gz" "$WORK/softnet.tar.gz"; }; then
        warn "The download of Tart and Softnet failed."
        return 1
    fi
    say "They go into $TOOLS, and Softnet gets administrator rights: it keeps $(what_for) away from this Mac and your home network"
    root=sudo
    if [ "$(id -u)" = 0 ]; then root=; fi
    if ! $root /bin/sh -c "$PUT_TOOLS" - "$TOOLS" "$(id -g "$SERVICE_USER")" "$WORK/tart.tar.gz" "$TART_SUM" \
        "$WORK/softnet.tar.gz" "$SOFTNET_SUM" "$(made_of)"; then
        warn "Tart and Softnet could not be put into $TOOLS."
        return 1
    elif ! as_user "$SERVICE_USER" "$TOOLS/softnet" --version >/dev/null 2>&1; then
        warn "Softnet does not start in the account $SERVICE_USER."
        return 1
    fi
}

# vm-tools put|put-with-rosetta|remove: all that the third service does. iogridd carries this script
# with it (daemon/crates/workload-ios/src/tools_job.rs) and starts it here as root.
vm_tools() {
    case "$1" in put | put-with-rosetta | remove) ;; *) die 1 "There is no '$1'." ;; esac
    [ "$(id -u)" = 0 ] || die 1 "This is for root."
    # launchd gives it none.
    HOME=/private/var/root
    look_around
    [ "$OS-$ARCH" = darwin-arm64 ] || die 1 "This needs a Mac with an Apple chip."
    id -u "$SERVICE_USER" >/dev/null 2>&1 || die 1 "There is no account $SERVICE_USER here."
    if [ "$1" = remove ]; then
        /bin/sh -c "$REMOVE_TOOLS" - "$TOOLS" || exit 1
        return
    fi
    WORK=$(mktemp -d)
    trap 'rm -rf "$WORK"' EXIT
    fetch_vm_tools || exit 1
    if [ "$1" = put-with-rosetta ] && ! arch -x86_64 /usr/bin/true 2>/dev/null; then
        say "Getting Apple's Rosetta, which runs the tools for Android apps"
        softwareupdate --install-rosetta --agree-to-license >"$WORK/rosetta" 2>&1 \
            || die 1 "Apple's Rosetta could not be installed: $(tail -n 1 "$WORK/rosetta")"
    fi
}

# ---------------------------------------------------------------------------
# The place for programs of customers
# ---------------------------------------------------------------------------

# gVisor locks a program in, and containerd fetches its image. Both come from the releases of their
# makers, with fixed versions and checksums, into a folder of root. A Docker of the owner has its own.
# gVisor knows a driver of NVIDIA only by its exact version: a newer gVisor knows newer ones.
GVISOR=20261221.0
CONTAINERD=2.4.4
choose_place() {
    case "$ARCH" in
        amd64)
            cpu=x86_64
            GVISOR_SUM=e05d5b63a6625fe8305818deda245d67e86b4e6a449bb874c24856783c022fc1
            CONTAINERD_SUM=5524fcfb7c16530df6f1301a721dad58755c1bde9101a636bfa2faaab4ecc7cc
            ;;
        arm64)
            cpu=aarch64
            GVISOR_SUM=024eec292495a599c876c4c3fc50d08b41302ad8672ef151203dd4f7ff94b5ce
            CONTAINERD_SUM=be896bc722befedcc2bf825680611aebc9ba4624830652965cc391b4b3fb2f9e
            ;;
    esac
}

# What $PLACE_TOOLS/made-of has to say.
made_place() { printf 'gvisor %s\ncontainerd %s\n' "$GVISOR_SUM" "$CONTAINERD_SUM"; }

# sh -c "$PUT_PLACE" - <new folder> <archive of gVisor> <checksum> <archive of containerd> <checksum>
# <text of made-of>. The archives lie where the person can write, so root copies them first and looks at
# the copies.
# shellcheck disable=SC2016 # expanded by the shell of root
PUT_PLACE='set -eu
umask 022
new=$1
rm -rf "$new"
mkdir -p "$new"
put() {
    (umask 077 && cat "$1" >"$new/archive")
    sum=$(sha256sum "$new/archive" | cut -c1-64)
    [ "$sum" = "$2" ] || { echo "a checksum is wrong: $sum, expected was $2" >&2; exit 1; }
    shift 2
    tar --no-same-owner -C "$new" "$@"
    rm "$new/archive"
}
put "$2" "$3" -xjf "$new/archive"
put "$4" "$5" --strip-components=1 -xzf "$new/archive" bin/containerd bin/ctr
rm -f "$new/containerd-shim-runsc-v1"
printf "%s\n" "$6" >"$new/made-of"
[ "$(id -u)" != 0 ] || chown -R root:root "$new"
chmod -R u=rwX,go=rX "$new"'

fetch_place() {
    download "https://storage.googleapis.com/gvisor/releases/release/$GVISOR/$cpu/gvisor.tar.bz2" "$WORK/gvisor" \
        && download "https://github.com/containerd/containerd/releases/download/v$CONTAINERD/containerd-static-$CONTAINERD-linux-$ARCH.tar.gz" "$WORK/containerd"
}

# Before the old program stops: a download may need minutes. The tools that are there stay until then.
get_place() {
    NEW_PLACE=0
    [ "$PROGRAMS" = 1 ] || return 0
    choose_place
    [ "$(cat "$PLACE_TOOLS/made-of" 2>/dev/null)" != "$(made_place)" ] || return 0
    say "Getting what locks the programs of customers in: gVisor and containerd, 120 MB"
    if ! fetch_place; then
        die 2 "The download of gVisor or containerd failed. Nothing was changed."
    fi
    NEW_PLACE=1
    as_root sh -c "$PUT_PLACE" - "$PLACE_TOOLS.new" "$WORK/gvisor" "$GVISOR_SUM" "$WORK/containerd" "$CONTAINERD_SUM" "$(made_place)" \
        || die 2 "gVisor and containerd could not be put into $PLACE_TOOLS. Nothing was changed."
}

# The tools of before go beside the new ones, for the way back.
swap_place() {
    [ "$NEW_PLACE" = 1 ] || return 0
    NEW_PLACE=2
    # shellcheck disable=SC2016 # expanded by the shell of root
    as_root sh -c 'rm -rf "$1.old"; [ ! -e "$1" ] || mv "$1" "$1.old"; mv "$1.new" "$1"' - "$PLACE_TOOLS"
}

# Whatever step of that was the last one: without a "new" the new ones are in their place.
place_back() {
    # shellcheck disable=SC2016 # expanded by the shell of root
    case "$NEW_PLACE" in
        0) return 0 ;;
        1) as_root rm -rf "$PLACE_TOOLS.new" ;;
        2) as_root sh -c '[ -e "$1.new" ] || rm -rf "$1"
[ -e "$1" ] || [ ! -e "$1.old" ] || mv "$1.old" "$1"
rm -rf "$1.new"' - "$PLACE_TOOLS" ;;
    esac
}

# After the new program is up: the tools of before, or all of it when the owner has switched it off.
clear_place() {
    [ "$OS$SYSTEM" = linux1 ] || return 0
    if [ "$PROGRAMS" = 1 ]; then
        as_root rm -rf "$PLACE_TOOLS.old"
    elif [ -e "$PLACE_TOOLS" ] || [ -e "$PLACE_DISK" ]; then
        as_root ip netns delete iogrid-programs 2>/dev/null || true
        as_root rm -rf "$PLACE_TOOLS" "$PLACE_DISK"
        say "Programs of customers do not run here any more, and what was here for them is gone."
    fi
}

# place-tools and place-unit: the tools and the service file alone, for the trial of the place on a real
# computer (daemon/crates/workload-program/tests/real-linux.sh).
place_tools() {
    [ "$(id -u)" = 0 ] || die 1 "This is for root."
    cd /
    umask 022
    look_around
    [ "$OS" = linux ] || die 1 "This is for Linux."
    PROGRAMS=1
    WORK=$(mktemp -d)
    trap 'rm -rf "$WORK"' EXIT
    get_place
    swap_place
}

# place-files <amd64|arm64> <new folder>: for the package iogrid-programs. It says the version of that package, and needs
# no root: the package says whose the files are.
place_files() {
    ARCH=$1
    WORK=$(mktemp -d)
    trap 'rm -rf "$WORK"' EXIT
    choose_place
    fetch_place || die 2 "The download of gVisor or containerd failed."
    sh -c "$PUT_PLACE" - "$2" "$WORK/gvisor" "$GVISOR_SUM" "$WORK/containerd" "$CONTAINERD_SUM" "$(made_place)" || die 2 "There is no $2 now."
    echo "$GVISOR+$CONTAINERD"
}

start_place() {
    if [ "$PROGRAMS" = 0 ]; then
        remove_file "$PLACE_UNIT"
        return 0
    fi
    # By this name it is none of the programs that this installer looks for and stops.
    as_root ln -sfn "$PROGRAM" "$PLACE_TOOLS/iogrid-place"
    place_unit | write_file "$PLACE_UNIT"
    ctl daemon-reload
    ctl enable --quiet "$PLACE"
    ctl restart "$PLACE"
}

place_is_up() {
    [ "$PROGRAMS" = 1 ] || return 0
    i=0
    while [ "$i" -lt 45 ]; do
        if [ -S "$PLACE_SOCKET" ] && ctl is-active --quiet "$PLACE"; then return 0; fi
        i=$((i + 1))
        sleep 1
    done
    warn "The place for programs of customers does not come up. The last lines of its log:"
    (as_root journalctl -u "$PLACE" -n 20 --no-pager | in_words >&2) || true
    return 1
}

# Whoever breaks out of a build is this account. Many Macs still let every account into
# the home folders, as macOS did before.
look_at_homes() {
    for home in "${PERSON_HOME%/*}"/*; do
        if [ -d "$home" ] && [ "${home##*/}" != Shared ] && as_user "$SERVICE_USER" test -x "$home"; then
            warn "Every account of this Mac can look into $home, and iogridd has one. To close it: sudo chmod o-rwx '$home'"
        fi
    done
}

# ---------------------------------------------------------------------------
# Get the program
# ---------------------------------------------------------------------------

download() {
    protocols='=https'
    case "$1" in http://*) protocols='=http' ;; esac
    curl -fsSL --proto "$protocols" --connect-timeout 15 --retry 3 -o "$2" "$1"
}

# download_checked <address>: the program and its checksum, or say the problem.
download_checked() {
    problem="The download failed."
    download "$1" "$WORK/iogridd" || return 1
    problem="There is no checksum for the download."
    # Not into a file: every program of the person could write another one there.
    want=$(download "$1.sha256" - | head -n 1 | cut -c1-64 | tr 'A-F' 'a-f')
    [ -n "$want" ] || return 1
    got=$(sha256 "$WORK/iogridd")
    problem="The checksum is wrong: the file has $got, expected was $want."
    [ ${#got} = 64 ] && [ "$want" = "$got" ]
}

# sha256 [file]: without one, of the standard input
sha256() {
    if command -v sha256sum >/dev/null; then
        sha256sum ${1+"$@"} | cut -c1-64
    else
        shasum -a 256 ${1+"$@"} | cut -c1-64
    fi
}

fetch() {
    if [ -n "$PROGRAM_FILE" ]; then
        cp "$PROGRAM_FILE" "$WORK/iogridd"
        got=$(sha256 "$WORK/iogridd")
    else
        folder=latest
        [ "$VERSION" = latest ] || folder=v${VERSION#v}
        url=$RELEASE_URL/$folder/iogridd-$OS$LIBC-$ARCH
        say "Downloading $url"
        # Three times: "latest" may be replaced while this runs, and for a moment
        # the program and its checksum are not from the same version.
        tries=1
        until download_checked "$url"; do
            [ "$tries" -lt 3 ] || die 2 "$problem Nothing was changed."
            tries=$((tries + 1))
            sleep 3
        done
    fi

    folder=$(dirname "$PROGRAM")
    [ -d "$folder" ] || at_program mkdir -p "$folder"
    # A service of the system starts what is in there.
    if [ "$OS" = darwin ] && [ -z "${IOGRID_BIN_DIR:-}" ]; then
        as_root chown root:wheel "$folder"
        as_root chmod 755 "$folder"
    fi
    FETCHED=1
    # shellcheck disable=SC2016 # expanded by the shell that writes
    if ! at_program sh -c 'umask 077; rm -f "$1"; cat >"$1"' - "$NEW" <"$WORK/iogridd"; then
        [ "$PROGRAM_OF" = root ] || warn "The folder of the program has to belong to $PERSON: sudo chown -h $PERSON '$folder'"
        die 1 "The program cannot be written into $folder. Nothing was changed."
    fi
    # What counts is the copy that will run. Nobody else can open or start it before that is
    # checked too.
    [ "$(at_program cat "$NEW" | sha256)" = "$got" ] || die 2 "The program is not the one that was checked. Nothing was changed."
    at_program chmod 755 "$NEW"
    version=$(as_user "$PERSON" "$NEW" version 2>&1) \
        || die 2 "The program does not run on this system. Nothing was changed. It says: $version"
    say "Got $version"
    if [ "$PROGRAMS" = 1 ] && ! as_user "$PERSON" "$NEW" place-host --help >/dev/null 2>&1; then
        die 1 "This version of the program does not run programs of customers. Nothing was changed. To go on without them: IOGRID_PROGRAMS=0"
    fi
    if [ "$OS" = linux ]; then
        # A build without our key says no, and so does an older version.
        if [ "$INIT$PROGRAM_OF" = systemdroot ] && [ ! -f "$PACKAGE_UNIT" ] \
            && as_user "$PERSON" "$NEW" update-host --can >/dev/null 2>&1; then
            if is_safe_place; then KNOWS_UPDATES=1; else UNSAFE=$foreign; fi
        fi
        return 0
    fi
    if [ "$WANT_PROGRAMS" = 1 ] && ! as_user "$PERSON" "$NEW" ai-host --help >/dev/null 2>&1; then
        die 1 "This version of the program has no AI models for a Mac. Nothing was changed. To go on without them: IOGRID_PROGRAMS=0"
    fi
    # Up to 0.1.6 it does not know the two services of root.
    if as_user "$PERSON" "$NEW" tools-host --help >/dev/null 2>&1; then KNOWS_TOOLS=1; fi
    if as_user "$PERSON" "$NEW" update-host --help >/dev/null 2>&1; then KNOWS_UPDATES=1; fi
    # Up to 0.1.8 it runs nothing on a Mac below 16 GB.
    case "$version" in "iogridd 0.1."[0-8]" "*) ;; *) KNOWS_PHONES=1 ;; esac
}

# ---------------------------------------------------------------------------
# Customers who are here now
# ---------------------------------------------------------------------------

# ask_program <free or status>: the new program asks the one that runs, because root has just checked
# the new one, and it always knows the question.
ask_program() {
    if [ -n "$ADOPT" ]; then
        as_reader env "IOGRID_STATE_DIR=$ADOPT" "$NEW" "$1" 2>/dev/null
    elif [ "$OS" = darwin ]; then
        # Over a socket. An administrator and whoever has installed it may.
        as_person "$NEW" "$1" 2>/dev/null
    else
        as_owner env "IOGRID_STATE_DIR=$STATE" "$NEW" "$1" 2>/dev/null
    fi
}

# Whether something runs here for a customer. $here says what, or nothing when that is not sure yet.
# Whoever asks a program this way gets the machine for five minutes: nothing new begins, and when
# nobody asks again it works on by itself (Program::make_free in daemon/crates/core/src/program.rs).
is_busy() {
    rc=0
    here=$(ask_program free) || rc=$?
    TAKES_NEW=0
    case "$rc" in
        0) return 1 ;;
        5) return 0 ;;
    esac
    # Up to 0.1.19 a program does not know the question. It only says how many there are.
    TAKES_NEW=1
    here=$(ask_program status | sed -n -e 's/^running for customers: //p' \
        -e 's/.*building (\([0-9]*\) at the moment).*/builds or phones (\1)/p' \
        -e 's/.*in use (\([0-9]*\) at the moment).*/phones (\1)/p' \
        -e 's/^programs: \([0-9]*\) programs* runs*.*/programs (\1)/p' \
        | paste -s -d , - | sed 's/,/, /g')
    [ -n "$here" ]
}

# A new program ends what the old one does for customers. So this waits for their end, unless the
# owner says that it must not.
wait_for_customers() {
    # The job of root has waited before it starts this script.
    if [ "$BY_ITSELF$PAIRED" != 01 ] || [ -z "$(processes)" ]; then return 0; fi
    waited=0
    shown=
    while is_busy; do
        its_words
        if [ "${IOGRID_WAIT:-}" = 0 ]; then
            [ -z "$here" ] || warn "This cuts what runs on this $machine for customers: $here."
            return 0
        fi
        if [ "$here" != "$shown" ] && [ -n "$here" ]; then
            if [ -n "$shown" ]; then
                say "Still running for customers: $here."
            elif ! may_wait; then
                IOGRID_WAIT=0
                continue
            fi
            shown=$here
        fi
        if [ "$waited" -ge "$((${IOGRID_WAIT:-60} * 60))" ]; then
            die 1 "This has waited for ${IOGRID_WAIT:-60} min, and this $machine still works for customers: $here. Nothing was changed. Run this again later. With IOGRID_WAIT=<minutes> in front of 'sh' it waits longer, and with IOGRID_WAIT=0 it cuts what runs."
        fi
        # Until its service has heard that this machine takes nothing new, it is only seconds.
        pause=2
        [ -z "$here" ] || pause=10
        sleep "$pause"
        waited=$((waited + pause))
        # So that nobody has to type the password again after an hour.
        [ -z "$SUDO" ] || sudo -n true 2>/dev/null || true
    done
    [ -z "$shown" ] || say "Nothing runs for a customer any more. The installation goes on."
}

# What runs, what happens to it while this waits, and what it costs not to wait. The window of the
# package says the same.
its_words() {
    machine=computer
    [ "$OS" = linux ] || machine=Mac
    runs="This $machine works for customers right now: $here."
    new="Nothing new begins here meanwhile. A phone tells its user and closes within some minutes, and everything else goes on to its end."
    [ "$TAKES_NEW" = 0 ] || new="The program that runs can still take something new meanwhile."
    cuts="cuts all of that, and what is not saved or finished is lost for them."
}

# Says so, and asks where somebody can answer. No: the owner does not want to wait.
may_wait() {
    if [ -z "${IOGRID_WAIT:-}" ] && can_answer; then
        answer_to "
$runs
This can wait until nothing of it runs, for up to 60 minutes. $new
Not to wait $cuts
Wait? [Y/n] "
        case "$reply" in [nN] | [nN][oO]) return 1 ;; esac
        say "Waiting. Ctrl-C ends this and changes nothing here."
    else
        say "$runs This waits until nothing of it runs, for up to ${IOGRID_WAIT:-60} minutes. $new Not to wait: IOGRID_WAIT=0 in front of 'sh'. That $cuts"
    fi
}

# ---------------------------------------------------------------------------
# Identity and settings
# ---------------------------------------------------------------------------

# The files that pairing and the options change, and on a Mac all that an identity
# brings with it. The key comes last: where it is, everything is, also when the Mac lost its
# power in the middle of a move. SAVED=0: nothing was changed. HAD_STATE=0: there was
# nothing in the state folder. $COPY is a folder of whoever owns the state folder, for a
# service of the system that is root. In it lies what this puts back when it goes back: those
# files, whose names are in $KEPT, and the service files.
STATE_FILES="config.toml cert.pem key.pem"
ALL_FILES="config.toml cert.pem bearer.txt wg.key signing.key provider_id paused key.pem"

owner_of() {
    if [ "$OS" = darwin ]; then stat -f %u:%g "$1"; else stat -c %u:%g "$1"; fi
}

save_state() {
    if [ "$SYSTEM" = 1 ]; then
        COPY=$(as_root mktemp -d "$COPIES/iogrid.XXXXXX") \
            || die 1 "Root cannot write in $COPIES. Nothing was changed. Is the disk full?"
    else
        COPY=$(as_person mktemp -d) \
            || die 1 "The settings cannot be copied. Nothing was changed. Is the disk full?"
    fi
    [ "$OS" = linux ] || STATE_FILES="$ALL_FILES kept.json"
    if ! is_empty "$STATE"; then
        STATE_OWNER=$(owner_of "$STATE")
        for file in $STATE_FILES; do
            see at_state -e "$STATE/$file" || continue
            if [ "$OS" = darwin ] || is_alone; then
                hand_over as_service "$STATE/$file" as_root "$COPY/$file" || cannot_save "$STATE/$file"
            else
                at_state cp -RPp "$STATE/$file" "$COPY/" \
                    || die 1 "$STATE/$file cannot be read. It must belong to $OWNER. Nothing was changed."
            fi
            KEPT="$KEPT$file "
        done
        HAD_STATE=1
    elif [ "$PAIRED" = 1 ] && [ -z "$ADOPT" ]; then
        die 1 "The identity in $STATE cannot be read. Nothing was changed."
    fi
    SAVED=1
}

# cannot_save <file>: the account of the service has not read it. Says why, and what to do. "chown"
# is right only for a plain file without a second name: that could be a file of the system.
cannot_save() {
    if sum_for as_service "$1" >/dev/null; then
        die 1 "$1 could not be saved. Nothing was changed. Root cannot write the copy in $COPY. Is the disk full?"
    fi
    die 1 "$1 could not be saved. Nothing was changed. The account $SERVICE_USER cannot read it, or sudo was refused. Look what it is: sudo ls -l '$1'
If the line begins with -rw and then a 1, give the file to the service and run this again: sudo chown -h $SERVICE_USER '$1'
Anything else does not belong there. Move it away: sudo mv -n '$1' ${COPIES#/private}/"
}

# sh -c "$RESTORE" - <saved file> <file>: a new file beside it and a rename, so that
# the identity is whole at every moment. A file that did not change is not touched.
# shellcheck disable=SC2016 # expanded by the shell that runs it
RESTORE='cmp -s "$1" "$2" && exit 0
rm -f "$2.back"
cp -RPp "$1" "$2.back" && mv -f "$2.back" "$2" && exit 0
rm -f "$2.back"
exit 1'

state_back() {
    [ "$SAVED" = 1 ] || return 0
    if [ "$HAD_STATE" = 0 ]; then
        # All of it is from this run.
        at_state rm -rf "$STATE" || warn "Please delete $STATE, it is from this try."
        return 0
    fi
    puts=root
    if [ "$OS" = darwin ] || is_alone; then puts=service; fi
    for file in $STATE_FILES; do
        case " $KEPT$puts" in
            *" $file "*service) give_back "$COPY/$file" "$STATE/$file" || LOST=1 ;;
            *" $file "*) at_state sh -c "$RESTORE" - "$COPY/$file" "$STATE/$file" || LOST=1 ;;
            # The service made it meanwhile. Its owner may have told customers already.
            *) [ "$file" = signing.key ] || at_state rm -f "$STATE/$file" ;;
        esac
    done
    # Otherwise the account of the service has written them itself.
    [ "$SYSTEM$puts" != 1root ] || as_root chown -R "$STATE_OWNER" "$STATE" || LOST=1
}

# sh -c "$SAME" - <file> <cksum of what comes on the standard input>: is that in the file
# already? All of it is read, also when it is not: whoever sends it would end with an error.
# shellcheck disable=SC2016 # expanded by the shell that runs it
SAME='test -f "$1" && ! test -L "$1" && [ "$(cksum <"$1")" = "$2" ] && cmp -s - "$1"
same=$?
cat >/dev/null
exit "$same"'

# give_back <saved file> <file>: RESTORE, but root opens only what it has saved, and the account
# of the service only its own file.
give_back() {
    sum=$(sum_for as_root "$1") || return 1
    if as_root cat "$1" | as_service sh -c "$SAME" - "$2" "$sum"; then return 0; fi
    hand_over as_root "$1" as_service "$2"
}

# sh -c "$TAKE" - <file> <cksum of what comes on the standard input>
# shellcheck disable=SC2016 # expanded by the shell that runs it
TAKE='umask 077
rm -f "$1.back"
cat >"$1.back" && [ "$(cksum <"$1.back")" = "$2" ] && mv -f "$1.back" "$1" && exit 0
rm -f "$1.back"
exit 1'

# hand_over <who reads> <file> <who writes> <file>: each account opens only its own
# files. What another one has in its folder may be a link to a file that this one may
# read and the other may not. The new file is there whole or as it was.
hand_over() {
    sum=$(sum_for "$1" "$2") || return 1
    "$1" cat "$2" | "$3" sh -c "$TAKE" - "$4" "$sum"
}

# sum_for <who reads> <file>
# shellcheck disable=SC2016 # expanded by the shell that reads
sum_for() { "$1" sh -c 'test -f "$1" && cksum <"$1"' - "$2"; }

# sh -c "$TAKE_KEPT" - <state folder> <account> <names>: no link is followed, and a file with a second name stays
# root's, because that could be one of the system.
# shellcheck disable=SC2016 # expanded by the shell that runs it
TAKE_KEPT='cd "$1" || exit 1
who=$2
shift 2
for name; do
    [ -e "$name" ] || [ -L "$name" ] || continue
    find "./$name" -xdev \( -type d -o -links 1 \) -exec chown -h "$who" {} + || exit 1
done
chown "$who" .'

# macOS: 'iogridd uninstall --keep' has left something here for this installation, and has given the folder to
# root. The account of the service is a new one, maybe with another number.
take_kept() {
    [ "$OS" = darwin ] || return 0
    see as_root -f "$STATE/kept.json" || return 0
    mine=$(id -u "$SERVICE_USER"):$(id -g "$SERVICE_USER")
    [ "$(owner_of "$STATE")" != "$mine" ] || return 0
    TOOK=1
    # shellcheck disable=SC2086 # one word for each name
    as_root /bin/sh -c "$TAKE_KEPT" - "$STATE" "$mine" $STATE_NAMES \
        || die 1 "What was kept in $STATE could not be given to the service. Nothing of it is lost. Run this again."
    say "Found in $STATE what was kept of the installation before. Nothing of it is downloaded again."
}

# Everything below goes into the state folder of the service.
take_identity() {
    save_state
    [ "$OS" = darwin ] || [ -n "$ADOPT" ] || return 0
    at_state mkdir -p "$STATE"
    at_state chmod 700 "$STATE"
    [ "$OS" = linux ] || as_root chown "$SERVICE_USER:$SERVICE_USER" "$STATE"
    [ -n "$ADOPT" ] || return 0
    if [ "$OS" = darwin ]; then
        say "This machine stays the one that it is: its identity moves from $ADOPT to $STATE"
    else
        say "Using the identity in $ADOPT. That folder is not used any more. 'iogridd uninstall' deletes it with all that is in it."
    fi
    # Only the files of iogridd. Others may lie beside them.
    for file in $ALL_FILES; do
        see as_root -e "$ADOPT/$file" || continue
        hand_over as_reader "$ADOPT/$file" as_service "$STATE/$file" \
            || die 1 "$ADOPT/$file could not be copied. Nothing was changed. It must be a plain file, and the disk must have room. Look what it is: sudo ls -l '$ADOPT/$file'"
    done
    [ "$OS" = darwin ] || printf '%s\n' "$ADOPT" | as_service tee "$STATE/adopted-from" >/dev/null
}

# Is that the state folder, by whatever name? It may be a link to it.
is_state() {
    # shellcheck disable=SC2016 # expanded by the shell that answers
    ask as_root 'test "$1" -ef "$2" && echo yes' "$1" "$STATE"
    [ "$said" = yes ]
}

# macOS, when the new service runs: what it has taken over goes from the folder of the
# person, and nothing else. The machine is not in two places then.
clear_old() {
    left=0
    for folder in "$ADOPT" "$PERSON_HOME/.iogrid"; do
        if [ -z "$folder" ] || ! see as_root -s "$folder/key.pem" || is_state "$folder" \
            || ! same_file "$folder/key.pem" "$STATE/key.pem"; then
            continue
        fi
        # Whoever has read there removes there, for the same reason.
        find_whose "$folder"
        as_user "$whose" rm -rf "$folder/ios-builds" || left=1
        for file in adopted-from run/iogridd.sock $ALL_FILES; do as_user "$whose" rm -f "$folder/$file" || left=1; done
        as_user "$whose" rmdir "$folder/run" "$folder" 2>/dev/null || true
    done
    # The virtual machines of builds in which an older version was killed.
    for vm in "$PERSON_HOME"/.tart/vms/iogridd-ios-*-*-*-*-*; do
        [ ! -d "$vm" ] || as_user "$PERSON" rm -rf "$vm"
    done
    if ls -d "$PERSON_HOME"/.tart/cache/OCIs/ghcr.io/cirruslabs/macos-*-xcode >/dev/null 2>&1; then
        say "An older version may have fetched the large images in $PERSON_HOME/.tart/cache. It needs them no more: if you do not use Tart yourself, delete that folder."
    fi
    return "$left"
}

# use_code <program file> <options>: "iogridd pair" with the code on its standard
# input, because everybody on this machine can read a command line, and sudo writes it
# into its log. $answer becomes what it says.
use_code() {
    file=$1
    shift
    [ "${IOGRID_CHANGE_ACCOUNT:-}" != 1 ] || set -- "$@" --change-account
    [ -z "$COORDINATOR_URL" ] || set -- "$@" --coordinator-url "$COORDINATOR_URL"
    answer=$(printf '%s\n' "$CODE" | iogridd_with "$file" pair "$@" 2>&1)
}

# Ask the server if it would take the code. This uses nothing up.
check_code() {
    REFUSED=
    [ -n "$CODE" ] || return 0
    rc=0
    use_code "$NEW" --check || rc=$?
    [ "$rc" != 0 ] || return 0
    if [ "$rc" = 5 ]; then
        warn "This machine is in one iogrid account, and the command comes from another one: from the account of the person who signed in at $ONBOARD_URL and copied it."
        die 4 "Nothing was changed. If you did not copy it yourself, do not go on. If you want to move the machine to that account, put IOGRID_CHANGE_ACCOUNT=1 in front of 'sh' and run the command again."
    fi
    [ "$PAIRED" = 1 ] || die 4 "Nothing was installed. $answer"
    warn "This machine is paired already: going on with the update, without the code. $answer"
    REFUSED=$answer
    CODE=
}

# The last step, when the new program runs. So a program that does not come up leaves no
# entry on the server, neither in this account nor in another one.
pair() {
    if ! use_code "$PROGRAM"; then
        runs="The program is installed and runs, but this machine is not paired yet."
        [ "$PAIRED" = 0 ] || runs="The program is up to date and runs as the machine that it was."
        die 4 "$runs $answer"
    fi
    PAIRED=1
    if restart && wait_until_up; then return 0; fi
    die 3 "This machine is paired, but the program does not run again. Please run the same command once more."
}

# Hand the options of this command to the program, which keeps them.
configure() {
    set --
    if [ "$WANT_VPN" = 1 ]; then
        set -- "IOGRID_VPN_SVC_URL=${COORDINATOR_URL:-https://api.iogrid.org}" IOGRID_SHARE_CONNECTION=yes
    elif [ "$WANT_VPN" = 0 ]; then
        set -- IOGRID_VPN_SVC_URL= IOGRID_SHARE_CONNECTION=no
    fi
    [ -z "${IOGRID_WAN_IFACE:-}" ] || set -- "$@" "IOGRID_WAN_IFACE=$IOGRID_WAN_IFACE"
    [ -z "${IOGRID_PUBLIC_IP:-}" ] || set -- "$@" "IOGRID_PUBLIC_IP=$IOGRID_PUBLIC_IP"
    [ -z "${IOGRID_REGION:-}" ] || set -- "$@" "IOGRID_REGION=$IOGRID_REGION"
    [ -z "${IOGRID_KEEP_AWAKE:-}" ] || set -- "$@" "IOGRID_KEEP_AWAKE=$IOGRID_KEEP_AWAKE"
    [ -z "${IOGRID_IOS_RUNNER:-}" ] || set -- "$@" "IOGRID_IOS_RUNNER=$IOGRID_IOS_RUNNER"
    [ -z "$ANDROID" ] || set -- "$@" "IOGRID_ANDROID_BUILDS=$ANDROID"
    [ -z "$WANT_PROGRAMS" ] || set -- "$@" "IOGRID_PROGRAMS=$WANT_PROGRAMS"
    [ $# -gt 0 ] || return 0
    answer=$(as_service env "IOGRID_STATE_DIR=$STATE" "$@" "$NEW" configure 2>&1) \
        || die 1 "The program does not take these options: $answer"
}

# ---------------------------------------------------------------------------
# The account of the service
# ---------------------------------------------------------------------------

# macOS: an account as its own services have one, without password, shell and home, and
# with a group of its own. Before anything belongs to it.
#
# Its number is one of 450 to 499; from 500 on they are for persons. Changing the number of an
# account and deleting one needs the right to administer the computer. In the Terminal macOS
# asks the person for it; over ssh not even root has it, and a wrong number would stay. A new
# account has no number until somebody writes it, and that works in both cases. sysadminctl is
# not used: without that right it leaves an account with the next number of a person.
make_account() {
    [ "$OS" = darwin ] || return 0
    if number=$(id -u "$SERVICE_USER" 2>/dev/null); then
        if [ "$number" -gt 499 ]; then
            say "The account $SERVICE_USER has the number $number, which is one for a person. It has no password, no shell and no rights, so this update keeps it."
        fi
        ! has_own_group || return 0
    else
        # The group may be left from before.
        number=$(known "/Groups/$SERVICE_USER" PrimaryGroupID)
        number=${number:-450}
        while is_taken "$number"; do number=$((number + 1)); done
        [ "$number" -le 499 ] || die 1 "macOS has no free number for an account of a service."
        MADE_USER=1
    fi
    if [ -z "$(known "/Groups/$SERVICE_USER" PrimaryGroupID)" ]; then
        as_root dseditgroup -o create -i "$number" "$SERVICE_USER" >"$WORK/account" 2>&1 || no_account
    fi
    if [ "$MADE_USER" = 1 ]; then
        # One without a number may be left from before.
        [ -n "$(known "/Users/$SERVICE_USER" RecordName)" ] \
            || as_root dscl . -create "/Users/$SERVICE_USER" >"$WORK/account" 2>&1 || no_account
        with UserShell /usr/bin/false
        with Password '*'
        with IsHidden 1
        with NFSHomeDirectory /var/empty
        with RealName ioGrid
    fi
    with PrimaryGroupID "$number"
    # The last one: only with a number it is an account, and then it is closed already. macOS can
    # refuse the line although the number is there, so only what is there counts.
    if [ "$MADE_USER" = 1 ]; then
        as_root dscl . -create "/Users/$SERVICE_USER" UniqueID "$number" >"$WORK/account" 2>&1 || true
    fi
    i=0
    # macOS remembers the old answer for a moment.
    until [ "$(id -u "$SERVICE_USER" 2>/dev/null)" = "$number" ] && has_own_group; do
        i=$((i + 1))
        if [ "$i" -ge 15 ]; then
            id "$SERVICE_USER" >>"$WORK/account" 2>&1 || true
            no_account "the number $number and a group of its own"
        fi
        sleep 1
    done
}

# with <key> <value>: the account of the service gets this.
with() { as_root dscl . -create "/Users/$SERVICE_USER" "$1" "$2" >"$WORK/account" 2>&1 || no_account "$1"; }

no_account() {
    die 1 "macOS did not make the account $SERVICE_USER as a service needs it${1:+ ($1)}: $(tail -n 2 "$WORK/account" | tr '\n' ' '). Run the same command in the Terminal of this Mac, and allow it to administer the computer when macOS asks."
}

has_own_group() {
    [ "$(known "/Groups/$SERVICE_USER" PrimaryGroupID)" = "$number" ] \
        && [ "$(id -g "$SERVICE_USER")" = "$number" ] && ! is_member 20
}

# Does another account or group have this number?
is_taken() {
    { dscl . -list /Users UniqueID; dscl . -list /Groups PrimaryGroupID; } \
        | awk -v number="$1" -v ours="$SERVICE_USER" \
            '$NF == number && $1 != ours { taken = 1 } END { exit !taken }'
}

# What this run has made for the service goes again.
unmake_account() {
    [ "$MADE_USER" = 1 ] || return 0
    MADE_USER=0
    if [ "$OS" = linux ]; then
        if command -v userdel >/dev/null; then as_root userdel "$SERVICE_USER"; else as_root deluser "$SERVICE_USER"; fi 2>/dev/null
        return 0
    fi
    # Softnet starts for that account only.
    as_root /bin/sh -c "$REMOVE_TOOLS" - "$TOOLS" || true
    as_root dscl . -delete "/Users/$SERVICE_USER" >/dev/null 2>&1
    if [ -n "$(known "/Users/$SERVICE_USER" RecordName)" ]; then
        # Its group stays with it, so that nobody else gets the number.
        by_yourself "delete the account $SERVICE_USER in the Terminal of this Mac: $DELETE_ACCOUNT"
        return 0
    fi
    as_root dscl . -delete "/Groups/$SERVICE_USER" >/dev/null 2>&1
}

# ---------------------------------------------------------------------------
# What the service manager gets
# ---------------------------------------------------------------------------

user_unit() {
    cat <<EOF
[Unit]
Description=iogrid provider
Documentation=https://iogrid.org/onboard
StartLimitIntervalSec=0

[Service]
ExecStart=$PROGRAM run
Environment="IOGRID_STATE_DIR=$STATE"
Restart=on-failure
RestartSec=10
NoNewPrivileges=yes

[Install]
WantedBy=default.target
EOF
}

# systemd_unit [more lines for the service]
systemd_unit() {
    cat <<EOF
[Unit]
Description=iogrid provider
Documentation=https://iogrid.org/onboard
Wants=network-online.target
After=network-online.target
StartLimitIntervalSec=0

[Service]
ExecStart=$PROGRAM run
Environment="IOGRID_STATE_DIR=$STATE"
User=$SERVICE_USER
Group=$SERVICE_USER
Restart=on-failure
RestartSec=10
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=$STATE
EOF
    if [ "$VPN" = 1 ]; then
        cat <<EOF
# A VPN exit makes a network device and forwards packets. The program calls ip
# and iptables for that, so they inherit the two rights (ambient).
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
RuntimeDirectory=iogridd
Environment=XTABLES_LOCKFILE=/run/iogridd/xtables.lock
EOF
    else
        echo 'CapabilityBoundingSet='
    fi
    [ -z "${1:-}" ] || printf '%s\n' "$1"
    cat <<EOF

[Install]
WantedBy=multi-user.target
EOF
}

# The same for OpenRC. It cannot close the rest of the disk to the program as systemd does: that has an account
# of its own, and what it says goes to the log of the system.
openrc_unit() {
    cat <<EOF
#!/sbin/openrc-run
# Written by the installer of iogrid (https://iogrid.org/onboard).
export "IOGRID_STATE_DIR=$STATE"
EOF
    if [ "$VPN" = 1 ]; then
        cat <<EOF
export "XTABLES_LOCKFILE=/run/iogridd/xtables.lock"
# A VPN exit makes a network device and forwards packets. The program calls ip
# and iptables for that, so they inherit the two rights.
capabilities="^cap_net_admin,^cap_net_raw"
EOF
    fi
    cat <<EOF

description="iogrid provider"
supervisor=supervise-daemon
command="$PROGRAM"
command_args=run
command_user="$SERVICE_USER:$SERVICE_USER"
pidfile="/run/\$RC_SVCNAME.pid"
respawn_delay=10
respawn_max=0
no_new_privs=yes
umask=077
output_logger="logger -t iogridd -p daemon.info"
error_logger="logger -t iogridd -p daemon.info"

depend() {
    need net
    use dns logger
    after firewall
}

start_pre() {
    checkpath --directory --mode 0755 --owner "$SERVICE_USER:$SERVICE_USER" /run/iogridd
EOF
    [ "$VPN" = 0 ] || cat <<EOF
    [ -e /dev/net/tun ] || modprobe tun
    # Everybody may open it, as on other Linuxes: a device needs the right for the network all the same.
    chmod 0666 /dev/net/tun
EOF
    echo "}"
}

# Alpine has no useradd.
small_account() {
    as_root addgroup -S "$SERVICE_USER" 2>/dev/null || true
    as_root adduser -S -D -H -h "$STATE" -s /sbin/nologin -G "$SERVICE_USER" "$SERVICE_USER"
}

# It is root, because only root can lock a program in and hold it to its limits. On the internet it asks
# only the registries that the images are in, and ioGrid's server which address this home has. It answers
# only the account of the program, and reads in its folder which server that is.
place_unit() {
    cat <<EOF
[Unit]
Description=iogrid: the place that locks programs of customers in
Documentation=https://iogrid.org/onboard
Wants=network-online.target
After=network-online.target
StartLimitIntervalSec=0

[Service]
ExecStart=$PLACE_TOOLS/iogrid-place place-host --account $SERVICE_USER
Environment="IOGRID_STATE_DIR=$STATE"
RuntimeDirectory=iogrid-programs
RuntimeDirectoryMode=0755
Restart=always
RestartSec=5
# Below its own control group each program has one with its limits. A program that needs too much memory
# ends alone.
Delegate=yes
OOMPolicy=continue
TasksMax=infinity
LimitNOFILE=1048576
# What customers bring lies in its memory, and goes from there to no disk: neither as swap nor after a crash. With
# a limit of 0 the kernel still hands the memory to a program that collects crashes, with 1 it does not.
MemorySwapMax=0
LimitCORE=1
# First it cleans up after the programs, and for that it needs what it has started.
KillMode=mixed
TimeoutStopSec=90
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
EOF
}

# The job of root that gets new versions, as update_host on a Mac. It is no service that stays: it
# looks, and ends. "SUDO_USER" is whose service it is, as sudo says it to this script.
update_unit() {
    cat <<EOF
[Unit]
Description=iogrid: gets new versions of the program
Documentation=https://iogrid.org/onboard
Wants=network-online.target
After=network-online.target
StartLimitIntervalSec=0

[Service]
Type=oneshot
ExecStart=$UPDATER update-host
Environment="IOGRID_STATE_DIR=$STATE"
Environment="IOGRID_BIN_DIR=$(dirname "$PROGRAM")"
EOF
    [ "$SYSTEM" = 1 ] || echo "Environment=\"SUDO_USER=$PERSON\""
}

# iogridd writes there which version it wants.
update_path() {
    cat <<EOF
[Unit]
Description=iogrid: hears when a new version is wanted
Documentation=https://iogrid.org/onboard

[Path]
PathChanged=$STATE/update-wanted

[Install]
WantedBy=multi-user.target
EOF
}

# For what a power cut has left half done, and for a wish that nobody has heard.
update_timer() {
    cat <<EOF
[Unit]
Description=iogrid: looks for what is left of a new version
Documentation=https://iogrid.org/onboard

[Timer]
OnBootSec=1min
OnUnitInactiveSec=10min

[Install]
WantedBy=timers.target
EOF
}

# launchd_file <label> <lines about what it does>
launchd_file() {
    cat <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$1</string>
$2
</dict>
</plist>
EOF
}

# The lines for what runs in the account of the service.
in_its_account() {
    cat <<EOF
  <key>UserName</key><string>$SERVICE_USER</string>
  <key>GroupName</key><string>$SERVICE_USER</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key><string>$STATE</string>
    <key>IOGRID_STATE_DIR</key><string>$STATE</string>
    <key>PATH</key><string>$MAC_PATH</string>
  </dict>
  <key>WorkingDirectory</key><string>$STATE</string>
EOF
}

# When it is stopped, the program first deletes the virtual machines of its
# running builds; launchd would kill it after 20 seconds.
launch_daemon() {
    # macOS slows down what is in the background, also the reading of an image. The owner of a
    # Mac that can build may say yes to that later.
    kind=Background
    [ -n "$(why_nothing)" ] || kind=Standard
    launchd_file "$LABEL" "$(in_its_account)
  <key>ProgramArguments</key>
  <array>
    <string>$PROGRAM</string>
    <string>run</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ExitTimeOut</key><integer>45</integer>
  <key>ProcessType</key><string>$kind</string>
  <key>StandardOutPath</key><string>$LOG</string>
  <key>StandardErrorPath</key><string>$LOG</string>"
}

# launchd listens, and starts the program for each connection. That is a virtual machine
# then. Only the account of the service may connect, and the socket lies in a folder of
# root. The same path is in daemon/crates/workload-ios/src/vm_host.rs.
# SessionCreate: a security session of its own, so it sees no screen of a person. Else macOS 15
# ends each machine at once (docs/adr/0001-ios-build-isolation.md, Addendum 15).
vm_host() {
    launchd_file "$VM_HOST" "$(in_its_account)
  <key>ProgramArguments</key>
  <array>
    <string>$PROGRAM</string>
    <string>vm-host</string>
  </array>
  <key>ProcessType</key><string>Interactive</string>
  <key>SessionCreate</key><true/>
$(for_each_connection vm.sock)"
}

# In the same way, and as root: launchd starts it only while iogridd wants the tools, and it
# takes one of three words, see vm_tools. The folder of the program is one that only root can
# change (check_folder).
tools_host() {
    launchd_file "$TOOLS_HOST" "  <key>ProgramArguments</key>
  <array>
    <string>$PROGRAM</string>
    <string>tools-host</string>
  </array>
$(for_each_connection tools.sock)"
}

# The job of root that gets new versions. It starts with the Mac, to finish what a power cut has
# left, and when iogridd writes into that file which version it wants. Its program is that of
# the version that runs, under a name of its own: so it is there when a new one does not start,
# and stop_processes leaves it alone.
update_host() {
    launchd_file "$UPDATE_HOST" "  <key>ProgramArguments</key>
  <array>
    <string>$UPDATER</string>
    <string>update-host</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>IOGRID_STATE_DIR</key><string>$STATE</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>WatchPaths</key>
  <array>
    <string>$STATE/update-wanted</string>
  </array>
  <key>StartInterval</key><integer>600</integer>
  <key>StandardOutPath</key><string>$LOG</string>
  <key>StandardErrorPath</key><string>$LOG</string>"
}

# The program under its second name.
put_updater() {
    # mv leaves both names when they are one file already.
    as_root rm -f "$UPDATER.new" \
        && as_root ln "$PROGRAM" "$UPDATER.new" \
        && as_root mv -f "$UPDATER.new" "$UPDATER" \
        && as_root rm -f "$UPDATER.new"
}

for_each_connection() {
    cat <<EOF
  <key>inetdCompatibility</key>
  <dict><key>Wait</key><false/></dict>
  <key>Sockets</key>
  <dict>
    <key>Listeners</key>
    <dict>
      <key>SockPathName</key><string>$PUBLIC/$1</string>
      <key>SockPathMode</key><integer>384</integer>
      <key>SockPathOwner</key><integer>$(id -u "$SERVICE_USER")</integer>
      <key>SockPathGroup</key><integer>$(id -g "$SERVICE_USER")</integer>
    </dict>
  </dict>
EOF
}

# The service files that may be here: first the ones of this installer, then the ones of
# older installers, which the service replaces.
service_files() {
    if [ "$OS" = darwin ]; then
        echo "$DAEMONS/$LABEL.plist"
        echo "$DAEMONS/$VM_HOST.plist"
        echo "$DAEMONS/$TOOLS_HOST.plist"
        # It cannot stop the one that has started it.
        [ "$BY_ITSELF" = 1 ] || echo "$DAEMONS/$UPDATE_HOST.plist"
        old_service_files
    elif [ "$SYSTEM" = 1 ]; then
        echo "$SYSTEM_UNIT"
        [ "$INIT" = openrc ] || echo "$PLACE_UNIT"
    else
        echo "$PERSON_HOME/.config/systemd/user/$UNIT"
    fi
}

old_service_files() {
    if [ "$OS" = darwin ]; then
        echo "$PERSON_HOME/Library/LaunchAgents/$LABEL.plist"
        echo "$PERSON_HOME/Library/LaunchAgents/io.iogrid.daemon.plist"
        echo "$PERSON_HOME/Library/LaunchAgents/org.iogrid.plist"
        echo "/Library/LaunchAgents/$LABEL.plist"
    elif [ "$SYSTEM" = 1 ]; then
        echo "$PERSON_HOME/.config/systemd/user/$UNIT"
    fi
}

label_of() {
    case "$1" in
        */org.iogrid.plist) echo org.iogrid.iogridd ;;
        *) basename "$1" .plist ;;
    esac
}

# Service files outside the home folder belong to root.
as_owner_of() {
    path=$1
    shift
    case "$path" in
        "$PERSON_HOME"/*) as_user "$PERSON" "$@" ;;
        *) as_root "$@" ;;
    esac
}
# Beside it first: a full disk or a power cut leaves the one that was there.
# shellcheck disable=SC2016 # expanded by the shell that writes
write_file() {
    as_owner_of "$1" sh -c 'cat >"$1.new" && mv -f "$1.new" "$1" || { rm -f "$1.new"; exit 1; }' - "$1"
}
remove_file() { [ ! -f "$1" ] || as_owner_of "$1" rm -f "$1"; }

# ---------------------------------------------------------------------------
# Stop, start, wait
# ---------------------------------------------------------------------------

# sh -c "$APART" - <log> <program and arguments>: start it in the background, in a
# process group of its own. A Ctrl-C goes to the whole group of this installer, and
# the program must not hear it. macOS has no setsid; its shell can make the group.
# shellcheck disable=SC2016 # expanded by the shell that runs it
APART='log=$1
shift
if command -v setsid >/dev/null; then set -- setsid "$@"; else set -m; fi
nohup "$@" </dev/null >>"$log" 2>&1 &'

# Stop every iogridd and wait until it is gone. It may first have to delete the
# virtual machines of running iOS builds.
stop_processes() {
    i=0
    while [ -n "$(processes)" ]; do
        [ "$i" -lt 50 ] || return 1
        signal=TERM
        [ "$i" -lt 45 ] || signal=KILL
        processes | while read -r pid; do as_root kill "-$signal" "$pid" </dev/null 2>/dev/null || true; done
        i=$((i + 1))
        sleep 1
    done
}

# macOS: what else runs in the account of the service, for example a virtual machine that
# has outlived it. Before root touches its folder.
end_account() {
    if [ "$OS" != darwin ] || ! id "$SERVICE_USER" >/dev/null 2>&1; then return 0; fi
    number=$(id -u "$SERVICE_USER")
    i=0
    while pgrep -U "$number" >/dev/null && [ "$i" -lt 10 ]; do
        as_root pkill -KILL -U "$number" </dev/null 2>/dev/null || true
        i=$((i + 1))
        sleep 1
    done
}

# in_domain <service file> <words of launchctl, with JOB and DOMAIN>: launchd has one
# domain for the services of the system, and one for each person on the screen.
in_domain() {
    file=$1
    shift
    domain=gui/$(id -u "$PERSON")
    asker=$PERSON
    case "$file" in
        "$DAEMONS"/*)
            domain=system
            asker=root
            ;;
    esac
    for word in "$@"; do
        shift
        case "$word" in
            JOB) word=$domain/$(label_of "$file") ;;
            DOMAIN) word=$domain ;;
        esac
        set -- "$@" "$word"
    done
    if [ "$1" = print ]; then
        launchctl "$@"
    elif [ "$asker" = root ]; then
        as_root launchctl "$@"
    else
        as_user "$asker" launchctl "$@"
    fi
}

is_loaded() { in_domain "$1" print JOB >/dev/null 2>&1; }

# job_pid <service file>: the process of a service of launchd, or nothing.
job_pid() {
    in_domain "$1" print JOB 2>/dev/null | sed -n 's/^[[:space:]]*pid = \([0-9]*\)$/\1/p' | sed -n 1p
}

# launch_out <service file>: stop it and wait until its process is gone.
launch_out() {
    is_loaded "$1" || return 0
    pid=$(job_pid "$1")
    in_domain "$1" bootout JOB 2>/dev/null || true
    i=0
    while { is_loaded "$1" || { [ -n "$pid" ] && ! is_gone "$pid"; }; } && [ "$i" -lt 50 ]; do
        i=$((i + 1))
        sleep 1
    done
}

# Remember what runs now and how it is started again: in this shell, and the service files in
# $COPY. This changes nothing, so somebody who presses Ctrl-C here finds everything as it was.
note_old() {
    [ -z "$(processes)" ] || RAN=1
    if [ "$OS" = darwin ]; then
        [ ! -e "$UPDATER" ] || HAD_UPDATER=1
    elif [ "$PROGRAM_OF" = root ] && [ -f "$UPDATE_UNIT.path" ]; then
        HAD_UPDATER=1
    fi
    n=0
    # The numbers of those that are there.
    SERVICES=$(service_files | while read -r file; do
        n=$((n + 1))
        [ -f "$file" ] || continue
        as_owner_of "$file" cat "$file" </dev/null | at_state tee "$COPY/service.$n" >/dev/null || true
        is_as_saved "$n" "$file" || die 1 "$file could not be saved. Nothing was changed."
        echo "$n"
    done)

    if [ "$OS" = darwin ]; then
        RUNNING=$(service_files | while read -r file; do
            if [ -f "$file" ] && is_loaded "$file"; then printf '%s\n' "$file"; fi
        done)
        OF_SERVICES=$(service_files | while read -r file; do job_pid "$file"; done)
        LOGS=$(service_files | while read -r file; do log_in "$file"; done | sort -u)
    else
        managers=ctl
        if [ "$SYSTEM" = 1 ] && [ "$PERSON" != root ]; then managers="ctl user_ctl"; fi
        RUNNING=$(for manager in $managers; do how_it_runs "$manager"; done)
        OF_SERVICES=$(
            for manager in $managers; do "$manager" show -p MainPID --value "$UNIT" 2>/dev/null || true; done
            if [ "$SYSTEM" = 0 ] && is_dead_unit; then systemctl show -p MainPID --value "$UNIT" 2>/dev/null || true; fi
        )
    fi

    BY_HAND=
    for pid in $(processes); do
        if has "$OF_SERVICES" "$pid"; then continue; fi
        if [ -z "$(noted "$pid" command)" ] && ! remember "$pid"; then
            is_gone "$pid" || die 1 "Process $pid cannot be read. Nothing was changed. Stop it ('sudo kill $pid'), then run this again."
            continue
        fi
        BY_HAND="$BY_HAND $pid"
    done
}

# has <lines> <line>
has() { printf '%s\n' "$1" | grep -qxF -- "$2"; }

# is_as_saved <number> <service file>
is_as_saved() { at_state cat "$COPY/service.$1" </dev/null | as_owner_of "$2" cmp -s - "$2"; }

# The process of the job of root that gets new versions, when it is at work.
update_pid() {
    if [ "$OS" = darwin ]; then
        job_pid "$DAEMONS/$UPDATE_HOST.plist"
    elif [ -f "$UPDATE_UNIT.path" ]; then
        systemctl show -p MainPID --value "$UPDATE_JOB.service" 2>/dev/null | sed '/^0*$/d'
    fi
}

# Two that put a program there at the same time would leave half of each.
not_two() {
    machine=computer
    [ "$OS" = linux ] || machine=Mac
    ! see as_root -e "$JOURNAL" \
        || die 1 "This $machine is updating itself right now. Nothing was changed. Run this again in ten minutes."
}

# The job of root may have begun while this one asked and fetched.
stop_updates() {
    [ "$BY_ITSELF" = 0 ] || return 0
    if [ "$OS" = linux ]; then
        [ "$HAD_UPDATER" = 1 ] || return 0
        # First what starts it. If this ends too early, finish starts that again, and then the job
        # puts back what it had begun.
        UPDATES_STOPPED=1
        as_root systemctl stop "$UPDATE_JOB.path" "$UPDATE_JOB.timer"
        [ -n "$(update_pid)" ] || return 0
        not_two
        as_root systemctl stop "$UPDATE_JOB.service"
        not_two
        return 0
    fi
    [ -n "$(update_pid)" ] || return 0
    not_two
    launch_out "$DAEMONS/$UPDATE_HOST.plist"
    # What it has started has a group of its own, so launchd leaves it.
    as_root pkill -KILL -f "$(dirname "$PROGRAM")/update/" || true
    if see as_root -e "$JOURNAL"; then
        # In the last moment. It puts back what it has begun.
        (launch "$DAEMONS/$UPDATE_HOST.plist") || true
        not_two
    fi
}

# Stop what runs now. note_old knows how to start it again.
stop_old() {
    if [ "$OS" = darwin ]; then
        service_files | while read -r file; do launch_out "$file" </dev/null; done
    else
        ctl stop "$UNIT" 2>/dev/null || true
        if [ "$SYSTEM" = 1 ]; then
            # After the program: that says goodbye to those who have something running here.
            if [ -f "$PLACE_UNIT" ]; then ctl disable --now "$PLACE" 2>/dev/null || true; fi
            [ "$PERSON" = root ] || user_ctl disable --now "$UNIT" 2>/dev/null || true
        elif is_dead_unit; then
            as_root systemctl disable --now "$UNIT" 2>/dev/null || true
            as_root rm -f "$SYSTEM_UNIT"
        fi
    fi

    for pid in $BY_HAND; do
        warn "Stopping a program that somebody started by hand: $(command_of "$pid")"
        warn "Of its options only these carry over: the state folder, and for a VPN exit region, interface and address."
    done
    stop_processes || die 3 "Another iogridd comes back whenever it is stopped (process $(processes | tr '\n' ' ')). Stop what starts it, then run this again."
    end_account
}

# how_it_runs <ctl or user_ctl>
how_it_runs() {
    if "$1" is-enabled --quiet "$UNIT" 2>/dev/null; then echo "$1 enable"; fi
    if "$1" is-active --quiet "$UNIT" 2>/dev/null; then echo "$1 start"; fi
}

# macOS: the folder that everybody sees, and the log, which administrators can read.
make_public() {
    [ -d "$PUBLIC" ] || MADE_PUBLIC=1
    [ -d "$(dirname "$LOG")" ] || MADE_LOG=1
    as_root mkdir -p "$PUBLIC/run" "$(dirname "$LOG")"
    as_root chmod 755 "$PUBLIC" "$PUBLIC/run" "$(dirname "$LOG")"
    as_root chown "$SERVICE_USER:$SERVICE_USER" "$PUBLIC/run"
    # Whoever updates it later does not take this over.
    [ -f "$PUBLIC/installed-by" ] || id -u "$PERSON" | as_root tee "$PUBLIC/installed-by" >/dev/null
    as_root touch "$LOG"
    as_root chown "$SERVICE_USER:admin" "$LOG"
    as_root chmod 640 "$LOG"
}

# The log of an older version is the owner's to read or to delete.
name_old_logs() {
    printf '%s\n' "$LOGS" | while read -r log; do
        if [ "$log" = "$LOG" ] || [ ! -f "$log" ]; then continue; fi
        say "The log is $LOG from now on. The one until now stays: $log. Nothing writes there any more, so delete it when you do not need it."
    done
}

start_new() {
    service=$(service_files | sed -n 1p)
    if [ "$OS" = darwin ]; then
        make_public
        launch_daemon | write_file "$service"
        vm_host | write_file "$DAEMONS/$VM_HOST.plist"
        if [ "$KNOWS_TOOLS" = 1 ]; then
            tools_host | write_file "$DAEMONS/$TOOLS_HOST.plist"
        else
            remove_file "$DAEMONS/$TOOLS_HOST.plist"
        fi
        if [ "$KNOWS_UPDATES" = 1 ]; then
            update_host | write_file "$DAEMONS/$UPDATE_HOST.plist"
        else
            remove_file "$DAEMONS/$UPDATE_HOST.plist"
        fi
        old_service_files | while read -r file; do remove_file "$file" </dev/null; done
        launch "$DAEMONS/$VM_HOST.plist"
        [ "$KNOWS_TOOLS" = 0 ] || launch "$DAEMONS/$TOOLS_HOST.plist"
        launch "$service"
    elif [ "$SYSTEM" = 1 ]; then
        if ! id "$SERVICE_USER" >/dev/null 2>&1; then
            MADE_USER=1
            command -v useradd >/dev/null || small_account
            id "$SERVICE_USER" >/dev/null 2>&1 || as_root useradd --system --user-group --no-create-home --home-dir "$STATE" \
                --shell "$(command -v nologin || echo /bin/false)" "$SERVICE_USER"
        fi
        if ! is_alone; then
            as_root mkdir -p "$STATE"
            as_root chmod 700 "$STATE"
            as_root chown -R "$SERVICE_USER:$SERVICE_USER" "$STATE"
        fi
        start_place
        "${INIT}_unit" | write_file "$service"
        ctl daemon-reload
        ctl enable --quiet "$UNIT"
        ctl restart "$UNIT"
    else
        as_owner mkdir -p "$(dirname "$service")"
        user_unit | write_file "$service"
        # Without lingering the service would stop when the person logs out.
        loginctl enable-linger "$PERSON" 2>/dev/null \
            || as_root loginctl enable-linger "$PERSON" 2>/dev/null \
            || warn "The program will stop when you log out: 'loginctl enable-linger $PERSON' failed."
        i=0
        until user_ctl daemon-reload 2>"$WORK/systemctl"; do
            i=$((i + 1))
            [ "$i" -lt 15 ] || die 3 "systemctl --user does not answer: $(cat "$WORK/systemctl")"
            sleep 1
        done
        user_ctl enable --quiet "$UNIT"
        user_ctl restart "$UNIT"
    fi
}

# After the pairing, so that the program takes its identity. A Ctrl-C must not come
# between stop and start.
restart() {
    trap '' HUP INT TERM
    if [ "$OS" = darwin ]; then
        service=$(service_files | sed -n 1p)
        launch_out "$service"
        stop_processes && launch "$service"
    elif [ "$SYSTEM" = 1 ]; then
        # root wrote the certificate.
        as_root chown -R "$SERVICE_USER:$SERVICE_USER" "$STATE" && ctl restart "$UNIT"
    else
        ctl restart "$UNIT"
    fi
    rc=$?
    on_signals
    return "$rc"
}

on_signals() { trap 'trap "" HUP INT TERM; exit 130' HUP INT TERM; }

# launch <service file>
launch() {
    in_domain "$1" enable JOB 2>/dev/null || true
    # Right after it was stopped, launchd refuses the same service for a moment.
    i=0
    until in_domain "$1" bootstrap DOMAIN "$1" 2>"$WORK/launchctl"; do
        i=$((i + 1))
        [ "$i" -lt 10 ] || die 3 "launchctl does not take the service: $(cat "$WORK/launchctl")"
        sleep 1
    done
}

# The process of the service. Empty or 0: it has none.
service_pid() {
    if [ "$OS" = linux ]; then
        ctl show -p MainPID --value "$UNIT"
    else
        job_pid "$(service_files | sed -n 1p)"
    fi
}

# Wait until the program is up, and see that the service keeps the same process
# for a moment: a service that starts again and again is not up, whoever answers.
wait_until_up() {
    good=0
    before=
    i=0
    while [ "$i" -lt 40 ]; do
        i=$((i + 1))
        sleep 1
        rc=0
        STATUS=$(iogridd_with "$PROGRAM" status 2>&1) || rc=$?
        # 4 = it runs but is not paired; the macOS package installs it like that.
        if [ "$rc" = 4 ] && [ "$PAIRED" = 0 ]; then rc=0; fi
        pid=$(service_pid)
        if [ "$rc" = 0 ] && [ "${pid:-0}" != 0 ] && [ "$pid" = "$before" ]; then
            good=$((good + 1))
            [ "$good" -lt 3 ] || return 0
        else
            good=0
        fi
        before=$pid
    done
    [ -z "$STATUS" ] || warn "$STATUS"
    lines=$(last_lines | in_words)
    if [ -n "$lines" ]; then
        warn "The last lines of its log:"
        (printf '%s\n' "$lines" >&2) || true
    fi
    return 1
}

last_lines() {
    if [ "$OS" = darwin ]; then
        as_root tail -n 20 "$LOG" || true
    elif [ "$INIT" = openrc ]; then
        as_root grep iogridd /var/log/messages 2>/dev/null | tail -n 20 || true
    elif [ "$SYSTEM" = 1 ]; then
        as_root journalctl -u "$UNIT" -n 20 --no-pager || true
    else
        as_owner journalctl --user -u "$UNIT" -n 20 --no-pager || true
    fi
}

# Each line of the log is an object in JSON. A person needs the time, how bad it is, and
# the words.
in_words() {
    sed -e 's/{"timestamp":"[^"T]*T\([0-9:]*\)[^"]*","level":"\([A-Z]*\)","fields":{"message":"\(.*\)},"target":"[^"]*"}/\1 UTC \2 \3/' \
        -e 't words' -e b -e ':words' \
        -e 's/"\{0,1\},"\([a-z_]*\)":"\{0,1\}/, \1: /g' -e 's/\([^\\]\)"$/\1/' -e 's/\\"/"/g'
}

# ---------------------------------------------------------------------------
# Going back
# ---------------------------------------------------------------------------

by_yourself() { warn "A step of going back failed. Please do it yourself: $1"; }

put_back() {
    warn "Going back to how it was."
    if [ "$OS" = darwin ]; then
        launch_out "$DAEMONS/$LABEL.plist"
        launch_out "$DAEMONS/$VM_HOST.plist"
        launch_out "$DAEMONS/$TOOLS_HOST.plist"
        [ "$BY_ITSELF" = 1 ] || launch_out "$DAEMONS/$UPDATE_HOST.plist"
    else
        ctl disable --now "$UNIT" 2>/dev/null
        if [ "$SYSTEM" = 1 ] && [ -f "$PLACE_UNIT" ]; then ctl disable --now "$PLACE" 2>/dev/null; fi
    fi
    stop_processes
    end_account

    if [ "$SWAPPED" = 1 ]; then
        if [ -f "$OLD" ]; then
            at_program mv -f "$OLD" "$PROGRAM" || warn "The old program is still in $OLD. Put it back: sudo mv '$OLD' '$PROGRAM'"
        else
            at_program rm -f "$PROGRAM"
        fi
    fi
    place_back || by_yourself "run this installer again, the tools in $PLACE_TOOLS are not the old ones"
    state_back
    n=0
    service_files | while read -r file; do
        n=$((n + 1))
        if has "$SERVICES" "$n"; then
            is_as_saved "$n" "$file" 2>/dev/null \
                || { at_state cat "$COPY/service.$n" </dev/null | write_file "$file" && is_as_saved "$n" "$file"; } \
                || by_yourself "run this installer again, $file is not the old one"
        else
            remove_file "$file" </dev/null || by_yourself "delete $file"
        fi
    done

    if [ "$OS" = darwin ]; then
        [ "$MADE_PUBLIC" = 0 ] || as_root rm -rf "$PUBLIC"
        [ "$MADE_LOG" = 0 ] || as_root rm -rf "$(dirname "$LOG")"
        if [ "$BY_ITSELF" = 1 ]; then
            : # the job of root still has its own
        elif [ "$HAD_UPDATER" = 1 ]; then
            put_updater
        else
            as_root rm -f "$UPDATER"
        fi
        [ -z "$RUNNING" ] || printf '%s\n' "$RUNNING" | while read -r file; do (launch "$file" </dev/null); done
    else
        ctl daemon-reload
        [ -z "$RUNNING" ] || printf '%s\n' "$RUNNING" | while read -r manager verb; do
            case "$manager$SYSTEM" in ctl1) if [ "$INIT" = openrc ]; then by_hand="rc-service iogridd"; else by_hand="sudo systemctl"; fi ;; *) by_hand="systemctl --user" ;; esac
            "$manager" "$verb" "$UNIT" </dev/null 2>/dev/null || by_yourself "$by_hand $verb $UNIT"
        done
        if [ "$SYSTEM" = 1 ] && [ -f "$PLACE_UNIT" ]; then
            ctl enable --quiet --now "$PLACE" || by_yourself "sudo systemctl enable --now $PLACE"
        fi
    fi
    for pid in $BY_HAND; do
        if [ -n "$(processes)" ]; then break; fi
        if [ -z "$(noted "$pid" foreign)" ]; then
            start_again "$pid"
        else
            warn "Others than root can change $(noted "$pid" foreign), so this does not start a program there as root."
        fi
    done

    if [ "$RAN" = 1 ] && ! runs_again; then
        warn "The old program does not run again. Please start it yourself."
        for pid in $BY_HAND; do warn "It ran in $(noted "$pid" folder) as: $(command_of "$pid")"; done
    fi
}

# start_again <process>: what somebody started by hand, in its folder, with its
# variables and its command line. xargs reads all of it before the program starts:
# in the background it would get no input.
start_again() {
    # shellcheck disable=SC2016 # expanded by the inner shell
    { noted "$1" variables; noted "$1" command; } | LC_ALL=C tr '\n\001' '\000\n' \
        | as_user "$(noted "$1" user)" \
            sh -c 'cd "$1"; xargs -0 sh -c "$2" - /dev/null env -i' - "$(noted "$1" folder)" "$APART"
    sleep 2
}

runs_again() {
    good=0
    i=0
    while [ "$i" -lt 30 ]; do
        i=$((i + 1))
        sleep 1
        if [ -n "$(processes)" ]; then good=$((good + 1)); else good=0; fi
        [ "$good" -lt 3 ] || return 0
    done
    return 1
}

# finish <exit code>
finish() {
    # A second Ctrl-C, or an ssh connection that breaks, must not stop this.
    trap '' HUP INT TERM PIPE
    trap - EXIT
    code=$1
    set +e
    if [ "$CHANGED" = 1 ]; then
        [ "$code" = 130 ] || code=3
        put_back
    elif [ "$DONE" = 0 ]; then
        place_back
        state_back
    fi
    if [ "$DONE$UPDATES_STOPPED" = 01 ]; then
        as_root systemctl start "$UPDATE_JOB.path" "$UPDATE_JOB.timer" \
            || by_yourself "sudo systemctl start $UPDATE_JOB.path $UPDATE_JOB.timer"
    fi
    # As it was found: the number of that account may be given to somebody else.
    [ "$DONE$TOOK" != 01 ] || as_root chown 0:0 "$STATE" || by_yourself "sudo chown 0:0 '$STATE'"
    [ "$DONE" = 1 ] || unmake_account
    [ "$FETCHED" = 0 ] || [ ! -f "$NEW" ] || at_program rm -f "$NEW"
    rm -rf "$WORK"
    if [ "$LOST" = 1 ]; then
        # Where the account of the service writes its folder, root does not, also not by hand. Not
        # with tar: the one of macOS can add files of its own.
        from="sudo " to="sudo "
        if [ "$OS" = darwin ] || is_alone; then to="sudo -u $SERVICE_USER "; fi
        [ "$SYSTEM" = 1 ] || from='' to=''
        copy="for f in $KEPT; do ${from}cat '$COPY/'\$f | ${to}tee '$STATE/'\$f >/dev/null; done"
        warn "Identity and settings could not be put back. They are in $COPY. Copy them: $copy"
        exit "$code"
    fi
    [ -z "$COPY" ] || at_state rm -rf "$COPY" \
        || warn "Please delete $COPY, it holds a copy of the identity: sudo rm -r '$COPY'"
    exit "$code"
}

# ---------------------------------------------------------------------------

# start_updates, macOS: the job of root gets the program that runs now. What it has noted and
# saved is of the versions before.
start_updates() {
    [ "$OS$BY_ITSELF" = darwin0 ] || return 0
    as_root rm -rf "$UPDATE_NOTES"
    if [ "$KNOWS_UPDATES" = 1 ]; then
        put_updater
        launch "$DAEMONS/$UPDATE_HOST.plist"
    else
        as_root rm -f "$UPDATER"
    fi
}

# Linux: the same, when the new program has proved itself. Nothing in here may end the installation,
# so a step that fails is a warning.
keep_current() {
    if [ "$OS$BY_ITSELF" != linux0 ]; then return 0; fi
    # Half of it would be a job that does not work.
    trap '' HUP INT TERM
    if [ "$KNOWS_UPDATES" = 1 ]; then
        put_updates || warn "New versions of the program will not come by themselves. Run this command again, or do it from time to time."
    elif [ "$HAD_UPDATER" = 1 ]; then
        as_root systemctl disable --quiet --now "$UPDATE_JOB.timer" "$UPDATE_JOB.path" || true
        as_root rm -rf "$UPDATE_UNIT.timer" "$UPDATE_UNIT.path" "$UPDATE_UNIT.service" "$UPDATE_NOTES" "$UPDATER" \
            || warn "What got new versions of the program is still there. To remove it: sudo rm $UPDATE_UNIT.*"
        as_root systemctl daemon-reload || true
    fi
    if [ -n "$UNSAFE" ]; then
        repair="Leave IOGRID_BIN_DIR out"
        [ "$(dirname "$PROGRAM")" != /usr/local/bin ] || repair="Repair it: sudo chown root '$UNSAFE'; sudo chmod go-w '$UNSAFE'"
        warn "New versions of the program do not come by themselves, because others than root can change $UNSAFE. $repair. Then run this command again."
    fi
    on_signals
}

put_updates() {
    as_root rm -rf "$UPDATE_NOTES" \
        && put_updater \
        && update_unit | write_file "$UPDATE_UNIT.service" \
        && update_path | write_file "$UPDATE_UNIT.path" \
        && update_timer | write_file "$UPDATE_UNIT.timer" \
        && as_root systemctl daemon-reload \
        && as_root systemctl enable --quiet "$UPDATE_JOB.path" "$UPDATE_JOB.timer" \
        && as_root systemctl restart "$UPDATE_JOB.path" "$UPDATE_JOB.timer"
}

# show_icon <its file for launchd>: the icon at the top of the screen, in the session of the person
# now, or when he signs in. The package puts it there with this too (macos/scripts/postinstall). It
# is noted that it was there: whoever throws it away does not get it back with an update.
show_icon() {
    domain=gui/$(id -u "$PERSON")
    as_person mkdir -p "$PERSON_HOME/Library/LaunchAgents" "$PERSON_HOME/Library/Logs/iogrid" || return 1
    sed "s|__USER_HOME__|$PERSON_HOME|g" "$1" | as_person tee "$PERSON_HOME/$ICON" >/dev/null || return 1
    touch "$PUBLIC/icon" || return 1
    as_person launchctl bootout "$domain/io.iogrid.statusbar" 2>/dev/null || true
    sleep 1
    as_person launchctl bootstrap "$domain" "$PERSON_HOME/$ICON" 2>/dev/null \
        || say "The ioGrid icon at the top of the screen appears at the next login."
}

# icon_file: its file for launchd, the same as in the package (macos/launchagents). A new version that
# comes by itself takes this one: it came with the program, which our signature is on, and the files of
# the package have none of their own.
icon_file() {
    cat <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!--
  The menu bar app, in the desktop session of the person. install.sh (show_icon) fills
  in __USER_HOME__ and puts this in ~/Library/LaunchAgents: for the package, and for an
  update of a Mac that has never had it.
-->
<plist version="1.0">
<dict>
  <key>Label</key><string>io.iogrid.statusbar</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Applications/iogridd.app/Contents/MacOS/iogridd-statusbar</string>
  </array>
  <key>RunAtLoad</key><true/>
  <!-- Again after a crash, but not after "Quit iogrid". -->
  <key>KeepAlive</key>
  <dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>WorkingDirectory</key><string>__USER_HOME__</string>
  <key>StandardOutPath</key><string>__USER_HOME__/Library/Logs/iogrid/iogridd-statusbar.log</string>
  <key>StandardErrorPath</key><string>__USER_HOME__/Library/Logs/iogrid/iogridd-statusbar.log</string>
</dict>
</plist>
EOF
}

# put_app <folder of the new version>: the app of that icon. iogridd works without it. An
# administrator can put anything into /Applications without a password, so root gets it ready where
# it lies: in the folder that nobody else can open. A Mac that has never had the icon gets it now:
# there its owner finds what this Mac can do, without the Terminal.
put_app() {
    app=/Applications/iogridd.app new=$1/Applications/iogridd.app file=$1/icon.plist
    [ -d "$new" ] || return 0
    first=0
    if [ ! -d "$app" ]; then
        first=1
        # Versions before this one have not noted it. Their file for launchd says it too.
        if as_person test -e "$PERSON_HOME/$ICON"; then touch "$PUBLIC/icon"; fi
        if [ -e "$PUBLIC/icon" ] || [ "$PERSON" = root ]; then return 0; fi
        # Whatever came in the package under this name: nothing is written through it.
        rm -f "$file" && icon_file >"$file" || return 1
    fi
    # The signature says nothing of who may write to a file.
    if ! { chown -R root:wheel "$new" && chmod -R ug-s,go-w "$new" && rm -rf "$app" && mv "$new" "$app" && [ ! -e "$app/iogridd.app" ]; }; then
        return 1
    fi
    if [ "$first" = 0 ]; then
        touch "$PUBLIC/icon"
        launchctl kickstart -k "gui/$(stat -f %u /dev/console)/io.iogrid.statusbar" 2>/dev/null || true
    elif ! show_icon "$file"; then
        rm -rf "$app"
        return 1
    fi
}

# update <folder>: the job of root that gets new versions has fetched this one, checked it and put
# it there (update_host.rs in daemon/crates/platform-mac and platform-linux), and nobody sits in
# front of it. The program carries this script with it. That call, its variables, the place of the
# program in the folder and the exit code stay as they are: the version before this one makes the call.
begin_update() {
    [ "$(id -u)" = 0 ] || die 1 "This is for root."
    [ -d "$1" ] || die 1 "There is no folder '$1'."
    BY_ITSELF=1
    PROGRAM_FILE=$1/iogridd
    # The job says where the program and its state folder are, and whose service it is.
    [ "$(uname -s)" = Darwin ] || return 0
    PROGRAM_FILE=$1/usr/local/iogrid/package/iogridd
    # launchd gives it none.
    HOME=/private/var/root
    # Whoever has installed it: some of what older versions left is in his folder.
    SUDO_USER=$(id -nu "$(cat "$PUBLIC/installed-by")" 2>/dev/null) || SUDO_USER=root
}

# macOS: one program on the PATH; older installers put copies there. The program
# runs already, so nothing here may fail or ask for a password. With Homebrew these folders
# belong to a person, and his programs could lead root somewhere else: there he does it himself.
link_program() {
    may=as_person
    find_foreign /usr/local/bin as_person
    if [ -z "$foreign" ]; then may=${SUDO:+sudo -n}; fi
    if ! { $may mkdir -p /usr/local/bin && $may ln -sfn "$PROGRAM" /usr/local/bin/iogridd; } 2>/dev/null; then
        warn "The program is not on your PATH, because /usr/local/bin cannot be written. Its full path is $PROGRAM"
    fi
    copy=/opt/homebrew/bin/iogridd
    if [ -f "$copy" ] && ! as_person rm -f "$copy" 2>/dev/null; then
        warn "Please delete $copy, it is an older program."
    fi
}

main() {
    if [ "${1:-}" = user-unit ]; then
        # The Linux packages carry the same unit, for whoever enables it.
        PROGRAM=/usr/local/bin/iogridd
        STATE=%h/.iogrid
        user_unit
        exit 0
    fi
    if [ "${1:-}" = system-unit ]; then
        # The packages carry this one too, and it is off: 'iogrid-vpn earn' switches it on
        # (docs/adr/0036). The socket is how the application of the VPN asks it.
        PROGRAM=/usr/local/bin/iogridd
        STATE=/var/lib/iogrid
        VPN=0
        systemd_unit "StateDirectory=iogrid
StateDirectoryMode=0700
RuntimeDirectory=iogrid"
        exit 0
    fi
    if [ "${1:-}" = place-unit ]; then
        STATE=/var/lib/iogrid
        place_unit
        exit 0
    fi
    case "${1:-}" in
        update-service | update-path | update-timer)
            PROGRAM=/usr/local/bin/iogridd
            UPDATER=/usr/local/bin/$UPDATE_JOB
            STATE=/var/lib/iogrid
            SYSTEM=1
            case "$1" in
                *service) update_unit ;;
                *path) update_path ;;
                *timer) update_timer ;;
            esac
            exit 0 ;;
    esac
    if [ "${1:-}" = place-tools ]; then
        place_tools
        exit 0
    fi
    if [ "${1:-}" = place-files ]; then
        umask 022
        place_files "${2:-}" "${3:-}"
        exit 0
    fi
    if [ "${1:-}" = vm-tools ]; then
        cd /
        umask 022
        vm_tools "${2:-}"
        exit 0
    fi
    if [ "${1:-}" = customers ]; then
        # For the package: it asks the person in a window, before it runs all of this.
        cd /
        look_around
        ADOPT=
        NEW=$PROGRAM_FILE
        if [ -n "$(processes)" ] && is_busy && [ -n "$here" ]; then
            its_words
            printf '%s\n\n' "$runs" "If you wait, it goes on by itself when nothing of it runs any more. $new After an hour it gives up and changes nothing here."
            printf '%s\n' "Not to wait $cuts"
        fi
        exit 0
    fi
    if [ "${1:-}" = icon ]; then
        umask 022
        look_around
        show_icon "${2:-}"
        exit
    fi
    [ "${1:-}" != update ] || begin_update "${2:-}"

    # An empty variable means "not given"; the program would refuse it.
    unset IOGRID_PAIR_CODE
    [ -n "${IOGRID_IOS_RUNNER:-}" ] || unset IOGRID_IOS_RUNNER
    [ -n "${IOGRID_KEEP_AWAKE:-}" ] || unset IOGRID_KEEP_AWAKE
    [ -n "${IOGRID_PROGRAMS:-}" ] || unset IOGRID_PROGRAMS

    cd /
    umask 022
    # Debian has ip, iptables and nologin there, and not on the PATH of a person.
    PATH=$PATH:/usr/sbin:/sbin
    check_options
    look_around

    FETCHED=0    # $NEW may be there
    SAVED=0      # the state folder may be changed
    CHANGED=0    # the old program may be stopped
    SWAPPED=0    # $PROGRAM may be the new one
    MADE_USER=0  # the account of the service is new
    LOST=0       # the state folder could not be put back
    DONE=0
    RAN=0        # a program ran before
    KNOWS_TOOLS=0 # the new program has the service that gets the tools
    KNOWS_UPDATES=0 # and the one that gets new versions
    UNSAFE=         # Linux: why root must not get them, a folder that others can change
    KNOWS_PHONES=0 # it runs Android phones on a Mac that is too small for all else
    HAD_UPDATER=0 # the old one has it
    UPDATES_STOPPED=0 # Linux: what starts it does not run
    NEW_PLACE=0   # 1: there may be new tools for programs of customers. 2: they may be in use
    MADE_PUBLIC=0 # the folder for everybody is new
    MADE_LOG=0    # the folder with the log is new
    LOGS=         # where the services that were here wrote their log
    COPY=         # the folder with what this puts back when it goes back
    KEPT=         # the files of the state folder that are in it
    HAD_STATE=0   # there was something in the state folder
    TOOK=0        # it was root's, and had what somebody kept
    WORK=$(mktemp -d)
    trap 'finish $?' EXIT
    on_signals
    trap : PIPE

    check_machine
    fetch
    wait_for_customers
    make_account
    take_kept
    take_identity
    check_code
    configure
    get_vm_tools
    get_place
    # The password may be asked again now, but not while nothing runs.
    [ -z "$SUDO" ] || sudo true
    # The tools may have taken a while.
    [ "${IOGRID_WAIT:-}" = 0 ] || wait_for_customers

    note_old
    # The job of root ends all that it has started, so it could not start this one again.
    [ "$OS$BY_ITSELF" != linux1 ] || [ -z "$BY_HAND" ] \
        || die 1 "Somebody has started another iogridd by hand (process$BY_HAND). Nothing was changed."
    stop_updates
    CHANGED=1
    stop_old
    at_program rm -f "$OLD"
    [ ! -f "$PROGRAM" ] || at_program cp -p "$PROGRAM" "$OLD"
    SWAPPED=1
    at_program mv -f "$NEW" "$PROGRAM"
    swap_place
    start_new
    wait_until_up || die 3 "The new program does not come up."
    place_is_up || die 3 "So the installation goes back."
    start_updates
    DONE=1
    CHANGED=0
    keep_current
    clear_place
    if [ "$OS" = darwin ]; then
        (clear_old) || warn "Not all that the older version left in ${ADOPT:-$PERSON_HOME/.iogrid} could be deleted. The new one does not use it."
        [ -n "${IOGRID_BIN_DIR:-}" ] || link_program
        look_at_homes
        name_old_logs
        [ "$BY_ITSELF" = 0 ] || (put_app "$2") || warn "The icon at the top of the screen is not the new one."
    fi
    [ -z "$CODE" ] || pair
    # Whoever gave a code counts on what it brings, such as a limit, so this is no success.
    [ -z "$REFUSED" ] || die 4 "The program is up to date and runs as the machine that it was, but the code was not used, so nothing of it counts. $REFUSED"

    the_end
}

# What a person reads at the end: that it worked, and at most two things that need him. All
# the rest is what 'iogridd status' says.
the_end() {
    if [ "$PAIRED" = 0 ]; then
        say "The program is installed and runs. Last step: sign in at $ONBOARD_URL and run the command it shows."
        return 0
    fi
    machine=machine
    [ "$OS" = linux ] || machine=Mac
    say "Done. This $machine is connected to ioGrid."
    LEFT=2
    if waits_for_kernel; then
        tell "Restart this machine once. It came with an older kernel than the VPN needs; the new one is there and starts with it. ioGrid then goes on by itself."
    fi
    tell "$(printf '%s\n' "$STATUS" | sed -n -e '/^\(You have\|iogrid has\) paused/p' -e '/^VPN exit: closed/p' | sed -n 1p)"
    # Otherwise the line above says that it is closed.
    if [ "$VPN" = 1 ] && [ "${STATUS#*VPN exit: closed}" = "$STATUS" ]; then
        tell "VPN exit: the internet must reach UDP port 51820 of this machine. Open it in the firewall of the machine and of the hoster, and forward it if there is a router."
    fi
    if [ "$PROGRAMS" = 1 ]; then
        # The service of root knows the graphics cards. What is missing for one is a sentence of its own.
        card=$(iogridd_with "$PROGRAM" status 2>/dev/null | sed -n '/^graphics card: /p' | sed -n 1p) || true
        tell "Programs of customers can run here, each one locked in. How it is: sudo iogridd status. To end it: IOGRID_PROGRAMS=0 in front of 'sh'."
        tell "$card"
    elif [ "$WANT_PROGRAMS" = 1 ]; then
        tell "It now fetches ioGrid's AI models by itself (about $(ai_gb) GB) and measures how fast it is with them, for up to an hour. How it is: iogridd status. To end it: IOGRID_PROGRAMS=0 in front of 'sh'."
    fi
    if [ -n "$ANDROID" ] || { [ "$OS" = darwin ] && [ "${IOGRID_IOS_RUNNER:-}" = tart ] && [ "$IOS_HINT" != phones ]; }; then
        none=$(printf '%s\n' "$STATUS" | sed -n -e '/^[a-zA-Z]* builds: none/p' -e '/^Android phones: none/p')
        what="builds and phones"
        if only_phones; then what="Android phones"; fi
        read_config "$STATE"
        awake="Plugged in it stays awake; to let it sleep: iogridd services"
        if may_sleep; then awake="When it sleeps it hears of no order."; fi
        tell "${none:-It now gets ready for $what by itself, for an hour or more. Leave it switched on and awake. $awake}"
    fi
    tell "$(ios_hint)"
    if [ "$OS" = darwin ] && fdesetup status 2>/dev/null | grep -q "FileVault is On"; then
        tell "No restart is needed. If this Mac is ever restarted, log in once and ioGrid starts again."
    fi
}

# tell <line>: says it if there is one and nobody has got two already.
tell() {
    if [ -z "$1" ] || [ "$LEFT" = 0 ]; then return 0; fi
    LEFT=$((LEFT - 1))
    say "$1"
}

# The shell reads the whole script before main starts, and no command in it can
# eat the rest of the pipe.
main "$@" </dev/null
