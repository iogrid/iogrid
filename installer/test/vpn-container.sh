#!/usr/bin/env bash
# All of the life of the VPN as a container (docs/adr/0037), in a real Docker or a real Podman, with the commands of
# installer/README.md, against the live VPN. It needs a machine where nothing is called vpn yet, and uses less than 100 MB.
#
#   vpn-container.sh <docker|podman> <folder> [way|updates]
#
# The folder is the one of vpn-container-kit.sh, with the image of the release in it.
#   way      from the file to the last trace of it, with a container beside it that asks all the time
#   updates  a new version comes by itself, one that does not start goes again
# Without a word both. Podman runs as whoever starts this, root or a person. As root it also cuts the line of the tunnel.
# NAMES_LOG is the log of a name server that this machine asks, where it has one: nothing of the containers may be in it.
# Needed: curl, jq, python3, ip, and for root iptables. The containers have to reach the internet: Docker keeps that from
# Podman as root while it runs (stop it, and iptables -P FORWARD ACCEPT).
set -euo pipefail

engine=$1
kit=$(realpath "$2")
what=${3:-all}
installer=$(cd "$(dirname "$0")/.." && pwd)
image=$(cat "$installer/container/name")-vpn
tools=localhost/vpn-tools
host=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
if [ "$engine" = docker ] || [ "$(id -u)" = 0 ]; then near=$host; else near=host.containers.internal; fi
# It says which address asked.
page=www.cloudflare.com/cdn-cgi/trace
# Nobody here asks this one but the container beside the VPN.
elsewhere=9.9.9.9
word=past$RANDOM$RANDOM

# What the trial needs comes before the options of the command, so those win.
trial=()
docker() {
    if [ "$1" = run ]; then set -- run "${trial[@]}" "${@:2}"; fi
    command "$engine" "$@"
}
for it in "container vpn" "container vpn-other" "container vpn-watch" "network vpn-names" "volume iogrid-vpn" "image $image"; do
    read -r kind which <<<"$it"
    if docker "$kind" inspect "$which" >/dev/null 2>&1; then
        echo "There is a $kind $which here already, and this trial would take it away" >&2
        exit 1
    fi
done

work=$(mktemp -d)
mend() { while iptables -D FORWARD -p udp -j DROP; do :; done; }
clean() {
    jobs -p | xargs -r kill || true
    [ "$(id -u)" != 0 ] || mend || true
    # One by one: Podman 4.9 takes none of them away when one is not there, and says nothing.
    for it in vpn-other vpn-watch vpn-tools vpn; do docker rm -f "$it" || true; done
    docker volume rm iogrid-vpn || true
    docker network rm vpn-names || true
    docker rmi -f "$image" "$tools" || true
    rm -rf "$work"
}
trap 'clean >/dev/null 2>&1' EXIT
step() { printf '\n=== %s %s\n' "$(date +%H:%M:%S)" "$*"; }
hidden() { sed "s/$home/<this machine>/g"; }
fail() {
    printf 'FAIL: %s\n' "$*" | hidden >&2
    { docker logs vpn; vpn status; docker logs --tail 5 vpn-other; } 2>&1 | hidden >&2 || true
    exit 1
}
home=$(curl -4 -fsS "https://$page" | sed -n 's/^ip=//p')
[ -n "$home" ] || { echo "this machine has no internet" >&2; exit 1; }
cd "$work"
mkdir www
echo "the home network" >www/home
web=$(python3 -c "import socket; print(socket.create_server(('$host', 0)).getsockname()[1])")
python3 -m http.server "$web" --bind "$host" --directory www >web.log 2>&1 &

# ------------------------------------------------------------------ what each step asks
the_command() { sed -n '/^docker run -d --name vpn /,/[^\\]$/p' "$installer/README.md"; }
guide() { # <command>, as it stands there. my-app is each container that uses the network of the VPN
    grep -F -- "\`$1\`" "$installer/README.md" >/dev/null || fail "the guide does not say: $1"
    eval "${1//my-app/vpn-other vpn-watch}" || fail "this does not work: $1"
}
vpn() { docker exec -i vpn iogrid-vpn "$@"; }
load() { (cd "$1" && sha256sum -c iogrid-vpn-container-*.tar.gz.sha256 && docker load -i iogrid-vpn-container-*.tar.gz); }
well() { # <when>
    for _ in $(seq 90); do
        if vpn container --check >check.txt 2>&1; then return 0; fi
        sleep 2
    done
    fail "$1 it is not well: $(cat check.txt)"
}
field() { vpn status --json | jq -r ".$1"; }

# Asks for its own address, for an address that nobody else here asks, and for names, each half second.
# shellcheck disable=SC2016 # that is for the container
asking='while :; do
    i=$((i + 1))
    (wget -T 3 -qO /dev/null "http://$1/"; nslookup -type=a "$2-$i.example.org" "$1"; nslookup -type=a "$2-$i.example.org") >/dev/null 2>&1 &
    echo "$(date +%s) $(wget -T 5 -qO- "http://$3" 2>/dev/null | sed -n "s/^ip=//p; s/^loc=//p" | xargs)"
    sleep 0.5
done'
# What leaves the container beside the tunnel, on its card, which Podman does not always call eth0. The line has to be there before
# it can be seen.
# shellcheck disable=SC2016 # that is for the container
watching=(sh -c 'exec look -Z root -nn -l -i "$(awk "\$2 == 0 {print \$1; exit}" /proc/net/route)" "$1"' - "host $elsewhere or port 53")
gone() {
    guide 'docker rm -f my-app'
    guide 'docker rm -f vpn'
}
with_it() { # the two beside the VPN
    command "$engine" run -d --name vpn-watch --network container:vpn --cap-add NET_RAW "$tools" "${watching[@]}" >/dev/null
    command "$engine" run -d --name vpn-other --network container:vpn --cap-drop NET_RAW "$tools" sh -c "$asking" - "$elsewhere" "$word" "$page" >/dev/null
}
nothing_past() { # <when>: also not in the moments before
    local said
    docker logs vpn-watch >seen.txt 2>&1
    grep -F "listening on" seen.txt | grep -v iogrid-vpn >/dev/null || fail "$1 nobody has watched: $(cat seen.txt)"
    if grep -E "$elsewhere|$word" seen.txt; then fail "$1 something has gone past the tunnel"; fi
    docker logs vpn-other >other.txt 2>&1
    if grep -F " $home" other.txt >/dev/null; then fail "$1 the container beside it has come out at home"; fi
    if [ -n "${NAMES_LOG:-}" ] && grep "$word" "$NAMES_LOG"; then fail "$1 this machine was asked for a name"; fi
    said=$(awk 'NF == 3 {yes++} NF == 1 {no++} END {printf "%d answers from there, %d times nothing", yes, no}' other.txt)
    echo "nothing has gone past the tunnel: $said"
}
comes_out_in() { # <country> <when>
    local begun
    begun=$(docker exec vpn-other date +%s)
    for _ in $(seq 60); do
        if docker logs --tail 3 vpn-other 2>/dev/null | awk -v t="$begun" -v c="$1" '$1 >= t && $3 == c {ok = 1} END {exit !ok}'; then
            echo "the container beside it is in $1"
            return 0
        fi
        sleep 2
    done
    fail "$2 the container beside it does not come out in $1: $(docker logs --tail 3 vpn-other)"
}
closed() { # <when>: what it asks from now on gets no answer
    local begun
    begun=$(docker exec vpn-other date +%s)
    sleep 15
    docker logs vpn-other 2>/dev/null | awk -v t="$begun" '$1 > t' >since.txt
    [ -s since.txt ] || fail "$1 the container beside it does not ask"
    if awk 'NF > 1' since.txt | grep .; then fail "$1 the container beside it still gets answers"; fi
    if docker exec vpn-other wget -T 5 -qO- "http://$elsewhere/"; then fail "$1 it reaches $elsewhere"; fi
    if docker exec vpn-other nslookup -type=a iogrid.org; then fail "$1 it gets a name"; fi
    at_home "$1"
}
at_home() { # <when>
    [ "$(docker exec vpn-other wget -T 10 -qO- "http://$near:$web/home")" = "the home network" ] || fail "$1 it does not reach the home network"
}
rights() { # nobody in it is root, and nobody gets more than NET_ADMIN
    local first process it
    first=$(docker inspect -f '{{.State.Pid}}' vpn)
    for process in "$first" $(cat /proc/"$first"/task/*/children); do
        it=$(awk '/^(Uid|CapEff|CapBnd):/ { printf "%s ", $2 }' "/proc/$process/status") || continue
        echo "process $process: $it"
        [[ "$it" == [1-9]*" 0000000000001000 0000000000001000 " ]] || fail "its rights are not NET_ADMIN alone"
    done
}
refuses() { # <what it says> <options>...
    local words=$1
    shift
    if command "$engine" run --rm --read-only --cap-drop ALL "$@" "$image" >said.txt 2>&1; then fail "it runs with $*"; fi
    grep -F -- "$words" said.txt || fail "with $* it says: $(cat said.txt)"
}
ends_cleanly() {
    local begun
    begun=$(date +%s)
    docker stop vpn
    [ $(($(date +%s) - begun)) -lt 10 ] || fail "it does not end by itself"
    [ "$(docker inspect -f '{{.State.ExitCode}}' vpn)" = 0 ] || fail "it ends with an error"
}
away() {
    guide 'docker rm -f my-app'
    guide 'docker rm -f vpn && docker volume rm iogrid-vpn && docker rmi localhost/iogrid-vpn'
    if { docker container ls -a && docker volume ls && docker image ls -a; } | grep iogrid; then fail "that is still there"; fi
}

step "A container beside it, and the look at what leaves"
# tcpdump under another name: AppArmor on Ubuntu has rules for this one, and with them a person's Podman cannot end it.
docker run --name vpn-tools docker.io/library/alpine:3.25 sh -c 'apk add -q tcpdump busybox-extras && mv /usr/bin/tcpdump /usr/bin/look' ||
    fail "no container of $engine reaches the internet here"
docker commit vpn-tools "$tools" >/dev/null
docker rm vpn-tools >/dev/null
docker run --rm --cap-add NET_RAW "$tools" sh -c '"$@" & sleep 5; '"nslookup -type=a $word-0.example.org $elsewhere >/dev/null; sleep 5; kill \$!" - \
    "${watching[@]}" >seen.txt 2>&1 || true
grep "$word-0" seen.txt || fail "the look does not see what goes out: $(cat seen.txt)"
if [ -n "${NAMES_LOG:-}" ]; then
    # In a network that somebody made, as Compose does, the engine itself asks for the containers.
    docker network create vpn-names >/dev/null
    docker run --rm --network vpn-names "$tools" nslookup -type=a "before$word.example.org" >/dev/null || true
    docker network rm vpn-names >/dev/null
    grep "before$word" "$NAMES_LOG" || fail "this machine is not asked for names without the VPN, so its log proves nothing"
    : >"$NAMES_LOG"
fi
word=x$word # from here on

way() {
    step "The file of the release"
    load "$kit"

    step "What it cannot do, it says"
    local may=(--cap-add NET_ADMIN --device /dev/net/tun)
    refuses "--cap-add NET_ADMIN" --device /dev/net/tun
    refuses "--device /dev/net/tun" --cap-add NET_ADMIN
    refuses "--network host" "${may[@]}" --network host
    refuses "-v iogrid-vpn:/var/lib/iogrid-vpn" "${may[@]}"
    refuses "take IOGRID_VPN_MONTH out" "${may[@]}" -v /var/lib/iogrid-vpn -e IOGRID_VPN_MONTH=x
    refuses "a country of two letters" "${may[@]}" -v /var/lib/iogrid-vpn -e IOGRID_VPN_PLACE=Germany

    step "It starts with the command, and nothing gets out before it is on"
    local normal=("${trial[@]}")
    trial+=(-p 18080:8080)
    eval "$(the_command)"
    with_it
    well "With the command"
    vpn status
    comes_out_in DE "With the command"
    nothing_past "With the command"
    rights
    if ip link show iogrid-vpn0 2>/dev/null; then fail "its tunnel is on this machine"; fi
    if [ "$engine" = docker ]; then
        for _ in $(seq 50); do
            [ "$(docker inspect -f '{{.State.Health.Status}}' vpn)" != healthy ] || break
            sleep 2
        done
        [ "$(docker inspect -f '{{.State.Health.Status}}' vpn)" = healthy ] || fail "Docker does not see that it is well"
    else
        docker healthcheck run vpn || fail "Podman does not see that it is well"
    fi

    step "The home network, a port, and names"
    at_home "With the VPN"
    docker exec -d vpn-other httpd -f -p 8080 -h /etc
    sleep 2
    curl -fsS -m 20 "http://$host:18080/alpine-release" || fail "a port of the container beside it does not answer"
    docker exec vpn-other nslookup -type=a iogrid.org >names.txt || fail "no name: $(cat names.txt)"
    if docker exec vpn-other wget -T 5 -qO- "http://[2606:4700:4700::1111]/"; then fail "IPv6 goes somewhere"; fi

    step "Another country"
    guide 'docker exec vpn iogrid-vpn on gb'
    comes_out_in GB "After another country"
    nothing_past "After another country"

    step "Off means: no internet, also after a new start"
    vpn off
    if vpn container --check; then fail "it is well, and it is off"; fi
    closed "After off"
    nothing_past "After off"
    docker restart vpn
    guide 'docker restart my-app'
    sleep 15
    [ "$(field state)" = off ] || fail "after a new start it is $(field state)"
    closed "Off after a new start"
    vpn on
    well "After on"
    comes_out_in GB "After on"
    nothing_past "After on"

    step "Somebody kills its program"
    command "$engine" run --rm --network none --pid container:vpn -u 10001:10001 --cap-drop ALL "$tools" pkill -9 -f "iogrid-vpn serve"
    sleep 3
    well "After its program was killed"
    docker logs vpn 2>&1 | grep "has ended: signal: killed" || fail "nobody has killed it"
    comes_out_in GB "After its program was killed"
    nothing_past "After its program was killed"

    step "Somebody kills the container"
    docker kill vpn
    sleep 5
    nothing_past "After the container was killed"
    docker start vpn
    guide 'docker restart my-app'
    well "After the container was killed"
    comes_out_in GB "After the container was killed"

    if [ "$(id -u)" = 0 ]; then
        step "The line of the tunnel is cut"
        iptables -I FORWARD -p udp -j DROP
        for _ in $(seq 60); do
            [ "$(field state)" = on ] || break
            sleep 2
        done
        vpn status
        [ "$(field state)" != on ] || fail "it does not see that its line is cut"
        closed "Without a line"
        nothing_past "Without a line"
        mend 2>/dev/null
        well "With a line again"
        comes_out_in GB "With a line again"
        nothing_past "With a line again"
    fi

    step "A code that is none, typed and as a file"
    if vpn month <<<XXXX-XXXX >said.txt 2>&1; then fail "it takes any code"; fi
    cat said.txt

    step "It ends cleanly, and with its volume it goes on where it was"
    ends_cleanly
    nothing_past "After it has ended"
    gone
    echo "XXXX-XXXY" >month
    chmod 711 "$work"
    chmod 644 month
    trial=("${normal[@]}" -v "$work/month:/run/secrets/iogrid-vpn-month:ro")
    eval "$(the_command)"
    trial=("${normal[@]}")
    with_it
    well "In a new container"
    comes_out_in GB "In a new container"
    for _ in $(seq 30); do
        ! docker logs vpn 2>&1 | grep "the code in the file:" || break
        sleep 2
    done
    [ "$(field month_reason)" = no_month ] || fail "of the file it says $(field month_reason)"
    nothing_past "In a new container"

    step "With another country in the command it goes there"
    gone
    eval "$(the_command | sed 's/IOGRID_VPN_PLACE=de/IOGRID_VPN_PLACE=us/')"
    with_it
    well "With another command"
    comes_out_in US "With another command"
    nothing_past "With another command"

    if [ "$engine" = docker ] && docker compose version; then
        step "Compose, where Docker itself answers the questions for names"
        gone
        docker compose -f "$installer/container/compose-vpn.yaml" -p vpn up -d
        with_it
        for _ in $(seq 30); do
            ! docker compose -f "$installer/container/compose-vpn.yaml" -p vpn logs example | grep "loc=DE" || break
            sleep 2
        done
        docker compose -f "$installer/container/compose-vpn.yaml" -p vpn logs example | grep "loc=DE" >/dev/null ||
            fail "with compose it is not in Germany: $(docker compose -f "$installer/container/compose-vpn.yaml" -p vpn ps -a)"
        comes_out_in DE "With compose"
        nothing_past "With compose"
        docker exec vpn-other grep -F 127.0.0.11 /etc/resolv.conf || fail "with compose Docker does not answer for names, so this proves nothing"
        vpn off
        closed "With compose and off"
        nothing_past "With compose and off"

        step "Another country in the file of Compose, and nothing else to know"
        guide 'docker rm -f my-app'
        sed 's/IOGRID_VPN_PLACE: de/IOGRID_VPN_PLACE: us/' "$installer/container/compose-vpn.yaml" >compose.yaml
        docker compose -f compose.yaml -p vpn up -d
        for _ in $(seq 30); do
            ! docker compose -f compose.yaml -p vpn logs example | grep "loc=US" || break
            sleep 2
        done
        docker compose -f compose.yaml -p vpn logs example | grep "loc=US" >/dev/null || fail "its container is not in the US"
        docker compose -f compose.yaml -p vpn down -v
        load "$kit" >/dev/null
        eval "$(the_command)"
        with_it
    fi

    step "Away again"
    away
}

# ------------------------------------------------------------------ new versions
version() { field version; }
start() { # with the releases of this trial instead of ours
    eval "$(the_command) container --releases http://$near:$web --first ${1:-20s}"
    with_it
    well "With the releases of this trial"
}

updates() {
    step "The versions of this trial"
    local bad new old its looks=0
    read -r bad new <<<"$(cd "$kit/www" && printf '%s\n' v* | sort -V | tr -d v | xargs)"
    cp -r "$kit"/www/v* www/
    ln -sfn "v$bad" www/latest
    load "$kit/updates"
    start
    old=$(version)
    comes_out_in DE "With $old"

    step "$bad does not start, and $old runs again"
    for _ in $(seq 60); do
        ! docker logs vpn 2>&1 | grep "$bad does not work here, so $old goes on" || break
        sleep 3
    done
    docker logs vpn 2>&1 | grep "$bad does not work here" >/dev/null || fail "$bad is not refused"
    [ "$(version)" = "$old" ] || fail "it runs $(version)"
    well "After a version that does not start"
    comes_out_in DE "After a version that does not start"
    nothing_past "After a version that does not start"

    step "$new comes by itself, and the container beside it keeps its network"
    ln -sfn "v$new" www/latest
    gone
    start
    for _ in $(seq 60); do
        [ "$(version)" != "$new" ] || break
        sleep 3
    done
    [ "$(version)" = "$new" ] || fail "it runs $(version)"
    well "After the new version"
    comes_out_in DE "After the new version"
    nothing_past "After the new version"
    rights

    step "It stays in a new container"
    until docker logs vpn 2>&1 | grep "new version: $new"; do
        [ $((looks += 1)) -lt 30 ] || fail "$new has not proved itself"
        sleep 2
    done
    gone
    start 1h
    [ "$(version)" = "$new" ] || fail "it runs $(version)"

    step "A program in the volume that is not ours does not start"
    its=vpn:/var/lib/iogrid-vpn/update/$new/iogrid-vpn
    docker stop vpn
    cp "$kit/www/v$bad"/iogrid-vpn-linux-* iogrid-vpn
    chmod 755 iogrid-vpn
    docker cp iogrid-vpn "$its"
    docker start vpn
    guide 'docker restart my-app'
    well "With another program in the volume"
    docker logs vpn 2>&1 | grep "$new in the volume does not start" || fail "it does not say so"
    [ "$(version)" = "$old" ] || fail "it runs $(version)"
    nothing_past "With another program in the volume"
    away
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
