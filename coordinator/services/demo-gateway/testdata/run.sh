#!/usr/bin/env bash
# The kit of the made-up device (demo-device/internal/made-up-device), for tests: a tar.gz with this file,
# the program and recording.bin. The order starts it as `bash demo/run.sh`.
set -euo pipefail
exec "$(dirname "$0")/made-up-device"
