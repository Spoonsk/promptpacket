# Release process — sketch

*Status: **Sketch**. Release = git tag; changelog = GitHub release notes.
Publishing automation for the npm and pip wrappers is not set up yet and is a
follow-up issue. CI currently builds, tests and cross-compiles artifacts
uploaded to the workflow run (`.github/workflows/ci.yml`).*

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

`promptreceipts --version` prints `promptreceipts v0.1.0`.

## Release artifacts

Each release produces static (`CGO_ENABLED=0`) binaries for the full matrix —
linux, darwin and windows on amd64 and arm64:

- `promptreceipts_<version>_<goos>_<goarch>[.exe]`
- `SHA256SUMS` covering every binary (used by the config-pin installer and
  wrappers to verify downloads).

CI's `cross-compile` job already builds this matrix with the tag-injected
version when a tag is pushed and uploads one artifact per target; the release
job builds on that.

## Release steps (sketch)

1. Confirm `main` is green and the release notes material is ready.
2. Pick the next `0.x.y` version; tag `main`: `git tag -a v0.1.0 -m "v0.1.0"`
   and push the tag.
3. CI (tag push) cross-compiles all six binaries with the tag injected,
   writes `SHA256SUMS`, and creates a GitHub Release for the tag with
   auto-generated release notes (the changelog) and the binaries + checksums
   attached. This workflow is still a follow-up; today's CI produces the
   artifacts on the workflow run.
4. **npm thin wrapper** (follow-up automation): publish `promptreceipts` at
   the same version (without the `v` prefix, e.g. `0.1.0`) once, exposing the
   `promptreceipts` bin. Sketch: the thin JS entry resolves the matching
   binary — either via per-platform optional-dependency packages or a
   post-install download verified against `SHA256SUMS` — and execs it, never
   reimplementing redaction. Consumed as an exact dev dependency.
5. **pip thin package** (follow-up automation): publish `promptreceipts` at
   the same version, exposing the CLI and resolving the matching verified
   binary (platform wheels or install-time download checked against
   `SHA256SUMS`). Consumed as an exact requirement pin.
6. **Config pin / skill**: no separate publish. Non-Node/non-Python repos pin
   the version in `.promptreceipts.json`; the hook installer fetches and
   verifies the matching release binary. The review skill ships inside the
   binary at the same version and `init` installs it at that version (see
   [init-design.md](init-design.md)).
7. **Verify**: on each OS run `promptreceipts --version` and confirm the
   version matches the tag; smoke-test `--help` and an install through each
   wrapper on a scratch repo.

## Follow-ups

- Tag-triggered GitHub Release creation with checksums + generated notes.
- npm wrapper package and publish automation.
- pip wrapper package and publish automation.
- Optional later hardening: artifact attestations / signing; not required
  for the first releases because checksums are published alongside.
