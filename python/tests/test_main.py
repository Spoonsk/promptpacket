import hashlib
import io
import os
import shutil
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.cache import cache_paths
from promptpacket.cli import main as cli_main
from promptpacket.errors import WrapperError
from promptpacket.main import run
from promptpacket.platform import Target

VERSION = "9.8.7"
TAG = "v9.8.7"


class MainTests(unittest.TestCase):
    def setUp(self):
        self.temp_dir = tempfile.mkdtemp(prefix="promptpacket-main-test-")
        self.cache_dir = os.path.join(self.temp_dir, "cache")

    def tearDown(self):
        shutil.rmtree(self.temp_dir, ignore_errors=True)

    def populate_cache(self, target=Target("linux", "amd64"), payload=b"fake binary"):
        paths = cache_paths(self.cache_dir, TAG, target)
        os.makedirs(paths["dir"], exist_ok=True)
        with open(paths["binary_path"], "wb") as handle:
            handle.write(payload)
        with open(paths["checksum_path"], "w", encoding="utf-8") as handle:
            handle.write(hashlib.sha256(payload).hexdigest() + "\n")
        return paths

    def test_run_uses_verified_cache_and_forwards_exit_code(self):
        self.populate_cache()
        popen_calls = []

        class Child:
            def __init__(self):
                self.wait_called = False

            def send_signal(self, signum):
                pass

            def wait(self):
                self.wait_called = True
                return 42

        class Signals:
            SIGINT = 2
            SIGTERM = 15
            SIGHUP = 1
            SIGQUIT = 3

            def getsignal(self, signum):
                return None

            def signal(self, signum, handler):
                pass

        child = Child()

        def popen(args):
            popen_calls.append(args)
            return child

        verified = []

        code = run(
            ["args", "one", "--flag"],
            package_version=VERSION,
            platform_name="linux",
            machine="x86_64",
            cache_dir=self.cache_dir,
            verify_version=lambda path: verified.append(path) or True,
            popen_impl=popen,
            signal_module=Signals(),
        )
        self.assertEqual(code, 42)
        self.assertEqual(len(verified), 1)
        self.assertEqual(popen_calls[0][1:], ["args", "one", "--flag"])
        self.assertTrue(child.wait_called)

    def test_run_rejects_development_placeholder_before_any_io(self):
        popen_calls = []
        with self.assertRaisesRegex(WrapperError, "development placeholder"):
            run(
                ["--version"],
                package_version="0.0.0.dev0",
                platform_name="linux",
                machine="x86_64",
                cache_dir=self.cache_dir,
                popen_impl=lambda args: popen_calls.append(args),
            )
        self.assertEqual(popen_calls, [])

    def test_run_uses_cache_dir_env_override_for_download(self):
        override = os.path.join(self.temp_dir, "env-cache")
        payload = b"downloaded fake binary"
        digest = hashlib.sha256(payload).hexdigest()
        asset = f"promptpacket_{TAG}_linux_amd64"
        requested = []

        def fetch_text(url, max_bytes, timeout):
            requested.append(url)
            return f"{digest}  {asset}\n"

        def fetch_binary(url, dest_path, max_bytes, timeout):
            requested.append(url)
            with open(dest_path, "wb") as handle:
                handle.write(payload)
            return digest

        popen_calls = []

        class Child:
            def send_signal(self, signum):
                pass

            def wait(self):
                return 0

        class Signals:
            SIGINT = 2
            SIGTERM = 15
            SIGHUP = 1
            SIGQUIT = 3

            def getsignal(self, signum):
                return None

            def signal(self, signum, handler):
                pass

        code = run(
            ["--version"],
            package_version=VERSION,
            platform_name="linux",
            machine="x86_64",
            env={"PROMPTPACKET_BIN_CACHE_DIR": override},
            homedir=self.temp_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
            popen_impl=lambda args: popen_calls.append(args) or Child(),
            signal_module=Signals(),
        )
        self.assertEqual(code, 0)
        self.assertTrue(popen_calls[0][0].startswith(override))
        self.assertEqual(len(requested), 2)

    def test_run_rejects_unsupported_platform(self):
        with self.assertRaisesRegex(WrapperError, "unsupported platform"):
            run(
                [],
                package_version=VERSION,
                platform_name="plan9",
                machine="amd64",
                cache_dir=self.cache_dir,
            )


class CliTests(unittest.TestCase):
    def test_cli_returns_child_exit_code(self):
        with mock.patch("promptpacket.cli.run", return_value=7):
            self.assertEqual(cli_main(["anything"]), 7)

    def test_cli_reports_value_free_wrapper_errors(self):
        stderr = io.StringIO()
        with mock.patch("promptpacket.cli.run", side_effect=WrapperError("something failed")):
            with redirect_stderr(stderr):
                code = cli_main([])
        self.assertEqual(code, 1)
        self.assertIn("promptpacket python wrapper: something failed", stderr.getvalue())

    def test_cli_maps_keyboard_interrupt_and_unexpected_errors(self):
        stderr = io.StringIO()
        with mock.patch("promptpacket.cli.run", side_effect=KeyboardInterrupt()):
            with redirect_stderr(stderr):
                self.assertEqual(cli_main([]), 130)
        stderr = io.StringIO()
        with mock.patch("promptpacket.cli.run", side_effect=RuntimeError("boom")):
            with redirect_stderr(stderr):
                self.assertEqual(cli_main([]), 1)
        self.assertIn("unexpected wrapper error (fail closed)", stderr.getvalue())
        self.assertNotIn("boom", stderr.getvalue())


if __name__ == "__main__":
    unittest.main()
