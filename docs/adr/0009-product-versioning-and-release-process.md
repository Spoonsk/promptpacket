# ADR 0009: Product versioning and release process

Status: Accepted (2026-12-28); amended (2026-12-29); amended (2026-12-31)

## Context

The product is a single static Go binary plus thin pinned ecosystem wrappers
and an init-installed review skill (ADR 0001). Redaction behavior and schema
compatibility are security-critical, so every repo must run a known exact
version, upgraded through reviewed PRs. Wrappers, skill and config pin must
never drift from the binary, while the per-entry log schema version advances
independently (ADR 0004).

The versioning decision was made 2026-12-25; GitHub Releases and raw-binary
install docs were implemented in #43/#46; shared semantics/guardrails and the
first live release were implemented in #47/#48/#49 with `v0.1.0` published
2026-12-28. Full details and the release checklist live in
[release-process.md](../release-process.md),
[architecture.md](../architecture.md) Distribution, and `README.md`.

## Decision

### One product version, 0.x policy, tag is source of truth

- **One product version** (semver) covers the Go binary, the npm thin wrapper,
  the pip thin wrapper, the review skill and the config pin. The log schema
  version is separate and independent (ADR 0004).
- While the product is `0.x` (until the log schema settles), breaking changes
  bump MINOR and compatible fixes/other non-breaking changes bump PATCH; MAJOR
  stays 0. From `1.0.0`, normal SemVer major/minor/patch rules apply.
- A release is a git **tag** pushed from `main`; the tag is the single source
  of truth. There is no version-bump commit and no `CHANGELOG.md`. The version
  is injected at build time via `internal/version.Version`; source builds
  report `dev`; the changelog is GitHub release notes.
- Tag grammar is strict `vMAJOR.MINOR.PATCH[-PRERELEASE]`: leading `v`
  required; numeric components ASCII digits without leading zeros; prerelease
  identifiers dot-separated non-empty `[0-9A-Za-z-]` per SemVer 2.0 with no
  leading zeros in numeric-only identifiers and no empty identifiers; **build
  metadata (`+...`) is unsupported and rejected** in release tags, binary
  version and distribution versions.
- Shared Go guardrails in `internal/version` (and `cmd/release-tag`) validate
  tags, product versions (`dev` or strict release tag) and the distribution
  version mapping. The release workflow calls the shared guardrail before any
  build or publish; `--version` and `init` reject malformed injected versions.
- Prerelease tags pass the same validation and publish GitHub prereleases;
  stable tags never publish as prerelease.
- **Tag vs distribution version:** git tags, release pages, asset names and
  the binary keep the leading `v` (`promptpacket --version` prints
  the tag, for example `promptpacket v0.2.0`; source builds print `promptpacket dev`).
  Wrapper/package/distribution versions are the tag minus `v` (`v0.2.0` ->
  `0.2.0`, `v0.2.0-rc.1` -> `0.2.0-rc.1`), and must stay in parity with the
  matching release tag and binary. Users pin exact versions per repo and
  upgrade via reviewed PRs; never a global install.

### Release artifacts, workflow and installation

- Each release produces six static (`CGO_ENABLED=0`) binaries for
  linux/darwin/windows on amd64 and arm64, built with `-trimpath` and
  `-ldflags "-s -w -X github.com/Spoonsk/promptpacket/internal/version.Version=<tag>"`,
  named `promptpacket_<tag>_<goos>_<goarch>[.exe]`, plus sorted
  `SHA256SUMS` covering every binary (basename lines compatible with
  `sha256sum -c`).
- `.github/workflows/release.yml` triggers only on push of `v*` tags, validates
  with `go run ./cmd/release-tag "$TAG"` before building/publishing, builds all
  six binaries in one job, smoke-tests the host-runnable linux/amd64 binary
  (`--version` and `--help`), produces and verifies `SHA256SUMS`, and attaches
  six binaries + `SHA256SUMS` to the GitHub Release.
- Permission model is least privilege: top-level `contents: read`; the release
  job alone has `contents: write`; built-in `GITHUB_TOKEN` is passed to `gh` as
  `GH_TOKEN` with explicit `GH_REPO`; no third-party release action and no PAT
  or persistent release secret.
- Release creation uses `gh release create` with title = tag,
  `--generate-notes` (notes are the changelog), `--verify-tag`, and
  `--prerelease` for prerelease tags. If a release already exists, the
  workflow uses `gh release upload --clobber` instead of failing and verifies
  exactly the expected seven assets after create/upload. Invalid tags fail
  before anything is built or published; published tags are never moved.
- The primary published channel is raw GitHub Release binaries with per-OS
  install instructions and checksum verification in the README, plus an exact
  workspace trial quickstart. npm and pip thin wrappers are follow-up issues
  #44/#45: same version (tag minus `v`), thin shim resolving the matching
  verified release binary, never reimplementing redaction. The config-pin
  installer fetches and verifies the matching release binary; the review skill
  ships in the binary at the same version and `init` installs it at that
  version.
- Release immutability caveat: if repository release immutability is enabled,
  assets cannot be replaced and the `--clobber` rerun path fails after publish;
  leave immutability off while reruns are needed or treat the first published
  release as final. Artifact attestations/signing are optional later hardening,
  not required for checksummed releases.

## Consequences

- Releases are reproducible from tags and reviewable through PRs in consuming
  repos; distribution channels stay version-aligned.
- No version-bump commit/changelog file to maintain; notes are generated by
  GitHub from commits.
- Raw binaries cover any stack; Node/Python users can pin wrappers when #44/#45
  land without changing version semantics.
- Honest remaining scope: prerelease tag path was locally/stub verified but not
  live; darwin binaries are cross-compiled/checksummed but not executed on
  macOS; Linux/amd64 smoke runs in workflow; Windows amd64 release binary and
  workspace smoke were verified. npm/pip publish automation and optional
  signing/attestation remain future work.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: versioning decision
  2026-12-25 (issue #2 comment, commit `2a24fca`, PR #17); GitHub Releases
  issue #43 / PR #46; semantic versioning guardrails issue #47 / PR #48; first
  release `v0.1.0` cut and verified 2026-12-28, docs record PR #49. Product
  identity/rename and compatibility clean break recorded in
  [ADR 0014](0014-promptpacket-product-identity-and-rename.md); post-rename
  releases start at `v0.2.0`.
- Evidence: issues #2, #43, #44, #45, #47; PRs #17, #46, #48, #49;
  `internal/version`, `cmd/release-tag`,
  `.github/workflows/release.yml`, `docs/release-process.md`,
  `README.md`.
- Amendment (2026-12-29, issue #44): npm thin wrapper publish automation and
  secret boundary recorded below; see [release-process.md](../release-process.md)
  npm sections.
- Amendment (2026-12-29, issue #45): pip thin wrapper publish automation and
  PyPI credential boundary recorded below; see
  [release-process.md](../release-process.md) PyPI sections.
- Related: [ADR 0001](0001-single-binary-core-thin-ecosystem-wrappers.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md),
  [ADR 0014](0014-promptpacket-product-identity-and-rename.md).

## Amendments

### 2026-12-29 — npm thin wrapper publish automation and secret boundary (issue #44)

- **Publish trigger and location:** the npm package lives under `npm/` (package
  and bin `promptpacket`, pure JS, no install scripts) and is published at the
  exact distribution version (release tag minus leading `v`) by a
  `publish-npm` job in `.github/workflows/release.yml` with `needs: release`,
  so the GitHub Release (six binaries + `SHA256SUMS`) exists before the package
  is published. The workflow remains tag-triggered (`push` of `v*` tags) and
  adds `workflow_dispatch` with an explicit strict `tag` input so a maintainer
  can re-run release/publish for an existing tag; both paths validate the tag
  with the shared Go guardrail (`cmd/release-tag` / `internal/version`).
  There is never a publish on pull requests or forks; the job carries the
  same-repo guard (`github.repository == 'Spoonsk/promptpacket'`) and the PR
  gate `.github/workflows/ci.yml` never references secrets or publishes.
- **Version stamped at publish time:** consistent with "tag is the source of
  truth; no version-bump commit", the checked-in `npm/package.json` carries the
  development placeholder `0.0.0-dev`. `npm/scripts/publish.mjs` stages a copy
  of the package, stamps the manifest version to the tag-minus-`v` distribution
  version, verifies `npm pack --dry-run --json` contains exactly the package
  files (including `README.md` and `LICENSE`, with `npm/LICENSE` checked equal
  to the repository `LICENSE` modulo line endings), and publishes from the
  staging copy. Staging rejects package-name/bin/license/private drift and a
  non-placeholder manifest version that disagrees with the release.
- **Credential boundary:**
  - First publish uses the maintainer granular npm token stored as the
    repository secret `NPM_TOKEN` (read/write/publish, all packages, ~390-day
    expiry). The workflow passes it only as an env value to the publish script.
    The script keeps the token out of argv and logs, writes a mode-0600
    temporary npm userconfig containing only the `${NODE_AUTH_TOKEN}`
    placeholder (never the token), supplies the token to `npm publish` via
    child env only, and redacts the token from captured npm output/errors
    before printing; tokens are never printed or committed.
  - With neither `NPM_TOKEN` nor trusted publishing enabled, the job **skips
    cleanly and loudly** (`NPM PUBLISH SKIPPED: ...`, exit 0) and publishes
    nothing.
  - **Trusted publishing (OIDC) migration:** once the package exists, configure
    the npm trusted publisher (owner `Spoonsk`, repository `promptpacket`,
    workflow filename `release.yml`), set repository variable
    `NPM_TRUSTED_PUBLISHING=true` (the job requests `id-token: write`;
    trusted publishing requires Node >= 22.14 and npm CLI >= 11.5.1, and the
    script checks both and passes `--provenance`), verify an OIDC publish on a
    new release version, then revoke/delete the npm token and delete the
    `NPM_TOKEN` secret. When `NPM_TRUSTED_PUBLISHING=true`, the OIDC path takes
    precedence over any token env. Token hygiene/secret-gate mirrors the canary
    pattern (same-repo guard, env-only, skip-without-credentials).
- **Existing version guard / immutability:** before staging, the script queries
  the npm registry for `promptpacket@<version>`. If that exact version already
  exists it verifies the reported version parity and skips without overwriting
  (keeping an idempotent tag-workflow rerun green); a parity mismatch or
  registry query failure fails closed. Existing published versions are never
  overwritten.
- **Dist-tags:** prerelease distribution versions (tag with a prerelease
  suffix, e.g. `0.2.0-rc.1`) publish under the npm dist-tag `next`; stable
  versions publish under `latest`.
- **Live steps remain maintainer-only:** the first live publish, trusted
  publisher configuration, OIDC verification release and token revocation/
  rotation are maintainer-only and are not run by issue #44 automation tests;
  documentation and verification checklist live in
  [release-process.md](../release-process.md).

### 2026-12-29 — pip thin wrapper publish automation and PyPI credential boundary (issue #45)

- **Publish trigger and location:** the pip package lives under `python/`
  (package and console script `promptpacket`, pure-Python runtime, no install
  scripts) and is published at the exact distribution version (release tag
  minus leading `v`, with PEP 440 canonicalisation on PyPI for prerelease
  spellings such as `0.2.0-rc.1` -> `0.2.0rc1`) by a `publish-pypi` job in
  `.github/workflows/release.yml` with `needs: release`, so the GitHub Release
  exists before upload. The workflow remains tag-triggered (`push` of `v*`
  tags) plus `workflow_dispatch` with the strict `tag` input; both validate
  the tag with the shared Go guardrail (`cmd/release-tag` / `internal/version`).
  The job never runs on pull requests or forks (same-repo guard
  `github.repository == 'Spoonsk/promptpacket'`); CI
  (`.github/workflows/ci.yml`) runs offline tests and `--check-only` packaging
  with no secrets or publish.
- **Trusted publishing (OIDC) preferred:** the `publish-pypi` job uses GitHub
  environment `pypi`, `permissions: contents: read` + `id-token: write`, and
  repository variable `PYPI_TRUSTED_PUBLISHING=true`.
  `python/scripts/publish.py` exchanges the GitHub Actions OIDC token (audience
  `pypi`) for a short-lived PyPI token via PyPI's documented mint-token
  endpoint and passes it to `twine upload` via child env only (never argv, never
  printed; all tokens redacted from captured output/errors). The PyPI
  pending/trusted publisher is configured for owner `Spoonsk`, repository
  `promptpacket`, workflow filename `release.yml`, environment `pypi`. This
  follows PyPI's documented manual OIDC exchange; PyPI notes that the manual
  exchange endpoint is implementation-specific rather than a compatibility
  guarantee (the official PyPA action wraps the same exchange), so a future
  endpoint change may switch to that action or update the endpoint.
- **Narrow fallback secret:** before trusted publishing is verified, the
  maintainer may store a narrow account/project-scoped `PYPI_API_TOKEN`
  repository secret (if PyPI trusted publishing cannot cover the first publish,
  use an account-scoped API token, then narrow/scope it to the project and
  rotate as needed). The workflow passes it only as an env value to the publish
  script; the script supplies it to `twine upload` through child env
  (`TWINE_USERNAME=__token__`, `TWINE_PASSWORD`) and redacts it from output.
  With neither `PYPI_API_TOKEN` nor `PYPI_TRUSTED_PUBLISHING=true`, the job
  **skips cleanly and loudly** (`PYPI PUBLISH SKIPPED: ...`, exit 0) and
  publishes nothing. When `PYPI_TRUSTED_PUBLISHING=true`, the OIDC path takes
  precedence over any token env.
- **Version stamped at publish time:** consistent with "tag is the source of
  truth; no version-bump commit", checked-in `python/pyproject.toml` and
  `python/promptpacket/_version.py` carry the development placeholder
  `0.0.0.dev0`. `python/scripts/publish.py` stages a copy of `python/`, stamps
  the exact distribution version into both, builds sdist + wheel with
  `python -m build`, verifies archive metadata/content (LICENSE, README,
  console entry point, stamped wrapper version, no tests/publish scripts),
  runs `twine check`, and rejects name/license/dependency/entry-point drift or
  a mismatched non-placeholder source version.
- **Existing version guard / immutability:** before staging, the script queries
  PyPI (`/pypi/promptpacket/<version>/json`, PEP 440 canonical version). If the
  exact version already exists it verifies reported version parity and skips
  without overwriting (keeping idempotent tag reruns green); a parity mismatch,
  malformed response or query failure fails closed. Versions are never
  overwritten. Upload never happens for PRs, forks, `--check-only`, or missing
  credentials.
- **Live steps remain maintainer-only:** the first live PyPI publish, pending
  trusted-publisher configuration (including environment `pypi`), OIDC
  verification release and any `PYPI_API_TOKEN` issuance/rotation are
  maintainer-only and are not run by issue #45 automation tests; documentation
  and verification checklist live in [release-process.md](../release-process.md).

### 2026-12-29 — embedded skill family shares the product version stamp (issue #79)

- The whole embedded skill family (review + mining skills) shares the single
  product version stamp written by `init` (`promptpacket-skill-version` plus
  body hash). `init` and `promptpacket uninstall` install/update/remove the
  family together, and skill upgrades flow through the pinned binary version
  and reviewed PRs. The per-entry log schema version remains independent, and
  mining adds no schema or version field.
- Evidence: issue #79; [skills.md](../skills.md); `internal/skill/skill.go`;
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md)
  2026-12-29 amendment.

### 2026-12-31 — minimum PromptPacket version floor gate (issue #65)

- **New version-kind setting `minPromptPacketVersion`** (default empty = no
  minimum; layers default, repo, machine, org-policy; strict release tag
  `vMAJOR.MINOR.PATCH[-PRERELEASE]` validated by `internal/version`; org policy
  floor `{"min":"vX.Y.Z[-pre]"}`, unknown keys rejected value-free; explicit
  repo/machine values below the floor fail loud naming the setting and org
  policy minimum version, never clamped; empty default clamps to `min` with
  source `org-policy`). It lets an organization stop an old binary with weaker
  redaction from quietly running.
- **Gate behavior:** `config.Load` compares the running binary version
  (`LoadOptions.BinaryVersion` test seam, default `version.Version`) with the
  effective minimum; an older binary, an unparseable version, or the source
  build `dev` (fail-closed limitation: releases stamp the tag via `-ldflags`)
  appends a hard configuration problem naming the setting, binary version and
  required minimum. Strict surfaces fail loud (`config`, `init`, `capture`,
  `backfill`, full `review-table` exit 1; `doctor` configuration check reports
  broken); commit-path hooks include the problem in HookWarnings, warn loudly
  and still exit 0 so commits never block (warn-only commit contract).
- **Old pre-feature binaries:** a binary that predates this setting/kind rejects
  the unknown policy setting or rule kind and emits the loud
  `ORG POLICY IS NOT IN FORCE` banner rather than silently applying policy
  (existing unknown-policy behavior/tests retained).
- Evidence: issue #65; [configuration.md](../configuration.md);
  [ADR 0007](0007-layered-configuration-and-org-policy.md) 2026-12-31 amendment;
  `internal/config`, `internal/version`, `internal/cli`, `internal/setup`,
  `internal/transport`.
