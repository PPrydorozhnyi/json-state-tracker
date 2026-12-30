#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/remote.sh"

case "${1:---binary}" in
    --binary)
        if [[ ! -f bin/android-armv7/poller || ! -f bin/android-armv7/poller.sha256 ]]; then
            echo "Missing CI binary. Pull main after publish-android succeeds or use --native." >&2
            exit 1
        fi
        (cd bin/android-armv7 && shasum -a 256 -c poller.sha256)
        files=(bin/android-armv7/poller bin/android-armv7/poller.sha256)
        ;;
    --native)
        go test ./...
        python3 -m unittest discover -s deploy/tests
        files=(go.mod go.sum main.go internal/tracker/*.go)
        ;;
    *) echo "Usage: $0 [--binary|--native]" >&2; exit 2 ;;
esac

remote 'set -e
    test -n "$PREFIX"
    case ",$(getprop ro.product.cpu.abilist)," in
        *,armeabi-v7a,*) ;;
        *) echo "Expected Android ARMv7 support"; exit 1 ;;
    esac
    for tool in python sv tar termux-wake-lock sha256sum sshd; do
        command -v "$tool" >/dev/null || { echo "Missing: $tool"; exit 1; }
    done'

# Never transfer local snapshots, credentials, Terraform artifacts or Git metadata.
COPYFILE_DISABLE=1 tar -cf - "${files[@]}" targets.json \
    deploy/termux/{config.env,install.sh,setup-ssh.sh,manage.py,runner.py} |
    remote 'set -eu
        umask 077
        mkdir -p "$HOME/.state-tracker/releases"
        cd "$HOME/.state-tracker/releases"
        release=$(mktemp -d release.XXXXXXXX)
        cd "$release"
        tar -xf -
        bash deploy/termux/install.sh'
