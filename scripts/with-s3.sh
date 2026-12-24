#!/usr/bin/env bash
# with-s3.sh — run a command beside a throwaway S3 server.
#
# Usage: scripts/with-s3.sh <command...>
#   The command gets BUILD_GATEWAY_TEST_S3_ENDPOINT. Behind it is a SeaweedFS with
#   the bucket "builds" and the key id "test" with the secret "test-secret".
#
# SeaweedFS is one program without dependencies. `go install` refuses it (its
# go.mod has a replace line), so this takes the published binary, pinned by its
# checksum, and keeps it in WEED_DIR (default ~/.cache/iogrid-tests).
# Linux on amd64 only.

set -euo pipefail

VERSION=4.59
SHA256=6d4d63ecde9772b34aea4a23d159179dab050ad5d0163d2718d619c88728d8ab

DIR="${WEED_DIR:-"$HOME/.cache/iogrid-tests"}"
WEED="$DIR/weed-$VERSION"
WORK="$(mktemp -d)"
SERVER=
cleanup() {
  if [ -n "$SERVER" ]; then
    kill "$SERVER" 2>/dev/null || true
    wait "$SERVER" 2>/dev/null || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

if [ ! -x "$WEED" ]; then
  mkdir -p "$DIR"
  curl -fsSL --retry 3 -o "$WORK/weed.tar.gz" \
    "https://github.com/seaweedfs/seaweedfs/releases/download/$VERSION/linux_amd64.tar.gz"
  echo "$SHA256  $WORK/weed.tar.gz" | sha256sum -c --quiet
  tar -xzf "$WORK/weed.tar.gz" -C "$WORK" weed
  mv "$WORK/weed" "$WEED"
fi

cat >"$WORK/s3.json" <<'JSON'
{"identities": [{"name": "test",
  "credentials": [{"accessKey": "test", "secretKey": "test-secret"}],
  "actions": ["Admin", "Read", "Write", "List", "Tagging"]}]}
JSON
mkdir "$WORK/data"

make_bucket() { # <first port>
  echo "s3.bucket.create -name builds" \
    | timeout 10 "$WEED" shell -master="127.0.0.1:$1" -filer="127.0.0.1:$(($1 + 2))" >"$WORK/shell" 2>&1 \
    || grep -q "already exists" "$WORK/shell" # an earlier try made it and was cut off
}

# Each server also listens on its port + 10000, so the ports stay below 22000 to
# keep both out of the range the system hands out.
for _ in 1 2 3; do
  base=$((12000 + RANDOM % 900 * 10))
  "$WEED" -logtostderr=true server -dir="$WORK/data" -ip=127.0.0.1 -ip.bind=127.0.0.1 \
    -master.port="$base" -volume.port=$((base + 1)) -filer.port=$((base + 2)) \
    -volume.max=20 -master.volumeSizeLimitMB=512 \
    -s3 -s3.port=$((base + 3)) -s3.config="$WORK/s3.json" >"$WORK/log" 2>&1 &
  SERVER=$!
  for _ in $(seq 60); do
    kill -0 "$SERVER" 2>/dev/null || break
    if make_bucket "$base" && curl -s -o /dev/null "http://127.0.0.1:$((base + 3))/"; then
      export BUILD_GATEWAY_TEST_S3_ENDPOINT="http://127.0.0.1:$((base + 3))"
      break
    fi
    sleep 1
  done
  [ -n "${BUILD_GATEWAY_TEST_S3_ENDPOINT:-}" ] && break
  kill "$SERVER" 2>/dev/null || true
  wait "$SERVER" 2>/dev/null || true
done
if [ -z "${BUILD_GATEWAY_TEST_S3_ENDPOINT:-}" ]; then
  echo "::error::SeaweedFS did not start" >&2
  tail -n 40 "$WORK/log" "$WORK/shell" >&2 || true
  exit 1
fi

"$@"
