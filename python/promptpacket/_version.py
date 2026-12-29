"""Development placeholder version, stamped at publish time.

The checked-in value is the development placeholder. The PyPI publish
automation copies the package, stamps the exact release distribution version
(tag minus the leading "v") into this file and pyproject.toml, and builds from
the staging copy; there is no version-bump commit (ADR 0009).
"""

__version__ = "0.0.0.dev0"
