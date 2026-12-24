#!/usr/bin/env bash
# What .github/workflows/one-certificate.yml does, in a file of its own, so that a test can run it
# (cmd/onecert/workflow_test.go). Two calls, one after the other:
#
#   run    looks at Apple with cmd/onecert; with MAKE=true it orders one certificate
#   lock   puts all that came out into one file that only the owner of the recipient's key can open
#
# Everybody can read the log and the artifacts of a public repository. So this script prints one
# line: an exit code, or a fixed sentence of its own. What the program says, what Apple says and what
# the shell complains about goes into the locked file. It is made like scripts/adhoc-profiles.sh.
set -euo pipefail
umask 077

work=${RUNNER_TEMP:?}
result=$work/result
request=$work/request.pem
recipient=$work/recipient.pem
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
      echo "The variable ADHOC_RECIPIENT is missing. $1"
      return 1
      ;;
    *"PRIVATE KEY"*)
      echo "The variable ADHOC_RECIPIENT holds a private key, and now this log does, too. Make a new pair. $1"
      return 1
      ;;
  esac
  printf '%s\n' "$ADHOC_RECIPIENT" > "$recipient"
  if [ "$(grep -c -e '-----BEGIN' "$recipient")" != 1 ] || ! strong || ! echo "a try" | encrypt "$work/try.cms"; then
    echo "The variable ADHOC_RECIPIENT is not one certificate that openssl can encrypt for, still valid, with a strong key. $1"
    return 1
  fi
}

# take_request looks for a private key before anything is written to a disk.
take_request() {
  case ${ONECERT_REQUEST:-} in
    "")
      echo "The secret ONECERT_REQUEST is missing. $1"
      return 1
      ;;
    *"PRIVATE KEY"*)
      echo "The secret ONECERT_REQUEST holds a private key. Take it out, and make a new pair. $1"
      return 1
      ;;
  esac
  printf '%s\n' "$ONECERT_REQUEST" > "$request"
}

run() {
  local said code=0 program="" before="It stopped before the first call to Apple."
  local call=(--request "$request" --out "$result/onecert")
  if [ "${GITHUB_RUN_ATTEMPT:-1}" != 1 ]; then # Apple's list may not show yet what the first one has made
    echo "This is a re-run, and it does nothing. Start the workflow anew, and first without make. $before"
    exit 2
  fi
  case ${MAKE:-} in
    false) said=looked ;;
    true) said=ordered call+=(--make) ;;
    *)
      echo "$before"
      exit 2
      ;;
  esac
  take_recipient "$before" && take_request "$before" || exit 2
  unset ONECERT_REQUEST ADHOC_RECIPIENT

  # GitHub ends a step with a signal to this shell alone, and with force some seconds later. The
  # program has to hear of it at once: then it still writes down what it knows.
  trap '[ -z "$program" ] || kill -TERM "$program" || true' INT TERM
  "$work/onecert" "${call[@]}" > "$result/output.txt" 2> "$result/errors.txt" &
  program=$!
  wait "$program" || true
  while kill -0 "$program" 2> /dev/null; do # a signal has cut the wait short
    wait "$program" || true
  done
  wait "$program" || code=$?

  rm -f "$request"
  echo "$said: exit $code"
  exit "$code"
}

lock() {
  local before="Nothing is locked, so there is no artifact."
  [ -e "$result/output.txt" ] || echo "The program was not started." >> "$result/shell.txt"
  take_recipient "$before" || exit 1
  tar -C "$work" -cf "$work/result.tar" result || [ $? = 1 ] # 1: a file has changed while it was read
  if ! encrypt "$work/new.cms" < "$work/result.tar"; then
    echo "$before"
    exit 1
  fi
  mv "$work/new.cms" "$work/one-certificate.cms"
  rm -rf "$result" "$request" "$work/result.tar" "$work/try.cms" # not everybody throws the machine away
}

case ${1:-} in
  run | lock) "$1" ;;
  *)
    echo "The first word is run or lock."
    exit 2
    ;;
esac
