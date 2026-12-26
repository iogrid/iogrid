#!/bin/bash
# On a Mac, in the machine of an iOS order of our own, as its command: bash programs.sh. It makes the programs that only Apple's compiler
# makes, for the kit of every phone: out/programs.tar.gz, and out/programs.lock with the line for the file of that name (README.md).
# Made by: bash kit.sh --programs <folder>
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p out
demo/demo-device --programs work/programs
for one in screen letters sign; do
  file "work/programs/$one"
  codesign -dv "work/programs/$one" 2>&1 | grep -E '^(Format|Signature|CodeDirectory)' # the linker signs it, else it does not start
done
cat work/programs/made.json
# Without what macOS notes beside a file, which other systems would unpack as files.
COPYFILE_DISABLE=1 tar --no-xattrs -czf out/programs.tar.gz -C work/programs made.json screen letters sign
sum=$(sed -n 's/.*"sum": "\([0-9a-f]*\)".*/\1/p' work/programs/made.json)
packed=$(shasum -a 256 out/programs.tar.gz | cut -d' ' -f1)
echo "$packed $sum https://github.com/iogrid/iogrid/releases/download/phone-programs-${sum:0:12}/programs.tar.gz" | tee out/programs.lock
ls -l out work/programs
