"""Exercise the actual SSH command locally, with an isolated Termux home."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


class SyncReleaseTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.root = self.home / ".state-tracker"
        self.original = self.root / "releases/original"
        self.current = self.root / "current"
        self.config = Path("deploy/termux/config.env")
        (self.original / self.config.parent).mkdir(parents=True)
        (self.home / self.config.parent).mkdir(parents=True)
        (self.home / "scripts").mkdir()
        for script in ("poller.sh", "remote.sh", "sync_release.py"):
            shutil.copy(Path("scripts") / script, self.home / "scripts")
        for module in ("manage.py", "runner.py", "config.env"):
            shutil.copy(self.config.parent / module, self.original / self.config.parent)
        (self.original / "poller").write_text("installed executable")
        (self.original / "targets.json").write_text("[]")
        self.current.symlink_to(self.original)
        (self.root / "secrets.json").write_text('{"TELEGRAM_BOT_TOKEN":"test","TELEGRAM_CHAT_ID":"1"}')
        # Run the final SSH argument exactly as a login shell would. No real
        # phone credentials, daemon, executable upload or network required.
        ssh = self.home / "ssh"
        ssh.write_text('#!/bin/bash\nexec bash -c "${!#}"\n')
        ssh.chmod(0o700)
        (self.home / "python").symlink_to(sys.executable)

    def sync(self, kind, expect_success=True):
        env = dict(os.environ, HOME=str(self.home), PREFIX=str(self.home),
                   PATH=str(self.home) + os.pathsep + os.environ["PATH"])
        result = subprocess.run(["bash", "scripts/poller.sh", kind, "sync"],
                                cwd=self.home, env=env, capture_output=True, text=True)
        self.assertEqual(result.returncode == 0, expect_success, result.stderr)
        return result

    def test_independent_updates_preserve_previous_release_and_binary(self):
        targets = '[{"name":"sample","enabled":false}]'
        (self.home / "targets.json").write_text(targets)
        self.sync("targets")
        first = self.current.resolve()
        self.assertEqual((first / self.config).read_bytes(), (self.original / self.config).read_bytes())
        self.assertEqual((self.original / "targets.json").read_text(), "[]")
        config = "POLL_INTERVAL_MINUTES=9\nLOG_MAX_BYTES=1024\nLOG_BACKUPS=3\n"
        (self.home / self.config).write_text(config)
        self.sync("config")
        self.assertEqual((self.current / self.config).read_text(), config)
        self.assertEqual((self.current / "targets.json").read_text(), targets)
        self.assertTrue((self.current / "poller").samefile(self.original / "poller"))
        self.assertEqual((self.root / "previous").resolve(), first)
        self.assertIn("already up to date", self.sync("config").stdout)

    def test_invalid_input_does_not_publish(self):
        (self.home / self.config).write_text("UNKNOWN=1")
        self.sync("config", False)
        for invalid in ("[", "[]", '[{"name":"sample","headers":{"X":"${MISSING}"}}]'):
            (self.home / "targets.json").write_text(invalid)
            self.sync("targets", False)
        self.assertEqual(self.current.resolve(), self.original)
        self.assertEqual(list(self.original.parent.iterdir()), [self.original])
