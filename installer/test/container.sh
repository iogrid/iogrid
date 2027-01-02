#!/usr/bin/env bash
# All of the life of ioGrid as a container (docs/adr/0034), in a real Docker or a real Podman, with the commands of
# installer/README.md and our own services beside it. It needs a machine where nothing is called iogrid yet.
#
#   container.sh <docker|podman> <folder> [way|updates]
#
# The folder is the one of container-kit.sh, with the image of the release in it. The program of a release trusts the
# certificates of the web alone, so it never takes the services of this trial for ours. Its image goes as far as that,
# and from there on it is the image of the kit: the same code, which knows the authority of this trial as well.
#   way      from the file to the last trace of it, with a phone that goes through it
#   updates  a new version comes by itself, one that does not start goes again. Takes a quarter of an hour
# Without a word both. Podman runs as whoever starts this, root or a person. Needed: curl, jq, openssl, python3, ip, and
# the internet; the containers have to reach this machine, and the internet: Docker keeps that from Podman as root while
# it runs (stop it, and iptables -P FORWARD ACCEPT).
set -euo pipefail

engine=$1
kit=$(realpath "$2")
what=${3:-all}
installer=$(cd "$(dirname "$0")/.." && pwd)
image=$(cat "$installer/container/name")
host=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
name=host.containers.internal # Podman's own name for this machine
service_token=only-for-this-test
owner=00000000-0000-0000-0000-0000000e2e00
net_admin=0000000000001000
# It says which address asked.
page=https://www.cloudflare.com/cdn-cgi/trace

# What the trial needs comes before the options of the command, so those win.
trial=()
docker() {
    if [ "$1" = run ]; then set -- run "${trial[@]}" "${@:2}"; fi
    command "$engine" "$@"
}
for it in "container iogrid" "volume iogrid" "volume iogrid-other" "image $image"; do
    read -r kind which <<<"$it"
    if docker "$kind" inspect "$which" >/dev/null 2>&1; then
        echo "There is a $kind $which here already, and this trial would take it away" >&2
        exit 1
    fi
done

work=$(mktemp -d)
clean() {
    jobs -p | xargs -r kill || true
    docker rm -f iogrid || true
    docker volume rm iogrid iogrid-other || true
    docker rmi -f "$image" || true
    rm -rf "$work"
}
trap 'clean >/dev/null 2>&1' EXIT
step() { printf '\n=== %s %s\n' "$(date +%H:%M:%S)" "$*"; }
fail() {
    printf 'FAIL: %s\n' "$*" >&2
    docker logs iogrid >&2 || true
    tail -n 8 "$work"/*.log >&2
    exit 1
}

# ------------------------------------------------------------------ servers
cd "$work"
read -r api accounts vpn web tls <<<"$(python3 -c "import socket; all = [socket.create_server(('$host', 0)) for _ in 'abcde']; print(*[s.getsockname()[1] for s in all])")"
LISTEN_ADDR=$host:$api IOGRID_SERVICE_TOKEN=$service_token PROGRAM_RELEASES=http://$host:$web/v "$kit/providers-svc" >providers.log 2>&1 &
"$kit/stand-in" account "$host:$accounts" >accounts.log 2>&1 &
LISTEN_ADDR=$host:$vpn STUN_LISTEN_ADDR=127.0.0.1:0 PROVIDERS_SVC_URL=http://$host:$api IOGRID_SERVICE_TOKEN=$service_token \
    VPN_EXITS_OF=all BILLING_SVC_URL=http://$host:$accounts "$kit/vpn-svc" >vpn.log 2>&1 &
python3 -m http.server "$web" --bind "$host" --directory "$kit/www" >web.log 2>&1 &
printf '[req]\ndistinguished_name=dn\nprompt=no\n[dn]\nCN=%s\n' "$name" >tls.conf
sign() { openssl req -x509 -config tls.conf -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 "$@" 2>openssl.log; }
sign -subj "/CN=of this test" -addext basicConstraints=critical,CA:TRUE -keyout ca.key -out ca.crt
sign -CA ca.crt -CAkey ca.key -addext "subjectAltName=DNS:$name" -addext basicConstraints=critical,CA:FALSE -keyout edge.key -out edge.crt
# The account in the container reads it.
chmod 711 "$work"
chmod 644 ca.crt
EDGE_CERT=edge.crt EDGE_KEY=edge.key "$kit/edge" "$host:$tls" "http://$host:$api" http://127.0.0.1:9 >edge.log 2>&1 &
curl -s --retry 30 --retry-delay 1 --retry-connrefused --cacert ca.crt --resolve "$name:$tls:$host" -o /dev/null \
    "https://$name:$tls" || fail "the edge does not answer"
for url in "http://$host:$api/readyz" "http://$host:$vpn/readyz" "http://$host:$accounts" "http://$host:$web"; do
    curl -fs --retry 30 --retry-delay 1 --retry-connrefused -o /dev/null "$url" || fail "$url does not answer"
done
service() { curl -fsS -H "Authorization: Bearer $service_token" "$@"; }
code() {
    service --json "{\"owner_user_id\":{\"value\":\"$owner\"}}" \
        "http://$host:$api/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken" | jq -er .pairingToken
}

roots=/etc/ssl/certs/ca-certificates.crt
trial=(-e "IOGRID_COORDINATOR_URL=https://$name:$tls" -e "IOGRID_VPN_SVC_URL=http://$name:$vpn"
    -e "IOGRID_KIT_RELEASES=http://$name:$web" -e "IOGRID_TEST_CA=$roots" -v "$work/ca.crt:$roots:ro"
    -e "IOGRID_KIT_SERVICE=https://$name:$tls/api/v1/providers/00000000-0000-0000-0000-000000000000/program")
way_here=()
if [ "$engine" = docker ] || [ "$(id -u)" = 0 ]; then way_here=(--add-host "$name:$host"); fi
trial+=("${way_here[@]}")

# ------------------------------------------------------------------ what each step asks
the_command() { sed -n '/^docker run -d --name iogrid /,/[^\\]$/p' "$installer/README.md"; }
load() {
    (cd "$1" && sha256sum -c iogrid-container-*.tar.gz.sha256 && docker load -i iogrid-container-*.tar.gz)
    command "$engine" run --rm --cap-drop ALL --entrypoint curl "$image" -4 -fsS -m 30 -o /dev/null "$page" ||
        fail "no container of $engine reaches the internet here"
}
iogridd() { docker exec -i iogrid iogridd "$@"; }
pair() { iogridd pair <<<"$(code)"; }
number() { iogridd status | sed -n 's/.* is paired as provider \([0-9a-f-]*\).*/\1/p'; }
version() { iogridd status | sed -n 's/^iogridd \([^ ]*\) runs.*/\1/p'; }
well() { # <when>
    for _ in $(seq 60); do
        if iogridd container --check >check.txt 2>&1; then return 0; fi
        sleep 2
    done
    fail "$1 it is not well: $(cat check.txt)"
}
rights() { # <what its programs may do>: nobody in it is root, and nobody gets more
    local first process it
    first=$(docker inspect -f '{{.State.Pid}}' iogrid)
    for process in "$first" $(cat /proc/"$first"/task/*/children); do
        # A tool of the program may have ended by now.
        it=$(awk '/^(Uid|CapEff|CapBnd|NoNewPrivs):/ { printf "%s ", $2 }' "/proc/$process/status") || continue
        echo "process $process: $it"
        [[ "$it" == [1-9]*" $1 $1 1 " ]] || fail "its rights are not $1 alone"
    done
    # Also not with the help of whoever made the container.
    if docker exec -u 0 iogrid curl -s -o /usr/bin/more file:///etc/passwd; then fail "its root can be written"; fi
}
outside=$(curl -4 -fsS "$page" | sed -n 's/^ip=//p')
phone=
phone() { # <when>: a new one connects and goes on asking; phone.txt has the seconds of its answers
    [ -z "$phone" ] || kill "$phone" || true
    "$kit/stand-in" phone "http://$host:$vpn" "$page" "$host" >phone.txt 2>phone.log &
    phone=$!
    for _ in $(seq 120); do
        [ ! -s phone.txt ] || break
        sleep 2
    done
    [ "$(tail -n 1 phone.txt | cut -d ' ' -f 2)" = "$outside" ] || fail "$1 a phone does not come out of this machine: $(cat phone.txt)"
    echo "a phone goes out through it: $(cat phone.log)"
}
refuses() { # <what it says> <options>...
    local words=$1
    shift
    if docker run --rm --read-only --cap-drop ALL "$@" "$image" >said.txt 2>&1; then fail "it runs with $*"; fi
    grep -F -- "$words" said.txt || fail "with $* it says: $(cat said.txt)"
}

ends_cleanly() {
    local begun
    begun=$(date +%s)
    docker stop iogrid
    [ $(($(date +%s) - begun)) -lt 10 ] || fail "it does not end by itself"
    [ "$(docker inspect -f '{{.State.ExitCode}}' iogrid)" = 0 ] || fail "it ends with an error"
}
away() {
    # shellcheck disable=SC2016 # these are the quotes of the README
    eval "$(sed -n 's/^- \*\*Away again:\*\* `\(docker rm -f iogrid [^`]*\)`.*/\1/p' "$installer/README.md")"
    if { docker container ls -a && docker volume ls && docker image ls -a; } | grep iogrid; then fail "that is still there"; fi
}

way() {
    step "The file of the release"
    load "$kit"

    step "What it does not do, it says"
    refuses "Take IOGRID_PAIR_CODE out" -e IOGRID_PAIR_CODE=x
    refuses "nothing else yet" -e IOGRID_PROGRAMS=true
    refuses "-v iogrid:/var/lib/iogrid" -e IOGRID_SHARE_CONNECTION=yes
    # It names what is missing, and the switch for forwarding is on already where Docker runs.
    refuses "--cap-add NET_ADMIN --device /dev/net/tun" -e IOGRID_SHARE_CONNECTION=yes -v /var/lib/iogrid

    step "It starts with the command, and ends cleanly"
    eval "$(the_command)"
    sleep 5
    docker logs iogrid
    docker logs iogrid 2>&1 | grep "in no account yet" >/dev/null || fail "it does not say what is missing"
    if iogridd container --check; then fail "it is well without an account"; fi
    rights "$net_admin"
    ends_cleanly
    away

    step "The same code, and a code that is typed"
    load "$kit/updates"
    eval "$(the_command)"
    sleep 5
    pair
    well "After the code"
    iogridd status
    if [ "$engine" = docker ]; then
        for _ in $(seq 50); do
            [ "$(docker inspect -f '{{.State.Health.Status}}' iogrid)" != healthy ] || break
            sleep 2
        done
        [ "$(docker inspect -f '{{.State.Health.Status}}' iogrid)" = healthy ] || fail "Docker does not see that it is well"
    else
        docker healthcheck run iogrid || fail "Podman does not see that it is well"
    fi
    local first
    first=$(number)
    [ -n "$first" ] || fail "it has no number"

    step "A phone, and only the right that this needs"
    phone "With the command"
    rights "$net_admin"
    if ip link show iogrid0 2>/dev/null; then fail "its tunnel is on this machine"; fi

    step "A no counts at once, and a yes takes it back"
    iogridd configure --share-connection no
    local off
    off=$(date +%s)
    sleep 15
    [ "$(tail -n 1 phone.txt | cut -d ' ' -f 1)" -le $((off + 2)) ] || fail "the phone goes on after the no at $off: $(cat phone.txt)"
    well "After the no"
    iogridd configure --share-connection yes
    phone "After the yes"

    step "It ends cleanly, and with its volume it is the same computer"
    ends_cleanly
    docker rm iogrid
    eval "$(the_command)"
    well "In a new container"
    [ "$(number)" = "$first" ] || fail "it is another computer now"
    phone "In a new container"

    step "By proxy alone it needs no right"
    docker rm -f iogrid
    docker run -d --name iogrid --read-only --cap-drop ALL --security-opt no-new-privileges -v iogrid:/var/lib/iogrid \
        -e IOGRID_SHARE_CONNECTION=yes -e IOGRID_VPN_SVC_URL= "$image"
    well "By proxy alone"
    rights 0000000000000000

    step "With another volume it is another one, with the code in a file"
    docker rm -f iogrid
    code >typed
    chmod 644 typed
    local command
    command=$(the_command)
    eval "${command/-v iogrid:/-v \"$work/typed:/run/secrets/iogrid-pair-code:ro\" -v iogrid-other:}"
    well "With a file"
    [ "$(number)" != "$first" ] || fail "it is the same computer"
    if docker inspect iogrid | grep -F "$(cat typed)"; then fail "everybody sees the code"; fi
    docker rm -f iogrid
    docker volume rm iogrid-other

    if [ "$engine" = docker ] && docker compose version; then
        step "Compose"
        printf 'services:\n  iogrid:\n    extra_hosts: ["%s:%s"]\n    volumes: ["%s:%s:ro"]\n    environment:\n' \
            "$name" "$host" "$work/ca.crt" "$roots" >trial.yaml
        printf '      %s\n' "IOGRID_COORDINATOR_URL: https://$name:$tls" "IOGRID_VPN_SVC_URL: http://$name:$vpn" \
            "IOGRID_TEST_CA: $roots" >>trial.yaml
        docker compose -f "$installer/container/compose.yaml" -f trial.yaml up -d
        well "With compose"
        [ "$(number)" = "$first" ] || fail "with compose it is another computer"
        rights "$net_admin"
    fi

    step "Away again"
    away
}

# ------------------------------------------------------------------ new versions
order() { # <version>
    service --json "{\"by\":\"$owner\",\"reason\":\"a test\",\"version\":\"$1\",\"what\":\"A test.\",\"way\":\"self\",\"machines\":[\"$(number)\"]}" \
        "http://$host:$api/internal/v1/programs/orders" || fail "the order for $1"
    echo
}
we_read() { # <minutes> <state> <version>: what our service knows of it
    for _ in $(seq $(($1 * 12))); do
        if service "http://$host:$api/internal/v1/programs?owner=$owner" >read.json &&
            jq -e --arg id "$(number)" --arg state "$2" --arg version "$3" \
                '.machines[] | select(.provider_id == $id) | .state == $state and .version == $version' read.json >/dev/null; then
            return 0
        fi
        sleep 5
    done
    fail "we do not read that it is $2 with $3: $(cat read.json)"
}

updates() {
    step "The versions of this trial"
    local bad new old
    read -r bad new <<<"$(cd "$kit/www" && printf '%s\n' v* | sort -V | tr -d v | xargs)"
    load "$kit/updates"
    eval "$(the_command)"
    sleep 5
    pair
    well "After the code"
    old=$(version)
    local first
    first=$(number)
    we_read 2 current "$old"

    step "$bad does not start, and $old runs again"
    order "$bad"
    we_read 15 failed "$old"
    well "After a version that does not start"
    iogridd status

    step "$new comes by itself"
    order "$new"
    we_read 10 current "$new"
    well "After the new version"
    iogridd status
    [ "$(number)" = "$first" ] || fail "it is another computer now"
    rights "$net_admin"
    phone "With the new version"

    step "It stays in a new container"
    docker rm -f iogrid
    eval "$(the_command)"
    well "In a new container"
    [ "$(version) $(number)" = "$new $first" ] || fail "it runs $(version) as $(number)"

    step "A program in the volume that is not ours does not start"
    # It lies there once it has proved itself.
    local its=iogrid:/var/lib/iogrid/update/kept/$new/iogridd looks=0
    until docker cp "$its" - >/dev/null 2>&1; do
        [ $((looks += 1)) -lt 60 ] || fail "$new is not kept"
        sleep 5
    done
    docker stop iogrid
    docker cp "$kit/stand-in" "$its"
    docker start iogrid
    well "With another program in the volume"
    docker logs iogrid 2>&1 | grep "$new in the volume does not start" || fail "it does not say so"
    # The order stands, so it is fetched anew.
    for _ in $(seq 120); do
        [ "$(version)" != "$new" ] || break
        sleep 5
    done
    [ "$(version)" = "$new" ] || fail "$new does not come anew"
    docker rm -f iogrid
    docker volume rm iogrid
}

case "$what" in
    all)
        way
        updates
        ;;
    way | updates) "$what" ;;
    *) echo "way or updates, not $what" >&2; exit 2 ;;
esac
echo
echo "all of it passed, with $(docker --version)"
