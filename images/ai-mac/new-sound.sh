#!/bin/bash
# Makes a new pack out of the last one when only ai-sound has changed. The other programs need a Mac and an hour to
# build (build.sh) and stay byte for byte what they were; ai-sound is Go and needs neither: Go's linker signs it as
# codesign -s - does. It is the same Go and the same flags as in build.sh, and every file comes out the same on Linux
# and on a Mac; only the archive around them is packed differently there.
#
#   new-sound.sh <archive of the last pack> <number of the new one> <folder for the new archive>
#
# At the end it says what list.rs has to say about the pack. The models stay in their release (PACK.models).
set -euo pipefail
SUM=(shasum -a 256)
OLD=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
NAME=ai-mac-$2
mkdir -p "$3"
TO=$(cd "$3" && pwd)
HERE=$(cd "$(dirname "$0")" && pwd)
WORK=$TO/work
rm -rf "$WORK"
mkdir "$WORK"

tar -xzf "$OLD" -C "$WORK"
mv "$WORK"/ai-mac-* "$WORK/$NAME"
P=$WORK/$NAME
(cd "$P" && "${SUM[@]}" -c files.sha256 >/dev/null)
(cd "$HERE/../ai-sound" && GOWORK=off GOTOOLCHAIN=go1.26.12 GOFLAGS=-buildvcs=false GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o "$P/bin/ai-sound" .)
chmod -R u=rwX,go=rX "$P"
(cd "$P" && find . -type f ! -name files.sha256 | sed 's,^\./,,' | LC_ALL=C sort | tr '\n' '\0' | xargs -0 "${SUM[@]}" >files.sha256)
case $(tar --version) in
    *GNU*) FORM=(--format=ustar --owner=0 --group=0 --numeric-owner --mtime=@0) ;;
    *) FORM=(--uid 0 --gid 0 --no-mac-metadata) ;;
esac
(cd "$WORK" && find "$NAME" -type f | LC_ALL=C sort >pack.list && tar "${FORM[@]}" -cf - -T pack.list | gzip -9n >"$TO/$NAME.tar.gz")
sum() { "${SUM[@]}" "$1" | cut -c1-64; }
echo "bytes: $(($(wc -c <"$TO/$NAME.tar.gz"))), sha256: $(sum "$TO/$NAME.tar.gz"), files_sha256: $(sum "$P/files.sha256")"
