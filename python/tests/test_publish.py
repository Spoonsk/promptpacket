import importlib.util
import io
import json
import os
import re
import shutil
import tarfile
import tempfile
import tomllib
import unittest
import zipfile
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

from _support import PYTHON_DIR, REPO_ROOT  # noqa: F401  (sets sys.path)

from scripts import publish
from promptpacket.errors import WrapperError
from promptpacket.versioning import DEV_PACKAGE_VERSION, canonical_pypi_version

SYNTHETIC_TOKEN = "synthetic-pypi-publish-token-not-a-real-secret"
SYNTHETIC_OIDC_TOKEN = "synthetic-oidc-token-not-a-real-secret"
SYNTHETIC_REQUEST_TOKEN = "synthetic-actions-request-token-not-a-real-secret"
SYNTHETIC_MINTED_TOKEN = "synthetic-minted-pypi-token-not-a-real-secret"
VERSION = "9.8.7"
TAG = "v9.8.7"
OIDC_REQUEST_URL = "https://token.actions.githubusercontent.com/oidc?api-version=2.0"


def ok_result(stdout="", stderr=""):
    return {"status": 0, "stdout": stdout, "stderr": stderr, "error": None}


def error_result(status=1, stdout="", stderr=""):
    return {"status": status, "stdout": stdout, "stderr": stderr, "error": None}


def write_text(path, text):
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(text)


def make_source_fixture(base_dir, mutate=None):
    package_dir = os.path.join(base_dir, "python")
    os.makedirs(package_dir)
    shutil.copyfile(PYTHON_DIR / "pyproject.toml", os.path.join(package_dir, "pyproject.toml"))
    shutil.copyfile(PYTHON_DIR / "README.md", os.path.join(package_dir, "README.md"))
    shutil.copyfile(PYTHON_DIR / "LICENSE", os.path.join(package_dir, "LICENSE"))
    shutil.copytree(
        PYTHON_DIR / "promptpacket",
        os.path.join(package_dir, "promptpacket"),
        ignore=shutil.ignore_patterns("__pycache__", "*.pyc", "*.pyo"),
    )
    shutil.copyfile(REPO_ROOT / "LICENSE", os.path.join(base_dir, "LICENSE"))
    if mutate is not None:
        mutate(package_dir, base_dir)
    return package_dir


def replace_in_file(path, old, new, count=1):
    with open(path, "r", encoding="utf-8") as handle:
        text = handle.read()
    if old not in text:
        raise AssertionError(f"fixture mutation failed: {old!r} not in {path}")
    text = text.replace(old, new, count)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(text)


def _staged_version(stage_dir):
    with open(os.path.join(stage_dir, "promptpacket", "_version.py"), "r", encoding="utf-8") as handle:
        match = re.search(r'(?m)^__version__\s*=\s*["\']([^"\']*)["\']\s*$', handle.read())
    if match is None:
        raise AssertionError("staged _version.py has no version")
    return match.group(1)


def write_fake_distributions(stage_dir, out_dir, version=None):
    if version is None:
        version = _staged_version(stage_dir)
    canonical = canonical_pypi_version(version)
    staged_files = []
    for dirpath, dirnames, filenames in os.walk(stage_dir):
        dirnames[:] = [name for name in dirnames if name not in ("dist", "__pycache__")]
        for name in filenames:
            path = os.path.join(dirpath, name)
            rel = os.path.relpath(path, stage_dir).replace(os.sep, "/")
            staged_files.append((rel, path))
    staged_files.sort()
    with open(os.path.join(stage_dir, "README.md"), "r", encoding="utf-8") as handle:
        readme = handle.read()

    dist_info = f"promptpacket-{canonical}.dist-info"
    wheel_path = os.path.join(out_dir, f"promptpacket-{canonical}-py3-none-any.whl")
    with zipfile.ZipFile(wheel_path, "w", zipfile.ZIP_DEFLATED) as archive:
        for rel, path in staged_files:
            if rel.startswith("promptpacket/"):
                with open(path, "rb") as handle:
                    archive.writestr(rel, handle.read())
        metadata = (
            "Metadata-Version: 2.4\n"
            "Name: promptpacket\n"
            f"Version: {canonical}\n"
            "License-Expression: MIT\n"
            "Summary: Thin pip wrapper\n"
            "\n"
            f"{readme}\n"
        )
        archive.writestr(f"{dist_info}/METADATA", metadata)
        with open(os.path.join(stage_dir, "LICENSE"), "rb") as handle:
            archive.writestr(f"{dist_info}/licenses/LICENSE", handle.read())
        archive.writestr(
            f"{dist_info}/entry_points.txt",
            "[console_scripts]\npromptpacket = promptpacket.cli:main\n",
        )

    sdist_path = os.path.join(out_dir, f"promptpacket-{canonical}.tar.gz")
    root = f"promptpacket-{canonical}"
    with tarfile.open(sdist_path, "w:gz") as archive:
        for rel, path in staged_files:
            with open(path, "rb") as handle:
                data = handle.read()
            info = tarfile.TarInfo(f"{root}/{rel}")
            info.size = len(data)
            info.mode = 0o644
            archive.addfile(info, io.BytesIO(data))
        pkg_info = (
            "Metadata-Version: 2.4\n"
            "Name: promptpacket\n"
            f"Version: {canonical}\n"
            "License-Expression: MIT\n"
            "Summary: Thin pip wrapper\n"
            "\n"
            f"{readme}\n"
        ).encode("utf-8")
        info = tarfile.TarInfo(f"{root}/PKG-INFO")
        info.size = len(pkg_info)
        info.mode = 0o644
        archive.addfile(info, io.BytesIO(pkg_info))
    return sdist_path, wheel_path


class FakeRunner:
    def __init__(
        self,
        *,
        build_error=None,
        check_error=None,
        upload_error=None,
        build_mutator=None,
        check_mutator=None,
        upload_mutator=None,
    ):
        self.calls = []
        self.build_error = build_error
        self.check_error = check_error
        self.upload_error = upload_error
        self.build_mutator = build_mutator
        self.check_mutator = check_mutator
        self.upload_mutator = upload_mutator

    def __call__(self, args, *, cwd, env):
        args = list(args)
        call = {"args": args, "cwd": cwd, "env": dict(env)}
        self.calls.append(call)
        if args[:2] == ["-m", "build"]:
            if self.build_error is not None:
                return self.build_error
            out_dir = args[args.index("--outdir") + 1]
            sdist, wheel = write_fake_distributions(cwd, out_dir)
            call["sdist"] = sdist
            call["wheel"] = wheel
            with open(os.path.join(cwd, "pyproject.toml"), "rb") as handle:
                call["staged_pyproject_version"] = tomllib.load(handle)["project"]["version"]
            call["staged_version"] = _staged_version(cwd)
            if self.build_mutator is not None:
                self.build_mutator(cwd, out_dir, call)
            return ok_result("built")
        if args[:3] == ["-m", "twine", "check"]:
            if self.check_error is not None:
                return self.check_error
            if self.check_mutator is not None:
                self.check_mutator(cwd, args, call)
            return ok_result("checking")
        if args[:3] == ["-m", "twine", "upload"]:
            if self.upload_mutator is not None:
                self.upload_mutator(cwd, args, call)
            if self.upload_error is not None:
                return self.upload_error
            return ok_result("uploaded")
        return error_result(stderr="unexpected command")


class FakeHttp:
    def __init__(
        self,
        *,
        existing_version=None,
        existing_status=None,
        existing_body=None,
        existing_network_error=None,
        oidc_status=200,
        oidc_body=None,
        oidc_network_error=None,
        mint_status=200,
        mint_body=None,
        mint_network_error=None,
    ):
        self.calls = []
        self.existing_version = existing_version
        self.existing_status = existing_status
        self.existing_body = existing_body
        self.existing_network_error = existing_network_error
        self.oidc_status = oidc_status
        self.oidc_body = oidc_body
        self.oidc_network_error = oidc_network_error
        self.mint_status = mint_status
        self.mint_body = mint_body
        self.mint_network_error = mint_network_error

    def __call__(self, method, url, headers=None, body=None, timeout=30):
        call = {
            "method": method,
            "url": url,
            "headers": dict(headers or {}),
            "body": body,
            "timeout": timeout,
        }
        self.calls.append(call)
        if publish.DEFAULT_INDEX_JSON_URL in url:
            if self.existing_network_error is not None:
                raise self.existing_network_error
            if self.existing_status is not None:
                return self.existing_status, self.existing_body or b"{}"
            if self.existing_version is not None:
                payload = {"info": {"name": "promptpacket", "version": self.existing_version}}
                return 200, json.dumps(payload).encode("utf-8")
            return 404, b"{}"
        if url == publish.DEFAULT_MINT_TOKEN_URL:
            if self.mint_network_error is not None:
                raise self.mint_network_error
            if self.mint_body is not None:
                return self.mint_status, self.mint_body
            payload = {"token": SYNTHETIC_MINTED_TOKEN}
            return self.mint_status, json.dumps(payload).encode("utf-8")
        if url.startswith("https://token.actions.githubusercontent.com/"):
            if self.oidc_network_error is not None:
                raise self.oidc_network_error
            if self.oidc_body is not None:
                return self.oidc_status, self.oidc_body
            payload = {"value": SYNTHETIC_OIDC_TOKEN}
            return self.oidc_status, json.dumps(payload).encode("utf-8")
        return 500, b"unexpected url"


class PublishTests(unittest.TestCase):
    def setUp(self):
        self.base_dir = tempfile.mkdtemp(prefix="promptpacket-publish-test-")
        self.package_dir = make_source_fixture(self.base_dir)

    def tearDown(self):
        shutil.rmtree(self.base_dir, ignore_errors=True)

    def run_publish(self, **kwargs):
        defaults = {
            "tag": TAG,
            "package_dir": self.package_dir,
            "temp_root": self.base_dir,
            "env": {},
            "run_python": FakeRunner(),
            "http_request": FakeHttp(),
            "log": lambda message: None,
        }
        defaults.update(kwargs)
        return publish.run(**defaults)

    def test_parse_args(self):
        self.assertEqual(
            publish.parse_args(["--tag", "v0.2.0"], env={}),
            {"tag": "v0.2.0", "check_only": False, "help": False},
        )
        self.assertEqual(
            publish.parse_args(["--tag=v0.2.0", "--check-only"], env={}),
            {"tag": "v0.2.0", "check_only": True, "help": False},
        )
        self.assertEqual(publish.parse_args(["--help"], env={}), {"help": True})
        self.assertEqual(
            publish.parse_args([], env={"TAG": "v0.2.0"}),
            {"tag": "v0.2.0", "check_only": False, "help": False},
        )
        with self.assertRaisesRegex(WrapperError, "missing value"):
            publish.parse_args(["--tag"], env={})
        with self.assertRaisesRegex(WrapperError, "unknown argument"):
            publish.parse_args(["--secret", SYNTHETIC_TOKEN], env={})
        with self.assertRaisesRegex(WrapperError, "missing release tag"):
            publish.parse_args([], env={"TAG": ""})

    def test_sanitize_output_and_child_env(self):
        self.assertEqual(
            publish.sanitize_output(
                f"token {SYNTHETIC_TOKEN} and {SYNTHETIC_MINTED_TOKEN}",
                [SYNTHETIC_TOKEN, SYNTHETIC_MINTED_TOKEN],
            ),
            "token [REDACTED:token] and [REDACTED:token]",
        )
        env = publish.child_env(
            {
                "PATH": "x",
                "PYPI_API_TOKEN": SYNTHETIC_TOKEN,
                "twine_password": SYNTHETIC_TOKEN,
                "ACTIONS_ID_TOKEN_REQUEST_TOKEN": SYNTHETIC_REQUEST_TOKEN,
                "PYPI_TRUSTED_PUBLISHING": "false",
            },
            {"TWINE_PASSWORD": SYNTHETIC_MINTED_TOKEN},
        )
        self.assertEqual(env["PATH"], "x")
        self.assertEqual(env["PYPI_TRUSTED_PUBLISHING"], "false")
        self.assertEqual(env["TWINE_PASSWORD"], SYNTHETIC_MINTED_TOKEN)
        self.assertNotIn("PYPI_API_TOKEN", env)
        self.assertNotIn("twine_password", env)
        self.assertNotIn("ACTIONS_ID_TOKEN_REQUEST_TOKEN", env)

    def test_skip_cleanly_and_loudly_without_credentials(self):
        logs = []
        runner = FakeRunner()
        http = FakeHttp()
        code = self.run_publish(env={}, run_python=runner, http_request=http, log=logs.append)
        self.assertEqual(code, 0)
        self.assertEqual(runner.calls, [])
        self.assertEqual(http.calls, [])
        output = "\n".join(logs)
        self.assertIn("PYPI PUBLISH SKIPPED", output)
        self.assertIn("PYPI_API_TOKEN", output)
        self.assertIn("PYPI_TRUSTED_PUBLISHING", output)
        self.assertIn(f"promptpacket=={VERSION}", output)

    def test_malformed_tags_rejected_before_any_command_or_network(self):
        runner = FakeRunner()
        http = FakeHttp()
        for tag in [
            "0.2.0",
            "v0.2.0+build",
            "v01.2.3",
            "main",
            "",
            "v0.2.0-foo.1",
            "v0.2.0--rc.1",
            "v0.2.0-1",
        ]:
            with self.subTest(tag=tag):
                with self.assertRaises(WrapperError):
                    self.run_publish(
                        tag=tag,
                        env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                        run_python=runner,
                        http_request=http,
                    )
        self.assertEqual(runner.calls, [])
        self.assertEqual(http.calls, [])

    def test_token_mode_stages_builds_checks_and_publishes_without_exposing_token(self):
        logs = []
        runner = FakeRunner()
        http = FakeHttp()
        code = self.run_publish(
            env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
            run_python=runner,
            http_request=http,
            log=logs.append,
        )
        self.assertEqual(code, 0)
        self.assertEqual(
            [call["args"][:3] for call in runner.calls],
            [
                ["-m", "build", "--sdist"],
                ["-m", "twine", "check"],
                ["-m", "twine", "upload"],
            ],
        )
        http_calls = http.calls
        self.assertEqual(len(http_calls), 1)
        self.assertEqual(http_calls[0]["method"], "GET")
        self.assertIn(f"/promptpacket/{VERSION}/json", http_calls[0]["url"])

        build_call = runner.calls[0]
        self.assertIn("--wheel", build_call["args"])
        self.assertNotIn("PYPI_API_TOKEN", build_call["env"])
        self.assertNotIn("TWINE_PASSWORD", build_call["env"])
        stage_dir = build_call["cwd"]
        self.assertFalse(os.path.exists(stage_dir), "staging dir must be cleaned up")
        # The checked-in manifest keeps the development placeholder.
        with open(os.path.join(self.package_dir, "pyproject.toml"), "rb") as handle:
            self.assertEqual(
                tomllib.load(handle)["project"]["version"], DEV_PACKAGE_VERSION
            )

        check_call = runner.calls[1]
        self.assertEqual(len(check_call["args"]), 5)
        self.assertNotIn("PYPI_API_TOKEN", check_call["env"])
        self.assertNotIn("TWINE_PASSWORD", check_call["env"])

        upload_call = runner.calls[2]
        self.assertIn("--non-interactive", upload_call["args"])
        self.assertIn("--repository-url", upload_call["args"])
        self.assertEqual(
            upload_call["args"][upload_call["args"].index("--repository-url") + 1],
            publish.DEFAULT_UPLOAD_URL,
        )
        self.assertEqual(upload_call["env"]["TWINE_USERNAME"], "__token__")
        self.assertEqual(upload_call["env"]["TWINE_PASSWORD"], SYNTHETIC_TOKEN)
        self.assertNotIn("PYPI_API_TOKEN", upload_call["env"])
        self.assertNotIn(SYNTHETIC_TOKEN, " ".join(upload_call["args"]))
        dist_args = upload_call["args"][-2:]
        self.assertTrue(dist_args[0].endswith("promptpacket-9.8.7.tar.gz"))
        self.assertTrue(dist_args[1].endswith("promptpacket-9.8.7-py3-none-any.whl"))
        output = "\n".join(logs)
        self.assertIn(f"Published promptpacket=={VERSION} (auth PYPI_API_TOKEN).", output)
        self.assertNotIn(SYNTHETIC_TOKEN, output)

    def test_prerelease_tag_stamps_exact_version_and_uses_pep440_artifacts(self):
        runner = FakeRunner()
        http = FakeHttp()
        logs = []
        code = self.run_publish(
            tag="v0.2.0-rc.1",
            env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
            run_python=runner,
            http_request=http,
            log=logs.append,
        )
        self.assertEqual(code, 0)
        self.assertIn("/promptpacket/0.2.0rc1/json", http.calls[0]["url"])
        build_call = runner.calls[0]
        self.assertEqual(build_call["staged_pyproject_version"], "0.2.0-rc.1")
        self.assertEqual(build_call["staged_version"], "0.2.0-rc.1")
        upload_call = runner.calls[2]
        self.assertTrue(upload_call["args"][-2].endswith("promptpacket-0.2.0rc1.tar.gz"))
        self.assertTrue(
            upload_call["args"][-1].endswith("promptpacket-0.2.0rc1-py3-none-any.whl")
        )
        self.assertIn(
            "Published promptpacket==0.2.0-rc.1 (auth PYPI_API_TOKEN).", "\n".join(logs)
        )

    def test_publish_failures_sanitize_the_token_from_output_and_errors(self):
        runner = FakeRunner(
            upload_error=error_result(
                stderr=f"twine error 401 with {SYNTHETIC_TOKEN}\n", stdout=f"debug {SYNTHETIC_TOKEN}\n"
            )
        )
        with self.assertRaises(WrapperError) as ctx:
            self.run_publish(
                env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                run_python=runner,
                http_request=FakeHttp(),
            )
        message = str(ctx.exception)
        self.assertIn(f"twine upload for promptpacket=={VERSION} failed", message)
        self.assertNotIn(SYNTHETIC_TOKEN, message)
        self.assertIn("[REDACTED:token]", message)
        self.assertEqual(runner.calls[-1]["args"][:3], ["-m", "twine", "upload"])

    def test_existing_version_is_parity_verified_and_never_overwritten(self):
        logs = []
        runner = FakeRunner()
        code = self.run_publish(
            tag="v0.2.0-rc.1",
            env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
            run_python=runner,
            http_request=FakeHttp(existing_version="0.2.0rc1"),
            log=logs.append,
        )
        self.assertEqual(code, 0)
        self.assertEqual(runner.calls, [])
        output = "\n".join(logs)
        self.assertIn("already published", output)
        self.assertIn("parity verified", output)
        self.assertNotIn(SYNTHETIC_TOKEN, output)

    def test_existing_version_mismatch_or_network_failure_fails_closed(self):
        runner = FakeRunner()
        with self.assertRaisesRegex(WrapperError, "parity check failed"):
            self.run_publish(
                env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                run_python=runner,
                http_request=FakeHttp(existing_version="1.2.3"),
            )
        self.assertEqual(runner.calls, [])
        with self.assertRaisesRegex(
            WrapperError, "could not determine whether promptpacket==9.8.7 already exists"
        ):
            self.run_publish(
                env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                run_python=runner,
                http_request=FakeHttp(existing_status=500, existing_body=b"server error"),
            )
        with self.assertRaisesRegex(
            WrapperError, "could not determine whether promptpacket==9.8.7 already exists"
        ):
            self.run_publish(
                env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                run_python=runner,
                http_request=FakeHttp(
                    existing_network_error=WrapperError("network request failed")
                ),
            )
        with self.assertRaisesRegex(WrapperError, "unparseable version"):
            self.run_publish(
                env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                run_python=runner,
                http_request=FakeHttp(existing_status=200, existing_body=b"not-json"),
            )
        with self.assertRaisesRegex(WrapperError, "unparseable version"):
            self.run_publish(
                env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                run_python=runner,
                http_request=FakeHttp(
                    existing_status=200, existing_body=b'{"info": {"version": 123}}'
                ),
            )
        self.assertEqual(runner.calls, [])

    def test_trusted_publishing_oidc_mints_token_and_publishes_without_long_lived_token(self):
        logs = []
        runner = FakeRunner()
        http = FakeHttp()
        env = {
            "PYPI_TRUSTED_PUBLISHING": "true",
            "PYPI_API_TOKEN": SYNTHETIC_TOKEN,
            publish.OIDC_REQUEST_URL_ENV: OIDC_REQUEST_URL,
            publish.OIDC_REQUEST_TOKEN_ENV: SYNTHETIC_REQUEST_TOKEN,
        }
        code = self.run_publish(
            env=env, run_python=runner, http_request=http, log=logs.append
        )
        self.assertEqual(code, 0)
        self.assertEqual(len(http.calls), 3)
        guard_call, oidc_call, mint_call = http.calls
        self.assertIn("/promptpacket/9.8.7/json", guard_call["url"])
        self.assertEqual(oidc_call["method"], "GET")
        self.assertEqual(
            oidc_call["url"], f"{OIDC_REQUEST_URL}&audience=pypi"
        )
        self.assertEqual(
            oidc_call["headers"]["Authorization"],
            f"bearer {SYNTHETIC_REQUEST_TOKEN}",
        )
        self.assertEqual(mint_call["method"], "POST")
        self.assertEqual(mint_call["url"], publish.DEFAULT_MINT_TOKEN_URL)
        self.assertEqual(json.loads(mint_call["body"].decode("utf-8")), {"token": SYNTHETIC_OIDC_TOKEN})

        upload_call = runner.calls[-1]
        self.assertEqual(upload_call["args"][:3], ["-m", "twine", "upload"])
        self.assertEqual(upload_call["env"]["TWINE_USERNAME"], "__token__")
        self.assertEqual(upload_call["env"]["TWINE_PASSWORD"], SYNTHETIC_MINTED_TOKEN)
        self.assertNotIn(SYNTHETIC_MINTED_TOKEN, " ".join(upload_call["args"]))
        self.assertNotIn("PYPI_API_TOKEN", upload_call["env"])
        self.assertNotIn(publish.OIDC_REQUEST_TOKEN_ENV, upload_call["env"])
        output = "\n".join(logs)
        self.assertIn("Published promptpacket==9.8.7 (auth trusted publishing).", output)
        for secret in [
            SYNTHETIC_TOKEN,
            SYNTHETIC_OIDC_TOKEN,
            SYNTHETIC_REQUEST_TOKEN,
            SYNTHETIC_MINTED_TOKEN,
        ]:
            self.assertNotIn(secret, output)

    def test_oidc_mode_preconditions_and_failures(self):
        runner = FakeRunner()
        http = FakeHttp()
        with self.assertRaisesRegex(WrapperError, "ACTIONS_ID_TOKEN_REQUEST_URL"):
            self.run_publish(
                env={"PYPI_TRUSTED_PUBLISHING": "true"},
                run_python=runner,
                http_request=http,
            )
        self.assertEqual(runner.calls, [])
        self.assertEqual(http.calls, [])

        env = {
            "PYPI_TRUSTED_PUBLISHING": "true",
            publish.OIDC_REQUEST_URL_ENV: OIDC_REQUEST_URL,
            publish.OIDC_REQUEST_TOKEN_ENV: SYNTHETIC_REQUEST_TOKEN,
        }
        with self.assertRaisesRegex(
            WrapperError, "could not obtain GitHub Actions OIDC token"
        ):
            self.run_publish(
                env=env,
                run_python=runner,
                http_request=FakeHttp(oidc_status=403, oidc_body=b"{}"),
            )
        self.assertEqual(runner.calls[0]["args"][:2], ["-m", "build"])
        self.assertEqual(len(runner.calls), 2, "no upload after OIDC failure")

        runner = FakeRunner()
        with self.assertRaisesRegex(WrapperError, "unparseable"):
            self.run_publish(
                env=env,
                run_python=runner,
                http_request=FakeHttp(oidc_status=200, oidc_body=b"not-json"),
            )
        self.assertEqual(len(runner.calls), 2, "no upload after OIDC failure")

        runner = FakeRunner()
        with self.assertRaisesRegex(
            WrapperError, "could not mint PyPI trusted-publishing token"
        ):
            self.run_publish(
                env=env,
                run_python=runner,
                http_request=FakeHttp(mint_status=500, mint_body=b"{}"),
            )
        self.assertEqual(len(runner.calls), 2, "no upload after mint failure")

        runner = FakeRunner()
        with self.assertRaisesRegex(WrapperError, "unparseable"):
            self.run_publish(
                env=env,
                run_python=runner,
                http_request=FakeHttp(mint_status=200, mint_body=b"{}"),
            )
        self.assertEqual(len(runner.calls), 2, "no upload after unparseable mint response")

    def test_oidc_and_minted_tokens_are_redacted_from_upload_failure(self):
        runner = FakeRunner(
            upload_error=error_result(
                stderr=f"oidc={SYNTHETIC_OIDC_TOKEN} minted={SYNTHETIC_MINTED_TOKEN} request={SYNTHETIC_REQUEST_TOKEN}"
            )
        )
        env = {
            "PYPI_TRUSTED_PUBLISHING": "true",
            publish.OIDC_REQUEST_URL_ENV: OIDC_REQUEST_URL,
            publish.OIDC_REQUEST_TOKEN_ENV: SYNTHETIC_REQUEST_TOKEN,
        }
        with self.assertRaises(WrapperError) as ctx:
            self.run_publish(env=env, run_python=runner, http_request=FakeHttp())
        message = str(ctx.exception)
        for secret in [
            SYNTHETIC_OIDC_TOKEN,
            SYNTHETIC_MINTED_TOKEN,
            SYNTHETIC_REQUEST_TOKEN,
        ]:
            self.assertNotIn(secret, message)
        self.assertIn("[REDACTED:token]", message)

    def test_check_only_stages_builds_and_twine_checks_without_credentials_or_publish(self):
        logs = []
        runner = FakeRunner()
        http = FakeHttp()
        code = self.run_publish(
            check_only=True, env={}, run_python=runner, http_request=http, log=logs.append
        )
        self.assertEqual(code, 0)
        self.assertEqual(http.calls, [])
        self.assertEqual(
            [call["args"][:3] for call in runner.calls],
            [["-m", "build", "--sdist"], ["-m", "twine", "check"]],
        )
        output = "\n".join(logs)
        self.assertIn("pypi publish check passed", output)
        self.assertIn("nothing was published", output)
        self.assertIn("README.md and LICENSE included", output)

    def test_check_only_does_not_contact_pypi_even_with_credentials(self):
        runner = FakeRunner()
        http = FakeHttp(existing_version=VERSION)
        code = self.run_publish(
            check_only=True,
            env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
            run_python=runner,
            http_request=http,
        )
        self.assertEqual(code, 0)
        self.assertEqual(http.calls, [])
        self.assertEqual(len(runner.calls), 2)

    def test_staging_guards_reject_drift_before_build_or_upload(self):
        def mutate_pyproject(old, new):
            def mutate(package_dir, _base):
                replace_in_file(os.path.join(package_dir, "pyproject.toml"), old, new)
            return mutate

        cases = [
            (
                "wrong name",
                mutate_pyproject('name = "promptpacket"', 'name = "other-package"'),
                "name must be promptpacket",
            ),
            (
                "wrong version",
                mutate_pyproject('version = "0.0.0.dev0"', 'version = "1.2.3"'),
                "version must be 0.0.0.dev0 or match 9.8.7",
            ),
            (
                "non-MIT license",
                mutate_pyproject('license = "MIT"', 'license = "Apache-2.0"'),
                "license must be MIT",
            ),
            (
                "missing license-files",
                mutate_pyproject('license-files = ["LICENSE"]', 'license-files = []'),
                "must list LICENSE in license-files",
            ),
            (
                "wrong script",
                mutate_pyproject(
                    'promptpacket = "promptpacket.cli:main"',
                    'promptpacket = "promptpacket.other:main"',
                ),
                "must expose promptpacket",
            ),
            (
                "third-party dependency",
                mutate_pyproject("dependencies = []", 'dependencies = ["requests"]'),
                "no third-party dependencies",
            ),
            (
                "empty README",
                lambda package_dir, _base: write_text(
                    os.path.join(package_dir, "README.md"), "   \n"
                ),
                "README.md must not be empty",
            ),
            (
                "LICENSE drift",
                lambda package_dir, base: write_text(
                    os.path.join(base, "LICENSE"), "other license\n"
                ),
                "does not match the repository LICENSE",
            ),
            (
                "version module mismatch",
                lambda package_dir, _base: replace_in_file(
                    os.path.join(package_dir, "promptpacket", "_version.py"),
                    '__version__ = "0.0.0.dev0"',
                    '__version__ = "1.2.3"',
                ),
                "version must be 0.0.0.dev0 or match 9.8.7",
            ),
            (
                "missing package module",
                lambda package_dir, _base: os.unlink(
                    os.path.join(package_dir, "promptpacket", "__init__.py")
                ),
                "missing promptpacket/__init__.py",
            ),
        ]
        for label, mutate, expected in cases:
            with self.subTest(label=label):
                base = tempfile.mkdtemp(prefix="promptpacket-publish-guard-")
                try:
                    package_dir = make_source_fixture(base, mutate)
                    runner = FakeRunner()
                    with self.assertRaisesRegex(WrapperError, expected):
                        publish.run(
                            tag=TAG,
                            env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                            package_dir=package_dir,
                            temp_root=base,
                            run_python=runner,
                            http_request=FakeHttp(),
                            log=lambda message: None,
                        )
                    self.assertEqual(runner.calls, [])
                finally:
                    shutil.rmtree(base, ignore_errors=True)

    def test_build_and_check_failures_fail_closed_without_upload(self):
        cases = [
            (FakeRunner(build_error=error_result(stderr="build exploded")), "python -m build for promptpacket==9.8.7 failed"),
            (
                FakeRunner(
                    build_error=error_result(stderr=f"token {SYNTHETIC_TOKEN}"),
                ),
                "failed",
            ),
            (FakeRunner(check_error=error_result(stderr="twine problem")), "twine check for promptpacket==9.8.7 failed"),
            (
                FakeRunner(
                    build_error={"status": None, "stdout": "", "stderr": "", "error": "timed out"}
                ),
                "python -m build for promptpacket==9.8.7 timed out",
            ),
        ]
        for runner, pattern in cases:
            with self.subTest(pattern=pattern):
                with self.assertRaisesRegex(WrapperError, pattern) as ctx:
                    self.run_publish(
                        env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                        run_python=runner,
                        http_request=FakeHttp(),
                    )
                self.assertNotIn(SYNTHETIC_TOKEN, str(ctx.exception))
                self.assertNotIn("twine", "".join(
                    call["args"][-1] for call in runner.calls if call["args"][:3] == ["-m", "twine", "upload"]
                ))

    def test_artifact_verification_guards(self):
        def wheel_mutator(action):
            def mutate(_cwd, out_dir, _call):
                wheels = [n for n in os.listdir(out_dir) if n.endswith(".whl")]
                path = os.path.join(out_dir, wheels[0])
                entries = {}
                with zipfile.ZipFile(path, "r") as archive:
                    for name in archive.namelist():
                        entries[name] = archive.read(name)
                if action == "add-extra":
                    with zipfile.ZipFile(os.path.join(out_dir, "extra.txt"), "w") as z:
                        z.writestr("x", "y")
                    return
                if action == "rename":
                    os.rename(path, os.path.join(out_dir, "promptpacket-1.2.3-py3-none-any.whl"))
                    return
                if action == "metadata-version":
                    for name in list(entries):
                        if name.endswith(".dist-info/METADATA"):
                            entries[name] = entries[name].replace(
                                b"Version: 9.8.7", b"Version: 1.2.3"
                            )
                if action == "remove-license":
                    entries = {
                        name: data
                        for name, data in entries.items()
                        if not (name.endswith("/LICENSE"))
                    }
                if action == "remove-entry-points":
                    entries = {
                        name: data
                        for name, data in entries.items()
                        if not name.endswith("entry_points.txt")
                    }
                if action == "add-tests":
                    entries["tests/test_wrapper.py"] = b"pass\n"
                if action == "add-pyc":
                    entries["promptpacket/__init__.cpython-314.pyc"] = b"pyc"
                if action == "unstamp":
                    entries["promptpacket/_version.py"] = b'__version__ = "0.0.0.dev0"\n'
                with zipfile.ZipFile(path, "w") as archive:
                    for name, data in entries.items():
                        archive.writestr(name, data)
            return mutate

        def sdist_mutator(action):
            def mutate(_cwd, out_dir, _call):
                sdists = [n for n in os.listdir(out_dir) if n.endswith(".tar.gz")]
                path = os.path.join(out_dir, sdists[0])
                entries = {}
                with tarfile.open(path, "r:gz") as archive:
                    for member in archive.getmembers():
                        handle = archive.extractfile(member)
                        entries[member.name] = handle.read() if handle else b""
                root = next(iter(entries)).split("/", 1)[0]
                if action == "metadata-version":
                    entries[f"{root}/PKG-INFO"] = entries[f"{root}/PKG-INFO"].replace(
                        b"Version: 9.8.7", b"Version: 1.2.3"
                    )
                if action == "remove-readme":
                    entries = {
                        name: data for name, data in entries.items() if not name.endswith("/README.md")
                    }
                if action == "add-scripts":
                    entries[f"{root}/scripts/publish.py"] = b"print('x')\n"
                with tarfile.open(path, "w:gz") as archive:
                    for name, data in entries.items():
                        info = tarfile.TarInfo(name)
                        info.size = len(data)
                        info.mode = 0o644
                        archive.addfile(info, io.BytesIO(data))
            return mutate

        cases = [
            (FakeRunner(build_mutator=wheel_mutator("add-extra")), "exactly one sdist and one wheel"),
            (FakeRunner(build_mutator=wheel_mutator("rename")), "did not match expected version"),
            (FakeRunner(build_mutator=wheel_mutator("metadata-version")), "metadata version did not match"),
            (FakeRunner(build_mutator=wheel_mutator("remove-license")), "missing LICENSE"),
            (FakeRunner(build_mutator=wheel_mutator("remove-entry-points")), "console script"),
            (FakeRunner(build_mutator=wheel_mutator("add-tests")), "test or publish-script"),
            (FakeRunner(build_mutator=wheel_mutator("add-pyc")), "compiled Python"),
            (FakeRunner(build_mutator=wheel_mutator("unstamp")), "stamped package version"),
            (FakeRunner(build_mutator=sdist_mutator("metadata-version")), "metadata version did not match"),
            (FakeRunner(build_mutator=sdist_mutator("remove-readme")), "missing expected package file README.md"),
            (FakeRunner(build_mutator=sdist_mutator("add-scripts")), "test or publish-script"),
        ]
        for runner, pattern in cases:
            with self.subTest(pattern=pattern):
                with self.assertRaisesRegex(WrapperError, pattern):
                    self.run_publish(
                        env={"PYPI_API_TOKEN": SYNTHETIC_TOKEN},
                        run_python=runner,
                        http_request=FakeHttp(),
                    )
                upload_calls = [
                    call for call in runner.calls if call["args"][:3] == ["-m", "twine", "upload"]
                ]
                self.assertEqual(upload_calls, [])

    def test_main_help_and_error_exit_codes(self):
        stdout = io.StringIO()
        with redirect_stdout(stdout):
            self.assertEqual(publish.main(["--help"]), 0)
        self.assertIn("Usage: python python/scripts/publish.py", stdout.getvalue())

        stderr = io.StringIO()
        with redirect_stderr(stderr):
            self.assertEqual(publish.main(["--bogus"]), 2)
        self.assertIn("pypi publish automation: unknown argument", stderr.getvalue())

        stderr = io.StringIO()
        with mock.patch.object(publish, "run", side_effect=WrapperError("publish failed")):
            with redirect_stderr(stderr):
                self.assertEqual(publish.main(["--tag", TAG]), 1)
        self.assertIn("pypi publish automation: publish failed", stderr.getvalue())

        stderr = io.StringIO()
        with mock.patch.object(publish, "run", side_effect=RuntimeError("boom")):
            with redirect_stderr(stderr):
                self.assertEqual(publish.main(["--tag", TAG]), 1)
        self.assertIn("unexpected error (fail closed)", stderr.getvalue())
        self.assertNotIn("boom", stderr.getvalue())

    def test_real_check_only_builds_and_twine_checks_when_tools_installed(self):
        if importlib.util.find_spec("build") is None or importlib.util.find_spec("twine") is None:
            self.skipTest("python build/twine tooling not installed")
        env = {
            key: value
            for key, value in os.environ.items()
            if key.upper()
            not in {
                "PYPI_API_TOKEN",
                "PYPI_TRUSTED_PUBLISHING",
                "TWINE_PASSWORD",
                "TWINE_USERNAME",
                "ACTIONS_ID_TOKEN_REQUEST_TOKEN",
                "ACTIONS_ID_TOKEN_REQUEST_URL",
            }
        }
        logs = []
        code = publish.run(
            tag="v0.2.0",
            check_only=True,
            env=env,
            package_dir=str(PYTHON_DIR),
            temp_root=self.base_dir,
            log=logs.append,
        )
        self.assertEqual(code, 0)
        output = "\n".join(logs)
        self.assertIn("pypi publish check passed", output)
        self.assertIn("promptpacket==0.2.0", output)
        self.assertIn("nothing was published", output)


class DefaultHttpTests(unittest.TestCase):
    class Response:
        def __init__(self, payload, status=200):
            self.payload = payload
            self.status = status

        def __enter__(self):
            return self

        def __exit__(self, exc_type, exc, tb):
            return False

        def read(self, amount=-1):
            if amount is None or amount < 0:
                return self.payload
            return self.payload[:amount]

    def test_default_http_request_returns_status_and_bounded_body(self):
        with mock.patch.object(
            publish.urllib.request,
            "urlopen",
            return_value=self.Response(b'{"ok":true}'),
        ):
            status, body = publish.default_http_request("GET", "https://example.invalid/x")
        self.assertEqual(status, 200)
        self.assertEqual(body, b'{"ok":true}')
        with mock.patch.object(
            publish.urllib.request,
            "urlopen",
            return_value=self.Response(b"x" * (publish.MAX_RESPONSE_BYTES + 1)),
        ):
            with self.assertRaisesRegex(WrapperError, "exceeds the allowed size"):
                publish.default_http_request("GET", "https://example.invalid/x")

    def test_default_http_request_maps_http_errors_and_network_failures(self):
        import socket
        import urllib.error

        with mock.patch.object(
            publish.urllib.request,
            "urlopen",
            side_effect=urllib.error.HTTPError(
                "https://example.invalid/x", 404, "not found", {}, io.BytesIO(b'{"error":"nf"}')
            ),
        ):
            status, body = publish.default_http_request("GET", "https://example.invalid/x")
        self.assertEqual(status, 404)
        self.assertEqual(body, b'{"error":"nf"}')

        with mock.patch.object(
            publish.urllib.request,
            "urlopen",
            side_effect=socket.timeout("slow"),
        ):
            with self.assertRaisesRegex(WrapperError, "timed out"):
                publish.default_http_request("GET", "https://example.invalid/x")
        with mock.patch.object(
            publish.urllib.request,
            "urlopen",
            side_effect=urllib.error.URLError("offline"),
        ):
            with self.assertRaisesRegex(WrapperError, "network request failed"):
                publish.default_http_request("GET", "https://example.invalid/x")


if __name__ == "__main__":
    unittest.main()
