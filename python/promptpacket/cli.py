"""Console script entry point for the thin Python wrapper."""

from __future__ import annotations

import sys
from typing import Optional

from .errors import WrapperError
from .main import run


def main(argv: Optional[list[str]] = None) -> int:
    try:
        return run(argv)
    except WrapperError as exc:
        sys.stderr.write(f"promptpacket python wrapper: {exc}\n")
        return 1
    except KeyboardInterrupt:
        return 130
    except Exception:
        sys.stderr.write("promptpacket python wrapper: unexpected wrapper error (fail closed)\n")
        return 1
