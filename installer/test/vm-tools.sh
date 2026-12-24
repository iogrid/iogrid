#!/usr/bin/env bash
# What install.sh does for iOS builds on a Mac, with stand-ins for Homebrew, sudo,
# tart and softnet. Runs everywhere. Usage: vm-tools.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd -P)
fail() { echo "FAILED: $*" >&2; exit 1; }

# The functions, and the lines of main that use them.
{
    sed -n '/^wants_vms() {/,/^# Get the program/p' "$here/../install.sh"
    sed -n '/^    get_vm_tools$/,/^    give_softnet_rights$/p' "$here/../install.sh"
} >"$work/part.sh"
grep -q '^    give_softnet_rights$' "$work/part.sh" || fail "main of install.sh does not use them"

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
[ ! -e "$WORK/no-chown" ] || [ "$1" != chown ]
EOF
chmod +x "$work"/stand-in/*

# expect <label> <calls> <what is there> <os-arch> <ios_runner in the settings>
expect() {
    rm -rf "${work:?}/bin" "$work/state"
    mkdir "$work/bin" "$work/state"
    for name in $3; do cp "$work/stand-in/$name" "$work/bin/"; done
    : >"$work/calls"
    [ -z "$5" ] || echo "ios_runner = \"$5\"" >"$work/state/config.toml"
    cat >"$work/run.sh" <<EOF
set -eu
OS=${4%-*} ARCH=${4#*-} STATE=$work/state MAC_PATH=$work/bin SUDO=sudo
say() { :; }
warn() { echo "a warning" >>"$work/calls"; }
die() { exit 1; }
id() { echo 501; }
stat() { echo 501; }
as_owner() { "\$@"; }
read_config() { said=\$(cat "\$1/config.toml" 2>/dev/null) || true; }
sudo() { "$work/stand-in/sudo" "\$@"; }
. "$work/part.sh"
EOF
    # As "curl | sh" runs it: the shell of the system, not bash.
    env "WORK=$work" sh "$work/run.sh" || fail "$1: it ends the installation"
    calls=$(cat "$work/calls")
    [ "$calls" = "$2" ] || fail "$1: '$calls' instead of '$2'"
    echo "passed: $1"
}

formulas="brew install openai/tools/softnet openai/tools/tart"
rights="sudo true
sudo chown root $work/bin/softnet
sudo chmod u+s $work/bin/softnet"

expect "Linux" "sudo true" "brew" linux-arm64 tart
expect "a Mac with an Intel processor" "sudo true" "brew" darwin-amd64 tart
expect "auto, without Tart" "sudo true" "brew" darwin-arm64 auto
expect "auto, with Tart" "$rights" "tart softnet" darwin-arm64 auto
expect "nothing chosen, with Tart" "$rights" "tart softnet" darwin-arm64 ""
expect "native" "sudo true" "tart softnet" darwin-arm64 native
# The password comes last: Homebrew makes sudo forget it.
expect "tart, without Tart" "$formulas
$rights" "brew" darwin-arm64 tart
expect "no Homebrew" "a warning
sudo true" "" darwin-arm64 tart
touch "$work/brew-fails"
expect "Homebrew fails" "$formulas
a warning
sudo true" "brew" darwin-arm64 tart
touch "$work/no-chown"
expect "sudo refuses the rights" "sudo true
sudo chown root $work/bin/softnet
a warning" "tart softnet" darwin-arm64 tart
