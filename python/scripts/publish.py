#!/usr/bin/env python3
"""Publish the PyPI thin wrapper at the release distribution version.

Runs from the release workflow (tag push or manual dispatch) after the GitHub
Release job; never runs from PRs/forks (same-repo guard in the workflow).
Fails closed and never prints credentials.

Credentials (resolved here, passed by the workflow via env only):
  PYPI_API_TOKEN              narrow account/project API token (fallback path)
  PYPI_TRUSTED_PUBLISHING     repository variable set to "true" after the PyPI
                              trusted publisher is configured (OIDC path; no
                              long-lived token; requires the workflow job to
                              request id-token: write and use the matching
                              environment)
With neither configured the run skips cleanly and loudly (exit 0).
"""

from __future__ import annotations

import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tarfile
import tempfile
import tomllib
import urllib.error
import urllib.request
import zipfile
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Callable, Optional

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from promptpacket.errors import WrapperError  # noqa: E402
from promptpacket.versioning import (  # noqa: E402
    DEV_PACKAGE_VERSION,
    PACKAGE_NAME,
    canonical_pypi_version,
    distribution_version_from_tag,
)

DEFAULT_UPLOAD_URL = "https://upload.pypi.org/legacy/"
DEFAULT_INDEX_JSON_URL = "https://pypi.org/pypi"
DEFAULT_MINT_TOKEN_URL = "https://pypi.org/_/oidc/mint-token"
OIDC_AUDIENCE = "pypi"
TOKEN_ENV = "PYPI_API_TOKEN"
TRUSTED_VAR = "PYPI_TRUSTED_PUBLISHING"
OIDC_REQUEST_URL_ENV = "ACTIONS_ID_TOKEN_REQUEST_URL"
OIDC_REQUEST_TOKEN_ENV = "ACTIONS_ID_TOKEN_REQUEST_TOKEN"
TWINE_USERNAME = "__token__"
USER_AGENT = "promptpacket-pypi-publish"
MAX_RESPONSE_BYTES = 1024 * 1024
DEFAULT_TIMEOUT_SECONDS = 30

PYTHON_DIR = Path(__file__).resolve().parents[1]

USAGE = """Usage: python python/scripts/publish.py --tag <vX.Y.Z> [--check-only]

Publishes the pip thin wrapper (package promptpacket) at the release
distribution version (tag minus leading "v").

Options:
  --tag <vX.Y.Z>   strict release tag (defaults to $TAG)
  --check-only     stage, build sdist/wheel and run twine check without
                   contacting PyPI or publishing (no credentials needed)
  --help           show this help

Environment:
  PYPI_API_TOKEN            PyPI API token secret (env only; never printed)
  PYPI_TRUSTED_PUBLISHING   set to "true" to publish via PyPI trusted
                            publishing (OIDC; needs id-token: write)
"""


def sanitize_output(text: object, secrets_list: Sequence[str] = ()) -> str:
    output = str(text if text is not None else "")
    for secret in sorted(
        (s for s in secrets_list if isinstance(s, str) and len(s) > 0),
        key=len,
        reverse=True,
    ):
        output = output.replace(secret, "[REDACTED:token]")
    return output


def child_env(
    env: Mapping[str, str], overrides: Optional[Mapping[str, str]] = None
) -> dict[str, str]:
    if overrides is None:
        overrides = {}
    blocked = {
        TOKEN_ENV.upper(),
        "TWINE_PASSWORD",
        "TWINE_USERNAME",
        OIDC_REQUEST_TOKEN_ENV.upper(),
    }
    out: dict[str, str] = {}
    for key, value in env.items():
        if not isinstance(value, str):
            continue
        if key.upper() in blocked:
            continue
        out[key] = value
    for key, value in overrides.items():
        out[key] = value
    return out


def default_run_python(
    args: Sequence[str],
    *,
    cwd: str,
    env: Mapping[str, str],
    timeout: float = 600,
) -> dict[str, object]:
    try:
        result = subprocess.run(
            [sys.executable, *args],
            cwd=cwd,
            env=dict(env),
            capture_output=True,
            text=True,
            timeout=timeout,
            stdin=subprocess.DEVNULL,
            check=False,
        )
    except subprocess.TimeoutExpired:
        return {"status": None, "stdout": "", "stderr": "", "error": "timed out"}
    except OSError:
        return {"status": None, "stdout": "", "stderr": "", "error": "could not start"}
    return {
        "status": result.returncode,
        "stdout": result.stdout or "",
        "stderr": result.stderr or "",
        "error": None,
    }


def _command_failure(action: str, result: Mapping[str, object], secrets_list: Sequence[str]) -> WrapperError:
    error = result.get("error")
    if error == "timed out":
        return WrapperError(f"{action} timed out")
    if error:
        return WrapperError(f"{action} could not be started")
    detail = sanitize_output(
        f"{result.get('stderr') or ''}\n{result.get('stdout') or ''}", secrets_list
    ).strip()
    suffix = f": {detail}" if detail else " with a non-zero exit"
    return WrapperError(f"{action} failed{suffix}")


def _bounded_read(response, max_bytes: int) -> bytes:
    data = response.read(max_bytes + 1)
    if len(data) > max_bytes:
        raise WrapperError("PyPI response exceeds the allowed size")
    return data


def default_http_request(
    method: str,
    url: str,
    headers: Optional[Mapping[str, str]] = None,
    body: Optional[bytes] = None,
    timeout: float = DEFAULT_TIMEOUT_SECONDS,
) -> tuple[int, bytes]:
    request_headers = {"User-Agent": USER_AGENT}
    if headers:
        request_headers.update(headers)
    request = urllib.request.Request(
        url, data=body, headers=request_headers, method=method
    )
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            status = getattr(response, "status", None)
            if status is None:
                status = response.getcode()
            return int(status), _bounded_read(response, MAX_RESPONSE_BYTES)
    except urllib.error.HTTPError as exc:
        try:
            payload = exc.read(MAX_RESPONSE_BYTES + 1)
        except Exception:
            payload = b""
        return int(exc.code), payload
    except (TimeoutError, socket.timeout):
        raise WrapperError("network request timed out") from None
    except urllib.error.URLError as exc:
        if isinstance(exc.reason, (TimeoutError, socket.timeout)):
            raise WrapperError("network request timed out") from None
        raise WrapperError("network request failed") from None
    except OSError:
        raise WrapperError("network request failed") from None


def _parse_json_body(body: bytes) -> object:
    try:
        return json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        raise WrapperError("PyPI returned an unparseable response") from None


def existing_version_check(
    http_request: Callable,
    canonical_version: str,
    version: str,
    timeout: float = DEFAULT_TIMEOUT_SECONDS,
) -> bool:
    url = f"{DEFAULT_INDEX_JSON_URL}/{PACKAGE_NAME}/{canonical_version}/json"
    try:
        status, body = http_request(
            "GET",
            url,
            {"Accept": "application/json"},
            None,
            timeout,
        )
    except WrapperError as exc:
        raise WrapperError(
            f"could not determine whether {PACKAGE_NAME}=={version} already exists on PyPI: "
            f"{exc}"
        ) from None
    if status == 404:
        return False
    if status != 200:
        raise WrapperError(
            f"could not determine whether {PACKAGE_NAME}=={version} already exists on PyPI: "
            f"HTTP {status}"
        )
    try:
        parsed = _parse_json_body(body)
    except WrapperError:
        raise WrapperError(
            f"PyPI returned an unparseable version for {PACKAGE_NAME}=={version}"
        ) from None
    if not isinstance(parsed, dict):
        raise WrapperError(
            f"PyPI returned an unparseable version for {PACKAGE_NAME}=={version}"
        )
    info = parsed.get("info")
    reported = info.get("version") if isinstance(info, dict) else None
    if not isinstance(reported, str) or len(reported) == 0:
        raise WrapperError(
            f"PyPI returned an unparseable version for {PACKAGE_NAME}=={version}"
        )
    if reported == canonical_version or reported == version:
        return True
    raise WrapperError(
        f"PyPI parity check failed: {PACKAGE_NAME}=={version} reported an unexpected version"
    )


def _normalize_line_endings(text: str) -> str:
    return text.replace("\r\n", "\n")


def _list_files(root: str) -> list[str]:
    files: list[str] = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(
            name for name in dirnames if name not in ("__pycache__",)
        )
        for name in sorted(filenames):
            if name.endswith((".pyc", ".pyo")):
                continue
            rel = os.path.relpath(os.path.join(dirpath, name), root)
            files.append(rel.replace(os.sep, "/"))
    return sorted(files)


def _stamp_pyproject(text: str, version: str) -> str:
    pattern = re.compile(r'(?m)^version\s*=\s*"[^"]*"\s*$')
    matches = pattern.findall(text)
    if len(matches) != 1:
        raise WrapperError("pyproject.toml must contain exactly one version field")
    stamped = pattern.sub(f'version = "{version}"', text, count=1)
    try:
        parsed = tomllib.loads(stamped)
    except tomllib.TOMLDecodeError:
        raise WrapperError("staged pyproject.toml is malformed") from None
    project = parsed.get("project")
    if not isinstance(project, dict) or project.get("version") != version:
        raise WrapperError("staged pyproject.toml version stamping failed")
    return stamped


def _stamp_version_module(text: str, version: str) -> str:
    pattern = re.compile(r'(?m)^__version__\s*=\s*["\'][^"\']*["\']\s*$')
    matches = pattern.findall(text)
    if len(matches) != 1:
        raise WrapperError("promptpacket/_version.py must contain exactly one __version__ field")
    return pattern.sub(f'__version__ = "{version}"', text, count=1)


def _stage_package(package_dir: str, version: str, temp_root: str) -> dict[str, object]:
    stage_dir = tempfile.mkdtemp(prefix="promptpacket-pypi-publish-", dir=temp_root)
    try:
        pyproject_path = os.path.join(package_dir, "pyproject.toml")
        try:
            with open(pyproject_path, "r", encoding="utf-8") as handle:
                pyproject_text = handle.read()
        except OSError:
            raise WrapperError("python/pyproject.toml is missing or unreadable") from None
        try:
            manifest = tomllib.loads(pyproject_text)
        except tomllib.TOMLDecodeError:
            raise WrapperError("python/pyproject.toml is malformed") from None
        project = manifest.get("project") if isinstance(manifest, dict) else None
        if not isinstance(project, dict):
            raise WrapperError("python/pyproject.toml is missing [project] metadata")
        if project.get("name") != PACKAGE_NAME:
            raise WrapperError(f"python/pyproject.toml name must be {PACKAGE_NAME}")
        source_version = project.get("version")
        if source_version == DEV_PACKAGE_VERSION:
            pass
        elif source_version != version:
            raise WrapperError(
                f"python/pyproject.toml version must be {DEV_PACKAGE_VERSION} or match {version}"
            )
        if project.get("license") != "MIT":
            raise WrapperError("python/pyproject.toml license must be MIT")
        license_files = project.get("license-files")
        if not isinstance(license_files, list) or "LICENSE" not in license_files:
            raise WrapperError("python/pyproject.toml must list LICENSE in license-files")
        scripts = project.get("scripts")
        if not isinstance(scripts, dict) or scripts.get("promptpacket") != "promptpacket.cli:main":
            raise WrapperError(
                "python/pyproject.toml must expose promptpacket = promptpacket.cli:main"
            )
        dependencies = project.get("dependencies")
        if not isinstance(dependencies, list) or len(dependencies) != 0:
            raise WrapperError("python/pyproject.toml must have no third-party dependencies")

        required_entries = ["README.md", "LICENSE", "promptpacket", "pyproject.toml"]
        for entry in required_entries:
            if not os.path.exists(os.path.join(package_dir, entry)):
                raise WrapperError(f"pip package staging requires {entry}")

        with open(os.path.join(package_dir, "README.md"), "r", encoding="utf-8") as handle:
            readme = handle.read()
        if not readme.strip():
            raise WrapperError("python/README.md must not be empty")
        with open(os.path.join(package_dir, "LICENSE"), "r", encoding="utf-8") as handle:
            package_license = handle.read()
        if not package_license.strip():
            raise WrapperError("python/LICENSE must not be empty")
        repo_license_path = os.path.join(package_dir, "..", "LICENSE")
        if os.path.exists(repo_license_path):
            try:
                with open(repo_license_path, "r", encoding="utf-8") as handle:
                    repo_license = handle.read()
            except OSError:
                raise WrapperError(
                    "could not verify python/LICENSE against the repository LICENSE"
                ) from None
            if _normalize_line_endings(repo_license) != _normalize_line_endings(
                package_license
            ):
                raise WrapperError("python/LICENSE does not match the repository LICENSE")

        version_module_path = os.path.join(package_dir, "promptpacket", "_version.py")
        try:
            with open(version_module_path, "r", encoding="utf-8") as handle:
                version_module_text = handle.read()
        except OSError:
            raise WrapperError("pip package staging requires promptpacket/_version.py") from None
        version_match = re.search(
            r'(?m)^__version__\s*=\s*["\']([^"\']*)["\']\s*$', version_module_text
        )
        current_version = version_match.group(1) if version_match else None
        if current_version not in (DEV_PACKAGE_VERSION, version):
            raise WrapperError(
                "promptpacket/_version.py version must be "
                f"{DEV_PACKAGE_VERSION} or match {version}"
            )

        stamped_manifest = _stamp_pyproject(pyproject_text, version)
        stamped_version = _stamp_version_module(version_module_text, version)

        with open(os.path.join(stage_dir, "pyproject.toml"), "w", encoding="utf-8") as handle:
            handle.write(stamped_manifest)
        shutil.copyfile(
            os.path.join(package_dir, "README.md"), os.path.join(stage_dir, "README.md")
        )
        shutil.copyfile(
            os.path.join(package_dir, "LICENSE"), os.path.join(stage_dir, "LICENSE")
        )
        source_package = os.path.join(package_dir, "promptpacket")
        staged_package = os.path.join(stage_dir, "promptpacket")
        shutil.copytree(
            source_package,
            staged_package,
            ignore=shutil.ignore_patterns("__pycache__", "*.pyc", "*.pyo"),
        )
        with open(os.path.join(staged_package, "_version.py"), "w", encoding="utf-8") as handle:
            handle.write(stamped_version)

        expected_files = _list_files(stage_dir)
        for required in (
            "pyproject.toml",
            "README.md",
            "LICENSE",
            "promptpacket/__init__.py",
            "promptpacket/cli.py",
            "promptpacket/_version.py",
        ):
            if required not in expected_files:
                raise WrapperError(f"staged pip package is missing {required}")
        return {
            "stage_dir": stage_dir,
            "expected_files": expected_files,
            "readme": readme,
        }
    except Exception:
        shutil.rmtree(stage_dir, ignore_errors=True)
        raise


def _parse_metadata_headers(metadata_text: str) -> dict[str, str]:
    headers: dict[str, str] = {}
    for line in metadata_text.splitlines():
        if line == "":
            break
        if ":" not in line:
            continue
        key, value = line.split(":", 1)
        headers[key.strip().lower()] = value.strip()
    return headers


def _verify_wheel(
    wheel_path: str,
    version: str,
    canonical_version: str,
    readme: str,
) -> None:
    expected_prefix = f"{PACKAGE_NAME}-{canonical_version}-"
    if not os.path.basename(wheel_path).startswith(expected_prefix) or not wheel_path.endswith(".whl"):
        raise WrapperError(
            f"built wheel filename did not match expected version {canonical_version}"
        )
    try:
        with zipfile.ZipFile(wheel_path, "r") as archive:
            names = archive.namelist()
            metadata_name = next(
                (
                    name
                    for name in names
                    if name.endswith(".dist-info/METADATA")
                    and name.count("/") == 1
                ),
                None,
            )
            if metadata_name is None:
                raise WrapperError("built wheel has no METADATA")
            metadata_text = archive.read(metadata_name).decode("utf-8").replace("\r\n", "\n")
            headers = _parse_metadata_headers(metadata_text)
            if headers.get("name") != PACKAGE_NAME:
                raise WrapperError("built wheel metadata name mismatch")
            if headers.get("version") != canonical_version:
                raise WrapperError(
                    f"built wheel metadata version did not match {canonical_version}"
                )
            if "requires-dist" in headers:
                raise WrapperError("built wheel must not declare third-party dependencies")
            dist_info_prefix = metadata_name.rsplit("/", 1)[0]
            if not any(
                name.startswith(dist_info_prefix + "/")
                and os.path.basename(name) == "LICENSE"
                for name in names
            ):
                raise WrapperError("built wheel is missing LICENSE")
            entry_points_name = dist_info_prefix + "/entry_points.txt"
            if entry_points_name not in names or not re.search(
                r"(?m)^promptpacket\s*=\s*promptpacket\.cli:main\s*$",
                archive.read(entry_points_name).decode("utf-8"),
            ):
                raise WrapperError("built wheel is missing the promptpacket console script")
            if "promptpacket/__init__.py" not in names or "promptpacket/cli.py" not in names:
                raise WrapperError("built wheel is missing wrapper package modules")
            if "promptpacket/_version.py" not in names:
                raise WrapperError("built wheel is missing the stamped version module")
            version_source = archive.read("promptpacket/_version.py").decode("utf-8")
            if f'__version__ = "{version}"' not in version_source:
                raise WrapperError("built wheel did not carry the stamped package version")
            for name in names:
                if name.endswith((".pyc", ".pyo")):
                    raise WrapperError("built wheel contains compiled Python files")
                if "/tests/" in name or name.startswith("tests/") or "/scripts/" in name or name.startswith("scripts/"):
                    raise WrapperError("built wheel contains test or publish-script files")
            description = metadata_text.split("\n\n", 1)[1] if "\n\n" in metadata_text else ""
            first_readme_line = next(
                (line.strip() for line in readme.splitlines() if line.strip()), ""
            )
            if first_readme_line and first_readme_line not in description:
                raise WrapperError("built wheel metadata is missing the README description")
    except (OSError, zipfile.BadZipFile, UnicodeDecodeError):
        raise WrapperError("could not verify the built wheel") from None


def _verify_sdist(
    tar_path: str,
    version: str,
    canonical_version: str,
    expected_files: Sequence[str],
) -> None:
    expected_name = f"{PACKAGE_NAME}-{canonical_version}.tar.gz"
    if os.path.basename(tar_path) != expected_name:
        raise WrapperError(
            f"built sdist filename did not match expected version {canonical_version}"
        )
    root_prefix = f"{PACKAGE_NAME}-{canonical_version}/"
    try:
        with tarfile.open(tar_path, "r:gz") as archive:
            members = archive.getmembers()
            names = {member.name for member in members}
            file_names = {member.name for member in members if member.isfile()}
            root_member_name = root_prefix.rstrip("/")
            for required_relative in expected_files:
                required_path = root_prefix + required_relative
                if required_path not in file_names:
                    raise WrapperError(
                        f"built sdist is missing expected package file {required_relative}"
                    )
            for member in members:
                name = member.name
                if name == root_member_name:
                    continue
                if not name.startswith(root_prefix):
                    raise WrapperError("built sdist contains an unexpected top-level entry")
                relative = name[len(root_prefix):]
                if not member.isfile():
                    continue
                if relative.endswith((".pyc", ".pyo")):
                    raise WrapperError("built sdist contains compiled Python files")
                if "/tests/" in name or relative.startswith("tests/") or "/scripts/" in name or relative.startswith("scripts/"):
                    raise WrapperError("built sdist contains test or publish-script files")
            pkg_info_path = root_prefix + "PKG-INFO"
            if pkg_info_path not in file_names:
                raise WrapperError("built sdist has no PKG-INFO")
            pkg_info = archive.extractfile(pkg_info_path)
            if pkg_info is None:
                raise WrapperError("built sdist has no readable PKG-INFO")
            headers = _parse_metadata_headers(
                pkg_info.read().decode("utf-8").replace("\r\n", "\n")
            )
            if headers.get("name") != PACKAGE_NAME:
                raise WrapperError("built sdist metadata name mismatch")
            if headers.get("version") != canonical_version:
                raise WrapperError(
                    f"built sdist metadata version did not match {canonical_version}"
                )
            version_member = archive.extractfile(
                root_prefix + "promptpacket/_version.py"
            )
            if version_member is None:
                raise WrapperError("built sdist is missing the stamped version module")
            if f'__version__ = "{version}"' not in version_member.read().decode("utf-8"):
                raise WrapperError("built sdist did not carry the stamped package version")
            if root_prefix + "LICENSE" not in file_names:
                raise WrapperError("built sdist is missing LICENSE")
            if root_prefix + "README.md" not in file_names:
                raise WrapperError("built sdist is missing README.md")
    except (OSError, tarfile.TarError, UnicodeDecodeError):
        raise WrapperError("could not verify the built sdist") from None


def _mint_trusted_publishing_token(
    env: Mapping[str, str],
    http_request: Callable,
    timeout: float,
    secrets_list: list[str],
) -> str:
    request_url = env.get(OIDC_REQUEST_URL_ENV, "")
    request_token = env.get(OIDC_REQUEST_TOKEN_ENV, "")
    if (
        not isinstance(request_url, str)
        or not request_url
        or not isinstance(request_token, str)
        or not request_token
    ):
        raise WrapperError(
            "PYPI trusted publishing requires ACTIONS_ID_TOKEN_REQUEST_URL and "
            "ACTIONS_ID_TOKEN_REQUEST_TOKEN from GitHub Actions with id-token: write"
        )
    secrets_list.append(request_token)
    audience_url = (
        f"{request_url}&audience={OIDC_AUDIENCE}"
        if "?" in request_url
        else f"{request_url}?audience={OIDC_AUDIENCE}"
    )
    try:
        status, body = http_request(
            "GET",
            audience_url,
            {"Authorization": f"bearer {request_token}", "Accept": "application/json"},
            None,
            timeout,
        )
    except WrapperError as exc:
        raise WrapperError(
            f"could not obtain GitHub Actions OIDC token for PyPI trusted publishing: {exc}"
        ) from None
    if status != 200:
        raise WrapperError(
            "could not obtain GitHub Actions OIDC token for PyPI trusted publishing: "
            f"HTTP {status}"
        )
    parsed = _parse_json_body(body)
    oidc_token = parsed.get("value") if isinstance(parsed, dict) else None
    if not isinstance(oidc_token, str) or not oidc_token:
        raise WrapperError(
            "GitHub Actions OIDC token response for PyPI trusted publishing was unparseable"
        )
    secrets_list.append(oidc_token)

    mint_body = json.dumps({"token": oidc_token}).encode("utf-8")
    try:
        status, body = http_request(
            "POST",
            DEFAULT_MINT_TOKEN_URL,
            {"Content-Type": "application/json", "Accept": "application/json"},
            mint_body,
            timeout,
        )
    except WrapperError as exc:
        raise WrapperError(f"could not mint PyPI trusted-publishing token: {exc}") from None
    if status != 200:
        raise WrapperError(
            f"could not mint PyPI trusted-publishing token: HTTP {status}"
        )
    parsed = _parse_json_body(body)
    api_token = parsed.get("token") if isinstance(parsed, dict) else None
    if not isinstance(api_token, str) or not api_token:
        raise WrapperError("PyPI trusted-publishing token response was unparseable")
    secrets_list.append(api_token)
    return api_token


def _verify_built_artifacts(
    out_dir: str,
    version: str,
    canonical_version: str,
    expected_files: Sequence[str],
    readme: str,
) -> tuple[str, str]:
    files = sorted(
        os.path.join(out_dir, name)
        for name in os.listdir(out_dir)
        if os.path.isfile(os.path.join(out_dir, name))
    )
    wheels = [path for path in files if path.endswith(".whl")]
    sdists = [path for path in files if path.endswith(".tar.gz")]
    if len(wheels) != 1 or len(sdists) != 1 or len(files) != 2:
        raise WrapperError(
            "python -m build did not produce exactly one sdist and one wheel"
        )
    sdist_path, wheel_path = sdists[0], wheels[0]
    _verify_sdist(sdist_path, version, canonical_version, expected_files)
    _verify_wheel(wheel_path, version, canonical_version, readme)
    return sdist_path, wheel_path


def run(
    *,
    tag: str,
    check_only: bool = False,
    env: Optional[Mapping[str, str]] = None,
    package_dir: str = str(PYTHON_DIR),
    temp_root: Optional[str] = None,
    run_python: Callable = default_run_python,
    http_request: Callable = default_http_request,
    log: Callable[[str], None] = print,
    timeout: float = DEFAULT_TIMEOUT_SECONDS,
    upload_url: str = DEFAULT_UPLOAD_URL,
) -> int:
    if env is None:
        env = os.environ
    if temp_root is None:
        temp_root = tempfile.gettempdir()

    version = distribution_version_from_tag(tag)
    canonical_version = canonical_pypi_version(version)
    raw_token = env.get(TOKEN_ENV, "")
    token = raw_token.strip() if isinstance(raw_token, str) else ""
    trusted = str(env.get(TRUSTED_VAR, "")).strip().lower() == "true"
    secrets_list: list[str] = [token] if token else []

    if check_only:
        auth_mode = "check"
    elif trusted:
        auth_mode = "oidc"
    elif token:
        auth_mode = "token"
    else:
        auth_mode = "skip"

    if auth_mode == "skip":
        log(
            f"PYPI PUBLISH SKIPPED: {TOKEN_ENV} is not configured and "
            f"{TRUSTED_VAR} is not 'true'; {PACKAGE_NAME}=={version} was not published."
        )
        return 0

    if auth_mode == "oidc":
        request_url = env.get(OIDC_REQUEST_URL_ENV, "")
        request_token = env.get(OIDC_REQUEST_TOKEN_ENV, "")
        if not (
            isinstance(request_url, str)
            and request_url
            and isinstance(request_token, str)
            and request_token
        ):
            raise WrapperError(
                "PYPI trusted publishing requires ACTIONS_ID_TOKEN_REQUEST_URL and "
                "ACTIONS_ID_TOKEN_REQUEST_TOKEN from GitHub Actions with id-token: write"
            )

    if auth_mode != "check":
        exists = existing_version_check(http_request, canonical_version, version, timeout)
        if exists:
            log(
                f"PyPI publish parity verified: {PACKAGE_NAME}=={version} is already published "
                "at the expected version; skipping publish (versions are never overwritten)."
            )
            return 0

    stage = None
    out_dir = None
    cleanup: list[str] = []
    try:
        stage = _stage_package(package_dir, version, temp_root)
        stage_dir = str(stage["stage_dir"])
        cleanup.append(stage_dir)
        expected_files = list(stage["expected_files"])
        readme = str(stage["readme"])
        out_dir = tempfile.mkdtemp(prefix="promptpacket-pypi-dist-", dir=temp_root)
        cleanup.append(out_dir)

        build_result = run_python(
            ["-m", "build", "--sdist", "--wheel", "--outdir", out_dir],
            cwd=stage_dir,
            env=child_env(env),
        )
        if build_result.get("error") or build_result.get("status") != 0:
            raise _command_failure(
                f"python -m build for {PACKAGE_NAME}=={version}", build_result, secrets_list
            )
        sdist_path, wheel_path = _verify_built_artifacts(
            out_dir, version, canonical_version, expected_files, readme
        )

        check_result = run_python(
            ["-m", "twine", "check", sdist_path, wheel_path],
            cwd=stage_dir,
            env=child_env(env),
        )
        if check_result.get("error") or check_result.get("status") != 0:
            raise _command_failure(
                f"twine check for {PACKAGE_NAME}=={version}", check_result, secrets_list
            )

        if auth_mode == "check":
            log(
                f"pypi publish check passed: staged {PACKAGE_NAME}=={version} "
                f"({os.path.basename(sdist_path)} and {os.path.basename(wheel_path)}, "
                "README.md and LICENSE included, twine check passed); nothing was published."
            )
            return 0

        if auth_mode == "oidc":
            upload_token = _mint_trusted_publishing_token(
                env, http_request, timeout, secrets_list
            )
        else:
            upload_token = token

        upload_env = child_env(
            env, {"TWINE_USERNAME": TWINE_USERNAME, "TWINE_PASSWORD": upload_token}
        )
        upload_result = run_python(
            [
                "-m",
                "twine",
                "upload",
                "--non-interactive",
                "--repository-url",
                upload_url,
                sdist_path,
                wheel_path,
            ],
            cwd=stage_dir,
            env=upload_env,
        )
        if upload_result.get("error") or upload_result.get("status") != 0:
            raise _command_failure(
                f"twine upload for {PACKAGE_NAME}=={version}", upload_result, secrets_list
            )
        log(
            f"Published {PACKAGE_NAME}=={version} "
            f"(auth {'trusted publishing' if auth_mode == 'oidc' else TOKEN_ENV})."
        )
        return 0
    finally:
        for target in cleanup:
            shutil.rmtree(target, ignore_errors=True)


def parse_args(argv: Sequence[str], env: Optional[Mapping[str, str]] = None) -> dict[str, object]:
    tag: Optional[str] = None
    check_only = False
    index = 0
    while index < len(argv):
        arg = argv[index]
        if arg == "--check-only":
            check_only = True
        elif arg == "--tag":
            if index + 1 >= len(argv):
                raise WrapperError("missing value for --tag")
            tag = argv[index + 1]
            index += 1
        elif arg.startswith("--tag="):
            tag = arg[len("--tag="):]
        elif arg in ("--help", "-h"):
            return {"help": True}
        else:
            raise WrapperError("unknown argument (see --help)")
        index += 1
    if tag is None or tag == "":
        source_env = env if env is not None else os.environ
        env_tag = source_env.get("TAG", "")
        tag = env_tag if isinstance(env_tag, str) else ""
    if not tag:
        raise WrapperError("missing release tag: pass --tag <vX.Y.Z> or set TAG")
    return {"tag": tag, "check_only": check_only, "help": False}


def main(argv: Optional[Sequence[str]] = None) -> int:
    if argv is None:
        argv = sys.argv[1:]
    try:
        options = parse_args(argv)
    except WrapperError as exc:
        sys.stderr.write(f"pypi publish automation: {exc}\n")
        return 2
    if options.get("help"):
        sys.stdout.write(USAGE)
        return 0
    try:
        return run(tag=str(options["tag"]), check_only=bool(options["check_only"]))
    except WrapperError as exc:
        sys.stderr.write(f"pypi publish automation: {exc}\n")
        return 1
    except Exception:
        sys.stderr.write("pypi publish automation: unexpected error (fail closed)\n")
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
