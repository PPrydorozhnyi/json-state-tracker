"""Termux operations invoked over SSH or by runit.

scripts/poller.sh owns the public command syntax, confirmation flags and Mac
paths. This module runs on the phone: `sync` consumes JSON, `backup` produces
tar, and `import` / `clear-snapshots` consume tar. Keep binary stdout clean.
The installer invokes `publish` from a candidate release; runit invokes
`daemon` through current. Neither is an operator command on the Mac.
"""
from collections import deque
from datetime import datetime, timezone
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.parse import urlsplit

import runner
from runner import RELEASE, ROOT, SERVICE, lock, read, save, settings

DOWN = SERVICE / "down"
SECRET_FILE = ROOT / "secrets.json"


def validate(data):
    """Validate a complete replacement, not a patch to the last secret file.

    Reject unexpected keys before runner.poll merges settings into the child's
    environment. Error messages can name missing keys, never their values.
    This checks header references, not the full Go target schema or credentials.
    """
    required = {"TELEGRAM_BOT_TOKEN", "TELEGRAM_CHAT_ID"}
    if not isinstance(data, dict) or data.keys() - required - {"HEALTHCHECKS_URL", "TARGET_SECRETS"}:
        raise SystemExit("Unexpected secret configuration")
    targets = data.get("TARGET_SECRETS", {})
    if not isinstance(targets, dict):
        raise SystemExit("TARGET_SECRETS must be a JSON object")
    for text in [data.get(k) for k in required] + list(targets.values()):
        if not isinstance(text, str) or not text.strip() or not text.isprintable():
            raise SystemExit("Expected nonempty single-line Telegram and target values")
    url = data.get("HEALTHCHECKS_URL", "")
    if not isinstance(url, str):
        raise SystemExit("HEALTHCHECKS_URL must be a string")
    url = url.strip()
    if url:
        parsed = urlsplit(url)
        if parsed.scheme != "https" or not parsed.hostname or parsed.username is not None:
            raise SystemExit("Expected HTTPS heartbeat URL")
    data["HEALTHCHECKS_URL"] = url
    # Disabled targets may still reference retired secrets. Check only enabled
    # targets and support placeholders embedded in larger header strings.
    for target in json.loads((RELEASE / "targets.json").read_text()):
        if target.get("enabled", True):
            for header in target.get("headers", {}).values():
                for name in re.findall(r"\$\{([A-Za-z_][A-Za-z0-9_]*)\}", header):
                    if name not in targets:
                        raise SystemExit(f"Missing target secret: {name}")
    return data


def secrets():
    if not SECRET_FILE.exists():
        raise SystemExit("Run secrets sync first")
    return validate(read("secrets.json"))


def publish():
    # RELEASE is the candidate, not current. On first install secrets may not
    # exist yet; on upgrades detect missing references before switching code.
    settings()
    if SECRET_FILE.exists():
        secrets()
    current = ROOT / "current"
    # Replace each link with a same-directory rename. The two changes are not
    # one transaction: update previous first, then make current the commit point.
    # Never toggle the runit down marker here; redeploy must preserve a pause.
    if current.is_symlink():
        previous = ROOT / "previous.new"
        previous.unlink(missing_ok=True)
        previous.symlink_to(current.resolve())
        previous.replace(ROOT / "previous")
    link = ROOT / "current.new"
    link.unlink(missing_ok=True)
    link.symlink_to(RELEASE)
    link.replace(current)
    print("Published", RELEASE.name, "(paused)" if DOWN.exists() else "(enabled)")


def restore(stream, *, clear=False):
    """Validate a snapshot archive before either importing or resetting state.

    Both directions stage the input under ROOT. For import, the archive is the
    proposed baseline. For reset, it proves the Mac saved an exact copy first.
    The caller owns both locks, so a manual poll cannot modify state mid-check.
    """
    state = ROOT / "state"
    if not DOWN.exists():
        raise SystemExit("Stop polling first")
    if not clear and (any(state.iterdir()) or (ROOT / "imported").exists()):
        raise SystemExit("Import requires paused, empty, never-imported state")
    with tempfile.TemporaryDirectory(dir=ROOT) as tmp:
        staging = (ROOT / tmp) / "state"
        staging.mkdir(mode=0o700)
        with tarfile.open(fileobj=stream, mode="r|") as archive:
            # SSH stdin is not seekable. Accept only direct regular JSON files
            # with tracker names; never extract arbitrary paths or links. 'xb'
            # rejects duplicates. JSON decoding checks syntax, not field types.
            for member in archive:
                if member.isdir() and member.name == "state":
                    continue
                if not member.isfile() or not re.fullmatch(
                        r"state/[a-z0-9-]+(?:\.pending)?\.json", member.name):
                    raise SystemExit("Unexpected archive member")
                raw = archive.extractfile(member).read()
                json.loads(raw)
                with (staging / member.name.split("/")[1]).open("xb") as output:
                    output.write(raw)
        if not any(staging.iterdir()):
            raise SystemExit("Empty archive")
        if clear:
            # A manual poll could have changed snapshots during the backup transfer.
            if state.is_symlink() or set(p.name for p in state.iterdir()) != set(p.name for p in staging.iterdir()):
                raise SystemExit("Snapshot set differs from backup; nothing cleared")
            for saved in staging.iterdir():
                current = state / saved.name
                if current.is_symlink() or not current.is_file() or current.read_bytes() != saved.read_bytes():
                    raise SystemExit("Snapshot differs from backup; nothing cleared")
            # Move the old directory into temporary storage for cleanup on
            # exit. The Mac archive remains the recovery copy. Resetting the
            # marker allows one restore before any new scan repopulates state.
            state.rename(staging.parent / "original")
            state.mkdir(mode=0o700)
            (ROOT / "imported").unlink(missing_ok=True)
            print("Snapshots and pending guards cleared. Polling remains paused.")
            return
        staging.replace(state)
        (ROOT / "imported").touch()


def utc(stamp):
    return datetime.fromtimestamp(stamp, timezone.utc).isoformat(timespec="seconds") if stamp else "none"


def summary(row):
    prefix = "FIXTURE " if row.get("fixture") else ""
    return prefix + f"{utc(row['start'])} {row['result']} {row['duration']}s exit={row['exit']}"


def status():
    """Combine three independent signals: desired state (down marker), actual
    supervisor state (sv), and scan progress (active/next/history). A manual
    scan can be running while scheduling is disabled. Status is a best-effort
    snapshot, not a transaction across multiple files and the supervisor.
    """
    interval, _, _ = settings()
    history = read("history", [])
    enabled = not DOWN.exists()
    service = subprocess.run(["sv", "status", SERVICE], text=True, capture_output=True)
    due = read("next") if enabled else None
    active = read("active")
    if active:
        try:
            with lock("poll.lock"):
                active = None  # Stale marker after abrupt process death.
        except BlockingIOError:
            pass
    state = "WAITING" if history else "NO HISTORY"
    if active:
        state = "RUNNING since " + utc(active)
    elif not enabled:
        state = "PAUSED"
    elif not service.stdout.startswith("run:"):
        state = "SERVICE DOWN"
    elif due and time.time() > due + min(interval, 60):
        # This local lateness threshold is unrelated to Healthchecks.io grace.
        state = "OVERDUE"
    elif history and history[-1]["result"] != "SUCCESS":
        state = "FAILED"
    print("SSH: reachable | schedule:", "enabled" if enabled else "disabled", "|", state)
    print("Supervisor:", service.stdout.strip() or "unavailable")
    print("Interval:", interval // 60, "min | next:", utc(due))
    print("Last:", summary(history[-1]) if history else "none")
    monitored = not (ROOT / "fixture.json").exists() and read("secrets.json", {}).get("HEALTHCHECKS_URL")
    print("Last heartbeat:", utc(read("heartbeat")) if monitored else "disabled")


def control(action):
    # Only called under operations.lock. Most commands also hold poll.lock;
    # start and stop coordinate with a worker that must be able to take it.
    fixture = ROOT / "fixture.json"
    if action in ("start", "fixture"):
        if action == "fixture":
            # A disabled target still exercises the real Go configuration path.
            # runner.py also substitutes fake credentials and a one-minute tick.
            if not DOWN.exists() or (ROOT / "imported").exists():
                raise SystemExit("Fixture only allowed before cutover while paused")
            save(fixture, [{"name": "fixture", "enabled": False, "format": "json",
                            "endpoint": "https://fixture.invalid", "item_path": "items",
                            "fields": [{"name": "label", "path": "label"}]}])
        else:
            if fixture.exists():
                raise SystemExit("Stop the fixture first")
            secrets()
        (ROOT / "stopping").unlink(missing_ok=True)
        if DOWN.exists():
            # Resume immediately, but don't reset an already-running schedule
            # when an operator repeats start after an uncertain SSH response.
            (ROOT / "next").unlink(missing_ok=True)
            DOWN.unlink()
        subprocess.run(["sv", "up", SERVICE], check=True)
    elif action == "stop":
        # Persist intent first. sv stops the supervised daemon, while a manual
        # scan started by a separate SSH session sees the transient stopping
        # marker. Wait for the poll lock before removing fixture isolation.
        DOWN.touch()
        stopping = ROOT / "stopping"
        stopping.touch()
        try:
            subprocess.run(["sv", "-w", "20", "down", SERVICE], check=True)
            for _ in range(60):
                try:
                    with lock("poll.lock"):
                        fixture.unlink(missing_ok=True)
                        print("Paused")
                        return
                except BlockingIOError:
                    time.sleep(0.25)
            raise SystemExit("Poll did not stop; inspect status")
        finally:
            stopping.unlink(missing_ok=True)
    elif action == "clear-history":
        save(ROOT / "history", [])
        print("Execution history cleared; snapshots and schedule unchanged")
    elif action == "sync":
        # Don't show a successful ping to the previous endpoint as proof the
        # new one works. A failed validation leaves the installed file intact.
        data = validate(json.load(sys.stdin))
        if read("secrets.json", {}).get("HEALTHCHECKS_URL") != data["HEALTHCHECKS_URL"]:
            (ROOT / "heartbeat").unlink(missing_ok=True)
        save(SECRET_FILE, data)
        print("Secrets synchronized; effective next run")
    elif action == "publish":
        publish()
    elif action in ("import", "clear-snapshots"):
        restore(sys.stdin.buffer, clear=action == "clear-snapshots")
    elif action == "backup":
        with tarfile.open(fileobj=sys.stdout.buffer, mode="w|") as archive:
            archive.add(ROOT / "state", arcname="state")
    else:
        raise SystemExit("Unknown command")


def main(action):
    os.umask(0o077)
    runner.trap_signals()
    if action == "daemon":
        runner.supervise(secrets)
    elif action == "status":
        status()
    elif action == "history":
        for row in read("history", []):
            print(summary(row))
    elif action == "logs":
        if (ROOT / "poll.log").exists():
            with (ROOT / "poll.log").open() as log:
                sys.stdout.writelines(deque(log, 100))
    elif action == "run":
        with lock("poll.lock"):
            sys.exit(runner.poll(secrets()))
    else:
        # Acquire in a consistent order. stop must not hold poll.lock while
        # waiting for sv: a running scan already holds it. Read-only commands
        # above remain available while a long poll or maintenance is in flight.
        with lock("operations.lock"):
            if action in ("start", "stop"):
                control(action)
            else:
                with lock("poll.lock"):
                    control(action)


if __name__ == "__main__":
    try:
        main(sys.argv[1])
    except BlockingIOError:
        sys.exit("Operation in progress; retry when idle")
    except (ValueError, tarfile.TarError):
        sys.exit("Invalid input; check settings, JSON or archive")
