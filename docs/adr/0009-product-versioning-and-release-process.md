# ADR 0009: Product versioning and release process

Status: Accepted (2026-12-28)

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
- Related: [ADR 0001](0001-single-binary-core-thin-ecosystem-wrappers.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md),
  [ADR 0014](0014-promptpacket-product-identity-and-rename.md).
