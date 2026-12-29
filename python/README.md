# promptpacket (pip thin wrapper)

Thin pip wrapper for **PromptPacket** — capture, redact, and review the prompts
behind AI-assisted code.

The package contains no redaction or capture logic. It resolves the matching
static `promptpacket` release binary for your platform (linux, darwin or
windows on amd64 or arm64) at the **exact package version**, verifies it
against the GitHub Release `SHA256SUMS`, caches it outside your working tree,
and executes it with your arguments, standard streams and exit code.

The package version is the release tag without its leading `v` (for example
tag `v0.2.0` is package version `0.2.0`), matching the binary: `promptpacket
--version` prints `promptpacket v0.2.0`. PyPI requires PEP 440 versions, so an
as-published prerelease tag such as `v0.2.0-rc.1` is installed with its PEP 440
spelling (`pip install promptpacket==0.2.0rc1`); the wrapper still requests the
exact `v0.2.0-rc.1` release asset and verifies `promptpacket v0.2.0-rc.1`.

The runtime uses the Python standard library only; it has no third-party
install dependencies and no install scripts.

## Usage

Pin an exact version per repository and upgrade through a reviewed pull
request:

```bash
pip install promptpacket==0.2.0
promptpacket --version   # promptpacket v0.2.0
promptpacket --help
promptpacket init
```

For a prerelease tag (for example `v0.2.0-rc.1`), pin the PEP 440 version:

```bash
pip install promptpacket==0.2.0rc1
promptpacket --version   # promptpacket v0.2.0-rc.1
```

The wrapper works standalone (for example `promptpacket --help`); `init`
ecosystem detection and automatic pin installation are separate follow-up work.

## First run and cache

There are no pip install scripts and nothing is downloaded during
installation. On first use for a version and target, the wrapper:

1. downloads `SHA256SUMS` from
   `https://github.com/Spoonsk/promptpacket/releases/download/<tag>/SHA256SUMS`,
2. downloads the matching `promptpacket_<tag>_<goos>_<goarch>[.exe]` asset,
3. verifies its SHA-256 checksum before caching or executing it, and
4. verifies the binary reports `promptpacket v<version>` before running it.

The verified binary is cached per user, outside the working tree, keyed by
version and target:

| Platform | Default cache directory |
| --- | --- |
| Linux / other POSIX | `$XDG_CACHE_HOME/promptpacket/bin-cache` (or `~/.cache/promptpacket/bin-cache`) |
| macOS | `~/Library/Caches/promptpacket/bin-cache` |
| Windows | `%LOCALAPPDATA%\promptpacket\bin-cache` |

Set `PROMPTPACKET_BIN_CACHE_DIR` to an **absolute** directory to override the
cache location (for example in CI). The directory should be user-private. The
cache layout matches the npm wrapper cache, so both wrappers share verified
binaries per user.

Every run re-verifies the cached binary against its cached checksum and its
`--version` output. A checksum mismatch, malformed `SHA256SUMS`, missing asset
entry, version mismatch or failed download fails closed: the wrapper never
executes an unverified or mismatched binary. Without network access the
wrapper runs the verified cached binary if present and fails clearly if the
cache is empty or corrupt.

## Security notes

- No prompt data, credentials or telemetry are sent by the wrapper. It only
  fetches public release assets from GitHub over HTTPS (requesting a release
  asset reveals the asset name, platform and architecture).
- The release workflow publishes this package with `LICENSE` and this README
  at the exact release version; versions are never overwritten.
- The wrapper forwards arguments, stdin, stdout, stderr, terminal signals and
  the exit code; all PromptPacket behavior lives in the Go binary.

## Links

- Repository: <https://github.com/Spoonsk/promptpacket>
- Release process and verification: [`docs/release-process.md`](https://github.com/Spoonsk/promptpacket/blob/main/docs/release-process.md)
- License: MIT (see `LICENSE`)
