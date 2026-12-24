#!/usr/bin/env bash
# What .github/workflows/adhoc-profiles.yml does, in a file of its own, so that a test can run it
# (cmd/adhoc/workflow_test.go). Two calls, one after the other:
#
#   run    looks at Apple with cmd/adhoc; with MAKE=true it makes what is missing, and with
#          IPHONES=true it only writes down the names of the registered iPhones
#   lock   puts all that came out into one file that only the owner of the recipient's key can open
#
# Everybody can read the log and the artifacts of a public repository. So this script prints an
# exit code, numbers, and fixed sentences of its own. What the program says, what Apple says and
# what the shell complains about goes into the locked file.
set -euo pipefail
umask 077

work=${RUNNER_TEMP:?}
result=$work/result
plan=$work/adhoc-plan.json
recipient=$work/recipient.pem
numbers='^(identifiers|capabilities|profiles): [0-9]{1,3} made, [0-9]{1,3} there already, [0-9]{1,3} unknown$'
mkdir -p "$result"
exec 2>> "$result/shell.txt"

# encrypt writes its input to a file that only the recipient can open.
encrypt() { openssl cms -encrypt -binary -aes-256-cbc -outform DER -out "$1" "$recipient"; }

# strong wants a key of RSA 2048 or as good, and a certificate that has not ended: everybody can
# keep a copy of the artifact.
strong() { openssl verify -partial_chain -auth_level 2 -CAfile "$recipient" "$recipient" > /dev/null; }

# take_recipient wants one certificate that openssl can encrypt for.
take_recipient() {
  case ${ADHOC_RECIPIENT:-} in
    "")
      echo "The variable ADHOC_RECIPIENT is missing."
      return 1
      ;;
    *"PRIVATE KEY"*)
      echo "The variable ADHOC_RECIPIENT holds a private key, and now this log does, too. Make a new pair."
      return 1
      ;;
  esac
  printf '%s\n' "$ADHOC_RECIPIENT" > "$recipient"
  if [ "$(grep -c -e '-----BEGIN' "$recipient")" != 1 ] || ! strong || ! echo "a try" | encrypt "$work/try.cms"; then
    echo "The variable ADHOC_RECIPIENT is not one certificate that openssl can encrypt for, still valid, with a strong key."
    return 1
  fi
}

take_plan() {
  if [ -z "${ADHOC_PLAN:-}" ]; then
    echo "The secret ADHOC_PLAN is missing."
    return 1
  fi
  printf '%s\n' "$ADHOC_PLAN" > "$plan"
}

run() {
  local said code=0 program=""
  local call=(profiles --plan "$plan" --out "$result/profiles")
  case ${IPHONES:-}/${MAKE:-} in
    true/false) said=listed call=(iphones --out "$result/iphones") ;;
    false/false) said=looked ;;
    false/true) said=made call+=(--make) ;;
    *) said="" ;;
  esac
  if [ -z "$said" ] || ! take_recipient || { [ "$said" != listed ] && ! take_plan; }; then
    echo "It stopped before the first call to Apple."
    exit 2
  fi
  unset ADHOC_PLAN ADHOC_RECIPIENT

  # GitHub ends a step with a signal to this shell alone, and with force some seconds later. The
  # program has to hear of it at once: then it still writes down what it has made.
  trap '[ -z "$program" ] || kill -TERM "$program" || true' INT TERM
  "$work/adhoc" "${call[@]}" > "$result/output.txt" 2> "$result/errors.txt" &
  program=$!
  wait "$program" || true
  while kill -0 "$program" 2> /dev/null; do # a signal has cut the wait short
    wait "$program" || true
  done
  wait "$program" || code=$?

  rm -f "$plan"
  echo "$said: exit $code"
  [ "$said" = listed ] || grep -E "$numbers" "$result/output.txt" || echo "no numbers: it did not come that far"
  exit "$code"
}

lock() {
  [ -e "$result/output.txt" ] || echo "The program was not started." >> "$result/shell.txt"
  if ! take_recipient; then
    echo "Nothing is locked, so there is no artifact."
    exit 1
  fi
  tar -C "$work" -cf "$work/result.tar" result || [ $? = 1 ] # 1: a file has changed while it was read
  if ! encrypt "$work/new.cms" < "$work/result.tar"; then
    echo "It could not be locked, so there is no artifact."
    exit 1
  fi
  mv "$work/new.cms" "$work/adhoc-profiles.cms"
  rm -rf "$result" "$work/result.tar" "$work/try.cms" # not everybody throws the machine away
}

case ${1:-} in
  run | lock) "$1" ;;
  *)
    echo "The first word is run or lock."
    exit 2
    ;;
esac
