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

ROOT = Path.home() / ".state-tracker"
RELEASE = Path(__file__).resolve().parents[2]
SERVICE = Path(os.environ.get("PREFIX", "/nonexistent")) / "var/service/state-tracker"
STOP = threading.Event()
TIMEOUT = 300


@contextmanager
def lock(name):
    with (ROOT / name).open("a") as handle:
        fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield


def save(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, mode="w", delete=False) as tmp:
        json.dump(data, tmp)
    os.replace(tmp.name, path)


def read(name, default=None):
    path = ROOT / name
    return json.loads(path.read_text()) if path.exists() else default


def settings():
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
    return start + (max(0, now - start) // interval + 1) * interval


def capture(pipe, secrets):
    _, size, backups = settings()
    path = ROOT / "poll.log"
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
            for secret in hidden:
                if secret:
                    line = line.replace(secret, "[redacted]")
            text = line.rstrip().encode()[:size - 1].decode(errors="ignore")
            if handler.stream.tell() + len(text.encode()) + 1 > size:
                handler.doRollover()
            handler.emit(logging.makeLogRecord({"msg": text}))
    finally:
        handler.close()


def poll(secrets):
    fixture = ROOT / "fixture.json"
    testing = fixture.exists()
    if testing:
        secrets = {"TELEGRAM_BOT_TOKEN": "fixture", "TELEGRAM_CHAT_ID": "fixture"}
    env = dict(os.environ, **secrets)
    env.update(MASK_SECRETS="false", TARGETS_FILE=str(fixture if testing else RELEASE / "targets.json"),
               TARGET_SECRETS=json.dumps(secrets.get("TARGET_SECRETS", {})),
               HEALTHCHECKS_URL=secrets.get("HEALTHCHECKS_URL", ""))
    started = time.time()
    save(ROOT / "active", started)
    reason = None
    try:
        with subprocess.Popen([RELEASE / "poller"], cwd=ROOT, env=env, text=True,
                              errors="replace", stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT) as child:
            reader = threading.Thread(target=capture, args=(child.stdout, secrets))
            reader.start()
            deadline = time.monotonic() + TIMEOUT
            while child.poll() is None:
                stopped = STOP.wait(0.25) or (ROOT / "stopping").exists()
                if stopped or time.monotonic() >= deadline:
                    reason = "STOPPED" if stopped else "TIMEOUT"
                    child.terminate()
                    try:
                        child.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        child.kill()
                        child.wait()
                    break
            reader.join()
        result = reason or ("SUCCESS" if child.returncode == 0 else "FAILED")
        row = dict(start=started, duration=round(time.time() - started, 2), fixture=testing,
                   result=result, exit=child.returncode)
        save(ROOT / "history", (read("history", []) + [row])[-10:])
        return int(result != "SUCCESS")
    finally:
        (ROOT / "active").unlink(missing_ok=True)


def supervise(load_secrets):
    interval, _, _ = settings()
    due = read("next", time.time())
    if due > time.time() + interval:
        due = time.time() + interval
    save(ROOT / "next", due)
    while not STOP.is_set():
        if (ROOT / "current").resolve() != RELEASE:
            os.execv(sys.executable, [sys.executable, str(ROOT / "current/deploy/termux/manage.py"), "daemon"])
        now = time.time()
        if now < due:
            STOP.wait(min(2, due - now))
            continue
        try:
            with lock("poll.lock"):
                if not STOP.is_set() and not (SERVICE / "down").exists():
                    poll({} if (ROOT / "fixture.json").exists() else load_secrets())
        except BlockingIOError:
            # A manual poll or maintenance already owns this tick.
            STOP.wait(1)
            continue
        due = next_tick(due, time.time(), interval)
        save(ROOT / "next", due)


def trap_signals():
    for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, lambda *_: STOP.set())
