"""Single-flight polling, fixed start intervals and bounded local diagnostics."""
from contextlib import contextmanager
import fcntl
import json
import logging
from logging.handlers import RotatingFileHandler
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import threading
import time

# Resolve current once per process. A deployment may replace that symlink while
# we sleep. Keep each scan's binary, settings and targets in the same release;
# mutable data must instead live in ROOT so upgrades do not reset the baseline.
ROOT = Path.home() / ".state-tracker"
RELEASE = Path(__file__).resolve().parents[2]
SERVICE = Path(os.environ.get("PREFIX", "/nonexistent")) / "var/service/state-tracker"
STOP = threading.Event()
TIMEOUT = 300


@contextmanager
def lock(name):
    """Take a process-wide advisory lock for the duration of the with block.

    Contention raises BlockingIOError immediately: the daemon retries, whereas
    an SSH command reports busy. Closing the descriptor releases the lock even
    on exception. Never delete the lock file: a new inode would let another
    process acquire a different lock while the original owner still works.
    """
    with (ROOT / name).open("a") as handle:
        fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield


def save(path, data):
    # Keep the temporary file beside its destination so rename is atomic.
    # Readers see the previous or the complete new JSON document. This doesn't
    # serialize read-modify-write sequences: the caller still needs a lock.
    with tempfile.NamedTemporaryFile(dir=path.parent, mode="w", delete=False) as tmp:
        json.dump(data, tmp)
    os.replace(tmp.name, path)


def read(name, default=None):
    # Missing metadata is normal before the first scan. Corrupt JSON is not:
    # let it surface rather than guessing a new schedule or forgetting history.
    path = ROOT / name
    return json.loads(path.read_text()) if path.exists() else default


def settings():
    """Parse an allowlisted data file, never a shell script.

    The operator configures minutes; all runtime deadlines use seconds.
    Fixture mode changes the interval without modifying the release. Status
    and the scheduler must use the same override to avoid false overdue alerts.
    """
    lines = (RELEASE / "deploy/termux/config.env").read_text().splitlines()
    values = dict(line.split("=", 1) for line in lines if line and not line.startswith("#"))
    limits = {"POLL_INTERVAL_MINUTES": 525600, "LOG_MAX_BYTES": 1 << 30, "LOG_BACKUPS": 100}
    if values.keys() != limits.keys():
        raise SystemExit("Unexpected or missing config.env keys")
    for key, maximum in limits.items():
        if not values[key].isdigit() or not 1 <= int(values[key]) <= maximum:
            raise SystemExit(f"Invalid {key}")
    minutes = 1 if (ROOT / "fixture.json").exists() else int(values["POLL_INTERVAL_MINUTES"])
    return minutes * 60, int(values["LOG_MAX_BYTES"]), int(values["LOG_BACKUPS"])


def next_tick(start, now, interval):
    # Anchor to the scheduled start, not completion. A scan due at 12:00 that
    # finishes at 12:37 on a 30-minute interval next runs at 13:00, not 13:07.
    # Skip elapsed slots instead of issuing a burst of catch-up requests.
    return start + (max(0, now - start) // interval + 1) * interval


def capture(pipe, secrets):
    """Drain merged stdout/stderr concurrently so a full pipe cannot stall Go.

    A successful heartbeat is independent of the process exit code: individual
    targets may have failed. The exact marker is a protocol with heartbeat.go.
    A Go replacement can send this outcome as structured data instead.
    """
    _, size, backups = settings()
    path = ROOT / "poll.log"
    # RotatingFileHandler won't prune older high-numbered files when an
    # operator lowers LOG_BACKUPS. Keep the current file plus N archives.
    for old in ROOT.glob("poll.log.*"):
        if old.suffix[1:].isdigit() and int(old.suffix[1:]) > backups:
            old.unlink()
    hidden = [secrets["TELEGRAM_BOT_TOKEN"], secrets.get("HEALTHCHECKS_URL"),
              *secrets.get("TARGET_SECRETS", {}).values()]
    handler = RotatingFileHandler(path, maxBytes=size, backupCount=backups, encoding="utf-8")
    try:
        for line in pipe:
            if line.rstrip() == "tracker: heartbeat delivered":
                save(ROOT / "heartbeat", time.time())
            # Replace known literal values before truncation; cutting first
            # could reveal a partial secret. This is not a general log sanitizer.
            for secret in hidden:
                if secret:
                    line = line.replace(secret, "[redacted]")
            # The budget is bytes, not Unicode characters. Reserve a newline,
            # discard an incomplete UTF-8 suffix and rotate before writing.
            text = line.rstrip().encode()[:size - 1].decode(errors="ignore")
            if handler.stream.tell() + len(text.encode()) + 1 > size:
                handler.doRollover()
            handler.emit(logging.makeLogRecord({"msg": text}))
    finally:
        handler.close()


def poll(secrets):
    """Execute one scan while the caller owns poll.lock, scheduled or manual.

    The manager returns 0/1 for shell automation but stores the child's actual
    return code and the supervisor's reason separately. A graceful SIGTERM
    handler may exit successfully even though this was not a complete scan.
    """
    fixture = ROOT / "fixture.json"
    testing = fixture.exists()
    if testing:
        secrets = {"TELEGRAM_BOT_TOKEN": "fixture", "TELEGRAM_CHAT_ID": "fixture"}
    # The Go CLI expects environment strings, not a nested JSON object.
    # Set the optional heartbeat explicitly to avoid an inherited live URL
    # during fixture runs. GitHub masking directives would expose values here.
    env = dict(os.environ, **secrets)
    env.update(MASK_SECRETS="false", TARGETS_FILE=str(fixture if testing else RELEASE / "targets.json"),
               TARGET_SECRETS=json.dumps(secrets.get("TARGET_SECRETS", {})),
               HEALTHCHECKS_URL=secrets.get("HEALTHCHECKS_URL", ""))
    started = time.time()
    save(ROOT / "active", started)
    reason = None
    try:
        # Go uses a relative state/ path. cwd must stay at ROOT even when the
        # binary is executed from an immutable release or an SSH working dir.
        with subprocess.Popen([RELEASE / "poller"], cwd=ROOT, env=env, text=True,
                              errors="replace", stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT) as child:
            reader = threading.Thread(target=capture, args=(child.stdout, secrets))
            reader.start()
            # Use elapsed time for the watchdog: clock synchronization must
            # not extend or shorten a running scan. History uses wall time.
            deadline = time.monotonic() + TIMEOUT
            while child.poll() is None:
                stopped = STOP.wait(0.25) or (ROOT / "stopping").exists()
                if stopped or time.monotonic() >= deadline:
                    reason = "STOPPED" if stopped else "TIMEOUT"
                    # SIGTERM asks main.go to cancel its context. Code that
                    # ignores cancellation can still block, so escalate after
                    # ten seconds. SIGKILL skips deferred cleanup. Wait for
                    # actual exit before releasing the lock or starting again.
                    child.terminate()
                    try:
                        child.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        child.kill()
                        child.wait()
                    break
            # Drain final diagnostics and heartbeat before recording completion.
            reader.join()
        result = reason or ("SUCCESS" if child.returncode == 0 else "FAILED")
        row = dict(start=started, duration=round(time.time() - started, 2), fixture=testing,
                   result=result, exit=child.returncode)
        save(ROOT / "history", (read("history", []) + [row])[-10:])
        return int(result != "SUCCESS")
    finally:
        (ROOT / "active").unlink(missing_ok=True)


def supervise(load_secrets):
    """Long-lived runit process. Only one scheduled scan runs at a time.

    Persist the next Unix timestamp for reboot/redeploy. An overdue timestamp
    gives one immediate scan, then next_tick skips the missed intervals. Cap
    future timestamps so reducing the interval cannot leave a long stale wait.
    """
    interval, _, _ = settings()
    due = read("next", time.time())
    if due > time.time() + interval:
        due = time.time() + interval
    save(ROOT / "next", due)
    while not STOP.is_set():
        if (ROOT / "current").resolve() != RELEASE:
            # Replace this process between polls. Keep the PID runit supervises
            # and let the new code reload settings and the persisted deadline.
            os.execv(sys.executable, [sys.executable, str(ROOT / "current/deploy/termux/manage.py"), "daemon"])
        now = time.time()
        if now < due:
            # STOP wakes the wait immediately. Short waits also detect release
            # switches without a separate filesystem watcher or restart signal.
            STOP.wait(min(2, due - now))
            continue
        try:
            with lock("poll.lock"):
                # Recheck pause after acquisition; stop may have raced the tick.
                # Load secrets per scan, so sync does not require a restart.
                if not STOP.is_set() and not (SERVICE / "down").exists():
                    poll({} if (ROOT / "fixture.json").exists() else load_secrets())
        except BlockingIOError:
            # A manual poll or maintenance owns the lock. Retry the same due
            # tick; a manual scan doesn't consume or reschedule a scheduled one.
            STOP.wait(1)
            continue
        due = next_tick(due, time.time(), interval)
        save(ROOT / "next", due)


def trap_signals():
    # Keep signal handlers small. The normal loop forwards termination to its
    # child and records the outcome rather than exiting inside the handler.
    for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, lambda *_: STOP.set())
