"""Offline behavioral checks for the phone tools and their future Go port.

Run from the repository root. Tests use private temporary directories instead
of SSH or a phone. The fixture smoke test compiles Go locally; it exercises a
disabled target, not a production website or live messaging service.
"""
import io
from contextlib import redirect_stdout
import importlib.util
import json
import os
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


class ResourceTest(unittest.TestCase):
    def setUp(self):
        # Load by path to avoid picking up an unrelated installed resources package.
        spec = importlib.util.spec_from_file_location(
            "probe", Path(__file__).resolve().parents[2] / "scripts/resources.py")
        self.probe = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.probe)
        self.before = dict(pid="42", start_ticks=20, elapsed=100, cpu=5, children=1, rss=7)

    def test_actual_duration_and_separate_child_cpu(self):
        now = dict(self.before, elapsed=3700, cpu=41, children=19, rss=8)
        report = self.probe.compare(self.before, now)
        self.assertIn("Measured 1.00 h", report)
        self.assertIn("Supervisor CPU: 36.00 s (1.000%", report)
        self.assertIn("Completed children CPU: 18.00 s (0.500%", report)
        self.assertIn("7.00 -> 8.00 MiB", report)

    def test_recycled_pid_invalidates_baseline(self):
        with self.assertRaisesRegex(SystemExit, "resources start"):
            self.probe.compare(self.before, dict(self.before, elapsed=200, start_ticks=30))

    def test_capture_and_stop_keep_cumulative_history(self):
        with tempfile.TemporaryDirectory() as tmp, redirect_stdout(io.StringIO()):
            baseline = Path(tmp) / "resources.json"
            self.probe.BASELINE = baseline
            baseline.write_text(json.dumps(self.before))
            with patch.object(self.probe, "sample", side_effect=[
                dict(self.before, elapsed=200), dict(self.before, elapsed=3700),
                dict(self.before, elapsed=7300),
            ]):
                self.probe.measure("show")
                self.probe.measure("capture")
                self.assertEqual(json.loads(baseline.read_text()), self.before)
                self.probe.measure("stop")
            self.assertFalse(baseline.exists())
            with redirect_stdout(io.StringIO()) as output:
                self.probe.measure("history")
            reports = output.getvalue()
            self.assertEqual(reports.count("Measured"), 2)
            self.assertIn("Z [capture]\nMeasured 1.00 h", reports)
            self.assertIn("Z [stop]\nMeasured 2.00 h", reports)

    def test_failed_final_write_keeps_baseline(self):
        with tempfile.TemporaryDirectory() as tmp:
            self.probe.BASELINE = Path(tmp) / "resources.json"
            self.probe.BASELINE.write_text(json.dumps(self.before))
            (Path(tmp) / "resources-history.txt").mkdir()
            with patch.object(self.probe, "sample", return_value=dict(self.before, elapsed=200)):
                with self.assertRaises(OSError):
                    self.probe.measure("stop")
            self.assertTrue(self.probe.BASELINE.exists())


class RemoteTest(unittest.TestCase):
    def test_connection_retries_do_not_replay_a_remote_command(self):
        # SSH exit 255 can also mean the connection failed after dispatch.
        # Let OpenSSH handle connect attempts, never rerun the whole command.
        with tempfile.TemporaryDirectory() as tmp:
            ssh = Path(tmp) / "ssh"
            ssh.write_text('#!/bin/sh\necho "$@" >> "$CALLS"\nexit 255\n')
            ssh.chmod(0o700)
            calls = Path(tmp) / "calls"
            env = dict(os.environ, PATH=tmp + os.pathsep + os.environ["PATH"], CALLS=str(calls))
            result = subprocess.run(["bash", "scripts/poller.sh", "run"], env=env,
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 255)
            self.assertIn("UNKNOWN", result.stderr)
            invocation, = calls.read_text().splitlines()
            for option in ("ConnectTimeout=45", "ConnectionAttempts=3",
                           "BatchMode=yes", "StrictHostKeyChecking=yes"):
                self.assertIn(option, invocation.split())


class HelpTest(unittest.TestCase):
    def test_help_is_local_and_lists_public_commands(self):
        # A guard executable makes accidental connections fail locally, even
        # on a developer Mac with working production SSH credentials.
        commands = {
            "poller.sh": ("status", "resources start", "resources capture", "resources history",
                          "resources stop", "history", "logs", "start", "stop", "run", "fixture",
                          "targets sync", "config sync", "secrets sync", "backup", "import ARCHIVE", "clear-history --yes",
                          "clear-snapshots --yes"),
            "deploy.sh": ("--binary", "--native"),
        }
        with tempfile.TemporaryDirectory() as tmp:
            ssh = Path(tmp) / "ssh"
            ssh.write_text("#!/bin/sh\nexit 99\n")
            ssh.chmod(0o700)
            env = dict(os.environ, PATH=tmp + os.pathsep + os.environ["PATH"])
            for script, names in commands.items():
                for flag in ("help", "-h", "--help"):
                    with self.subTest(script=script, flag=flag):
                        text = subprocess.check_output(
                            ["bash", f"scripts/{script}", flag], env=env, text=True)
                        for name in names:
                            self.assertIn("  " + name + " ", text)


class PhoneTest(unittest.TestCase):
    def setUp(self):
        # Recreate the relative release layout so settings() and validate()
        # use their real path logic. Patch both modules because manage imports
        # constants by name; changing runner alone leaves stale references.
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
        # Simulate the gap between downloading a backup and sending it back
        # for comparison. A stale backup must not authorize a partial reset.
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
        # 7 minutes deliberately differs from production. The second example
        # finishes after two scheduled slots, so the next start is slot three.
        self.assertEqual(runner.settings(), (420, 64, 2))
        self.assertEqual(runner.next_tick(100, 101, 420), 520)
        self.assertEqual(runner.next_tick(100, 945, 420), 1360)
        self.config.write_text(self.config.read_text().replace("=7", "=0"))
        with self.assertRaises(SystemExit):
            runner.settings()

    def test_fixture_with_real_binary(self):
        # Mock sv only during lifecycle operations; the poll below must spawn
        # the actual executable and leave both state and heartbeat untouched.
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
        # A failed target and a successful liveness ping can coexist. Preserve
        # both facts even after replacing the stdout marker with a Go result.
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
