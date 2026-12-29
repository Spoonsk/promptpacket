import unittest

from _support import PYTHON_DIR  # noqa: F401  (sets sys.path)

from promptpacket.errors import WrapperError
from promptpacket.versioning import (
    DEV_PACKAGE_VERSION,
    PACKAGE_NAME,
    canonical_pypi_version,
    distribution_version_from_tag,
    expected_version_line,
    parse_distribution_version,
    read_package_version,
    release_assets_base_url,
    resolve_release_version,
    tag_from_distribution_version,
)


class DistributionVersionTests(unittest.TestCase):
    def test_valid_distribution_versions(self):
        stable = parse_distribution_version("0.2.0")
        self.assertEqual(stable.version, "0.2.0")
        self.assertFalse(stable.is_prerelease)
        rc = parse_distribution_version("0.2.0-rc.1")
        self.assertEqual(rc.version, "0.2.0-rc.1")
        self.assertTrue(rc.is_prerelease)
        parse_distribution_version("1.2.3-alpha.0")

    def test_invalid_distribution_versions_fail_closed(self):
        invalid = [
            "",
            "0.2",
            "0.2.0.1",
            "v0.2.0",
            "0.2.0+build",
            "01.2.3",
            "0.02.3",
            "0.2.03",
            "0.2.0-",
            "0.2.0-rc..1",
            "0.2.0-rc.01",
            "0.2.0-01",
            "0.2.0_rc",
            " 0.2.0",
            None,
        ]
        for value in invalid:
            with self.subTest(value=value):
                with self.assertRaises(WrapperError):
                    parse_distribution_version(value)

    def test_resolve_release_version_rejects_placeholder(self):
        with self.assertRaisesRegex(WrapperError, "development placeholder"):
            resolve_release_version(DEV_PACKAGE_VERSION)
        self.assertEqual(resolve_release_version("0.2.0"), "0.2.0")
        with self.assertRaises(WrapperError):
            resolve_release_version("")
        with self.assertRaises(WrapperError):
            resolve_release_version(None)

    def test_tag_and_distribution_mapping(self):
        self.assertEqual(tag_from_distribution_version("0.2.0"), "v0.2.0")
        self.assertEqual(tag_from_distribution_version("0.2.0-rc.1"), "v0.2.0-rc.1")
        self.assertEqual(distribution_version_from_tag("v0.2.0"), "0.2.0")
        self.assertEqual(distribution_version_from_tag("v0.2.0-rc.1"), "0.2.0-rc.1")
        for tag in ["0.2.0", "v", "v01.2.3", "v0.2.0+build", "v0.2.0-rc..1", "main"]:
            with self.subTest(tag=tag):
                with self.assertRaises(WrapperError):
                    distribution_version_from_tag(tag)

    def test_expected_version_line_and_release_url(self):
        self.assertEqual(expected_version_line("0.2.0"), "promptpacket v0.2.0")
        self.assertEqual(
            expected_version_line("0.2.0-rc.1"), "promptpacket v0.2.0-rc.1"
        )
        self.assertEqual(
            release_assets_base_url("0.2.0-rc.1"),
            "https://github.com/Spoonsk/promptpacket/releases/download/v0.2.0-rc.1",
        )
        self.assertEqual(PACKAGE_NAME, "promptpacket")

    def test_canonical_pypi_version(self):
        self.assertEqual(canonical_pypi_version("0.2.0"), "0.2.0")
        self.assertEqual(canonical_pypi_version("0.2.0-rc.1"), "0.2.0rc1")
        self.assertEqual(canonical_pypi_version("0.2.0-rc-1"), "0.2.0rc1")
        self.assertEqual(canonical_pypi_version("0.2.0-rc1"), "0.2.0rc1")
        self.assertEqual(canonical_pypi_version("0.2.0-alpha.1"), "0.2.0a1")
        self.assertEqual(canonical_pypi_version("0.2.0-beta.2"), "0.2.0b2")
        self.assertEqual(canonical_pypi_version("0.2.0-preview.2"), "0.2.0rc2")
        self.assertEqual(canonical_pypi_version("0.2.0-rc"), "0.2.0rc0")
        self.assertEqual(canonical_pypi_version("0.2.0-rc-01"), "0.2.0rc1")
        for value in ["0.2.0-foo.1", "0.2.0--rc.1", "0.2.0-1", "0.2.0-rc.foo"]:
            with self.subTest(value=value):
                with self.assertRaisesRegex(WrapperError, "PEP 440"):
                    canonical_pypi_version(value)

    def test_checked_in_placeholder_and_read_package_version(self):
        self.assertEqual(DEV_PACKAGE_VERSION, "0.0.0.dev0")
        self.assertEqual(read_package_version(), DEV_PACKAGE_VERSION)
        with self.assertRaisesRegex(WrapperError, "development placeholder"):
            resolve_release_version(read_package_version())


if __name__ == "__main__":
    unittest.main()
