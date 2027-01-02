#!/usr/bin/env bash
# A copy of a folder of linux/repo.sh, right in everything but the signatures of its lists: a stranger has made them.
#
#   as-a-stranger.sh <folder> <new folder>
set -euo pipefail
cp -r "$1" "$2"
cd "$2"
GNUPGHOME=$(mktemp -d)
export GNUPGHOME
trap 'gpgconf --kill all; rm -rf "$GNUPGHOME"' EXIT
gpg --batch --quiet --passphrase '' --quick-generate-key "a stranger" rsa4096 sign 1d
gpg --batch --yes --quiet --clearsign --output InRelease Release
gpg --batch --yes --quiet --armor --detach-sign --output Release.gpg Release
gpg --batch --yes --quiet --armor --detach-sign --output repomd.xml.asc repomd.xml
