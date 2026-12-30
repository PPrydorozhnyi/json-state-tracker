import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "termux"))
import manage
import runner


class PhoneTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.release = self.root / "release"
        self.config = self.release / "deploy/termux/config.env"
        self.config.parent.mkdir(parents=True)
        self.config.write_text("POLL_INTERVAL_MINUTES=7\nLOG_MAX_BYTES=64\nLOG_BACKUPS=2\n")
        (self.release / "targets.json").write_text("[]")
        (self.root / "state").mkdir()
        for module in (runner, manage):
            self.enterContext(patch.multiple(module, ROOT=self.root, RELEASE=self.release))
        self.enterContext(patch.multiple(manage, DOWN=self.root / "down",
                                         SECRET_FILE=self.root / "secrets.json"))
        manage.DOWN.touch()
        self.credentials = {"TELEGRAM_BOT_TOKEN": "fake-token", "TELEGRAM_CHAT_ID": "1"}

    @patch("runner.trap_signals")
    def test_clear_history_preserves_snapshots_and_schedule(self, _signals):
        runner.save(self.root / "history", [{"result": "SUCCESS"}])
        preserved = ("state/x.json", "state/x.pending.json", "next", "heartbeat", "poll.log")
        for name in preserved:
            (self.root / name).write_text("original")
        with runner.lock("poll.lock"), self.assertRaises(BlockingIOError):
            manage.main("clear-history")
        self.assertTrue(runner.read("history"))
        for _ in range(2):
            manage.main("clear-history")
            self.assertEqual(runner.read("history"), [])
        for name in preserved:
            self.assertEqual((self.root / name).read_text(), "original")
        self.assertTrue(manage.DOWN.exists())

    def test_clear_snapshots_requires_paused_matching_backup_and_allows_restore(self):
        state = self.root / "state"
        (self.root / "imported").touch()
        runner.save(self.root / "history", ["kept"])
        for name in ("x.json", "x.pending.json", "y.json"):
            runner.save(state / name, {})
        stream = io.BytesIO()
        with tarfile.open(fileobj=stream, mode="w") as archive:
            archive.add(state, arcname="state")
        backup = stream.getvalue()
        manage.DOWN.unlink()
        with self.assertRaises(SystemExit):
            manage.restore(io.BytesIO(backup), clear=True)
        manage.DOWN.touch()
        runner.save(state / "x.json", {"new": {}})
        with self.assertRaises(SystemExit):
            manage.restore(io.BytesIO(backup), clear=True)
        self.assertEqual(len(list(state.iterdir())), 3)
        runner.save(state / "x.json", {})
        manage.restore(io.BytesIO(backup), clear=True)
        self.assertFalse(any(state.iterdir()))
        self.assertEqual(runner.read("history"), ["kept"])
        self.assertTrue(manage.DOWN.exists())
        manage.restore(io.BytesIO(backup))
        self.assertEqual(len(list(state.iterdir())), 3)

    def test_schedule(self):
        self.assertEqual(runner.settings(), (420, 64, 2))
        self.assertEqual(runner.next_tick(100, 101, 420), 520)
        self.assertEqual(runner.next_tick(100, 945, 420), 1360)
        self.config.write_text(self.config.read_text().replace("=7", "=0"))
        with self.assertRaises(SystemExit):
            runner.settings()

    def test_fixture_with_real_binary(self):
        subprocess.run(["go", "build", "-o", self.release / "poller", "."], check=True)
        with patch("manage.subprocess.run"):
            manage.control("fixture")
        self.assertEqual(runner.settings()[0], 60)
        self.assertEqual(runner.poll({}), 0)
        self.assertFalse(any((self.root / "state").iterdir()))
        self.assertIsNone(runner.read("heartbeat"))
        self.assertTrue(runner.read("history")[0]["fixture"])
        with patch("manage.subprocess.run"):
            manage.control("stop")
        self.assertFalse((self.root / "fixture.json").exists())
        self.assertEqual(runner.settings()[0], 420)

    def test_paused_release_and_lock(self):
        manage.publish()
        manage.publish()
        self.assertTrue(manage.DOWN.exists())
        self.assertEqual((self.root / "current").resolve(), self.release)
        with runner.lock("poll.lock"), self.assertRaises(BlockingIOError), runner.lock("poll.lock"):
            self.fail("concurrent poll acquired lock")

    def test_log_size_retention_and_redaction(self):
        runner.capture(io.StringIO("fake-token ❤️ example\n" * 50), self.credentials)
        logs = list(self.root.glob("poll.log*"))
        self.assertEqual(len(logs), 3)
        for log in logs:
            self.assertLessEqual(log.stat().st_size, 64)
            self.assertNotIn("fake-token", log.read_text())

    def test_poll_result_independent_of_heartbeat(self):
        binary = self.release / "poller"
        binary.write_text("#!/bin/sh\necho 'tracker: heartbeat delivered'\nexit 1\n")
        binary.chmod(0o700)
        self.assertEqual(runner.poll(self.credentials), 1)
        self.assertIsNotNone(runner.read("heartbeat"))
        self.assertEqual(runner.read("history")[0]["result"], "FAILED")
        self.assertFalse((self.root / "active").exists())

    def test_secrets(self):
        self.assertEqual(manage.validate(self.credentials)["HEALTHCHECKS_URL"], "")
        (self.release / "targets.json").write_text('[{"headers":{"Cookie":"${TEST}"}}]')
        with self.assertRaises(SystemExit):
            manage.validate(self.credentials)
        self.credentials["TARGET_SECRETS"] = {"TEST": "example"}
        with patch("sys.stdin", io.StringIO(json.dumps(self.credentials))):
            manage.control("sync")
        self.assertEqual(manage.SECRET_FILE.stat().st_mode & 0o777, 0o600)
        with self.assertRaises(SystemExit):
            manage.validate(dict(self.credentials, HEALTHCHECKS_URL="http://example.invalid"))

    def test_state_import(self):
        def archive(*names):
            stream = io.BytesIO()
            with tarfile.open(fileobj=stream, mode="w") as tar:
                for name in names:
                    info = tarfile.TarInfo(name)
                    info.size = 2
                    tar.addfile(info, io.BytesIO(b"{}"))
            stream.seek(0)
            return stream

        with self.assertRaises(SystemExit):
            manage.restore(archive("state/x.json", "../outside.json"))
        manage.restore(archive("state/x.json", "state/x.pending.json"))
        self.assertTrue((self.root / "state/x.pending.json").exists())
        with self.assertRaises(SystemExit):
            manage.restore(archive("state/new.json"))
