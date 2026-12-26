#!/bin/bash
# In a machine as for Android orders (Debian 13 for arm64, an account with sudo that asks for nothing): the whole demo, against a stand-in
# for the relay and the visitor, and then iogrid-phone. bash try.sh; the results are in build/. No key.
# Made by: bash kit-android.sh --try <folder>
# PARTS="link": only these parts of the trial, and nothing of iogrid-phone.
# bash try.sh prepare: only what such a machine has before an order. bash try.sh go: without that.
cd "$(dirname "$0")" || exit 1
here=$PWD
image=iogrid-android-phone:14
android=sha256:46478a567194aed24cd0877d4434a9e58b534d4aad30931eb21999a52f2ce131 # redroid 14.0.0_64only, arm64

prepare() {
  local from
  from=$(date +%s)
  # The names must not come from the router of the home: the machine may not reach it.
  if ! getent hosts deb.debian.org > /dev/null; then
    sudo -n mkdir -p /etc/systemd/resolved.conf.d
    printf '[Resolve]\nDNS=1.1.1.1 9.9.9.9\nDomains=~.\n' | sudo -n tee /etc/systemd/resolved.conf.d/iogrid.conf > /dev/null
    sudo -n systemctl try-restart systemd-resolved
    sudo -n rm -f /etc/resolv.conf # it may be a link
    printf 'nameserver 1.1.1.1\nnameserver 9.9.9.9\n' | sudo -n tee /etc/resolv.conf > /dev/null
  fi
  if ! command -v apksigner adb docker iptables > /dev/null || ! [ -x /usr/bin/docker ]; then
    # shellcheck disable=SC2024 # the file is ours
    sudo -n env DEBIAN_FRONTEND=noninteractive apt-get -qq -o DPkg::Lock::Timeout=120 -o Acquire::Retries=3 update &&
      sudo -n env DEBIAN_FRONTEND=noninteractive apt-get -qq -o DPkg::Lock::Timeout=120 -o Acquire::Retries=3 install -y --no-install-recommends \
        adb apksigner ca-certificates docker-cli docker.io iptables procps > build/apt.txt 2>&1 || { tail -5 build/apt.txt; return 1; }
  fi
  sudo -n usermod -aG docker "$(id -un)"
  sudo -n systemctl enable --now docker || return 1
  if ! sudo -n docker image inspect "$image" > /dev/null 2>&1; then
    for place in docker.io/redroid/redroid mirror.gcr.io/redroid/redroid; do
      sudo -n docker pull -q "$place@$android" && sudo -n docker tag "$place@$android" "$image" && break
    done
  fi
  sudo -n docker image inspect "$image" > /dev/null || return 1
  echo "measured: the machine is prepared: $(($(date +%s) - from)) s"
}

# phone <exit code that it should have> <argument>...: iogrid-phone, and how long it took.
phone() {
  local want=$1 from code
  shift
  from=$(date +%s%3N)
  phone/iogrid-phone "$@"
  code=$?
  echo "measured: iogrid-phone $*: $(($(date +%s%3N) - from)) ms, exit $code"
  [ "$code" = "$want" ] || { echo "WRONG: exit $code and not $want"; wrong=1; }
}

go() {
  local wrong=0
  { uname -a; nproc; free -m; df -m /; docker version; docker image inspect -f '{{json .Config}}' "$image"; } > build/machine.txt 2>&1
  ./try "$here/probe.apk" build bash demo/run.sh 2>&1 | tee build/log.txt
  [ "${PIPESTATUS[0]}" = 0 ] || wrong=1
  if [ -n "${PARTS:-}" ]; then return "$wrong"; fi
  {
    echo "--- iogrid-phone"
    sudo -n rm -rf /var/lib/iogrid-phone # as in a new machine
    phone 0 start
    phone 0 start
    phone 0 picture build/tests/phone.png
    adb -s 127.0.0.1:5555 install probe.apk
    phone 0 film start build/tests/phone.mp4
    adb -s 127.0.0.1:5555 shell am start -n org.iogrid.probe/.Main --es way moves
    sleep 6
    adb -s 127.0.0.1:5555 shell wm user-rotation lock 1
    sleep 3
    phone 0 film stop
    phone 1 film stop
    phone 0 film start build/tests/until-the-phone-ends.mp4
    sleep 2
    phone 0 stop
    phone 1 picture build/tests/none.png
    phone 0 start --width 1080 --height 2400 --dpi 420
    phone 0 picture build/tests/larger.png
    adb -s 127.0.0.1:5555 shell pm list packages org.iogrid
    phone 0 stop
    ls -la build/tests
    [ -s build/tests/until-the-phone-ends.mp4 ] || { echo "WRONG: the film of a phone that was stopped is not there"; wrong=1; }
  } 2>&1 | tee build/log-phone.txt
  grep -q '^WRONG' build/log-phone.txt && wrong=1
  sudo -n dmesg 2> /dev/null | tail -40 > build/kernel.txt
  grep -h '^WRONG' build/log.txt build/log-phone.txt
  echo "try: ended, $([ "$wrong" = 0 ] && echo "all right" || echo "something is WRONG")"
  return "$wrong"
}

mkdir -p build
case "${1:-}" in
  prepare) prepare ;;
  go) go ;;
  *)
    prepare || { echo "try: the machine could not be prepared"; exit 1; }
    # A new shell: this one began before its account was let to Docker.
    sudo -n -iu "$(id -un)" env PARTS="${PARTS:-}" bash "$here/try.sh" go
    ;;
esac
