"""Version/tag identity helpers shared with the PyPI publish automation.

The release tag is the single source of truth (ADR 0009): release tags are
``vMAJOR.MINOR.PATCH[-PRERELEASE]`` and the package/distribution version is the
tag without its leading ``v``. The Go guardrails in ``internal/version`` are
the authoritative release-tag validator; these helpers mirror the mapping for
the wrapper and the publish script and validate the distribution version
defensively so malformed package versions fail closed.
"""

from __future__ import annotations

import re
from typing import NamedTuple

from .errors import WrapperError

PACKAGE_NAME = "promptpacket"
REPO_OWNER = "Spoonsk"
REPO_NAME = "promptpacket"
GITHUB_REPO = f"{REPO_OWNER}/{REPO_NAME}"

# Placeholder version in the checked-in pyproject.toml and _version.py. The
# publish workflow stamps the exact distribution version (tag minus leading
# "v") at publish time; there is no version-bump commit (ADR 0009). PEP 440
# spelling so local build tools accept the checked-in manifest.
DEV_PACKAGE_VERSION = "0.0.0.dev0"

_NUMERIC_CORE = r"(?:0|[1-9][0-9]*)"
_PRERELEASE_ID = r"[0-9A-Za-z-]+"
_DISTRIBUTION_VERSION_RE = re.compile(
    rf"^({_NUMERIC_CORE})\.({_NUMERIC_CORE})\.({_NUMERIC_CORE})"
    rf"(?:-({_PRERELEASE_ID}(?:\.{_PRERELEASE_ID})*))?$"
)

# PEP 440 accepts a restricted set of pre-release spellings (for example
# ``0.2.0-rc.1`` is canonicalised to ``0.2.0rc1``). PyPI requires PEP 440
# versions, so the publish script maps the common PromptPacket prerelease
# spellings and rejects the rest before uploading.
_PEP440_PRERELEASE_RE = re.compile(
    r"^(alpha|a|beta|b|rc|c|pre|preview)(?:[-.]?([0-9]+))?$",
    re.IGNORECASE,
)
_PEP440_PRERELEASE_LABELS = {
    "alpha": "a",
    "a": "a",
    "beta": "b",
    "b": "b",
    "rc": "rc",
    "c": "rc",
    "pre": "rc",
    "preview": "rc",
}


class DistributionVersion(NamedTuple):
    version: str
    is_prerelease: bool


def parse_distribution_version(version: str) -> DistributionVersion:
    """Validate a strict distribution version (tag minus leading "v")."""
    if not isinstance(version, str) or len(version) == 0:
        raise WrapperError(
            "invalid distribution version: must be a non-empty MAJOR.MINOR.PATCH[-PRERELEASE] string"
        )
    if "+" in version:
        raise WrapperError(
            "invalid distribution version: build metadata (+...) is not supported"
        )
    match = _DISTRIBUTION_VERSION_RE.fullmatch(version)
    if match is None:
        raise WrapperError(
            "invalid distribution version: must be MAJOR.MINOR.PATCH[-PRERELEASE] with no leading zeros"
        )
    prerelease = match.group(4)
    if prerelease is not None:
        for identifier in prerelease.split("."):
            if identifier == "":
                raise WrapperError(
                    "invalid distribution version: prerelease identifiers must be non-empty"
                )
            if (
                identifier.isdigit()
                and len(identifier) > 1
                and identifier[0] == "0"
            ):
                raise WrapperError(
                    "invalid distribution version: numeric prerelease identifiers must not have leading zeros"
                )
    return DistributionVersion(version=version, is_prerelease=prerelease is not None)


def resolve_release_version(package_version: str) -> str:
    """Resolve the package version into the release distribution version.

    Development placeholders fail closed: only published packages carry a
    release version.
    """
    if not isinstance(package_version, str) or len(package_version) == 0:
        raise WrapperError(
            "invalid package version: Python package metadata has no version string"
        )
    if package_version == DEV_PACKAGE_VERSION:
        raise WrapperError(
            f"package version {DEV_PACKAGE_VERSION} is a development placeholder; "
            "run the published promptpacket package whose version matches the release tag"
        )
    parse_distribution_version(package_version)
    return package_version


def tag_from_distribution_version(version: str) -> str:
    """Map a distribution version to its release tag (leading "v")."""
    parse_distribution_version(version)
    return f"v{version}"


def distribution_version_from_tag(tag: str) -> str:
    """Map a strict release tag to its distribution version (tag minus "v")."""
    if not isinstance(tag, str) or not tag.startswith("v"):
        raise WrapperError(
            "invalid release tag: must start with 'v' followed by MAJOR.MINOR.PATCH"
        )
    version = tag[1:]
    parse_distribution_version(version)
    return version


def canonical_pypi_version(version: str) -> str:
    """Return the PEP 440 canonical version for a distribution version.

    Stable versions are unchanged. Pre-release distribution versions such as
    ``0.2.0-rc.1`` map to their PEP 440 spelling (``0.2.0rc1``); spellings
    PyPI/PEP 440 cannot represent fail closed before any build or upload.
    """
    parsed = parse_distribution_version(version)
    if not parsed.is_prerelease:
        return version
    match = _DISTRIBUTION_VERSION_RE.fullmatch(version)
    assert match is not None
    core = f"{match.group(1)}.{match.group(2)}.{match.group(3)}"
    prerelease = match.group(4)
    assert prerelease is not None
    pre_match = _PEP440_PRERELEASE_RE.fullmatch(prerelease)
    if pre_match is None:
        raise WrapperError(
            "distribution version is not PEP 440 compatible for PyPI "
            "(prerelease identifiers are restricted)"
        )
    label = _PEP440_PRERELEASE_LABELS[pre_match.group(1).lower()]
    number = pre_match.group(2)
    normalized_number = str(int(number)) if number is not None else "0"
    return f"{core}{label}{normalized_number}"


def expected_version_line(version: str) -> str:
    """Return the exact line printed by the binary's ``--version``."""
    parse_distribution_version(version)
    return f"{PACKAGE_NAME} v{version}"


def release_assets_base_url(version: str) -> str:
    """Return the GitHub Release asset base URL for a distribution version."""
    tag = tag_from_distribution_version(version)
    return f"https://github.com/{GITHUB_REPO}/releases/download/{tag}"


def read_package_version() -> str:
    """Read the stamped package version installed alongside the wrapper."""
    try:
        from ._version import __version__
    except Exception as exc:  # pragma: no cover - broken package install
        raise WrapperError("could not read Python package version metadata") from exc
    if not isinstance(__version__, str) or len(__version__) == 0:
        raise WrapperError("Python package version metadata has no version string")
    return __version__
