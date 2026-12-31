"""Run via SSH on Termux. Two snapshots cost no extra wakeups between polls."""

import fcntl
import json
import os
from pathlib import Path
import sys
import time


BASELINE = Path.home() / ".state-tracker" / "resources.json"


def sample():
    # Use runit's PID, not a name search: this probe is also a Python process.
    # A paused service has no PID. Never substitute a worker or this probe.
    pid_file = Path(os.environ["PREFIX"]) / "var/service/state-tracker/supervise/pid"
    pid = pid_file.read_text().strip()
    if not pid.isdecimal():
        raise SystemExit("Supervisor not running. Check poller.sh status.")
    stat = (Path("/proc") / pid / "stat").read_text()
    if pid_file.read_text().strip() != pid:
        raise SystemExit("Supervisor changed during sampling. Retry.")

    # Linux field 2 (comm) can contain spaces and parentheses. After its final
    # ')' the first token is field 3. Fields 14/15 are user and kernel CPU
    # ticks; 16/17 count children already waited for (including Go scans).
    # A scan still in progress won't be charged until it exits. Sample idle.
    fields = stat.rsplit(")", 1)[1].split()
    ticks = os.sysconf("SC_CLK_TCK")
    return {
        "pid": pid,
        "start_ticks": int(fields[22 - 3]),
        "cpu": (int(fields[14 - 3]) + int(fields[15 - 3])) / ticks,
        "children": (int(fields[16 - 3]) + int(fields[17 - 3])) / ticks,
        "rss": int(fields[24 - 3]) * os.sysconf("SC_PAGE_SIZE") / 2**20,
        # Android blocks /proc/uptime here. BOOTTIME includes device sleep
        # and is unaffected by clock corrections during the comparison.
        "elapsed": time.clock_gettime(time.CLOCK_BOOTTIME),
    }


def compare(before, now):
    # Counters belong to one process lifetime. A recycled PID after restart
    # must not turn the old process's CPU time into apparent CPU savings.
    seconds = now["elapsed"] - before["elapsed"]
    if (seconds <= 0 or now["pid"] != before["pid"]
            or now["start_ticks"] != before["start_ticks"]):
        raise SystemExit("Supervisor or boot changed. Run poller.sh resources start again.")
    lines = [f"Measured {seconds / 3600:.2f} h (target 24 h), supervisor PID {now['pid']}"]
    for key, label in (("cpu", "Supervisor"), ("children", "Completed children")):
        used = now[key] - before[key]
        lines.append(f"{label} CPU: {used:.2f} s ({100 * used / seconds:.3f}% of one core)")
    # RSS is a gauge, not a cumulative counter. Two readings cannot establish
    # a peak, an average, or the battery cost of keeping the phone awake.
    lines.append(f"Supervisor RSS: {before['rss']:.2f} -> {now['rss']:.2f} MiB")
    return "\n".join(lines)


def measure(action):
    # Keep reports outside releases and independent of the active baseline.
    # History must work even after a reboot, while paused or after a stop.
    history = BASELINE.with_name("resources-history.txt")
    if action == "history":
        if not history.exists():
            print("No saved measurements.")
            return
        with history.open() as saved:
            for line in saved:
                print(line, end="")
        return
    if action == "start":
        now = sample()
        pending = BASELINE.with_suffix(".tmp")
        pending.write_text(json.dumps(now))
        pending.replace(BASELINE)
        print(f"Baseline saved for PID {now['pid']}. Run poller.sh resources in 24 hours.")
        return
    if not BASELINE.exists():
        raise SystemExit("No baseline. Run poller.sh resources start first.")

    report = compare(json.loads(BASELINE.read_text()), sample())
    if action in ("capture", "stop"):
        # Use wall time only as a readable label. Each report still measures
        # from the original baseline, never from the previous capture.
        stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        report = f"{stamp} [{action}]\n{report}"
        with history.open("a") as saved:
            saved.write(report + "\n\n")
            saved.flush()
            os.fsync(saved.fileno())
        # A failed sample or disk write must leave the baseline available.
        # This stops measurement only; never send a signal to the poller.
        if action == "stop":
            BASELINE.unlink()
    print(report)


def main():
    # Serialize overlapping SSH sessions so a slow stop cannot erase another
    # session's new baseline. No lock is held between invocations.
    with BASELINE.with_suffix(".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        measure(sys.argv[1] if len(sys.argv) > 1 else "show")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError) as error:
        sys.exit(f"Cannot read or save resource measurements: {error}")
