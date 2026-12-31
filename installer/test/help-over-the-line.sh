#!/usr/bin/env bash
# Help with signing in over the whole line, with the signed program (docs/contracts/sign-in-help-v1.md): a Mac that is
# thrown away installs it, its owner switches the help on, and a made-up iPhone asks once through our own server. The
# tests have only an unsigned program, and none of them has all of it at once.
#
#   help-over-the-line.sh real <version> <sum>   on a virtual Mac that has nothing of ioGrid, with our real service, as the
#                                                Mac of an owner. IOGRID_PAIR_CODE is the code of its account, which is
#                                                never shown. The sum is that of Mac-signed.tar.gz of this version, which
#                                                comes from the release if it does not lie here. It needs Homebrew and
#                                                sudo without a password
#   help-over-the-line.sh made-up                on Linux, with a stand-in for the Mac and our service on this machine.
#                                                DATABASE_URL is an empty PostgreSQL. BREAK=line, answer, second, off or
#                                                leak makes one thing wrong: it must say so
#
# It never says one of the nine values, only their names, and it ends with 0 only when all of it is right.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
[ "$#-${1:-}" = 3-real ] || [ "$*" = made-up ] || { sed -n '6,13s/^# *//p' "$0"; exit 2; }
work=$PWD/build/help
logs=$work/logs
# No program that this starts gets the code but the one that uses it.
pairs=${IOGRID_PAIR_CODE:-}
unset IOGRID_PAIR_CODE
[[ "$pairs" =~ ^[A-Za-z0-9._-]*$ ]] || { echo "BAD  IOGRID_PAIR_CODE is not a code"; exit 1; }

die() { echo "BAD  $*"; exit 1; }
# The end of a log is shown when its step fails. That is before anybody asks for the values.
quiet() {
    local name=$1
    shift
    "$@" >"$work/tools/$name.log" 2>&1 || { tail -n 30 "$work/tools/$name.log"; die "$name"; }
}
start() {
    local name=$1
    shift
    "$@" >"$logs/$name.log" 2>&1 </dev/null &
}
# within <seconds> <what> <command...>
within() {
    local end=$((SECONDS + $1)) what=$2
    shift 2
    until "$@" >"$work/tools/within.log" 2>&1; do
        [ "$SECONDS" -lt "$end" ] || {
            tail -n 12 "$work/tools/within.log"
            for log in "$logs"/*.log; do [ "$log" = "$logs/said.log" ] || tail -n 12 "$log"; done
            die "$what: not within its time"
        }
        sleep 0.5
    done
}

# What this Mac says about itself to everybody, and what the iPhone gets too. One a line.
facts() {
    if [ "$(uname -s)" = Darwin ]; then
        sw_vers -productVersion
        sw_vers -buildVersion
        sysctl -n hw.model
        uname -r
        ioreg -rd1 -c IOPlatformExpertDevice | awk -F'"' '/"IOPlatform(SerialNumber|UUID)"/ { print $4 }'
        defaults read /System/Library/Frameworks/CFNetwork.framework/Resources/Info CFBundleVersion || true
    else
        printf '%s\n' MADEUP000001 00000000-0000-4000-8000-000000000001 MadeUp1,1 99.0.1 99Z999 9999.1.2 98.9.9
    fi
    printf '%s\n' "$pairs"
}
# All that is said here goes through this, also the words of other programs. 'iogridd status' says whose account it is.
hush() {
    local unbuffered=-u
    [ "$(uname -s)" != Darwin ] || unbuffered=-l
    sed "$unbuffered" -e '/account: /d' -f <(facts | sed -e '/^$/d' -e 's/[.]/\\./g' -e 's|.*|s/&/(hidden)/g|')
}
# The two people of the contract. bring puts the program's own log to the others when it asks for that, at its end.
people() { # <command...>
    # They may be somebody else than who has started this.
    chmod 777 "$logs"
    mkdir -m 777 "$work/wish"
    {
        until [ -e "$work/wish/bring" ]; do sleep 0.2; done
        bring
        touch "$work/wish/brought"
    } >"$work/tools/bring.log" 2>&1 </dev/null &
    "$@" "$logs" "$work/wish" 2>&1
}

program=/usr/local/iogrid/iogridd state=/private/var/iogrid installs=
real() { # <version> <sum>
    local version=$1 sum=$2 public="/Library/Application Support/iogrid" person number home said
    [ "$(uname -s)-$(uname -m)-$(sysctl -n kern.hv_vmm_present 2>/dev/null)" = Darwin-arm64-1 ] ||
        die "only on a virtual Mac with Apple silicon, which is thrown away"
    [ -n "$pairs" ] || die "no IOGRID_PAIR_CODE"
    sudo -n true || die "this needs sudo without a password"
    if [ -e /Library/LaunchDaemons/org.iogrid.daemon.plist ] || [ -e $state ] || [ -e $program ]; then die "ioGrid is on this Mac"; fi
    person=$(stat -f %Su /dev/console)
    [ "$person" != root ] || die "nobody is signed in at the screen"
    number=$(id -u "$person")
    home=$(dscl . -read "/Users/$person" NFSHomeDirectory | sed 's/^[^ ]* //')

    if [ -e Mac-signed.tar.gz ]; then
        cp Mac-signed.tar.gz "$work/"
    else
        quiet download curl -fsSL --retry 3 -o "$work/Mac-signed.tar.gz" \
            "https://github.com/iogrid/iogrid/releases/download/provider-v$version/Mac-signed.tar.gz"
    fi
    echo "$sum  $work/Mac-signed.tar.gz" | shasum -a 256 -c --status - || die "Mac-signed.tar.gz has another sum"
    mkdir "$work/mac"
    tar -xzf "$work/Mac-signed.tar.gz" -C "$work/mac"
    codesign --verify --strict "$work/mac/iogridd" || die "its signature is not right"
    said=$(codesign -d --verbose=4 "$work/mac/iogridd" 2>&1)
    grep -q '^Authority=Developer ID Application: ' <<<"$said" || die "it is not signed for people outside"
    grep -qF "iogridd $version " <<<"$("$work/mac/iogridd" version)" || die "the program is of another version"
    echo "GOOD the signed program $version: its sum and its signature are right"

    # The two people first: the code counts for an hour, and once.
    export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 CARGO_TERM_COLOR=never
    quiet tools brew install rustup
    PATH="$(brew --prefix rustup)/bin:$PATH"
    # In its folder, so that rust-toolchain.toml names the toolchain.
    (cd daemon && quiet rust rustup toolchain install)
    (cd daemon && quiet client cargo build --locked -p iogrid-pass --example sign_in_help)

    # As the package does it (installer/macos/scripts/postinstall). Everybody can read a command line, so the code is in none.
    installs=1
    IOGRID_PAIR_CODE=$pairs quiet install sudo --preserve-env=IOGRID_PAIR_CODE env SUDO_USER="$person" \
        IOGRID_PROGRAM_FILE="$work/mac/iogridd" IOGRID_PROGRAMS=0 sh installer/install.sh </dev/null
    within 60 "'iogridd status' says that it runs and is connected" $program status
    sudo grep -qxF 'coordinator_url = "https://api.iogrid.org:443"' $state/config.toml || die "it is connected with another server"
    # Only this version is asked, also when there is a newer one.
    sudo launchctl bootout system/org.iogrid.update 2>/dev/null || true
    signed() { cmp -s "$work/mac/iogridd" $program || die "another program than the signed one is installed"; }
    signed
    no_other_yes() {
        ! sudo grep -Eq '^ *(programs|share_connection) *= *true' $state/config.toml && sudo test ! -e $state/own-devices
    }
    no_other_yes || die "AI models, own devices or the shared connection are on"
    echo "GOOD installed as a service of the system, connected with our real service; AI models and own devices are off"

    bring() { sudo cp -R /private/var/log/iogrid "$logs/program" && sudo chmod -R a+rX "$logs/program"; }
    # The address that the contract gives an iPhone.
    people sudo launchctl asuser "$number" sudo -u "$person" -H -- "$PWD/daemon/target/debug/examples/sign_in_help" \
        "$public/run/iogridd.sock" $program https://build.iogrid.org "$home/Library/LaunchAgents/org.iogrid.sign-in-help.plist"
    no_other_yes || die "AI models, own devices or the shared connection went on meanwhile"
    signed
}
# In every case: the line and the key of this computer end here. The program has no way to take the computer off our
# service, so it says which one that is.
leaves() {
    [ -n "$installs" ] || return 0
    installs=
    local id
    id=$(sudo sed -n 's/^provider_id = "\(.*\)"$/\1/p' $state/config.toml 2>/dev/null) || true
    # shellcheck disable=SC2024 # what it says goes into a file of this account
    sudo $program uninstall >"$work/tools/uninstall.log" 2>&1 </dev/null || true
    echo "TO DO take this computer off the service: ${id:-(it was never connected)}"
    # The account of the service may stay: macOS lets nobody delete it without a screen.
    if sudo test -e $state || sudo launchctl print system/org.iogrid.daemon >/dev/null 2>&1; then
        tail -n 12 "$work/tools/uninstall.log"
        echo "BAD  the service or its key is still on this Mac"
        return 1
    fi
    echo "GOOD 'iogridd uninstall' ended the service here and deleted its key"
}

made_up() {
    local mac=$work/mac bin=$work/bin token=only-for-this-test url ticket
    local providers=http://127.0.0.1:18081 gateway=http://127.0.0.1:18082 service=http://127.0.0.1:18080
    [ "$(uname -s)" = Linux ] || die "only on Linux"
    export MADE_UP_MAC=$mac
    for url in "$providers" "$gateway" "$service" http://127.0.0.1:7777; do
        ! curl -s -o /dev/null "$url" || die "somebody else is at $url"
    done
    (cd daemon && quiet client cargo build --locked -p iogrid-pass --example sign_in_help)
    (cd daemon && quiet stand-in cargo build --locked -p iogrid-core --features stand-in-mac --bin iogridd --example made_up_mac)
    quiet providers-svc env GOWORK=off go build -C coordinator/services/providers-svc -o "$bin/" ./cmd/providers-svc
    quiet program-gateway env GOWORK=off go build -C coordinator/services/build-gateway -o "$bin/" ./cmd/program-gateway
    quiet edge env GOWORK=off go build -o "$bin/edge" installer/test/edge.go

    # It keeps what it knows in its memory.
    start providers-svc env -u DATABASE_URL LISTEN_ADDR="${providers#http://}" IOGRID_SERVICE_TOKEN=$token "$bin/providers-svc"
    within 60 "providers-svc" curl -fsS "$providers/readyz"
    # A ticket of this test alone, for two iPhones (docs/contracts/sign-in-help-find-v1.md).
    FIND_TICKET=$(head -c 32 /dev/urandom | base64 -w0 | tr '+/' '-_' | tr -d '=')
    export FIND_TICKET
    ticket=$(printf '%s=' "$FIND_TICKET" | tr '_-' '/+' | base64 -d | sha256sum | cut -d' ' -f1)
    # Nobody answers for the keys of customers: no customer has a part in this.
    start program-gateway env LISTEN_ADDR="${gateway#http://}" IOGRID_SERVICE_TOKEN=$token DATABASE_URL="$DATABASE_URL" \
        PROVIDERS_SVC_URL="$providers" BILLING_SVC_URL=http://127.0.0.1:9 \
        PROGRAM_GATEWAY_LINE=on PROGRAM_GATEWAY_SIGN_IN_HELP=on \
        SIGN_IN_HELP_FIND_TICKETS="$ticket=2,$(date -u -d '+1 hour' +%Y-%m-%dT%H:%M:%SZ)" "$bin/program-gateway"
    within 60 "program-gateway" curl -fsS "$gateway/readyz"
    start edge "$bin/edge" "${service#http://}" "$providers" "$gateway"
    within 20 "edge" curl -sS "$service"

    mkdir -p "$mac/state"
    # What stands for 'iogridd sign-in-values'. While 'cannot' lies beside it, it is a Mac that cannot say them.
    cat >"$mac/values" <<'EOF'
#!/bin/sh
[ ! -e "$MADE_UP_MAC/cannot" ] || exit 1
[ "$BREAK" != leak ] || echo "the serial number is MADEUP000001" >&3
cat <<END
{"one_time_password":"bWFkZS11cC1wYXNzd29yZA==","machine_id":"bWFkZS11cC1tYWNoaW5l","serial_number":"MADEUP000001",
"machine_number":"00000000-0000-4000-8000-000000000001","model":"MadeUp1,1","macos":"99.0.1","build":"99Z999",
"cfnetwork":"9999.1.2","darwin":"98.9.9","version":1,"time":$(date +%s)}
END
EOF
    chmod 755 "$mac/values"
    id -u >"$mac/state/installed-by"
    # A code that connects a computer with an account, as the website gets it. Without the option at its end the program
    # would ask the real service.
    curl -fsS -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
        --data '{"owner_user_id":{"value":"00000000-0000-0000-0000-00000000e1f0"}}' \
        "$providers/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken" |
        sed -n 's/.*"pairingToken": *"\([^"]*\)".*/\1/p' |
        quiet pair daemon/target/debug/iogridd --state-dir "$mac/state" pair --coordinator-url "$service"
    grep -qxF "coordinator_url = \"$service\"" "$mac/state/config.toml" || die "it is connected with another server"
    start program daemon/target/debug/examples/made_up_mac run
    within 20 "the stand-in for the Mac" test -S "$mac/state/sock"
    bring() { :; }
    exec 3>"$logs/leak.log"
    people daemon/target/debug/examples/sign_in_help \
        "$mac/state/sock" daemon/target/debug/examples/made_up_mac "$service" "$mac/agent"
    # Of an empty log nobody can say that nothing is in it.
    grep -qF 'a question for help with signing in' "$logs/program-gateway.log" || die "the log of program-gateway is not whole"
}

rm -rf "$work"
mkdir -p "$logs" "$work/tools" "$work/bin"
all() {
    trap 'leaves || true; kill $(jobs -p) 2>/dev/null || true; wait' EXIT
    if [ "$1" = made-up ]; then made_up; else real "$2" "$3"; fi
    leaves
    echo "GOOD all of it is right"
}
# Not in front of ||: there the -e of the shell counts no more, also within all.
set +e
(
    set -e
    all "$@"
) 2>&1 | hush | tee "$logs/said.log"
code=${PIPESTATUS[0]}
[ "$code" = 0 ] || echo "BAD  not all of it is right (exit $code)"
exit "$code"
