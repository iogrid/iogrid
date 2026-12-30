#!/usr/bin/env bash
# Programs of customers on a real Mac: does a Mac run them, each locked into a machine of its own, and take them away?
#
#   sudo bash daemon/crates/workload-program/tests/real-mac.sh            builds the trial here and starts it
#   sudo bash daemon/crates/workload-program/tests/real-mac.sh <folder>   the same with the program "programs" that lies
#                                                                         in that folder, and with the disk
#                                                                         "program-machine-2.img" if it lies there too
#   sudo bash daemon/crates/workload-program/tests/real-mac.sh clean      takes away what a trial has left that was
#                                                                         cut off, by a restart for example
#
# For a real Mac with an Apple chip, macOS 14 or later, 16 GB of memory and 60 GB free: programs leave 40 GB to its owner
# and begin only with 15 GB more. A Mac inside of a virtual machine cannot do it. ioGrid need not be there; where it is, nothing of it is changed, but it should run nothing meanwhile. To
# build here it needs Apple's Command Line Tools and takes some minutes; the trial itself takes about twelve, five of them
# for an image that stands still. Without the disk in the folder it comes from ioGrid's public release.
#
# It tries points 1 to 7 of docs/contracts/programs-v1.md section 8 with the code that iogridd has, with images from
# Docker's own registry. It does not show how an order comes from the queue to this Mac: the tests in
# coordinator/tests/builds do that. Nor does it restart the Mac: it kills the iogridd of a program, and what is left then
# is what a restart leaves.
#
# Each line that is tried begins with GOOD or BAD. At the end stand "REAL MAC: ..." and a table of ten lines. The exit code
# is 0 if all is GOOD.
#
# It is safe there: it has folders and a launchd service of its own, listens on one port that says one word while it runs,
# and always takes away what it has made: also the account and the tools (Tart, Softnet), if they were not there before.
# What stays is Rust in the home folder and daemon/target when it has built here, and one setting that Softnet makes for
# macOS's own virtual networks (an address is lent for 600 seconds).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../../.." && pwd)
installer=$repo/installer/install.sh
wanted=$repo/daemon/crates/core/src/program_machine.rs
marker=/private/var/iogrid-real-mac
log=$marker.log
line=0

# What the functions of the installer know about their world. The names are not those of the real service.
export OS=darwin SUDO="" SERVICE_USER=_iogrid MADE_USER=0
export STATE=/private/var/iogrid-trial
export PUBLIC="/Library/Application Support/iogrid-trial"
export VM_HOST=org.iogrid.trial.vm-host
folder=/usr/local/libexec/iogrid-trial
export PROGRAM=$folder/programs
service=/Library/LaunchDaemons/$VM_HOST.plist
WORK=""

say() { echo "$1" | tee -a "$log"; }
good() { say "GOOD  $1  $2"; }
bad() { say "BAD   $1  $2"; }
step() { say "== $(date +%H:%M:%S) $1"; }
# holds <point> <what> <what is left, or nothing>
holds() { if [ -z "$3" ]; then good "$1" "$2"; else bad "$1" "$2: $3"; fi; }
stop() {
    trap - EXIT
    echo "REAL MAC: $1"
    exit "${2:-1}"
}
die() {
    shift
    bad 10 "$*"
    exit 1
}

table() {
    local n=0 goods bads word what
    while read -r what; do
        n=$((n + 1))
        goods=$(grep -c "^GOOD  $n  " "$log" || true)
        bads=$(grep -c "^BAD   $n  " "$log" || true)
        if [ "$bads" != 0 ]; then word="BAD, $bads of $((goods + bads))"; elif [ "$goods" = 0 ]; then word="NOT TRIED"; else word="GOOD, all $goods"; fi
        if [ $n = 9 ]; then what="$what$(sed -n 's/^TIME  /; /p' "$log" | tr -d '\n')"; fi
        printf '%2d | %-16s | %s\n' $n "$word" "$what"
    done <<END
a kernel of its own, no rights, and nothing of this Mac is in it
no network at all, and Softnet lets nothing through
no more processors, memory, disk and processes than ordered
nothing is left after its end, nor after a crash of iogridd
one that takes too much or does not end harms only itself
a slow image holds nobody up
no registry leads into this home
nobody answers a program on the socket between machine and Mac, and thousands of visitors leave nothing open there
what a customer waits
nothing of this trial is left on this Mac
END
}

# The words of a function in the installer.
take() {
    grep "^$1() {.*}\$" "$installer" || sed -n "/^$1() {/,/^}/p" "$installer"
}

# Whatever happens: only what this script has made, and the marker says what that is.
take_away() {
    step "taking it away"
    launchctl bootout "system/$VM_HOST" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
        pgrep -f "$STATE|$folder" >/dev/null || break
        sleep 1
    done
    holds 10 "nothing runs after its service has ended" "$(pgrep -fl "$STATE|$folder" || true)"
    pkill -KILL -f "$STATE|$folder" || true
    rm -rf "$service" "$STATE" "$PUBLIC" "$folder"
    if grep -qx "made the tools" "$marker"; then
        sh "$installer" vm-tools remove || bad 10 "the installer cannot remove the tools"
    fi
    if grep -qx "made the account" "$marker" && number=$(id -u "$SERVICE_USER" 2>/dev/null); then
        # macOS starts helpers for everybody who has started a program, and makes folders for them.
        pkill -KILL -u "$number" || true
        find /private/var/folders -mindepth 2 -maxdepth 2 -user "$number" -exec rm -rf {} + 2>/dev/null || true
        said=$(dscl . -delete "/Users/$SERVICE_USER" 2>&1 || true)
        holds 10 "nothing belongs to the account any more" \
            "$(find /private/var /Library /usr/local -user "$number" 2>/dev/null | head -n 5 || true)"
        case $said in
            # Only a Terminal that may administer this Mac deletes an account, and nothing here goes around that. As with
            # the installer, its group stays with it, so that nobody else gets the number.
            *eDSPermissionError*) say "      macOS keeps the account $SERVICE_USER. In the Terminal of this Mac: sudo dscl . -delete /Users/$SERVICE_USER" ;;
            *)
                dscl . -delete "/Groups/$SERVICE_USER" 2>/dev/null || true
                holds 10 "the account is gone" "$(dscl . -list /Users | grep -x "$SERVICE_USER" || true)$(dscl . -list /Groups | grep -x "$SERVICE_USER" || true)"
                ;;
        esac
    fi
    sed -n 's/^made the folder //p' "$marker" | sort -r | while read -r made; do rmdir "$made" 2>/dev/null || true; done
    left=$(ls -d "$service" "$STATE" "$PUBLIC" "$folder" 2>/dev/null || true)
    if grep -qx "made the tools" "$marker"; then left=$left$(ls -d "$TOOLS" 2>/dev/null || true); fi
    left=$left$(launchctl print "system/$VM_HOST" 2>/dev/null | head -n 1 || true)
    left=$left$(sed -n 's/^made the folder //p' "$marker" | while read -r made; do ls -d "$made" 2>/dev/null || true; done)
    holds 10 "no file, no tool and no service is left" "$left"
    if [ -n "$WORK" ]; then rm -rf "$WORK"; fi
}

# shellcheck disable=SC2317 # the trap calls it
finish() {
    code=$?
    trap - EXIT ERR
    set +e
    if [ $code != 0 ]; then bad 10 "it broke off in line $line"; fi
    take_away
    echo
    goods=$(grep -c "^GOOD " "$log")
    bads=$(grep -c "^BAD " "$log")
    if [ "$bads" = 0 ]; then echo "REAL MAC: all $goods are GOOD"; else echo "REAL MAC: $bads of $((goods + bads)) are BAD"; fi
    table
    if [ "$bads" != 0 ]; then code=1; fi
    if ls -d "$STATE" "$PUBLIC" "$folder" "$service" >/dev/null 2>&1; then
        echo "To take the rest away: sudo bash $0 clean"
    else
        rm -f "$marker" "$log"
    fi
    exit $code
}

[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || stop "BAD, it needs a Mac with an Apple chip"
[ "$(id -u)" = 0 ] || stop "BAD, it needs root: sudo bash $0"
for file in "$installer" "$wanted"; do
    [ -f "$file" ] || stop "BAD, it needs the whole repository around it"
done
eval "$(grep '^TOOLS=\|^MAC_PATH=\|^RELEASE_URL=' "$installer")"
export TOOLS
if [ "${1:-}" = clean ]; then
    [ -e "$marker" ] || stop "there is nothing of an earlier trial here" 0
    : >"$log"
    trap finish EXIT
    exit 0
fi

echo "== whether this Mac is fit for it"
[ ! -e "$marker" ] || stop "BAD, an earlier trial is still here. To take it away: sudo bash $0 clean"
for file in "$service" "$STATE" "$PUBLIC" "$folder"; do
    [ ! -e "$file" ] || stop "BAD, $file is there already"
done
[ "$(sysctl -n kern.hv_vmm_present)" = 0 ] || stop "BAD, this Mac is itself a virtual machine and can start none"
[ "$(sw_vers -productVersion | cut -d. -f1)" -ge 14 ] || stop "BAD, it needs macOS 14 or later"
memory=$(($(sysctl -n hw.memsize) / 1073741824))
[ $memory -ge 16 ] || stop "BAD, it needs 16 GB of memory, and there are $memory"
free=$(df -g /private/var | awk 'NR == 2 { print $4 }')
[ "$free" -ge 60 ] || stop "BAD, it needs 60 GB free, and there are $free"
! pgrep -f 'tart.* run .*iogridd-' >/dev/null || stop "BAD, ioGrid runs a virtual machine here now. Start this again after its end"

(umask 077 && : >"$marker" && : >"$log")
set -E
trap 'line=$LINENO' ERR
trap finish EXIT
say "      macOS $(sw_vers -productVersion), $(sysctl -n machdep.cpu.brand_string), $(sysctl -n hw.ncpu) processors, $memory GB of memory, $free GB free"

for made in /usr/local /usr/local/libexec; do
    if [ ! -d "$made" ]; then
        echo "made the folder $made" >>"$marker"
        mkdir "$made"
    fi
done
install -d -m 755 "$folder"
if [ -n "${1:-}" ]; then
    trial=$1/programs
    disk=$1/program-machine-2.img
else
    person=${SUDO_USER:-root}
    step "building the trial as $person"
    xcode-select -p >/dev/null 2>&1 || die 1 "to build here it needs Apple's Command Line Tools: xcode-select --install"
    home=$(dscl . -read "/Users/$person" NFSHomeDirectory | sed 's/^NFSHomeDirectory: //')
    # As the person all this belongs to: nothing in a home folder may belong to root afterwards.
    as_person() { (cd "$repo/daemon" && sudo -u "$person" env HOME="$home" PATH="$home/.cargo/bin:/usr/bin:/bin:/usr/sbin:/sbin" "$@"); }
    # shellcheck disable=SC2016 # expanded by the shell of the person
    as_person sh -c 'command -v rustup >/dev/null || { curl -fsS --proto "=https" https://sh.rustup.rs \
        | sh -s -- -y -q --profile minimal --default-toolchain none --no-modify-path; }'
    as_person rustup -q toolchain install --profile minimal
    as_person env CARGO_PROFILE_DEV_OPT_LEVEL=1 CARGO_TARGET_DIR="$repo/daemon/target" \
        cargo build -q --locked -p iogrid-workload-ios --example programs
    trial=$repo/daemon/target/debug/examples/programs
    disk=""
fi
[ -x "$trial" ] || die 1 "there is no program $trial"
install -m 755 -o root -g wheel "$trial" "$PROGRAM"

step "the account, the tools and a service of its own"
WORK=$(mktemp -d /private/var/tmp/iogrid-trial.XXXXXX)
{
    for name in as_root with no_account known is_member has_own_group is_taken make_account \
        launchd_file in_its_account for_each_connection vm_host; do take "$name"; done
} >"$WORK/installer"
# shellcheck disable=SC1091 # made just now
. "$WORK/installer"
if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then echo "made the account" >>"$marker"; fi
# The installer has no pipefail: to it, a group that is not there is an answer and no fault.
set +o pipefail
make_account
set -o pipefail
if [ ! -e "$TOOLS" ]; then echo "made the tools" >>"$marker"; fi
# The same files and checksums as with the install command.
sh "$installer" vm-tools put
install -d -m 700 -o "$SERVICE_USER" -g "$SERVICE_USER" "$STATE"
install -d -m 755 "$PUBLIC"
vm_host >"$service"
chmod 644 "$service"
plutil -lint -s "$service"
launchctl bootstrap system "$service"
for _ in 1 2 3 4 5 6 7 8 9 10; do
    [ ! -S "$PUBLIC/vm.sock" ] || break
    sleep 1
done
[ -S "$PUBLIC/vm.sock" ] || die 1 "launchd does not listen for its machines"
say "      Tart $("$TOOLS/tart.app/Contents/MacOS/tart" --version), $(sudo -u "$SERVICE_USER" "$TOOLS/softnet" --version)"

step "the disk that every machine starts from"
word() { sed -n "s/^$1\(.*\)\".*\$/\1/p" "$wanted"; }
name=$(word '    name: "')
if [ -s "$disk" ]; then
    cp "$disk" "$STATE/$name"
else
    curl -fsSL --proto '=https' --retry 5 -o "$STATE/$name" "$RELEASE_URL/$(word 'const RELEASE: &str = "')/$name"
fi
sum=$(shasum -a 256 "$STATE/$name" | cut -c1-64)
[ "$sum" = "$(word '    sha256: "')" ] || die 1 "its checksum is wrong: $sum"
chmod 644 "$STATE/$name"

step "the trial"
began=$(date '+%Y-%m-%d %H:%M:%S')
(cd "$STATE" && sudo -u "$SERVICE_USER" env -i HOME="$STATE" IOGRID_STATE_DIR="$STATE" PATH="$MAC_PATH" \
    "$PROGRAM" check "$PUBLIC/vm.sock" "$STATE/$name" 2>&1) | tee -a "$log" || true
grep -q '^[0-9]* of [0-9]* are GOOD$' "$log" || bad 10 "the trial broke off"

step "what macOS itself has kept of it"
# The trial wrote the word that only its customer may know, from its end to its beginning.
if [ -s "$STATE/word" ]; then
    secret=$(rev "$STATE/word")
    seen=$(log show --start "$began" --info --debug --style compact 2>/dev/null | grep -c -F "$secret" || true)
    holds 4 "no word of a customer is in the log of macOS" "${seen#0}"
else
    bad 4 "there is no word to look for in the log of macOS"
fi
holds 4 "macOS has kept no memory of a machine after a crash" "$(find /Library/Logs/DiagnosticReports "$STATE/Library" -newer "$marker" \
    \( -name 'tart*' -o -name 'softnet*' -o -name 'com.apple.Virtualization*' \) 2>/dev/null || true)"
case $(sysctl -n vm.swapusage) in
    *encrypted*) good 4 "what macOS swaps out is encrypted" ;;
    *) bad 4 "macOS swaps out in the clear" ;;
esac
