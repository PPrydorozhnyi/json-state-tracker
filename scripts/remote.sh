#!/usr/bin/env bash
# Sourced by both Mac entry points, not a standalone command. BASH_SOURCE[0]
# identifies this file even when sourced from another directory. Running from
# the project root also makes the relative IdentityFile in phone.ssh work.
# umask applies to new local files (including backups), not existing permissions.
set -euo pipefail
umask 077
cd "$(dirname "${BASH_SOURCE[0]}")/.."
config="$PWD/.local"

remote() {
    # -T avoids terminal line conversion that would corrupt a tar stream.
    # Batch mode and strict host checking require a verified, working key login;
    # an unattended run must not prompt, accept a changed key or consume stdin.
    # An idle phone previously took ~31 seconds to become reachable. Allow a
    # longer TCP/handshake timeout and let OpenSSH retry early connect failures.
    # Never loop around the whole SSH command: after disconnect we cannot know
    # whether a poll, snapshot reset or deployment already ran on the phone.
    # Keepalives detect broken established links, not initial connection delays.
    ssh -F "$config/phone.ssh" -T -o BatchMode=yes -o StrictHostKeyChecking=yes \
        -o ConnectTimeout=45 -o ConnectionAttempts=3 \
        -o ServerAliveInterval=15 -o ServerAliveCountMax=3 tracker-phone "$@"
}
