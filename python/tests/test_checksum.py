import hashlib
import os
import tempfile
import unittest

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.checksum import (
    checksum_for_asset,
    checksums_equal,
    is_sha256_hex,
    is_safe_asset_name,
    parse_sha256_sums,
    sha256_file_hex,
    sha256_hex,
)
from promptpacket.errors import WrapperError


class ChecksumTests(unittest.TestCase):
    def test_parse_valid_sha256sums(self):
        a = sha256_hex(b"asset-a")
        b = sha256_hex(b"asset-b")
        text = f"{a.upper()}  promptpacket_v0.2.0_linux_amd64\n{b}  SHA256SUMS\n\n"
        entries = parse_sha256_sums(text)
        self.assertEqual(entries["promptpacket_v0.2.0_linux_amd64"], a)
        self.assertEqual(entries["SHA256SUMS"], b)
        self.assertEqual(
            checksum_for_asset(text, "promptpacket_v0.2.0_linux_amd64"), a
        )

    def test_malformed_lines_and_entries_fail_closed(self):
        good = sha256_hex(b"asset")
        cases = [
            "not-a-line",
            f"{good} promptpacket_missing_two_spaces",
            f"{good}\tpromptpacket_tabbed",
            "z" * 64 + "  promptpacket_bad_hex",
            f"{good}  ../escape",
            f"{good}  ./dot",
            f"{good}  promptpacket_dup\n{good}  promptpacket_dup",
            "",
            "\n\n",
            f"\0{good}  promptpacket_nul",
        ]
        for text in cases:
            with self.subTest(text=text):
                with self.assertRaises(WrapperError):
                    parse_sha256_sums(text)
        with self.assertRaises(WrapperError):
            parse_sha256_sums(None)

    def test_checksum_for_asset_missing_or_unsafe(self):
        good = sha256_hex(b"asset")
        text = f"{good}  promptpacket_v0.2.0_linux_amd64\n"
        with self.assertRaisesRegex(WrapperError, "no entry"):
            checksum_for_asset(text, "promptpacket_v0.2.0_darwin_amd64")
        with self.assertRaisesRegex(WrapperError, "invalid release asset name"):
            checksum_for_asset(text, "../promptpacket")
        with self.assertRaisesRegex(WrapperError, "invalid release asset name"):
            checksum_for_asset(text, ".")

    def test_checksums_equal_and_hex_validation(self):
        digest = hashlib.sha256(b"value").hexdigest()
        self.assertTrue(is_sha256_hex(digest))
        self.assertTrue(is_sha256_hex(digest.upper()))
        self.assertFalse(is_sha256_hex("short"))
        self.assertFalse(is_sha256_hex("z" * 64))
        self.assertTrue(checksums_equal(digest, digest.upper()))
        self.assertFalse(checksums_equal(digest, "0" * 64))
        self.assertFalse(checksums_equal(digest, "not-a-hash"))

    def test_sha256_file_hex(self):
        directory = tempfile.mkdtemp(prefix="promptpacket-checksum-")
        try:
            path = os.path.join(directory, "asset")
            with open(path, "wb") as handle:
                handle.write(b"release asset bytes")
            self.assertEqual(sha256_file_hex(path), sha256_hex(b"release asset bytes"))
        finally:
            import shutil

            shutil.rmtree(directory, ignore_errors=True)

    def test_safe_asset_names(self):
        self.assertTrue(is_safe_asset_name("promptpacket_v0.2.0_windows_amd64.exe"))
        self.assertFalse(is_safe_asset_name("../x"))
        self.assertFalse(is_safe_asset_name(".."))
        self.assertFalse(is_safe_asset_name("a/b"))


if __name__ == "__main__":
    unittest.main()
