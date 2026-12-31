#!/usr/bin/env bash
# Mac entry point. Both build paths deliver the same layout to the installer
# except for the executable vs. Go source. Neither path copies live phone state
# or starts a paused tracker. An enabled daemon notices the new release itself.
set -euo pipefail

usage() {
    cat <<'HELP'
Usage: ./scripts/deploy.sh [--binary|--native]

  --binary          Default. Verify and deploy the checked-out Android ARMv7
                    binary. Pull the CI bot commit first; no Go compiler needed.
  --native          Run Go and Python tests on the Mac, then compile the working
                    tree's Go sources on the phone. Requires Go on both devices.
  help, -h, --help  Show help locally without testing, uploading or deploying.

Both modes ship targets.json, config.env and Termux scripts from this checkout.
First install stays paused. Use ./scripts/poller.sh help for secrets and startup.
HELP
}

case "${1:---binary}" in
    help|-h|--help) usage; exit 0 ;;
    --binary|--native) ;;
    *) usage >&2; exit 2 ;;
esac
source "$(dirname "$0")/remote.sh"

case "${1:---binary}" in
    --binary)
        # Fail closed rather than silently compiling different sources. Run
        # shasum inside the directory because the checksum names just "poller".
        if [[ ! -f bin/android-armv7/poller || ! -f bin/android-armv7/poller.sha256 ]]; then
            echo "Missing CI binary. Pull main after publish-android succeeds or use --native." >&2
            exit 1
        fi
        (cd bin/android-armv7 && shasum -a 256 -c poller.sha256)
        files=(bin/android-armv7/poller bin/android-armv7/poller.sha256)
        ;;
    --native)
        # This path is useful for local Go changes before CI publishes them.
        # Include module metadata so the phone resolves the same dependencies.
        go test ./...
        python3 -m unittest discover -s deploy/tests
        files=(go.mod go.sum main.go internal/tracker/*.go)
        ;;
esac

# Single quotes defer expansion of PREFIX and command substitutions to Termux.
# Check the Android userspace ABI, not the CPU model or the Mac architecture.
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
# COPYFILE_DISABLE suppresses macOS metadata entries. Stream into a fresh phone
# directory so a failed transfer cannot mix old and new files. Only the phone's
# publish step changes the current symlink. pipefail propagates errors on either end.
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
