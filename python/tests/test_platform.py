import unittest

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.errors import WrapperError
from promptpacket.platform import (
    Target,
    asset_name,
    binary_file_name,
    resolve_target,
    validate_target,
)


class PlatformTests(unittest.TestCase):
    def test_target_mapping(self):
        self.assertEqual(resolve_target("linux", "x86_64"), Target("linux", "amd64"))
        self.assertEqual(resolve_target("linux", "aarch64"), Target("linux", "arm64"))
        self.assertEqual(resolve_target("darwin", "arm64"), Target("darwin", "arm64"))
        self.assertEqual(resolve_target("darwin", "x86_64"), Target("darwin", "amd64"))
        self.assertEqual(resolve_target("win32", "AMD64"), Target("windows", "amd64"))
        self.assertEqual(resolve_target("win32", "ARM64"), Target("windows", "arm64"))

    def test_unsupported_platform_or_architecture_fail_closed(self):
        with self.assertRaisesRegex(WrapperError, "unsupported platform"):
            resolve_target("freebsd", "x86_64")
        with self.assertRaisesRegex(WrapperError, "unsupported architecture"):
            resolve_target("linux", "")
        with self.assertRaisesRegex(WrapperError, "unsupported architecture"):
            resolve_target("linux", "riscv64")

    def test_unsupported_values_are_value_free_in_errors(self):
        with self.assertRaises(WrapperError) as ctx:
            resolve_target("weird platform token", "x86_64")
        self.assertIn("unknown", str(ctx.exception))
        self.assertNotIn("weird platform token", str(ctx.exception))

    def test_asset_and_binary_names(self):
        self.assertEqual(
            asset_name("v0.2.0", Target("linux", "amd64")),
            "promptpacket_v0.2.0_linux_amd64",
        )
        self.assertEqual(
            asset_name("v0.2.0-rc.1", Target("darwin", "arm64")),
            "promptpacket_v0.2.0-rc.1_darwin_arm64",
        )
        self.assertEqual(
            asset_name("v0.2.0", Target("windows", "amd64")),
            "promptpacket_v0.2.0_windows_amd64.exe",
        )
        self.assertEqual(binary_file_name(Target("windows", "amd64")), "promptpacket.exe")
        self.assertEqual(binary_file_name(Target("linux", "amd64")), "promptpacket")

    def test_validate_target_rejects_unsafe_targets(self):
        self.assertEqual(validate_target(Target("linux", "amd64")), Target("linux", "amd64"))
        with self.assertRaises(WrapperError):
            validate_target(Target("../linux", "amd64"))
        with self.assertRaises(WrapperError):
            validate_target(Target("linux", "sparc"))
        with self.assertRaises(WrapperError):
            validate_target(object())


if __name__ == "__main__":
    unittest.main()
