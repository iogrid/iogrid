#!/bin/bash
# bash lab.sh [words]: how smooth a phone is over a bad line, measured from glass to glass with the real program, relay, page and
# Chromium (smooth_lab_test.go). It needs Go, Node 22, the web's packages (pnpm install in web/) and Playwright's Chromium.
# With words only the visits that have them in their names (web/tests/demo/smooth/measure.mjs).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
web=$here/../web
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
bash "$here/internal/h264/fetch.sh" "$(go env GOHOSTARCH)" "$work"
mkdir "$work/page"
cp "$web/tests/demo/smooth/index.html" "$work/page/"
(cd "$web" && node tests/demo/smooth/bundle.mjs "$work/page")
(cd "$here/../coordinator/services/demo-gateway" && GOWORK=off go build -tags demo_inner -o "$work/demo-gateway" ./cmd/demo-gateway)
cd "$here"
LAB_ONLY=${1-} LAB_GATEWAY=$work/demo-gateway LAB_PAGE=$work/page LAB_DRIVER=$web/tests/demo/smooth/measure.mjs OPENH264=$work/libopenh264.so.8 \
  go test -tags "lab demo_inner" -count=1 -timeout 15m -run '^TestLab$' -v .
