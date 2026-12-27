#!/bin/bash
# Makes the folder of a release for Macs: the files that daemon/crates/workload-ai/src/list.rs names, each one
# compared with its size and its SHA-256 there, and in pieces of 2,000,000,000 bytes where it is larger, because
# GitHub takes no file of 2 GiB. The pack (build.sh) has to be in the folder already, or it is said that it is missing.
# Beside them go the licences and the sources that have to be given on with them. Then everything in the folder goes
# into the release with the name of the pack, for example ai-mac-1.
#
#   release.sh <folder> [file ...]     without names: all of them, about 15 GB
set -euo pipefail
TO=${1:?the folder}
shift
HERE=$(cd "$(dirname "$0")" && pwd)
LIST=$HERE/../../daemon/crates/workload-ai/src/list.rs
PIECE=2000000000
mkdir -p "$TO"
cd "$TO"

bad=0
while read -r name bytes sum; do
    [ $# = 0 ] || case " $* " in *" $name "*) ;; *) continue ;; esac
    from=$(sed -n "s|^$name ||p" "$HERE/models.txt")
    if [ -f "$name.done" ]; then continue; fi
    if [ ! -f "$name" ] && [ -n "$from" ]; then
        curl -sSfL --retry 9 --retry-all-errors -C - -o "$name.coming" "https://huggingface.co/$from"
        mv "$name.coming" "$name"
    fi
    if [ ! -f "$name" ] || [ "$(wc -c <"$name" | tr -d ' ')" != "$bytes" ] || ! echo "$sum  $name" | shasum -a 256 -c - >/dev/null 2>&1; then
        echo "$name is missing, or it is another file than the one in list.rs"
        bad=1
        continue
    fi
    if [ "$bytes" -gt "$PIECE" ]; then
        n=0
        while [ $((n * PIECE)) -lt "$bytes" ]; do
            tail -c "+$((n * PIECE + 1))" "$name" | head -c "$PIECE" >"$name.part$((n + 1))" || true
            n=$((n + 1))
        done
        rm "$name"
        touch "$name.done"
    fi
    echo "$name is there"
done < <(awk -F'"' '/^ *name: /{n=$2} /^ *bytes: /{gsub(/[^0-9]/, ""); b=$0} /^ *sha256: /{print n, b, $2}' "$LIST")
[ $bad = 0 ] || exit 1
# FFmpeg and LAME are under the LGPL: whoever gets the program from here gets its source here too. The third file
# belongs to ONNX Runtime, which has parts of many others in it.
while read -r name sum from; do
    [ -f "$name" ] || curl -sSfL --retry 9 --retry-all-errors -o "$name" "$from"
    echo "$sum  $name" | shasum -a 256 -c -
done <<'END'
ffmpeg-9.1.tar.xz 1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433 https://ffmpeg.org/releases/ffmpeg-9.1.tar.xz
lame-4.1.tar.gz 9e429838b6f7d222c1c8b13aba22adf51a3dbb5e85ef835a1a9dc3d17967bb11 https://downloads.sourceforge.net/project/lame/lame/4.1/lame-4.1.tar.gz
onnxruntime-ThirdPartyNotices.txt cc63920441c5681cfb1663caf1de1858349b517fc1bed9ca669a85bc526cd13e https://raw.githubusercontent.com/microsoft/onnxruntime/v1.14.1/ThirdPartyNotices.txt
END
cp "$HERE/licences.txt" LICENCES.txt
rm -f ./*.done
find . -type f ! -name SHA256SUMS ! -name KEEP | sed 's|^\./||' | LC_ALL=C sort | tr '\n' '\0' | xargs -0 shasum -a 256 >SHA256SUMS
ls -l
