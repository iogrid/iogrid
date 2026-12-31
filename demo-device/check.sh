#!/bin/bash
# What can be checked without a Mac and without a phone: bash check.sh [arguments of go test]
set -euo pipefail
cd "$(dirname "$0")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
bash internal/h264/fetch.sh "$(go env GOHOSTARCH)" "$work"
export OPENH264="$work/libopenh264.so.8" # without it the tests that need a real encoder do not run, and say so
go vet ./...
GOOS=darwin GOARCH=arm64 go vet ./...
GOOS=linux GOARCH=arm64 go vet ./...
if [ $# = 0 ]; then set -- ./...; fi
bash ../scripts/as-a-person.sh go test -race -count=1 -timeout 20m "$@" # it takes 8 minutes, and go ends it after 10 of its own accord
