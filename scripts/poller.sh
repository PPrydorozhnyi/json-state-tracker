#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/remote.sh"

phone() {
    remote "python ~/.state-tracker/current/deploy/termux/manage.py $1" || {
        code=$?
        if [[ $code == 255 ]]; then
            echo "SSH unreachable; poller state UNKNOWN" >&2
        fi
        return "$code"
    }
}

case "${1:-}" in
    start|stop|run|status|history|logs|fixture) phone "$1" ;;
    clear-history)
        [[ $# == 2 && $2 == --yes ]] || {
            echo "To erase only the last ten execution records, use: $0 clear-history --yes" >&2
            exit 2
        }
        phone clear-history
        ;;
    secrets)
        [[ ${2:-} == sync ]] || { echo "Use secrets sync" >&2; exit 2; }
        file="$config/secrets.json"
        python3 -c 'import os,sys,stat
s = os.stat(sys.argv[1], follow_symlinks=False)
if not stat.S_ISREG(s.st_mode) or s.st_uid != os.getuid() or stat.S_IMODE(s.st_mode) != 0o600:
    sys.exit("Expected an owned mode-0600 secrets file")' "$file"
        phone sync < "$file"
        ;;
    backup|clear-snapshots)
        if [[ $1 == clear-snapshots && ( $# != 2 || ${2:-} != --yes ) ]]; then
            echo "Stop polling first. $0 clear-snapshots --yes resets all targets; the next poll can resend every item." >&2
            exit 2
        fi
        mkdir -p "$config"
        file=$(mktemp "$config/state.XXXXXXXX")
        phone backup > "$file"
        tar -tf "$file" >/dev/null
        echo "State archive: $file"
        if [[ $1 == clear-snapshots ]]; then
            phone clear-snapshots < "$file"
        fi
        ;;
    import)
        [[ -f ${2:-} ]] || { echo "Pass path to state tar archive" >&2; exit 2; }
        phone import < "$2"
        ;;
    *)
        echo "Usage: $0 {start|stop|run|status|history|clear-history --yes|clear-snapshots --yes|logs|fixture|secrets sync|backup|import ARCHIVE}" >&2
        exit 2
        ;;
esac
