#!/usr/bin/env bash
# try.sh [folder with what Gradle built]: the two steps of a release with keys of this moment and a stand-in for GitHub. Without a folder
# only the second one. Nothing leaves this machine.
set -euo pipefail
shopt -s inherit_errexit
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail() { echo "FAIL: $1" >&2; cat "$work/said" >&2; exit 1; }
says() { grep -q "$1" "$work/said" || fail "it does not say: $1"; }

signing() {
  local built=$1 kit
  kit=$(find "$ANDROID_HOME/build-tools" -mindepth 1 -maxdepth 1 | sort -V | tail -n 1)
  export KEY_PASSWORD=of-the-trial RUNNER_TEMP=$work/temp
  VERSION=$("$kit/aapt2" dump badging "$built/app-page-release-unsigned.apk" | sed -n "s/^package:.* versionName='\([^']*\)'.*/\1/p")
  export VERSION
  mkdir "$work/temp" "$work/keys"
  for name in first next upload foreign; do
    openssl req -x509 -newkey rsa:2048 -sha256 -days 2 -subj "/CN=trial $name" -nodes -keyout "$work/keys/$name.pem" -out "$work/keys/$name.crt" 2>/dev/null
    openssl pkcs12 -export -name iogrid -inkey "$work/keys/$name.pem" -in "$work/keys/$name.crt" -passout env:KEY_PASSWORD -out "$work/keys/$name.p12"
  done
  sum() { openssl x509 -in "$work/keys/$1.crt" -outform DER | sha256sum | cut -d ' ' -f 1; }
  "$kit/apksigner" rotate --out "$work/proof" --old-signer --ks "$work/keys/first.p12" --ks-pass env:KEY_PASSWORD --new-signer --ks "$work/keys/next.p12" --ks-pass env:KEY_PASSWORD
  printf 'certificate %s\nnext %s\nproof %s\n' "$(sum first)" "$(sum next)" "$(base64 -w 0 "$work/proof")" >"$work/today.txt"
  printf 'certificate %s\nbefore %s\nproof %s\n' "$(sum next)" "$(sum first)" "$(base64 -w 0 "$work/proof")" >"$work/changed.txt"
  printf 'certificate %s\nproof %s\n' "$(sum next)" "$(base64 -w 0 "$work/proof")" >"$work/loose.txt"
  printf 'certificate %s\nnext %s\nproof %s\n' "$(sum first)" "$(sum next)" "$(head -c 900 "$work/proof" | base64 -w 0)" >"$work/cut.txt"
  printf 'certificate %s\nnext %s\nproof %s\n' "$(sum first)" "$(sum foreign)" "$(base64 -w 0 "$work/proof")" >"$work/other.txt"
  # The key has changed, and a third one is named to come after it.
  "$kit/apksigner" rotate --in "$work/proof" --out "$work/proof3" --old-signer --ks "$work/keys/next.p12" --ks-pass env:KEY_PASSWORD --new-signer --ks "$work/keys/foreign.p12" --ks-pass env:KEY_PASSWORD
  printf 'certificate %s\nnext %s\nproof %s\n' "$(sum next)" "$(sum foreign)" "$(base64 -w 0 "$work/proof3")" >"$work/forgotten.txt"
  { cat "$work/forgotten.txt"; echo "before $(sum first)"; } >"$work/three.txt"
  sign() { # <key> <signer.txt>
    rm -rf "$work/out"
    APP_KEY=$(base64 -w 0 "$work/keys/$1.p12") UPLOAD_KEY=$(base64 -w 0 "$work/keys/upload.p12") bash "$here/sign.sh" "$built" "$work/out" "$2" >"$work/said" 2>&1
  }
  refused() { [ ! -e "$work/out" ] || fail "$1, and something came out"; }

  sign first "$work/today.txt" || fail "our own key is refused"
  [ "$(ls "$work/out/page")" = $'iogrid-vpn-android.json\niogrid-vpn.apk\niogrid-vpn.apk.sha256' ] || fail "what people get is not complete"
  (cd "$work/out/page" && sha256sum --check --quiet iogrid-vpn.apk.sha256)
  grep -q "certificate SHA-256 digest: $(sum first)" <<<"$("$kit/apksigner" verify --print-certs "$work/out/page/iogrid-vpn.apk")" || fail "another certificate"
  jarsigner -verify "$work/out/store/iogrid-vpn-store.aab" >"$work/said" && says "jar verified"
  grep -qi "SHA256$(sum upload)" <<<"$(keytool -printcert -jarfile "$work/out/store/iogrid-vpn-store.aab" | tr -d ': ')" || fail "the one for the store has another certificate"
  ! sign foreign "$work/today.txt" || fail "a foreign key signs"; refused "a foreign key"; says "signed by $(sum foreign)"
  ! sign next "$work/today.txt" || fail "the next key signs before its day"; refused "the next key"
  ! sign first "$work/none.txt" || fail "it signs without a certificate to compare"; refused "no signer.txt"
  # What nobody would notice before the day when the key changes.
  ! sign first "$work/cut.txt" || fail "a damaged proof is not noticed"; refused "a damaged proof"; says "the proof in .* is damaged"
  ! sign first "$work/other.txt" || fail "a proof about another key is not noticed"; refused "a proof about another key"; says "not about the keys it names"
  ! sign next "$work/loose.txt" || fail "the next key signs, and no phone would see that it may"; refused "neither before nor next"; says "neither the key before"
  ! VERSION=9.9 sign first "$work/today.txt" || fail "another version is signed"; refused "another version"
  # Somebody has the first key: the next one signs without it, and every phone sees that it may.
  sign next "$work/changed.txt" || fail "the next key cannot sign alone"
  [ "$("$kit/apksigner" lineage --in "$work/out/page/iogrid-vpn.apk" --print-certs | sed -n 's/.*certificate SHA-256 digest: //p')" = "$(sum first)"$'\n'"$(sum next)" ] || fail "the package does not prove whom it comes from"
  "$kit/apksigner" verify --min-sdk-version 29 --verbose --print-certs "$work/out/page/iogrid-vpn.apk" | grep -E "^Verified using v[123]|SHA-256 digest"
  ! sign first "$work/changed.txt" || fail "the stolen key signs on"; refused "the stolen key"
  ! sign next "$work/forgotten.txt" || fail "the key before is forgotten, and no phone would take the package"; refused "the key before is forgotten"; says "does not name the key before"
  sign next "$work/three.txt" || fail "with a third key named, the second one cannot sign"
  [ "$("$kit/apksigner" lineage --in "$work/out/page/iogrid-vpn.apk" --print-certs | sed -n 's/.*certificate SHA-256 digest: //p')" = "$(sum first)"$'\n'"$(sum next)" ] || fail "with a third key named, the package does not prove whom it comes from"
  [ -z "$(ls -A "$work/temp")" ] || fail "something stays: $(ls "$work/temp")"
  echo "signing 0"
}

publishing() {
  export HUB=$work/hub GITHUB_REPOSITORY=a/b PATH=$work/bin:$PATH
  mkdir "$work/bin" "$HUB" "$HUB/provider-latest"
  # A release is a folder, a file's number that of its inode, which a new name does not change.
  cat >"$work/bin/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >>"$HUB/.asked"
by_number() { find "$HUB/provider-latest" -type f -inum "${1##*/}"; }
case "$1 $2" in
  "release view") [ -d "$HUB/$3" ] || exit 1; ls "$HUB/$3" ;;
  "release create" | "release upload")
    if [ "$2" = create ] && [ -e "$HUB/.ended" ]; then rm "$HUB/.ended"; echo "5 true $3 github-actions[bot]" >"$HUB/.drafts"; exit 1; fi
    to=$HUB/$3; mkdir -p "$to"; shift 3
    for file; do [ ! -f "$file" ] || { rm -f "$to/${file##*/}"; cp "$file" "$to/"; }; done ;;
  "release download") [ -d "$HUB/$3" ]; cp "$HUB/$3/$9" "$7/" ;;
  "api repos/a/b/releases/tags/provider-latest") echo 7 ;;
  "api --paginate")
    if [ "$3" = "repos/a/b/releases?per_page=100" ]; then
      { for to in "$HUB"/*/; do echo "1 false $(basename "$to") github-actions[bot]"; done; cat "$HUB/.drafts"; } |
        jq -R 'split(" ") | {id: .[0], draft: (.[1] == "true"), tag_name: .[2], author: {login: .[3]}}' | jq -rs "$5"
      exit
    fi
    if [ -s "$HUB/.blind" ]; then sed -i 1d "$HUB/.blind"; exit; fi
    name=$(sed 's/.*name == "\(.*\)").*/\1/' <<<"$*"); find "$HUB/provider-latest" -name "$name" -printf '%i\n' ;;
  "api --method")
    if [[ "$3 $4" = "DELETE repos/a/b/releases/assets/"* ]]; then rm "$(by_number "$4")"; exit; fi
    if [ "$3" = DELETE ]; then grep -q "^${4##*/} " "$HUB/.drafts"; sed -i "/^${4##*/} /d" "$HUB/.drafts"; exit; fi
    if [ -s "$HUB/.down" ]; then sed -i 1d "$HUB/.down"; exit 1; fi
    to=$HUB/provider-latest/${6#name=}; [ ! -e "$to" ]; mv "$(by_number "$4")" "$to" ;;
  *) echo "not known: $*" >&2; exit 9 ;;
esac
EOF
  cat >"$work/bin/curl" <<'EOF'
#!/usr/bin/env bash
file=${*: -1}; file=$HUB/provider-latest/${file##*/}
echo "page ${file##*/}" >>"$HUB/.asked"
[ ! -s "$HUB/.late" ] || { sed -i 1d "$HUB/.late"; echo late >"$5"; exit; }
cp "$file" "$5"
EOF
  printf '#!/bin/sh\n' >"$work/bin/sleep"
  chmod +x "$work"/bin/*
  local files=$work/files latest=$HUB/provider-latest
  mkdir "$files"; echo else >"$latest/iogridd.json"; : >"$HUB/.drafts"
  put() { echo "package $2" >"$files/iogrid-vpn.apk"; (cd "$files" && sha256sum iogrid-vpn.apk >iogrid-vpn.apk.sha256); echo "{\"code\":$1,\"sdk\":29}" >"$files/iogrid-vpn-android.json"; }
  publish() { bash "$here/publish.sh" "$@" >"$work/said" 2>&1; }
  out() { (cd "$files" && for file in *; do cmp "$file" "$latest/$file" >>"$work/said" 2>&1 || exit 1; done) && [ -z "$(find "$latest" -name 'next-*')" ] && [ -s "$latest/iogridd.json" ]; }

  put 1 one; publish 1.0 1 || fail "nothing there, and it may not go out"
  publish 1.0 1 "$files" || fail "the first version does not go out"; out || fail "the first version is not there"
  # Our page has shown the package before the list arrives.
  [ "$(grep -nE '^page iogrid-vpn.apk$|upload provider-latest .*next-iogrid-vpn-android.json' "$HUB/.asked" | sed 's/.*iogrid-vpn/iogrid-vpn/; s/ .*//' | tr '\n' ' ')" = "iogrid-vpn.apk iogrid-vpn-android.json " ] || fail "the list does not come last"
  publish 1.0 1 || fail "the same job again may not"; publish 1.0 1 "$files" || fail "the same again is refused"; out || fail "the same again is not there"
  put 1 another; ! publish 1.0 1 "$files" || fail "a second package for one version"; says "publish a new version"
  ! publish 1.1 1 || fail "a number that was used"; says "count versionCode up"
  put 2 two; seq 2 >"$HUB/.down"; seq 3 >"$HUB/.late"; publish 1.1 2 "$files" || fail "GitHub stumbles, and it gives up"; out || fail "the second version is not there"
  put 3 three; seq 5 >"$HUB/.down"; publish 1.2 3 "$files" || fail "no new name, and it gives up"; cmp "$files/iogrid-vpn.apk" "$latest/iogrid-vpn.apk"
  rm -f "$latest"/next-*
  put 4 four; seq 20 >"$HUB/.late"; ! publish 1.3 4 "$files" || fail "our page gives something else, and the list goes out"
  grep -q '"code":3' "$latest/iogrid-vpn-android.json" || fail "the list came before the package"; : >"$HUB/.late"
  publish 1.3 4 "$files" || fail "started again, it does not go on"; out || fail "started again, something is missing"
  put 2 two; ! publish 1.1 2 "$files" || fail "an older one takes the place of a newer one"
  grep -q '"code":4' "$latest/iogrid-vpn-android.json" || fail "the newer one is gone"

  put 5 five; echo 1 >"$HUB/.blind"; ! publish 1.4 5 "$files" || fail "GitHub does not show the new file, and it goes on"; says "does not show next-iogrid-vpn.apk"
  grep -q "package four" "$latest/iogrid-vpn.apk" || fail "the package that people have is gone"
  publish 1.4 5 "$files" || fail "started again, it does not see the new file"; out || fail "started again, a file is missing"
  # The job is ended while GitHub makes the release. The next one clears that away, and nothing else.
  put 6 six; : >"$HUB/.ended"; ! publish 1.5 6 "$files" || fail "half a release, and it goes on"; [ -s "$HUB/.drafts" ] || fail "this is no trial of half a release"
  echo "6 true android-v1.6 github-actions[bot]" >>"$HUB/.drafts"
  publish 1.5 6 "$files" || fail "half a release stops the next job"; out || fail "after half a release something is missing"
  [ "$(<"$HUB/.drafts")" = "6 true android-v1.6 github-actions[bot]" ] || fail "half a release stays, or another one is gone"
  ! publish 1.6 6 "$files" || fail "a list with this number is there"; [ -s "$HUB/.drafts" ] || fail "it clears away what a list may name"
  put 7 seven; echo "7 true android-v1.6 somebody" >"$HUB/.drafts"; ! publish 1.6 7 "$files" || fail "two releases for one tag"; says "somebody has made a draft"
  [ -s "$HUB/.drafts" ] || fail "the draft of somebody is gone"
  echo "publishing 0"
}

[ $# = 0 ] || (signing "$1")
(publishing)
