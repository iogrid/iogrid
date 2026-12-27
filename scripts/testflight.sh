#!/usr/bin/env bash
# What .github/workflows/testflight.yml does with cmd/testflight, in a file of its own. Two calls, one after the other:
#
#   run    one step of the program (STEP). For "upload" it first opens the file that lies locked in $RUNNER_TEMP/locked
#   lock   puts all that came out into one file that only the owner of the recipient's key can open
#
# Everybody can read the log and the artifacts of a public repository. So this script prints an exit code and fixed
# sentences of its own. What the program says and what Apple says goes into the locked file, with the profiles.
set -euo pipefail
umask 077

work=${RUNNER_TEMP:?}
result=$work/result
recipient=$work/recipient.pem
mkdir -p "$result"
exec 2>> "$result/shell.txt"

# encrypt writes its input to a file that only the recipient can open.
encrypt() { openssl cms -encrypt -binary -aes-256-cbc -outform DER -out "$1" "$recipient"; }

take_recipient() {
  printf '%s\n' "${ADHOC_RECIPIENT:-}" > "$recipient"
  if grep -q "PRIVATE KEY" "$recipient" || [ "$(grep -c -e '-----BEGIN CERTIFICATE' "$recipient")" != 1 ] ||
    ! openssl verify -partial_chain -auth_level 2 -CAfile "$recipient" "$recipient" > /dev/null || ! echo "a try" | encrypt "$work/try.cms"; then
    echo "The variable ADHOC_RECIPIENT is not one certificate that openssl can encrypt for, still valid, with a strong key."
    return 1
  fi
}

run() {
  local code=0 program="" call=("${STEP:-}" --plan "$work/plan.json")
  if ! take_recipient || [ -z "${TESTFLIGHT_PLAN:-}" ]; then
    echo "It stopped before the first call to Apple: the recipient or the secret TESTFLIGHT_PLAN is missing."
    exit 2
  fi
  printf '%s\n' "$TESTFLIGHT_PLAN" > "$work/plan.json"
  case ${STEP:-} in
    look | identifiers | declare | invite) ;;
    profiles) call+=(--out "$result/profiles") ;;
    upload)
      # A secret that was set from a file keeps the end of its line, and openssl would take that for a letter of the key.
      TESTFLIGHT_FILE_KEY=${TESTFLIGHT_FILE_KEY%$'\n'}
      if ! openssl enc -d -aes-256-cbc -pbkdf2 -iter 600000 -pass env:TESTFLIGHT_FILE_KEY -in "$work/locked/app.bin" -out "$work/app.ipa"; then
        echo "It stopped before the first call to Apple: the locked file of the app is not there or does not open."
        exit 2
      fi
      call+=(--file "$work/app.ipa")
      ;;
    *)
      echo "The step is look, identifiers, profiles, upload, declare or invite."
      exit 2
      ;;
  esac
  unset TESTFLIGHT_PLAN TESTFLIGHT_FILE_KEY ADHOC_RECIPIENT

  # GitHub ends a step with a signal to this shell alone, and with force some seconds later: the program has to hear of it.
  trap '[ -z "$program" ] || kill -TERM "$program" || true' INT TERM
  "$work/testflight" "${call[@]}" > "$result/output.txt" 2> "$result/errors.txt" &
  program=$!
  wait "$program" || code=$?
  while kill -0 "$program" 2> /dev/null; do # a signal has cut the wait short
    code=0
    wait "$program" || code=$?
  done
  rm -f "$work/plan.json" "$work/app.ipa"
  echo "$STEP: exit $code"
  exit "$code"
}

lock() {
  if ! take_recipient; then
    echo "Nothing is locked, so there is no artifact."
    exit 1
  fi
  tar -C "$work" -cf "$work/result.tar" result || [ $? = 1 ] # 1: a file has changed while it was read
  encrypt "$work/new.cms" < "$work/result.tar"
  mv "$work/new.cms" "$work/testflight.cms"
  rm -rf "$result" "$work/result.tar" "$work/try.cms"
}

case ${1:-} in
  run | lock) "$1" ;;
  *)
    echo "The first word is run or lock."
    exit 2
    ;;
esac
