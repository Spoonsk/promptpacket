# Release process

*Status: **Implemented** for raw GitHub Releases. The tag-triggered workflow
[`.github/workflows/release.yml`](../.github/workflows/release.yml) builds the
six static binaries, writes `SHA256SUMS`, and creates the GitHub Release with
auto-generated notes. Publishing automation for the npm and pip wrappers is
not set up yet and remains follow-up issues #44 and #45. The host-runnable
release build/checksum path was verified locally; the live tag push / first
release leg has not been run yet and is pending the maintainer pushing the
first `v*` release tag. CI
([`.github/workflows/ci.yml`](../.github/workflows/ci.yml)) continues to
build, test and cross-compile artifacts onto workflow runs for PR/branch/tag
pushes.*

## Versioning

- **One version number** for everything: the Go binary, the npm thin wrapper,
  the pip thin wrapper, and the review skill. Semver, `0.x` until the log
  schema settles (see [architecture.md](architecture.md) Distribution).
- The git tag is the release and the source of truth: `v0.1.0`, `v0.1.1`, …
  (no version-bump commit; the version is injected at build time).
- Users pin exact versions per repo and upgrade through reviewed pull
  requests.
- **Changelog is the GitHub release notes.** No `CHANGELOG.md`.

## Version injection

`internal/version.Version` is the single product version variable. Source
builds default to `dev`; release builds inject the tag:

```bash
go build -trimpath \
  -ldflags "-s -w -X github.com/Spoonsk/promptreceipts/internal/version.Version=v0.1.0" \
  -o promptreceipts ./cmd/promptreceipts
```

`promptreceipts --version` prints `promptreceipts v0.1.0`. The release
workflow injects the pushed tag with the same flags.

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
  tags). The tag is validated against
  `^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$` before any build or publish;
  invalid tags fail the run and publish nothing.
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
2. Pick the next `0.x.y` version; tag `main`: `git tag -a v0.1.0 -m "v0.1.0"`
   and push the tag: `git push origin v0.1.0`.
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

*This live checklist has not been run yet: no `v*` tag has been pushed and no
GitHub Release has been created; the first release cut is pending maintainer
verification. It applies once `.github/workflows/release.yml` is merged to the
default branch (`main`): GitHub Actions only discovers and lists workflows
present on the default branch.*

Replace `v0.1.0` below with the release tag being cut (`vMAJOR.MINOR.PATCH`,
optionally a prerelease suffix such as `v0.2.0-rc.1`). Run from a clean
checkout of `main`.

### Preflight

```bash
git switch main
git pull --ff-only
git status --short    # expect no output: clean working tree
git rev-parse HEAD    # note this SHA: the commit being released
git ls-remote --tags origin "refs/tags/v0.1.0"   # expect no output: tag not pushed yet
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
do not run it). Tags not matching
`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$` fail validation before anything
is built or published.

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

## Follow-ups

- npm wrapper package and publish automation (issue #44).
- pip wrapper package and publish automation (issue #45).
- First tagged release and end-to-end install verification on each OS
  (pending maintainer).
- Optional later hardening: artifact attestations / signing; not required
  for the first releases because checksums are published alongside.
