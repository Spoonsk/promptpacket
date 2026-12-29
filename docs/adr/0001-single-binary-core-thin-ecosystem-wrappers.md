# ADR 0001: Single static binary core, thin per-ecosystem wrappers

Status: Accepted (2026-12-24); amended (2026-12-25); amended (2026-12-29)

## Context

PromptPacket must work in repositories of any stack — the primary work
environment includes non-Node repos. Redaction rules are security-critical:
every developer and every CI pipeline must run the exact same redaction
version, upgraded through reviewed pull requests. That ruled out a global
install (version drift between machines) and originally suggested an npm
dev dependency (pinned in the lockfile).

But a TypeScript/Node core would require Node installed in every consuming
repo, including Python, Go, and .NET repos. That defeats the purpose.

## Decision

- The core (capture, redaction, transport, extraction) is a **single static
  binary**, written in Go for easy cross-compilation and no runtime
  dependencies. Git hooks call the binary directly.
- Each ecosystem gets a **thin wrapper that pins a binary version**:
  - Node repos: npm dev dependency (lockfile-pinned).
  - Python repos: pip package (lockfile/requirements-pinned).
  - Everything else: pinned version in repo config, fetched/verified by the
    hook installer.
- `init` is a convenience entry point (`npx promptpacket init` or the
  binary itself): it installs the appropriate wrapper/pin, wires git hooks,
  and writes repo config.
- Capture ships inside the binary behind subcommands/flags, so a repo only
  enables the harness it uses (Copilot, OpenCode, Claude Code). Amended
  2026-12-25: one capture integration with per-harness field mappers behind
  an internal interface, not separate adapters, if the borrowed capture
  layer covers both launch harnesses (see architecture.md).

## Consequences

- Identical redaction behavior everywhere; version upgrades are reviewed PRs
  in each consuming repo regardless of stack.
- Release process must cross-compile and publish binaries (plus npm/pip
  wrappers) per release; CI handles this.
- No Node/Python runtime assumption in consuming repos.
- Go is a new toolchain relative to the maintainer's TypeScript projects;
  accepted because the tool is build-well-then-maintain, not continuously
  feature-developed.

## Amendments

### 2026-12-29 — npm thin wrapper resolution strategy (issue #44)

- The npm wrapper is a **single pure-JS package** (`npm/`, package and bin
  `promptpacket`) with **no install scripts** and no per-platform
  optional-dependency packages. Per-platform optional-dependency packages were
  considered and rejected: they require publishing/coordinating extra packages
  per release, duplicate version-parity bookkeeping across packages and still
  need native platform selection; one package keeps one version/tag source of
  truth and one auditable resolution path.
- **Version parity:** the package version equals the distribution version
  (release tag minus its leading `v`; `v0.2.0` -> `0.2.0`, `v0.2.0-rc.1` ->
  `0.2.0-rc.1`). The wrapper resolves the matching release asset of the
  matching tag and must see `promptpacket v<version>` from the binary before
  running it. The checked-in `npm/package.json` carries the development
  placeholder `0.0.0-dev`; the npm publish automation stamps the release
  distribution version at publish time (no version-bump commit; publish
  boundary in the ADR 0009 amendment).
- **Resolution and verification:** on first use for a version and target
  (linux/darwin/windows x amd64/arm64) the wrapper downloads the matching
  `promptpacket_<tag>_<goos>_<goarch>[.exe]` asset and `SHA256SUMS` from the
  GitHub Release of the matching tag, verifies the SHA-256 checksum before
  caching or executing, and checks the binary's `--version` output. Malformed
  or missing `SHA256SUMS`, checksum mismatch, version mismatch, unsupported
  platform/architecture, download errors and offline-without-cache all fail
  closed; a checksum-valid cache entry that fails version verification is
  removed and fails closed (never executed).
- **Cache outside the working tree:** the verified binary is cached per user,
  keyed by release tag and target, in the OS user cache directory
  (`$XDG_CACHE_HOME/promptpacket/bin-cache` or `~/.cache/promptpacket/bin-cache`
  on Linux/other POSIX, `~/Library/Caches/promptpacket/bin-cache` on macOS,
  `%LOCALAPPDATA%\promptpacket\bin-cache` on Windows). An absolute
  `PROMPTPACKET_BIN_CACHE_DIR` overrides the location (documented for CI).
  Every run re-verifies the cached binary against its cached checksum and its
  `--version` output; offline runs use the verified cache and fail clearly when
  the cache is empty or corrupt. Downloads use an atomic temp file + rename;
  nothing is cached or executed before verification.
- **Thin pass-through:** the wrapper forwards argv unchanged, inherits
  stdin/stdout/stderr, forwards terminal signals (POSIX SIGINT/SIGTERM/SIGHUP/
  SIGQUIT; SIGINT/SIGTERM on Windows) and returns the child exit code/signal
  status. It never reimplements capture, redaction or any PromptPacket logic.
- **`init` follow-up:** the wrapper works standalone and with manual exact
  pins (`npm install --save-dev --save-exact promptpacket@<version>`,
  `npx promptpacket`); `init` ecosystem detection and automatic wrapper/pin
  installation remain follow-up work (not in issue #44). The pip wrapper stays
  issue #45.
- Delivered in issue #44; details in [release-process.md](../release-process.md)
  and [`npm/README.md`](../../npm/README.md); network call site in the ADR 0008
  amendment.

### 2026-12-29 — pip thin wrapper resolution strategy (issue #45)

- The pip wrapper is a **single pure-Python package** (`python/`, package and
  console script `promptpacket`) using only the Python standard library at
  runtime (no third-party install dependencies, no install scripts or
  post-install hooks). Per-platform wheels bundling one binary each and
  install-time downloads were considered and rejected: a stdlib-only runtime
  download mirrors the npm wrapper, keeps one package with one version/tag
  source of truth and one auditable resolution path, and avoids publishing six
  OS-specific wheels per release. The runtime requires Python >= 3.9; the
  publish tooling (stdlib `tomllib`) runs on Python >= 3.11 (CI uses 3.14).
- **Version parity and PEP 440:** the package version is the tag minus its
  leading `v`. The checked-in `python/pyproject.toml` and
  `python/promptpacket/_version.py` carry the development placeholder
  `0.0.0.dev0`; the PyPI publish automation stamps the exact release
  distribution version into a staging copy (no version-bump commit). PyPI
  requires PEP 440 versions: a prerelease tag such as `v0.2.0-rc.1` publishes
  under its PEP 440 canonical spelling (`0.2.0rc1`; install with
  `pip install promptpacket==0.2.0rc1`), while the stamped wrapper still
  requests the exact `v0.2.0-rc.1` release asset and verifies
  `promptpacket v0.2.0-rc.1`. Pre-release spellings PEP 440 cannot represent
  (for example `v0.2.0-foo.1`, `v0.2.0--rc.1`, numeric-only `v0.2.0-1`) fail
  closed before build/upload. Stable versions are exact in both metadata and
  tag.
- **Resolution and verification:** on first use for a version and target
  (linux/darwin/windows x amd64/arm64) the wrapper downloads the matching
  `promptpacket_<tag>_<goos>_<goarch>[.exe]` asset and `SHA256SUMS` from the
  GitHub Release of the matching tag, verifies the SHA-256 checksum before
  caching or executing, and checks the binary's `--version` output. Malformed
  or missing `SHA256SUMS`, checksum mismatch, version mismatch, unsupported
  platform/architecture, download errors and offline-without-cache all fail
  closed; a checksum-valid cache entry that fails version verification is
  removed and fails closed (never executed). Downloads are bounded and atomic.
- **Cache outside the working tree:** same per-user OS cache layout as the npm
  wrapper (`$XDG_CACHE_HOME/promptpacket/bin-cache` or
  `~/.cache/promptpacket/bin-cache`, `~/Library/Caches/promptpacket/bin-cache`,
  `%LOCALAPPDATA%\promptpacket\bin-cache`), keyed by release tag and target,
  with `PROMPTPACKET_BIN_CACHE_DIR` absolute override. Every run re-verifies
  the cached binary against its cached checksum and `--version`; offline runs
  use the verified cache and fail clearly when empty/corrupt. The shared layout
  lets npm and pip wrappers reuse verified binaries per user.
- **Thin pass-through:** forwards argv unchanged, inherits stdin/stdout/stderr,
  forwards terminal signals (POSIX SIGINT/SIGTERM/SIGHUP/SIGQUIT; SIGINT/
  SIGTERM on Windows) and returns the child exit code/signal status. It never
  reimplements capture, redaction or any PromptPacket logic.
- **`init` follow-up:** the wrapper works standalone and with manual exact pins
  (`pip install promptpacket==<version>`); `init` ecosystem detection and
  automatic wrapper/pin installation remain follow-up work (not in issue #45).
- Delivered in issue #45; details in [release-process.md](../release-process.md)
  and [`python/README.md`](../../python/README.md); network call site in the
  ADR 0008 amendment; publish boundary in the ADR 0009 amendment; tests/CI in
  the ADR 0012 amendment.
