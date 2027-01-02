#!/usr/bin/env bash
# macOS has bash 3.2, as bash and as sh, and it reads less than the shells of Linux: it
# stops at a case inside $( ). This lets it read every script that runs on a Mac.
# Usage: old-shell.sh [a bash 3.2]. Without one it takes the image of Docker Hub.
set -euo pipefail
cd "$(dirname "$0")/../.."
image=bash:3.2.57@sha256:cf0cad9724a4ef6abc3a94e83bb3b7622770ed3063f4a4827339c0ab62d2b643

if [ $# -gt 0 ]; then
    old=("$1")
else
    old=(docker run --rm -i --network none "$image" bash)
fi

# The check itself: this shell is the old one, and says no to what it cannot read.
version=$("${old[@]}" --version)
case "$version" in *" 3.2."*) ;; *) echo "not a bash 3.2: ${version%%$'\n'*}" >&2; exit 2 ;; esac
if printf '%s\n' "x=\$(case a in a) echo b ;; esac)" | "${old[@]}" -n 2>/dev/null; then
    echo "this shell reads a case inside \$( ), so it is not the one of macOS" >&2
    exit 2
fi

bad=0
for file in installer/install.sh installer/install-cli.sh installer/macos/scripts/postinstall \
    installer/macos/vpn/uninstall installer/macos/vpn/scripts/postinstall \
    installer/macos/*.sh installer/macos/vpn/*.sh installer/test/e2e.sh installer/test/on-a-mac.sh installer/test/mac-package.sh \
    installer/test/mac-menu.sh installer/test/mac-parts.sh installer/test/mac-wrong-packages.sh installer/test/vpn-package.sh \
    .github/actions/ios-build/run.sh \
    mobile/ios/scripts/*.sh; do
    mode=()
    if head -n 1 "$file" | grep -qE '^#! ?(/bin/sh|/usr/bin/env sh)'; then mode=(--posix); fi
    if said=$("${old[@]}" ${mode[@]+"${mode[@]}"} -n <"$file" 2>&1); then
        echo "ok   $file"
    else
        echo "$file: $said" >&2
        bad=1
    fi
done
exit "$bad"
