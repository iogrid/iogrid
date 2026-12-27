#!/bin/bash
# Builds the programs that iogridd starts natively on a Mac: whisper.cpp, llama.cpp and audio.cpp with Metal, Piper with two
# voices, ffmpeg with only the forms of sound that ai-sound names, and ai-sound itself.
#
# It runs on a Mac with Apple's compiler, in an ordinary order of ioGrid: images/README.md says how. Every source
# is pinned here, by its commit or its SHA-256. What comes out is out/ai-mac-<version>.tar.gz, and its SHA-256 goes
# into daemon/crates/workload-ai/src/list.rs.
#
#   build.sh <version> <folder with ai-sound> [part ...]     parts: whisper llama audio ffmpeg sound piper voices pack
set -euo pipefail

VERSION=${1:?the version of the pack}
SOUND=$(cd "${2:?the folder with ai-sound}" && pwd)
shift 2
[ $# -gt 0 ] || set -- whisper llama audio ffmpeg sound piper voices pack
mkdir -p work out
WORK=$PWD/work OUT=$PWD/out
PACK=$WORK/ai-mac-$VERSION
mkdir -p "$PACK/bin" "$PACK/piper" "$PACK/voices" "$PACK/licences"
JOBS=$(sysctl -n hw.ncpu)
export MACOSX_DEPLOYMENT_TARGET=14.0
export SOURCE_DATE_EPOCH=1700000000 ZERO_AR_DATE=1

# fetch <url> <sha256> <file>
fetch() {
    [ -f "$WORK/$3" ] || curl -sSfL --retry 5 --retry-delay 3 --retry-all-errors -o "$WORK/$3.part" "$1"
    [ -f "$WORK/$3" ] || mv "$WORK/$3.part" "$WORK/$3"
    echo "$2  $WORK/$3" | shasum -a 256 -c - >/dev/null || {
        echo "$3 is another file than the pinned one"
        exit 1
    }
}

# source <repository> <commit> <folder>
source_of() {
    if [ ! -d "$WORK/$3" ]; then
        git init -q "$WORK/$3"
        git -C "$WORK/$3" fetch -q --depth 1 "https://github.com/$1" "$2"
        git -C "$WORK/$3" -c advice.detachedHead=false checkout -q FETCH_HEAD
    fi
    [ "$(git -C "$WORK/$3" rev-parse HEAD)" = "$2" ] || {
        echo "$1 is at another commit than the pinned one"
        exit 1
    }
}

# quietly <name> <command ...>: its words are shown when it fails.
quietly() {
    local log="$OUT/$1.txt"
    shift
    "$@" >>"$log" 2>&1 || {
        tail -40 "$log"
        exit 1
    }
}

need_cmake() {
    command -v cmake >/dev/null && return
    fetch https://github.com/Kitware/CMake/releases/download/v4.1.2/cmake-4.1.2-macos-universal.tar.gz \
        3be85f5b999e327b1ac7d804cbc9acd767059e9f603c42ec2765f6ab68fbd367 cmake.tar.gz
    tar -xf "$WORK/cmake.tar.gz" -C "$WORK"
    PATH="$WORK/cmake-4.1.2-macos-universal/CMake.app/Contents/bin:$PATH"
}

# No library of this Mac but Apple's: the programs run on Macs that have none.
MAC=(-DCMAKE_BUILD_TYPE=Release -DCMAKE_OSX_ARCHITECTURES=arm64 -DCMAKE_OSX_DEPLOYMENT_TARGET=14.0
    -DCMAKE_POLICY_VERSION_MINIMUM=3.5 "-DCMAKE_IGNORE_PREFIX_PATH=/opt/homebrew;/usr/local")
GGML=(-DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF -DGGML_METAL=ON -DGGML_METAL_EMBED_LIBRARY=ON -DGGML_ACCELERATE=ON
    -DGGML_OPENMP=OFF)

whisper() {
    need_cmake
    source_of ggml-org/whisper.cpp 96ec4d9823e9d0211944172da35f9f29134af990 whisper.cpp # v1.9.6
    quietly whisper cmake -S "$WORK/whisper.cpp" -B "$WORK/b-whisper" "${MAC[@]}" "${GGML[@]}" \
        -DWHISPER_COREML=ON -DWHISPER_COREML_ALLOW_FALLBACK=ON -DWHISPER_SDL2=OFF -DWHISPER_CURL=OFF \
        -DWHISPER_BUILD_TESTS=OFF -DWHISPER_BUILD_EXAMPLES=ON -DWHISPER_BUILD_SERVER=ON
    quietly whisper cmake --build "$WORK/b-whisper" --target whisper-server -j "$JOBS"
    cp "$WORK/b-whisper/bin/whisper-server" "$PACK/bin/"
    cp "$WORK/whisper.cpp/LICENSE" "$PACK/licences/whisper.cpp.txt"
    # Tells where somebody speaks (MIT).
    fetch https://huggingface.co/ggml-org/whisper-vad/resolve/main/ggml-silero-v5.1.2.bin \
        29940d98d42b91fbd05ce489f3ecf7c72f0a42f027e4875919a28fb4c04ea2cf silero.bin
    cp "$WORK/silero.bin" "$PACK/bin/silero.bin"
}

llama() {
    need_cmake
    source_of ggml-org/llama.cpp 3aac6b7107c80316abaf2920ec48f579485fca27 llama.cpp # b13728
    quietly llama cmake -S "$WORK/llama.cpp" -B "$WORK/b-llama" "${MAC[@]}" "${GGML[@]}" \
        -DLLAMA_BUILD_NUMBER=13728 -DLLAMA_BUILD_COMMIT=3aac6b7 -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_TESTS=OFF \
        -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_BUILD_APP=OFF -DLLAMA_BUILD_UI=OFF -DLLAMA_USE_PREBUILT_UI=OFF
    quietly llama cmake --build "$WORK/b-llama" --target llama-server -j "$JOBS"
    cp "$WORK/b-llama/bin/llama-server" "$PACK/bin/"
    cp "$WORK/llama.cpp/LICENSE" "$PACK/licences/llama.cpp.txt"
}

# audio.cpp speaks, with only the family of voices that list.rs names. It has no way to fetch or to manage
# models, and no eSpeak. Its own part for the Neural Engine uses what Apple has not published, so it is left out.
audio() {
    need_cmake
    source_of 0xShug0/audio.cpp 488cdc6f4b2e16ce01f000c5d93e717e70c0ff76 audio.cpp # v0.9.9
    quietly audio cmake -S "$WORK/audio.cpp" -B "$WORK/b-audio" "${MAC[@]}" -DGGML_METAL_EMBED_LIBRARY=ON -DGGML_OPENMP=OFF \
        -DENGINE_ENABLE_METAL=ON -DENGINE_ENABLE_NATIVE_CPU=OFF -DENGINE_ENABLE_OPENMP=OFF -DENGINE_ENABLE_ANE=OFF \
        -DENGINE_ENABLE_CUDA=OFF -DENGINE_ENABLE_VULKAN=OFF -DAUDIOCPP_DEPLOYMENT_BUILD=ON \
        -DAUDIOCPP_BUILD_NATIVE_MODEL_MANAGER=OFF -DAUDIOCPP_MODEL_SET=custom -DAUDIOCPP_MODELS=zonos3
    quietly audio cmake --build "$WORK/b-audio" --target audiocpp_server -j "$JOBS"
    cp "$WORK/b-audio/bin/audiocpp_server" "$PACK/bin/"
    cp "$WORK/audio.cpp/LICENSE" "$PACK/licences/audio.cpp.txt"
    for one in cJSON cpp-httplib sentencepiece; do cp "$WORK/audio.cpp/external/$one/LICENSE" "$PACK/licences/$one.txt"; done
    cp "$WORK/audio.cpp/external/utf8proc/LICENSE.md" "$PACK/licences/utf8proc.txt"
}

ffmpeg() {
    fetch https://ffmpeg.org/releases/ffmpeg-9.1.tar.xz 1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433 ffmpeg.tar.xz
    fetch https://downloads.sourceforge.net/project/lame/lame/4.1/lame-4.1.tar.gz 9e429838b6f7d222c1c8b13aba22adf51a3dbb5e85ef835a1a9dc3d17967bb11 lame.tar.gz
    fetch https://ftp.osuosl.org/pub/xiph/releases/opus/opus-1.6.1.tar.gz 6ffcb593207be92584df15b32466ed64bbec99109f007c82205f0194572411a1 opus.tar.gz
    for one in ffmpeg.tar.xz lame.tar.gz opus.tar.gz; do tar -xf "$WORK/$one" -C "$WORK"; done
    local own="$WORK/own"
    (cd "$WORK/lame-4.1" &&
        quietly lame ./configure --prefix="$own" --enable-static --disable-shared --disable-frontend --disable-decoder &&
        quietly lame make -j "$JOBS" install)
    (cd "$WORK/opus-1.6.1" &&
        quietly opus ./configure --prefix="$own" --enable-static --disable-shared --disable-doc --disable-extra-programs &&
        quietly opus make -j "$JOBS" install)
    # Only what ai-sound asks for (images/ai-sound/transcribe.go and speak.go): the less there is, the less a
    # stranger's file can reach. No network, no --enable-gpl: this is under the LGPL 2.1.
    # opus is found by pkg-config, which a Mac does not have; so these four words stand in for it.
    printf '#!/bin/sh\ncase "$*" in\n*--version*) echo 0.29 ;;\n*--exists*opus*) ;;\n*--cflags*opus*) echo "-I%s/include/opus" ;;\n*--libs*opus*) echo "-L%s/lib -lopus -lm" ;;\n*) exit 1 ;;\nesac\n' "$own" "$own" >"$WORK/opus-only"
    chmod +x "$WORK/opus-only"
    (cd "$WORK/ffmpeg-9.1" &&
        quietly ffmpeg ./configure --cc=clang --arch=arm64 --pkg-config="$WORK/opus-only" \
            --extra-cflags="-I$own/include" --extra-ldflags="-L$own/lib" \
            --disable-everything --disable-autodetect --disable-network --disable-doc --disable-debug \
            --disable-ffplay --disable-ffprobe --disable-swscale --disable-avdevice \
            --enable-libmp3lame --enable-libopus --enable-protocol=file,pipe \
            --enable-demuxer=wav,mp3,mov,matroska,ogg,flac,aac,amr,aiff,caf,mpegps,mpegts,pcm_s16le \
            --enable-decoder=mp3,mp3float,mp2,mp2float,aac,aac_latm,alac,flac,vorbis,opus,amrnb,amrwb,ac3,pcm_s8,pcm_u8,pcm_s16le,pcm_s16be,pcm_s24le,pcm_s24be,pcm_s32le,pcm_s32be,pcm_f32le,pcm_f32be,pcm_f64le,pcm_alaw,pcm_mulaw,adpcm_ms,adpcm_ima_wav,adpcm_ima_qt \
            --enable-parser=mpegaudio,aac,aac_latm,flac,opus,vorbis,ac3 \
            --enable-encoder=pcm_s16le,libmp3lame,libopus --enable-muxer=wav,mp3,ogg,opus,pcm_s16le \
            --enable-filter=aresample,aformat,anull,atempo,atrim,abuffer,abuffersink &&
        quietly ffmpeg make -j "$JOBS" ffmpeg)
    cp "$WORK/ffmpeg-9.1/ffmpeg" "$PACK/bin/"
    cp "$WORK/ffmpeg-9.1/COPYING.LGPLv2.1" "$PACK/licences/ffmpeg.txt"
    cp "$WORK/lame-4.1/COPYING" "$PACK/licences/lame.txt"
    cp "$WORK/opus-1.6.1/COPYING" "$PACK/licences/opus.txt"
}

sound() {
    fetch https://go.dev/dl/go1.26.12.darwin-arm64.tar.gz 8b4ad658d0e26c675a8ea1577dd19720e0abaa71d1b74745fb780e271889674d go.tar.gz
    [ -d "$WORK/go" ] || tar -xf "$WORK/go.tar.gz" -C "$WORK"
    (cd "$SOUND" && GOTOOLCHAIN=local GOFLAGS=-buildvcs=false GOPATH="$WORK/gopath" GOCACHE="$WORK/gocache" CGO_ENABLED=0 \
        quietly sound "$WORK/go/bin/go" build -trimpath -ldflags="-s -w" -o "$PACK/bin/ai-sound" .)
}

piper() {
    need_cmake
    source_of rhasspy/piper 38917ffd8c0e219c6581d73e07b30ef1d572fce1 piper # 2023.11.14-2
    source_of rhasspy/piper-phonemize fccd4f335aa68ac0b72600822f34d84363daa2bf piper-phonemize
    source_of rhasspy/espeak-ng 0f65aa301e0d6bae5e172cc74197d32a6182200f espeak-ng
    source_of fmtlib/fmt a0b8a92e3d1532361c2f7feb63babc5c18d00ef2 fmt      # 10.0.0
    source_of gabime/spdlog 7e635fca68d014934b4af8a1cf874f63989352b7 spdlog # v1.12.0
    fetch https://github.com/microsoft/onnxruntime/releases/download/v1.14.1/onnxruntime-osx-arm64-1.14.1.tgz \
        ed75ab93a7950cece7f9f3b2d97507479c359a083f67772ee527c94d0e5cd83c onnxruntime.tgz
    [ -d "$WORK/onnxruntime-osx-arm64-1.14.1" ] || tar -xf "$WORK/onnxruntime.tgz" -C "$WORK"
    local onnx="$WORK/onnxruntime-osx-arm64-1.14.1" own="$WORK/own-piper"
    quietly piper cmake -S "$WORK/espeak-ng" -B "$WORK/b-espeak" "${MAC[@]}" -DCMAKE_INSTALL_PREFIX="$own" \
        -DUSE_ASYNC=OFF -DBUILD_SHARED_LIBS=ON -DUSE_MBROLA=OFF -DUSE_LIBSONIC=OFF -DUSE_LIBPCAUDIO=OFF -DUSE_KLATT=OFF \
        -DUSE_SPEECHPLAYER=OFF -DEXTRA_cmn=ON -DEXTRA_ru=ON
    # The data of the languages is made by several programs that write the same files: one after the other.
    quietly piper cmake --build "$WORK/b-espeak"
    quietly piper cmake --install "$WORK/b-espeak"
    quietly piper cmake -S "$WORK/piper-phonemize" -B "$WORK/b-phonemize" "${MAC[@]}" -DCMAKE_INSTALL_PREFIX="$own" \
        -DONNXRUNTIME_DIR="$onnx" -DESPEAK_NG_DIR="$own"
    quietly piper cmake --build "$WORK/b-phonemize" --target piper_phonemize -j "$JOBS"
    mkdir -p "$own/include/piper-phonemize"
    cp "$WORK"/piper-phonemize/src/*.hpp "$own/include/piper-phonemize/"
    cp -a "$WORK"/b-phonemize/libpiper_phonemize*.dylib "$onnx"/lib/*.dylib "$own/lib/"
    cp -a "$onnx"/include/* "$own/include/"
    quietly piper cmake -S "$WORK/fmt" -B "$WORK/b-fmt" "${MAC[@]}" -DCMAKE_INSTALL_PREFIX="$own" -DFMT_TEST=OFF
    quietly piper cmake --build "$WORK/b-fmt" -j "$JOBS" --target install
    quietly piper cmake -S "$WORK/spdlog" -B "$WORK/b-spdlog" "${MAC[@]}" -DCMAKE_INSTALL_PREFIX="$own"
    quietly piper cmake --build "$WORK/b-spdlog" -j "$JOBS" --target install
    quietly piper cmake -S "$WORK/piper" -B "$WORK/b-piper" "${MAC[@]}" -DFMT_DIR="$own" -DSPDLOG_DIR="$own" -DPIPER_PHONEMIZE_DIR="$own"
    quietly piper cmake --build "$WORK/b-piper" --target piper -j "$JOBS"
    # Every library lies beside the program, under the name that it is asked for.
    cp "$WORK/b-piper/piper" "$PACK/piper/"
    cp -R "$own/share/espeak-ng-data" "$PACK/piper/"
    local again=1 file name from
    while [ "$again" = 1 ]; do
        again=0
        for file in "$PACK"/piper/piper "$PACK"/piper/*.dylib; do
            [ -f "$file" ] || continue
            otool -L "$file" | awk 'NR > 1 { print $1 }' | grep -vE '^(/usr/lib|/System/Library)/' >"$WORK/needs" || true
            while read -r from; do
                name=$(basename "$from")
                [ -f "$PACK/piper/$name" ] || { cp -L "$own/lib/$name" "$PACK/piper/$name" && again=1; }
                [ "$from" = "@loader_path/$name" ] || install_name_tool -change "$from" "@loader_path/$name" "$file" 2>/dev/null
            done <"$WORK/needs"
        done
    done
    for file in "$PACK"/piper/*.dylib; do install_name_tool -id "@loader_path/$(basename "$file")" "$file" 2>/dev/null; done
    cp "$WORK/piper/LICENSE.md" "$PACK/licences/piper.txt"
    cp "$WORK/piper-phonemize/LICENSE.md" "$PACK/licences/piper-phonemize.txt"
    cp "$WORK/espeak-ng/COPYING" "$PACK/licences/espeak-ng.txt"
    cp "$onnx/LICENSE" "$PACK/licences/onnxruntime.txt"
}

voices() {
    local from=https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6/en/en_US
    fetch $from/ljspeech/high/en_US-ljspeech-high.onnx 5d4f08ba6a2a48c44592eed3ce56bf85e9de3dd4e20df90541ae68a8310c029a ljspeech.onnx
    fetch $from/ljspeech/high/en_US-ljspeech-high.onnx.json 7e1f4634af596d83cca997fb7a931ba80b70f8a316a2655ee69c55365e0ace14 ljspeech.onnx.json
    fetch $from/norman/medium/en_US-norman-medium.onnx b9739443232a80a59c7d18810dd856899bf16a7964725f5ab81ea49b1351cb71 norman.onnx
    fetch $from/norman/medium/en_US-norman-medium.onnx.json 6c2db7f558a4a8deb9fe822583c1c5105f6c4e834dd0f9de8ad17a888ee9fe1d norman.onnx.json
    cp "$WORK"/ljspeech.onnx* "$WORK"/norman.onnx* "$PACK/voices/"
}

# What a Mac measures itself with: about 20 seconds that our own voice says, so nobody is in it.
sample() {
    [ ! -f "$PACK/sample.wav" ] || return 0
    printf '%s\n' "The old lighthouse stands on a cliff above the bay, and every evening the keeper climbs one hundred and forty steps to light the lamp. When the fog comes in from the sea, he rings a bell twice in every minute. The boats that are still outside turn slowly toward the sound, and their crews count the seconds until they can see the yellow light between the rocks." >"$PACK/sample.txt"
    # It ends in silence, as the sound of somebody who has finished: only then -fit listens to less than 30 seconds.
    "$PACK/piper/piper" --model "$PACK/voices/norman.onnx" --sentence_silence 0.7 --output_file "$WORK/said.wav" --quiet <"$PACK/sample.txt" >/dev/null
    "$PACK/bin/ffmpeg" -nostdin -v error -i "$WORK/said.wav" -ac 1 -ar 16000 -c:a pcm_s16le -f wav "$PACK/sample.wav"
}

pack() {
    strip -x "$PACK"/bin/whisper-server "$PACK"/bin/llama-server "$PACK"/bin/audiocpp_server "$PACK"/bin/ffmpeg "$PACK"/piper/piper 2>/dev/null
    codesign -s - -f "$PACK"/bin/* "$PACK"/piper/piper "$PACK"/piper/*.dylib 2>/dev/null
    sample
    echo "== libraries that are not Apple's and not in the pack (none is right)"
    otool -L "$PACK"/bin/* "$PACK"/piper/piper "$PACK"/piper/*.dylib | grep -vE '^\s+(/usr/lib|/System/Library|@loader_path)/|:$|silero.bin' || true
    chmod -R u=rwX,go=rX "$PACK"
    # The list of every file goes first: iogridd compares each one with it before it starts anything.
    (cd "$PACK" && find . -type f ! -name files.sha256 | sed 's,^\./,,' | LC_ALL=C sort | tr '\n' '\0' | xargs -0 shasum -a 256 >files.sha256)
    (cd "$WORK" && find "ai-mac-$VERSION" -type f | LC_ALL=C sort >pack.list &&
        tar --uid 0 --gid 0 --no-mac-metadata -cf - -T pack.list | gzip -9n >"$OUT/ai-mac-$VERSION.tar.gz")
    (cd "$OUT" && shasum -a 256 "ai-mac-$VERSION.tar.gz" | tee "ai-mac-$VERSION.tar.gz.sha256")
    shasum -a 256 "$PACK/files.sha256"
    ls -l "$OUT/ai-mac-$VERSION.tar.gz" "$PACK"/bin "$PACK"/piper
}

for part in "$@"; do
    began=$SECONDS
    "$part"
    echo "== $part: $((SECONDS - began)) s"
done
