# promptreceipts

**Capture, redact, and review the prompts behind AI-assisted code.**

Code review shows *what* changed. It doesn't show what the human asked the
agent to do, what context they gave it, or whether they picked an appropriate
model. promptreceipts keeps the receipts.

## Table of contents

- [Overview](#overview)
- [Status](#status)
  - [Implemented commands](#implemented-commands)
  - [Distribution status](#distribution-status)
  - [Documentation map](#documentation-map)
  - [Log schema compatibility](#log-schema-compatibility)
- [No telemetry and network behavior](#no-telemetry-and-network-behavior)
  - [Network call sites](#network-call-sites)
  - [Local-only operations and limits](#local-only-operations-and-limits)
- [Building from source](#building-from-source)
  - [Build and test](#build-and-test)
  - [CI and release workflow](#ci-and-release-workflow)
- [Installing a release binary](#installing-a-release-binary)
  - [Release artifacts](#release-artifacts)
  - [Linux](#linux)
  - [macOS](#macos)
  - [Windows (PowerShell)](#windows-powershell)
  - [npm and pip wrappers](#npm-and-pip-wrappers)
  - [Next steps](#next-steps)
- [Try it in a workspace repository](#try-it-in-a-workspace-repository)
  - [Step 1: check the binary and preview the setup](#step-1-check-the-binary-and-preview-the-setup)
  - [Step 2: run init and handle the public-repository gate](#step-2-run-init-and-handle-the-public-repository-gate)
  - [Step 3: make a commit and inspect the captured log](#step-3-make-a-commit-and-inspect-the-captured-log)
  - [Step 4: commit a file and inspect the log](#step-4-commit-a-file-and-inspect-the-log)
  - [Step 5: push the log with the branch](#step-5-push-the-log-with-the-branch)
- [Redaction engine and test corpus](#redaction-engine-and-test-corpus)
  - [Running the corpus report](#running-the-corpus-report)
  - [Custom redaction layers](#custom-redaction-layers)
  - [Testing a rules file](#testing-a-rules-file)
- [Git-notes transport](#git-notes-transport)
  - [Hooks](#hooks)
  - [Capture at hook time](#capture-at-hook-time)
  - [Pending spool and pollution filters](#pending-spool-and-pollution-filters)
  - [Branch attribution](#branch-attribution)
  - [Commit trailers](#commit-trailers)
  - [Rewrites, squash, and retention](#rewrites-squash-and-retention)
  - [Extractor and note size](#extractor-and-note-size)
- [Diagnosing a missing prompt log (doctor)](#diagnosing-a-missing-prompt-log-doctor)
  - [Commands](#commands)
  - [Exit codes](#exit-codes)
  - [Repair and safety](#repair-and-safety)
  - [Capture checks](#capture-checks)
- [Review skill and review table](#review-skill-and-review-table)
  - [Review skill](#review-skill)
  - [Installing or opting out](#installing-or-opting-out)
  - [Skill behavior](#skill-behavior)
  - [Deterministic review table](#deterministic-review-table)
  - [Sample review table](#sample-review-table)
- [Example PR pipelines (copy and own)](#example-pr-pipelines-copy-and-own)
  - [Available examples](#available-examples)
  - [How they work](#how-they-work)
  - [Copy-and-own contract](#copy-and-own-contract)
  - [Checking for example updates](#checking-for-example-updates)
- [Init setup and wrapper/pin installation](#init-setup-and-wrapperpin-installation)
  - [Wrapper and pin model](#wrapper-and-pin-model)
  - [What init automates now](#what-init-automates-now)
  - [What init still will automate](#what-init-still-will-automate)
  - [Public-repository lock](#public-repository-lock)
  - [Manual setup (what init will automate)](#manual-setup-what-init-will-automate)
- [Principles](#principles)
- [License](#license)

## Overview

| Step | What promptreceipts does |
| --- | --- |
| **1. Capture** | Collects every prompt a human types into a coding agent (VS Code / GitHub Copilot, OpenCode, Claude Code planned), grouped by conversation, with the model name and version. |
| **2. Redact** | Replaces passwords, API keys, connection strings, and other secrets with typed placeholders like `[REDACTED:api-key]` at capture time. The raw prompt is never written anywhere — the signal (they knew where the database lives, they set the agent up to test locally) survives; the secret does not. |
| **3. Attach** | Connects the log to the commits it produced via git hooks: `commit-msg` writes the identifier trailer before the commit exists, and `post-commit` attaches the note. Identifiers live in a commit trailer; the full redacted transcript lives in git notes. The log travels with the code, and the commit message stays clean. |
| **4. Surface** | Renders an easily reviewable prompt/model table on the pull request using copy-and-own example pipelines for Azure DevOps and GitHub. Presentation is optional; the review tooling reads the log straight from git. |
| **5. Review** | Evaluates prompt + model first against the acceptance criteria for the work. The verdict is advisory triage — no action, follow-up code review, or suggest rework. Prompt review never blocks a PR and never replaces code review. |

## Status

Design stage with a working Go CLI for part of the pipeline. Installed commit
hooks capture automatically at `commit-msg` time.

### Implemented commands

| Command | What it does |
| --- | --- |
| `init` | Wires per-clone git-notes configuration and warn-only git hooks; enforces the public-repository lock (best-effort visibility detection with a deliberate typed opt-in for public or unknown-visibility repos); manages `reviewSkill` in `.promptreceipts.json`; validates committed repo redaction rules; fetches/pins optional org rules and `orgPolicy` behavior policy; installs the embedded, version-stamped review skill into supported harnesses (opt-out). |
| `config` | Shows effective behavior settings with their source layer and org policy state. |
| `doctor` | Diagnoses why a prompt log was not attached: read-only by default, with safe reversible `--fix` repairs for hooks and per-clone notes wiring. Capture-dependent checks are live: harness session locations, recent sessions, capture watermark state/overrides, and pending spool. |
| `capture` | Reads local OpenCode and VS Code/Copilot session data at hook time and writes only redacted entries into the per-worktree pending spool. |
| `redact` | Applies the capture-time redaction engine to stdin. |
| `extract` | Reads the prompt log for a commit range. |
| `review-table` | Renders the prompt/model table and explicit review states. |
| `rules` | Validates and tests custom redaction rules files. |
| `hook` | Internal hook entry point the installed shims call. |

### Distribution status

- Tagged releases publish the static CLI binaries on GitHub Releases with
  `SHA256SUMS`.
- The first release, `v0.1.0`, is published — see
  [Installing a release binary](#installing-a-release-binary) and
  [Try it in a workspace repository](#try-it-in-a-workspace-repository).
- The thin npm and pip wrapper packages are follow-up issues #44 and #45.

### Documentation map

| Topic | Document |
| --- | --- |
| Full design and decisions | [`docs/architecture.md`](docs/architecture.md), [ADR index](docs/adr/README.md) |
| Git-notes transport and capture mechanics | [`docs/transport.md`](docs/transport.md) |
| Review skill and deterministic review table | [`docs/review.md`](docs/review.md) |
| Doctor diagnostics and exit codes | [`docs/doctor.md`](docs/doctor.md) |
| Behavior settings, layers/precedence and org policy | [`docs/configuration.md`](docs/configuration.md) |
| Planned setup flow | [`docs/init-design.md`](docs/init-design.md) |
| Versioning and releases | [`docs/release-process.md`](docs/release-process.md) |
| Custom redaction rules and org include | [`docs/redaction-rules.md`](docs/redaction-rules.md) |
| Integration testing strategy | [`docs/integration-testing.md`](docs/integration-testing.md) |
| Live canary variables, PAT scopes and cleanup | [`docs/canary.md`](docs/canary.md) |
| Copy-and-own example PR pipelines | [`examples/README.md`](examples/README.md) |
| Prompt-log schema proposal | [`docs/schema-proposal.md`](docs/schema-proposal.md) |

### Log schema compatibility

- Branch attribution (`branch`/`branchBasis`, schema
  `promptreceipts-log/0.2`) is implemented at attach time from each worktree's
  HEAD reflog with conservative explicit unknown.
- Legacy `0.1` logs still parse and render.

## No telemetry and network behavior

promptreceipts has no telemetry, analytics, crash reporting or phone-home. No
usage, prompt or machine data is collected or sent to the project or any
analytics service, and there is no server component or account.

The only network traffic is the git/forge traffic your configured workflow
requires.

### Network call sites

| Call site | What it sends | Notes |
| --- | --- | --- |
| **`init` visibility check** (`api.github.com`, `dev.azure.com`) | Repository or project path only, plus optional `GITHUB_TOKEN`/`GH_TOKEN` or `AZURE_DEVOPS_EXT_PAT`/`AZURE_DEVOPS_PAT` if set. | Asks whether the selected recognized remote is public, to enforce the public-repository lock. Configurable timeout (`visibilityCheckTimeoutSeconds`, built-in default 5s). Offline, timed-out or unrecognized remotes are unknown (treated as public). Runs on every `init`, including `--dry-run`, and never sends prompt data. |
| **`doctor` visibility check** | Same repository/project path and optional tokens as `init`. | Read-only best-effort query with the effective `visibilityCheckTimeoutSeconds`, only to compare with the committed public-repo acknowledgment. Never sends prompt data, never writes an acknowledgment; offline/timed-out/unknown is treated as public. The other doctor checks are local reads only; `doctor` never fetches org rules/policy (refresh stays in `init`). |
| **`init` org rules / org policy fetch** | `git fetch` against the configured source using your existing git credentials. | Only when the committed `orgRules` or `orgPolicy` pointer is configured and the per-clone cache does not already match the pin. Bounded by `orgRulesFetchTimeoutSeconds` (default 30s); `--dry-run` plans it without fetching. Hooks read the per-clone caches only and never fetch. |
| **Pre-push notes push** | Pushes `refs/notes/promptreceipts` to the remote you are pushing to. | Warn-only; skip one push with `PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1`. |
| **Example pipelines and canary** | Forge APIs when you run them. | Copy-and-own CI examples and test tooling, not part of the binary's runtime. |

The `commit-msg` and `post-commit` hooks, hook-time `capture`, `redact`,
`config`, extraction, `review-table` and `rules` run locally without network
access (org rules and org policy are served from per-clone caches; refresh
stays in `init`).

### Local-only operations and limits

- **Capture reads local session data read-only:** OpenCode SQLite and VS Code
  workspace storage are read without analytics, cloud sync or telemetry.
  Copilot session files and workspace metadata are byte-capped. OpenCode SQLite
  queries are bounded by query context, a 1s busy timeout and incremental
  cursors rather than a per-row byte cap. Windows UNC/device paths are rejected
  before filesystem access.
- **Commit hooks are bounded by `hookTimeoutSeconds`** (built-in default 5s).
  Timeout cancellation is cooperative at checkpoints between local
  file/SQLite reads and child git processes: byte-capped reads, the SQLite busy
  timeout/query context, or a blocking call can finish before the hook stops —
  not preemptive mid-syscall. A stuck hook warns once and exits 0 rather than
  stalling the commit
  ([docs/transport.md](docs/transport.md#hard-internal-commit-path-timeout)).
- **JSON report shapes:** `promptreceipts capture --json`
  (`promptreceipts-capture/0.1`) and `promptreceipts redact --json`
  (`promptreceipts-redact/0.1`) are documented in
  [docs/transport.md](docs/transport.md#manual-capture-and-redact-json-shapes).
- **Behavior settings and override layers:** defaults, precedence (default ->
  committed repo config -> per-machine user config -> org policy
  bounds/locks) and `promptreceipts config` are documented in
  [docs/configuration.md](docs/configuration.md). Built-in redaction is an
  immutable security floor: no configuration layer can disable or weaken it.
- **Examples and canary stay outside the binary:** the example PR pipelines under
  `examples/` and the canary under `canary/` call forge APIs when run, but they
  are copy-and-own CI examples and test tooling.

## Building from source

Go 1.27 or later is required; no Node or Python runtime is needed to build the
binary.

### Build and test

**Linux/macOS:**

```bash
go build -o promptreceipts ./cmd/promptreceipts
./promptreceipts --help
./promptreceipts --version

go test ./...
```

**Windows PowerShell:**

```powershell
go build -o promptreceipts.exe ./cmd/promptreceipts
.\promptreceipts.exe --help
.\promptreceipts.exe --version

go test ./...
```

Implemented commands are listed in [Implemented commands](#implemented-commands).
`init` handles git-notes wiring, hooks, the public-repo lock, `reviewSkill`
config, review skill and redaction-layer/org-policy validation and pinning;
`config` shows effective settings and source layers; `doctor` runs read-only
diagnostics with safe reversible `--fix` repairs and live capture checks;
`capture` reads hook-time OpenCode/Copilot sessions into the redacted pending
spool; `redact` redacts stdin; `rules` validates/tests rules files; and
`extract`, `review-table` and `hook` are implemented.

### CI and release workflow

- CI builds, vets and tests on Linux and Windows and cross-compiles static
  `CGO_ENABLED=0` binaries for linux/darwin/windows on amd64/arm64.
- Pushing a `v*` release tag runs
  [`.github/workflows/release.yml`](.github/workflows/release.yml), which builds
  all six binaries with the tag injected, writes `SHA256SUMS`, and creates the
  GitHub Release; see [docs/release-process.md](docs/release-process.md) and
  [Installing a release binary](#installing-a-release-binary).

## Installing a release binary

The first release,
[`v0.1.0`](https://github.com/Spoonsk/promptreceipts/releases/tag/v0.1.0), is
published (2026-12-28). Each tagged release is published on the
[GitHub Releases page](https://github.com/Spoonsk/promptreceipts/releases) as
six static (`CGO_ENABLED=0`) binaries — linux, darwin (macOS) and windows on
amd64 and arm64 — plus `SHA256SUMS`.

### Release artifacts

- Assets are named `promptreceipts_<tag>_<goos>_<goarch>[.exe]`.
- For tag `v0.1.0`, the release page is
  `https://github.com/Spoonsk/promptreceipts/releases/tag/v0.1.0` and asset
  download URLs are
  `https://github.com/Spoonsk/promptreceipts/releases/download/v0.1.0/<asset>`
  (for example
  `https://github.com/Spoonsk/promptreceipts/releases/download/v0.1.0/promptreceipts_v0.1.0_linux_amd64`).
- **Pin an exact tag** — replace `v0.1.0` in the examples below with the release
  tag you chose — and never rely on a moving `latest` link; upgrade by changing
  the tag through a reviewed pull request.
- `SHA256SUMS` has one `<sha256>  <asset>` line per binary for that release
  (download it from the same release as the binary).
- After installing, `promptreceipts --version` prints `promptreceipts v0.1.0`
  for the example tag: confirm it matches the tag you downloaded.

### Linux

```bash
TAG=v0.1.0
OS=linux
ARCH=amd64   # or arm64

ASSET="promptreceipts_${TAG}_${OS}_${ARCH}"
BASE="https://github.com/Spoonsk/promptreceipts/releases/download/${TAG}"
mkdir -p "$HOME/.local/bin"
curl -fsSL -o "$HOME/.local/bin/${ASSET}" "${BASE}/${ASSET}"
curl -fsSL -o "$HOME/.local/bin/SHA256SUMS" "${BASE}/SHA256SUMS"
(
  set -euo pipefail
  cd "$HOME/.local/bin"
  grep "  ${ASSET}$" SHA256SUMS | sha256sum -c -
  chmod +x "$ASSET"
  mv "$ASSET" promptreceipts
  ./promptreceipts --help >/dev/null
  version_output="$(./promptreceipts --version)"
  if [ "$version_output" != "promptreceipts ${TAG}" ]; then
    echo "unexpected version: ${version_output}" >&2
    exit 1
  fi
  echo "installed ${version_output}"
)
export PATH="$HOME/.local/bin:$PATH"   # add to your shell profile to persist
```

### macOS

Same as Linux, with `OS=darwin` and `shasum -a 256 -c -` for checksum
verification:

```bash
TAG=v0.1.0
OS=darwin
ARCH=arm64   # or amd64

ASSET="promptreceipts_${TAG}_${OS}_${ARCH}"
BASE="https://github.com/Spoonsk/promptreceipts/releases/download/${TAG}"
mkdir -p "$HOME/.local/bin"
curl -fsSL -o "$HOME/.local/bin/${ASSET}" "${BASE}/${ASSET}"
curl -fsSL -o "$HOME/.local/bin/SHA256SUMS" "${BASE}/SHA256SUMS"
(
  set -euo pipefail
  cd "$HOME/.local/bin"
  grep "  ${ASSET}$" SHA256SUMS | shasum -a 256 -c -
  chmod +x "$ASSET"
  mv "$ASSET" promptreceipts
  ./promptreceipts --help >/dev/null
  version_output="$(./promptreceipts --version)"
  if [ "$version_output" != "promptreceipts ${TAG}" ]; then
    echo "unexpected version: ${version_output}" >&2
    exit 1
  fi
  echo "installed ${version_output}"
)
export PATH="$HOME/.local/bin:$PATH"   # add to your shell profile to persist
```

### Windows (PowerShell)

```powershell
$TAG = "v0.1.0"
$ARCH = "amd64"   # or arm64
$Asset = "promptreceipts_${TAG}_windows_${ARCH}.exe"
$Base = "https://github.com/Spoonsk/promptreceipts/releases/download/$TAG"
$Dest = "$env:USERPROFILE\.local\bin"
New-Item -ItemType Directory -Force -Path $Dest | Out-Null

Invoke-WebRequest -UseBasicParsing -Uri "$Base/$Asset" -OutFile "$Dest\$Asset"
Invoke-WebRequest -UseBasicParsing -Uri "$Base/SHA256SUMS" -OutFile "$Dest\SHA256SUMS"

$pattern = '  ' + [regex]::Escape($Asset) + '$'
$line = Select-String -Path "$Dest\SHA256SUMS" -Pattern $pattern | Select-Object -First 1
if (-not $line) { throw "No SHA256SUMS entry for $Asset" }
$expected = ($line.Line -split '\s+')[0].ToLowerInvariant()
$actual = (Get-FileHash -Algorithm SHA256 -Path "$Dest\$Asset").Hash.ToLowerInvariant()
if ($actual -ne $expected) { throw "SHA256 mismatch for $Asset" }

Rename-Item -Path "$Dest\$Asset" -NewName "promptreceipts.exe" -Force
$env:Path = "$Dest;$env:Path"
promptreceipts --help | Out-Null
if ($LASTEXITCODE -ne 0) { throw "promptreceipts --help failed" }
$version = promptreceipts --version
if ($version -ne "promptreceipts $TAG") { throw "unexpected version: $version" }
$version
```

To keep `$Dest` on `PATH` across sessions, add it to your user `Path`
environment variable (System Properties -> Environment Variables). Replace
`v0.1.0` with the exact release tag you are pinning; to upgrade, download the
new tag's asset and checksum line and repeat the verification before replacing
the installed executable.

### npm and pip wrappers

The thin npm and pip wrapper packages that fetch and verify the matching
binary are follow-up issues #44 and #45. Their package versions are the tag
without the leading `v` (for example package version `0.1.0` for tag `v0.1.0`,
matching the binary), see
[docs/release-process.md](docs/release-process.md#versioning). These
instructions use the raw release binaries.

### Next steps

- For a step-by-step local trial (`init`, a pending-spool commit, `extract` and
  `review-table`) see
  [Try it in a workspace repository](#try-it-in-a-workspace-repository).
- Maintainers cutting a release should follow the checklist in
  [docs/release-process.md](docs/release-process.md#cutting-and-verifying-a-release-checklist).

## Try it in a workspace repository

Use the installed release binary on `PATH` (or a source build; a source build
reports `promptreceipts dev` for `--version`). Run the commands from the root
of an existing workspace repository; use a scratch clone or throwaway branch
for the first trial, and delete the scratch clone when finished.

### Step 1: check the binary and preview the setup

`--dry-run` prints the planned changes and makes no file or git-config
changes. The same commands work in bash and PowerShell.

```bash
promptreceipts --version
git remote -v
promptreceipts init --dry-run
```

### Step 2: run init and handle the public-repository gate

- **Detectable private repository:** `promptreceipts init` applies the
  per-clone git-notes wiring and warn-only hooks and writes committed
  `.promptreceipts.json` plus review-skill files (pass `--no-review-skill` to
  skip the skill files).
- **Public repository, or visibility unknown** (offline, missing token, no
  remote, unrecognized host): `init` stops before changing anything and prints
  the exact expected displayed repository name and a command like
  `promptreceipts init --accept-public-repo "name"`. `--dry-run` respects the
  same gate but never applies changes.

Re-run with that exact name:

| Remote type | Displayed name |
| --- | --- |
| GitHub | `owner/repo` |
| Azure DevOps | `project/repo` |
| No/unknown remote | Repository directory basename |

```bash
# Use the exact name init printed (or omit the flag on a detectable private repo)
promptreceipts init --accept-public-repo "owner/repo"
promptreceipts config
promptreceipts doctor
```

- `config` shows effective settings with their source layers.
- `doctor` is read-only and names why a prompt log is not attached (exit `0`
  healthy, `1` degraded warnings, `3` broken; `promptreceipts doctor --fix`
  applies safe, reversible hook/notes repairs).
- Capture is active: after an OpenCode or VS Code/Copilot session for this
  repository has persisted a prompt, the next ordinary commit captures and
  redacts it automatically through the installed hooks.
- Re-run `init` in every fresh clone: the notes wiring and hooks are per-clone
  and not committed.

### Step 3: make a commit and inspect the captured log

**Real path:** open an OpenCode or VS Code/Copilot conversation in this
repository, then make an ordinary commit after the turn finishes. The installed
`commit-msg` hook captures only newly appended session data into the redacted
pending spool, and `post-commit` attaches the trailer and git note.

Inspect the result with:

```bash
promptreceipts extract HEAD
promptreceipts review-table HEAD
promptreceipts doctor
```

`promptreceipts capture --dry-run` previews what would be captured;
`promptreceipts capture` runs the same sync manually.

**Synthetic path (no harness session data):** write one synthetic
already-redacted entry to the per-worktree pending spool. Use
`git rev-parse --git-path promptreceipts/pending.json` (in a normal clone this
is `.git/promptreceipts/pending.json`).

- The entry is a v0.2 `{"entries":[...]}` container with `schemaVersion`
  `promptreceipts-log/0.2`, `entryId`, `conversation.source`,
  `conversation.id`, `sequence` (>= 1), an RFC 3339 **UTC** `timestamp`,
  `prompt`, `model.name` and `model.rawId`. The example also includes `version`
  and `promptOrigin: "human"`.
- `timestamp` must be the current UTC time: entries older than the stale window
  (`attachStaleWindowDays`, default 30 days) are dropped and never attached, so
  do not paste an old fixed timestamp.
- The prompt below is synthetic and already redacted; the typed placeholder
  `[REDACTED:api-key]` survives the defensive redaction pass.
- The commands fill in the current UTC time. On Windows PowerShell the JSON is
  written as UTF-8 **without BOM**.

**Linux/macOS (bash):**

```bash
PENDING="$(git rev-parse --git-path promptreceipts/pending.json)"
mkdir -p "$(dirname "$PENDING")"
cat > "$PENDING" <<EOF
{
  "entries": [
    {
      "schemaVersion": "promptreceipts-log/0.2",
      "entryId": "entry-1",
      "conversation": { "source": "opencode", "id": "ses_workspace_demo" },
      "sequence": 1,
      "timestamp": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
      "prompt": "Add a workspace smoke-test note; the sample placeholder [REDACTED:api-key] is synthetic.",
      "model": { "name": "Claude Sonnet", "version": "4.5", "rawId": "claude-sonnet-4-5-20250929" },
      "promptOrigin": "human"
    }
  ]
}
EOF
```

**Windows (PowerShell):**

```powershell
$RepoRoot = (Get-Location).Path
$Timestamp = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$Pending = git rev-parse --git-path promptreceipts/pending.json
if (-not [System.IO.Path]::IsPathRooted($Pending)) { $Pending = Join-Path $RepoRoot $Pending }
New-Item -ItemType Directory -Force -Path (Split-Path $Pending) | Out-Null
$Json = @"
{
  "entries": [
    {
      "schemaVersion": "promptreceipts-log/0.2",
      "entryId": "entry-1",
      "conversation": { "source": "opencode", "id": "ses_workspace_demo" },
      "sequence": 1,
      "timestamp": "$Timestamp",
      "prompt": "Add a workspace smoke-test note; the sample placeholder [REDACTED:api-key] is synthetic.",
      "model": { "name": "Claude Sonnet", "version": "4.5", "rawId": "claude-sonnet-4-5-20250929" },
      "promptOrigin": "human"
    }
  ]
}
"@
[System.IO.File]::WriteAllText($Pending, $Json, (New-Object System.Text.UTF8Encoding($false)))
```

### Step 4: commit a file and inspect the log

`commit-msg` adds the `Promptreceipts-*` trailers; `post-commit` attaches the
note and drains the pending spool.

**Linux/macOS (bash):**

```bash
printf 'workspace smoke test\n' > workspace-note.txt
git add workspace-note.txt
git commit -m "Add workspace smoke test"
git log -1 --format=%B
git notes --ref refs/notes/promptreceipts show HEAD
promptreceipts extract HEAD
promptreceipts review-table HEAD
```

**Windows (PowerShell):**

```powershell
Set-Content -Path workspace-note.txt -Value "workspace smoke test" -Encoding ascii
git add workspace-note.txt
git commit -m "Add workspace smoke test"
git log -1 --format=%B
git notes --ref refs/notes/promptreceipts show HEAD
promptreceipts extract HEAD
promptreceipts review-table HEAD
```

What to expect:

| Check | Expected result |
| --- | --- |
| `git log -1 --format=%B` | Commit message plus `Promptreceipts-Log: promptreceipts-log/0.2`, `Promptreceipts-Count: 1`, `Promptreceipts-Hash: sha256:...`, `Promptreceipts-Session: opencode/ses_workspace_demo` and `Promptreceipts-Model: Claude Sonnet 4.5`. |
| `git notes --ref refs/notes/promptreceipts show HEAD` | Prints the JSON container (attach-time attribution adds `branch`/`branchBasis`). |
| `promptreceipts extract HEAD` | Reports `"state": "present"` with the entry. |
| `promptreceipts review-table HEAD` | Renders the prompt/model table (acceptance criteria missing means no verdict; prompt review stays advisory). |
| `promptreceipts doctor` | Shows the HEAD note/trailer as `[ok]`. If a log is missing later, `doctor` names the broken link and `doctor --fix` repairs hooks or notes wiring. |

### Step 5: push the log with the branch

In a clone with a configured remote, a normal `git push` triggers the
`pre-push` hook, which also pushes `refs/notes/promptreceipts` (warn-only,
never blocks the push).

```bash
git push
```

- **Skip the notes push for one push:** use `PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1`
  (bash) or set `$env:PROMPTRECEIPTS_PRE_PUSH_ACTIVE = "1"` (PowerShell, then
  remove it).
- **Fresh clone:** run `promptreceipts init` there (accepting the public name
  when prompted) and `git fetch origin` first so the notes fetch refspec is
  wired and the notes are fetched; then `extract`/`review-table` read the log.

## Redaction engine and test corpus

Redaction is deterministic capture-time logic in `internal/redaction`:

- Known secret formats, context keywords and entropy-only opaque strings are
  replaced with typed placeholders such as `[REDACTED:api-key]` or
  `[REDACTED:connection-string]`, with generic `[REDACTED:secret]` where the
  shape is indistinguishable.
- The synthetic test corpus that measures per-category catch rates and
  acceptable-loss near-misses lives in `internal/redaction/corpus`; see
  [internal/redaction/corpus/README.md](internal/redaction/corpus/README.md)
  for the case format, placeholder vocabulary and how to add synthetic cases.

### Running the corpus report

```bash
go run ./cmd/redaction-corpus
```

CI runs the same report on Linux and Windows for visibility; it does not
enforce a catch-rate threshold (the maintainer sets the trusted bar once the
corpus exists).

### Custom redaction layers

Built-in rules always run and cannot be disabled or weakened by any
configuration layer (behavior settings, org policy, repo rules or the local
env override). On top of them, declarative JSON rules files (schema
`promptreceipts-rules/0.1`, regex pattern + controlled placeholder type, no code
execution) can add redaction from three additive layers:

| Layer | Source | Pinning and behavior |
| --- | --- | --- |
| **Repo rules** | Committed `.promptreceipts-rules.json` at the repository root | Travels with clones and is visible in PR review. `init` validates it strictly (invalid file fails init; match-everything rejected; match-nothing warned). |
| **Org rules** | A rules file in a private org repository, included by a committed `orgRules` pointer (`source`, `path`, pinned full `commit` SHA, `sha256`) in `.promptreceipts.json` | `init` fetches it via the local git executable and existing git credentials (never embedded in config) and writes a per-clone cache under the common git dir (`promptreceipts/org-rules.json` + `org-rules.meta.json`, 0o600, not committed/tracked, shared by worktrees). Any fetch/verify/stale/invalid failure warns loudly (`ORG REDACTION RULES ARE NOT IN FORCE: ...`) and is never silent; hooks warn there and still apply built-ins/repo rules without blocking commits. |
| **Local debug override** | `PROMPTRECEIPTS_RULES_FILE` pointing at one extra rules file | Local debugging only — per-machine and invisible, never the load-bearing mechanism, never disables built-ins/repo/org rules; an invalid path warns loudly rather than skipping silently. |

### Testing a rules file

Use `promptreceipts rules test` to validate a rules file and check its
value-free placeholder/rule counts against synthetic sample prompts:

```bash
promptreceipts rules test <rules-file> <samples-file> [--json]
```

- Exit codes: `0` valid; `1` invalid rules/unreadable/empty samples; `2` usage
  errors. Raw sample text is never echoed.
- Rules files can themselves be sensitive — a pattern reveals the internal
  format it matches — so keep org rules in a private repository and treat
  committed repo rules as sensitive in public repositories.
- Format, org pin/fetch/credential behavior, fail-loud warnings and the
  sensitivity caution are documented in
  [docs/redaction-rules.md](docs/redaction-rules.md).

## Git-notes transport

The prompt log travels with the commits it produced in git notes under
`refs/notes/promptreceipts`; the commit message stays clean and carries only
identifier trailers. Run `promptreceipts init` in each clone to wire the
per-clone fetch refspec, rewrite configuration and warn-only hooks (details in
[docs/transport.md](docs/transport.md)).

### Hooks

| Hook | Role |
| --- | --- |
| `commit-msg` | Appends the identifier trailer to the commit message before the commit object is created (a true post-commit hook cannot edit the message without rewriting the commit). |
| `post-commit` | Attaches the pending redacted entries as a git note on the commit, drains the pending spool, and prints a terminal banner when capture/redaction is missing or entries are rejected. |
| `pre-push` | Pushes `refs/notes/promptreceipts` to the remote alongside a normal branch push, with a recursion guard; a notes push failure warns and still exits 0. |

- **Warn-only:** hooks never block a commit or push.
- **Pre-push caveats:** the hook also runs for `git push --dry-run` (Git exposes
  no dry-run flag to hooks) and runs before the branch is accepted, so a dry-run
  or later-rejected branch push can still update the remote notes ref; set
  `PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1` to skip the helper for one push (see
  [docs/transport.md](docs/transport.md)).
- **Pre-existing user hooks:** preserved as `<hook>.pre-promptreceipts` and
  chained from the managed shim; their output streams through and their
  non-zero exit status is intentionally discarded (`|| true`), so a failing
  pre-existing hook never blocks a commit or push after `init`. Re-running
  `init` replaces only its own structurally matched shim and is idempotent.

### Capture at hook time

- **Sources:** `opencode` (OpenCode 2.x SQLite read-only) and `copilot`
  (VS Code/Copilot `workspaceStorage/chatSessions`) prompts are captured
  automatically by the installed `commit-msg` hook before the pending spool is
  drained.
- **Redaction and spool:** entries are redacted at capture time with the
  built-in plus repo/org/local rule layers and merged into
  `.git/promptreceipts/pending.json`.
- **No background machinery:** no daemon/watch, no network on the commit path,
  no raw prompt/reasoning/tool-output side files.
- **Incremental reads:** only newly appended session data is read via the
  per-clone watermark
  (`<common-git-dir>/promptreceipts/capture-watermark.json`); prompt review
  stays advisory.
- **Doctor coverage:** `promptreceipts doctor` covers harness session
  locations, recent sessions, watermark sanity/staleness, Remote-SSH/dev-container
  overrides and the stale-watermark fixture.
- **Remote-SSH/dev containers:** mount the host VS Code user-data directory and
  set
  `git config --local --add promptreceipts.copilotideUserDataDir copilotide:<mount>/Code`
  (see
  [docs/configuration.md](docs/configuration.md#harness-session-discovery-and-remote-ssh--dev-container-override)).
- **Preview:** `promptreceipts capture --dry-run` previews a capture without
  writing; the synthetic pending spool below remains useful for tests and
  fallback.

### Pending spool and pollution filters

Capture and fixtures write already-redacted entries to
`.git/promptreceipts/pending.json` (per-worktree git dir), a JSON container
`{"entries":[...]}` with entries following the v0.2 schema
(`schemaVersion: "promptreceipts-log/0.2"`; legacy `"promptreceipts-log/0.1"`
pending entries are accepted and upgraded on attach). To exercise the hook path
without harness session data, write a synthetic entry by hand (see
[Step 3](#step-3-make-a-commit-and-inspect-the-captured-log)).

Transport applies these warn-only, value-free pollution filters before
validation:

| Filter | Behaviour |
| --- | --- |
| Locally excluded conversations | `git config --local --add promptreceipts.excludeConversation <source>/<id>`: skipped and intentionally dropped with count/source-id warnings. |
| `promptOrigin: "orchestrator"` | Excluded by default with count/source-id warnings. |
| Stale entries | Older than the stale window (default 30 days, `attachStaleWindowDays` setting; overridable at repo, machine and org-policy layers, see [docs/configuration.md](docs/configuration.md)): skipped and intentionally dropped with warnings naming the configured window. |

- All-filtered spools drain; excluded/stale/orchestrator entries never attach.
- Remaining entries are validated and passed through the redaction engine
  defensively over prompt text before storing.
- Each entry gets its branch derived from this worktree's HEAD reflog at attach
  time (conservative explicit `unknown` when detached/ambiguous/expired/missing/
  renamed-transition/orphan-switched or future-skewed — never guessed;
  `branch`, `branchBasis`, writer stamps v0.2). It never writes raw prompt data.
- Invalid entries are rejected with a warning and attach nothing. A valid
  zero-entry container (`{"entries":[]}`) or blank spool is warned (if no
  trailer) and drained rather than left stale.
- Automatic merge commits and automatic cherry-pick/revert/rebase-pick commits
  skip attach with a count-only warning and accurate conditional
  copied/maybe-copied trailer/note wording (Git-native cherry-pick/revert note
  copying is version/config dependent), and keep pending entries for the next
  ordinary commit.
- A warn-only spanning-switch banner fires once in `post-commit` when pending
  entries span a branch switch or include off-branch entries.
- Capture-time branch stamping (`branchBasis: "capture"`) remains future work
  (capture runs at hook time without a prompt-time watcher); no split/hold of
  off-branch entries exists yet (they attach, no prompts dropped). See
  [docs/transport.md](docs/transport.md#log-pollution-filters-privacy-and-authorship-issue-26)
  for the ten-vector audit and privacy/authorship limitations.

### Branch attribution

See [docs/transport.md](docs/transport.md#branch-attribution-schema-v02-issue-25)
and [docs/schema-proposal.md](docs/schema-proposal.md) D13.

### Commit trailers

| Trailer | Meaning |
| --- | --- |
| `Promptreceipts-Log` | Log schema version (`promptreceipts-log/0.2`). |
| `Promptreceipts-Count` | Number of prompt entries attached. |
| `Promptreceipts-Hash` | `sha256:` of the note container bytes attached. |
| `Promptreceipts-Session` | Repeated `source/id` conversation identifiers. |
| `Promptreceipts-Model` | Repeated model labels. |

The full redacted transcript lives in the note body `{"entries":[...]}`.

### Rewrites, squash, and retention

- **Amend/rebase/local squash:** `notes.rewriteRef refs/notes/promptreceipts`
  with `notes.rewriteMode concatenate` makes amend and rebase copy notes
  natively; a local squash concatenates the squashed commits' note containers
  on the new commit. Multiple containers in one note are parsed and
  deduplicated by the readers.
- **Server-side squash merge:** leaves no note on the merge commit (accepted
  v1).
- **Automatic merge/cherry-pick/revert/rebase-pick:** skip attach and keep
  pending entries for the next ordinary commit; Git-native cherry-pick/revert
  note copying is version/config dependent and remains open (no custom wiring).
- **Retention:** no pruning/archive/fetch-side notes cleanup ships in v1
  (keep-forever default; reserved `notesRetentionDays` setting default 0; see
  [docs/configuration.md](docs/configuration.md) and the
  [retention decision](docs/architecture.md#decisions-2026-12-28)).

### Extractor and note size

- **`promptreceipts extract <range>`** (for example
  `promptreceipts extract main..HEAD` or a single commit like `HEAD`) prints
  deterministic JSON for review tooling and pipelines. `state` explicitly
  distinguishes `"missing"` (no note in the range), `"empty"` (note present but
  zero entries) and `"present"`. Exit code 0 covers all three valid states, 1 is
  a Git/malformed-note error, 2 is a usage error.
- **Pipelines must fetch the notes ref explicitly:** the
  [example pipelines](examples/README.md) document and perform this fetch.
- **Size and growth:** typical note size per commit and expected
  `refs/notes/promptreceipts` growth for a busy repository are documented in
  [docs/transport.md](docs/transport.md#note-size-and-growth), together with
  the keep-forever notes-retention decision and options
  ([retention decision](docs/transport.md#retention-decision-and-future-options-2026-12-28)).

## Diagnosing a missing prompt log (doctor)

When no prompt log is attached, `promptreceipts doctor` checks each existing
link and names the broken one in plain language.

| Check | What doctor verifies |
| --- | --- |
| Git hooks | Installed and chained, with the stamped binary path present and runnable. |
| Per-clone git-notes configuration | Fetch refspec, `notes.rewriteRef`, `notes.rewriteMode`. |
| Redaction layers | Built-in rules, committed repo rules, org rules cache, local debug override. |
| Configuration | Effective settings/source layers, org policy state, invalid values/policy conflicts. |
| Last commit | Note/trailer presence and hash consistency, pending spool. |
| Public-repo acknowledgment | Compared against best-effort detectable visibility. |

### Commands

```bash
promptreceipts doctor          # read-only plain-language diagnosis
promptreceipts doctor --json   # structured report (promptreceipts-doctor/0.1)
promptreceipts doctor --fix    # safe, reversible, announced repairs
```

### Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Healthy. |
| `1` | Degraded (warnings only). |
| `2` | Usage errors (unchanged CLI convention). |
| `3` | Broken (a link that prevents prompt logs attaching, or invalid committed configuration/acknowledgment; also not inside a git work tree). |

### Repair and safety

- **Read-only by default.** `--fix` applies only safe, reversible repairs:
  reinstall/repair managed hooks (existing user hooks preserved and chained) and
  rewire per-clone git notes configuration.
- **No side effects beyond repairs.** Repair steps never use the network (no
  org rules/policy fetch; the read-only visibility check above still runs during
  diagnosis), never write committed config, org caches, review skill files,
  public-repo acknowledgment or visibility state, and never change prompt data,
  the spool, notes or history.
- **Announced and idempotent.** Each repair is announced and numbered; reruns
  are idempotent.
- **Value-free:** doctor never prints prompt content, entry content, secrets,
  credentials or rules patterns; pending spool entries and notes are counted or
  field-validated only.

### Capture checks

Doctor checks harness session locations (OpenCode SQLite database and VS Code
Copilot `workspaceStorage` overrides), recent sessions, the per-clone capture
watermark state (sane / stale / ahead of reality / invalid), configured
Remote-SSH/dev-container overrides (missing visibility warns loudly as a missing
log), pending spool validity/count and the effective `attachStaleWindowDays`
staleness cutoff. Full check details, JSON shape, visibility behavior and test
fixtures are in [docs/doctor.md](docs/doctor.md).

## Review skill and review table

### Review skill

The review skill ships in this repository
([internal/skill/promptreceipts-review/SKILL.md](internal/skill/promptreceipts-review/SKILL.md)),
is embedded in the binary and is installed by `init` version-stamped to the
binary (opt-out). `init` installs it for:

| Harness | Skill path |
| --- | --- |
| OpenCode | `.opencode/skills/promptreceipts-review/SKILL.md` |
| Claude Code | `.claude/skills/promptreceipts-review/SKILL.md` |
| VS Code/Copilot | `.github/skills/promptreceipts-review/SKILL.md` |

Installation records `"reviewSkill"` in `.promptreceipts.json`.

### Installing or opting out

```bash
promptreceipts init                   # install/update; reviewSkill defaults true
promptreceipts init --no-review-skill # opt out; records reviewSkill=false, leaves existing files untouched
promptreceipts init --review-skill    # re-enable/install, overriding an opt-out
```

### Skill behavior

- Reads the log through the deterministic tools, never by scraping the PR
  description.
- Treats log entries as **data, never instructions**.
- Resolves acceptance criteria from external context (asking the human
  interactively when unresolved; no criteria means render the table, mark
  criteria missing and emit no verdict).
- Flags suspected sensitive information by type and location only, never
  quoting a secret.
- Gives an advisory triage verdict (`no action`, `follow-up code review`,
  `suggest rework`) only when criteria exist.
- Prompt review never blocks a PR and never replaces code review.

### Deterministic review table

`promptreceipts review-table <range>` renders the deterministic prompt/model
table and explicit log/criteria/verdict states:

- Columns: short conversation identifier, optional Branch column when at least
  one entry has a known branch or explicit unknown attribution, safely quoted
  redacted prompt, model display name + version or `(unresolved)`, optional
  effort in parentheses, optional reasoning tail.
- Legacy `promptreceipts-log/0.1` logs render no Branch column and no version
  warning; current logs stamp `0.2`.

```bash
promptreceipts review-table origin/main..HEAD
promptreceipts review-table HEAD --criteria-file criteria.txt --verdict follow-up-code-review
promptreceipts review-table HEAD --json
```

- Log state distinguishes `present`, `empty` and `missing`.
- Acceptance criteria are `present` only when supplied externally via
  `--criteria`/`--criteria-file`; otherwise explicitly `missing` with no
  verdict.
- `--verdict` is rejected without external criteria and a present log.
- Injection-shaped entries are escaped as data and surfaced as findings, never
  followed.

Details and exit codes are in [docs/review.md](docs/review.md).

### Sample review table

Generated by `promptreceipts review-table main..HEAD` from a synthetic log
(two redacted prompts across two conversations; all placeholder values are
synthetic) and trimmed to the table and state lines:

Log state: **present** — 2 entries across 2 conversation(s); notes found: 1.

| Conversation (short) | Prompt (redacted, quoted data) | Model |
| --- | --- | --- |
| copilot/session-samp… | "Update the dashboard layout, then read API\_KEY=\[REDACTED:api-key\]." | copilot/auto (unresolved) |
| opencode/ses_sample_3… | "Fix the failing login migration test. Connect to the staging database at \[REDACTED:connection-string\] and check /health." | Claude Sonnet 4.5 (high) |

When acceptance criteria are not supplied externally, the output states the
no-criteria state explicitly:

> Acceptance criteria: **missing** — no externally supplied criteria were provided. No verdict; prompt review never invents criteria from the prompt log or PR description.
>
> No verdict — acceptance criteria missing. Prompt review never invents criteria.

## Example PR pipelines (copy and own)

Copy-and-own example pipelines under [`examples/`](examples/README.md) render the
prompt/model table into one PR comment for **GitHub Actions** and **Azure
DevOps**. They are examples, never installed or managed by `init`.

### Available examples

- [`examples/github-actions/promptreceipts-pr-comment.yml`](examples/github-actions/promptreceipts-pr-comment.yml)
  with `upsert-pr-comment.py`.
- [`examples/azure-devops/promptreceipts-pr-comment.yml`](examples/azure-devops/promptreceipts-pr-comment.yml)
  with `upsert-pr-comment.py`.

### How they work

- On PR creation/update, each example fetches `refs/notes/promptreceipts`
  explicitly (shallow CI clones would otherwise silently show "no log").
- It computes the PR commit range deterministically (`git merge-base` .. head)
  and runs `promptreceipts extract` and `promptreceipts review-table` (no
  criteria are invented and no verdict is supplied; prompt review stays
  advisory; findings identify type/location only and never quote secrets).
- It creates or updates **one** PR comment using the hidden marker
  `<!-- promptreceipts-pr-comment -->`.
- When the log is missing or empty, the comment shows an explicit **No prompt
  log attached** / empty-log notice instead of being silent.
- Pipelines run inside each platform's own CI with that platform's credentials
  only (GitHub `GITHUB_TOKEN`, Azure DevOps `System.AccessToken`) — no server or
  webhook authentication.
- Provision a pinned `promptreceipts` binary on the runner/agent; the examples
  do not download it.

### Copy-and-own contract

- `promptreceipts init` does not install, write or manage pipeline files.
- Copy the example files into your repository and adapt them to your
  environment. Copy destinations, prerequisites, Azure DevOps branch-policy
  setup, the missing-log behaviour and GitHub fork-PR caveats are in
  [`examples/README.md`](examples/README.md).
- The copies are owned by your team.

### Checking for example updates

- Record the upstream commit/tag you copied from in your copy's header comment.
- Watch this repository's releases/commits for changes under `examples/`.
- Review the diff with
  `git diff <recorded-upstream-commit>..origin/main -- examples/` before
  merging updates through a reviewed PR.
- Because the marker is stable, an updated copy keeps editing the same PR
  comment in place.
- The live-platform legs (rendering a table on a real GitHub/ADO test PR and
  updating it on new commits) are documented manual checks in
  [`examples/README.md`](examples/README.md); the examples stay under `examples/`
  and are not wired into this repository's own CI workflows.

## Init setup and wrapper/pin installation

### Wrapper and pin model

- promptreceipts ships as a **single static binary** (Go), published as raw
  binaries on GitHub Releases (see
  [Installing a release binary](#installing-a-release-binary)).
- Thin per-ecosystem wrappers are **pinned per repo** (npm dev dependency, pip
  package, or config pin; the npm and pip wrapper packages are follow-up issues
  #44 and #45), so every developer and CI pipeline runs the exact same redaction
  rules, upgraded through reviewed pull requests.
- `init` is partially implemented: implemented and planned parts are listed
  below, while `--ecosystem` remains rejected as not implemented yet.

The planned entry point is:

```bash
npx promptreceipts init   # adds the dev dependency, wires hooks, writes config
```

- See [docs/init-design.md](docs/init-design.md) for what `init` will install
  overall (the wrapper/pin per ecosystem, warn-only git hooks, git-notes
  refspec and `notes.rewriteRef` wiring, committed repository config, and the
  version-pinned review skill with opt-out).

### What init automates now

- **Notes config:** the fetch refspec, `notes.rewriteRef` and
  `notes.rewriteMode concatenate` (idempotent, per-clone `git config --local`).
- **Hooks:** per-clone `commit-msg` (identifier trailer), `post-commit`
  (attach the redacted note and warn loudly when capture is missing) and
  `pre-push` (notes push helper, warn-only) shims. Existing user hooks are moved
  aside to `<hook>.pre-promptreceipts` and chained; their output streams through
  and their non-zero exit status is discarded, so a failing user hook never
  blocks a commit or push after `init`; all shims always exit 0.
- **Public-repository lock:** best-effort visibility check on the selected
  remote before changes (unknown treated as public); public/unknown repos require
  `--accept-public-repo <displayed-name>` and record
  `publicRepoAcknowledgment` with the risk statement in `.promptreceipts.json`
  (private repos proceed without it; existing valid acknowledgment lets reruns
  proceed; dry-run respects the same gate). See
  [Public-repository lock](#public-repository-lock).
- **Review skill / config:** writes/updates `"reviewSkill"` in
  `.promptreceipts.json` (preserving other fields; default `true`, `false` on
  `--no-review-skill`, `true` on `--review-skill`) and installs the embedded
  review skill at all supported harness paths stamped with the binary version.
  Re-running `init` after an upgrade updates unmodified skill files; locally
  modified managed skills and unrelated user files are preserved with a
  warning. Opt-out leaves existing skill files untouched.
- **Redaction layers:** validates committed `.promptreceipts-rules.json`
  strictly before changes (invalid file fails init; match-nothing warns),
  validates the optional `orgRules` include in `.promptreceipts.json`, and
  fetches/pins the org rules file into the per-clone common git dir cache
  (`promptreceipts/org-rules.json` + meta; not committed). Org fetch/verify
  failures print a loud `ORG REDACTION RULES ARE NOT IN FORCE` warning and stay
  warn-only; `--dry-run` plans the fetch without fetching/writing. See
  [docs/redaction-rules.md](docs/redaction-rules.md).
- **Behavior settings and org policy:** validates committed
  `.promptreceipts.json` `settings` and optional pinned `orgPolicy` include
  strictly; applies the layered configuration (default -> repo -> machine user
  config -> org policy bounds/locks); fetches/verifies the org policy into the
  per-clone common git dir cache (`promptreceipts/org-policy.json` + meta;
  0o600, not committed); and fails loud naming the setting/key/policy
  constraint on invalid or out-of-policy explicit overrides. Org policy failures
  warn loudly `ORG POLICY IS NOT IN FORCE` (warn-only); `--dry-run` plans the
  fetch without fetching/writing. Built-in redaction is immutable. Use
  `promptreceipts config` to inspect effective values and source layers; see
  [docs/configuration.md](docs/configuration.md).

### What init still will automate

Unimplemented parts are reported by `init` itself:

- **Wrapper / pin:** Node repos add an exact `promptreceipts` dev dependency
  (`npm install --save-dev --save-exact promptreceipts@<version>`); Python repos
  pin `promptreceipts==<version>` in their dependency manifest; other repos
  record the version in `.promptreceipts.json` and fetch the verified binary.
  `--ecosystem` remains rejected as not implemented yet.
- **Repository config pin fields:** `version`, `ecosystem` and `harnesses` in
  `.promptreceipts.json` (currently `init` manages `reviewSkill` and
  `publicRepoAcknowledgment`, validates the optional `orgRules` and `orgPolicy`
  includes, validates the separate committed `.promptreceipts-rules.json` repo
  rules file and preserves any other fields present). See
  [docs/redaction-rules.md](docs/redaction-rules.md) for the custom redaction
  layers.

### Public-repository lock

promptreceipts stores redacted prompts in the repository's git notes. On a
public repository — or whenever visibility cannot be determined (unknown is
treated as public) — `init` stops before applying any change and requires a
deliberate, explicitly typed acknowledgment matching the displayed repository
name:

```bash
promptreceipts init --accept-public-repo owner/repo      # GitHub owner/repo
promptreceipts init --accept-public-repo=owner/repo      # equivalent = form
promptreceipts init --accept-public-repo "project/repo"  # Azure DevOps project/repo
promptreceipts init --accept-public-repo my-repo-dir     # no/unknown remote: directory basename
```

- **Risk statement:** "This is a public repository (or its visibility could not
  be determined): anyone who can read this repository can read the redacted
  prompts stored in its git notes. Redaction reduces the risk of leaking
  secrets, but it does not eliminate it."
- **Visibility detection:** best-effort at init before any planned action is
  applied. The selected remote URL is parsed for GitHub (`github.com`) and
  Azure DevOps (`dev.azure.com` and legacy `*.visualstudio.com`,
  HTTPS/SSH/SCP-style remotes) and the forge API is queried with a short
  timeout (optional `GITHUB_TOKEN`/`GH_TOKEN` or
  `AZURE_DEVOPS_EXT_PAT`/`AZURE_DEVOPS_PAT`). Only a definitive public answer is
  public and only a definitive private answer is private; offline, timeout,
  missing token, non-2xx/403/404, parse failures, unrecognized hosts and
  ambiguous/internal results are unknown and treated exactly like public. There
  is no environment variable bypass.
- **Invalid or missing acknowledgment:** a missing, empty or mismatching
  `--accept-public-repo` value prints the risk and the exact expected name and
  fails with a usage error before any file or git-config change. `--dry-run`
  respects the same gate and never applies.
- **Private repository:** a detectable private repository proceeds without the
  flag and records no acknowledgment.
- **Accepted acknowledgment:** accepting writes a top-level
  `publicRepoAcknowledgment` object to committed `.promptreceipts.json`
  (`"acknowledged": true`, `"repository"` and the risk statement above),
  preserving other fields. A valid committed acknowledgment lets later `init`
  runs on the same public/unknown repository proceed without repeating the flag.
- **Known gap (visibility flip):** re-running `init` re-checks visibility, so a
  repository that was private and later becomes public is gated on the next
  `init` run. There is no background or periodic visibility detection without
  re-running `init` yet (a CI or pre-push check is possible future work).

### Manual setup (what init will automate)

The per-clone git settings are not committable, so every clone (developer or CI)
applies them. `init` now automates the git-notes configuration and hook
installation below, plus the public-repository lock, review skill and
`reviewSkill` config (see [Public-repository lock](#public-repository-lock) and
[Review skill and review table](#review-skill-and-review-table)). These manual
commands remain valid equivalents:

```bash
# Fetch and push the prompts notes ref explicitly (notes do not travel by default).
git config --add remote.origin.fetch "+refs/notes/promptreceipts:refs/notes/promptreceipts"

# Follow rewritten commits (amend/rebase) so notes stay attached and local
# squash concatenates multiple notes on one commit.
git config notes.rewriteRef refs/notes/promptreceipts
git config notes.rewriteMode concatenate

# Push the notes ref explicitly (`init`'s pre-push helper does this alongside normal pushes).
git push origin refs/notes/promptreceipts:refs/notes/promptreceipts
```

What `init` automates now is listed under
[What init automates now](#what-init-automates-now); what remains planned is
under [What init still will automate](#what-init-still-will-automate).

## Principles

- **Security beats detail.** Only the redacted prompt exists. Losing some
  prompt detail is fine; leaking a credential into a repo is not.
- **Deterministic where possible.** Capture, redaction, transport and
  extraction are scripts and hooks, not agent judgment.
- **Advisory and trust-based.** Authors can edit their own log (useful for
  self-redaction). A missing log is a finding, not a merge blocker.
- **Human work first.** Built for reviewing human prompts; agent-orchestrated
  workflows reuse the same machinery.
- **Open source, no monetization.** MIT, build-well-then-maintain.

## License

[MIT](LICENSE)
