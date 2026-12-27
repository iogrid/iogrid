#!/bin/bash
# In a machine as for Android orders, as the command of an order: bash stay.sh. The results are in out/. No key, no address of ours.
# Made by: bash kit-android.sh --stay <folder>
# env SHORT=zone bash stay.sh: only that the phone has the time zone of its visitor, about 2 minutes.
# env WHOLE=1 bash stay.sh: the phone of its owner, with two apps and its home screen, about 3 minutes.
# env WHOLE=1 SHORT=1 bash stay.sh: only the page of the settings that would erase all data, about 2 minutes.
# env WHOLE=1 SHORT=rights bash stay.sh: only what an owner allows an app and chooses on his phone, and whether the next opening has it, about 5 minutes.
# env WHOLE=1 SHORT=pauses bash stay.sh: used and paused three times in a row, about 5 minutes.
# env WHOLE=1 WEB=1 bash stay.sh: only its browser: a web page by a link, and a long address that is pasted, about 1 minute.
# env WHOLE=1 SHORT=bare bash stay.sh: a phone without any app, the first one that comes and goes, about 3 minutes. With WEB=1 also its browser.
# env WHOLE=1 SHORT=early bash stay.sh: paused while his apps still go onto it, then opened again, about 3 minutes.
# env WHOLE=1 SHORT=look bash stay.sh: how it looks, with pictures: a phone that is older than its look, a new one, and a visitor's, about 6 minutes.
# env WHOLE=1 SHORT=sizes bash stay.sh: a phone that comes back in each other size, about 4 minutes.
# env WHOLE=1 SHORT=turns bash stay.sh: a phone that is a tablet in every second opening, about 10 minutes.
# env WHOLE=1 SHORT=agent bash stay.sh: a program uses it with our tool "iogrid phone", about 4 minutes. With WEB=1 also a web page.
# A phone.data beside it (from the results of this on another Mac) is the first phone that is opened.
cd "$(dirname "$0")" || exit 1
mkdir -p out build
{
  echo "machine: $(uname -srm), $(nproc) processors, $(free -m | awk '/^Mem/ { print $2 }') MB, $(df -m --output=avail /var/lib | tail -1) MB free"
  ls -l phone.data 2> /dev/null
  ./stay . out bash demo/run.sh
  echo "stay: exit $?"
} 2>&1 | tee out/log.txt
[ ! -d out/pictures ] || (cd out && tar -czf pictures.tar.gz pictures && mv pictures ../build/) # an order returns 50 files at most
echo "=== the cases"
grep -E '^(GOOD|BAD )' out/log.txt
tail -2 out/log.txt
grep '^ALL ' out/log.txt
[ ! -d out/tells ] || (cd out && tar -czf tells.tar.gz tells && mv tells ../build/)
exit 0 # results come back only from an order that ends so
