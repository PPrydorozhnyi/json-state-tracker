#!/usr/bin/env bash
# Mac entry point. Keep all local paths, confirmations and SSH details here.
# The phone owns scheduling and locks: a second Mac or runit can be active even
# if this particular shell has no other commands in flight.
set -euo pipefail

usage() {
    cat <<'HELP'
Usage: ./scripts/poller.sh COMMAND

Inspect the phone:
  status                 Show SSH server uptime, supervisor, schedule, last run and heartbeat (UTC).
  resources start        Replace the phone's CPU and memory baseline. No background job.
  resources              Compare with baseline without saving. Repeat anytime.
  resources capture      Save a timestamped comparison. Keep measuring.
  resources history      Show all saved comparisons, oldest first (UTC).
  resources stop         Save final comparison and clear baseline. Polling continues.
  history                List the last 10 completed runs, including fixtures.
  logs                   Print up to 100 lines from the current log, not rotations.

Control polling:
  start                  Enable scheduling across reboots. Resuming runs immediately.
  stop                   Pause across reboots, request an active poll to stop and
                         exit fixture mode. SSH stays available.
  run                    Poll once, even if paused. Does not reset the schedule.
                         Can send real notifications; refuses overlapping scans.
  fixture                Start a one-minute offline test with a disabled target.
                         Requires paused service and no import marker. Stop to exit.

Manage data:
  targets sync           Replace targets.json for the next scan. No binary upload.
  config sync            Apply deploy/termux/config.env (interval and log limits).
  secrets sync           Replace phone secrets from .local/secrets.json (mode 600).
                         Effective next scan. No merge: omitted secrets are removed.
  backup                 Save website snapshots and pending guards to a private
                         .local/state.* tar on the Mac. Does not include secrets.
  import ARCHIVE         Restore a local state tar while paused. Requires empty
                         state and no import marker. Does not start polling.
  clear-history --yes    Clear execution records only. Keep snapshots and logs.
  clear-snapshots --yes  While paused, back up and reset ALL website snapshots
                         and pending guards. Next real scan may resend every item!

  help, -h, --help       Print this help locally without contacting the phone.

Deploy code or settings with ./scripts/deploy.sh (see ./scripts/deploy.sh help).
HELP
}

# Help must work on a fresh checkout, without .local/, Python or phone access.
case "${1:-}" in
    help|-h|--help) usage; exit 0 ;;
    '') usage >&2; exit 2 ;;
esac
source "$(dirname "$0")/remote.sh"

checked_remote() {
    remote "$@" || {
        code=$?
        if [[ $code == 255 ]]; then
            echo "SSH unreachable; poller state UNKNOWN" >&2
        fi
        return "$code"
    }
}

phone() {
    # SSH evaluates the command in a remote shell. Only pass literal action
    # names from the allowlist below. Stream archives and secrets on stdin.
    # Propagate failure so callers can distinguish a failed scan from success.
    checked_remote "python ~/.state-tracker/current/deploy/termux/manage.py $1"
}

case "${1:-}" in
    status)
        # Query the supervised listener, not the short-lived sshd child for
        # this login. runit reports seconds since the current process started;
        # a connected session alone cannot prove the listener stayed up.
        # Non-interactive Termux shells may lack SVDIR, so use the full path.
        # Keep the original status command last: its exit code must survive
        # even if the phone uses an unsupervised listener or sv is unavailable.
        # Only parse the listener (before "; run: log:"). The logger has its
        # own PID and uptime, which may span several listener restarts.
        checked_remote 'listener=$(sv status "$PREFIX/var/service/sshd")
            if [[ $listener =~ ^run:.*sshd:\ \(pid\ ([0-9]+)\)\ ([0-9]+)s ]]; then
                seconds=${BASH_REMATCH[2]}
                printf "SSH server: PID %s | uptime %dh %02dm %02ds\n" "${BASH_REMATCH[1]}" \
                    "$((seconds / 3600))" "$((seconds / 60 % 60))" "$((seconds % 60))"
            else
                echo "SSH server uptime unknown: $listener"
            fi
            python ~/.state-tracker/current/deploy/termux/manage.py status'
        ;;
    resources)
        # Send the small probe over stdin. It can inspect an existing release
        # without publishing code or restarting the process being measured.
        # Only forward exact, allowlisted actions. In particular, "resources
        # stop" belongs to the probe, not the poller's start/stop controls.
        case "$#:${2:-}" in
            1:) checked_remote 'python -' < scripts/resources.py ;;
            2:start|2:capture|2:history|2:stop) checked_remote "python - $2" < scripts/resources.py ;;
            *) echo "Use resources [start|capture|history|stop]" >&2; exit 2 ;;
        esac
        ;;
    start|stop|run|history|logs|fixture) phone "$1" ;;
    clear-history)
        [[ $# == 2 && $2 == --yes ]] || {
            echo "To erase only the last ten execution records, use: $0 clear-history --yes" >&2
            exit 2
        }
        phone clear-history
        ;;
    targets|config)
        [[ $# == 2 && $2 == sync ]] || { echo "Use $1 sync" >&2; exit 2; }
        file=targets.json
        if [[ $1 == config ]]; then
            file=deploy/termux/config.env
        fi
        # Send the helper as shell-quoted code so older phone releases need
        # no upgrade. Keep file contents on stdin, never in the command line.
        # A digest also catches a truncated stream that happens to parse.
        helper=$(python3 -c 'import shlex, sys; print(shlex.quote(sys.stdin.read()))' < scripts/sync_release.py)
        digest=$(shasum -a 256 < "$file")
        checked_remote "python -c $helper $1 ${digest%% *}" < "$file"
        ;;
    secrets)
        [[ ${2:-} == sync ]] || { echo "Use secrets sync" >&2; exit 2; }
        file="$config/secrets.json"
        # Check ownership and exact permissions before opening the SSH stream.
        # lstat semantics reject a symlink even if its target looks safe. The
        # phone separately validates the JSON against its deployed targets.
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
        # The first SSH call writes only tar bytes to stdout. Keep the archive
        # even on reset, so the operator can undo it before the next scan.
        # Listing catches an invalid archive locally; the phone then checks
        # names and contents under lock because two SSH calls are not atomic.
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
        # The archive path belongs to the Mac; never interpolate it into SSH.
        [[ -f ${2:-} ]] || { echo "Pass path to state tar archive" >&2; exit 2; }
        phone import < "$2"
        ;;
    *)
        usage >&2
        exit 2
        ;;
esac
