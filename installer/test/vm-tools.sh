#!/usr/bin/env bash
# What install.sh does for iOS builds on a Mac: whom it asks, and what it does with the
# two tools. The downloads and the commands of macOS are stand-ins, and root is whoever
# runs this. Runs on Linux. Usage: vm-tools.sh
# shellcheck disable=SC2016 # much here is for other shells
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd -P)
fail() { echo "FAILED: $*" >&2; exit 1; }
script=$here/../install.sh

# The functions, and that main uses them.
{
    sed -n '/^ask_about_ios() {/,/^# The network interface and/p' "$script"
    sed -n '/^TOOLS_FROM=/,/^# Get the program/p' "$script"
} >"$work/part.sh"
for name in ask_about_ios get_vm_tools; do
    grep -q "^    $name\$" "$script" || fail "main of install.sh does not use $name"
done
# Root runs no program that the person could have put there.
its_path='PATH=/usr/bin:/bin:/usr/sbin:/sbin'
grep -q -x "$its_path" "$work/part.sh" || fail "the shell of root uses the PATH of the person"
sed -i "s|^$its_path\$|PATH=$work/stand-in:/usr/bin:/bin|" "$work/part.sh"
grep -q '^MAC_PATH=$TOOLS:' "$script" || fail "the folder of the tools is not first in the PATH of the service"
if grep -n -i 'brew install' "$script"; then fail "something comes from Homebrew"; fi

# What the two releases look like.
mkdir -p "$work/make/tart.app/Contents/MacOS" "$work/www" "$work/stand-in"
printf '#!/bin/sh\necho 2.32.1\n' >"$work/make/tart.app/Contents/MacOS/tart"
printf '#!/bin/sh\necho softnet 0.25.0-f9bdedb\n' >"$work/make/softnet"
# As careless as an archive can be.
chmod 777 "$work/make/softnet" "$work/make/tart.app/Contents/MacOS/tart"
tar -czf "$work/www/tart.tar.gz" -C "$work/make" tart.app
tar -czf "$work/www/softnet.tar.gz" -C "$work/make" softnet
sum() { sha256sum "$1" | cut -c1-64; }

# The commands of macOS, for the shell of root too.
cat >"$work/stand-in/stat" <<'EOF'
#!/bin/sh
# -f %u or %Lp, the way macOS has it. Whoever runs this is root here.
case "$2" in
    %u) if [ "$(/usr/bin/stat -c %u "$3")" = "$(/usr/bin/id -u)" ] || [ "$3" = / ]; then echo 0; else echo 501; fi ;;
    %Lp) /usr/bin/stat -c %a "$3" ;;
esac
EOF
cat >"$work/stand-in/shasum" <<'EOF'
#!/bin/sh
exec sha256sum "$3"
EOF
cat >"$work/stand-in/chown" <<'EOF'
#!/bin/sh
echo "chown $*" >>"$TEST/calls"
EOF
cat >"$work/stand-in/sudo" <<'EOF'
#!/bin/sh
echo "sudo $1" >>"$TEST/calls"
[ ! -e "$TEST/no-sudo" ] || exit 1
exec "$@"
EOF
chmod +x "$work"/stand-in/*

tools=$work/usr/local/libexec/iogrid

# phones: the program runs Android phones on a Mac with 8 GB. android: it is on in the settings.
# less: so many bytes less than whole GB, as a virtual Mac may report.
xcode='' group=450 free=500 knows=1 phones=1 android='' less=0
# run <os-arch> <macOS> <GB of memory> <ios_runner in the settings, or nothing> <answer, or -:
# nobody is there> <IOGRID_IOS_RUNNER, or nothing>. $said and $calls become what happened. "y n" answers
# two questions. $sleep is a line of the settings, $keeps is IOGRID_KEEP_AWAKE, and $awake what becomes of it.
sleep='' keeps=''
run() {
    rm -rf "$work/state" "$work/tmp"
    mkdir "$work/state" "$work/tmp"
    : >"$work/calls"
    : >"$work/said"
    [ -z "$4" ] || echo "ios_runner = \"$4\"" >"$work/state/config.toml"
    [ -z "$android" ] || echo "android_builds = $android" >>"$work/state/config.toml"
    [ -z "$sleep" ] || echo "$sleep" >>"$work/state/config.toml"
    cat >"$work/run.sh" <<EOF
set -eu
OS=${1%-*} ARCH=${1#*-} STATE=$work/state ADOPT= WORK=$work/tmp TOOLS=$tools
ME=me PERSON=me SERVICE_USER=_iogrid IOGRID_IOS_RUNNER=$6 KNOWS_TOOLS=$knows KNOWS_PHONES=$phones WANT_PROGRAMS= IOGRID_KEEP_AWAKE=$keeps
say() { echo "\$*" >>"$work/said"; }
warn() { echo "warning: \$*" >>"$work/said"; }
die() { exit 1; }
id() { case "\$*" in "-g _iogrid") echo $group ;; -u) echo 501 ;; *) exit 9 ;; esac; }
sw_vers() { echo $2.5.1; }
sysctl() { echo $(($3 * 1073741824 - less)); }
df() { printf 'Filesystem 1024-blocks Used Available Capacity Mounted\n/dev/disk3s1 1 1 %s 1%% /\n' $((free * 1048576)); }
# Which Xcode the Mac has.
plutil() {
    [ "\$*" = "-extract CFBundleShortVersionString raw /Applications/Xcode.app/Contents/version.plist" ] || exit 9
    [ -n "$xcode" ] && echo "$xcode"
}
as_user() { [ "\$1" = _iogrid ] || exit 9; shift; "\$@"; }
read_config() { said=\$(cat "\$1/config.toml" 2>/dev/null) || true; }
download() {
    echo "get \$1" >>"$work/calls"
    [ ! -e "$work/offline" ] && cp "$work/www/\$(basename "\$1")" "\$2"
}
. "$work/part.sh"
can_answer() { [ "$5" != - ]; }
answers='$5'
answer_to() { printf '%s' "\$1" >>"$work/question"; reply=\${answers%% *} answers=\${answers#* }; }
TART_SUM=$(sum "$work/www/tart.tar.gz")
choose=\$(choose_softnet; echo "\$SOFTNET \$SOFTNET_SUM")
echo "\$choose" >"$work/softnet-is"
choose_softnet() { SOFTNET=\${choose% *} SOFTNET_SUM=\${SUM_IS_WRONG:-$(sum "$work/www/softnet.tar.gz")}; }
ask_about_ios
echo "\$IOGRID_KEEP_AWAKE" >"$work/awake"
# What "configure" does with the answer.
kept=\$(grep '^android' "\$STATE/config.toml" 2>/dev/null) || true
[ -z "\$IOGRID_IOS_RUNNER" ] || printf 'ios_runner = "%s"\n%s\n' "\$IOGRID_IOS_RUNNER" "\$kept" >"\$STATE/config.toml"
[ -z "\$ANDROID" ] || echo "android_builds = \$ANDROID" >>"\$STATE/config.toml"
get_vm_tools
hint=\$(ios_hint)
[ -z "\$hint" ] || say "\$hint"
EOF
    rm -f "$work/question"
    # As "curl | sh" runs it: the shell of the system, not bash.
    env "TEST=$work" "PATH=$work/stand-in:$PATH" sh "$work/run.sh" || fail "it ends the installation"
    awake=$(cat "$work/awake")
    calls=$(cat "$work/calls")
    said=$(cat "$work/said")
    choice=$(sed -n 's/^ios_runner = "\(.*\)"$/\1/p' "$work/state/config.toml" 2>/dev/null || true)
    runs_phones=$(grep -c '^android_builds = true$' "$work/state/config.toml" 2>/dev/null || true)
}
nothing_new() { [ -z "$calls" ] || fail "$1: $calls"; }
# is_ready <what it lacks>: and not how to switch on what this Mac cannot do.
is_ready() {
    case "$said" in
        *IOGRID_IOS_RUNNER* | *"iogridd connect"*) fail "it names a setting that does not help: $said" ;;
        *"Building apps and running phones needs $1. It is ready for sharing its network"*) ;;
        *) fail "it does not say '$1': $said" ;;
    esac
}

# ---- whom it asks ----

run linux-arm64 26 64 "" y ""
if [ -e "$work/question" ] || [ -n "$choice" ]; then fail "it asks on Linux"; fi
nothing_new "Linux"
run darwin-amd64 15 64 "" y ""
[ ! -e "$work/question" ] || fail "it asks on a Mac with an Intel processor"
is_ready "an Apple chip, and this Mac has none"
while read -r major memory why; do
    run darwin-arm64 "$major" "$memory" "" y ""
    [ ! -e "$work/question" ] || fail "it asks on a Mac that cannot build: $why"
    [ "$choice" = off ] || fail "a Mac that cannot build: $why"
    is_ready "$why"
    # The next installation finds the choice, and it is still too small.
    run darwin-arm64 "$major" "$memory" off - ""
    is_ready "$why"
done <<'EOF'
26 4 8 GB of memory, and this Mac has 4
14 8 macOS 15 or newer, and this Mac has 14
14 64 macOS 15 or newer, and this Mac has 14
EOF
run darwin-arm64 26 16 off - ""
[ -z "$said" ] || fail "a Mac whose owner said no hears again of it: $said"
# The program rounds up. So must this, or the owner says yes here to something else than what then runs.
less=100000000
run darwin-arm64 26 16 "" n ""
grep -q "8 GB of memory" "$work/question" || fail "a little less than 16 GB is a small Mac here, and none in the program"
run darwin-arm64 26 8 "" n ""
grep -q "This Mac has 8 GB: it runs Android phones" "$work/question" || fail "a little less than 8 GB is too small here, and not in the program"
less=0
echo "passed: it asks only where builds are possible, and says why where they are not"

for reply in "" n no what; do
    run darwin-arm64 26 16 "" "$reply" ""
    [ "$choice" = off ] || fail "the answer '$reply' is no yes"
    nothing_new "the answer '$reply'"
done
for word in "Programs of strangers" "8 GB of memory" "closed virtual machine" "administrator rights" \
    "85 % of what a customer pays" "test network" "no value today" "an hour or more" awake "has checked"; do
    grep -q "$word" "$work/question" || fail "the question does not name: $word"
done
if grep -q 'Nobody can order\|GB free' "$work/question"; then fail "the question: $(cat "$work/question")"; fi
case "$said" in *"so it earns nothing"*"iogridd connect"*) ;; *) fail "it does not say how to switch them on" ;; esac
# A program without the third service has neither that word nor a switch for the network.
knows=0
run darwin-arm64 26 16 "" n ""
case "$said" in
    *"iogridd connect"*) fail "it names a command that its program does not have" ;;
    *"so it earns nothing"*"IOGRID_IOS_RUNNER=tart"*) ;;
    *) fail "it does not say how to switch them on: $said" ;;
esac
run darwin-arm64 26 4 "" - ""
case "$said" in
    *"needs 8 GB of memory, and this Mac has 4. Today it earns nothing."*) ;;
    *) fail "a program without the switch: $said" ;;
esac
knows=1
run darwin-arm64 26 16 "" - ""
[ "$choice" = off ] || fail "nobody was there to say yes"
nothing_new "nobody was there"
echo "passed: only an explicit yes switches them on"

# ---- it stays awake for them, and its owner can say no ----

for memory in 16 8; do
    # asked <what> <1: there is the question about the sleep, 0: not> <what is given to the program>
    asked() {
        [ "$(grep -c "May this Mac stay awake while it is plugged in?" "$work/question")" = "$2" ] || fail "$1: the question"
        [ "$awake" = "$3" ] || fail "$1: the program gets '$awake'"
    }
    run darwin-arm64 26 $memory "" "y n" ""
    asked "a no to staying awake" 1 0
    run darwin-arm64 26 $memory "" "y y" ""
    asked "a yes is no more than what is so without a word" 1 ""
    run darwin-arm64 26 $memory "" "n n" ""
    asked "whoever wants no builds" 0 ""
    grep -q "the charger it stays awake by itself" "$work/question" || fail "it does not say that it stays awake"
    keeps=1
    run darwin-arm64 26 $memory "" "y n" ""
    asked "he has said it with the command" 0 1
    keeps='' sleep="keep_awake = true"
    run darwin-arm64 26 $memory "" "y n" ""
    asked "he has said yes before" 0 ""
    sleep="may_sleep = true"
    run darwin-arm64 26 $memory "" "y y" ""
    asked "he has said no before" 0 ""
    case "$said" in *"This Mac may sleep, as you have said, and hears of no order then."*) ;; *) fail "his no: $said" ;; esac
    sleep=''
done
rm -rf "${work:?}/usr"
echo "passed: whoever says yes to builds is asked whether it stays awake for them"

# ---- a Mac that runs Android phones and nothing else ----

# phones_are <on|off> <what>: and builds are off in any case.
phones_are() {
    [ "$choice" = off ] || fail "$2: builds are $choice"
    [ "$runs_phones" = "$([ "$1" = on ] && echo 1 || echo 0)" ] || fail "$2: the phones are not $1"
}
only="This Mac has 8 GB: it runs Android phones. Building apps and iPhones need 16."
# How it says it when nothing is on yet.
says_how() {
    case "$said" in *"$only"*"so it earns nothing. To switch the phones on: iogridd connect") ;; *) fail "$1: it says $said" ;; esac
    if grep -q "sharing its network\|IOGRID_IOS_RUNNER" "$work/said"; then fail "$1: it says $said"; fi
}
for reply in "" n -; do
    run darwin-arm64 26 8 "" "$reply" ""
    phones_are off "the answer '$reply'"
    nothing_new "a small Mac, and the answer '$reply'"
    says_how "the answer '$reply'"
done
run darwin-arm64 15 8 "" y ""
phones_are on "after a yes"
if grep -qv "^Getting the tools for Android phones: \|it keeps Android phones away from" "$work/said"; then fail "after a yes: $said"; fi
[ -u "$tools/softnet" ] || fail "after a yes: no tools"
question=$(tr -s ' \n' ' ' <"$work/question")
for words in "$only" "takes 4 GB of memory and up to 4 processors" "5 GB of the disk for good. 45 GB have to be free" \
    "Rosetta" "One runs at a time" "85 % of what a customer pays" "no value today" "has checked this Mac" "administrator rights" \
    "Run Android phones for others on this Mac?"; do
    case "$question" in *"$words"*) ;; *) fail "the question to a small Mac does not name: $words" ;; esac
done
case "$question" in *"GB free"* | *"Xcode"* | *"a build"*) fail "the question to a small Mac: $question" ;; esac
free=44
run darwin-arm64 26 8 "" n ""
grep -q "This Mac has 44 GB free. Until you make room it runs no phone" "$work/question" \
    || fail "the disk of a small Mac is too full, and the question does not say so"
free=500
rm -rf "${work:?}/usr"
# It was connected when nothing ran on it, and builds were off then without a question.
run darwin-arm64 26 8 off y ""
[ ! -e "$work/question" ] || fail "an update asks the owner of a small Mac"
phones_are off "an update of a small Mac"
nothing_new "an update of a small Mac"
says_how "an update of a small Mac"
android=true
run darwin-arm64 26 8 off - ""
phones_are on "an update of a small Mac with phones"
case "$said" in *"earns nothing"* | *"iogridd connect"*) fail "a small Mac with phones: it says $said" ;; esac
android=
rm -rf "${work:?}/usr"
# Its owner wants what it cannot do: it gets no tools for that, and hears what it can do.
run darwin-arm64 26 8 "" - tart
nothing_new "builds on a small Mac"
says_how "builds on a small Mac"
phones=0
run darwin-arm64 26 8 "" y ""
case "$said" in *"it runs Android phones, from version 0.1.9 of the program on. This one is older"*) ;; *) fail "an older program on a small Mac: $said" ;; esac
phones=1
rm -rf "${work:?}/usr"
echo "passed: a Mac with 8 GB is asked for Android phones alone, and never gets builds"

# <macOS> <Xcode of the Mac, or none> <what is downloaded> <what has to be free>
while read -r major has downloaded free; do
    xcode=${has#none}
    run darwin-arm64 "$major" 16 "" n ""
    grep -A1 "$free GB have to be free" "$work/question" | grep -q " $downloaded GB" \
        || fail "the question for macOS $major with Xcode $has: $(cat "$work/question")"
done <<'EOF'
26 26.5 36 90
27 26.0 36 90
26 none 69 125
26 99.1 69 125
15 26.5 69 125
EOF
xcode=26.5 free=89
run darwin-arm64 26 16 "" n ""
grep -q "This Mac has 89 GB free. Until you make room it builds nothing" "$work/question" \
    || fail "the disk is too full, and the question does not say so"
free=90
run darwin-arm64 26 16 "" n ""
if grep -q "GB free" "$work/question"; then fail "there is room enough, and the question says there is not"; fi
xcode='' free=500
echo "passed: the question names what this Mac needs, and what it lacks"

for old in off native tart; do
    run darwin-arm64 26 16 "$old" y ""
    if [ -e "$work/question" ] || [ "$choice" != "$old" ]; then fail "an update asks again, or changes '$old'"; fi
done
rm -rf "${work:?}/usr"
# An older installer wrote this for everybody, and Tart on the PATH then was enough.
run darwin-arm64 26 16 auto - ""
[ "$choice" = off ] || fail "an update switches them on"
nothing_new "an update"
echo "passed: an update keeps what was chosen, and switches nothing on"

# ---- the tools ----

expect_tools() {
    [ -x "$tools/tart.app/Contents/MacOS/tart" ] || fail "$1: no Tart"
    [ "$(/usr/bin/stat -c %a "$tools/softnet")" = 4750 ] || fail "$1: the rights of Softnet"
    [ -z "$(find "$tools" -perm /022 ! -type l)" ] || fail "$1: others can change $(find "$tools" -perm /022)"
    [ ! -e "$tools.new" ] || fail "$1: half a folder is left"
}
no_tools() { [ ! -e "$tools" ] || fail "$1: there are tools"; }

run darwin-arm64 26 16 "" yes ""
[ "$choice" = tart ] || fail "a yes is not enough"
expect_tools "after a yes"
from=https://github.com/openai
[ "$calls" = "get $from/tart/releases/download/2.32.1/tart.tar.gz
get $from/softnet/releases/download/0.25.0/softnet.tar.gz
sudo /bin/sh
chown -R root:wheel $tools.new
chown root:450 $tools.new/softnet" ] || fail "after a yes: $calls"
echo "passed: after a yes the tools are in a folder of root"

run darwin-arm64 26 16 tart - ""
nothing_new "an update with the tools in place"
chmod 700 "$tools/softnet"
run darwin-arm64 26 16 tart - ""
expect_tools "Softnet had lost its rights"
group=451
run darwin-arm64 26 16 tart - ""
case "$calls" in *"chown root:451 $tools.new/softnet"*) ;; *) fail "the account has another number now: $calls" ;; esac
group=450
rm -rf "${work:?}/usr"
run darwin-arm64 26 16 "" - tart
expect_tools "IOGRID_IOS_RUNNER=tart"
echo "passed: they come once, and again when something is wrong with them"

for major in 15 26 27; do
    run darwin-arm64 $major 16 tart - ""
    cat "$work/softnet-is"
done >"$work/versions"
cat >"$work/expected" <<'EOF'
0.23.0 b5daa4e5efaef3c2716f872dcda3961a35b2bddcdf03fe630ac3db0ab8156f3e
0.25.0 5a2e8ef779f0a2169b88d273ee806c0d64321ec7714c0dc99bf217523ae9b008
0.25.0 5a2e8ef779f0a2169b88d273ee806c0d64321ec7714c0dc99bf217523ae9b008
EOF
cmp "$work/versions" "$work/expected" || fail "the versions of Softnet"
echo "passed: each macOS gets the Softnet that it can run"

# failure <label> <what it says>
failure() {
    run darwin-arm64 26 16 tart - ""
    case "$said" in *"$2"*"iOS builds stay off"*"tries it again"*) ;; *) fail "$1: it says $said" ;; esac
    [ ! -e "$tools.new/softnet" ] || [ ! -u "$tools.new/softnet" ] || fail "$1: rights for something unknown"
}
rm -rf "${work:?}/usr"
touch "$work/offline"
failure "no network" "The download of Tart and Softnet failed."
# An older program does not get them later.
knows=0
run darwin-arm64 26 16 tart - ""
case "$said" in *"iOS builds stay off. Run this installer again."*) ;; *) fail "an older program: it says $said" ;; esac
knows=1
rm "$work/offline"
touch "$work/no-sudo"
failure "sudo refuses" "could not be put into $tools"
rm "$work/no-sudo"
export SUM_IS_WRONG=0000
failure "another file" "could not be put into $tools"
unset SUM_IS_WRONG
no_tools "failures"
# The folder above is the person's own: he could put another program there.
mkdir -p "$work/usr/local/libexec"
chmod 775 "$work/usr/local"
failure "a folder that others can change" "could not be put into $tools"
no_tools "a folder that others can change"
chmod 755 "$work/usr/local"
chmod 775 "$work/usr/local/libexec"
failure "a folder that others can change, right above" "could not be put into $tools"
no_tools "a folder that others can change, right above"
chmod 755 "$work/usr/local/libexec"
echo "passed: without the right files, or a safe place, builds stay off"

# The tools of before stay when something fails.
run darwin-arm64 26 16 tart - ""
expect_tools "now it works"
echo "another release" >"$tools/made-of"
touch "$work/offline"
run darwin-arm64 26 16 tart - ""
[ -u "$tools/softnet" ] || fail "a failed update takes the tools away"
echo "passed: a failed update keeps the old tools"
