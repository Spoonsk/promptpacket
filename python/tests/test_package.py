import ast
import sys
import tomllib
import unittest

from _support import PYTHON_DIR, REPO_ROOT  # noqa: F401  (sets sys.path)

from promptpacket.versioning import DEV_PACKAGE_VERSION, PACKAGE_NAME

STDLIB_MODULES = set(sys.stdlib_module_names)


class PackageMetadataTests(unittest.TestCase):
    def test_pyproject_is_the_canonical_promptpacket_pip_wrapper(self):
        with open(PYTHON_DIR / "pyproject.toml", "rb") as handle:
            manifest = tomllib.load(handle)
        project = manifest["project"]
        self.assertEqual(project["name"], PACKAGE_NAME)
        self.assertEqual(project["name"], "promptpacket")
        self.assertEqual(project["version"], DEV_PACKAGE_VERSION)
        self.assertEqual(project["version"], "0.0.0.dev0")
        self.assertEqual(project["license"], "MIT")
        self.assertIn("LICENSE", project["license-files"])
        self.assertEqual(project["readme"], "README.md")
        self.assertEqual(project["dependencies"], [])
        self.assertEqual(
            project["scripts"], {"promptpacket": "promptpacket.cli:main"}
        )
        requires = manifest["build-system"]["requires"]
        self.assertTrue(any(entry.startswith("setuptools") for entry in requires))
        self.assertEqual(
            manifest["build-system"]["build-backend"], "setuptools.build_meta"
        )
        self.assertEqual(manifest["tool"]["setuptools"]["packages"], ["promptpacket"])

    def test_license_matches_repository_and_readme_is_package_facing(self):
        root_license = (REPO_ROOT / "LICENSE").read_text(encoding="utf-8").replace("\r\n", "\n")
        package_license = (PYTHON_DIR / "LICENSE").read_text(encoding="utf-8").replace("\r\n", "\n")
        self.assertEqual(package_license, root_license)
        readme = (PYTHON_DIR / "README.md").read_text(encoding="utf-8")
        self.assertIn("PROMPTPACKET_BIN_CACHE_DIR", readme)
        self.assertIn("SHA256SUMS", readme)
        self.assertIn("pip install promptpacket==0.2.0", readme)
        self.assertIn("promptpacket --version", readme)
        self.assertIn("promptpacket==0.2.0rc1", readme)
        self.assertIn("no third-party", readme.lower())

    def test_console_entry_point_and_module_entry_exist(self):
        cli_source = (PYTHON_DIR / "promptpacket" / "cli.py").read_text(encoding="utf-8")
        self.assertIn("def main(", cli_source)
        self.assertTrue((PYTHON_DIR / "promptpacket" / "__main__.py").exists())
        version_source = (PYTHON_DIR / "promptpacket" / "_version.py").read_text(encoding="utf-8")
        self.assertIn(f'__version__ = "{DEV_PACKAGE_VERSION}"', version_source)

    def test_wrapper_never_reimplements_capture_or_redaction(self):
        package_dir = PYTHON_DIR / "promptpacket"
        for path in sorted(package_dir.glob("*.py")):
            source = path.read_text(encoding="utf-8")
            self.assertNotRegex(
                source,
                r"def\s+redact\b|function\s+redact|redactionRules|captureSession",
                f"{path.name} must stay thin (no capture/redaction logic)",
            )

    def test_runtime_package_imports_only_stdlib(self):
        package_dir = PYTHON_DIR / "promptpacket"
        for path in sorted(package_dir.glob("*.py")):
            tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
            for node in ast.walk(tree):
                if isinstance(node, ast.Import):
                    roots = [alias.name.split(".")[0] for alias in node.names]
                elif isinstance(node, ast.ImportFrom):
                    if node.level:
                        continue
                    roots = [(node.module or "").split(".")[0]]
                else:
                    continue
                for root in roots:
                    self.assertIn(
                        root,
                        STDLIB_MODULES,
                        f"{path.name} imports non-stdlib module {root!r}",
                    )


if __name__ == "__main__":
    unittest.main()
