"""Strict SHA256SUMS parsing and SHA-256 helpers.

The release workflow writes sorted ``<sha256>  <asset>`` basename lines
compatible with ``sha256sum -c``. Parsing fails closed on malformed lines,
duplicates, paths or missing assets.
"""

from __future__ import annotations

import hashlib
import hmac
import re

from .errors import WrapperError

HASH_RE = re.compile(r"^[0-9a-fA-F]{64}$")
ASSET_NAME_RE = re.compile(r"^[A-Za-z0-9._-]+$")
_SUMS_LINE_RE = re.compile(r"^([0-9a-fA-F]{64}) {2}([A-Za-z0-9._-]+)$")


def is_sha256_hex(value: object) -> bool:
    return isinstance(value, str) and HASH_RE.fullmatch(value) is not None


def is_safe_asset_name(value: object) -> bool:
    return (
        isinstance(value, str)
        and value not in (".", "..")
        and ASSET_NAME_RE.fullmatch(value) is not None
    )


def parse_sha256_sums(text: object) -> dict[str, str]:
    """Parse SHA256SUMS text into an asset basename -> lowercase hash map."""
    if not isinstance(text, str):
        raise WrapperError("malformed SHA256SUMS: expected text")
    if "\0" in text:
        raise WrapperError("malformed SHA256SUMS: unexpected NUL byte")
    entries: dict[str, str] = {}
    for line in text.splitlines():
        if line == "":
            continue
        match = _SUMS_LINE_RE.fullmatch(line)
        if match is None:
            raise WrapperError('malformed SHA256SUMS: line is not "<sha256>  <asset>"')
        digest = match.group(1).lower()
        name = match.group(2)
        if name in (".", "..") or ASSET_NAME_RE.fullmatch(name) is None:
            raise WrapperError("malformed SHA256SUMS: asset name is not a safe basename")
        if name in entries:
            raise WrapperError(f"malformed SHA256SUMS: duplicate entry for {name}")
        entries[name] = digest
    if not entries:
        raise WrapperError("malformed SHA256SUMS: no entries")
    return entries


def checksum_for_asset(text: str, asset: str) -> str:
    """Return the expected lowercase SHA-256 for a release asset."""
    if not is_safe_asset_name(asset):
        raise WrapperError("invalid release asset name")
    entries = parse_sha256_sums(text)
    expected = entries.get(asset)
    if expected is None:
        raise WrapperError(f"SHA256SUMS has no entry for {asset}")
    return expected


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file_hex(file_path: str) -> str:
    digest = hashlib.sha256()
    with open(file_path, "rb") as handle:
        while True:
            chunk = handle.read(64 * 1024)
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def checksums_equal(left: object, right: object) -> bool:
    if not is_sha256_hex(left) or not is_sha256_hex(right):
        return False
    assert isinstance(left, str) and isinstance(right, str)
    return hmac.compare_digest(left.lower(), right.lower())
