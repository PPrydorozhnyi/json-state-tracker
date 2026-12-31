"""Stage one settings file on Termux without installing or restarting services."""

import hashlib
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile


ROOT = Path.home() / ".state-tracker"
FILES = {"targets": "targets.json", "config": "deploy/termux/config.env"}


def check_targets(data):
    # Catch structural mistakes before switching. The running Go binary owns
    # full schema validation; invoking it here could send real notifications.
    targets = json.loads(data)
    if not isinstance(targets, list) or not targets:
        raise SystemExit("Expected a nonempty target array")
    names = set()
    for target in targets:
        if not isinstance(target, dict) or not isinstance(target.get("name"), str):
            raise SystemExit("Expected a named target")
        name = target["name"]
        if not name.strip() or name in names:
            raise SystemExit("Empty or duplicate target name")
        names.add(name)
        if not isinstance(target.get("enabled", True), bool):
            raise SystemExit("Expected a boolean enabled flag")


def publish(candidate, original):
    # Import from the candidate, not current: the installed modules resolve
    # RELEASE from their own paths. Reuse production settings validation,
    # secret-reference checks, pause handling and atomic symlink replacement.
    sys.path.insert(0, str(candidate / "deploy/termux"))
    import manage

    with manage.lock("operations.lock"), manage.lock("poll.lock"):
        # Another sync/deploy may have won while we staged the files. Never
        # roll its changes back by publishing a copy of an older release.
        if (ROOT / "current").resolve() != original:
            raise SystemExit("Release changed during sync; retry")
        manage.publish()


def sync(kind, digest):
    os.umask(0o077)
    data = sys.stdin.buffer.read()
    if hashlib.sha256(data).hexdigest() != digest:
        raise SystemExit("Incomplete transfer or local file changed; retry")
    if kind == "targets":
        check_targets(data)
    current = ROOT / "current"
    original = current.resolve(strict=True)
    relative = FILES[kind]
    if (original / relative).read_bytes() == data:
        print(f"{relative} already up to date")
        return

    # Only the executable, targets and Termux scripts are needed at runtime.
    # Hard-link the immutable executable on the same filesystem. Copy small
    # files separately so replacing one cannot alter the rollback release.
    candidate = Path(tempfile.mkdtemp(dir=ROOT / "releases", prefix="release."))
    try:
        os.link(original / "poller", candidate / "poller")
        shutil.copytree(original / "deploy", candidate / "deploy",
                        ignore=shutil.ignore_patterns("__pycache__"))
        if kind == "config":
            shutil.copyfile(original / "targets.json", candidate / "targets.json")
        (candidate / relative).write_bytes(data)
        publish(candidate, original)
    finally:
        # A disconnected client can lose output after the switch. Never
        # remove a published release just because printing confirmation failed.
        if current.resolve() != candidate and (ROOT / "previous").resolve() != candidate:
            shutil.rmtree(candidate)
    print(f"{relative} synchronized")


if __name__ == "__main__":
    try:
        sync(*sys.argv[1:])
    except BlockingIOError:
        sys.exit("Operation in progress; retry when idle")
    except (ValueError, TypeError, AttributeError):
        sys.exit("Invalid input; check targets.json and config.env")
    except OSError as error:
        sys.exit(f"Cannot sync release: {error}")
