import os
import tempfile
import unittest

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.cache import CACHE_DIR_ENV, cache_paths, resolve_cache_dir
from promptpacket.errors import WrapperError
from promptpacket.platform import Target


class CacheTests(unittest.TestCase):
    def setUp(self):
        self.home = tempfile.mkdtemp(prefix="promptpacket-home-")

    def test_override_must_be_absolute(self):
        override = os.path.join(self.home, "custom-cache")
        self.assertEqual(
            resolve_cache_dir(
                platform_name="linux", env={CACHE_DIR_ENV: override}, homedir=self.home
            ),
            os.path.abspath(override),
        )
        with self.assertRaisesRegex(WrapperError, "must be an absolute path"):
            resolve_cache_dir(
                platform_name="linux", env={CACHE_DIR_ENV: "relative/cache"}, homedir=self.home
            )

    def test_linux_cache_dir(self):
        expected_default = os.path.join(self.home, ".cache", "promptpacket", "bin-cache")
        self.assertEqual(
            resolve_cache_dir(platform_name="linux", env={}, homedir=self.home),
            expected_default,
        )
        xdg = os.path.join(self.home, "xdg")
        self.assertEqual(
            resolve_cache_dir(
                platform_name="linux", env={"XDG_CACHE_HOME": xdg}, homedir=self.home
            ),
            os.path.join(xdg, "promptpacket", "bin-cache"),
        )
        self.assertEqual(
            resolve_cache_dir(
                platform_name="linux",
                env={"XDG_CACHE_HOME": "relative/xdg"},
                homedir=self.home,
            ),
            expected_default,
        )

    def test_macos_cache_dir(self):
        self.assertEqual(
            resolve_cache_dir(platform_name="darwin", env={}, homedir=self.home),
            os.path.join(self.home, "Library", "Caches", "promptpacket", "bin-cache"),
        )

    def test_windows_cache_dir(self):
        local_app_data = os.path.join(self.home, "LocalAppData")
        self.assertEqual(
            resolve_cache_dir(
                platform_name="win32",
                env={"LOCALAPPDATA": local_app_data},
                homedir=self.home,
            ),
            os.path.join(local_app_data, "promptpacket", "bin-cache"),
        )
        self.assertEqual(
            resolve_cache_dir(
                platform_name="win32",
                env={"LOCALAPPDATA": "relative"},
                homedir=self.home,
            ),
            os.path.join(self.home, "AppData", "Local", "promptpacket", "bin-cache"),
        )

    def test_cache_paths_match_npm_layout(self):
        paths = cache_paths("/tmp/cache", "v0.2.0", Target("linux", "amd64"))
        self.assertEqual(paths["dir"], os.path.join("/tmp/cache", "v0.2.0", "linux_amd64"))
        self.assertEqual(
            paths["binary_path"],
            os.path.join("/tmp/cache", "v0.2.0", "linux_amd64", "promptpacket"),
        )
        self.assertEqual(
            paths["checksum_path"],
            os.path.join("/tmp/cache", "v0.2.0", "linux_amd64", "promptpacket.sha256"),
        )
        win_paths = cache_paths("/tmp/cache", "v0.2.0-rc.1", Target("windows", "arm64"))
        self.assertEqual(
            win_paths["binary_path"],
            os.path.join("/tmp/cache", "v0.2.0-rc.1", "windows_arm64", "promptpacket.exe"),
        )
        self.assertEqual(
            win_paths["checksum_path"],
            os.path.join(
                "/tmp/cache", "v0.2.0-rc.1", "windows_arm64", "promptpacket.exe.sha256"
            ),
        )


if __name__ == "__main__":
    unittest.main()
