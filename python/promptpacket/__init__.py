"""Thin Python wrapper for the PromptPacket release binary.

The package contains no capture or redaction logic: it resolves, verifies,
caches and executes the matching static Go release binary.
"""

from .versioning import PACKAGE_NAME

__all__ = ["PACKAGE_NAME"]
