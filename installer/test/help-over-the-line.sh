#!/usr/bin/env bash
# Help with signing in over the whole line, with the signed program (docs/contracts/sign-in-help-v1.md): a Mac that is
# thrown away installs it, its owner switches the help on, and a made-up iPhone asks once through our own server. The
# tests have only an unsigned program, and none of them has all of it at once.
#
#   help-over-the-line.sh <version> <sum>    on a virtual Mac that has nothing of ioGrid, in about 15 minutes. It needs
#                                            Homebrew and sudo without a password. The sum is that of Mac-signed.tar.gz of
#                                            this version, which comes from the release if it does not lie here.
#                                            CERTIFICATE (or else certificate/) is a folder with certificate.pem, the
#                                            whole chain, and key.pem, of a name that is only for this test
#   help-over-the-line.sh made-up            on Linux, with a stand-in for the Mac. DATABASE_URL is an empty PostgreSQL.
#                                            BREAK=line, answer, second or leak makes one thing wrong: it must say so
#
# SERVERS is a folder that has providers-svc, program-gateway and edge for this machine. Without it they are built here.
#
# It never says one of the nine values, only their names, and it ends with 0 only when all of it is right.
#
# The program makes its line only to an https address, and a signed one trusts only the public authorities. So the
# certificate on the Mac has to be of one of them. /etc/hosts of that Mac leads its name here, so no question and no answer leaves it.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
[ $# -ge 1 ] || { sed -n '6,15s/^# *//p' "$0"; exit 2; }
work=$PWD/build/help
logs=$work/logs
token=only-for-this-test
providers=http://127.0.0.1:18081 gateway=http://127.0.0.1:18082
# service and certificate are set by the one that starts: our whole service has one address for the program.
service='' certificate=''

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
    until "$@" >/dev/null 2>&1; do
        [ "$SECONDS" -lt "$end" ] || {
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
}
# All that is said here goes through this, also the words of other programs.
hush() {
    local unbuffered=-u
    [ "$(uname -s)" != Darwin ] || unbuffered=-l
    sed "$unbuffered" -f <(facts | sed -e '/^$/d' -e 's/[.]/\\./g' -e 's|.*|s/&/(hidden)/g|')
}

servers() {
    local at=${SERVERS:-} url
    for url in "$providers" "$gateway" http://127.0.0.1:18080 http://127.0.0.1:7777; do
        ! curl -s -o /dev/null "$url" || die "somebody else is at $url"
    done
    if [ -z "$at" ]; then
        at=$work/bin
        quiet providers-svc env GOWORK=off go build -C coordinator/services/providers-svc -o "$at/" ./cmd/providers-svc
        quiet program-gateway env GOWORK=off go build -C coordinator/services/build-gateway -o "$at/" ./cmd/program-gateway
        quiet edge env GOWORK=off go build -o "$at/edge" installer/test/edge.go
    fi
    # It keeps what it knows in its memory.
    start providers-svc env -u DATABASE_URL LISTEN_ADDR="${providers#http://}" IOGRID_SERVICE_TOKEN=$token "$at/providers-svc"
    within 60 "providers-svc" curl -fsS "$providers/readyz"
    # Nobody answers for the keys of customers: no customer has a part in this.
    start program-gateway env LISTEN_ADDR="${gateway#http://}" IOGRID_SERVICE_TOKEN=$token DATABASE_URL="$DATABASE_URL" \
        PROVIDERS_SVC_URL="$providers" BILLING_SVC_URL=http://127.0.0.1:9 \
        PROGRAM_GATEWAY_LINE=on PROGRAM_GATEWAY_SIGN_IN_HELP=on "$at/program-gateway"
    within 60 "program-gateway" curl -fsS "$gateway/readyz"
    start edge "$at/edge" 127.0.0.1:18080 "$providers" "$gateway" "$certificate/certificate.pem" "$certificate/key.pem"
    within 20 "$service answers with a certificate that this machine trusts" curl -fsS "$service/kit/lines"
}
# A code that connects a computer with an account, as the website gets it.
pair_code() {
    curl -fsS -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
        --data '{"owner_user_id":{"value":"00000000-0000-0000-0000-00000000e1f0"}}' \
        "$providers/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken" | sed -n 's/.*"pairingToken": *"\([^"]*\)".*/\1/p'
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

on_a_mac() { # <version> <sum>
    local version=$1 sum=$2 program=/usr/local/iogrid/iogridd state=/private/var/iogrid
    local public="/Library/Application Support/iogrid" person number home said name
    [ "$(uname -s)-$(uname -m)-$(sysctl -n kern.hv_vmm_present 2>/dev/null)" = Darwin-arm64-1 ] ||
        die "only on a virtual Mac with Apple silicon, which is thrown away"
    sudo -n true || die "this needs sudo without a password"
    if [ -e /Library/LaunchDaemons/org.iogrid.daemon.plist ] || [ -e $state ] || [ -e $program ]; then die "ioGrid is on this Mac"; fi
    person=$(stat -f %Su /dev/console)
    [ "$person" != root ] || die "nobody is signed in at the screen"
    number=$(id -u "$person")
    home=$(dscl . -read "/Users/$person" NFSHomeDirectory | sed 's/^[^ ]* //')

    certificate=${CERTIFICATE:-certificate}
    [ -s "$certificate/certificate.pem" ] && [ -s "$certificate/key.pem" ] ||
        die "no certificate.pem and key.pem in $certificate: without a certificate of a public authority the signed program makes no line"
    name=$(openssl x509 -noout -text -in "$certificate/certificate.pem" | sed -n 's/^ *DNS:\([^, ]*\).*/\1/p')
    [ -n "$name" ] || die "certificate.pem has no name"
    openssl x509 -noout -checkend 3600 -in "$certificate/certificate.pem" >/dev/null || die "certificate.pem is over"
    service=https://$name:18080
    echo "127.0.0.1 $name" | sudo tee -a /etc/hosts >/dev/null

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

    export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 CARGO_TERM_COLOR=never
    local tools=(rustup postgresql@17)
    [ -n "${SERVERS:-}" ] || tools+=(go)
    quiet tools brew install "${tools[@]}"
    PATH="$(brew --prefix rustup)/bin:$(brew --prefix postgresql@17)/bin:$PATH"
    # In its folder, so that rust-toolchain.toml names the toolchain.
    (cd daemon && quiet rust rustup toolchain install)
    (cd daemon && quiet client cargo build --locked -p iogrid-pass --example sign_in_help)
    # Without it the one of Homebrew does not start.
    export LC_ALL=C
    quiet initdb initdb -D "$work/db" -U kit --auth=trust --encoding=UTF8 --locale=C
    start postgres postgres -D "$work/db" -p 15432 -c listen_addresses=127.0.0.1 -c unix_socket_directories=
    within 60 postgres pg_isready -h 127.0.0.1 -p 15432 -U kit
    DATABASE_URL='postgres://kit@127.0.0.1:15432/postgres?sslmode=disable' servers

    # As the package does it (installer/macos/scripts/postinstall).
    quiet install sudo env SUDO_USER="$person" IOGRID_PROGRAM_FILE="$work/mac/iogridd" IOGRID_COORDINATOR_URL="$service" \
        IOGRID_PROGRAMS=0 IOGRID_PAIR_CODE="$(pair_code)" sh installer/install.sh </dev/null
    within 60 "'iogridd status' says that it runs and is connected" $program status
    sudo grep -qxF "coordinator_url = \"$service\"" $state/config.toml || die "it is connected with another server"
    # Only this version is asked, also when there is a newer one.
    sudo launchctl bootout system/org.iogrid.update 2>/dev/null || true
    signed() { cmp -s "$work/mac/iogridd" $program || die "another program than the signed one is installed"; }
    signed
    no_other_yes() {
        ! sudo grep -Eq '^ *programs *= *true' $state/config.toml && sudo test ! -e $state/own-devices
    }
    no_other_yes || die "AI models or own devices are on"
    echo "GOOD installed as a service of the system, connected with our server here; AI models and own devices are off"

    bring() { sudo cp -R /private/var/log/iogrid "$logs/program" && sudo chmod -R a+rX "$logs/program"; }
    people sudo launchctl asuser "$number" sudo -u "$person" -H -- "$PWD/daemon/target/debug/examples/sign_in_help" \
        "$public/run/iogridd.sock" $program "$service" "$home/Library/LaunchAgents/org.iogrid.sign-in-help.plist"
    no_other_yes || die "AI models or own devices went on meanwhile"
    signed
}

own_certificate() {
    local key=(-newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes)
    openssl req -x509 "${key[@]}" -days 2 -subj "/CN=only for this test" -keyout ca.key -out ca.pem &&
        openssl req "${key[@]}" -subj /CN=localhost -keyout key.pem -out request &&
        echo subjectAltName=DNS:localhost >names &&
        openssl x509 -req -in request -CA ca.pem -CAkey ca.key -CAcreateserial -days 2 -extfile names -out certificate.pem
}

made_up() {
    local mac=$work/mac
    [ "$(uname -s)" = Linux ] || die "only on Linux"
    export MADE_UP_MAC=$mac
    # An authority of its own, which the program trusts because it is built for a test.
    certificate=$work/certificate service=https://localhost:18080
    mkdir "$certificate"
    (cd "$certificate" && quiet certificate own_certificate)
    export IOGRID_TEST_CA=$certificate/ca.pem CURL_CA_BUNDLE=$certificate/ca.pem
    (cd daemon && quiet client cargo build --locked -p iogrid-pass --example sign_in_help)
    (cd daemon && quiet stand-in cargo build --locked -p iogrid-core --features stand-in-mac --bin iogridd --example made_up_mac)
    servers
    mkdir -p "$mac/state"
    # What stands for 'iogridd sign-in-values'.
    cat >"$mac/values" <<'EOF'
#!/bin/sh
[ "$BREAK" != leak ] || echo "the serial number is MADEUP000001" >&3
cat <<END
{"one_time_password":"bWFkZS11cC1wYXNzd29yZA==","machine_id":"bWFkZS11cC1tYWNoaW5l","serial_number":"MADEUP000001",
"machine_number":"00000000-0000-4000-8000-000000000001","model":"MadeUp1,1","macos":"99.0.1","build":"99Z999",
"cfnetwork":"9999.1.2","darwin":"98.9.9","version":1,"time":$(date +%s)}
END
EOF
    chmod 755 "$mac/values"
    id -u >"$mac/state/installed-by"
    # Without the option it would ask the real service.
    pair_code | quiet pair daemon/target/debug/iogridd --state-dir "$mac/state" pair --coordinator-url "$service"
    grep -qxF "coordinator_url = \"$service\"" "$mac/state/config.toml" || die "it is connected with another server"
    start program daemon/target/debug/examples/made_up_mac run
    within 20 "the stand-in for the Mac" test -S "$mac/state/sock"
    bring() { :; }
    exec 3>"$logs/leak.log"
    people daemon/target/debug/examples/sign_in_help \
        "$mac/state/sock" daemon/target/debug/examples/made_up_mac "$service" "$mac/agent"
}

rm -rf "$work"
mkdir -p "$logs" "$work/tools" "$work/bin"
all() {
    trap 'kill $(jobs -p) 2>/dev/null || true; wait' EXIT
    if [ "$1" = made-up ]; then made_up; else on_a_mac "$1" "${2:?the sum of Mac-signed.tar.gz}"; fi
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
