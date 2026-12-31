#!/usr/bin/env bash
# The whole way on this machine, as a person goes it: the real install.sh out of
# a pipe, the real program, the real providers-svc, a code from it, the service.
#
#   e2e.sh <iogridd file> <providers-svc file> <iogridd file of release 0.1.3>
#          <install.sh of release 0.1.3>
#
# It installs the program and removes it again, with ~/.iogrid. Run it only on a
# machine that can be thrown away; CI does (installer-ci.yml). On Linux with root it
# also turns the machine into a VPN exit. linux-service.sh and mac-service.sh look at more of
# what install.sh does, with stand-ins.
set -euo pipefail

iogridd=$(realpath "$1")
providers_svc=$(realpath "$2")
older=$(realpath "$3")
older_installer=$(realpath "$4")
here=$(cd "$(dirname "$0")" && pwd)

case "$(uname -s)" in
    Darwin) os=darwin program=${IOGRID_BIN_DIR:-/usr/local/iogrid}/iogridd ;;
    Linux) os=linux program=${IOGRID_BIN_DIR:-/usr/local/bin}/iogridd ;;
esac
case "$(uname -m)" in
    arm64 | aarch64) arch=arm64 ;;
    *) arch=amd64 ;;
esac
file=iogridd-$os-$arch
state=$HOME/.iogrid
label=org.iogrid.daemon
XDG_RUNTIME_DIR=/run/user/$(id -u)
export XDG_RUNTIME_DIR

coordinator=http://127.0.0.1:18080
downloads=http://127.0.0.1:18090
service_token=only-for-this-test
owner=00000000-0000-0000-0000-0000000e2e00
other_owner=00000000-0000-0000-0000-0000000e2e01

if [ "$os" = darwin ]; then
    # A service of the system with an account of its own, which also has to look into
    # the folder of this test.
    state=/private/var/iogrid
    domain=system
    public="/Library/Application Support/iogrid"
    tools=$(sed -n 's/^TOOLS=//p' "$here/../install.sh")
    copies=/private/var/root
    work=$(mktemp -d /private/tmp/iogrid-e2e.XXXXXX)
    chmod 755 "$work"
    cp "$iogridd" "$work/iogridd"
    iogridd=$work/iogridd
else
    work=$(mktemp -d)
    copies=/root
fi
trap 'kill $(jobs -p) 2>/dev/null || true; sudo rm -rf "$work"' EXIT

step() { printf '\n=== %s\n' "$*"; }
fail() {
    printf 'FAIL: %s\n' "$*" >&2
    [ ! -f "$work/out" ] || sed 's/^/  | /' "$work/out" >&2
    exit 1
}
same() { [ "$1" = "$2" ] || fail "$3: expected '$2', got '$1'"; }
# The state folder of a service of the system is closed.
as_state() { if [ "$os" = darwin ]; then sudo "$@"; else "$@"; fi; }
nothing_installed() {
    local path
    if [ -e "$program" ] || [ -e "$state" ]; then fail "$1: something is installed"; fi
    no_copy "$1"
    [ "$os" = darwin ] || return 0
    if id _iogrid >/dev/null 2>&1; then fail "$1: the account is there"; fi
    if dscl . -read /Groups/_iogrid >/dev/null 2>&1; then fail "$1: the group is there"; fi
    for path in "$public" "$tools" /private/var/log/iogrid "/Library/LaunchDaemons/$label.plist" \
        /Library/LaunchDaemons/org.iogrid.vm-host.plist /Library/LaunchDaemons/org.iogrid.tools.plist \
        /Library/LaunchDaemons/org.iogrid.update.plist; do
        [ ! -e "$path" ] || fail "$1: $path is there"
    done
    for name in "$label" org.iogrid.vm-host org.iogrid.tools org.iogrid.update; do
        if launchctl print "system/$name" >/dev/null 2>&1; then fail "$1: $name is loaded"; fi
    done
}
# While it works, the installer keeps what it needs to go back in a folder of root.
no_copy() { if sudo ls "$copies" | grep '^iogrid\.'; then fail "$1: a copy of an identity is there"; fi; }

if [ -e "$HOME/.iogrid" ] || [ -e "$state" ] || [ -e "$program" ]; then
    fail "this machine has iogrid already; the test would remove it"
fi
nothing_installed "before the test, which would remove it"

# ------------------------------------------------------------------ servers
mkdir -p "$work/www/latest"
cp "$here/../install.sh" "$work/www/install"
cp "$older_installer" "$work/www/older"
script=install
# On a Mac it runs nothing from the folders of a person, so also no stand-in of this test.
# Where one is needed, the script is served without that.
sed '/Darwin) OS=darwin/s/ PATH=[^ ]*//' "$here/../install.sh" >"$work/www/with-stand-ins"
! cmp -s "$here/../install.sh" "$work/www/with-stand-ins" || { echo "install.sh sets no PATH on a Mac" >&2; exit 1; }
script_for() { # NAME=value ...
    case "$os $script $*" in
        "darwin install "*PATH=*) echo with-stand-ins ;;
        *) echo "$script" ;;
    esac
}
# What a Mac gets depends on its memory: 7 GB on the one of a pull request, 8 on the one of a release.
# Each of them has to go both ways, so the script is served with 8 and with 16 GB in the place of
# that number, and nothing else is different. The program itself always sees what there is.
if [ "$os" = darwin ]; then
    for memory in 8 16; do
        sed 's/[$](sysctl -n hw[.]memsize)/'"$((memory * 1073741824))/" "$here/../install.sh" >"$work/www/with-$memory-GB"
        if grep -n memsize "$work/www/with-$memory-GB" || cmp -s "$here/../install.sh" "$work/www/with-$memory-GB"; then
            echo "install.sh asks in another way for the memory" >&2
            exit 1
        fi
    done
fi
offer() { # <program file>: what the download server has from now on
    cp "$1" "$work/www/latest/$file"
    (cd "$work/www/latest" && { sha256sum "$file" 2>/dev/null || shasum -a 256 "$file"; } >"$file.sha256")
}
# The server takes its code, but it does not come up.
cat >"$work/broken" <<EOF
#!/bin/sh
case "\$1" in
    version | pair | configure) exec "$iogridd" "\$@" ;;
esac
exit 1
EOF
offer "$iogridd"
python3 -m http.server 18090 --bind 127.0.0.1 --directory "$work/www" >"$work/www.log" 2>&1 &
LISTEN_ADDR=127.0.0.1:18080 IOGRID_SERVICE_TOKEN=$service_token "$providers_svc" >"$work/providers.log" 2>&1 &
for url in "$downloads/install" "$coordinator/readyz"; do
    curl -fsS --retry 30 --retry-delay 1 --retry-connrefused -o /dev/null "$url" || fail "$url does not answer: $(cat "$work"/*.log)"
done

rpc() { # <method> <json>
    curl -fsS -H "Authorization: Bearer $service_token" -H 'Content-Type: application/json' \
        --data "$2" "$coordinator/iogrid.providers.v1.ProviderRegistrationService/$1"
}
code() { # [account]
    rpc IssuePairingToken "{\"owner_user_id\":{\"value\":\"${1:-$owner}\"}}" | jq -er .pairingToken
}
machines_of() { # <account>: the ids of its machines
    rpc ListProviders "{\"owner_user_id\":{\"value\":\"$1\"}}" | jq -r '.providers[]?.id.value'
}
# Every command line and every variable that sudo and the program get, for whoever looks
# for the code there.
mkdir "$work/seen"
cat >"$work/seen/sudo" <<EOF
#!/usr/bin/env bash
{ printf 'sudo %s\n' "\$*"; env; } >>"$work/seen/log"
exec "$(command -v sudo)" "\$@"
EOF
cat >"$work/seen/program" <<EOF
#!/usr/bin/env bash
{ printf 'iogridd %s\n' "\$*"; env; } >>"$work/seen/log"
exec "$iogridd" "\$@"
EOF
: >"$work/seen/log"
chmod 755 "$work/seen/sudo" "$work/seen/program"
chmod 666 "$work/seen/log"

# ------------------------------------------------------------------ helpers
install_with() { # [sudo] NAME=value ...: runs the installer; $rc and $work/out say how it went
    root=()
    if [ "${1:-}" = sudo ]; then root=(sudo) && shift; fi
    rc=0
    curl -fsSL "$downloads/$(script_for "$@")" \
        | ${root[@]+"${root[@]}"} env "IOGRID_RELEASE_URL=$downloads" "IOGRID_COORDINATOR_URL=$coordinator" "$@" sh \
            >"$work/out" 2>&1 || rc=$?
    sed 's/^/  | /' "$work/out"
}
# In a process group of its own, as in a terminal: $group. $work/out has the output.
start_install() { # NAME=value ...
    set -m
    curl -fsSL "$downloads/$(script_for "$@")" | env "IOGRID_RELEASE_URL=$downloads" "$@" sh >"$work/out" 2>&1 &
    installer=$!
    group=$(jobs -p %%)
    set +m
}
wait_install() { # $rc says how it went
    rc=0
    wait "$installer" || rc=$?
    sed 's/^/  | /' "$work/out"
}
hash_of() { { as_state sha256sum "$1" 2>/dev/null || as_state shasum -a 256 "$1"; } | cut -c1-64; }
provider_id() { as_state sed -n 's/^provider_id = "\(.*\)"/\1/p' "$state/config.toml"; }
# Mostly without an option or a variable: the command and the service must use the same
# folder.
is_up() { # [state folder]
    "$program" ${1:+--state-dir "$1"} status >"$work/status" 2>&1
}
wait_up() { # <when> [state folder]
    for _ in $(seq 30); do
        if is_up "${2:-}"; then return 0; fi
        sleep 1
    done
    fail "$1: $(cat "$work/status")"
}
processes() { pgrep -x 'iogridd(-(darwin|linux)-.*)?' | tr '\n' ' ' | sed 's/ $//' || true; }
service_pid() {
    if [ "$os" = darwin ]; then
        launchctl print "$domain/$label" | sed -n 's/^[[:space:]]*pid = //p' | head -n 1
    else
        systemctl --user show -p MainPID --value iogridd
    fi
}
stop_service() {
    if [ "$os" = darwin ]; then sudo launchctl bootout "$domain/$label" || true; else systemctl --user stop iogridd; fi
    nothing_runs
}
nothing_runs() {
    for _ in $(seq 20); do
        [ -n "$(processes)" ] || return 0
        sleep 1
    done
    fail "the program does not stop"
}
# As a person does it: the file of the release, in a folder of its own, with a
# relative path and an open terminal.
by_hand() { # <command...>
    mkdir -p "$work/by hand"
    cp "$iogridd" "$work/by hand/$file"
    (cd "$work/by hand" && exec nohup "$@" </dev/null >"$work/hand.log" 2>&1) &
}
only_the_service() { same "$(processes)" "$(service_pid)" "$1: running programs"; }
# On a Mac: the real ones, from the releases of their maker.
tools_are_right() {
    same "$(stat -f %u:%Sg:%Mp%Lp "$tools/softnet")" 0:_iogrid:4750 "owner and rights of Softnet"
    same "$(stat -f %u:%Mp%Lp "$tools")" 0:0755 "owner and rights of $tools"
    sudo -u _iogrid "$tools/softnet" --version || fail "Softnet does not start in the account of the service"
    same "$("$tools/tart.app/Contents/MacOS/tart" --version)" "$(sed -n 's/^TART=//p' "$here/../install.sh")" "version of Tart"
    codesign --verify --strict "$tools/tart.app" || fail "the signature of Tart"
    if "$tools/softnet" --version 2>/dev/null; then fail "Softnet starts in every account"; fi
}

# ------------------------------------------------------------------ the way
step "No code and not paired: nothing is installed"
install_with
same "$rc" 1 "exit code"
grep -q iogrid.org/onboard "$work/out" || fail "it does not say where to get the command"
nothing_installed "afterwards"

step "No sudo on this machine: nothing is installed, and it says what to do"
mkdir "$work/no-sudo"
tr : '\n' <<<"$PATH" | while read -r folder; do ln -s "$folder"/* "$work/no-sudo/" 2>/dev/null || true; done
rm -f "$work/no-sudo/sudo"
install_with "PATH=$work/no-sudo" IOGRID_BIN_DIR=/usr/sbin "IOGRID_PAIR_CODE=$(code)"
same "$rc" 1 "exit code"
grep -q "there is no sudo here" "$work/out" || fail "it does not say why"
nothing_installed "afterwards"

step "Wrong code: nothing is installed, and it says what the server says"
install_with IOGRID_PAIR_CODE=0123456789abcdef
same "$rc" 4 "exit code"
nothing_installed "afterwards"
grep -q "this code is wrong, was used by another machine or has expired" "$work/out" || fail "it does not say why"

step "The first installation fails: nothing stays, and the code is still good"
offer "$work/broken"
token=$(code)
install_with "IOGRID_PAIR_CODE=$token"
same "$rc" 3 "exit code"
nothing_installed "afterwards"
same "$(processes)" "" "running programs"
same "$(machines_of "$owner")" "" "machines on the server"
offer "$iogridd"
install_with "IOGRID_PAIR_CODE=$token"
same "$rc" 0 "exit code of the second try"
is_up || fail "status: $(cat "$work/status")"

step "A machine that iogrid has suspended: it says so, and does not ask for a new code"
rpc DeactivateProvider "{\"provider_id\":{\"value\":\"$(provider_id)\"},\"reason\":\"test\"}" >/dev/null
install_with "IOGRID_PAIR_CODE=$(code)"
grep -q "suspended or deactivated by iogrid" "$work/out" || fail "it does not say why"
if grep -q "new command" "$work/out"; then fail "it sends the person for a new command"; fi

step "Uninstall for the person who installed it"
"$program" uninstall
nothing_runs
[ ! -e "$state" ] || fail "$state is still there"
if "$program" uninstall >"$work/out" 2>&1; then fail "it says that it removed something"; fi
if [ "$os" = darwin ]; then
    # sudo keeps HOME on a Mac. root writes nothing there.
    # shellcheck disable=SC2024 # what it says goes into a file of this account
    if sudo env "HOME=$HOME" "$program" configure >"$work/out" 2>&1; then fail "root writes into the folder of the person"; fi
    grep -q "Run this without sudo" "$work/out" || fail "it does not say why: $(cat "$work/out")"
    [ ! -e "$HOME/.iogrid" ] || fail "root has made $HOME/.iogrid"
    # A folder of root there, from an older version. The person may not delete what is in it.
    sudo mkdir -m 755 "$HOME/.iogrid"
    sudo touch "$HOME/.iogrid/key.pem"
    if "$program" uninstall >"$work/out" 2>&1; then fail "it says nothing of a key that stays"; fi
    same "$(grep '^Error: ' "$work/out")" "Error: this could not be removed: '$HOME/.iogrid/key.pem'. It is not needed any more. To delete it: sudo rm -r '$HOME/.iogrid/key.pem'" "what it says of the key"
    sudo rm -r "$HOME/.iogrid"
fi
sudo rm "$program"
nothing_installed "after uninstall"

step "A machine with 0.1.3, the same command with IOGRID_IOS_RUNNER=tart: it stays the machine that it was, and a Mac gets the tools for builds"
offer "$older"
if [ "$os" = darwin ]; then
    # That release was an agent in the account of the person.
    script=older
    state=$HOME/.iogrid
fi
install_with "IOGRID_PAIR_CODE=$(code)"
same "$rc" 0 "exit code of the installation"
case "$("$program" version)" in "iogridd 0.1.3 "*) ;; *) fail "this is $("$program" version)" ;; esac
is_up || fail "status: $(cat "$work/status")"
id=$(provider_id)
key=$(hash_of "$state/key.pem")
machines=$(machines_of "$owner")
if [ "$os" = darwin ]; then
    # The Mac of this test must not begin to fetch an image of 70 GB. And the program asks
    # for builds only at an https address; nobody answers at this one.
    {
        echo 'ios_min_free_gb = 100000'
        sed 's|^coordinator_url = .*|coordinator_url = "https://127.0.0.1:9"|' "$state/config.toml"
    } >"$work/config"
    grep -q '^coordinator_url = "https:' "$work/config" || fail "no coordinator_url in config.toml"
    cat "$work/config" >"$state/config.toml"
    # Files of somebody else, for example of a tunnel to this Mac.
    echo "not of iogrid" >"$state/id_ed25519"
    # Nothing has moved when the new program does not come up.
    script=with-16-GB
    offer "$work/broken"
    install_with IOGRID_IOS_RUNNER=tart
    same "$rc" 3 "exit code of a try that fails"
    wait_up "the old program after a try that failed"
    same "$(hash_of "$state/key.pem")" "$key" "key after a try that failed"
    state=/private/var/iogrid
    [ ! -e "$state" ] || fail "$state is there after a try that failed"
    if id _iogrid >/dev/null 2>&1; then fail "the account is there after a try that failed"; fi
fi
offer "$iogridd"
install_with IOGRID_IOS_RUNNER=tart
same "$rc" 0 "exit code of the update"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after the update"
same "$("$program" version)" "$("$iogridd" version)" "version"
same "$(provider_id)" "$id" "provider id"
same "$(hash_of "$state/key.pem")" "$key" "key"
same "$(machines_of "$owner")" "$machines" "machines on the server"
if [ "$os" = darwin ]; then
    script=install
    same "$(ls -A "$HOME/.iogrid")" id_ed25519 "files left in the folder of the person"
    same "$(cat "$HOME/.iogrid/id_ed25519")" "not of iogrid" "the file of somebody else"
    rm -r "$HOME/.iogrid"
    older_log=$HOME/Library/Logs/iogrid/iogridd.log
    [ -s "$older_log" ] || fail "the log of 0.1.3 is gone"
    grep -qF "The one until now stays: $older_log." "$work/out" || fail "it does not say where the log of 0.1.3 is"
    [ ! -e "$HOME/Library/LaunchAgents/$label.plist" ] || fail "the agent of the person is still there"
    if launchctl print "gui/$(id -u)/$label" >/dev/null 2>&1; then fail "the agent of the person is still loaded"; fi
    same "$(ps -o user= -p "$(service_pid)" | tr -d ' ')" _iogrid "account of the service"
    if id -Gn _iogrid | tr ' ' '\n' | grep -E '^(staff|admin)$'; then fail "the account is in a group of the persons"; fi
    number=$(id -u _iogrid)
    if [ "$number" -lt 450 ] || [ "$number" -gt 499 ]; then fail "the account has the number $number"; fi
    same "$(id -g _iogrid) $(id -gn _iogrid)" "$number _iogrid" "its group"
    same "$(dscl . -read /Users/_iogrid UserShell)" "UserShell: /usr/bin/false" "its shell"
    if dscl . -authonly _iogrid '' 2>/dev/null; then fail "an empty password opens the account"; fi
    if cat "$state/key.pem" 2>/dev/null; then fail "everybody can read the key"; fi
    if sudo -u _iogrid ls "$HOME/Library" >/dev/null 2>&1; then fail "the service can read the files of the person"; fi
    "$program" pause || fail "the person who installed it cannot pause it"
    is_up || fail "status: $(cat "$work/status")"
    grep -qi paused "$work/status" || fail "status does not say that it is paused: $(cat "$work/status")"
    "$program" resume || fail "the person who installed it cannot let it go on"
    if sudo -u nobody "$program" pause >/dev/null 2>&1; then fail "every account can pause it"; fi
    # launchd starts the program for a connection. This one brings no order, so it ends.
    launchctl print system/org.iogrid.vm-host >/dev/null || fail "the service that starts virtual machines is not loaded"
    launchctl print system/org.iogrid.tools >/dev/null || fail "the service that gets the tools is not loaded"
    launchctl print system/org.iogrid.update >/dev/null || fail "the service that gets new versions is not loaded"
    same "$(sudo stat -f %Su:%Lp "/Library/Application Support/iogrid/tools.sock")" _iogrid:600 "owner and rights of the socket for the tools"
    same "$(sudo stat -f %Su:%Lp "/Library/Application Support/iogrid/vm.sock")" _iogrid:600 "owner and rights of its socket"
    tools_are_right
    # This Mac is too small for builds. What the program must not say is that a tool is
    # missing or could be replaced.
    for _ in $(seq 30); do
        is_up || true
        if grep -q '^\(iOS builds\|Android phones\): ' "$work/status"; then break; fi
        sleep 1
    done
    grep -q '^\(iOS builds\|Android phones\): .*\(GB of memory\|processors\|too little space\|it runs Android phones\)' "$work/status" \
        || fail "iOS builds: $(cat "$work/status")"
    # Whoever else than root can change these, can lead root somewhere else in them.
    ls -ld /private/var /private/var/log "/Library/Application Support" /Library/LaunchDaemons /usr/local /usr/local/libexec
    # A link of the person to files of root. The link goes and they stay, and that is all.
    sudo mkdir /private/var/not-of-iogrid
    sudo touch /private/var/not-of-iogrid/key.pem
    ln -s /private/var/not-of-iogrid "$HOME/.iogrid"
fi
"$program" uninstall | tee "$work/out"
same "$(grep -c "the program itself is still there" "$work/out")" 1 "how often it says that the program stays"
if [ "$os" = darwin ]; then
    [ -e /private/var/not-of-iogrid/key.pem ] || fail "the uninstall follows a link of the person"
    same "$(grep -c "$HOME/.iogrid leads to /private/var/not-of-iogrid, in another account" "$work/out")" 1 "how often it says that they stay"
    if grep "sudo rm" "$work/out"; then fail "it says that they are to be deleted"; fi
    if [ -L "$HOME/.iogrid" ]; then fail "the link is still there"; fi
    sudo rm -r /private/var/not-of-iogrid
fi
nothing_runs
sudo rm "$program"
nothing_installed "after uninstall"

if [ "$os" = darwin ]; then
    step "A Mac with 8 GB, the same IOGRID_IOS_RUNNER=tart: it is too small for that and gets no tools, until its owner says yes to phones"
    script=with-8-GB
    install_with "IOGRID_PAIR_CODE=$(code)" IOGRID_IOS_RUNNER=tart
    script=install
    same "$rc" 0 "exit code"
    is_up || fail "status: $(cat "$work/status")"
    [ ! -e "$tools" ] || fail "a program with the rights of root is here, and nothing that needs it"
    grep -q "This Mac has 8 GB: it runs Android phones\. Building apps and iPhones need 16\. .* To switch the phones on: iogridd connect" "$work/out" \
        || fail "it does not say what this Mac can do"
    as_state grep -q '^ios_runner = "tart"' "$state/config.toml" || fail "it lost the answer"
    if as_state grep '^android_builds = true' "$state/config.toml"; then fail "a yes to builds is none to phones"; fi
    # After the yes in the browser launchd starts this as root (daemon/crates/workload-ios/src/tools_job.rs).
    # shellcheck disable=SC2024 # everybody can read the script
    sudo env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin /bin/sh -s vm-tools put <"$here/../install.sh" || fail "root cannot get the tools"
    tools_are_right
    "$program" uninstall
    nothing_runs
    sudo rm "$program"
    nothing_installed "after uninstall"
fi

step "First installation: the code is on no command line and not in root's environment"
offer "$work/seen/program"
token=$(code)
install_with "PATH=$work/seen:$PATH" "IOGRID_PAIR_CODE=$token" IOGRID_KEEP_AWAKE=1 IOGRID_IOS_RUNNER=tart
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after the installation"
id=$(provider_id)
key=$(hash_of "$state/key.pem")
[ -n "$id" ] || fail "no provider id in config.toml"
machines_of "$owner" | grep -qx "$id" || fail "the machine is not in the list of its owner"
grep -q '^iogridd pair' "$work/seen/log" || fail "nobody wrote down the calls"
if grep -F "$token" "$work/seen/log"; then fail "the code can be read by others"; fi
if [ "$os" = darwin ]; then
    pgrep -f "caffeinate -s -w $(service_pid)" >/dev/null || fail "IOGRID_KEEP_AWAKE=1 does not run caffeinate"
fi

step "Restart: up, same identity"
if [ "$os" = darwin ]; then sudo launchctl kickstart -k "$domain/$label"; else systemctl --user restart iogridd; fi
wait_up "after a restart"
same "$(provider_id)" "$id" "provider id"

step "Update without a code: new program, same identity and settings"
cp "$iogridd" "$work/second"
if [ "$os" = darwin ]; then codesign --force --sign - --identifier second "$work/second"; else printf 'x' >>"$work/second"; fi
offer "$work/second"
# Where older versions had it, there may be a link to the new folder. Nothing goes from there.
if [ "$os" = darwin ]; then ln -s "$state" "$HOME/.iogrid"; fi
install_with
if [ "$os" = darwin ]; then rm "$HOME/.iogrid"; fi
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after the update"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
same "$(provider_id)" "$id" "provider id"
same "$(hash_of "$state/key.pem")" "$key" "key"
as_state grep -q '^keep_awake = true' "$state/config.toml" || fail "the update lost keep_awake"
as_state grep -q '^ios_runner = "tart"' "$state/config.toml" || fail "the update lost ios_runner"

step "The same command once more, as root: the same machine"
install_with sudo "IOGRID_PAIR_CODE=$token"
same "$rc" 0 "exit code"
same "$(provider_id)" "$id" "provider id"
same "$(machines_of "$owner" | grep -cx "$id")" 1 "entries of this machine"

step "A bad code on a paired machine: the update is done, and the end is an error that says so"
install_with IOGRID_PAIR_CODE=0123456789abcdef
same "$rc" 4 "exit code"
grep -q "the code was not used" "$work/out" || fail "it does not say that the code was not used"
if grep -q "Done\." "$work/out"; then fail "it says that all is done"; fi
same "$(provider_id)" "$id" "provider id"
is_up || fail "status: $(cat "$work/status")"

step "A code of another account: nothing changes without an explicit word"
files() { as_state cat "$state/config.toml" "$state/cert.pem" "$state/key.pem" >"$work/files" && hash_of "$work/files"; }
before=$(files)
pid=$(service_pid)
token=$(code "$other_owner")
install_with "IOGRID_PAIR_CODE=$token"
same "$rc" 4 "exit code"
grep -q "IOGRID_CHANGE_ACCOUNT=1" "$work/out" || fail "it does not say how to change the account"
same "$(files)" "$before" "identity and settings"
same "$(service_pid)" "$pid" "process of the service"
offer "$work/broken"
install_with "IOGRID_PAIR_CODE=$token" IOGRID_CHANGE_ACCOUNT=1
same "$rc" 3 "exit code when the new program does not come up"
same "$(files)" "$before" "identity and settings"
same "$(machines_of "$other_owner")" "" "machines of the other account"
wait_up "after going back"
offer "$work/second"
install_with "IOGRID_PAIR_CODE=$token" IOGRID_CHANGE_ACCOUNT=1
same "$rc" 0 "exit code with the word"
same "$(machines_of "$other_owner")" "$(provider_id)" "machines of the other account"
same "$(hash_of "$state/key.pem")" "$key" "key"
is_up || fail "status: $(cat "$work/status")"
install_with "IOGRID_PAIR_CODE=$(code)" IOGRID_CHANGE_ACCOUNT=1
same "$rc" 0 "exit code of the way back"
same "$(provider_id)" "$id" "provider id in the first account"

if [ "$os" = darwin ]; then
    step "A Mac that built without a yes of its owner: an update ends that"
    as_state sed '/^ios_runner = /d' "$state/config.toml" >"$work/config"
    sudo cp "$work/config" "$state/config.toml"
    install_with
    same "$rc" 0 "exit code"
    as_state grep -q '^ios_runner = "off"' "$state/config.toml" || fail "it still builds"
    install_with IOGRID_IOS_RUNNER=native
    same "$rc" 0 "exit code with an answer"
    as_state grep -q '^ios_runner = "native"' "$state/config.toml" || fail "it lost the answer"
    install_with
    same "$rc" 0 "exit code of the next update"

    step "Its owner lets it sleep, although it takes builds, and an update keeps that"
    pgrep -f "caffeinate -s -w $(service_pid)" >/dev/null || fail "it is not held awake before that"
    install_with IOGRID_KEEP_AWAKE=0
    same "$rc" 0 "exit code"
    if pgrep -f "caffeinate -s"; then fail "it is still held awake"; fi
    install_with
    same "$rc" 0 "exit code of the next update"
    if pgrep -f "caffeinate -s"; then fail "an update holds it awake again"; fi
fi

step "Wrong checksum: refused, the old program stays"
pid=$(service_pid)
offer "$iogridd"
printf '%064d  %s\n' 0 "$file" >"$work/www/latest/$file.sha256"
install_with
same "$rc" 2 "exit code"
rm "$work/www/latest/$file.sha256"
install_with
same "$rc" 2 "exit code without a checksum"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
same "$(service_pid)" "$pid" "process of the service"
is_up || fail "status: $(cat "$work/status")"

step "New program does not come up: the old one is back, and nobody touched the key"
untouched() { as_state python3 -c 'import os, sys; s = os.stat(sys.argv[1]); print(s.st_ino, s.st_ctime_ns)' "$state/key.pem"; }
before=$(files)
touched=$(untouched)
offer "$work/broken"
install_with IOGRID_REGION=elsewhere
same "$rc" 3 "exit code"
wait_up "after going back"
same "$(files)" "$before" "identity and settings"
same "$(untouched)" "$touched" "the file with the key"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
same "$(provider_id)" "$id" "provider id"
only_the_service "after going back"

step "The settings cannot be put back: it keeps the copy and says where it is"
mkdir "$work/no-rename"
# Only there: on a Mac the copy is made with a rename too.
cat >"$work/no-rename/mv" <<EOF
#!/usr/bin/env bash
case "\$*" in *"$state/"*.back*) echo "mv: no space" >&2; exit 1 ;; esac
exec "$(command -v mv)" "\$@"
EOF
# On a Mac the account of the service runs it.
chmod 755 "$work/no-rename" "$work/no-rename/mv"
install_with "PATH=$work/no-rename:$PATH" IOGRID_REGION=elsewhere
same "$rc" 3 "exit code"
copy=$(sed -n 's/.*They are in \(.*\)\. Copy them.*/\1/p' "$work/out")
as_state test -s "$copy/key.pem" || fail "the copy is not in '$copy'"
as_state grep -q '^region = "elsewhere"' "$state/config.toml" || fail "config.toml is not whole"
# As the person does it.
sh -c "$(sed -n 's/.*They are in .* Copy them: //p' "$work/out")"
same "$(files)" "$before" "identity and settings from the copy"
case "$os $copy" in
    "darwin $copies/iogrid."*) sudo rm -r "$copy" ;;
    "linux "*/tmp.*) rm -r "$copy" ;; # of the person, as the service is
    *) fail "the copy is in '$copy'" ;;
esac
wait_up "after going back"

step "sudo refuses once, at each question about the state folder: nothing is changed"
mkdir "$work/refuse"
cat >"$work/refuse/sudo" <<EOF
#!/usr/bin/env bash
case "\$*" in
    *"printf ."*"$state"*)
        echo >>"$work/refuse/calls"
        if [ "\$(wc -l <"$work/refuse/calls")" -eq "\$(cat "$work/refuse/at")" ]; then
            echo "sudo: 3 incorrect password attempts" >&2
            exit 1
        fi
        ;;
esac
exec "$(command -v sudo)" "\$@"
EOF
chmod 755 "$work/refuse/sudo"
before=$(files)
pid=$(service_pid)
for at in $(seq 60); do
    echo "$at" >"$work/refuse/at"
    : >"$work/refuse/calls"
    start_install "PATH=$work/refuse:$PATH"
    wait_install
    same "$(files)" "$before" "identity and settings after refusal $at"
    if [ "$(wc -l <"$work/refuse/calls")" -lt "$at" ]; then break; fi
    same "$rc" 1 "exit code after refusal $at"
    same "$(service_pid)" "$pid" "process of the service after refusal $at"
done
[ "$at" -gt 1 ] || fail "it never asked sudo about the state folder"
same "$rc" 3 "exit code when nothing is refused"
wait_up "after going back"

step "Ctrl-C while it looks at what runs: nothing is changed"
if [ "$os" = darwin ]; then manager=launchctl; else manager=systemctl; fi
mkdir "$work/ctrl-c"
cat >"$work/ctrl-c/$manager" <<EOF
#!/usr/bin/env bash
if mkdir "$work/ctrl-c/pressed" 2>/dev/null; then
    trap '' INT
    kill -INT 0
fi
exec "$(command -v "$manager")" "\$@"
EOF
chmod 755 "$work/ctrl-c/$manager"
pid=$(service_pid)
start_install "PATH=$work/ctrl-c:$PATH"
wait_install
same "$rc" 130 "exit code"
[ -d "$work/ctrl-c/pressed" ] || fail "it did not ask $manager"
same "$(service_pid)" "$pid" "process of the service"
is_up || fail "status: $(cat "$work/status")"
if [ "$os" = linux ]; then systemctl --user is-enabled iogridd >/dev/null || fail "the service does not start by itself any more"; fi
[ ! -e "$program.new" ] || fail "$program.new is still there"

step "Ctrl-C twice, and nobody reads the output any more: the old one is back"
set -m # a process group of its own, as in a terminal
curl -fsSL "$downloads/install" | env "IOGRID_RELEASE_URL=$downloads" sh 2>&1 | tee "$work/out" >/dev/null &
group=$(jobs -p %%)
set +m
for _ in $(seq 60); do
    if [ "$(hash_of "$program")" = "$(hash_of "$work/broken")" ]; then break; fi
    sleep 0.5
done
same "$(hash_of "$program")" "$(hash_of "$work/broken")" "program before Ctrl-C"
sudo kill -INT -- "-$group"
sleep 0.5
sudo kill -INT -- "-$group" 2>/dev/null || true
# Without Ctrl-C it would wait 40 seconds for the new program before it goes back.
for _ in $(seq 30); do
    if ! sudo kill -0 -- "-$group" 2>/dev/null; then break; fi
    sleep 1
done
if sudo kill -0 -- "-$group" 2>/dev/null; then
    ps -axww -o pgid=,pid=,etime=,args= | awk -v "group=$group" '$1 == group' >&2
    fail "Ctrl-C does not stop it"
fi
wait_up "after Ctrl-C"
same "$(hash_of "$program")" "$(hash_of "$work/second")" "installed program"
only_the_service "after Ctrl-C"

step "Started by hand, and the new program does not come up: it runs again as before"
stop_service
# On a Mac a person cannot use the folder of the service, only one of his own.
hand=()
if [ "$os" = darwin ]; then
    hand=(--state-dir "$work/mine")
    mkdir "$work/mine"
    for name in config.toml cert.pem key.pem; do sudo cp "$state/$name" "$work/mine/$name"; done
    sudo chown -R "$(id -u)" "$work/mine"
fi
by_hand env IOGRID_REGION=test-region "./$file" ${hand[@]+"${hand[@]}"} run
wait_up "started by hand" "${hand[1]:-}"
install_with
same "$rc" 3 "exit code"
wait_up "after going back" "${hand[1]:-}"
pid=$(processes)
case "$(ps -ww -o args= -p "$pid")" in
    *"$file ${hand[*]+${hand[*]} }run") ;;
    *) fail "this runs now: $(ps -ww -o args= -p "$pid")" ;;
esac
if [ "$os" = linux ]; then
    tr '\0' '\n' <"/proc/$pid/environ" | grep -qx IOGRID_REGION=test-region || fail "its variables are gone"
fi

step "Ctrl-C, and once more when the program that was started by hand runs again: it stays"
start_install
for _ in $(seq 120); do
    if [ "$(hash_of "$program")" = "$(hash_of "$work/broken")" ]; then break; fi
    sleep 0.5
done
kill -INT -- "-$group"
# On a Mac it may first have to end what else runs in the account of the service.
for _ in $(seq 150); do
    if [ -n "$(processes)" ] && [ "$(processes)" != "$pid" ] && is_up "${hand[1]:-}"; then break; fi
    sleep 0.2
done
pid=$(processes)
kill -INT -- "-$group" || fail "the installer ended before the second Ctrl-C"
wait_install
same "$rc" 130 "exit code"
same "$(processes)" "$pid" "running programs after the second Ctrl-C"
wait_up "after the second Ctrl-C" "${hand[1]:-}"
offer "$iogridd"

step "A program that somebody started by hand is replaced"
install_with
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
only_the_service "after a start by hand"

step "An iogridd that has ended, and that its parent never collected, is not running"
mkdir "$work/ended"
cp "$iogridd" "$work/ended/iogridd"
python3 -c 'import subprocess, sys, time
print(subprocess.Popen([sys.argv[1], "version"], stdout=subprocess.DEVNULL).pid, flush=True)
time.sleep(600)' "$work/ended/iogridd" >"$work/ended/pid" &
parent=$!
has_ended() {
    case "$(ps -o stat= -p "$(cat "$work/ended/pid")" 2>/dev/null)" in Z*) ;; *) return 1 ;; esac
}
for _ in $(seq 50); do
    if has_ended; then break; fi
    sleep 0.2
done
has_ended || fail "there is no such process"
install_with
same "$rc" 0 "exit code"
is_up || fail "status: $(cat "$work/status")"
kill "$parent"
wait "$parent" || true

if [ "$os" = linux ] && [ "$(sudo id -u)" != 0 ]; then
    step "SKIPPED, needs root: started by hand by root"
elif [ "$os" = linux ]; then
    step "Started by hand by root with another state folder: the machine stays the same"
    stop_service
    mkdir "$work/root"
    mv "$state" "$work/root/.iogrid"
    by_hand sudo env "HOME=$work/root" "./$file" run
    wait_up "started by hand" "$work/root/.iogrid"
    offer "$work/broken"
    install_with "IOGRID_PAIR_CODE=$(code)"
    same "$rc" 3 "exit code"
    # The person can change that file. So root does not start it, and the installer says how it ran.
    same "$(processes)" "" "programs after going back"
    grep -q "so this does not start a program there as root" "$work/out" || fail "it does not say why"
    grep -q "It ran in $work/by hand as: $work/by hand/$file run" "$work/out" || fail "it does not say how it ran"
    # In a folder of root it runs again.
    of_root=/var/lib/started-by-root
    sudo mkdir -m 755 "$of_root"
    sudo install -m 755 "$iogridd" "$of_root/$file"
    by_hand sudo env "HOME=$work/root" "$of_root/$file" run
    wait_up "started by root" "$work/root/.iogrid"
    install_with "IOGRID_PAIR_CODE=$(code)"
    same "$rc" 3 "exit code"
    [ ! -e "$state" ] || fail "$state is still there"
    wait_up "after going back" "$work/root/.iogrid"
    same "$(hash_of "$work/root/.iogrid/key.pem")" "$key" "key"
    offer "$iogridd"
    install_with "IOGRID_PAIR_CODE=$(code)"
    same "$rc" 0 "exit code"
    is_up || fail "status: $(cat "$work/status")"
    only_the_service "after a start by root"
    sudo rm -r "$of_root"
    same "$(provider_id)" "$id" "provider id"
    same "$(hash_of "$state/key.pem")" "$key" "key"
fi

step "A VPN exit that somebody started by hand is not changed without a question"
stop_service
by_hand "./$file" ${hand[@]+"${hand[@]}"} --vpn-svc http://127.0.0.1:9 run
wait_up "VPN exit started by hand" "${hand[1]:-}"
pid=$(processes)
install_with
same "$rc" 1 "exit code"
grep -q IOGRID_VPN=1 "$work/out" || fail "it does not ask what the machine is"
same "$(processes)" "$pid" "running programs"
install_with IOGRID_VPN=0
same "$rc" 0 "exit code with IOGRID_VPN=0"
only_the_service "after the VPN exit"

step "Another program on the port: nothing is changed"
stop_service
cp "$iogridd" "$work/my-provider"
"$work/my-provider" ${hand[@]+"${hand[@]}"} run >"$work/hand.log" 2>&1 &
pid=$!
wait_up "under another name" "${hand[1]:-}"
install_with
same "$rc" 1 "exit code"
grep -q "Process $pid" "$work/out" || fail "it does not name the process"
kill "$pid"
wait "$pid" || true
install_with
same "$rc" 0 "exit code"

if [ "$os" = linux ] && [ "$(sudo id -u)" != 0 ]; then
    step "SKIPPED, needs root: the VPN exit"
elif [ "$os" = linux ]; then
    step "The VPN exit does not come up: the machine is the provider that it was"
    offer "$work/broken"
    install_with IOGRID_VPN=1
    same "$rc" 3 "exit code"
    if sudo test -e /var/lib/iogrid; then fail "/var/lib/iogrid is still there"; fi
    if systemctl cat iogridd >/dev/null 2>&1; then fail "the system service is still there"; fi
    wait_up "after going back"
    only_the_service "after going back"
    offer "$iogridd"

    step "The provider becomes a VPN exit and stays the same machine"
    install_with IOGRID_VPN=1
    same "$rc" 0 "exit code"
    state=/var/lib/iogrid
    same "$(sudo sed -n 's/^provider_id = "\(.*\)"/\1/p' $state/config.toml)" "$id" "provider id"
    sudo grep -qx 'share_connection = true' $state/config.toml || fail "the owner's word is not in the settings"
    no_copy "a VPN exit"
    if systemctl --user is-active --quiet iogridd; then fail "the service of the person still runs"; fi
    pid=$(systemctl show -p MainPID --value iogridd)
    same "$(processes)" "$pid" "running programs"
    same "$(ps -o user= -p "$pid" | tr -d ' ')" iogrid "account of the service"
    same "$(sudo sed -n 's/^CapEff:[[:space:]]*//p' "/proc/$pid/status")" 0000000000003000 "rights (network admin and raw)"
    for _ in $(seq 30); do
        if ip link show iogrid-tun0 >/dev/null 2>&1 && sudo ss -lunp | grep -q ':51820 .*iogridd'; then break; fi
        sleep 1
    done
    ip link show iogrid-tun0 >/dev/null || fail "no network device: $(sudo journalctl -u iogridd -n 40 --no-pager)"
    sudo ss -lunp | grep -q ':51820 .*iogridd' || fail "nothing listens on UDP 51820: $(sudo journalctl -u iogridd -n 40 --no-pager)"
    sudo iptables -t nat -S IOGRID-VPN | grep -q 'MASQUERADE --to-ports 61001-65535' || fail "no forwarding rule: $(sudo journalctl -u iogridd -n 40 --no-pager)"
    same "$(sudo iptables -t mangle -S | grep -c -- '-j IOGRID-VPN$')" 1 "calls of our rules in mangle"
    same "$(sudo iptables -t filter -S | grep -c -- '-j IOGRID-VPN$')" 2 "calls of our rules in filter"
    same "$(sudo iptables -t nat -S | grep -cE -- '-j IOGRID-VPN(-IN)?$')" 2 "calls of our rules in nat"
    same "$(cat /proc/sys/net/ipv4/ip_forward)" 1 "ip_forward"

    step "Update of the VPN exit without options"
    install_with
    same "$rc" 0 "exit code"
    systemctl cat iogridd | grep -q '^AmbientCapabilities=CAP_NET_ADMIN' || fail "the update made an ordinary provider of it"
    # shellcheck disable=SC2024 # what it says goes into a file of this account
    sudo "$program" --state-dir $state status >"$work/out" || fail "status"
    if grep "VPN exit: closed" "$work/out"; then fail "the update has closed the exit"; fi

    step "A VPN exit whose settings do not say that its owner shares the connection stays closed"
    sudo sed -i '/^share_connection/d' $state/config.toml
    install_with
    same "$rc" 0 "exit code"
    grep -q "VPN exit: closed" "$work/out" || fail "it does not say so"
    if sudo ss -lunp | grep ':51820 .*iogridd'; then fail "it listens for customers"; fi
fi

step "Uninstall: it finds the identity by itself"
if [ "$state" = /var/lib/iogrid ]; then
    if "$program" uninstall >"$work/out" 2>&1; then fail "it says that it removed a service that belongs to root"; fi
    grep -q "Run: sudo " "$work/out" || fail "it does not say what to do"
    systemctl is-active --quiet iogridd || fail "it removed a half"
    sudo "$program" uninstall
    if systemctl is-active --quiet iogridd; then fail "the service still runs"; fi
    if systemctl cat iogrid-update.service iogrid-update.path iogrid-update.timer 2>/dev/null; then fail "the job of root is still there"; fi
    for table in mangle filter nat; do
        if sudo iptables -t $table -S | grep IOGRID-VPN; then fail "firewall rules are still there"; fi
    done
    [ ! -e "$HOME/.iogrid" ] || fail "the copy that the identity came from is still there"
else
    "$program" uninstall
fi
for _ in $(seq 20); do
    [ -n "$(processes)" ] || break
    sleep 1
done
same "$(processes)" "" "running programs"
if sudo test -e "$state"; then fail "$state is still there"; fi
if [ "$os" = darwin ]; then
    sudo rm "$program"
    nothing_installed "after uninstall"
fi

printf '\nPASS\n'
