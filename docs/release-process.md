# Release process

*Status: **Implemented and live-verified** for raw GitHub Releases and the
release-tag / version guardrails. The tag-triggered workflow
[`.github/workflows/release.yml`](../.github/workflows/release.yml) validates
the tag with the shared Go guardrail (`cmd/release-tag` /
`internal/version`), builds the six static binaries, writes `SHA256SUMS`, and
creates the GitHub Release with auto-generated notes. The npm thin wrapper
package (`npm/`, issue #44) plus its `publish-npm` release-workflow job and the
pip thin wrapper package (`python/`, issue #45) plus its `publish-pypi` job
are **implemented and locally/CI-verified** with synthetic fixtures and
dry-run packaging (no live npm or PyPI publish yet): the npm job publishes
`promptpacket` at the tag-minus-`v` distribution version using the `NPM_TOKEN`
secret or npm trusted publishing (OIDC); the pip job publishes `promptpacket`
at the tag-minus-`v` distribution version (PyPI PEP 440 canonical form for
prerelease spellings) using the `PYPI_API_TOKEN` secret or PyPI trusted
publishing (OIDC, GitHub environment `pypi`). Both skip cleanly/loudly without
credentials and are tested offline on Ubuntu and Windows. The first live npm
publish, npm trusted-publisher UI migration, first live PyPI publish and PyPI
pending-publisher configuration are maintainer-only steps documented below. The
pre-rename **`v0.1.0`** release was cut and live-verified on 2026-12-28;
PromptPacket releases start at **`v0.2.0`** (ADR 0014), and the checklist below
is the procedure for cutting and verifying it. The
[cutting and verifying checklist](#cutting-and-verifying-a-release-checklist)
remains the procedure for future releases. CI
([`.github/workflows/ci.yml`](../.github/workflows/ci.yml)) continues to
build, test and cross-compile artifacts onto workflow runs for PR/branch/tag
pushes. Recorded in
[ADR 0009](adr/0009-product-versioning-and-release-process.md) and its
2026-12-29 amendments; wrapper resolution in the
[ADR 0001](adr/0001-single-binary-core-thin-ecosystem-wrappers.md) 2026-12-29
amendments; the first-run download network call site in the
[ADR 0008](adr/0008-privacy-visibility-and-network-boundary.md) 2026-12-29
amendments; wrapper CI coverage in the
[ADR 0012](adr/0012-testing-and-canary-strategy.md) 2026-12-29 amendments.*

## Versioning

- **One product version** for the Go binary, the npm thin wrapper, the pip
  thin wrapper, the review skill and the config pin. Semver, staying `0.x`
  until the log schema settles (see [architecture.md](architecture.md)
  Distribution). The log schema version stamped on each entry
  ([schema-proposal.md](schema-proposal.md) §6) is a separate, independent
  version: product releases never pick a product version from it or vice
  versa.
- **Pre-1.0 (`0.x`) compatibility policy:** while the product is `0.x`,
  breaking changes bump MINOR (`v0.1.x` -> `v0.2.0`), backward-compatible
  fixes and other non-breaking changes bump PATCH (`v0.2.0` -> `v0.2.1`),
  and MAJOR stays `0` (normal semver major/minor/patch rules apply from
  `1.0.0`).
- **Tag format (strict):** `vMAJOR.MINOR.PATCH[-PRERELEASE]`. The leading
  `v` is required; numeric components are ASCII digits without leading zeros
  (`v0.2.0` yes, `v01.2.3` no). A prerelease suffix is dot-separated
  non-empty `[0-9A-Za-z-]` identifiers per SemVer 2.0 (hyphens are allowed
  anywhere in an identifier, so `v0.2.0--rc.1`, `v0.2.0-rc-1` and
  `v0.2.0-rc--1` are valid); numeric-only identifiers must not have leading
  zeros (`v0.2.0-rc.1` yes, `v0.2.0-rc.01` and `v0.2.0-01` no); empty
  identifiers or dot-separated parts (for example `v0.2.0-rc..1` or
  `v0.2.0-rc.`) are invalid. **Build
  metadata (`+...`) is unsupported and rejected** in release tags, the
  binary version and distribution versions (`v1.2.3+build` fails validation).
- **Tag is the source of truth:** a release is a git tag pushed from `main`;
  there is no version-bump commit and no `CHANGELOG.md`. The version is
  injected at build time via `internal/version.Version`. The shared Go
  guardrails in `internal/version` validate release tags, product versions
  (`dev` for source builds or a strict release tag) and distribution-version
  mapping; the release workflow calls `go run ./cmd/release-tag "$TAG"`
  before any build or publish, and `init` / `--version` reject malformed
  injected version values.
- **Prerelease handling:** a tag with a prerelease suffix (for example
  `v0.2.0-rc.1`) passes the same tag validation and publishes a GitHub
  prerelease (`--prerelease`); stable tags (no suffix) are published as full
  releases, never prerelease.
- **Tag vs distribution version:** the release tag keeps its leading `v` for
  git, release pages, asset names and the binary (`promptpacket --version`
  prints `promptpacket v0.2.0`; source builds print `promptpacket dev`).
  Wrapper/package/distribution versions are the tag minus `v`:
  `v0.2.0` -> `0.2.0`, `v0.2.0-rc.1` -> `0.2.0-rc.1`. npm (`promptpacket`
  package, #44), pip (`promptpacket` package, #45) and repo pins
  (`.promptpacket.json` `version`) use this distribution version and must
  stay in parity with the matching release tag and binary. The checked-in
  `npm/package.json`, `python/pyproject.toml` and
  `python/promptpacket/_version.py` carry the development placeholder
  (`0.0.0-dev` for npm, `0.0.0.dev0` for pip); the publish jobs stamp the exact
  release distribution version at publish time, so there is still no
  version-bump commit. PyPI requires PEP 440 versions: a prerelease tag such as
  `v0.2.0-rc.1` is published on PyPI under the canonical spelling `0.2.0rc1`
  (`pip install promptpacket==0.2.0rc1`) while the stamped wrapper still
  requests the exact `v0.2.0-rc.1` release asset and verifies
  `promptpacket v0.2.0-rc.1`; prerelease tags whose spelling PEP 440 cannot
  represent fail closed before PyPI build/upload (see
  [pip publish automation](#pypi-publish-automation-issue-45)).
- Users pin exact versions per repo and upgrade through reviewed pull
  requests.
- **Changelog is the GitHub release notes.** No `CHANGELOG.md`. The pre-rename
  `v0.1.0` release was published 2026-12-28; the first PromptPacket release
  is **`v0.2.0`**.

## Version injection

`internal/version.Version` is the single product version variable. Source
builds default to `dev`; release builds inject the tag:

```bash
go build -trimpath \
  -ldflags "-s -w -X github.com/Spoonsk/promptpacket/internal/version.Version=v0.2.0" \
  -o promptpacket ./cmd/promptpacket
```

`promptpacket --version` prints `promptpacket v0.2.0`. The release
workflow injects the pushed tag with the same flags. Both `--version` and
`init` validate the injected product version with the shared guardrail: `dev`
is accepted for source builds and a strict release tag is accepted for
releases; any other value (for example `1.2.3`, `v01.2.3` or
`v0.2.0+build`) fails instead of printing or stamping it into the review
skill.

## Release artifacts

Each release produces static (`CGO_ENABLED=0`) binaries for the full matrix —
linux, darwin and windows on amd64 and arm64 — built with `-trimpath` and
`-ldflags "-s -w -X github.com/Spoonsk/promptpacket/internal/version.Version=<tag>"`:

- `promptpacket_<version>_<goos>_<goarch>[.exe]` (the tag including `v`,
  e.g. `promptpacket_v0.2.0_linux_amd64` and
  `promptpacket_v0.2.0_windows_amd64.exe`)
- `SHA256SUMS` covering every binary (one `<sha256>  <asset>` line per binary,
  basenames without paths, sorted, `sha256sum -c SHA256SUMS` compatible; used
  by the config-pin installer and wrappers to verify downloads).

[`.github/workflows/release.yml`](../.github/workflows/release.yml) builds all
six binaries in one job, smoke-tests the host-runnable linux/amd64 binary
(`--version` prints `promptpacket <tag>` and `--help` exits 0), asserts six
binaries were produced, writes and verifies `SHA256SUMS`, and attaches the six
binaries plus `SHA256SUMS` to the GitHub Release. CI's `cross-compile` job
independently builds the same matrix for workflow-run artifacts (`dev` on
branches, the tag when a tag is pushed); it does not publish a release.

## Release workflow

- **Trigger:** `push` of `v*` tags, or manual `workflow_dispatch` with an
  explicit strict `tag` input (for re-running release/publish for an existing
  tag). No pull requests, branches or non-`v` tags. For either trigger the
  workflow checks out the tag (`inputs.tag || github.ref`), confirms a tag ref
  (`inputs.tag != ''` maps to `tag`, otherwise `github.ref_type` must be
  `tag`), and runs `go run ./cmd/release-tag "$TAG"` (the shared
  `internal/version` guardrail) before any build or publish; tags that are not
  strict `vMAJOR.MINOR.PATCH[-PRERELEASE]` (for example leading zeros,
  malformed prerelease identifiers or `+` build metadata) fail the run and
  publish nothing. The workflow has no separate shell tag regex, so the Go
  guardrail is the single source of truth.
- **Permissions:** top-level `permissions: contents: read`; the `release` job
  alone has `permissions: contents: write`. The built-in `GITHUB_TOKEN` is
  passed to `gh` as `GH_TOKEN` with `GH_REPO` set explicitly; no third-party
  release action and no PAT or other persistent release secret is used. The
  separate `publish-npm` and `publish-pypi` jobs have
  `permissions: contents: read` and `id-token: write` (OIDC trusted publishing
  only); `publish-pypi` also uses GitHub environment `pypi`. Both receive
  their fallback publish tokens only via env (see
  [npm publish automation](#npm-publish-automation-issue-44) and
  [PyPI publish automation](#pypi-publish-automation-issue-45)).
- **Publish:** the built-in `gh` CLI creates the release for the tag with
  title = tag, `--generate-notes` (GitHub release notes are the changelog),
  `--verify-tag`, and `--prerelease` for prerelease tags such as
  `v0.2.0-rc.1`, attaching all six binaries and `SHA256SUMS`.
- **npm publish:** the `publish-npm` job (`needs: release`, same-repo guard
  `Spoonsk/promptpacket`) runs after the GitHub Release is published, validates
  the tag again with the shared Go guardrail, runs the npm wrapper tests, and
  publishes the `promptpacket` npm package at the same distribution version
  (see [npm publish automation](#npm-publish-automation-issue-44)). It is
  skipped cleanly/loudly (exit 0) when no credential is configured.
- **pip publish:** the `publish-pypi` job (`needs: release`, same-repo guard
  `Spoonsk/promptpacket`, GitHub environment `pypi`) runs after the GitHub
  Release is published, validates the tag again with the shared Go guardrail,
  runs the pip wrapper tests, and publishes the `promptpacket` Python package
  at the same distribution version (see
  [PyPI publish automation](#pypi-publish-automation-issue-45)). It skips
  cleanly/loudly (exit 0) when no credential is configured.
- **Idempotent re-run:** if a release for the tag already exists, the workflow
  uploads the assets to it with `gh release upload --clobber` rather than
  failing; after create/upload it verifies the release carries exactly the
  expected seven assets (six binaries + `SHA256SUMS`). The `publish-npm` and
  `publish-pypi` jobs verify existing package version parity and skip without
  overwriting, so an idempotent rerun of an already-published tag stays green.
- **Prerequisites / settings:** GitHub Actions enabled and repository or
  organization workflow permissions allowing `contents: write` for the
  built-in `GITHUB_TOKEN` (the job requests it explicitly). If repository
  release immutability is enabled, published release assets cannot be
  replaced, so leave it off while `--clobber` re-runs are needed (or treat a
  published release as final).

## npm thin wrapper

The thin npm package lives under [`npm/`](../npm/package.json) (issue #44). It
is named `promptpacket`, exposes the `promptpacket` bin, is pure JavaScript
with **no npm install scripts**, and carries no capture or redaction logic:
it only resolves, verifies, caches and execs the matching Go release binary
(recorded in the ADR 0001 2026-12-29 amendment; first-run network call site in
the ADR 0008 2026-12-29 amendment).

- **Version parity:** package version equals the distribution version (release
  tag minus leading `v`, e.g. `v0.2.0` -> `0.2.0`, `v0.2.0-rc.1` ->
  `0.2.0-rc.1`). Running the wrapper reports the matching binary version
  (`promptpacket v0.2.0`); a version mismatch fails closed.
- **Resolution and verification:** on first use for a version and target
  (linux/darwin/windows x amd64/arm64), the wrapper downloads the matching
  `promptpacket_<tag>_<goos>_<goarch>[.exe]` asset and `SHA256SUMS` from the
  GitHub Release of the matching tag
  (`https://github.com/Spoonsk/promptpacket/releases/download/<tag>/`),
  verifies the SHA-256 checksum before caching or executing, and verifies the
  binary prints `promptpacket v<version>` before exec. Malformed/missing
  `SHA256SUMS`, checksum mismatch, version mismatch, unsupported
  platform/architecture, download failure and offline-without-cache all fail
  closed. A checksum-valid cache entry that fails version verification is
  removed and fails closed (never executed).
- **Cache:** verified binaries are cached per user outside the working tree,
  keyed by tag and target: `$XDG_CACHE_HOME/promptpacket/bin-cache` (or
  `~/.cache/promptpacket/bin-cache`) on Linux/other POSIX,
  `~/Library/Caches/promptpacket/bin-cache` on macOS,
  `%LOCALAPPDATA%\promptpacket\bin-cache` on Windows. Setting
  `PROMPTPACKET_BIN_CACHE_DIR` to an absolute directory overrides the location
  (for example in CI). Every run re-verifies the cached binary against its
  cached checksum and `--version` output; offline runs use the verified cache
  and fail when the cache is empty/corrupt. Downloads use an atomic temp file
  + rename.
- **Pass-through:** forwards argv unchanged, inherits stdin/stdout/stderr,
  forwards terminal signals (POSIX SIGINT/SIGTERM/SIGHUP/SIGQUIT; SIGINT/
  SIGTERM on Windows) and returns the child exit code/signal status.
- **Usage in Node repos (exact dev dependency pin):**
  ```bash
  npm install --save-dev --save-exact promptpacket@0.2.0
  npx promptpacket --version   # promptpacket v0.2.0
  npx promptpacket init
  ```
  Upgrade by changing the exact version pin in a reviewed pull request; never
  a global install or floating range. The wrapper works standalone before
  `init` wiring; `init` ecosystem detection and automatic pin installation
  remain follow-up work. The package-facing notes are in
  [`npm/README.md`](../npm/README.md).
- **Publish automation:** `npm/scripts/publish.mjs` (called by the release
  workflow) stages and packs the package with `README.md` and `LICENSE`
  (`npm/LICENSE` must match the repository `LICENSE`), stamps the release
  version, and publishes; local/CI checks use
  `node npm/scripts/publish.mjs --tag v0.2.0 --check-only` (no registry call,
  no credentials) and `npm pack --dry-run` in `npm/`.

## npm publish automation (issue #44)

The `publish-npm` job in [`.github/workflows/release.yml`](../.github/workflows/release.yml)
publishes `promptpacket` at the release distribution version. Recorded in the
ADR 0009 2026-12-29 amendment.

- **Triggers:** tag push `v*` (after the GitHub Release job succeeds) and
  manual `workflow_dispatch` with the `tag` input. Never pull requests; never
  forks (`if: github.repository == 'Spoonsk/promptpacket'`). CI
  (`.github/workflows/ci.yml`) only runs offline wrapper tests and dry-run
  packaging and never references secrets or publishes.
- **Credentials (env only; never printed):**
  - `NPM_TOKEN` repository secret: maintainer granular npm token
    (read/write/publish, all packages, ~390-day expiry). Passed only as env to
    `npm/scripts/publish.mjs`; the script writes a mode-0600 temporary npm
    `--userconfig` containing only the `${NODE_AUTH_TOKEN}` placeholder,
    supplies the token via child env only (never argv), and redacts it from
    captured npm output/errors.
  - Trusted publishing (OIDC): repository variable
    `NPM_TRUSTED_PUBLISHING=true` switches the job to npm trusted publishing
    (no token env; job requests `id-token: write`; requires Node >= 22.14 and
    npm CLI >= 11.5.1, checked by the script; publishes with `--provenance`).
  - With neither configured, the job logs
    `NPM PUBLISH SKIPPED: NPM_TOKEN is not configured and NPM_TRUSTED_PUBLISHING is not 'true' ...`
    and exits 0 without publishing.
- **Version and contents:** the script stages a copy of `npm/`, stamps
  `package.json` version to the distribution version (checked-in
  `npm/package.json` uses the `0.0.0-dev` placeholder; no version-bump commit),
  verifies `npm pack --dry-run --json` contains exactly the package files
  including `README.md` and `LICENSE`, and rejects manifest name/bin/license/
  private drift or a mismatched non-placeholder source version.
- **Existing-version guard:** before staging the script runs
  `npm view promptpacket@<version> version --json`; if the exact version is
  already published it verifies parity and skips without overwriting (exit 0),
  keeping idempotent tag reruns green. A parity mismatch or registry query
  failure fails closed. Versions are never overwritten.
- **Dist-tags:** stable versions publish under `latest`; prerelease versions
  (for example `0.2.0-rc.1`) publish under `next`.
- **Local checks (no publish, no credentials):**
  ```bash
  node npm/scripts/publish.mjs --tag v0.2.0 --check-only
  (cd npm && node --test && npm pack --dry-run)
  ```
- **Maintainer setup and trusted-publishing migration (maintainer-only live
  steps; not run in the issue #44 PR):**
  1. The npm account exists and the granular token (read/write/publish, all
     packages, ~390-day expiry) is stored as the repository secret
     `NPM_TOKEN` (already configured). Never print or commit tokens; the token
     lives only in the GitHub secret and at use time in the job env.
  2. Cut and verify the release tag (for example `v0.2.0` per the checklist
     below). The release workflow publishes the GitHub Release, then
     `publish-npm` publishes `promptpacket@0.2.0` with `NPM_TOKEN`; watch the
     `publish-npm` job and confirm its log ends with
     `Published promptpacket@0.2.0 (dist-tag latest, auth NPM_TOKEN)` (no
     token appears in the log). Verify the registry metadata and wrapper (see
     [Verify the npm package](#verify-the-npm-package)).
  3. After the package exists on npm, configure the trusted publisher in the
     package's npmjs settings: owner `Spoonsk`, repository `promptpacket`,
     workflow filename `release.yml` (add an environment only if the workflow
     and trusted-publisher config both use the same one). Save.
  4. Set the repository variable `NPM_TRUSTED_PUBLISHING` to `true` (Actions
     variables, not a secret). The OIDC path takes precedence over any token
     env; keep `NPM_TOKEN` during verification as a fallback (unsetting the
     variable falls back to token publish).
  5. Verify an OIDC publish on an unpublished version: cut the next release
     tag (for example `v0.2.1`) or a prerelease tag (for example
     `v0.2.0-rc.1`), watch `publish-npm`, and confirm the log says
     `auth trusted publishing` and that npm shows a provenance attestation for
     the version. Do not re-publish an existing version to test OIDC (the
     existing-version guard skips it).
  6. After OIDC is verified, delete the `NPM_TOKEN` repository secret and
     revoke/delete the granular token in npmjs. Leave
     `NPM_TRUSTED_PUBLISHING=true` so future tag releases publish via OIDC.
     Record the token rotation/expiry reminder (~390 days) if the token path is
     ever used again.
- **Failure handling:** a registry query failure, existing-version parity
  mismatch, packed-file mismatch, missing npm CLI/Node minimum for OIDC, or
  failed `npm publish` fails the `publish-npm` job with a value-free error
  (token redacted); no token is printed. Re-run the job with
  `workflow_dispatch` on the tag after fixing the cause; a missing credential
  skips instead of failing.

## pip thin wrapper

The thin pip package lives under [`python/`](../python/pyproject.toml) (issue
#45). It is named `promptpacket`, exposes the `promptpacket` console script, is
pure Python with **no third-party runtime dependencies** and **no pip install
scripts** or post-install hooks, and carries no capture or redaction logic: it
only resolves, verifies, caches and execs the matching Go release binary
(recorded in the ADR 0001 2026-12-29 pip amendment; first-run network call site
in the ADR 0008 2026-12-29 pip amendment). The runtime supports Python >= 3.9;
the publish tooling runs on Python >= 3.11 (stdlib `tomllib`; CI uses 3.14).

- **Version parity:** package version equals the distribution version (release
  tag minus leading `v`, e.g. `v0.2.0` -> `0.2.0`). Running the wrapper reports
  the matching binary version (`promptpacket v0.2.0`); a version mismatch fails
  closed. The checked-in `python/pyproject.toml` and
  `python/promptpacket/_version.py` carry the development placeholder
  `0.0.0.dev0`; the PyPI publish script stamps the exact release version into a
  staging copy (no version-bump commit). PyPI requires PEP 440 versions: a
  prerelease tag such as `v0.2.0-rc.1` is published as `0.2.0rc1` (installed
  with `pip install promptpacket==0.2.0rc1`), while the stamped wrapper still
  requests the exact `v0.2.0-rc.1` release asset and verifies
  `promptpacket v0.2.0-rc.1`. Prerelease spellings PEP 440 cannot represent
  (for example `v0.2.0-foo.1` or `v0.2.0--rc.1`) fail closed before build and
  upload.
- **Resolution and verification:** on first use for a version and target
  (linux/darwin/windows x amd64/arm64), the wrapper downloads the matching
  `promptpacket_<tag>_<goos>_<goarch>[.exe]` asset and `SHA256SUMS` from the
  GitHub Release of the matching tag
  (`https://github.com/Spoonsk/promptpacket/releases/download/<tag>/`),
  verifies the SHA-256 checksum before caching or executing, and verifies the
  binary prints `promptpacket v<version>` before exec. Malformed/missing
  `SHA256SUMS`, checksum mismatch, version mismatch, unsupported
  platform/architecture, download failure and offline-without-cache all fail
  closed. A checksum-valid cache entry that fails version verification is
  removed and fails closed (never executed).
- **Cache:** verified binaries are cached per user outside the working tree,
  keyed by tag and target, using the same shared layout as the npm wrapper:
  `$XDG_CACHE_HOME/promptpacket/bin-cache` (or
  `~/.cache/promptpacket/bin-cache`) on Linux/other POSIX,
  `~/Library/Caches/promptpacket/bin-cache` on macOS,
  `%LOCALAPPDATA%\promptpacket\bin-cache` on Windows. Setting
  `PROMPTPACKET_BIN_CACHE_DIR` to an absolute directory overrides the location
  (for example in CI). Every run re-verifies the cached binary against its
  cached checksum and `--version` output; offline runs use the verified cache
  and fail when the cache is empty/corrupt. Downloads use an atomic temp file +
  rename (the npm and pip wrappers can share verified binaries per user).
- **Pass-through:** forwards argv unchanged, inherits stdin/stdout/stderr,
  forwards terminal signals (POSIX SIGINT/SIGTERM/SIGHUP/SIGQUIT; SIGINT/
  SIGTERM on Windows) and returns the child exit code/signal status.
- **Usage in Python repos (exact requirement pin):**
  ```bash
  pip install promptpacket==0.2.0
  promptpacket --version   # promptpacket v0.2.0
  promptpacket --help
  promptpacket init
  ```
  For a prerelease tag (for example `v0.2.0-rc.1`), pin the PEP 440 version
  (`pip install promptpacket==0.2.0rc1`, reporting
  `promptpacket v0.2.0-rc.1`). Upgrade by changing the exact version pin in a
  reviewed pull request; never a global install or floating range. The wrapper
  works standalone before `init` wiring; `init` ecosystem detection and
  automatic pin installation remain follow-up work. The package-facing notes
  are in [`python/README.md`](../python/README.md).
- **Publish automation:** `python/scripts/publish.py` (called by the release
  workflow) stages the package, stamps the release version, builds sdist and
  wheel with `python -m build`, verifies archive contents/metadata and runs
  `twine check`, then uploads; local/CI checks use
  `python python/scripts/publish.py --tag v0.2.0 --check-only` (no PyPI call,
  no credentials) and `python -m unittest discover -s tests` in `python/`
  (install `build`/`twine` for the build check).

## PyPI publish automation (issue #45)

The `publish-pypi` job in [`.github/workflows/release.yml`](../.github/workflows/release.yml)
publishes `promptpacket` at the release distribution version. Recorded in the
ADR 0009 2026-12-29 PyPI amendment.

- **Triggers:** tag push `v*` (after the GitHub Release job succeeds) and
  manual `workflow_dispatch` with the `tag` input. Never pull requests; never
  forks (`if: github.repository == 'Spoonsk/promptpacket'`), and the job
  carries GitHub environment `pypi`. CI (`.github/workflows/ci.yml`) only runs
  offline wrapper tests and `--check-only` packaging/build, and never
  references secrets or publishes.
- **Credentials (env only; never printed):**
  - **Trusted publishing (OIDC, preferred):** the job requests
    `permissions: id-token: write` and uses environment `pypi`. Set repository
    variable `PYPI_TRUSTED_PUBLISHING=true` (Actions variables, not a secret).
    The publish script obtains the GitHub Actions OIDC token
    (`ACTIONS_ID_TOKEN_REQUEST_URL`/`ACTIONS_ID_TOKEN_REQUEST_TOKEN`, audience
    `pypi`) and exchanges it at PyPI's documented `_/oidc/mint-token` endpoint
    for a short-lived API token, which it passes to `twine upload` via child
    env only (`TWINE_USERNAME=__token__`, `TWINE_PASSWORD`). All request/OIDC/
    minted tokens are redacted from captured output and errors and are never
    logged. When `PYPI_TRUSTED_PUBLISHING=true`, the OIDC path takes precedence
    over any `PYPI_API_TOKEN` env.
  - **Fallback narrow secret:** `PYPI_API_TOKEN` repository secret (or an
    environment secret on `pypi`): a PyPI API token scoped as narrowly as
    PyPI allows (account-scoped only if trusted publishing cannot cover the
    first publish; narrow/scope it to the project once the project exists,
    and rotate/delete it after trusted publishing is verified). The workflow
    passes it only as env to `python/scripts/publish.py`; the script supplies
    it to `twine upload` via child env only (never argv) and redacts it from
    captured output/errors.
  - With neither configured, the job logs
    `PYPI PUBLISH SKIPPED: PYPI_API_TOKEN is not configured and PYPI_TRUSTED_PUBLISHING is not 'true'; promptpacket==<version> was not published.`
    and exits 0 without building or publishing.
- **Version and contents:** the script stages a copy of `python/`, stamps
  `pyproject.toml` and `promptpacket/_version.py` to the distribution version
  (checked-in placeholder `0.0.0.dev0`; no version-bump commit), builds sdist
  and wheel with `python -m build`, verifies the archives contain `LICENSE`,
  `README.md` (wheel metadata description), `pyproject.toml`, wrapper modules,
  the stamped version, the `promptpacket` console entry point and no
  tests/scripts/compiled files, runs `twine check`, and rejects
  name/version/license/dependencies/script drift or a mismatched
  non-placeholder source version. Prerelease versions use their PEP 440
  canonical spelling in distribution filenames and metadata.
- **Existing-version guard:** before staging the script queries PyPI
  `/pypi/promptpacket/<version>/json` (PEP 440 canonical version); if the exact
  version is already published it verifies reported version parity and skips
  without overwriting (exit 0), keeping idempotent tag reruns green. A parity
  mismatch, malformed response or query failure fails closed. Versions are
  never overwritten.
- **Local checks (no publish, no credentials):**
  ```bash
  python python/scripts/publish.py --tag v0.2.0 --check-only
  (cd python && python -m unittest discover -s tests -v)
  ```
  The check-only mode needs `python -m pip install build twine` installed (CI
  installs them); it builds and `twine check`s the staged sdist/wheel and makes
  no PyPI call. Publish tooling needs Python >= 3.11 (`tomllib`).
- **Maintainer setup and trusted-publishing migration (maintainer-only live
  steps; not run in the issue #45 PR):**
  1. Maintainer PyPI setup recorded in issue #45 (Spoonsk, 2026-12-29): PyPI
     account created, email verified, 2FA enabled, GitHub account connected to
     PyPI. No live PyPI publish is performed by the issue #45 PR.
  2. **Preferred first publish (pending trusted publisher):** in PyPI's
     publishing settings add a pending trusted publisher for project
     `promptpacket` with GitHub owner `Spoonsk`, repository `promptpacket`,
     workflow filename `release.yml` and environment name `pypi`. Set
     repository variable `PYPI_TRUSTED_PUBLISHING=true`. Cut and verify the
     release tag (for example `v0.2.0` per the checklist below); the release
     workflow publishes the GitHub Release, then `publish-pypi` publishes
     `promptpacket==0.2.0`. Confirm the job log ends with
     `Published promptpacket==0.2.0 (auth trusted publishing).` and that no
     token appears; verify PyPI metadata and wrapper per
     [Verify the PyPI package](#verify-the-pypi-package).
  3. **Fallback token path (only if trusted publishing cannot cover the first
     publish):** create an account-scoped PyPI API token (2FA required), store
     it as repository secret `PYPI_API_TOKEN` (or the `pypi` environment
     secret). Leave `PYPI_TRUSTED_PUBLISHING` unset/false and cut the release
     tag; confirm the job log ends with
     `Published promptpacket==0.2.0 (auth PYPI_API_TOKEN).` with no token
     logged. Then configure the pending/trusted publisher above, verify a
     trusted-publishing publish on a new version, narrow/rotate or revoke the
     token and delete the `PYPI_API_TOKEN` secret. Never print or commit tokens;
     the secret lives only in GitHub and at use time in the job env.
  4. Record the live first-publish/pending-publisher/OIDC verification evidence
     in the release record or issue.
- **Failure handling:** a PyPI query failure, existing-version parity mismatch,
  build/twine failure, artifact-content mismatch, OIDC exchange/mint failure or
  failed `twine upload` fails the `publish-pypi` job with a value-free error
  (tokens redacted); no token is printed. Re-run the job with
  `workflow_dispatch` on the tag after fixing the cause; a missing credential
  skips instead of failing.

## Release steps

1. Confirm `main` is green and the release notes material is ready (the
   changelog is auto-generated GitHub release notes; no `CHANGELOG.md`).
2. Pick the next version under the `0.x` policy above (`v0.2.0` is the first
   post-rename release; `v0.1.0` predates the rename and is incompatible); tag `main`:
   `git tag -a v0.2.0 -m "v0.2.0"` and push the tag:
   `git push origin v0.2.0`.
3. The tag push triggers `.github/workflows/release.yml`: it validates the
   tag, builds all six static binaries with the tag injected, smoke-tests
   linux/amd64, writes and verifies `SHA256SUMS`, and creates the GitHub
   Release for the tag with auto-generated release notes (the changelog) and
   the six binaries + `SHA256SUMS` attached. Re-running the workflow for the
   same tag re-uploads the assets with `--clobber` instead of failing.
4. Install from the release: raw-binary download, `SHA256SUMS` verification
   and `PATH` placement instructions for Linux, macOS and Windows PowerShell
   are in [Installing a release binary](../README.md#installing-a-release-binary).
5. **npm thin wrapper** (issue #44, implemented): the `publish-npm` job in
   `.github/workflows/release.yml` publishes `promptpacket` at the same
   distribution version (without the `v` prefix, e.g. `0.2.0`) with the
   `promptpacket` bin, `README.md` and `LICENSE`, using `NPM_TOKEN` or trusted
   publishing; without credentials it logs `NPM PUBLISH SKIPPED` and exits 0.
   The wrapper is a single pure-JS package with no install scripts; it
   downloads the matching release binary on first run, verifies `SHA256SUMS`
   and `--version`, caches per user and execs it, never reimplementing
   redaction. Consumed as an exact dev dependency. See
   [npm thin wrapper](#npm-thin-wrapper) and
   [npm publish automation](#npm-publish-automation-issue-44).
6. **pip thin package** (issue #45, implemented): the `publish-pypi` job in
   `.github/workflows/release.yml` publishes `promptpacket` at the same
   distribution version (without the `v` prefix; prerelease tags use PyPI's
   PEP 440 canonical spelling such as `0.2.0rc1`) with the `promptpacket`
   console script, `README.md` and `LICENSE`, using `PYPI_API_TOKEN` or PyPI
   trusted publishing (OIDC, environment `pypi`); without credentials it logs
   `PYPI PUBLISH SKIPPED` and exits 0. The wrapper is a single pure-Python
   package (stdlib-only runtime, no install scripts); it downloads the matching
   release binary on first run, verifies `SHA256SUMS` and `--version`, caches
   per user and execs it, never reimplementing redaction. Consumed as an exact
   requirement pin (`pip install promptpacket==<version>`). See
   [pip thin wrapper](#pip-thin-wrapper) and
   [PyPI publish automation](#pypi-publish-automation-issue-45).
7. **Config pin / skill:** no separate publish. Non-Node/non-Python repos pin
   the version in `.promptpacket.json`; the hook installer fetches and
   verifies the matching release binary. The review skill ships inside the
   binary at the same version and `init` installs it at that version (see
   [init-design.md](init-design.md)).
8. **Verify:** on each OS run `promptpacket --version` and confirm the
   version matches the tag; smoke-test `--help`, the npm and PyPI package
   metadata and `npx promptpacket --version` / `promptpacket --version` from
   installed wrappers (below), and an install through each wrapper on a scratch
   repo.

Exact copy-pasteable commands for cutting and verifying the live release are
in [Cutting and verifying a release (checklist)](#cutting-and-verifying-a-release-checklist)
below.

## Cutting and verifying a release (checklist)

*This checklist was run for the pre-rename `v0.1.0` release on 2026-12-28 and
remains the procedure for post-rename releases starting at `v0.2.0`. It applies with
`.github/workflows/release.yml` on the default branch (`main`): GitHub Actions
only discovers and lists workflows present on the default branch. The
prerelease tag path below has not yet been run live (it is covered by local
verification only).*

Replace `v0.2.0` below with the release tag being cut (`vMAJOR.MINOR.PATCH`,
optionally a prerelease suffix such as `v0.2.0-rc.1`). Run from a clean
checkout of `main`.

### Preflight

```bash
git switch main
git pull --ff-only
git status --short    # expect no output: clean working tree
git rev-parse HEAD    # note this SHA: the commit being released
git ls-remote --tags origin "refs/tags/v0.2.0"   # expect no output: the tag being cut is not pushed yet
gh run list --repo Spoonsk/promptpacket --workflow ci.yml --commit "$(git rev-parse HEAD)" --limit 1
```

Confirm the CI run shown is for that `HEAD` SHA with status `completed` and
conclusion `success` (wait with `gh run watch <run-id> --repo
Spoonsk/promptpacket --exit-status`, or fix CI first). No version-bump
commit is needed: the tag is the release and the version is injected at build
time.

### Tag and push

```bash
git tag -a v0.2.0 -m "v0.2.0"
git push origin v0.2.0
```

The tag push triggers `.github/workflows/release.yml` only (PR/branch pushes
do not run it). Tags rejected by the shared Go guardrail (`cmd/release-tag` /
`internal/version`) fail validation before anything is built or published.

### Watch the release workflow

List the latest release-workflow run (wait a few seconds after the push if it
has not appeared yet):

```bash
gh run list --repo Spoonsk/promptpacket --workflow release.yml --limit 1
```

Watch it to completion and fail on a non-zero exit (`<run-id>` is the
`databaseId` shown by the list command, or capture it in the shell):

```bash
# bash
RUN_ID="$(gh run list --repo Spoonsk/promptpacket --workflow release.yml --limit 1 --json databaseId --jq '.[0].databaseId')"
gh run watch "$RUN_ID" --repo Spoonsk/promptpacket --exit-status
```

```powershell
# PowerShell
$RunId = gh run list --repo Spoonsk/promptpacket --workflow release.yml --limit 1 --json databaseId --jq '.[0].databaseId'
gh run watch $RunId --repo Spoonsk/promptpacket --exit-status
```

A successful run ends with `Published release <tag> with 6 binaries and
SHA256SUMS (7 assets)`. The same run also includes the `publish-npm` job
(`Publish npm wrapper`); with `NPM_TOKEN` configured it ends with
`Published promptpacket@<dist-version> (dist-tag latest, auth NPM_TOKEN)`;
without any npm credential it prints `NPM PUBLISH SKIPPED: ...` and succeeds.
The run also includes the `publish-pypi` job (`Publish PyPI wrapper`); with
`PYPI_API_TOKEN` configured it ends with
`Published promptpacket==<dist-version> (auth PYPI_API_TOKEN).`, with
`PYPI_TRUSTED_PUBLISHING=true` it ends with `auth trusted publishing`, and
without any PyPI credential it prints `PYPI PUBLISH SKIPPED: ...` and succeeds.

### Verify release assets and notes

```bash
gh release view v0.2.0 --repo Spoonsk/promptpacket
gh release view v0.2.0 --repo Spoonsk/promptpacket --json assets --jq '.assets[].name'
```

Confirm the release is for tag `v0.2.0`, titled `v0.2.0`, has auto-generated
release notes (the changelog), is not a draft, and carries exactly these seven
asset names (order may vary; seven lines):

```text
SHA256SUMS
promptpacket_v0.2.0_darwin_amd64
promptpacket_v0.2.0_darwin_arm64
promptpacket_v0.2.0_linux_amd64
promptpacket_v0.2.0_linux_arm64
promptpacket_v0.2.0_windows_amd64.exe
promptpacket_v0.2.0_windows_arm64.exe
```

The workflow itself fails if the published asset set differs from these seven.

### Verify an install and the injected version

Download `SHA256SUMS` and the matching asset from the release page
(`https://github.com/Spoonsk/promptpacket/releases/tag/v0.2.0`) using the
[Installing a release binary](../README.md#installing-a-release-binary)
commands for Linux, macOS or Windows PowerShell: verify the checksum line
(`sha256sum -c -` on Linux, `shasum -a 256 -c -` on macOS, `Get-FileHash`
comparison in PowerShell), put the binary on `PATH`, then run:

```bash
promptpacket --help
promptpacket --version    # must print: promptpacket v0.2.0
```

Confirm `--help` exits 0 and `--version` matches the tag. Optionally run the
README's [Try it in a workspace repository](../README.md#try-it-in-a-workspace-repository)
steps with that binary in a scratch clone.

### Verify the npm package

With the tag's GitHub Release and `publish-npm` job green, confirm the npm
package metadata and exact version parity (replace `0.2.0` with the
distribution version / `v0.2.0` with the tag):

```bash
gh run view <run-id> --repo Spoonsk/promptpacket --json jobs \
  --jq '.jobs[] | select(.name == "Publish npm wrapper") | {name, conclusion}'
npm view promptpacket@0.2.0 version --json      # expect "0.2.0"
npm view promptpacket@0.2.0 license --json      # expect "MIT"
npm view promptpacket@0.2.0 dist.tarball
npm view promptpacket@0.2.0 dist-tags --json    # latest -> 0.2.0 (prerelease -> next)
(npm pack promptpacket@0.2.0 --pack-destination "$(mktemp -d)" && echo ok)
```

Check the packed tarball contains `package.json`, `README.md`, `LICENSE`,
`bin/promptpacket.js` and `lib/` files (and no tests/scripts), or run the
local dry-run check from the repo:

```bash
(cd npm && npm pack --dry-run)
node npm/scripts/publish.mjs --tag v0.2.0 --check-only
```

Then verify first-run download, checksum verification, cache and forwarding
through the wrapper in a scratch directory (uses a fresh cache so the download
path is exercised; remove the cache afterwards):

```bash
SCRATCH="$(mktemp -d)"
(
  set -euo pipefail
  cd "$SCRATCH"
  PROMPTPACKET_BIN_CACHE_DIR="$SCRATCH/cache" npx --yes promptpacket@0.2.0 --version
  # expect: promptpacket v0.2.0
  PROMPTPACKET_BIN_CACHE_DIR="$SCRATCH/cache" npx --yes promptpacket@0.2.0 --help >/dev/null
)
rm -rf "$SCRATCH"
```

Confirm the wrapper cache holds the verified binary at
`cache/v0.2.0/<goos>_<goarch>/promptpacket[.exe]` with its `.sha256` record;
repeat `--version` offline (or just rerun) to confirm cache reuse, and check the
wrapper rejects a version mismatch/corrupt cache rather than executing it.
For trusted publishing, confirm the publish log says `auth trusted publishing`
and npm shows provenance for the version (see the migration steps above).

### Verify the PyPI package

With the tag's GitHub Release and `publish-pypi` job green, confirm the PyPI
package metadata and exact version parity (replace `0.2.0` with the
distribution version / `v0.2.0` with the tag; for a prerelease tag use PyPI's
PEP 440 spelling, e.g. `0.2.0rc1`):

```bash
gh run view <run-id> --repo Spoonsk/promptpacket --json jobs \
  --jq '.jobs[] | select(.name == "Publish PyPI wrapper") | {name, conclusion}'
python -m pip index versions promptpacket   # confirm 0.2.0 is listed
curl -fsSL https://pypi.org/pypi/promptpacket/0.2.0/json \
  | python -c "import json,sys; d=json.load(sys.stdin)['info']; print(d['name'], d['version'], d.get('license_expression') or d.get('license'))"
  # expect: promptpacket 0.2.0 MIT
```

Alternatively fetch `https://pypi.org/pypi/promptpacket/0.2.0/json` and confirm
`info.name` is `promptpacket`, `info.version` matches the distribution version
and the files include the sdist (`.tar.gz`) and wheel (`.whl`). Install the
exact pin into a scratch virtual environment and verify the wrapper (uses a
fresh cache so the download path is exercised; remove the scratch directory
afterwards):

```bash
SCRATCH="$(mktemp -d)"
(
  set -euo pipefail
  python -m venv "$SCRATCH/venv"
  "$SCRATCH/venv/bin/python" -m pip install "promptpacket==0.2.0"
  PROMPTPACKET_BIN_CACHE_DIR="$SCRATCH/cache" "$SCRATCH/venv/bin/promptpacket" --version
  # expect: promptpacket v0.2.0
  PROMPTPACKET_BIN_CACHE_DIR="$SCRATCH/cache" "$SCRATCH/venv/bin/promptpacket" --help >/dev/null
)
rm -rf "$SCRATCH"
```

On Windows use `python -m venv "$env:TEMP\scratch"`,
`"$env:TEMP\scratch\Scripts\python.exe" -m pip install promptpacket==0.2.0` and
`"$env:TEMP\scratch\Scripts\promptpacket.exe" --version`. Confirm the cache
holds the verified binary at
`cache/v0.2.0/<goos>_<goarch>/promptpacket[.exe]` with its `.sha256` record,
repeat to confirm cache reuse, and check the wrapper rejects a version
mismatch/corrupt cache rather than executing it. Local checks without
publishing (requires `python -m pip install build twine`):

```bash
(cd python && python -m unittest discover -s tests -v)
python python/scripts/publish.py --tag v0.2.0 --check-only
```

For trusted publishing, confirm the publish log says
`Published promptpacket==0.2.0 (auth trusted publishing).` and that PyPI shows
the trusted publisher for the project; never paste or echo a token.

### Idempotent re-run for the same tag

Using the release run id from above, rerun the workflow for the same tag
without re-tagging:

```bash
gh run rerun <run-id> --repo Spoonsk/promptpacket
gh run watch <run-id> --repo Spoonsk/promptpacket --exit-status
gh release view v0.2.0 --repo Spoonsk/promptpacket --json assets --jq '.assets[].name'
```

The rerun must succeed: because the release exists, the workflow takes the
`gh release upload --clobber` path (its log prints `Release v0.2.0 already
exists; re-uploading assets with --clobber`), keeps the generated release
notes, and the release still carries the same seven asset names. The
`publish-npm` job parity-verifies the existing npm version and prints
`npm publish parity verified: promptpacket@0.2.0 is already published at the
expected version; skipping publish (versions are never overwritten).` rather
than failing. The `publish-pypi` job parity-verifies the existing PyPI version
and prints `PyPI publish parity verified: promptpacket==0.2.0 is already
published at the expected version; skipping publish (versions are never
overwritten).` rather than failing. To re-run publish/packaging for an existing
tag without a tag push, dispatch the workflow manually with the tag input:

```bash
gh workflow run release.yml --repo Spoonsk/promptpacket -f tag=v0.2.0
gh run list --repo Spoonsk/promptpacket --workflow release.yml --limit 1
```

### Prerelease tags

A tag such as `v0.2.0-rc.1` passes tag validation and creates a prerelease
(`--prerelease`); the npm package publishes at `0.2.0-rc.1` under the `next`
dist-tag, and the Python package publishes on PyPI under the PEP 440 canonical
spelling `0.2.0rc1` (installed with `pip install promptpacket==0.2.0rc1`; the
wrapper still requests the `v0.2.0-rc.1` asset and reports
`promptpacket v0.2.0-rc.1`). Follow the same steps with that tag; confirm
`gh release view v0.2.0-rc.1 --repo Spoonsk/promptpacket --json isPrerelease --jq '.isPrerelease'`
prints `true`, the same seven assets are attached with that tag's names,
`npm view promptpacket@0.2.0-rc.1 version --json` prints `"0.2.0-rc.1"`, and
`https://pypi.org/pypi/promptpacket/0.2.0rc1/json` reports version
`0.2.0rc1`. Stable tags must not be marked prerelease, publish under `latest`
on npm and as the plain `0.2.0` version on PyPI. Prerelease tag spellings PEP
440 cannot represent fail before PyPI build/upload.

### Immutable-release caveat

If repository release immutability is enabled, published release assets
cannot be replaced, so the `--clobber` re-run path fails after the release is
published. Leave immutability off while reruns are needed (see [Release
workflow](#release-workflow)), or treat the first published release as final.

### Where to look on failure

- Validation/build/checksum failures publish nothing (no GitHub Release is
  created). Watch/inspect the run:
  `gh run view <run-id> --repo Spoonsk/promptpacket --log-failed`
  (or open the run URL from `gh run list`).
- If the release step fails, inspect the same failed log and the release
  state with `gh release view v0.2.0 --repo Spoonsk/promptpacket`; fix the
  cause, then rerun the same tag with
  `gh run rerun <run-id> --repo Spoonsk/promptpacket`.
- A malformed tag fails the validation step before any build or publish; an
  unpublished bad tag can be deleted and replaced with a valid `vX.Y.Z` tag.
  Never move a tag that already has a published release.
- Check prerequisites if release creation is denied: repository/organization
  workflow permissions must allow `contents: write` for the built-in
  `GITHUB_TOKEN`; no PAT or other secret is needed. If `gh run list --workflow
  release.yml` returns "workflow not found", `release.yml` is not on the
  default branch yet.
- npm publish failures: inspect the `publish-npm` job log with
  `gh run view <run-id> --repo Spoonsk/promptpacket --log-failed` (values are
  value-free; the token is redacted). Missing both `NPM_TOKEN` and
  `NPM_TRUSTED_PUBLISHING=true` skips and never fails. A registry query error,
  existing-version parity mismatch, packed-file/license mismatch or failed
  `npm publish` fails closed; fix the cause and re-run via
  `gh run rerun <run-id> --repo Spoonsk/promptpacket` or manual
  `workflow_dispatch` with `-f tag=v0.2.0`. For OIDC failures check Node >=
  22.14, npm CLI >= 11.5.1, the `id-token: write` job permission, and the npm
  trusted-publisher owner/repository/workflow filename (`Spoonsk`,
  `promptpacket`, `release.yml`); unset `NPM_TRUSTED_PUBLISHING` to fall back
  to `NPM_TOKEN` while debugging. Never paste or echo the token.
- PyPI publish failures: inspect the `publish-pypi` job log with
  `gh run view <run-id> --repo Spoonsk/promptpacket --log-failed` (values are
  value-free; tokens are redacted). Missing both `PYPI_API_TOKEN` and
  `PYPI_TRUSTED_PUBLISHING=true` skips and never fails. A PyPI query error,
  existing-version parity mismatch, build/twine/artifact-content mismatch or
  failed `twine upload` fails closed; fix the cause and re-run via
  `gh run rerun <run-id> --repo Spoonsk/promptpacket` or manual
  `workflow_dispatch` with `-f tag=v0.2.0`. For OIDC failures check the
  workflow job has `id-token: write` and environment `pypi`, the PyPI pending/
  trusted publisher matches owner `Spoonsk`, repository `promptpacket`,
  workflow filename `release.yml` and environment name `pypi`, and that
  `PYPI_TRUSTED_PUBLISHING=true` is set; unset it to fall back to
  `PYPI_API_TOKEN` while debugging. Never paste or echo a token.

## Pre-rename release record

The pre-rename `v0.1.0` tag and release were cut and live-verified on
2026-12-28, before the PromptPacket identity was adopted. Its assets and
binary carry retired identifiers, predate capture and wrappers #44/#45, and
are incompatible with PromptPacket; do not install it. The `v0.2.0` release
is the first under the PromptPacket identity; record its verification here
when cut (tag commit, workflow run, seven expected asset names, checksums,
Windows binary, workspace smoke, idempotent rerun, remaining scope).

## Follow-ups

- Live npm first publish and trusted-publishing migration for issue #44
  (maintainer-only: cut `v0.2.0`/first publish with `NPM_TOKEN`, configure the
  npm trusted publisher, verify an OIDC publish on a new version, revoke the
  granular token and delete the `NPM_TOKEN` secret; then verify `npm pack`,
  `npm view` and `npx promptpacket --version` per the checklist). The package,
  publish automation and tests are implemented in issue #44.
- Live PyPI first publish and pending trusted-publisher configuration for issue
  #45 (maintainer-only: PyPI account setup already recorded 2026-12-29; add the
  pending trusted publisher for project `promptpacket`, owner `Spoonsk`,
  repository `promptpacket`, workflow filename `release.yml`, environment
  `pypi`; set `PYPI_TRUSTED_PUBLISHING=true` or fall back to a narrow
  `PYPI_API_TOKEN`; cut the first release and verify `publish-pypi`, PyPI
  metadata and `promptpacket --version` per the checklist; revoke/delete any
  fallback token once OIDC is verified). The package, publish automation and
  tests are implemented in issue #45.
- `init` ecosystem detection and automatic npm/pip wrapper pin installation
  (the npm and pip wrapper packages and publish automation shipped in #44/#45;
  `init` pin execution remains planned, per [init-design.md](init-design.md)).
- Manual end-to-end install verification with a published release binary on
  macOS (and a live prerelease tag path); the pre-rename `v0.1.0` verified
  the Linux/amd64 workflow smoke and the Windows amd64 release binary and
  workspace smoke.
- Optional later hardening: artifact attestations / signing beyond npm
  trusted-publishing provenance; not required for the first releases because
  checksums are published alongside.
