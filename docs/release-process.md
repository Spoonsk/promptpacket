# Release process

*Status: **Implemented and live-verified** for raw GitHub Releases and the
release-tag / version guardrails. The tag-triggered workflow
[`.github/workflows/release.yml`](../.github/workflows/release.yml) validates
the tag with the shared Go guardrail (`cmd/release-tag` /
`internal/version`), builds the six static binaries, writes `SHA256SUMS`, and
creates the GitHub Release with auto-generated notes. The first release,
**`v0.1.0`**, was cut and live-verified on 2026-12-28 (see the
[v0.1.0 verification record](#v010-verification-record) below). Publishing
automation for the npm and pip wrappers is not set up yet and remains
follow-up issues #44 and #45. The
[cutting and verifying checklist](#cutting-and-verifying-a-release-checklist)
remains the procedure for future releases. CI
([`.github/workflows/ci.yml`](../.github/workflows/ci.yml)) continues to
build, test and cross-compile artifacts onto workflow runs for PR/branch/tag
pushes. Recorded in
[ADR 0009](adr/0009-product-versioning-and-release-process.md).*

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
  fixes and other non-breaking changes bump PATCH (`v0.1.0` -> `v0.1.1`),
  and MAJOR stays `0` (normal semver major/minor/patch rules apply from
  `1.0.0`).
- **Tag format (strict):** `vMAJOR.MINOR.PATCH[-PRERELEASE]`. The leading
  `v` is required; numeric components are ASCII digits without leading zeros
  (`v0.1.0` yes, `v01.2.3` no). A prerelease suffix is dot-separated
  non-empty `[0-9A-Za-z-]` identifiers per SemVer 2.0 (hyphens are allowed
  anywhere in an identifier, so `v0.1.0--rc.1`, `v0.1.0-rc-1` and
  `v0.1.0-rc--1` are valid); numeric-only identifiers must not have leading
  zeros (`v0.1.0-rc.1` yes, `v0.1.0-rc.01` and `v0.1.0-01` no); empty
  identifiers or dot-separated parts (for example `v0.1.0-rc..1` or
  `v0.1.0-rc.`) are invalid. **Build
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
  git, release pages, asset names and the binary (`promptreceipts --version`
  prints `promptreceipts v0.1.0`; source builds print `promptreceipts dev`).
  Wrapper/package/distribution versions are the tag minus `v`:
  `v0.1.0` -> `0.1.0`, `v0.2.0-rc.1` -> `0.2.0-rc.1`. npm (`promptreceipts`
  package, #44), pip (`promptreceipts` package, #45) and repo pins
  (`.promptreceipts.json` `version`) use this distribution version and must
  stay in parity with the matching release tag and binary.
- Users pin exact versions per repo and upgrade through reviewed pull
  requests.
- **Changelog is the GitHub release notes.** No `CHANGELOG.md`. The first
  binary release is **`v0.1.0`**, published 2026-12-28.

## Version injection

`internal/version.Version` is the single product version variable. Source
builds default to `dev`; release builds inject the tag:

```bash
go build -trimpath \
  -ldflags "-s -w -X github.com/Spoonsk/promptreceipts/internal/version.Version=v0.1.0" \
  -o promptreceipts ./cmd/promptreceipts
```

`promptreceipts --version` prints `promptreceipts v0.1.0`. The release
workflow injects the pushed tag with the same flags. Both `--version` and
`init` validate the injected product version with the shared guardrail: `dev`
is accepted for source builds and a strict release tag is accepted for
releases; any other value (for example `1.2.3`, `v01.2.3` or
`v0.1.0+build`) fails instead of printing or stamping it into the review
skill.

## Release artifacts

Each release produces static (`CGO_ENABLED=0`) binaries for the full matrix —
linux, darwin and windows on amd64 and arm64 — built with `-trimpath` and
`-ldflags "-s -w -X github.com/Spoonsk/promptreceipts/internal/version.Version=<tag>"`:

- `promptreceipts_<version>_<goos>_<goarch>[.exe]` (the tag including `v`,
  e.g. `promptreceipts_v0.1.0_linux_amd64` and
  `promptreceipts_v0.1.0_windows_amd64.exe`)
- `SHA256SUMS` covering every binary (one `<sha256>  <asset>` line per binary,
  basenames without paths, sorted, `sha256sum -c SHA256SUMS` compatible; used
  by the config-pin installer and wrappers to verify downloads).

[`.github/workflows/release.yml`](../.github/workflows/release.yml) builds all
six binaries in one job, smoke-tests the host-runnable linux/amd64 binary
(`--version` prints `promptreceipts <tag>` and `--help` exits 0), asserts six
binaries were produced, writes and verifies `SHA256SUMS`, and attaches the six
binaries plus `SHA256SUMS` to the GitHub Release. CI's `cross-compile` job
independently builds the same matrix for workflow-run artifacts (`dev` on
branches, the tag when a tag is pushed); it does not publish a release.

## Release workflow

- **Trigger:** `push` of `v*` tags only (no pull requests, branches or non-`v`
  tags). After confirming `github.ref_type` is `tag`, the workflow runs
  `go run ./cmd/release-tag "$TAG"` (the shared `internal/version` guardrail)
  before any build or publish; tags that are not strict
  `vMAJOR.MINOR.PATCH[-PRERELEASE]` (for example leading zeros, malformed
  prerelease identifiers or `+` build metadata) fail the run and publish
  nothing. The workflow has no separate shell tag regex, so the Go guardrail
  is the single source of truth.
- **Permissions:** top-level `permissions: contents: read`; the `release` job
  is the only job and has `permissions: contents: write`. The built-in
  `GITHUB_TOKEN` is passed to `gh` as `GH_TOKEN` with `GH_REPO` set
  explicitly; no third-party release action and no PAT or other persistent
  secret is used.
- **Publish:** the built-in `gh` CLI creates the release for the tag with
  title = tag, `--generate-notes` (GitHub release notes are the changelog),
  `--verify-tag`, and `--prerelease` for prerelease tags such as
  `v0.2.0-rc.1`, attaching all six binaries and `SHA256SUMS`.
- **Idempotent re-run:** if a release for the tag already exists, the workflow
  uploads the assets to it with `gh release upload --clobber` rather than
  failing; after create/upload it verifies the release carries exactly the
  expected seven assets (six binaries + `SHA256SUMS`).
- **Prerequisites / settings:** GitHub Actions enabled and repository or
  organization workflow permissions allowing `contents: write` for the
  built-in `GITHUB_TOKEN` (the job requests it explicitly). If repository
  release immutability is enabled, published release assets cannot be
  replaced, so leave it off while `--clobber` re-runs are needed (or treat a
  published release as final).

## Release steps

1. Confirm `main` is green and the release notes material is ready (the
   changelog is auto-generated GitHub release notes; no `CHANGELOG.md`).
2. Pick the next version under the `0.x` policy above (`v0.1.0` was the first
   release; the next release bumps from it per that policy); tag `main`:
   `git tag -a v0.1.0 -m "v0.1.0"` and push the tag:
   `git push origin v0.1.0`.
3. The tag push triggers `.github/workflows/release.yml`: it validates the
   tag, builds all six static binaries with the tag injected, smoke-tests
   linux/amd64, writes and verifies `SHA256SUMS`, and creates the GitHub
   Release for the tag with auto-generated release notes (the changelog) and
   the six binaries + `SHA256SUMS` attached. Re-running the workflow for the
   same tag re-uploads the assets with `--clobber` instead of failing.
4. Install from the release: raw-binary download, `SHA256SUMS` verification
   and `PATH` placement instructions for Linux, macOS and Windows PowerShell
   are in [Installing a release binary](../README.md#installing-a-release-binary).
5. **npm thin wrapper** (follow-up issue #44): publish `promptreceipts` at
   the same version (without the `v` prefix, e.g. `0.1.0`) once, exposing the
   `promptreceipts` bin. Sketch: the thin JS entry resolves the matching
   binary — either via per-platform optional-dependency packages or a
   post-install download verified against `SHA256SUMS` — and execs it, never
   reimplementing redaction. Consumed as an exact dev dependency.
6. **pip thin package** (follow-up issue #45): publish `promptreceipts` at
   the same version, exposing the CLI and resolving the matching verified
   binary (platform wheels or install-time download checked against
   `SHA256SUMS`). Consumed as an exact requirement pin.
7. **Config pin / skill:** no separate publish. Non-Node/non-Python repos pin
   the version in `.promptreceipts.json`; the hook installer fetches and
   verifies the matching release binary. The review skill ships inside the
   binary at the same version and `init` installs it at that version (see
   [init-design.md](init-design.md)).
8. **Verify:** on each OS run `promptreceipts --version` and confirm the
   version matches the tag; smoke-test `--help` and an install through each
   wrapper on a scratch repo.

Exact copy-pasteable commands for cutting and verifying the live release are
in [Cutting and verifying a release (checklist)](#cutting-and-verifying-a-release-checklist)
below.

## Cutting and verifying a release (checklist)

*This checklist was run for the first release, `v0.1.0`, on 2026-12-28 (see
the [v0.1.0 verification record](#v010-verification-record) below) and remains
the procedure for future releases. It applies with
`.github/workflows/release.yml` on the default branch (`main`): GitHub Actions
only discovers and lists workflows present on the default branch. The
prerelease tag path below has not yet been run live (it is covered by local
verification only).*

Replace `v0.1.0` below with the release tag being cut (`vMAJOR.MINOR.PATCH`,
optionally a prerelease suffix such as `v0.2.0-rc.1`). Run from a clean
checkout of `main`.

### Preflight

```bash
git switch main
git pull --ff-only
git status --short    # expect no output: clean working tree
git rev-parse HEAD    # note this SHA: the commit being released
git ls-remote --tags origin "refs/tags/v0.1.0"   # expect no output: the tag being cut is not pushed yet
gh run list --repo Spoonsk/promptreceipts --workflow ci.yml --commit "$(git rev-parse HEAD)" --limit 1
```

Confirm the CI run shown is for that `HEAD` SHA with status `completed` and
conclusion `success` (wait with `gh run watch <run-id> --repo
Spoonsk/promptreceipts --exit-status`, or fix CI first). No version-bump
commit is needed: the tag is the release and the version is injected at build
time.

### Tag and push

```bash
git tag -a v0.1.0 -m "v0.1.0"
git push origin v0.1.0
```

The tag push triggers `.github/workflows/release.yml` only (PR/branch pushes
do not run it). Tags rejected by the shared Go guardrail (`cmd/release-tag` /
`internal/version`) fail validation before anything is built or published.

### Watch the release workflow

List the latest release-workflow run (wait a few seconds after the push if it
has not appeared yet):

```bash
gh run list --repo Spoonsk/promptreceipts --workflow release.yml --limit 1
```

Watch it to completion and fail on a non-zero exit (`<run-id>` is the
`databaseId` shown by the list command, or capture it in the shell):

```bash
# bash
RUN_ID="$(gh run list --repo Spoonsk/promptreceipts --workflow release.yml --limit 1 --json databaseId --jq '.[0].databaseId')"
gh run watch "$RUN_ID" --repo Spoonsk/promptreceipts --exit-status
```

```powershell
# PowerShell
$RunId = gh run list --repo Spoonsk/promptreceipts --workflow release.yml --limit 1 --json databaseId --jq '.[0].databaseId'
gh run watch $RunId --repo Spoonsk/promptreceipts --exit-status
```

A successful run ends with `Published release <tag> with 6 binaries and
SHA256SUMS (7 assets)`.

### Verify release assets and notes

```bash
gh release view v0.1.0 --repo Spoonsk/promptreceipts
gh release view v0.1.0 --repo Spoonsk/promptreceipts --json assets --jq '.assets[].name'
```

Confirm the release is for tag `v0.1.0`, titled `v0.1.0`, has auto-generated
release notes (the changelog), is not a draft, and carries exactly these seven
asset names (order may vary; seven lines):

```text
SHA256SUMS
promptreceipts_v0.1.0_darwin_amd64
promptreceipts_v0.1.0_darwin_arm64
promptreceipts_v0.1.0_linux_amd64
promptreceipts_v0.1.0_linux_arm64
promptreceipts_v0.1.0_windows_amd64.exe
promptreceipts_v0.1.0_windows_arm64.exe
```

The workflow itself fails if the published asset set differs from these seven.

### Verify an install and the injected version

Download `SHA256SUMS` and the matching asset from the release page
(`https://github.com/Spoonsk/promptreceipts/releases/tag/v0.1.0`) using the
[Installing a release binary](../README.md#installing-a-release-binary)
commands for Linux, macOS or Windows PowerShell: verify the checksum line
(`sha256sum -c -` on Linux, `shasum -a 256 -c -` on macOS, `Get-FileHash`
comparison in PowerShell), put the binary on `PATH`, then run:

```bash
promptreceipts --help
promptreceipts --version    # must print: promptreceipts v0.1.0
```

Confirm `--help` exits 0 and `--version` matches the tag. Optionally run the
README's [Try it in a workspace repository](../README.md#try-it-in-a-workspace-repository)
steps with that binary in a scratch clone.

### Idempotent re-run for the same tag

Using the release run id from above, rerun the workflow for the same tag
without re-tagging:

```bash
gh run rerun <run-id> --repo Spoonsk/promptreceipts
gh run watch <run-id> --repo Spoonsk/promptreceipts --exit-status
gh release view v0.1.0 --repo Spoonsk/promptreceipts --json assets --jq '.assets[].name'
```

The rerun must succeed: because the release exists, the workflow takes the
`gh release upload --clobber` path (its log prints `Release v0.1.0 already
exists; re-uploading assets with --clobber`), keeps the generated release
notes, and the release still carries the same seven asset names.

### Prerelease tags

A tag such as `v0.2.0-rc.1` passes tag validation and creates a prerelease
(`--prerelease`). Follow the same steps with that tag; confirm
`gh release view v0.2.0-rc.1 --repo Spoonsk/promptreceipts --json isPrerelease --jq '.isPrerelease'`
prints `true` and the same seven assets are attached with that tag's names.
Stable tags must not be marked prerelease.

### Immutable-release caveat

If repository release immutability is enabled, published release assets
cannot be replaced, so the `--clobber` re-run path fails after the release is
published. Leave immutability off while reruns are needed (see [Release
workflow](#release-workflow)), or treat the first published release as final.

### Where to look on failure

- Validation/build/checksum failures publish nothing (no GitHub Release is
  created). Watch/inspect the run:
  `gh run view <run-id> --repo Spoonsk/promptreceipts --log-failed`
  (or open the run URL from `gh run list`).
- If the release step fails, inspect the same failed log and the release
  state with `gh release view v0.1.0 --repo Spoonsk/promptreceipts`; fix the
  cause, then rerun the same tag with
  `gh run rerun <run-id> --repo Spoonsk/promptreceipts`.
- A malformed tag fails the validation step before any build or publish; an
  unpublished bad tag can be deleted and replaced with a valid `vX.Y.Z` tag.
  Never move a tag that already has a published release.
- Check prerequisites if release creation is denied: repository/organization
  workflow permissions must allow `contents: write` for the built-in
  `GITHUB_TOKEN`; no PAT or other secret is needed. If `gh run list --workflow
  release.yml` returns "workflow not found", `release.yml` is not on the
  default branch yet.

## v0.1.0 verification record

- **Tag:** annotated `v0.1.0` pushed on merged `main`
  `65ff621d26eefcdfb982decf3c5c91c259ce27b3` (`refs/tags/v0.1.0`; the tag
  object peels to that commit).
- **Release workflow:** run
  [`52228264383`](https://github.com/Spoonsk/promptreceipts/actions/runs/52228264383)
  succeeded: validated the tag, built the six static binaries, smoke-tested
  the host-runnable linux/amd64 binary (`--version` and `--help`), wrote and
  verified `SHA256SUMS`, and published the GitHub Release via
  `gh release create --generate-notes --verify-tag`.
- **Live GitHub Release:**
  [`v0.1.0`](https://github.com/Spoonsk/promptreceipts/releases/tag/v0.1.0) —
  tag and title `v0.1.0`, not a draft, not a prerelease, published
  `2026-12-28T05:02:17Z`, with non-empty auto-generated release notes and
  exactly seven assets:
  - `SHA256SUMS`
  - `promptreceipts_v0.1.0_darwin_amd64`
  - `promptreceipts_v0.1.0_darwin_arm64`
  - `promptreceipts_v0.1.0_linux_amd64`
  - `promptreceipts_v0.1.0_linux_arm64`
  - `promptreceipts_v0.1.0_windows_amd64.exe`
  - `promptreceipts_v0.1.0_windows_arm64.exe`
- **Checksums:** all seven assets downloaded; `SHA256SUMS` has six LF
  basename lines and all six checksum verifications passed.
- **Windows binary:** the downloaded
  `promptreceipts_v0.1.0_windows_amd64.exe` printed `promptreceipts v0.1.0`
  for `--version` (exit 0) and `--help` exited 0.
- **Workspace smoke:** using that downloaded Windows amd64 release binary in
  a scratch repository: `init --dry-run --accept-public-repo scratch-repo`
  (exit 0), `init --accept-public-repo scratch-repo` (exit 0), `config --json`
  (exit 0), `doctor` (exit 1 — at v0.1.0 verification time expected degraded
  capture-stub/deferred capture checks, not broken), synthetic v0.2 pending spool, commit produced
  `Promptreceipts-Log: promptreceipts-log/0.2` and `Promptreceipts-Count: 1`
  trailers, note attached with prompt / `ses_workspace_demo` /
  `[REDACTED:api-key]`, `extract HEAD` (exit 0, state `present`) and
  `review-table HEAD` (exit 0, no-criteria `No verdict`) — all passed.
- **Idempotent re-run:** `gh run rerun 52228264383` succeeded (attempt run
  time 1m43s); the workflow took the existing-release
  `gh release upload --clobber` path and verified all seven assets; the
  release remained valid.
- **Remaining scope:** the prerelease tag path is verified locally/stub only,
  not live; the Linux/amd64 release binary version/help smoke ran in the
  workflow on Ubuntu; the darwin amd64/arm64 binaries were cross-compiled and
  checksummed but not executed on macOS; the Windows amd64 release binary
  install and workspace smoke were verified on Windows.

## Follow-ups

- npm wrapper package and publish automation (issue #44).
- pip wrapper package and publish automation (issue #45).
- Manual end-to-end install verification with a published release binary on
  macOS (and a live prerelease tag path); `v0.1.0` verified the Linux/amd64
  workflow smoke and the Windows amd64 release binary and workspace smoke.
- Optional later hardening: artifact attestations / signing; not required
  for the first releases because checksums are published alongside.
