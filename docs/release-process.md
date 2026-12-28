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

**Live leg pending maintainer:** the workflow was added without pushing a tag
or creating a GitHub Release. Cutting the first `v*` tag exercises the live
workflow run, generated release notes, asset upload and the install
instructions end to end.

## Follow-ups

- npm wrapper package and publish automation (issue #44).
- pip wrapper package and publish automation (issue #45).
- First tagged release and end-to-end install verification on each OS
  (pending maintainer).
- Optional later hardening: artifact attestations / signing; not required
  for the first releases because checksums are published alongside.
