"""Platform mapping for the six released binaries.

The release matrix is linux/darwin/windows on amd64/arm64. Anything else fails
closed. Python's ``sys.platform`` and ``platform.machine()`` values are mapped
onto the Go ``GOOS``/``GOARCH`` names used in release asset names.
"""

from __future__ import annotations

import platform as _platform
import re
import sys
from typing import NamedTuple

from .errors import WrapperError

GOOS_BY_PLATFORM = {
    "linux": "linux",
    "darwin": "darwin",
    "win32": "windows",
}

GOARCH_BY_MACHINE = {
    "x86_64": "amd64",
    "amd64": "amd64",
    "x64": "amd64",
    "arm64": "arm64",
    "aarch64": "arm64",
}

VALID_GOOS = frozenset({"linux", "darwin", "windows"})
VALID_GOARCH = frozenset({"amd64", "arm64"})


class Target(NamedTuple):
    goos: str
    goarch: str


def _safe_token(value: object) -> str:
    if isinstance(value, str) and re.fullmatch(r"[A-Za-z0-9_-]{1,32}", value):
        return value
    return "unknown"


def resolve_target(
    platform_name: str | None = None,
    machine: str | None = None,
) -> Target:
    """Map the host platform/architecture onto a release target."""
    if platform_name is None:
        platform_name = sys.platform
    if machine is None:
        machine = _platform.machine()
    goos = GOOS_BY_PLATFORM.get(platform_name)
    if goos is None:
        raise WrapperError(
            f"unsupported platform for promptpacket release binaries: {_safe_token(platform_name)}"
        )
    goarch = GOARCH_BY_MACHINE.get(machine.lower() if isinstance(machine, str) else "")
    if goarch is None:
        raise WrapperError(
            "unsupported architecture for promptpacket release binaries: "
            f"{_safe_token(machine)} on {goos}"
        )
    return Target(goos=goos, goarch=goarch)


def validate_target(target: object) -> Target:
    """Validate a target object before it is used in asset/cache paths."""
    if not isinstance(target, Target):
        try:
            target = Target(goos=getattr(target, "goos"), goarch=getattr(target, "goarch"))
        except Exception as exc:
            raise WrapperError("missing release target for promptpacket binary resolution") from exc
    if target.goos not in VALID_GOOS:
        raise WrapperError(
            f"unsupported platform for promptpacket release binaries: {_safe_token(target.goos)}"
        )
    if target.goarch not in VALID_GOARCH:
        raise WrapperError(
            "unsupported architecture for promptpacket release binaries: "
            f"{_safe_token(target.goarch)} on {target.goos}"
        )
    return target


def asset_name(tag: str, target: Target) -> str:
    """Return the GitHub Release asset basename for a tag and target."""
    suffix = ".exe" if target.goos == "windows" else ""
    return f"promptpacket_{tag}_{target.goos}_{target.goarch}{suffix}"


def binary_file_name(target: Target) -> str:
    """Return the cached binary basename for a target."""
    return "promptpacket.exe" if target.goos == "windows" else "promptpacket"
