#!/usr/bin/env bash
# What install.sh does for iOS builds on a Mac, with stand-ins for Homebrew, sudo,
# tart and softnet. Runs everywhere. Usage: vm-tools.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd -P)
fail() { echo "FAILED: $*" >&2; exit 1; }

# The functions, and the lines of check_machine that use them.
{
    sed -n '/^wants_vms() {/,/^# Get the program/p' "$here/../install.sh"
    echo 'check() {'
    sed -n '/^    # Before the password: /,/^    VPN=0/p' "$here/../install.sh"
    echo '}'
} >"$work/part.sh"

mkdir "$work/stand-in"
cat >"$work/stand-in/tart" <<'EOF'
#!/bin/sh
echo "--net-softnet-block <nets>"
EOF
cat >"$work/stand-in/softnet" <<'EOF'
#!/bin/sh
echo "--block <nets, or @host>"
EOF
cat >"$work/stand-in/brew" <<'EOF'
#!/bin/sh
PATH=/usr/bin:/bin
echo "brew $*" >>"$WORK/calls"
[ ! -e "$WORK/brew-fails" ] || exit 1
cp "$WORK/stand-in/tart" "$WORK/stand-in/softnet" "$WORK/bin/"
EOF
cat >"$work/stand-in/sudo" <<'EOF'
#!/bin/sh
echo "sudo $*" >>"$WORK/calls"
[ ! -e "$WORK/no-password" ]
EOF
chmod +x "$work"/stand-in/*

# expect <label> <calls> <what is there> <os-arch> <IOGRID_IOS_RUNNER>
expect() {
    rm -rf "${work:?}/bin" "$work/state"
    mkdir "$work/bin" "$work/state"
    for name in $3; do cp "$work/stand-in/$name" "$work/bin/"; done
    : >"$work/calls"
    cat >"$work/run.sh" <<EOF
set -eu
OS=${4%-*} ARCH=${4#*-} STATE=$work/state MAC_PATH=$work/bin SUDO= PROGRAM=/p
say() { :; }
warn() { echo "a warning" >>"$work/calls"; }
die() { exit 1; }
id() { echo 501; }
stat() { echo 501; }
as_owner() { "\$@"; }
sudo() { "$work/stand-in/sudo" "\$@"; }
. "$work/part.sh"
check
give_softnet_rights
EOF
    # As "curl | sh" runs it: the shell of the system, not bash.
    env "WORK=$work" "IOGRID_IOS_RUNNER=$5" sh "$work/run.sh" || fail "$1: it ends the installation"
    calls=$(cat "$work/calls")
    [ "$calls" = "$2" ] || fail "$1: '$calls' instead of '$2'"
    echo "passed: $1"
}

formulas="brew install openai/tools/softnet openai/tools/tart"
rights="sudo -v
sudo chown root $work/bin/softnet
sudo chmod u+s $work/bin/softnet"

expect "Linux" "" "brew" linux-arm64 tart
expect "a Mac with an Intel processor" "" "brew" darwin-amd64 tart
expect "auto, without Tart" "" "brew" darwin-arm64 ""
expect "auto, with Tart" "$rights" "tart softnet" darwin-arm64 ""
expect "native" "" "tart softnet" darwin-arm64 native
# The password comes last: Homebrew makes sudo forget it.
expect "tart, without Tart" "$formulas
$rights" "brew" darwin-arm64 tart
expect "no Homebrew" "a warning" "" darwin-arm64 tart
touch "$work/brew-fails"
expect "Homebrew fails" "$formulas
a warning" "brew" darwin-arm64 tart
touch "$work/no-password"
expect "no password" "sudo -v" "tart softnet" darwin-arm64 ""
