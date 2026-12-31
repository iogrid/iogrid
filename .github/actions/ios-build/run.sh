#!/usr/bin/env bash
# Fetches the released iogrid tool, compares its checksum, and starts the build. The
# settings are the environment variables in action.yml, here and in ../build.
set -euo pipefail

# Only the tool gets them, none of the programs that are started before it.
export -n IOGRID_API_KEY IOGRID_BUILD_SECRETS

fail() {
  echo "::error::$1"
  exit 125
}

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) file=iogrid-linux-amd64 ;;
  Linux-aarch64) file=iogrid-linux-arm64 ;;
  Darwin-x86_64) file=iogrid-darwin-amd64 ;;
  Darwin-arm64) file=iogrid-darwin-arm64 ;;
  MINGW*-x86_64 | MSYS*-x86_64) file=iogrid-windows-amd64.exe ;;
  *) fail "there is no iogrid tool for this runner ($(uname -s), $(uname -m))" ;;
esac

if [ -n "${TOOL_VERSION:-}" ]; then
  version="$TOOL_VERSION" sha256="${TOOL_SHA256:-}"
  [ -n "$sha256" ] || fail "the input version needs the input sha256"
  # It becomes a part of an address and of a path.
  [[ "$version" =~ ^[A-Za-z0-9._-]+$ ]] || fail "$version is not the name of a release"
else
  # The release that belongs to this version of the action.
  pinned="$(dirname "$0")/tool"
  version="$(sed -n 's/^version //p' "$pinned")"
  sha256="$(awk -v file="$file" '$2 == file { print $1 }' "$pinned")"
  [ -n "$version" ] && [ -n "$sha256" ] ||
    fail "this version of the action has no tool for $file yet; set the inputs version and sha256"
fi

# A folder for this step alone: the file of a program that runs, or has ended a moment ago,
# cannot be written again, and another step of the job may use the same version.
dir="$(mktemp -d "${RUNNER_TEMP:?}/iogrid-$version.XXXXXX")"
tool="$dir/$file"
curl --fail --silent --show-error --location --retry 5 --output "$tool" \
  "${RELEASES_URL:-https://github.com/iogrid/iogrid/releases/download}/$version/$file" ||
  fail "the iogrid tool $version could not be downloaded"
if command -v sha256sum >/dev/null; then
  got="$(sha256sum "$tool")"
else
  got="$(shasum -a 256 "$tool")"
fi
[ "${got%% *}" = "$sha256" ] || fail "the iogrid tool $version has another checksum than expected"
chmod +x "$tool"

args=(--dir "${PROJECT_DIR:-.}" --out "${OUTPUT_DIR:-iogrid-results}")
# A tool from before Android takes every order that does not name a platform.
[ -z "${PLATFORM:-}" ] || [ "$PLATFORM" = ios ] || args+=(--platform "$PLATFORM")
[ -z "${TEST_SCHEME:-}" ] || args+=(--test "$TEST_SCHEME")
[ -z "${TEST_DEVICE:-}" ] || args+=(--device "$TEST_DEVICE")
[ -z "${XCODE_VERSION:-}" ] || args+=(--xcode "$XCODE_VERSION")
[ -z "${TIMEOUT:-}" ] || args+=(--timeout "$TIMEOUT")
[ -z "${MAX_WAIT:-}" ] || args+=(--max-wait "$MAX_WAIT")
# An option and no variable: a tool that does not know it ends here and builds nothing.
[ -z "${SIGNED_BY:-}" ] || args+=(--signed-by "$SIGNED_BY")
export IOGRID_API_KEY IOGRID_BUILD_SECRETS
exec "$tool" build "${args[@]}"
