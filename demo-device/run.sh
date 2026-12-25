#!/bin/bash
# The command of the order: bash demo/run.sh. Everything it needs is in the environment.
exec "$(dirname "$0")/demo-device"
