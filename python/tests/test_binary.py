import hashlib
import io
import os
import shutil
import subprocess
import tempfile
import unittest
from types import SimpleNamespace
from unittest import mock

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.binary import (
    DEFAULT_TIMEOUT_SECONDS,
    MAX_BINARY_BYTES,
    MAX_SHA256SUMS_BYTES,
    VERSION_CHECK_TIMEOUT_SECONDS,
    TransferError,
    default_fetch_binary,
    default_fetch_text,
    ensure_binary,
    verify_binary_version,
)
from promptpacket.cache import cache_paths
from promptpacket.checksum import sha256_hex
from promptpacket.errors import WrapperError
from promptpacket.platform import Target

VERSION = "9.8.7"
TAG = "v9.8.7"
TARGET = Target("linux", "amd64")
ASSET = f"promptpacket_{TAG}_linux_amd64"
BASE_URL = f"https://github.com/Spoonsk/promptpacket/releases/download/{TAG}"


def make_fetchers(binary_bytes=b"fake release binary", sums_override=None, text_error=None, binary_error=None):
    requests = []
    digest = sha256_hex(binary_bytes)
    sums_text = sums_override if sums_override is not None else f"{digest}  {ASSET}\n"

    def fetch_text(url, max_bytes, timeout):
        requests.append(("text", url, max_bytes, timeout))
        if text_error is not None:
            raise text_error
        return sums_text

    def fetch_binary(url, dest_path, max_bytes, timeout):
        requests.append(("binary", url, max_bytes, timeout))
        if binary_error is not None:
            raise binary_error
        with open(dest_path, "wb") as handle:
            handle.write(binary_bytes)
        return hashlib.sha256(binary_bytes).hexdigest()

    return fetch_text, fetch_binary, requests


class BinaryTests(unittest.TestCase):
    def setUp(self):
        self.temp_dir = tempfile.mkdtemp(prefix="promptpacket-binary-test-")
        self.cache_dir = os.path.join(self.temp_dir, "cache")

    def tearDown(self):
        shutil.rmtree(self.temp_dir, ignore_errors=True)

    def test_download_verifies_and_caches_then_reuses_cache(self):
        fetch_text, fetch_binary, requests = make_fetchers()
        verify_calls = []

        def verify(path):
            verify_calls.append(path)
            return True

        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=verify,
            timeout=12,
        )
        self.assertEqual(result["source"], "download")
        self.assertEqual(result["asset"], ASSET)
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        self.assertEqual(result["binary_path"], paths["binary_path"])
        self.assertEqual(
            requests,
            [
                ("text", f"{BASE_URL}/SHA256SUMS", MAX_SHA256SUMS_BYTES, 12),
                ("binary", f"{BASE_URL}/{ASSET}", MAX_BINARY_BYTES, 12),
            ],
        )
        self.assertTrue(os.path.isfile(paths["binary_path"]))
        with open(paths["checksum_path"], "r", encoding="utf-8") as handle:
            self.assertEqual(handle.read().strip(), sha256_hex(b"fake release binary"))
        self.assertEqual(len(verify_calls), 1)

        second = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=verify,
        )
        self.assertEqual(second["source"], "cache")
        self.assertEqual(len(requests), 2, "cache hit must not download")
        self.assertEqual(len(verify_calls), 2, "cache hit must re-verify version")

    def test_checksum_mismatch_fails_closed_and_cleans_temp(self):
        fetch_text, fetch_binary, _ = make_fetchers(
            sums_override=f"{'0' * 64}  {ASSET}\n"
        )
        verify_calls = []

        def verify(path):
            verify_calls.append(path)
            return True

        with self.assertRaisesRegex(WrapperError, "checksum verification failed"):
            ensure_binary(
                VERSION,
                TARGET,
                self.cache_dir,
                fetch_text=fetch_text,
                fetch_binary=fetch_binary,
                verify_version=verify,
            )
        self.assertEqual(verify_calls, [], "mismatched binary must never be executed")
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        self.assertFalse(os.path.exists(paths["binary_path"]))
        self.assertFalse(os.path.exists(paths["checksum_path"]))
        leftovers = os.listdir(paths["dir"])
        self.assertEqual(leftovers, [])

    def test_malformed_or_missing_sha256sums_fail_closed(self):
        cases = [
            ("not a sums file", "malformed SHA256SUMS"),
            (f"{'a' * 64}  other_asset\n", "no entry"),
        ]
        for sums_text, pattern in cases:
            with self.subTest(pattern=pattern):
                fetch_text, fetch_binary, requests = make_fetchers(sums_override=sums_text)
                calls = []

                def verify(path):
                    calls.append(path)
                    return True

                with self.assertRaisesRegex(WrapperError, pattern):
                    ensure_binary(
                        VERSION,
                        TARGET,
                        self.cache_dir,
                        fetch_text=fetch_text,
                        fetch_binary=fetch_binary,
                        verify_version=verify,
                    )
                self.assertEqual(len(requests), 1, "no binary download after bad checksums")
                self.assertEqual(calls, [])

    def test_download_transfer_errors_fail_closed(self):
        cases = [
            (TransferError("HTTP 404"), "failed to download SHA256SUMS: HTTP 404"),
            (TransferError("timed out"), "failed to download SHA256SUMS: timed out"),
            (TransferError("network error"), "failed to download SHA256SUMS: network error"),
            (TransferError("exceeds the allowed size"), "SHA256SUMS exceeds the allowed size"),
        ]
        for error, pattern in cases:
            with self.subTest(error=error.detail):
                fetch_text, fetch_binary, _ = make_fetchers(text_error=error)
                with self.assertRaisesRegex(WrapperError, pattern):
                    ensure_binary(
                        VERSION,
                        TARGET,
                        self.cache_dir,
                        fetch_text=fetch_text,
                        fetch_binary=fetch_binary,
                        verify_version=lambda path: True,
                    )
        cases = [
            (TransferError("HTTP 500"), f"failed to download {ASSET}: HTTP 500"),
            (TransferError("timed out"), f"failed to download {ASSET}: timed out"),
            (TransferError("empty download"), f"{ASSET} download was empty"),
            (TransferError("exceeds the allowed size"), f"{ASSET} exceeds the allowed size"),
        ]
        for error, pattern in cases:
            with self.subTest(error=error.detail):
                fetch_text, fetch_binary, _ = make_fetchers(binary_error=error)
                with self.assertRaisesRegex(WrapperError, pattern):
                    ensure_binary(
                        VERSION,
                        TARGET,
                        self.cache_dir,
                        fetch_text=fetch_text,
                        fetch_binary=fetch_binary,
                        verify_version=lambda path: True,
                    )
                paths = cache_paths(self.cache_dir, TAG, TARGET)
                self.assertFalse(os.path.exists(paths["binary_path"]))
                self.assertTrue(
                    all(name.endswith(".sha256") is False for name in os.listdir(paths["dir"]))
                )

    def test_version_mismatch_on_download_fails_closed_without_caching(self):
        fetch_text, fetch_binary, _ = make_fetchers()

        def verify(path):
            raise WrapperError("promptpacket release binary version mismatch: expected promptpacket v9.8.7")

        with self.assertRaisesRegex(WrapperError, "version mismatch"):
            ensure_binary(
                VERSION,
                TARGET,
                self.cache_dir,
                fetch_text=fetch_text,
                fetch_binary=fetch_binary,
                verify_version=verify,
            )
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        self.assertFalse(os.path.exists(paths["binary_path"]))
        self.assertFalse(os.path.exists(paths["checksum_path"]))
        self.assertEqual(os.listdir(paths["dir"]), [])

    def test_corrupt_cache_is_removed_and_redownloaded(self):
        fetch_text, fetch_binary, _ = make_fetchers()
        ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        with open(paths["binary_path"], "wb") as handle:
            handle.write(b"tampered")
        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        self.assertEqual(result["source"], "download")
        with open(paths["binary_path"], "rb") as handle:
            self.assertEqual(handle.read(), b"fake release binary")

    def test_corrupt_checksum_record_is_removed_and_redownloaded(self):
        fetch_text, fetch_binary, _ = make_fetchers()
        ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        with open(paths["checksum_path"], "w", encoding="utf-8") as handle:
            handle.write("not-a-hash\n")
        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        self.assertEqual(result["source"], "download")

    def test_checksum_valid_cache_version_mismatch_removes_entry_and_fails_closed(self):
        fetch_text, fetch_binary, requests = make_fetchers()
        ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        paths = cache_paths(self.cache_dir, TAG, TARGET)

        call_count = {"n": 0}

        def failing_then_ok(path):
            call_count["n"] += 1
            if call_count["n"] == 1:
                raise WrapperError(
                    "promptpacket release binary version mismatch: expected promptpacket v9.8.7"
                )
            return True

        with self.assertRaisesRegex(WrapperError, "version mismatch"):
            ensure_binary(
                VERSION,
                TARGET,
                self.cache_dir,
                fetch_text=fetch_text,
                fetch_binary=fetch_binary,
                verify_version=failing_then_ok,
            )
        self.assertFalse(os.path.exists(paths["binary_path"]))
        self.assertFalse(os.path.exists(paths["checksum_path"]))
        self.assertEqual(len(requests), 2, "failed cache entry must not download in same run")
        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=failing_then_ok,
        )
        self.assertEqual(result["source"], "download")

    def test_offline_without_cache_fails_closed_and_offline_with_cache_works(self):
        fetch_text, fetch_binary, _ = make_fetchers()
        ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )

        offline_text, offline_binary, offline_requests = make_fetchers(
            text_error=TransferError("network error")
        )
        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=offline_text,
            fetch_binary=offline_binary,
            verify_version=lambda path: True,
        )
        self.assertEqual(result["source"], "cache")
        self.assertEqual(offline_requests, [])

        empty_cache = os.path.join(self.temp_dir, "empty-cache")
        with self.assertRaisesRegex(WrapperError, "failed to download SHA256SUMS: network error"):
            ensure_binary(
                VERSION,
                TARGET,
                empty_cache,
                fetch_text=offline_text,
                fetch_binary=offline_binary,
                verify_version=lambda path: True,
            )

    def test_invalid_inputs_fail_closed(self):
        fetch_text, fetch_binary, _ = make_fetchers()
        with self.assertRaisesRegex(WrapperError, "cache directory must be an absolute path"):
            ensure_binary(
                VERSION,
                TARGET,
                "relative/cache",
                fetch_text=fetch_text,
                fetch_binary=fetch_binary,
                verify_version=lambda path: True,
            )
        with self.assertRaises(WrapperError):
            ensure_binary(
                "not-a-version",
                TARGET,
                self.cache_dir,
                fetch_text=fetch_text,
                fetch_binary=fetch_binary,
                verify_version=lambda path: True,
            )
        with self.assertRaisesRegex(WrapperError, "unsupported platform"):
            ensure_binary(
                VERSION,
                Target("solaris", "amd64"),
                self.cache_dir,
                fetch_text=fetch_text,
                fetch_binary=fetch_binary,
                verify_version=lambda path: True,
            )
        self.assertFalse(os.path.exists(self.cache_dir))

    def test_missing_checksum_record_is_treated_as_cache_miss(self):
        fetch_text, fetch_binary, _ = make_fetchers()
        ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        os.unlink(paths["checksum_path"])
        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        self.assertEqual(result["source"], "download")

    def test_existing_matching_binary_is_not_rewritten_on_redownload(self):
        fetch_text, fetch_binary, _ = make_fetchers()
        ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        paths = cache_paths(self.cache_dir, TAG, TARGET)
        os.unlink(paths["checksum_path"])
        result = ensure_binary(
            VERSION,
            TARGET,
            self.cache_dir,
            fetch_text=fetch_text,
            fetch_binary=fetch_binary,
            verify_version=lambda path: True,
        )
        self.assertEqual(result["source"], "download")
        self.assertTrue(os.path.isfile(paths["binary_path"]))


class VersionVerificationTests(unittest.TestCase):
    def test_verify_binary_version_success_and_mismatch(self):
        calls = []

        def runner(cmd, **kwargs):
            calls.append((cmd, kwargs))
            return SimpleNamespace(returncode=0, stdout=f"promptpacket v{VERSION}\n", stderr="")

        self.assertTrue(
            verify_binary_version("/cache/promptpacket", VERSION, run_impl=runner)
        )
        self.assertEqual(calls[0][0], ["/cache/promptpacket", "--version"])
        self.assertEqual(calls[0][1]["timeout"], VERSION_CHECK_TIMEOUT_SECONDS)
        self.assertTrue(calls[0][1]["capture_output"])

        def mismatch(cmd, **kwargs):
            return SimpleNamespace(returncode=0, stdout="promptpacket v1.0.0\n", stderr="")

        with self.assertRaisesRegex(WrapperError, "version mismatch"):
            verify_binary_version("/cache/promptpacket", VERSION, run_impl=mismatch)

        def nonzero(cmd, **kwargs):
            return SimpleNamespace(returncode=2, stdout="", stderr="")

        with self.assertRaisesRegex(WrapperError, "exited non-zero"):
            verify_binary_version("/cache/promptpacket", VERSION, run_impl=nonzero)

        def timeout(cmd, **kwargs):
            raise subprocess.TimeoutExpired(cmd, 15)

        with self.assertRaisesRegex(WrapperError, "timed out"):
            verify_binary_version("/cache/promptpacket", VERSION, run_impl=timeout)

        def missing(cmd, **kwargs):
            raise OSError("no such file")

        with self.assertRaisesRegex(WrapperError, "could not start binary"):
            verify_binary_version("/cache/promptpacket", VERSION, run_impl=missing)

        def none_result(cmd, **kwargs):
            return None

        with self.assertRaisesRegex(WrapperError, "no result"):
            verify_binary_version("/cache/promptpacket", VERSION, run_impl=none_result)

    def test_verify_binary_version_windows_hides_window(self):
        captured = {}

        def runner(cmd, **kwargs):
            captured.update(kwargs)
            return SimpleNamespace(returncode=0, stdout=f"promptpacket v{VERSION}\n", stderr="")

        verify_binary_version(
            "/cache/promptpacket.exe",
            VERSION,
            run_impl=runner,
            platform_name="win32",
        )
        if getattr(subprocess, "CREATE_NO_WINDOW", 0):
            self.assertEqual(captured.get("creationflags"), subprocess.CREATE_NO_WINDOW)


class DefaultFetchTests(unittest.TestCase):
    class FakeResponse:
        def __init__(self, payload, status=200):
            self.payload = payload
            self.status = status
            self.read_calls = 0

        def __enter__(self):
            return self

        def __exit__(self, exc_type, exc, tb):
            return False

        def read(self, amount=-1):
            self.read_calls += 1
            if amount is None or amount < 0:
                return self.payload
            if self.read_calls > 1:
                return b""
            return self.payload[:amount]

    def test_default_fetch_text_bounds_and_decodes(self):
        with mock.patch(
            "promptpacket.binary._open_url",
            return_value=self.FakeResponse(b"abc"),
        ):
            self.assertEqual(default_fetch_text("https://example.invalid/x", 10, 1), "abc")
        with mock.patch(
            "promptpacket.binary._open_url",
            return_value=self.FakeResponse(b"toolarge"),
        ):
            with self.assertRaisesRegex(TransferError, "exceeds the allowed size"):
                default_fetch_text("https://example.invalid/x", 3, 1)
        with mock.patch(
            "promptpacket.binary._open_url",
            return_value=self.FakeResponse(b"\xff\xfe"),
        ):
            with self.assertRaisesRegex(TransferError, "invalid response"):
                default_fetch_text("https://example.invalid/x", 10, 1)
        with mock.patch(
            "promptpacket.binary._open_url",
            return_value=self.FakeResponse(b"", status=500),
        ):
            with self.assertRaisesRegex(TransferError, "HTTP 500"):
                default_fetch_text("https://example.invalid/x", 10, 1)

    def test_default_fetch_text_maps_network_errors(self):
        import socket
        import urllib.error

        with mock.patch(
            "promptpacket.binary._open_url",
            side_effect=urllib.error.URLError("offline"),
        ):
            with self.assertRaisesRegex(TransferError, "network error"):
                default_fetch_text("https://example.invalid/x", 10, 1)
        with mock.patch(
            "promptpacket.binary._open_url",
            side_effect=socket.timeout("slow"),
        ):
            with self.assertRaisesRegex(TransferError, "timed out"):
                default_fetch_text("https://example.invalid/x", 10, 1)
        with mock.patch(
            "promptpacket.binary._open_url",
            side_effect=urllib.error.HTTPError(
                "https://example.invalid/x", 404, "nf", {}, io.BytesIO(b"")
            ),
        ):
            with self.assertRaisesRegex(TransferError, "HTTP 404"):
                default_fetch_text("https://example.invalid/x", 10, 1)

    def test_default_fetch_binary_streams_hashes_and_bounds(self):
        directory = tempfile.mkdtemp(prefix="promptpacket-fetch-")
        try:
            dest = os.path.join(directory, "asset")

            class StreamingResponse(self.FakeResponse):
                def read(self, amount=-1):
                    self.read_calls += 1
                    if self.read_calls > 1:
                        return b""
                    return self.payload

            with mock.patch(
                "promptpacket.binary._open_url",
                return_value=StreamingResponse(b"binary-data"),
            ):
                digest = default_fetch_binary("https://example.invalid/x", dest, 100, 1)
            self.assertEqual(digest, sha256_hex(b"binary-data"))
            with open(dest, "rb") as handle:
                self.assertEqual(handle.read(), b"binary-data")

            dest2 = os.path.join(directory, "asset2")
            with mock.patch(
                "promptpacket.binary._open_url",
                return_value=StreamingResponse(b"binary-data"),
            ):
                with self.assertRaisesRegex(TransferError, "exceeds the allowed size"):
                    default_fetch_binary("https://example.invalid/x", dest2, 3, 1)
            dest3 = os.path.join(directory, "asset3")
            with mock.patch(
                "promptpacket.binary._open_url",
                return_value=StreamingResponse(b""),
            ):
                with self.assertRaisesRegex(TransferError, "empty download"):
                    default_fetch_binary("https://example.invalid/x", dest3, 10, 1)
        finally:
            shutil.rmtree(directory, ignore_errors=True)


if __name__ == "__main__":
    unittest.main()
