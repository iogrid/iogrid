#!/usr/bin/env bash
# signer.sh [signer.txt] [file for the proof]: is signer.txt whole? Needs no key. A damaged proof would come to light only on the day when
# the key has to change, and the one that made it may be gone by then.
set -euo pipefail
shopt -s inherit_errexit
signer=${1:-$(dirname "$0")/signer.txt} proof=${2:-}
stop() { echo "signer.sh: $*" >&2; exit 1; }
named() { sed -n "s/^$1 //p" "$signer"; }
[ -s "$signer" ] || stop "$signer is missing. It comes with the key (RELEASE.md)"
[[ $(named certificate) =~ ^[0-9a-f]{64}$ ]] || stop "$signer names no certificate"
# With neither, a changed key would sign a package that no phone with the app takes.
[ -n "$(named before)$(named next)" ] || stop "$signer names neither the key before nor the next one"

if [ -z "$proof" ]; then
  proof=$(mktemp)
  trap 'rm -f "$proof"' EXIT
fi
named proof | base64 -d >"$proof" || stop "the proof in $signer is damaged"
kit=$(find "$ANDROID_HOME/build-tools" -mindepth 1 -maxdepth 1 | sort -V | tail -n 1)
said=$("$kit/apksigner" lineage --in "$proof" --print-certs 2>&1) || stop "the proof in $signer is damaged: $(head -n 1 <<<"$said")"
line=$(sed -n 's/.*certificate SHA-256 digest: //p' <<<"$said")
names=$(named before; named certificate; named next)
[ "$(tail -n "$(wc -l <<<"$names")" <<<"$line")" = "$names" ] || stop "the proof in $signer is about ${line//$'\n'/, then }, and not about the keys it names"
# After a change of the key the first one leads the proof. Without "before" sign.sh would leave the proof out, and no phone would take it.
[ -n "$(named before)" ] || [ "$(head -n 1 <<<"$line")" = "$(named certificate)" ] || stop "$signer does not name the key before"
echo "signer.txt is whole: ${names//$'\n'/, then }"
