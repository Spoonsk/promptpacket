"""Per-user cache for the downloaded release binary.

The cache lives outside the working tree and is keyed by release tag and target
(goos_goarch) so two pinned versions never collide. The layout matches the npm
wrapper cache, so both wrappers can share verified binaries.
PROMPTPACKET_BIN_CACHE_DIR overrides the location and must be an absolute path.
"""

from __future__ import annotations

import os
import sys
from typing import Mapping

from .errors import WrapperError
from .platform import Target, binary_file_name

CACHE_DIR_ENV = "PROMPTPACKET_BIN_CACHE_DIR"


def resolve_cache_dir(
    platform_name: str | None = None,
    env: Mapping[str, str] | None = None,
    homedir: str | None = None,
) -> str:
    """Resolve the per-user binary cache directory."""
    if platform_name is None:
        platform_name = sys.platform
    if env is None:
        env = os.environ
    if homedir is None:
        homedir = os.path.expanduser("~")

    override = env.get(CACHE_DIR_ENV)
    if isinstance(override, str) and len(override) > 0:
        if not os.path.isabs(override):
            raise WrapperError(f"{CACHE_DIR_ENV} must be an absolute path")
        return os.path.abspath(override)

    if platform_name == "win32":
        local_app_data = env.get("LOCALAPPDATA")
        if (
            isinstance(local_app_data, str)
            and len(local_app_data) > 0
            and os.path.isabs(local_app_data)
        ):
            base = local_app_data
        else:
            base = os.path.join(homedir, "AppData", "Local")
        return os.path.join(base, "promptpacket", "bin-cache")
    if platform_name == "darwin":
        return os.path.join(homedir, "Library", "Caches", "promptpacket", "bin-cache")
    xdg_cache_home = env.get("XDG_CACHE_HOME")
    if (
        isinstance(xdg_cache_home, str)
        and len(xdg_cache_home) > 0
        and os.path.isabs(xdg_cache_home)
    ):
        base = xdg_cache_home
    else:
        base = os.path.join(homedir, ".cache")
    return os.path.join(base, "promptpacket", "bin-cache")


def cache_paths(cache_dir: str, tag: str, target: Target) -> dict[str, str]:
    """Return the cache file layout for a release tag and target."""
    directory = os.path.join(cache_dir, tag, f"{target.goos}_{target.goarch}")
    file_name = binary_file_name(target)
    return {
        "dir": directory,
        "binary_path": os.path.join(directory, file_name),
        "checksum_path": os.path.join(directory, f"{file_name}.sha256"),
    }
