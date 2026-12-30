"""Termux operations invoked over SSH or by runit."""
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
    settings()
    if SECRET_FILE.exists():
        secrets()
    current = ROOT / "current"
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
    state = ROOT / "state"
    if not DOWN.exists():
        raise SystemExit("Stop polling first")
    if not clear and (any(state.iterdir()) or (ROOT / "imported").exists()):
        raise SystemExit("Import requires paused, empty, never-imported state")
    with tempfile.TemporaryDirectory(dir=ROOT) as tmp:
        staging = (ROOT / tmp) / "state"
        staging.mkdir(mode=0o700)
        with tarfile.open(fileobj=stream, mode="r|") as archive:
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
    fixture = ROOT / "fixture.json"
    if action in ("start", "fixture"):
        if action == "fixture":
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
            (ROOT / "next").unlink(missing_ok=True)
            DOWN.unlink()
        subprocess.run(["sv", "up", SERVICE], check=True)
    elif action == "stop":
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
