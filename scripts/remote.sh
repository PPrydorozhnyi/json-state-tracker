#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "${BASH_SOURCE[0]}")/.."
config="$PWD/.local"

remote() {
    ssh -F "$config/phone.ssh" -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 \
        -o ServerAliveInterval=15 -o ServerAliveCountMax=3 tracker-phone "$@"
}
