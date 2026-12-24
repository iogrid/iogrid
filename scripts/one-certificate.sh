#!/usr/bin/env bash
# What .github/workflows/one-certificate.yml does, in a file of its own, so that a test can run it
# (cmd/onecert/workflow_test.go). Three calls, one after the other:
#
#   ask    only before an order: ends the job if an earlier run may have sent one within the last day
#   run    looks at Apple with cmd/onecert; with MAKE=true it orders one certificate
#   lock   puts all that came out into one file that only the owner of the recipient's key can open
#
# Everybody can read the log and the artifacts of a public repository. So this script prints one
# line: an exit code, or a fixed sentence of its own. An "ask" that lets the job go on prints none. What the program says, what Apple says and what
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

# take_sum wants the sum that the look has printed: then somebody has read it, and the secret still holds
# the same request.
take_sum() {
  local its
  if its=$(openssl req -in "$request" -noout -pubkey | openssl pkey -pubin -outform DER | openssl dgst -sha256 -r) &&
    [ "${its%% *}" = "${SUM:-}" ]; then
    return
  fi
  echo "The input sum is missing, or it is not that of the request in the secret. Read the look first. $1"
  return 1
}

# first_attempt: "Re-run jobs" repeats what the first attempt was told, also an order.
first_attempt() {
  [ "${GITHUB_RUN_ATTEMPT:-}" = 1 ] && return
  echo "This is a re-run, and it does nothing. Start the workflow anew, and first without make. $1"
  return 1
}

# github reads one thing about the runs of this repository. Only a 200 with JSON is an answer. The token
# is in no command line.
github() {
  printf 'Authorization: Bearer %s\n' "${GITHUB_TOKEN:?}" |
    curl -sS --max-time 20 -w '\n%{http_code}' -H @- "${GITHUB_API_URL:?}/repos/${GITHUB_REPOSITORY:?}/actions/$1" |
    jq -cn 'input as $answer | if input == 200 then $answer else error("GitHub does not answer with 200") end'
}

# ask lets an order go on only if GitHub shows that no earlier run has come past this step within the
# last day. Apple's list may not have yet what that run has made, so the program alone cannot know.
#
# A run is in GitHub's list before it can order anything, so nobody has to write anything down first,
# and no key is needed that can write. The list has to show this very run: then it is not an old one. And
# GitHub numbers the runs of a workflow without a gap and never gives a number again: where the one before
# a run of this day is missing, somebody has deleted it, or the list is late.
# Whatever is not a whole and clear answer counts as an order: a lost one costs a day, and a second
# certificate is there for good.
ask() {
  local before="It stopped before the first call to Apple." runs id none
  local step="Ask whether one was ordered" # its name in the workflow, and so in GitHub's answer
  local unclear="GitHub does not say clearly whether an earlier run has sent an order, so this one sends none. $before"
  first_attempt "$before" || exit 2
  # A run that comes past this step counts as an order for a day. What can be seen to be wrong ends it
  # here, although the program looks at all of it again.
  take_recipient "$before" && take_request "$before" && take_sum "$before" || exit 2
  rm -f "$request"
  runs=$(github "workflows/one-certificate.yml/runs?per_page=100" | jq -nr --argjson me "${GITHUB_RUN_ID:?}" '
    input
    | if (.workflow_runs | length) != ([.total_count, 100] | min) then error("the list is not whole") else . end
    | if [.workflow_runs[] | select(.id == $me)] | length != 1 then error("this run is not in the list") else . end
    | [.workflow_runs[].run_number] as $there
    | if any(.workflow_runs[]; .run_number != 1 and (.created_at | fromdateiso8601) > now - 86400 and
        (.run_number - 1 | IN($there[]) | not)) then error("the run before one of this day is missing") else . end
    | [.workflow_runs[] | select(.id != $me and (.updated_at | fromdateiso8601) > now - 86400).id]
    | if length > 98 then error("there may be more of them on the next page") else .[] end') || {
    echo "$unclear"
    exit 2
  }
  for id in $runs; do
    # Every attempt counts: a re-run hides the first one otherwise. This step is "skipped" in a look
    # and in a job that has failed before it, and "failure" where it has refused.
    none=$(github "runs/$id/jobs?filter=all&per_page=100" | jq -n --arg step "$step" '
      input
      | if .total_count == 0 or .total_count != (.jobs | length) then error("not every job is there") else . end
      | all(.jobs[]; .conclusion == "skipped" or
          ([.steps[] | select(.name == $step).conclusion] | . == ["skipped"] or . == ["failure"]))') || {
      echo "$unclear"
      exit 2
    }
    if [ "$none" != true ]; then
      echo "An earlier run has sent an order within the last day, or may have, so this one sends none. Start it without make: that says whether the certificate is there. $before"
      exit 2
    fi
  done
  echo "none=yes" >> "${GITHUB_OUTPUT:?}"
}

run() {
  local said code=0 program="" before="It stopped before the first call to Apple."
  local call=(--request "$request" --out "$result/onecert")
  first_attempt "$before" || exit 2
  case ${MAKE:-} in
    false) said=looked ;;
    true)
      if [ "${NONE_BEFORE:-}" != yes ]; then # the word of ask
        echo "Nobody has asked GitHub whether an earlier run has sent an order, so this one sends none. $before"
        exit 2
      fi
      said=ordered call+=(--make "--sum=${SUM:-}")
      ;;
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
  ask | run | lock) "$1" ;;
  *)
    echo "The first word is ask, run or lock."
    exit 2
    ;;
esac
