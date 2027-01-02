#!/usr/bin/env bash
# Makes a repository for apt and one for dnf out of the packages of one version. All files
# lie in one flat folder, as a release of GitHub has them: releases.iogrid.org leads
# /latest/<file> and /latest/repodata/<file> there (infra/k8s/traefik/middlewares.yaml).
#
#   repo.sh <folder with the .deb and .rpm files> <version> <file with the public key>
#
# The lists name the packages of /v<version>/, which never change. In /latest/ the next release puts
# others in their place, and a computer with the list of yesterday would then stop the updates of its
# whole system.
#
# The secret key is in the keyring of gpg (GNUPGHOME), without a passphrase. It signs the lists of
# both and each .rpm; apt checks a .deb by its checksum in the signed list.
# Needs apt-ftparchive, createrepo_c and rpmsign. A test sets URL to a server of its own.
set -euo pipefail

folder=$(cd "$1" && pwd)
version=$2
public=$(realpath "$3")
url=${URL:-https://releases.iogrid.org}
key=$(gpg --batch --show-keys --with-colons "$public" | awk -F: '$1 == "fpr" { print $10; exit }')
[[ $key =~ ^[0-9A-F]{40}$ ]] || { echo "no key in $public" >&2; exit 2; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
sign() { gpg --batch --yes --quiet --local-user "$key" --digest-algo SHA256 "$@"; }

for file in "$folder"/*.rpm; do
    rpmsign --define "_gpg_name $key" --define "_gpg_digest_algo sha256" --addsign "$file" >/dev/null
done

# apt asks for <url>/latest/InRelease, and takes the names in the list from <url> on.
mkdir "$work/latest" "$work/v$version"
cp "$folder"/*.deb "$work/v$version"
(
    cd "$work"
    apt-ftparchive packages "v$version" >latest/Packages
    gzip -9kn latest/Packages
    apt-ftparchive -o APT::FTPArchive::Release::Origin=ioGrid -o APT::FTPArchive::Release::Label=ioGrid \
        -o APT::FTPArchive::Release::Suite=latest -o APT::FTPArchive::Release::Codename=latest \
        -o APT::FTPArchive::Release::Architectures="amd64 arm64" release latest >Release
)
cp "$work/latest/Packages" "$work/latest/Packages.gz" "$work/Release" "$folder"
sign --clearsign --output "$folder/InRelease" "$folder/Release"
sign --armor --detach-sign --output "$folder/Release.gpg" "$folder/Release"

mkdir "$work/rpm"
cp "$folder"/*.rpm "$work/rpm"
createrepo_c --quiet --no-database --simple-md-filenames --general-compress-type=gz \
    --baseurl "$url/v$version/" "$work/rpm"
cp "$work"/rpm/repodata/* "$folder"
sign --armor --detach-sign --output "$folder/repomd.xml.asc" "$folder/repomd.xml"

# What a person puts on his computer. dnf takes the key from the source code on main and not from the
# release: who can only change a release cannot bring a key of his own.
URL=$url "$(dirname "$0")/entries.sh" "$folder" "$public" "$url/iogrid.asc"
