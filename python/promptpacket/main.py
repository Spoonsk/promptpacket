"""Wrapper entry point: read the package version, resolve/verify/cache the
matching release binary, then exec it.

The wrapper never captures or redacts prompts; all behaviour lives in the Go
binary (ADR 0001).
"""

from __future__ import annotations

import os
import sys
from typing import Callable, Mapping, Optional

from .binary import ensure_binary, verify_binary_version
from .cache import resolve_cache_dir
from .errors import WrapperError
from .forward import forward
from .platform import resolve_target
from .versioning import read_package_version, resolve_release_version


def run(
    argv: Optional[list[str]] = None,
    *,
    package_version: Optional[str] = None,
    platform_name: Optional[str] = None,
    machine: Optional[str] = None,
    cache_dir: Optional[str] = None,
    env: Optional[Mapping[str, str]] = None,
    homedir: Optional[str] = None,
    fetch_text: Optional[Callable] = None,
    fetch_binary: Optional[Callable] = None,
    verify_version: Optional[Callable] = None,
    timeout: Optional[float] = None,
    popen_impl: Optional[Callable] = None,
    signal_module=None,
) -> int:
    """Run the wrapper and return the child exit code."""
    if argv is None:
        argv = sys.argv[1:]
    if env is None:
        env = os.environ
    version = resolve_release_version(
        package_version if package_version is not None else read_package_version()
    )
    target = resolve_target(platform_name, machine)
    if cache_dir is None:
        cache_dir = resolve_cache_dir(
            platform_name=platform_name, env=env, homedir=homedir
        )

    ensure_kwargs = {}
    if fetch_text is not None:
        ensure_kwargs["fetch_text"] = fetch_text
    if fetch_binary is not None:
        ensure_kwargs["fetch_binary"] = fetch_binary
    if verify_version is not None:
        ensure_kwargs["verify_version"] = verify_version
    if timeout is not None:
        ensure_kwargs["timeout"] = timeout
    if platform_name is not None:
        ensure_kwargs["platform_name"] = platform_name

    result = ensure_binary(version, target, cache_dir, **ensure_kwargs)
    return forward(
        result["binary_path"],
        list(argv),
        popen_impl=popen_impl,
        signal_module=signal_module,
        platform_name=platform_name,
    )
