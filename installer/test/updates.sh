#!/usr/bin/env bash
# New versions come by themselves to a Linux with systemd (docs/adr/0029): the real install.sh, the
# real program, its job of root, the real providers-svc with our orders, on a Debian of its own
# (QEMU), so nothing changes on this machine and no root is needed.
#
# - A version that does not start goes, and one that starts and does not answer goes too.
# - The power goes off in the middle of the change: the old version runs again, and the next try
#   brings the new one.
# - The same for a service of the system.
#
#   updates.sh <providers-svc file> <edge file> <key> <iogridd> <iogridd> <iogridd>
#
# The programs are three versions for linux-musl-arm64, the oldest first, with a higher last number
# each time and two numbers free after the first. They are built for this test, with a key of its own:
#
#   openssl genpkey -algorithm ed25519 -out key.pem
#   IOGRID_UPDATE_KEY=$(openssl pkey -in key.pem -pubout -outform DER | tail -c 32 | base64) \
#       cargo build --bin iogridd --features update-kit --target aarch64-unknown-linux-musl
#
# The edge is edge.go. Needed as well: qemu-system-aarch64 with its firmware, mtools, openssl, curl,
# jq, python3 and the internet. The machine is emulated in software; all of it takes about an hour.
set -euo pipefail
umask 022

providers_svc=$(realpath "$1")
edge=$(realpath "$2")
key=$(realpath "$3")
first=$(realpath "$4")
second=$(realpath "$5")
third=$(realpath "$6")
here=$(cd "$(dirname "$0")" && pwd)
firmware=${QEMU_EFI_AARCH64:-/usr/share/qemu-efi-aarch64/QEMU_EFI.fd}

debian=https://cloud.debian.org/images/cloud/trixie/20261217-2695/debian-13-genericcloud-arm64-20261217-2695.tar.xz
debian_sum=01c43b2d68fdf077706b2bb8fff92a47937314d2f862cecfd1d7eab9cba7fe40d58c2bcc80cbe04bb77c2d0876b6448cc5ba23384ea2749af40c1b632c1ef094

# This machine, as the one of the test sees it.
host=10.0.2.2
name=api.iogrid.test
service_token=only-for-this-test
owner=00000000-0000-0000-0000-0000000e2e00

work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT
step() { printf '\n=== %s %s\n' "$(date +%H:%M)" "$*"; }
fail() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}
version_of() { # the program is for another machine, so its name says it
    local version=${1##*-}
    [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "$1: its name has to end with - and its version"
    echo "$version"
}
old=$(version_of "$first")
new=$(version_of "$second")
newest=$(version_of "$third")
crashes=${old%.*}.$((${old##*.} + 1))
silent=${old%.*}.$((${old##*.} + 2))

# ------------------------------------------------------------------ the versions
www=$work/www
mkdir -p "$www/latest"
cp "$here/../install.sh" "$www/install"
cp "$first" "$www/latest/iogridd-linux-arm64" # it needs no C library, so it is right for Debian too
(cd "$www/latest" && sha256sum iogridd-linux-arm64 >iogridd-linux-arm64.sha256)
# release <version> <program>: with our list and our signature. The package for Macs is what
# providers-svc looks for.
release() {
    mkdir -p "$www/v$1"
    cp "$2" "$www/v$1/iogridd-linux-musl-arm64"
    : >"$www/v$1/iogrid.pkg"
    bash "$here/../list.sh" "$1" "$www/v$1" >"$www/v$1/iogridd.json"
    openssl pkeyutl -sign -rawin -inkey "$key" -in "$www/v$1/iogridd.json" | base64 -w 0 >"$www/v$1/iogridd.json.sig"
}
# bad <version> <what it does as the service> <exit code of status>
bad() {
    cat >"$work/bad" <<EOF
#!/bin/bash
case "\$1" in
    version) echo "iogridd $1 (test)" ;;
    installer) sed '1,/^# the installer:\$/d' "\$0" ;;
    update-host) [ "\$2" = --can ] ;;
    status) exit $3 ;;
    run) $2 ;;
    *) exit 1 ;;
esac
exit
# the installer:
EOF
    cat "$here/../install.sh" >>"$work/bad"
    release "$1" "$work/bad"
}
bad "$crashes" "echo 'it does not start'; exit 1" 1
bad "$silent" "exec sleep infinity" 0
release "$new" "$second"
release "$newest" "$third"

# ------------------------------------------------------------------ servers
cd "$work"
printf '[req]\ndistinguished_name=dn\nprompt=no\n[dn]\nCN=%s\n' "$name" >tls.conf
tls() { openssl req -x509 -config tls.conf -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 "$@" 2>/dev/null; }
tls -subj "/CN=of this test" -addext basicConstraints=critical,CA:TRUE -keyout ca.key -out www/ca.crt
tls -CA www/ca.crt -CAkey ca.key -addext "subjectAltName=DNS:$name" -addext basicConstraints=critical,CA:FALSE -keyout edge.key -out edge.crt
read -r web api tls <<<"$(python3 -c "import socket; all = [socket.create_server(('127.0.0.1', 0)) for _ in 'abc']; print(*[s.getsockname()[1] for s in all])")"
python3 -m http.server "$web" --bind 127.0.0.1 --directory "$www" >www.log 2>&1 &
LISTEN_ADDR=127.0.0.1:$api IOGRID_SERVICE_TOKEN=$service_token PROGRAM_RELEASES=http://127.0.0.1:$web/v "$providers_svc" >providers.log 2>&1 &
EDGE_CERT=edge.crt EDGE_KEY=edge.key "$edge" "127.0.0.1:$tls" "http://127.0.0.1:$api" http://127.0.0.1:9 >edge.log 2>&1 &
for url in "http://127.0.0.1:$web/install" "http://127.0.0.1:$api/readyz"; do
    curl -fs --retry 30 --retry-delay 1 --retry-connrefused -o /dev/null "$url" || fail "$url does not answer: $(cat ./*.log)"
done
# Nobody who asks for a machine is let in without its credential.
said=$(curl -s --retry 30 --retry-delay 1 --retry-connrefused --cacert www/ca.crt --resolve "$name:$tls:127.0.0.1" -o /dev/null -w '%{http_code}' \
    --json '{}' "https://$name:$tls/api/v1/providers/00000000-0000-0000-0000-000000000000/program") || fail "the edge does not answer: $(cat edge.log)"
[ "$said" = 401 ] || fail "the edge says $said"
code() {
    curl -fsS -H "Authorization: Bearer $service_token" --json "{\"owner_user_id\":{\"value\":\"$owner\"}}" \
        "http://127.0.0.1:$api/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken" | jq -er .pairingToken
}

# ------------------------------------------------------------------ the machine
curl -fsSL --retry 3 -o debian.tar.xz "$debian"
sha512sum --quiet -c <<<"$debian_sum  debian.tar.xz"
mkdir image
tar -xJf debian.tar.xz -C image
mv image/*.raw disk
rm -r debian.tar.xz image
truncate -s 6G disk

# At each start it fetches one script from here, runs it, and switches itself off.
echo "instance-id: updates" >meta-data
cat >user-data <<EOF
#cloud-config
write_files:
  - path: /etc/systemd/system/walk.service
    content: |
      [Unit]
      Wants=network-online.target
      After=network-online.target
      [Service]
      ExecStart=/usr/local/sbin/walk
      [Install]
      WantedBy=multi-user.target
  - path: /usr/local/sbin/walk
    permissions: "0755"
    content: |
      #!/bin/bash
      {
          curl -fsS --retry 30 --retry-delay 2 --retry-connrefused http://$host:$web/step -o /run/step && bash /run/step
          echo "END OF STEP \$?"
      } >/dev/ttyAMA0 2>&1 </dev/null
      systemctl poweroff
runcmd:
  # The login there would take the line away from the walk, and whoever writes on it then fails.
  - systemctl mask serial-getty@ttyAMA0.service
  - touch /etc/cloud/cloud-init.disabled
  - systemctl enable walk.service
  - systemctl start --no-block walk.service
EOF
mformat -C -i seed -v CIDATA -f 1440 ::
mcopy -i seed user-data meta-data ::

machine() { # <name> <what it says last>: runs the script <name>.sh in it, and waits until it is off
    local name=$1 last=$2
    cat look.sh "$name.sh" >www/step
    timeout 5400 qemu-system-aarch64 -machine virt -cpu cortex-a72 -accel tcg,thread=multi -smp 4 -m 1536 -bios "$firmware" \
        -display none -monitor none -serial "file:$name.log" -no-reboot \
        -drive if=none,id=disk,format=raw,file=disk -device virtio-blk-pci,drive=disk,bootindex=0 \
        -drive if=none,id=seed,format=raw,file=seed,readonly=on -device virtio-blk-pci,drive=seed \
        -netdev user,id=net -device virtio-net-pci,netdev=net,romfile= </dev/null \
        || fail "$name: the machine did not switch itself off: $(tail -n 80 "$name.log")"
    # The machine has said its lines on a serial line, among those of the system.
    tr -d '\r' <"$name.log" >"$name.txt"
    sed -n '/BEGIN OF STEP/,/END OF STEP/s/^/  | /p' "$name.txt"
    grep -q "^$last" "$name.txt" || fail "$name: $(tail -n 80 "$name.txt")"
}

cat >look.sh <<EOF
echo BEGIN OF STEP
job=/usr/local/lib/iogrid-update/job said=/usr/local/lib/iogrid-update/update.json
program=/usr/local/bin/iogridd updater=/usr/local/bin/iogrid-update
if id iogrid >/dev/null 2>&1; then state=/var/lib/iogrid; else state=~debian/.iogrid; fi
fail() {
    echo "FAIL: \$*"
    date
    cat "\$said"
    ls -la \$job /usr/local/bin
    journalctl -b --no-pager -u iogrid-update.service | tail -n 40
    journalctl -b --no-pager _SYSTEMD_UNIT=iogridd.service + _SYSTEMD_USER_UNIT=iogridd.service | grep -v WorkloadDispatch | tail -n 20 | cut -c1-400
    exit 1
}
status() { if [ \$state = /var/lib/iogrid ]; then IOGRID_STATE_DIR=\$state runuser -u iogrid -- \$program status; else runuser -u debian -- \$program status; fi; }
runs() { [ "\$("\$program" version | cut -d ' ' -f 2)" = "\$1" ] && status >/run/status 2>&1; }
# The program of the service, and not only the file.
process() { pgrep -x iogridd | while read -r pid; do [ ! "/proc/\$pid/exe" -ef "\$program" ] || echo "\$pid"; done; }
up() { # <version> <minutes> <what>
    for i in \$(seq \$((\$2 * 12))); do
        if runs "\$1" && [ -n "\$(process)" ]; then return 0; fi
        sleep 5
    done
    cat /run/status
    fail "\$3: \$1 does not run"
}
says() { # <minutes> <version> <word> <what>
    for i in \$(seq \$((\$1 * 12))); do
        if grep -qs "\"version\":\"\$2\",\"step\":\"\$3\"" \$said; then
            cat \$said; echo
            return 0
        fi
        sleep 5
    done
    fail "\$4: it does not say \$3"
}
number() { sed -n 's/^provider_id = "\\(.*\\)"/\\1/p' \$state/config.toml; }
service() { curl -fsS -H "Authorization: Bearer $service_token" "\$@"; }
# What we want on this machine. It comes without a word of its owner.
order() {
    service --json "{\"by\":\"$owner\",\"reason\":\"a test\",\"version\":\"\$1\",\"what\":\"A test.\",\"way\":\"self\",\"machines\":[\"\$(number)\"]}" \
        http://$host:$api/internal/v1/programs/orders || fail "the order for \$1"
    echo
}
we_read() { # <state> <version>: what our service knows of it
    for i in \$(seq 30); do
        service "http://$host:$api/internal/v1/programs?owner=$owner" >/run/we-read
        if python3 -c 'import json, sys; it = [m for m in json.load(open("/run/we-read"))["machines"] if m["provider_id"] == sys.argv[1]][0]; sys.exit((it["state"], it["version"]) != tuple(sys.argv[2:]) or not it["can"])' "\$(number)" "\$@"; then return 0; fi
        sleep 5
    done
    cat /run/we-read
    fail "we do not read that it is \$*"
}
quiet() { # <what>: nothing is left of a change
    for i in \$(seq 24); do
        if [ ! -e \$job/journal ] && [ "\$(systemctl show -p MainPID --value iogrid-update.service)" = 0 ]; then return 0; fi
        sleep 5
    done
    fail "\$1: the job is still at work"
}
installs() { # <account> <NAME=value>...: as the page says it
    local account=\$1
    shift
    curl -fsS http://$host:$web/install | runuser -u "\$account" -- env "HOME=\$(getent passwd "\$account" | cut -d : -f 6)" IOGRID_RELEASE_URL=http://$host:$web \
        IOGRID_COORDINATOR_URL=https://$name:$tls "\$@" sh || fail "the command: \$?"
}
EOF

step "A new Debian, and the one command: $old"
cat >first.sh <<EOF
echo "$host $name" >>/etc/hosts
curl -fsS http://$host:$web/ca.crt -o /usr/local/share/ca-certificates/test.crt
update-ca-certificates >/dev/null
# Where the versions of this test are, for the job of root, and the certificate for iogridd.
mkdir -p /etc/systemd/system/iogrid-update.service.d /etc/systemd/{system,user}/iogridd.service.d
printf '[Service]\nEnvironment=%s\nEnvironment=%s\n' IOGRID_KIT_RELEASES=http://$host:$web \
    IOGRID_KIT_SERVICE=https://$name:$tls/api/v1/providers/00000000-0000-0000-0000-000000000000/program >/etc/systemd/system/iogrid-update.service.d/test.conf
printf '[Service]\nEnvironment=IOGRID_TEST_CA=/usr/local/share/ca-certificates/test.crt\n' | tee /etc/systemd/{system,user}/iogridd.service.d/test.conf
installs debian IOGRID_PAIR_CODE=$(code)
up $old 2 "after the installation"
systemctl is-active iogrid-update.path iogrid-update.timer || fail "nothing starts the job of root"
[ \$updater -ef \$program ] || fail "the job is another program"
we_read current $old
number >/root/number

order $crashes
says 15 $crashes failed "a version that does not start"
up $old 2 "after a version that does not start"
quiet "after a version that does not start"
we_read failed $old
status

order $silent
says 25 $silent failed "a version that does not answer"
up $old 2 "after a version that does not answer"
quiet "after a version that does not answer"
[ "\$(\$updater version)" = "\$(\$program version)" ] || fail "the job is another program"
we_read failed $old
status
EOF
machine first "END OF STEP 0"

step "The power goes off while $new is put in"
cat >cut.sh <<EOF
up $old 5 "after a start"
before=\$(stat -c %i \$program)
order $new
for i in \$(seq 9000); do
    if [ -e \$job/journal ] && [ -e \$program ] && [ "\$(stat -c %i \$program)" != "\$before" ]; then
        echo "CUT: \$(cat \$job/journal), and the program in its place is \$(\$program version)"
        sleep 1
        echo b >/proc/sysrq-trigger
    fi
    sleep 0.1
done
fail "it does not begin"
EOF
machine cut "CUT: "

step "The old version runs again, and then the new one comes"
cat >after.sh <<EOF
says 20 $new later "after the cut"
up $old 5 "after the cut"
quiet "after the cut"
[ "\$(number)" = "\$(cat /root/number)" ] || fail "it is another machine now"
status
# It waits ten minutes before the next try.
touch -d "1 hour ago" \$said
says 25 $new done "the second try"
up $new 2 "the second try"
quiet "the second try"
[ "\$(\$updater version)" = "\$(\$program version)" ] || fail "the old version does the job still"
[ "\$(number)" = "\$(cat /root/number)" ] || fail "it is another machine now"
we_read current $new
status
ls -la /usr/local/bin \$job

echo "--- a service of the system"
runuser -u debian -- \$program uninstall || fail "uninstall"
\$program uninstall || fail "the part of root of uninstall"
for left in /etc/systemd/system/iogrid-update.{path,timer,service} /usr/local/lib/iogrid-update \$updater; do
    [ ! -e "\$left" ] || fail "\$left is still there"
done
installs root IOGRID_PAIR_CODE=$(code)
state=/var/lib/iogrid
up $old 2 "a service of the system"
[ "\$(ps -o user= -p "\$(process)")" = iogrid ] || fail "it runs in another account"
order $newest
says 25 $newest done "a service of the system"
up $newest 2 "a service of the system"
[ "\$(ps -o user= -p "\$(process)")" = iogrid ] || fail "it runs in another account"
quiet "a service of the system"
we_read current $newest
status
EOF
machine after "END OF STEP 0"

echo
echo "all of it passed"
