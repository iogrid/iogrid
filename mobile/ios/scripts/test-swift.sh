#!/usr/bin/env bash
# Runs native/ios/tests/main.swift on this Mac, with the Swift files that need no iPhone.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
program="$(mktemp -d)/test"
xcrun --sdk macosx swiftc -o "$program" \
  modules/TunnelControl/ios/TunnelManagerDecision.swift \
  modules/TunnelControl/ios/TunnelQuestion.swift \
  native/ios/PacketTunnelProvider/Stats.swift \
  native/ios/tests/main.swift
"$program"
