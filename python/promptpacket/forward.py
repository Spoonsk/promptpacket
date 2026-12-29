"""Execute the verified release binary with inherited stdio.

Stdin/stdout/stderr pass straight through, argv is forwarded unchanged,
terminal signals are forwarded to the child, and the child's exit code/signal
status is returned to the caller.
"""

from __future__ import annotations

import signal as _signal
import subprocess
import sys
from typing import Callable, Optional

from .errors import WrapperError


def forward(
    binary_path: str,
    args: list[str],
    *,
    popen_impl: Optional[Callable] = None,
    signal_module=None,
    platform_name: Optional[str] = None,
) -> int:
    """Run the verified binary and return its exit status."""
    popen = popen_impl or subprocess.Popen
    if signal_module is None:
        signal_module = _signal
    if platform_name is None:
        platform_name = sys.platform

    try:
        child = popen([binary_path, *args])
    except OSError:
        raise WrapperError("failed to start the promptpacket release binary") from None
    if child is None:
        raise WrapperError("failed to start the promptpacket release binary")

    signal_names = (
        ["SIGINT", "SIGTERM"]
        if platform_name == "win32"
        else ["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"]
    )
    previous_handlers: dict[object, object] = {}

    def make_handler(signum):
        def handler(_signum, _frame):
            try:
                child.send_signal(signum)
            except (OSError, ValueError):
                # Ignore: the child may already have exited.
                pass

        return handler

    try:
        for name in signal_names:
            signum = getattr(signal_module, name, None)
            if signum is None:
                continue
            previous_handlers[signum] = signal_module.getsignal(signum)
            signal_module.signal(signum, make_handler(signum))
        returncode = child.wait()
    finally:
        for signum, previous in previous_handlers.items():
            try:
                signal_module.signal(signum, previous)
            except (OSError, ValueError):
                pass

    if not isinstance(returncode, int):
        return 1
    if returncode < 0:
        return 128 + (-returncode)
    return returncode
