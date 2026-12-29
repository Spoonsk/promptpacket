"""Resolve the matching verified release binary from the per-user cache or the
GitHub Release.

Downloads are verified against the release SHA256SUMS before anything is cached
or executed; a cached binary is re-verified against its cached checksum and its
``--version`` output on every run. All failures fail closed (never execute an
unverified or mismatched binary).
"""

from __future__ import annotations

import hashlib
import os
import secrets
import socket
import subprocess
import sys
import urllib.error
import urllib.request
from typing import Callable, Optional

from .cache import cache_paths
from .checksum import (
    checksum_for_asset,
    checksums_equal,
    is_sha256_hex,
    sha256_file_hex,
)
from .errors import WrapperError
from .platform import Target, asset_name, validate_target
from .versioning import (
    expected_version_line,
    parse_distribution_version,
    release_assets_base_url,
    tag_from_distribution_version,
)

MAX_SHA256SUMS_BYTES = 64 * 1024
MAX_BINARY_BYTES = 256 * 1024 * 1024
DEFAULT_TIMEOUT_SECONDS = 120
VERSION_CHECK_TIMEOUT_SECONDS = 15
USER_AGENT = "promptpacket-python-wrapper"


class TransferError(Exception):
    """Internal download failure with a value-free detail string."""

    def __init__(self, detail: str) -> None:
        super().__init__(detail)
        self.detail = detail


def _map_transfer_error(label: str, detail: str) -> WrapperError:
    if detail == "exceeds the allowed size":
        return WrapperError(f"{label} exceeds the allowed size")
    if detail == "empty download":
        return WrapperError(f"{label} download was empty")
    return WrapperError(f"failed to download {label}: {detail}")


def _is_timeout(exc: BaseException) -> bool:
    return isinstance(exc, (TimeoutError, socket.timeout))


def _map_url_error(label: str, exc: BaseException) -> WrapperError:
    reason = getattr(exc, "reason", None)
    if _is_timeout(exc) or _is_timeout(reason):
        return WrapperError(f"failed to download {label}: timed out")
    return WrapperError(f"failed to download {label}: network error")


def _open_url(url: str, timeout: float):
    request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    return urllib.request.urlopen(request, timeout=timeout)


def default_fetch_text(url: str, max_bytes: int, timeout: float):
    """Download a bounded UTF-8 text release asset."""
    try:
        response = _open_url(url, timeout)
    except urllib.error.HTTPError as exc:
        raise TransferError(f"HTTP {exc.code}") from None
    except (TimeoutError, socket.timeout):
        raise TransferError("timed out") from None
    except urllib.error.URLError as exc:
        if _is_timeout(exc) or _is_timeout(exc.reason):
            raise TransferError("timed out") from None
        raise TransferError("network error") from None
    except OSError:
        raise TransferError("network error") from None
    try:
        with response:
            status = getattr(response, "status", None)
            if isinstance(status, int) and not (200 <= status < 300):
                raise TransferError(f"HTTP {status}")
            try:
                data = response.read(max_bytes + 1)
            except (TimeoutError, socket.timeout):
                raise TransferError("timed out") from None
            except OSError:
                raise TransferError("network error") from None
    except TransferError:
        raise
    except (TimeoutError, socket.timeout):
        raise TransferError("timed out") from None
    except OSError:
        raise TransferError("network error") from None
    if len(data) > max_bytes:
        raise TransferError("exceeds the allowed size")
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError:
        raise TransferError("invalid response") from None


def default_fetch_binary(
    url: str,
    dest_path: str,
    max_bytes: int,
    timeout: float,
) -> str:
    """Stream a bounded release binary to dest_path and return its SHA-256."""
    try:
        response = _open_url(url, timeout)
    except urllib.error.HTTPError as exc:
        raise TransferError(f"HTTP {exc.code}") from None
    except (TimeoutError, socket.timeout):
        raise TransferError("timed out") from None
    except urllib.error.URLError as exc:
        if _is_timeout(exc) or _is_timeout(exc.reason):
            raise TransferError("timed out") from None
        raise TransferError("network error") from None
    except OSError:
        raise TransferError("network error") from None

    digest = hashlib.sha256()
    total = 0
    with response:
        status = getattr(response, "status", None)
        if isinstance(status, int) and not (200 <= status < 300):
            raise TransferError(f"HTTP {status}")
        with open(dest_path, "xb") as out:
            while True:
                try:
                    chunk = response.read(64 * 1024)
                except (TimeoutError, socket.timeout):
                    raise TransferError("timed out") from None
                except OSError:
                    raise TransferError("network error") from None
                if not chunk:
                    break
                total += len(chunk)
                if total > max_bytes:
                    raise TransferError("exceeds the allowed size")
                out.write(chunk)
                digest.update(chunk)
    if total == 0:
        raise TransferError("empty download")
    return digest.hexdigest()


def _default_run(cmd, **kwargs):
    return subprocess.run(cmd, **kwargs)


def verify_binary_version(
    binary_path: str,
    version: str,
    *,
    run_impl: Optional[Callable] = None,
    platform_name: Optional[str] = None,
) -> bool:
    """Run ``<binary> --version`` and require the exact release version line."""
    expected = expected_version_line(version)
    runner = run_impl or _default_run
    if platform_name is None:
        platform_name = sys.platform
    kwargs = {
        "capture_output": True,
        "text": True,
        "timeout": VERSION_CHECK_TIMEOUT_SECONDS,
        "stdin": subprocess.DEVNULL,
        "check": False,
    }
    if platform_name == "win32":
        creationflags = getattr(subprocess, "CREATE_NO_WINDOW", 0)
        if creationflags:
            kwargs["creationflags"] = creationflags
    try:
        result = runner([binary_path, "--version"], **kwargs)
    except subprocess.TimeoutExpired:
        raise WrapperError("promptpacket release binary version check timed out") from None
    except OSError:
        raise WrapperError(
            "failed to verify promptpacket release binary version: could not start binary"
        ) from None
    if result is None:
        raise WrapperError("failed to verify promptpacket release binary version: no result")
    status = getattr(result, "returncode", None)
    if status != 0:
        raise WrapperError("promptpacket release binary version check exited non-zero")
    stdout = getattr(result, "stdout", "")
    if isinstance(stdout, bytes):
        stdout = stdout.decode("utf-8", errors="replace")
    output = str(stdout or "").strip()
    if output != expected:
        raise WrapperError(
            f"promptpacket release binary version mismatch: expected {expected}"
        )
    return True


def _inspect_cache(paths: dict[str, str]) -> str:
    try:
        with open(paths["checksum_path"], "r", encoding="utf-8") as handle:
            expected_raw = handle.read()
    except FileNotFoundError:
        return "missing"
    except (OSError, UnicodeDecodeError):
        return "corrupt"
    expected = expected_raw.strip()
    if not is_sha256_hex(expected):
        return "corrupt"
    try:
        actual = sha256_file_hex(paths["binary_path"])
    except FileNotFoundError:
        return "missing"
    except OSError:
        return "corrupt"
    if not checksums_equal(actual, expected):
        return "corrupt"
    return "hit"


def _remove_cache_entry(paths: dict[str, str]) -> None:
    for key in ("checksum_path", "binary_path"):
        try:
            os.unlink(paths[key])
        except OSError:
            pass


def _temp_file_name(parent_dir: str, prefix: str) -> str:
    return os.path.join(parent_dir, f"{prefix}-{os.getpid()}-{secrets.token_hex(6)}")


def _rename_replacing(temp_path: str, target_path: str) -> None:
    try:
        os.replace(temp_path, target_path)
        return
    except OSError:
        if sys.platform != "win32":
            raise
        try:
            os.unlink(target_path)
        except FileNotFoundError:
            pass
        os.replace(temp_path, target_path)


def _write_checksum_record(checksum_path: str, digest: str) -> None:
    parent = os.path.dirname(checksum_path)
    temp_path = _temp_file_name(parent, ".checksum")
    try:
        with open(temp_path, "x", encoding="utf-8") as handle:
            handle.write(f"{digest}\n")
        if sys.platform != "win32":
            os.chmod(temp_path, 0o600)
        _rename_replacing(temp_path, checksum_path)
    except OSError:
        try:
            os.unlink(temp_path)
        except OSError:
            pass
        raise


def _place_verified_binary(
    temp_path: str,
    paths: dict[str, str],
    expected_hash: str,
    target: Target,
) -> str:
    existing_hash = None
    try:
        existing_hash = sha256_file_hex(paths["binary_path"])
    except FileNotFoundError:
        existing_hash = None
    except OSError:
        existing_hash = None

    if existing_hash is not None and checksums_equal(existing_hash, expected_hash):
        try:
            os.unlink(temp_path)
        except OSError:
            pass
    else:
        if sys.platform != "win32" and target.goos != "windows":
            os.chmod(temp_path, 0o755)
        _rename_replacing(temp_path, paths["binary_path"])
    _write_checksum_record(paths["checksum_path"], expected_hash)
    return paths["binary_path"]


def ensure_binary(
    version: str,
    target: Target,
    cache_dir: str,
    *,
    fetch_text: Optional[Callable] = None,
    fetch_binary: Optional[Callable] = None,
    verify_version: Optional[Callable] = None,
    timeout: float = DEFAULT_TIMEOUT_SECONDS,
    platform_name: Optional[str] = None,
) -> dict[str, str]:
    """Return the verified binary path for a release version and target."""
    parse_distribution_version(version)
    target = validate_target(target)
    if (
        not isinstance(cache_dir, str)
        or len(cache_dir) == 0
        or not os.path.isabs(cache_dir)
    ):
        raise WrapperError("cache directory must be an absolute path")

    tag = tag_from_distribution_version(version)
    asset = asset_name(tag, target)
    paths = cache_paths(cache_dir, tag, target)
    verify = verify_version or (
        lambda binary_path: verify_binary_version(
            binary_path, version, platform_name=platform_name
        )
    )

    cached = _inspect_cache(paths)
    if cached == "hit":
        try:
            verify(paths["binary_path"])
            return {
                "binary_path": paths["binary_path"],
                "source": "cache",
                "asset": asset,
            }
        except WrapperError:
            # A checksum-valid cache entry that fails version verification is
            # wrong/corrupt: fail closed, remove the entry so the next run can
            # download a verified binary, and never execute it.
            _remove_cache_entry(paths)
            raise
        except Exception:
            _remove_cache_entry(paths)
            raise WrapperError(
                "cached promptpacket binary failed verification; removed the cache entry, retry to download"
            ) from None
    if cached == "corrupt":
        _remove_cache_entry(paths)

    text_fetcher = fetch_text or default_fetch_text
    binary_fetcher = fetch_binary or default_fetch_binary
    base_url = release_assets_base_url(version)
    try:
        sums_text = text_fetcher(
            f"{base_url}/SHA256SUMS", MAX_SHA256SUMS_BYTES, timeout
        )
    except TransferError as exc:
        raise _map_transfer_error("SHA256SUMS", exc.detail) from None
    expected_hash = checksum_for_asset(sums_text, asset)

    os.makedirs(paths["dir"], mode=0o700, exist_ok=True)
    temp_path = _temp_file_name(paths["dir"], ".download")
    try:
        try:
            actual_hash = binary_fetcher(
                f"{base_url}/{asset}", temp_path, MAX_BINARY_BYTES, timeout
            )
        except TransferError as exc:
            raise _map_transfer_error(asset, exc.detail) from None
        if not checksums_equal(actual_hash, expected_hash):
            raise WrapperError(f"checksum verification failed for {asset}")
        if sys.platform != "win32" and target.goos != "windows":
            os.chmod(temp_path, 0o755)
        verify(temp_path)
        binary_path = _place_verified_binary(temp_path, paths, expected_hash, target)
        return {"binary_path": binary_path, "source": "download", "asset": asset}
    except Exception as exc:
        try:
            os.unlink(temp_path)
        except OSError:
            pass
        if isinstance(exc, WrapperError):
            raise
        raise WrapperError(
            "failed to cache the verified promptpacket release binary"
        ) from None
