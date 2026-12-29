import hashlib
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import unittest

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.cache import cache_paths
from promptpacket.platform import resolve_target

VERSION = "9.8.7"
TAG = "v9.8.7"
DEV_PACKAGE_VERSION = "0.0.0.dev0"

FAKE_MAIN_GO = r"""package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		version := os.Getenv("FAKE_PROMPTPACKET_VERSION")
		if version == "" {
			version = "9.8.7"
		}
		fmt.Printf("promptpacket v%s\n", version)
		return
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println("fake promptpacket help")
		return
	}
	if len(args) == 0 {
		fmt.Println("noargs")
		return
	}
	switch args[0] {
	case "args":
		fmt.Printf("args=%s\n", strings.Join(args[1:], "|"))
	case "echo-stdin":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, "copy failed")
			os.Exit(5)
		}
	case "stderr-exit":
		fmt.Fprintln(os.Stderr, "fake-stderr-line")
		code := 0
		if len(args) > 1 {
			fmt.Sscanf(args[1], "%d", &code)
		}
		os.Exit(code)
	case "wait-signal":
		// Give the wrapper time to install its signal handlers before READY.
		time.Sleep(150 * time.Millisecond)
		fmt.Println("READY")
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt)
		select {
		case sig := <-ch:
			fmt.Printf("signal=%v\n", sig)
			os.Exit(0)
		case <-time.After(20 * time.Second):
			fmt.Println("TIMEOUT")
			os.Exit(3)
		}
	default:
		fmt.Printf("args=%s\n", strings.Join(args, "|"))
	}
}
"""


def _hash_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(8192), b""):
            digest.update(chunk)
    return digest.hexdigest()


class WrapperE2ETests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        go = shutil.which("go")
        if go is None:
            raise unittest.SkipTest("go toolchain not found; forwarding e2e covered by unit tests")
        cls.temp_dirs = []
        cls.fake_binary = cls._build_fake_binary(go)

    @classmethod
    def tearDownClass(cls):
        for directory in getattr(cls, "temp_dirs", []):
            shutil.rmtree(directory, ignore_errors=True)

    @classmethod
    def _build_fake_binary(cls, go):
        fixture_dir = tempfile.mkdtemp(prefix="promptpacket-fakebin-")
        cls.temp_dirs.append(fixture_dir)
        with open(os.path.join(fixture_dir, "go.mod"), "w", encoding="utf-8") as handle:
            handle.write("module promptpacketfakenbin\n\ngo 1.22\n")
        with open(os.path.join(fixture_dir, "main.go"), "w", encoding="utf-8") as handle:
            handle.write(FAKE_MAIN_GO)
        out_name = "fake-promptpacket.exe" if sys.platform == "win32" else "fake-promptpacket"
        out_path = os.path.join(fixture_dir, out_name)
        result = subprocess.run(
            [go, "build", "-buildvcs=false", "-trimpath", "-o", out_path, "."],
            cwd=fixture_dir,
            capture_output=True,
            text=True,
            timeout=180,
            check=False,
        )
        if result.returncode != 0:
            raise AssertionError(
                f"failed to build synthetic fake binary: {result.stderr or result.stdout}"
            )
        return out_path

    def setUp(self):
        self.workspaces = []

    def tearDown(self):
        for directory in self.workspaces:
            shutil.rmtree(directory, ignore_errors=True)

    def create_workspace(
        self,
        *,
        version=VERSION,
        package_version=None,
        populate_cache=True,
        fake_env=None,
    ):
        if package_version is None:
            package_version = version
        root = tempfile.mkdtemp(prefix="promptpacket e2e ")
        self.workspaces.append(root)
        package_root = os.path.join(root, "package")
        shutil.copytree(
            PYTHON_DIR / "promptpacket",
            os.path.join(package_root, "promptpacket"),
            ignore=shutil.ignore_patterns("__pycache__", "*.pyc", "*.pyo"),
        )
        version_file = os.path.join(package_root, "promptpacket", "_version.py")
        with open(version_file, "r", encoding="utf-8") as handle:
            source = handle.read()
        with open(version_file, "w", encoding="utf-8") as handle:
            handle.write(source.replace(f'__version__ = "{DEV_PACKAGE_VERSION}"', f'__version__ = "{package_version}"'))

        cache_dir = os.path.join(root, "cache")
        if populate_cache and package_version != DEV_PACKAGE_VERSION:
            target = resolve_target()
            paths = cache_paths(cache_dir, f"v{version}", target)
            os.makedirs(paths["dir"], exist_ok=True)
            shutil.copyfile(self.fake_binary, paths["binary_path"])
            if sys.platform != "win32":
                os.chmod(paths["binary_path"], 0o755)
            with open(paths["checksum_path"], "w", encoding="utf-8") as handle:
                handle.write(_hash_file(paths["binary_path"]) + "\n")

        env = dict(os.environ)
        env["PYTHONPATH"] = package_root
        env["PROMPTPACKET_BIN_CACHE_DIR"] = cache_dir
        env["PYTHONDONTWRITEBYTECODE"] = "1"
        if fake_env:
            env.update(fake_env)
        return {"root": root, "cache_dir": cache_dir, "env": env}

    def run_wrapper(self, workspace, args, *, input_text=None):
        result = subprocess.run(
            [sys.executable, "-m", "promptpacket", *args],
            cwd=workspace["root"],
            env=workspace["env"],
            input=input_text,
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        return result.returncode, result.stdout, result.stderr

    def test_wrapper_version_reports_matching_binary_version(self):
        workspace = self.create_workspace()
        code, stdout, stderr = self.run_wrapper(workspace, ["--version"])
        self.assertEqual(code, 0, stderr)
        self.assertEqual(stdout, f"promptpacket v{VERSION}\n")
        self.assertEqual(stderr, "")

    def test_wrapper_forwards_argv_unchanged(self):
        workspace = self.create_workspace()
        code, stdout, stderr = self.run_wrapper(
            workspace, ["args", "one", "--flag", "two words", ""]
        )
        self.assertEqual(code, 0, stderr)
        self.assertEqual(stdout, "args=one|--flag|two words|\n")
        self.assertEqual(stderr, "")

    def test_wrapper_forwards_stdin_and_stdout_byte_for_byte(self):
        workspace = self.create_workspace()
        payload = "line1\nline2 with spaces & symbols\n"
        code, stdout, stderr = self.run_wrapper(
            workspace, ["echo-stdin"], input_text=payload
        )
        self.assertEqual(code, 0, stderr)
        self.assertEqual(stdout, payload)
        self.assertEqual(stderr, "")

    def test_wrapper_forwards_stderr_and_child_exit_code(self):
        workspace = self.create_workspace()
        code, stdout, stderr = self.run_wrapper(workspace, ["stderr-exit", "42"])
        self.assertEqual(code, 42)
        self.assertEqual(stdout, "")
        self.assertEqual(stderr, "fake-stderr-line\n")

    def test_wrapper_fails_closed_and_removes_cache_on_version_mismatch(self):
        workspace = self.create_workspace(
            fake_env={"FAKE_PROMPTPACKET_VERSION": "1.0.0"}
        )
        code, stdout, stderr = self.run_wrapper(workspace, ["args", "must-not-run"])
        self.assertEqual(code, 1)
        self.assertEqual(stdout, "")
        self.assertIn("version mismatch", stderr)
        self.assertIn(f"expected promptpacket v{VERSION}", stderr)
        self.assertNotIn("must-not-run", stderr)
        target = resolve_target()
        paths = cache_paths(workspace["cache_dir"], f"v{VERSION}", target)
        self.assertFalse(os.path.exists(paths["binary_path"]))
        self.assertFalse(os.path.exists(paths["checksum_path"]))

    def test_wrapper_rejects_unpublished_placeholder_version(self):
        workspace = self.create_workspace(
            package_version=DEV_PACKAGE_VERSION, populate_cache=False
        )
        code, stdout, stderr = self.run_wrapper(workspace, ["--version"])
        self.assertEqual(code, 1)
        self.assertEqual(stdout, "")
        self.assertIn("development placeholder", stderr)
        self.assertFalse(os.path.exists(workspace["cache_dir"]))

    @unittest.skipIf(
        sys.platform == "win32",
        "POSIX signal semantics; unit tests cover Windows signal listeners",
    )
    def test_wrapper_forwards_sigint_to_child_and_returns_exit_code(self):
        workspace = self.create_workspace()
        child = subprocess.Popen(
            [sys.executable, "-m", "promptpacket", "wait-signal"],
            cwd=workspace["root"],
            env=workspace["env"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        try:
            ready = child.stdout.readline()
            self.assertIn("READY", ready)
            child.send_signal(signal.SIGINT)
            rest, stderr = child.communicate(timeout=20)
            output = ready + rest
        finally:
            if child.poll() is None:
                child.kill()
                child.communicate()
        self.assertEqual(child.returncode, 0, stderr)
        self.assertIn("signal=interrupt", output)


if __name__ == "__main__":
    unittest.main()
