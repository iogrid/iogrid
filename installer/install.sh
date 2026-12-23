#!/bin/sh
# Installs or updates the iogrid provider program (iogridd) on macOS and Linux.
#
#   first time   the command with your code, from https://iogrid.org/onboard:
#                  curl -fsSL https://iogrid.org/install/mac   | IOGRID_PAIR_CODE=<code> sh
#                  curl -fsSL https://iogrid.org/install/linux | sudo IOGRID_PAIR_CODE=<code> sh
#   update       the same command without the code
#
# It downloads the program, checks it, pairs this machine and starts the
# service. An existing state folder is used as it is. If the new program does
# not come up, the old one is put back.
#
# Options, given like IOGRID_PAIR_CODE. The program keeps the ones marked with *
# in its settings, so an update does not need them again.
#   IOGRID_VERSION=0.1.4        this version instead of the newest one
#   IOGRID_KEEP_AWAKE=1       * Mac: do not sleep while on mains power
#   IOGRID_IOS_RUNNER=auto    * Mac: build iOS apps for others with Tart if it
#                               is installed (auto), only with Tart, which gets
#                               installed with Homebrew (tart), or straight on
#                               this Mac, without isolation (native)
#   IOGRID_VPN=1              * Linux: be a VPN exit. Installs a system service;
#                               the machine needs a public address
#   IOGRID_WAN_IFACE, IOGRID_PUBLIC_IP
#                             * VPN exit: network interface and public address,
#                               if the installer finds the wrong ones
#   IOGRID_REGION             * VPN exit: region, normally us-east-1
#   IOGRID_STATE_DIR            state folder, normally ~/.iogrid
#   IOGRID_BIN_DIR              folder of the program
#   IOGRID_RELEASE_URL          other download server
#   IOGRID_COORDINATOR_URL      other iogrid server to pair with
#   IOGRID_PROGRAM_FILE         install this file instead of downloading one
#                               (the macOS package uses it)
#
# Exit codes: 0 done, 1 cannot install here, 2 download or checksum failed,
# 4 the code was refused (nothing was changed in these three cases), 3 the new
# program did not come up (the old one is back).
#
# POSIX sh. installer/README.md says how it is tested.

set -eu

RELEASE_URL="${IOGRID_RELEASE_URL:-https://releases.iogrid.org}"
COORDINATOR_URL="${IOGRID_COORDINATOR_URL:-}"
VERSION="${IOGRID_VERSION:-latest}"
PROGRAM_FILE="${IOGRID_PROGRAM_FILE:-}"
CODE="${IOGRID_PAIR_CODE:-}"
WANT_VPN="${IOGRID_VPN:-}"
ONBOARD_URL=https://iogrid.org/onboard

UNIT=iogridd.service
SYSTEM_UNIT=/etc/systemd/system/$UNIT
SERVICE_USER=iogrid
LABEL=org.iogrid.daemon
# launchd gives a service a short PATH; Homebrew holds Tart.
MAC_PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

say() { printf '[iogrid] %s\n' "$*"; }
warn() { printf '[iogrid] %s\n' "$*" >&2; }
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
        Darwin) OS=darwin ;;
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
        [ -d /run/systemd/system ] \
            || die 1 "This system does not run systemd. Take the program from https://iogrid.org/install, pair it with 'iogridd pair <code>' and let your own service manager start 'iogridd run'."
        PROGRAM=${IOGRID_BIN_DIR:-/usr/local/bin}/iogridd
        if [ "$WANT_VPN" = 1 ] || [ "$PERSON" = root ] || [ -d /var/lib/iogrid ] \
            || [ -d /var/lib/iogridd ] || { [ -f "$SYSTEM_UNIT" ] && ! is_dead_unit; }; then
            SYSTEM=1
            OWNER=root
            [ "$(id -u)" = 0 ] || die 1 "This machine has or gets a system service: run this with sudo."
        fi
    else
        [ "$PERSON" != root ] || die 1 "Run this as yourself, not as root: the program runs in your account."
        PROGRAM=${IOGRID_BIN_DIR:-/usr/local/iogrid}/iogridd
    fi
    NEW=$PROGRAM.new
    OLD=$PROGRAM.old

    if [ "$SYSTEM" = 1 ]; then
        STATE=/var/lib/iogrid
        if [ ! -d "$STATE" ] && [ -d /var/lib/iogridd ]; then
            STATE=/var/lib/iogridd
        fi
        if [ -f "$SYSTEM_UNIT" ]; then
            named=$(sed -n 's/^Environment="IOGRID_STATE_DIR=\(.*\)"$/\1/p' "$SYSTEM_UNIT")
            STATE=${named:-$STATE}
        fi
    else
        STATE=$PERSON_HOME/.iogrid
    fi
    STATE=${IOGRID_STATE_DIR:-$STATE}
    LOG=$PERSON_HOME/Library/Logs/iogrid/iogridd.log
    DOMAIN=gui/$(id -u "$PERSON")

    # Writing the program needs root, unless its folder is the person's own.
    SUDO=sudo
    if [ "$(id -u)" = 0 ] || is_writable "$(dirname "$PROGRAM")"; then
        SUDO=
    fi
}

home_of() {
    if [ "$1" = "$ME" ]; then
        printf '%s\n' "$HOME"
    elif [ "$OS" = darwin ]; then
        dscl . -read "/Users/$1" NFSHomeDirectory | sed 's/^NFSHomeDirectory: //'
    else
        getent passwd "$1" | cut -d: -f6
    fi
}

# Can the folder, or the next one above it that exists, be written?
is_writable() {
    folder=$1
    while [ ! -d "$folder" ]; do folder=$(dirname "$folder"); done
    [ -w "$folder" ]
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
    else
        sudo -u "$user" -H -- "$@"
    fi
}

as_owner() { as_user "$OWNER" "$@"; }

has_identity() { as_owner test -s "$1/key.pem" && as_owner test -s "$1/cert.pem"; }

# iogridd_with <program file> <arguments>: with the state folder of the service.
iogridd_with() {
    file=$1
    shift
    as_owner env "IOGRID_STATE_DIR=$STATE" "$file" "$@"
}

# systemctl for the service of this installation.
ctl() {
    if [ "$SYSTEM" = 1 ]; then
        systemctl "$@"
    else
        user_ctl "$@"
    fi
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
    case "${IOGRID_IOS_RUNNER:-auto}" in
        auto | native | tart) ;;
        *) die 1 "IOGRID_IOS_RUNNER is auto, native or tart, not '$IOGRID_IOS_RUNNER'." ;;
    esac
    case "${IOGRID_KEEP_AWAKE:-0}" in
        0 | 1) ;;
        *) die 1 "IOGRID_KEEP_AWAKE is 0 or 1, not '$IOGRID_KEEP_AWAKE'." ;;
    esac
    case "${WANT_VPN:-0}" in
        0 | 1) ;;
        *) die 1 "IOGRID_VPN is 0 or 1, not '$WANT_VPN'." ;;
    esac
    for path in "${IOGRID_STATE_DIR:-/}" "${IOGRID_BIN_DIR:-/}" "${PROGRAM_FILE:-/}"; do
        case "$path" in
            /*) ;;
            *) die 1 "'$path' must be a full path." ;;
        esac
    done
}

check_machine() {
    PAIRED=0
    ADOPT=
    if has_identity "$STATE"; then
        PAIRED=1
    elif [ "$SYSTEM" = 1 ] && has_identity "$PERSON_HOME/.iogrid"; then
        # A provider that becomes a system service stays the same provider.
        ADOPT=$PERSON_HOME/.iogrid
        PAIRED=1
    fi
    if [ "$PAIRED" = 0 ] && [ -z "$CODE" ] && [ -z "$PROGRAM_FILE" ]; then
        warn "This machine is not paired yet, and the command has no code. Nothing was installed."
        die 1 "Sign in at $ONBOARD_URL and run the command it shows."
    fi

    command -v curl >/dev/null || die 1 "curl is missing. Install it and run this again."
    # Before the password: Homebrew makes sudo forget it.
    SOFTNET=
    if wants_vms; then
        has_vm_tools || get_vm_tools
        if has_vm_tools; then SOFTNET=$(softnet_without_rights); fi
    fi
    if [ -n "$SUDO" ]; then
        command -v sudo >/dev/null || die 1 "Writing $PROGRAM needs root. Run this as root."
        say "Your password may be needed to write $PROGRAM"
        sudo -v || die 1 "Nothing was installed. Over ssh, sudo needs a terminal: ssh -t"
    elif [ -n "$SOFTNET" ] && [ "$(id -u)" != 0 ]; then
        say "Your password may be needed to protect your home network from iOS builds"
        sudo -v || SOFTNET=
    fi

    VPN=0
    if [ "$OS" = darwin ]; then
        [ "$WANT_VPN" != 1 ] || die 1 "A VPN exit needs Linux."
        return 0
    fi
    [ "$SYSTEM" = 1 ] || return 0
    case "$STATE/" in
        /home/* | /root/* | /run/*) die 1 "A system service cannot use the state folder $STATE. Leave IOGRID_STATE_DIR out." ;;
    esac
    if [ -f "$SYSTEM_UNIT" ] && ! is_dead_unit && ! grep -q IOGRID_STATE_DIR "$SYSTEM_UNIT" \
        && [ -z "$WANT_VPN" ]; then
        die 1 "$SYSTEM_UNIT was not written by this installer, and its options would be lost. Say what the machine is: IOGRID_VPN=1 for a VPN exit, IOGRID_VPN=0 for an ordinary provider. Its state folder goes into IOGRID_STATE_DIR."
    fi
    if [ "$WANT_VPN" = 1 ] || { [ -z "$WANT_VPN" ] && grep -qs CAP_NET_ADMIN "$SYSTEM_UNIT"; }; then
        VPN=1
        for tool in ip iptables; do
            command -v "$tool" >/dev/null \
                || die 1 "A VPN exit needs the command '$tool' (package iproute2 or iptables). Install it and run this again."
        done
        [ -e /dev/net/tun ] || modprobe tun 2>/dev/null || true
        [ -e /dev/net/tun ] || die 1 "A VPN exit needs /dev/net/tun, and this machine does not have it."
    fi
}

# ---------------------------------------------------------------------------
# Virtual machines for iOS builds
# ---------------------------------------------------------------------------

# Builds of others run in a virtual machine (Tart) that reaches the internet, but
# neither this Mac nor the home network (Softnet). Softnet needs administrator
# rights for that. If something is missing, only the iOS builds stay off, and
# 'iogridd status' says why. So nothing here ends the installation.

wants_vms() {
    [ "$OS-$ARCH" = darwin-arm64 ] || return 1
    runner=${IOGRID_IOS_RUNNER:-}
    if [ -z "$runner" ] && as_owner test -f "$STATE/config.toml"; then
        runner=$(as_owner sed -n 's/^ios_runner = "\(.*\)"$/\1/p' "$STATE/config.toml")
    fi
    case "$runner" in
        native) return 1 ;;
        tart) return 0 ;;
        *) [ -n "$(mac_program tart)" ] ;;
    esac
}

# mac_program <name>: where the service will find it.
mac_program() { (PATH=$MAC_PATH && command -v "$1") || true; }

has_vm_tools() {
    tart=$(mac_program tart)
    softnet=$(mac_program softnet)
    [ -n "$tart" ] && [ -n "$softnet" ] \
        && as_owner "$tart" run --help 2>&1 | grep -q -e --net-softnet-block \
        && as_owner "$softnet" --help 2>&1 | grep -q @host
}

get_vm_tools() {
    brew=$(mac_program brew)
    if [ -z "$brew" ]; then
        warn "iOS builds need Tart, and Homebrew installs it. Get Homebrew from https://brew.sh and run this again."
        return 0
    fi
    say "Installing Tart and Softnet for iOS builds with Homebrew"
    as_owner env "PATH=$MAC_PATH" NONINTERACTIVE=1 "$brew" install openai/tools/softnet openai/tools/tart \
        || warn "Homebrew could not install them (new versions of Softnet need macOS 26). iOS builds stay off."
}

# The file of Softnet, if it has no administrator rights yet. An update by
# Homebrew takes them away again.
softnet_without_rights() {
    file=$(readlink -f "$(mac_program softnet)")
    if [ ! -u "$file" ] || [ "$(stat -f %u "$file")" != 0 ]; then echo "$file"; fi
}

give_softnet_rights() {
    [ -n "$SOFTNET" ] || return 0
    say "Softnet gets administrator rights: it keeps iOS builds away from this Mac and your home network"
    root=sudo
    if [ "$(id -u)" = 0 ]; then root=; fi
    if ! { $root chown root "$SOFTNET" && $root chmod u+s "$SOFTNET"; }; then
        warn "That failed. iOS builds stay off."
    fi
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
    download "$1.sha256" "$WORK/sum" || return 1
    want=$(head -n 1 "$WORK/sum" | cut -c1-64 | tr 'A-F' 'a-f')
    got=$(sha256 "$WORK/iogridd")
    problem="The checksum is wrong: the file has $got, expected was $want."
    [ ${#got} = 64 ] && [ "$want" = "$got" ]
}

sha256() {
    if command -v sha256sum >/dev/null; then
        sha256sum "$1" | cut -c1-64
    else
        shasum -a 256 "$1" | cut -c1-64
    fi
}

fetch() {
    if [ -n "$PROGRAM_FILE" ]; then
        cp "$PROGRAM_FILE" "$WORK/iogridd"
    else
        folder=latest
        [ "$VERSION" = latest ] || folder=v${VERSION#v}
        url=$RELEASE_URL/$folder/iogridd-$OS-$ARCH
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

    [ -d "$(dirname "$PROGRAM")" ] || as_root mkdir -p "$(dirname "$PROGRAM")"
    as_root install -m 755 "$WORK/iogridd" "$NEW"
    version=$(as_owner "$NEW" version 2>&1) \
        || die 2 "The program does not run on this system. Nothing was changed. It says: $version"
    say "Got $version"
}

# ---------------------------------------------------------------------------
# Identity and settings
# ---------------------------------------------------------------------------

pair() {
    if [ -n "$ADOPT" ]; then
        say "Using the identity in $ADOPT"
        mkdir -p "$STATE"
        chmod 700 "$STATE"
        cp -R "$ADOPT/." "$STATE/"
    fi
    if [ -n "$CODE" ]; then
        set -- pair "$CODE"
        if [ -n "$COORDINATOR_URL" ]; then
            set -- "$@" --coordinator-url "$COORDINATOR_URL"
        fi
        if iogridd_with "$NEW" "$@"; then
            PAIRED=1
        elif [ "$PAIRED" = 1 ]; then
            warn "The code was refused, but this machine is paired already: going on with the update."
        else
            die 4 "Pairing failed. Nothing was changed. A code works once and only for some minutes: get a new command at $ONBOARD_URL"
        fi
    fi
}

# Hand the options of this command to the program, which keeps them.
configure() {
    vpn_url=
    if [ "$VPN" = 1 ] && [ "$WANT_VPN" = 1 ]; then
        vpn_url=${COORDINATOR_URL:-https://api.iogrid.org}
        route=$(ip -4 route get 1.1.1.1 2>/dev/null | head -n 1)
        if [ -z "${IOGRID_WAN_IFACE:-}" ]; then
            IOGRID_WAN_IFACE=$(printf '%s\n' "$route" | sed -n 's/.* dev \([^ ]*\).*/\1/p')
            [ -n "$IOGRID_WAN_IFACE" ] || die 1 "The network interface to the internet was not found. Give it with IOGRID_WAN_IFACE."
        fi
        if [ -z "${IOGRID_PUBLIC_IP:-}" ]; then
            IOGRID_PUBLIC_IP=$(printf '%s\n' "$route" | sed -n 's/.* src \([^ ]*\).*/\1/p')
            case "$IOGRID_PUBLIC_IP" in
                10.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].* | 169.254.* | \
                    100.6[4-9].* | 100.[7-9][0-9].* | 100.1[01][0-9].* | 100.12[0-7].*)
                    say "The machine is behind a router. Its public address will be asked from a STUN server."
                    IOGRID_PUBLIC_IP= ;;
            esac
        fi
    fi

    set --
    [ -z "$vpn_url" ] || set -- "$@" "IOGRID_VPN_SVC_URL=$vpn_url"
    [ "$WANT_VPN" != 0 ] || set -- "$@" IOGRID_VPN_SVC_URL=
    [ -z "${IOGRID_WAN_IFACE:-}" ] || set -- "$@" "IOGRID_WAN_IFACE=$IOGRID_WAN_IFACE"
    [ -z "${IOGRID_PUBLIC_IP:-}" ] || set -- "$@" "IOGRID_PUBLIC_IP=$IOGRID_PUBLIC_IP"
    [ -z "${IOGRID_REGION:-}" ] || set -- "$@" "IOGRID_REGION=$IOGRID_REGION"
    [ -z "${IOGRID_KEEP_AWAKE:-}" ] || set -- "$@" "IOGRID_KEEP_AWAKE=$IOGRID_KEEP_AWAKE"
    [ -z "${IOGRID_IOS_RUNNER:-}" ] || set -- "$@" "IOGRID_IOS_RUNNER=$IOGRID_IOS_RUNNER"
    [ $# -gt 0 ] || return 0
    if as_owner test -f "$STATE/config.toml"; then
        as_owner cat "$STATE/config.toml" >"$WORK/config.toml"
    fi
    as_owner env "IOGRID_STATE_DIR=$STATE" "$@" "$NEW" configure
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

system_unit() {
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
    cat <<EOF

[Install]
WantedBy=multi-user.target
EOF
}

# When it is stopped, the program first deletes the virtual machines of its
# running builds; launchd would kill it after 20 seconds.
launch_agent() {
    cat <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>$PROGRAM</string>
    <string>run</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>IOGRID_STATE_DIR</key><string>$STATE</string>
    <key>PATH</key><string>$MAC_PATH</string>
  </dict>
  <key>WorkingDirectory</key><string>$PERSON_HOME</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ExitTimeOut</key><integer>45</integer>
  <key>ProcessType</key><string>Background</string>
  <key>StandardOutPath</key><string>$LOG</string>
  <key>StandardErrorPath</key><string>$LOG</string>
</dict>
</plist>
EOF
}

# The service files that may be here: first the one of this installer, then the
# ones of older installers.
service_files() {
    if [ "$OS" = darwin ]; then
        echo "$PERSON_HOME/Library/LaunchAgents/$LABEL.plist"
        echo "$PERSON_HOME/Library/LaunchAgents/io.iogrid.daemon.plist"
        echo "$PERSON_HOME/Library/LaunchAgents/org.iogrid.plist"
        echo "/Library/LaunchAgents/$LABEL.plist"
    elif [ "$SYSTEM" = 1 ]; then
        echo "$SYSTEM_UNIT"
    else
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
        "$PERSON_HOME"/*) as_owner "$@" ;;
        *) as_root "$@" ;;
    esac
}
write_file() { as_owner_of "$1" tee "$1" >/dev/null; }
remove_file() { [ ! -f "$1" ] || as_owner_of "$1" rm -f "$1"; }

# ---------------------------------------------------------------------------
# Stop, start, wait
# ---------------------------------------------------------------------------

# Every iogridd of this person, and of the system service if there is one.
processes() {
    ids=$(id -u "$PERSON")
    if [ "$SYSTEM" = 1 ]; then
        ids="$ids,0"
        if id "$SERVICE_USER" >/dev/null 2>&1; then ids="$ids,$(id -u "$SERVICE_USER")"; fi
    fi
    pgrep -x -U "$ids" iogridd || true
}

# launch_out <label>: stop it and wait until its process is gone.
launch_out() {
    launchctl print "$DOMAIN/$1" >"$WORK/job" 2>/dev/null || return 0
    pid=$(sed -n 's/^[[:space:]]*pid = \([0-9]*\)$/\1/p' "$WORK/job" | head -n 1)
    as_user "$PERSON" launchctl bootout "$DOMAIN/$1" 2>/dev/null || true
    i=0
    while [ -n "$pid" ] && ps -p "$pid" >/dev/null 2>&1 && [ "$i" -lt 50 ]; do
        i=$((i + 1))
        sleep 1
    done
}

# Stop what runs now, and note how to start it again.
stop_old() {
    : >"$WORK/running"
    n=0
    service_files | while read -r file; do
        n=$((n + 1))
        [ ! -f "$file" ] || cp "$file" "$WORK/service.$n"
    done

    if [ "$OS" = darwin ]; then
        service_files | while read -r file; do
            label=$(label_of "$file")
            if [ -f "$file" ] && launchctl print "$DOMAIN/$label" >/dev/null 2>&1; then
                echo "$file" >>"$WORK/running"
            fi
            launch_out "$label"
        done
    else
        if ctl is-active --quiet "$UNIT"; then
            echo service >>"$WORK/running"
        fi
        ctl stop "$UNIT" 2>/dev/null || true
        if [ "$SYSTEM" = 1 ]; then
            if [ "$PERSON" != root ] && user_ctl is-active --quiet "$UNIT" 2>/dev/null; then
                echo user-service >>"$WORK/running"
                user_ctl disable --now "$UNIT" 2>/dev/null || true
            fi
        elif is_dead_unit; then
            as_root systemctl disable --now "$UNIT" 2>/dev/null || true
            as_root rm -f "$SYSTEM_UNIT"
        fi
    fi

    n=0
    for pid in $(processes); do
        n=$((n + 1))
        line=$(ps -ww -o args= -p "$pid") || continue
        ps -o user= -p "$pid" | tr -d ' ' >"$WORK/hand.$n.user"
        if [ -d "/proc/$pid" ]; then
            as_root cat "/proc/$pid/environ" "/proc/$pid/cmdline" >"$WORK/hand.$n.start" || true
            as_root readlink "/proc/$pid/cwd" >"$WORK/hand.$n.folder" || true
        else
            printf '%s\n' "$line" >"$WORK/hand.$n.start"
        fi
        warn "Stopping a program that somebody started by hand: $line"
        warn "Its options do not carry over. This installer takes the ones named at its top."
        as_root kill "$pid" 2>/dev/null || true
    done
    i=0
    while [ -n "$(processes)" ]; do
        i=$((i + 1))
        [ "$i" -lt 25 ] || die 3 "Another iogridd comes back whenever it is stopped (process $(processes | tr '\n' ' ')). Stop what starts it, then run this again."
        [ "$i" -lt 20 ] || processes | while read -r pid; do as_root kill -9 "$pid" 2>/dev/null || true; done
        sleep 1
    done
}

start_new() {
    service=$(service_files | head -n 1)
    if [ "$OS" = darwin ]; then
        as_owner mkdir -p "$(dirname "$service")" "$(dirname "$LOG")"
        launch_agent | write_file "$service"
        service_files | tail -n +2 | while read -r file; do remove_file "$file"; done
        start_launch_agent "$service"
    elif [ "$SYSTEM" = 1 ]; then
        id "$SERVICE_USER" >/dev/null 2>&1 \
            || useradd --system --user-group --no-create-home --home-dir "$STATE" \
                --shell "$(command -v nologin || echo /bin/false)" "$SERVICE_USER"
        mkdir -p "$STATE"
        chmod 700 "$STATE"
        chown -R "$SERVICE_USER:$SERVICE_USER" "$STATE"
        system_unit | write_file "$service"
        systemctl daemon-reload
        systemctl enable --quiet "$UNIT"
        systemctl restart "$UNIT"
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

# start_launch_agent <plist>
start_launch_agent() {
    if ! launchctl print "$DOMAIN" >/dev/null 2>&1; then
        # launchd starts such a service only in a desktop session.
        say "Nobody is logged in on the screen of this Mac. The program starts now without launchd."
        say "After a restart it starts when $PERSON logs in on the screen. For a Mac that nobody"
        say "logs in to, turn on automatic login."
        # shellcheck disable=SC2016 # expanded by the inner shell
        as_owner sh -c 'IOGRID_STATE_DIR=$1 nohup "$2" run </dev/null >>"$3" 2>&1 &' - \
            "$STATE" "$PROGRAM" "$LOG"
        return 0
    fi
    as_user "$PERSON" launchctl enable "$DOMAIN/$(label_of "$1")" 2>/dev/null || true
    # Right after it was stopped, launchd refuses the same service for a moment.
    i=0
    until as_user "$PERSON" launchctl bootstrap "$DOMAIN" "$1" 2>"$WORK/launchctl"; do
        i=$((i + 1))
        [ "$i" -lt 10 ] || die 3 "launchctl does not take the service: $(cat "$WORK/launchctl")"
        sleep 1
    done
}

# Wait until the program is up, and see that it stays up for a moment.
wait_until_up() {
    good=0
    i=0
    while [ "$i" -lt 40 ]; do
        i=$((i + 1))
        sleep 1
        rc=0
        STATUS=$(iogridd_with "$PROGRAM" status 2>&1) || rc=$?
        # 4 = it runs but is not paired; the macOS package installs it like that.
        if [ "$rc" = 4 ] && [ "$PAIRED" = 0 ]; then rc=0; fi
        if [ "$OS" = linux ] && ! ctl is-active --quiet "$UNIT"; then rc=3; fi
        if [ "$rc" = 0 ]; then
            good=$((good + 1))
            [ "$good" -lt 3 ] || return 0
        else
            good=0
        fi
    done
    warn "$STATUS"
    warn "The last lines of its log:"
    if [ "$OS" = darwin ]; then
        tail -n 20 "$LOG" >&2 || true
    elif [ "$SYSTEM" = 1 ]; then
        journalctl -u "$UNIT" -n 20 --no-pager >&2 || true
    else
        as_owner journalctl --user -u "$UNIT" -n 20 --no-pager >&2 || true
    fi
    return 1
}

# ---------------------------------------------------------------------------
# Going back
# ---------------------------------------------------------------------------

put_back() {
    warn "Going back to how it was."
    if [ "$OS" = darwin ]; then
        launch_out "$LABEL"
    else
        ctl disable --now "$UNIT" 2>/dev/null
    fi
    processes | while read -r pid; do as_root kill "$pid" 2>/dev/null; done

    if [ "$SWAPPED" = 1 ]; then
        if [ -f "$OLD" ]; then
            as_root mv -f "$OLD" "$PROGRAM"
        else
            as_root rm -f "$PROGRAM"
        fi
    fi
    if [ -f "$WORK/config.toml" ]; then
        as_owner tee "$STATE/config.toml" <"$WORK/config.toml" >/dev/null
    fi
    n=0
    service_files | while read -r file; do
        n=$((n + 1))
        if [ -f "$WORK/service.$n" ]; then
            write_file "$file" <"$WORK/service.$n"
        else
            remove_file "$file"
        fi
    done

    if [ "$OS" = darwin ]; then
        while read -r file; do start_launch_agent "$file"; done <"$WORK/running"
    else
        ctl daemon-reload
        if grep -qx service "$WORK/running"; then ctl enable --now "$UNIT"; fi
        if grep -qx user-service "$WORK/running"; then user_ctl enable --now "$UNIT"; fi
    fi
    for start in "$WORK"/hand.*.start; do
        if [ ! -f "$start" ] || [ -n "$(processes)" ]; then continue; fi
        user=$(cat "${start%.start}.user")
        if [ -f "${start%.start}.folder" ]; then
            # Its environment and its command line, as they were.
            # shellcheck disable=SC2016 # expanded by the inner shell
            as_user "$user" sh -c 'cd "$1" && nohup xargs -0 env -i >/dev/null 2>&1 &' - \
                "$(cat "${start%.start}.folder")" <"$start"
        else
            # shellcheck disable=SC2046 # the words of a command line
            as_user "$user" nohup $(cat "$start") >/dev/null 2>&1 &
        fi
        sleep 2
    done
    if [ "$PAIRED" = 1 ] && [ ! -f "$PROGRAM" ]; then
        warn "The machine is paired: when the reason is gone, run the same command again without the code."
    fi
}

finish() {
    code=$?
    trap - EXIT
    set +e
    if [ "$CHANGED" = 1 ]; then
        code=3
        put_back
    fi
    [ ! -f "$NEW" ] || as_root rm -f "$NEW"
    rm -rf "$WORK"
    exit "$code"
}

# ---------------------------------------------------------------------------

main() {
    if [ "${1:-}" = user-unit ]; then
        # The Linux packages carry the same unit, for whoever enables it.
        PROGRAM=/usr/local/bin/iogridd
        STATE=%h/.iogrid
        user_unit
        exit 0
    fi

    # An empty variable means "not given"; the program would refuse it.
    unset IOGRID_PAIR_CODE
    [ -n "${IOGRID_IOS_RUNNER:-}" ] || unset IOGRID_IOS_RUNNER
    [ -n "${IOGRID_KEEP_AWAKE:-}" ] || unset IOGRID_KEEP_AWAKE

    cd /
    umask 022
    check_options
    look_around
    check_machine

    WORK=$(mktemp -d)
    CHANGED=0
    SWAPPED=0
    trap finish EXIT
    trap 'exit 130' HUP INT TERM

    fetch
    pair
    configure
    give_softnet_rights

    CHANGED=1
    stop_old
    as_root rm -f "$OLD"
    [ ! -f "$PROGRAM" ] || as_root cp -p "$PROGRAM" "$OLD"
    SWAPPED=1
    as_root mv -f "$NEW" "$PROGRAM"
    start_new
    wait_until_up || die 3 "The new program does not come up."
    CHANGED=0

    if [ "$OS" = darwin ] && [ -z "${IOGRID_BIN_DIR:-}" ]; then
        # One program on the PATH; older installers put copies there.
        as_root mkdir -p /usr/local/bin
        as_root ln -sf "$PROGRAM" /usr/local/bin/iogridd
        [ ! -f /opt/homebrew/bin/iogridd ] || as_root rm -f /opt/homebrew/bin/iogridd
    fi

    say "$STATUS"
    if [ "$PAIRED" = 0 ]; then
        say "Last step: sign in at $ONBOARD_URL and run the command it shows."
        return 0
    fi
    say "Done. It starts by itself from now on. To update it, run the same command without the code."
    if [ "$VPN" = 1 ]; then
        say "VPN exit: the internet must reach UDP port 51820 of this machine. Open it in the firewall"
        say "of the machine and of the hoster, and forward it if there is a router."
    fi
    if [ "$SYSTEM" = 1 ]; then
        say "State: sudo iogridd --state-dir $STATE status    Log: journalctl -u iogridd"
    elif [ "$OS" = linux ]; then
        say "State: iogridd status    Log: journalctl --user -u iogridd"
    else
        say "State: iogridd status    Log: $LOG"
    fi
}

# The shell reads the whole script before main starts, and no command in it can
# eat the rest of the pipe.
main "$@" </dev/null
