#!/bin/bash
# Tries ioGrid's own programs for AI on a Mac, all of it: builds the pack, puts its checksums into the list of
# iogridd, builds iogridd, and lets it fetch, measure and answer with real models, each program in its sandbox.
# It runs in an ordinary order of ioGrid (images/README.md), so in a virtual machine: its speed says nothing, and
# the graphics chip there cannot do all that a real one can. That one is measured by the Mac itself.
#
#   try.sh [part ...]     in the folder of the repository; parts: tools pack list program models all listens voices tests
#
# With next in place of pack it takes the last pack out of its release and changes only ai-sound (new-sound.sh). That
# saves the hour of building, and it tries the very files that are published.
set -uo pipefail
[ $# -gt 0 ] || set -- tools pack list program models all listens voices tests
R=$(pwd -P)
B=/private/var/tmp/iogrid-ai
NAME=ai-mac-3
# The release that has the models, as PACK.models says it.
MODELS=ai-mac-1
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 CARGO_TERM_COLOR=never
# iogridd reads whole files again and again: a program without any optimization is too slow for that.
export CARGO_PROFILE_DEV_OPT_LEVEL=1 CARGO_PROFILE_DEV_DEBUG=0 VERGEN_GIT_SHA=${VERGEN_GIT_SHA:-try}
mkdir -p out "$B/files/$NAME" "$B/files/$MODELS"

# quiet <name> <command ...>: a long log stays in a file, and its end is shown when the step fails.
quiet() {
    local log="out/$1.log"
    shift
    "$@" >"$log" 2>&1 || {
        tail -n 60 "$log"
        return 1
    }
}

tools() {
    quiet tools brew install rustup protobuf || return 1
    (cd daemon && PATH="$(brew --prefix rustup)/bin:$PATH" rustup toolchain install) >out/rust.log 2>&1
}

# The parts of the repository that do not depend on the pack are built beside it.
pack() {
    (cd daemon && CARGO_BUILD_JOBS=2 cargo build --locked -p iogrid-core --bin iogridd >"$R/out/first.log" 2>&1) &
    for part in whisper transcribe llama audio ffmpeg sound pack; do
        bash images/ai-mac/build.sh "${NAME##*-}" images/ai-sound "$part" || return 1
    done
    wait
}

next() {
    local last=ai-mac-$((${NAME##*-} - 1))
    quiet go brew install go || return 1
    curl -sSfL --retry 9 --retry-all-errors -o "out/$last.tar.gz" "https://releases.iogrid.org/$last/$last.tar.gz" || return 1
    quiet next bash images/ai-mac/new-sound.sh "out/$last.tar.gz" "${NAME##*-}" out || return 1
    tail -n 1 out/next.log
    mkdir -p work && mv "out/work/$NAME" work/ || return 1
    grep -q "files_sha256: \"$(shasum -a 256 "work/$NAME/files.sha256" | cut -c1-64)\"" daemon/crates/workload-ai/src/list.rs &&
        echo "every file is the one that list.rs names" || echo "list.rs names other files"
}

# What list.rs has to say about this pack.
list() {
    local bytes sum files
    bytes=$(stat -f %z "out/$NAME.tar.gz")
    sum=$(shasum -a 256 "out/$NAME.tar.gz" | cut -c1-64)
    files=$(shasum -a 256 "work/$NAME/files.sha256" | cut -c1-64)
    echo "bytes: $bytes, sha256: $sum, files_sha256: $files"
    perl -0pi -e "s/(name: \"$NAME.tar.gz\",\\s+bytes: )[0-9_]+(,\\s+sha256: \")[0-9a-f]{64}/\${1}$bytes\${2}$sum/; s/(files_sha256: \")[0-9a-f]{64}/\${1}$files/" \
        daemon/crates/workload-ai/src/list.rs
    grep -A9 'pub const PACK' daemon/crates/workload-ai/src/list.rs
    cp "out/$NAME.tar.gz" "$B/files/$NAME/"
}

program() {
    (cd daemon && quiet_in ../out/program.log cargo build --locked -p iogrid-core --bin iogridd)
}
quiet_in() {
    local log=$1
    shift
    "$@" >"$log" 2>&1 || {
        tail -n 60 "$log"
        return 1
    }
}

# in_time <part>: a part that stands still costs minutes and not the whole order. It is ended with all that it has
# started, and says what its last words were.
in_time() {
    local most=600 part clock rc
    case $1 in pack) most=3600 ;; models) most=2400 ;; all) most=2400 ;; esac
    set -m
    "$1" &
    part=$!
    (
        sleep $most
        echo "$1 has not ended after $most s. What still runs:"
        ps -A -o pid,ppid,pgid,etime,command | awk -v g=$part '$3 == g' | cut -c1-200
        for log in out/*.log; do echo "-- $log"; tail -n 5 "$log"; done
        kill -KILL -- -$part
    ) &
    clock=$!
    set +m
    wait $part
    rc=$?
    kill -- -$clock 2>/dev/null
    wait $clock 2>/dev/null
    return $rc
}

# get <file>: iogridd compares it with its list, so nothing is compared here.
get() { curl -sSfL --retry 9 --retry-all-errors -C - -o "$B/files/$MODELS/$1" "https://huggingface.co/$(sed -n "s|^$1 ||p" images/ai-mac/models.txt)"; }
models() {
    local one
    for one in cohere-transcribe-2.0-Q8_0.gguf ggml-small.en.bin ggml-small.en-encoder.mlmodelc.zip backbone-ptq.gguf zac-keep2.gguf spk-encoder.gguf \
        zonos3-savannah.codes.npy zonos3-wyatt.codes.npy; do
        get $one || return 1
    done
    ls -l "$B/files/$MODELS"
}

# What the service would hear, and one answer of each model that works.
all() {
    python3 -m http.server 8899 --bind 127.0.0.1 --directory "$B/files" >out/server.log 2>&1 &
    local server=$!
    (cd daemon && AI_TRY_FOLDER=$B/ai AI_TRY_FROM=http://127.0.0.1:8899 AI_TRY_IOGRIDD=$PWD/target/debug/iogridd \
        cargo test --locked -p iogrid-core --lib everything_on_a_mac -- --ignored --nocapture 2>&1 | grep -vE '^ +(Compiling|Finished)')
    local rc=$?
    kill $server
    echo "what is left:"
    ls "$B/ai" "$B/ai/run" "$B/ai/models"
    return $rc
}

# boxed <scratch> <model> <command ...>: as iogridd starts a program, by hand. Only behind a &, for it becomes the program.
boxed() {
    local scratch=$1 model=$2
    shift 2
    mkdir -p "$scratch"
    ulimit -f 0 -c 0
    cd "$scratch" && exec env -i PATH="$scratch" HOME="$scratch" TMPDIR="$scratch" /usr/bin/sandbox-exec \
        -D PACK="$R/work/$NAME" -D MODEL="$model" -D SCRATCH="$scratch" -f "$R/daemon/crates/workload-ai/src/native.sb" "$@"
}
ready() { # <socket> <process>
    local n=0
    until curl -sf -m 4 -o /dev/null --unix-socket "$1" http://x/health; do
        n=$((n + 1))
        [ $n -lt 400 ] && kill -0 "$2" 2>/dev/null || return 1
        sleep 1
    done
}
# The virtual machine has 8 GB of memory, so iogridd would not take the largest listener there. It is started by hand, first
# on the virtual graphics chip and then on the processor.
listens() {
    local P=$R/work/$NAME M=$B/files/$MODELS way w it
    for way in "" --processor; do
        w=$B/listens$way
        boxed "$w" "$M" "$P/bin/ai-sound" transcribe -longest 15m -listen "unix:$w/ai.sock" -at-once 1 -scratch "$w" -ffmpeg "$P/bin/ffmpeg" -warm "$P/sample.wav" -- \
            "$P/bin/transcribe-server" --model "$M/cohere-transcribe-2.0-Q8_0.gguf" $way --host "{socket}" &
        it=$!
        if ready "$w/ai.sock" $it; then
            echo "said: $(cat "$P/sample.txt")"
            for language in en ru; do
                curl -s -m 200 --unix-socket "$w/ai.sock" http://x/v1/audio/transcriptions -F "file=@$P/sample.wav" -F language=$language -F "prompt=a word before" \
                    -w " | %{http_code} after %{time_total} s ${way:-on the graphics chip}\n" | cut -c1-900
            done
            ps -A -o rss=,comm= | grep transcribe-server
            footprint transcribe-server 2>/dev/null | grep -i "footprint:" | head -2
        else
            echo "it does not listen ${way:-on the graphics chip}"
        fi
        kill $it 2>/dev/null
        wait $it 2>/dev/null
    done
}

# The virtual graphics chip lacks an operation that ZONOS3 needs (NORM). So here it speaks on the processor, and whisper writes it down.
voices() {
    local P=$R/work/$NAME M=$B/files/$MODELS s=$B/speaks w=$B/hears one text
    boxed "$s" "$M" "$P/bin/ai-sound" speak -listen "unix:$s/ai.sock" -at-once 1 -scratch "$s" -ffmpeg "$P/bin/ffmpeg" \
        -voice-as reference_codes_file -rate 44100 -voice "savannah=$M/zonos3-savannah.codes.npy" -voice "wyatt=$M/zonos3-wyatt.codes.npy" \
        -louder savannah=13 -louder wyatt=3.7 -- \
        "$P/bin/audiocpp_server" --model "$M/backbone-ptq.gguf" --family zonos3 --model-id voice --mode streaming --backend cpu --no-ui --host "unix:{socket}" &
    local speaks=$!
    boxed "$w" "$M" "$P/bin/ai-sound" transcribe -listen "unix:$w/ai.sock" -at-once 1 -scratch "$w" -ffmpeg "$P/bin/ffmpeg" -fit -- \
        "$P/bin/whisper-server" --model "$M/ggml-small.en.bin" --host "{socket}" --language en --beam-size 5 --best-of 5 --no-fallback &
    local hears=$!
    ready "$s/ai.sock" $speaks && ready "$w/ai.sock" $hears || return 1
    for one in savannah wyatt; do
        for text in "Take your time. There is no wrong answer here." "In 2026 it cost \$25.50, that is 10% more."; do
            curl -s -m 200 --unix-socket "$s/ai.sock" http://x/v1/audio/speech -H 'Content-Type: application/json' \
                --data-raw "{\"input\":\"$text\",\"voice\":\"$one\"}" -o "out/$one.mp3" -w "$one: %{http_code}, first byte %{time_starttransfer} s, all %{time_total} s, %{size_download} bytes\n"
            curl -s -m 200 --unix-socket "$w/ai.sock" http://x/v1/audio/transcriptions -F "file=@out/$one.mp3" -F language=en | cut -c1-200
            echo
        done
    done
    kill $speaks $hears
    wait
}

tests() {
    (cd daemon && quiet_in ../out/tests.log cargo test --locked --lib -p iogrid-core -p iogrid-workload-ai -p iogrid-workload-program)
    echo "tests: exit $?"
    grep -E '^test result|FAILED|panicked' out/tests.log
    (cd daemon && quiet_in ../out/clippy.log cargo clippy --locked --all-targets -p iogrid-core -p iogrid-workload-ai -- -D warnings)
    echo "clippy: exit $?"
}

bad=0
for part in "$@"; do
    began=$SECONDS
    in_time "$part"
    rc=$?
    [ "$part" != tools ] || PATH="$(brew --prefix rustup)/bin:$PATH"
    echo "== $part: exit $rc after $((SECONDS - began)) s"
    [ $rc = 0 ] || bad=1
    case "$part-$rc" in tools-0 | pack-0 | next-0 | list-0 | program-0 | models-0 | all-* | listens-* | voices-* | tests-*) ;; *) exit 1 ;; esac
done
rm -rf "$B"
exit $bad
