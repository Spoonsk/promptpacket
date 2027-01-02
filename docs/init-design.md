# `init` design — wrapper/pin install, git hooks, notes wiring, embedded skills

*Status: **Proposal** for issue #4 (skeleton), **partially implemented**.
Transport work (#5) implements the per-clone git-notes wiring, hook shims
(`commit-msg`, `post-commit`, `pre-push`) and the manual setup equivalents; see
[transport.md](transport.md) for shipped hook mechanics. Review-skill
installation and the `reviewSkill` field in committed `.promptpacket.json`
are implemented too; the embedded skill family (review and mining skills,
shared conventions and harness paths) is documented in
[skills.md](skills.md) and the review skill/table in [review.md](review.md).
The public-repository lock
(best-effort visibility detection and typed acknowledgment at init) is
implemented; see
[Public-repository lock](#public-repository-lock-implemented). Custom
redaction layers (strict repo rules validation, optional `orgRules` include
fetch/pin into a common git dir cache) and behavior configuration settings plus
the pinned `orgPolicy` include fetch/pin into a common git dir cache are
implemented too; see [redaction-rules.md](redaction-rules.md) and
[configuration.md](configuration.md). Clean uninstall (`promptpacket
uninstall`, issue #64) is implemented and reverses only init-installed pieces
while preserving notes by default; see
[Uninstall](#8-uninstall-implemented-issue-64). Wrapper/pin
installation, ecosystem detection and the remaining repository config pin
fields remain planned; `init` reports those parts as unimplemented. Trust
boundaries are recorded in [ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md)
(public lock in [ADR 0008](adr/0008-privacy-visibility-and-network-boundary.md),
configuration in [ADR 0007](adr/0007-layered-configuration-and-org-policy.md)).
Items under
[Open questions](#open-questions) are not decided unless noted.*

## Purpose

`init` is the convenience entry point for adopting PromptPacket in one
repository, per [ADR 0001](adr/0001-single-binary-core-thin-ecosystem-wrappers.md)
and the Distribution section of [architecture.md](architecture.md). It can be
invoked through the pinned wrapper (`npx promptpacket init`, the pip
wrapper) or directly from the binary, and it:

1. installs the ecosystem-appropriate **thin wrapper / version pin** at the
   same version as the running binary;
2. wires the **git hooks** in the local clone, warn-only;
3. wires the per-clone **git-notes configuration** (`refs/notes/promptpacket`
   fetch/push refspecs and `notes.rewriteRef`);
4. writes the committed **repository config**;
5. installs the embedded **skill family** (review and mining skills) into the
   harnesses, version-pinned, with an opt-out.

The version pin is always per repository and exact — never a global install.
`init` is idempotent and safe to re-run after upgrading the pinned version.

Out of scope for the original skeleton: capture, redaction, hook execution
logic, notes transport mechanics (own issue), review-skill content/behaviour
(own issue; implemented and documented in [review.md](review.md)), and PR
pipeline examples (own issues, copy-and-own examples).

## Proposed CLI surface

`--dry-run`, `--remote <name>`, `--accept-public-repo <name>`,
`--no-review-skill` and `--review-skill` are implemented (the latter two
manage `reviewSkill` config and the embedded skill family; `--accept-public-repo` is
the public-repository lock acknowledgment). `--ecosystem` is still design
intent and is rejected with a "not implemented yet" message until
wrapper/config pin work lands.

| Flag | Purpose |
| --- | --- |
| `--dry-run` | Print the planned file writes, git config changes and hook commands without applying them. |
| `--ecosystem auto\|npm\|pip\|config` | Override ecosystem detection. Default `auto`. |
| `--no-review-skill` | Do not install/update the embedded skill family; records the opt-out in repo config. |
| `--review-skill` | Re-enable and install the embedded skill family, overriding an existing opt-out. |
| `--remote <name>` | Remote whose notes refspecs are wired. Default: the remote of the current branch, falling back to `origin`. |
| `--accept-public-repo <name>` | Explicit typed acknowledgment for a public or unknown-visibility repository; must match the displayed repository name (`--accept-public-repo=<name>` is also accepted). See [Public-repository lock](#public-repository-lock-implemented). |

`init` locates the repository root with `git rev-parse --show-toplevel` and
refuses to run outside a git work tree.

## 1. Wrapper / pin installation

Identity is the running binary's version (`promptpacket --version`, i.e. the
single product version shared by binary, wrappers and skill).

| Ecosystem | Detection (proposed) | What `init` installs |
| --- | --- | --- |
| Node | `package.json` at repo root | Exact `promptpacket` dev dependency: `npm install --save-dev --save-exact promptpacket@<version>` (lockfile pins it). `node_modules/.bin/promptpacket` is the invocation path hooks use. |
| Python | `pyproject.toml` and/or `requirements*.txt` without `package.json` | Exact `promptpacket==<version>` pin in the repository's existing dependency manifest, plus `pip install` instructions/execution for the active environment. The pip package is a thin wrapper that resolves the matching binary. |
| Everything else (`config`) | No Node/Python manifest | Writes the pinned version into repository config (`.promptpacket.json`, see below). The hook installer/launcher fetches the platform binary for that exact version from the GitHub release and verifies it against the release checksums (`SHA256SUMS`) before caching it outside the working tree (per-clone cache under `.git/promptpacket/` or the user cache; not committed). |

The wrapper packages themselves (binary selection/download, checksum
verification, CLI forwarding) are implementation work in their own follow-up
issues; `init` only pins them. The npm thin wrapper package and npm publish
automation shipped in issue #44 (package/bin `promptpacket`, single pure-JS
package with checksum-verified first-run download into a per-user cache), and
the pip thin wrapper package and PyPI publish automation shipped in issue #45
(package/console script `promptpacket`, pure-Python stdlib-only runtime with
the same first-run download/cache layout); see
[ADR 0001](adr/0001-single-binary-core-thin-ecosystem-wrappers.md) 2026-12-29
amendments and [release-process.md](release-process.md#npm-thin-wrapper) /
[release-process.md](release-process.md#pip-thin-wrapper). `init` ecosystem
detection and automatic wrapper/pin installation remain follow-up work still,
so the table above describes the planned `init` pin targets rather than
something `init` writes today. For Node and Python repos the wrapper manifest
would be the authoritative pin; `.promptpacket.json` mirrors the same version
so all repos have one inspectable declaration (see open question about drift).

## 2. Repository config (committed)

Proposed file: `.promptpacket.json` at the repository root, committed and
updated through reviewed pull requests like the wrapper pin.

```json
{
  "version": "0.2.0",
  "ecosystem": "config",
  "harnesses": ["copilot", "opencode"],
  "reviewSkill": true,
  "publicRepoAcknowledgment": {
    "acknowledged": true,
    "repository": "owner/repo",
    "risk": "This is a public repository (or its visibility could not be determined): anyone who can read this repository can read the redacted prompts stored in its git notes. Redaction reduces the risk of leaking secrets, but it does not eliminate it."
  },
  "orgRules": {
    "source": "https://github.com/acme/promptpacket-rules.git",
    "path": "rules.json",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  },
  "settings": {
    "attachStaleWindowDays": 14,
    "hookTimeoutSeconds": 8
  },
  "orgPolicy": {
    "source": "https://github.com/acme/promptpacket-policy.git",
    "path": "policy.json",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
}
```

- `version` — exact product version pinned for the repo (binary, wrapper,
  skill). Matches the wrapper manifest for npm/pip ecosystems.
- `ecosystem` — `npm`, `pip` or `config`.
- `harnesses` - capture harnesses this repo enables (preserved for forward
  compatibility; issue #50 capture reads both implemented providers
  (`opencode` and `copilot`) by default via hook-time session discovery, plus
  the `claudecode` provider (issue #62); default capture remains human-only.
  Issue #51 / [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md) adds
  the opt-in `orchestratorPromptCapture` setting + committed
  `orchestratorCaptureRules` matcher list (and local per-clone
  `promptpacket.captureOrchestratorSession` exact-session key) for OpenCode
  direct-child orchestrator prompts; org policy can force it off).
- `reviewSkill` — whether `init` installs/updates the embedded skill family
  (review + mining skills; see [skills.md](skills.md)). Set to
  `false` by `--no-review-skill`; default `true`; `--review-skill` stores
  `true` and overrides an existing opt-out. The existing boolean/flags govern
  the whole bundle; no new config keys.
- `publicRepoAcknowledgment` — recorded by `init` only when a public or
  unknown-visibility repository is explicitly accepted with
  `--accept-public-repo <displayed name>` (see
  [Public-repository lock](#public-repository-lock-implemented)). Contains
  `acknowledged: true`, the matched `repository` display name and the fixed
  plain-language `risk` statement above. Not written for a detectable private
  repository. A valid committed acknowledgment lets later `init` runs proceed
  without repeating the flag; malformed values fail `init` rather than being
  overwritten.
- `orgRules` — optional org rules include pointer (`source`, repo-relative
  `path`, pinned full 40-char lowercase hex `commit`, `sha256:<64 hex>` digest
  of the rules file bytes). Malformed shape, embedded credentials/userinfo in
  `source` or bad path/commit/sha256 fail `init` like other config validation.
  `init` fetches/pins the declarative rules file using the local git executable
  and existing git credentials into the per-clone common git dir cache
  (`promptpacket/org-rules.json` + `org-rules.meta.json`, 0o600, not committed
  or tracked, shared by worktrees). Fetch/verify/validation failures print a
  loud `ORG REDACTION RULES ARE NOT IN FORCE` warning and stay warn-only;
  `--dry-run` plans the fetch/cache action without fetching or writing.
  Downstream, a configured org rules layer that is not in force withholds
  PromptPacket evidence (issue #105): hooks withhold capture/attachment with
  the commit still succeeding and pending spool retained, and explicit
  capture/backfill/publication refuse. See
  [redaction-rules.md](redaction-rules.md) for layering, format, credentials,
  fail-loud behavior and rules-file sensitivity cautions.
- `settings` — committed behavior settings object (visible in review; strict
  unknown-key/type/range validation). See
  [configuration.md](configuration.md) for every setting, default, layer and
  tradeoff.
- `orgPolicy` - optional pinned org policy pointer (`source`, repo-relative
  `path`, pinned full 40-char lowercase hex `commit`, `sha256:<64 hex>`
  digest), fetched/verified by `init` into the per-clone common git dir cache
  (`promptpacket/org-policy.json` + `org-policy.meta.json`, 0o600, not
  committed); malformed pointer fails `init` loudly, unavailable/stale/invalid
  cache warns loudly `ORG POLICY IS NOT IN FORCE`, `--dry-run` plans the fetch
  without fetching or writing. A configured policy that is not in force
  withholds evidence downstream: hooks withhold capture/attachment while the
  commit succeeds with the pending spool retained, and explicit capture/backfill/
  publication refuse with recovery guidance; `init` remains warn-only on fetch
  failure (issue #105). See [configuration.md](configuration.md) for
  layering, policy JSON format, validation and the immutable redaction floor.

Current implementation: `init` creates/updates `.promptpacket.json` to
manage `reviewSkill` (default `true`; flags override; committed `false` is
respected), `publicRepoAcknowledgment`, validates `orgRules`, `orgPolicy` and
`settings`, validates the committed repo rules file `.promptpacket-rules.json`
strictly before applying changes (invalid file fails init; match-nothing
warns), fetches/pins org rules and org policy into the common git dir cache,
and preserves any other fields present in an existing file. The remaining
`version`, `ecosystem` and `harnesses` pin fields arrive with wrapper/pin
installation; malformed JSON, a non-boolean `reviewSkill`, a malformed
`publicRepoAcknowledgment`, a malformed `orgRules`/`orgPolicy` pointer or
invalid/out-of-policy `settings` fail `init` loudly rather than being
overwritten.

The file has no separate format-version number in v1: the product keeps one
version number (binary, wrappers, skill), and the config format stays
additive/backward-compatible so older binaries ignore unknown fields.

## Public-repository lock (implemented)

PromptPacket stores redacted prompts in the repository's git notes. A missed
secret committed to a public repository can be scraped quickly, so public use
must be deliberate and visible in committed config. `init` therefore performs
a best-effort visibility check before any planned action is applied. A public
repository, or a repository whose visibility cannot be determined (unknown is
treated exactly like public), stops `init` until the user supplies an explicit
typed acknowledgment:

```bash
promptpacket init --accept-public-repo owner/repo
promptpacket init --accept-public-repo=owner/repo
```

**Risk (recorded in committed config and shown on refusal):** This is a public
repository (or its visibility could not be determined): anyone who can read
this repository can read the redacted prompts stored in its git notes.
Redaction reduces the risk of leaking secrets, but it does not eliminate it.

### Visibility detection

Detection runs at init before any action is applied, using the remote selected
by `resolveRemote` (the requested remote, the current branch's remote, or
`origin`):

- **Supported remotes:** GitHub (`github.com` HTTPS/SSH and SCP-style
  `git@github.com:owner/repo.git`) and Azure DevOps (`dev.azure.com` and legacy
  `*.visualstudio.com` HTTPS; `ssh.dev.azure.com` and legacy
  `vs-ssh.visualstudio.com` SSH `v3/org/project/repo`) URLs are parsed for an
  identity. Display name is `owner/repo` for GitHub and `project/repo` for
  Azure DevOps; with no remote, a local-path remote, or an unrecognized or
  malformed host, the fallback display name is the repository directory
  basename.
- **API query when possible:** with a recognized GitHub identity `init` calls
  `GET https://api.github.com/repos/{owner}/{repo}` using optional
  `GITHUB_TOKEN` (falling back to `GH_TOKEN`); with an Azure DevOps identity it
  queries the project API at
  `https://dev.azure.com/{org}/_apis/projects/{project}?api-version=7.1` using
  optional `AZURE_DEVOPS_EXT_PAT` (falling back to `AZURE_DEVOPS_PAT`). Requests
  use a configurable timeout (built-in default 5s,
  `visibilityCheckTimeoutSeconds`; see [configuration.md](configuration.md)).
- **Conservative mapping:** only a definitive public answer maps to `public`
  (for example GitHub `private: false` with public visibility, or Azure DevOps
  project `visibility: public`) and only an explicit private answer maps to
  `private`. Internal visibility, conflicting or malformed payloads, offline
  or timeout errors, missing tokens, 403/404 and other non-2xx responses,
  empty bodies, parse failures and unrecognized hosts all map to `unknown`.
  GitHub's unauthenticated 404 for a private repo therefore stays `unknown`.
- **No bypass:** there is no environment variable or flag that disables the
  check. Detection is injectable at package level for tests (an injected
  resolver function and `httptest` API endpoints) so tests never hit the
  network.
- `unknown` is treated exactly as `public` by the gate: it requires the same
  acknowledgment and records the same config field.

### Gate behavior

- Public or unknown visibility without a matching acknowledgment fails before
  any file, hook or git-config change is applied. The error prints the risk
  statement and the exact displayed repository name; the CLI reports it as a
  usage error (exit 2). `--accept-public-repo` with a missing/empty value or a
  value that does not match the displayed name exactly fails the same way.
- A detectable private repository proceeds without the flag and does not write
  `publicRepoAcknowledgment` (an existing field is preserved if other config is
  updated).
- Accepting writes/refreshes the top-level `publicRepoAcknowledgment` object
  described in section 2, preserving other config fields. If committed config
  already carries a valid acknowledgment for the displayed repository name,
  re-running `init` on public/unknown visibility proceeds without requiring the
  flag again and preserves it. A valid acknowledgment for a different
  repository name does not satisfy the gate; with the matching flag it is
  refreshed.
- Malformed `publicRepoAcknowledgment` values (wrong type, missing fields,
  `acknowledged` not `true`, empty repository/risk) fail `init` rather than
  being overwritten, even on a private repository.
- `--dry-run` respects the gate (no plan or output without a valid
  acknowledgment/flag) and plans the acknowledgment config write without
  applying anything.

### Visibility flip (private → public) — known gap

Every `init` run re-checks visibility, so a repository that was private when
`init` last ran and has since become public is gated on the next `init` run
when no acknowledgment is committed. However, **without re-running `init`
there is no background or periodic visibility detection**: a flip after setup
is not noticed automatically. A CI or pre-push visibility check is possible
future work; until then this is an explicit documented gap.

## 3. Git hooks (per clone)

Hooks are installed in the local clone's git directory (shared across
worktrees), not committed. `init` installs a small POSIX shell shim (Git for
Windows ships the shell git uses to run hooks) that:

- calls the pinned invocation path for the repository (`node_modules/.bin`,
  pip entry point, or the verified cached binary launcher);
- is **warn-only**: the shim always exits 0 and prints any failure as a
  terminal banner. A commit or push is never blocked. Missing capture data,
  a failed capture run, or a redaction failure prints a warning and attaches
  nothing — never a raw prompt (see architecture §2–§3 and the hook
  warn-only decision). When a configured required repo/org redaction layer or
  org policy is not in force, both commit hooks warn value-free and withhold
  capture/trailer/note while retaining the pending spool (issue #105); explicit
  capture/backfill/publication refuse;
- preserves any pre-existing user hook: if `.git/hooks/post-commit` already
  exists and is not ours, `init` moves it aside (e.g.
  `post-commit.pre-promptpacket`) and the shim chains it, keeping its output
  and discarding its non-zero exit status (`|| true`) so a failing user hook
  never blocks a commit or push after `init` (warn-only design).

Hooks `init` wires (implemented in #5; see [transport.md](transport.md)):

- `commit-msg` — appends the `PromptPacket-*` identifier trailer to the
  commit message before the commit object is created. A `post-commit` hook
  cannot edit the commit message without rewriting the commit (hash change and
  hook recursion), so the trailer is written here and the note attaches below.
- `post-commit` — the transport hook that attaches the pending redacted prompt
  log as a git note for the commit and drains the pending spool (warn-only,
  prints terminal banners when capture/redaction is missing or entries are
  rejected).
- `pre-push` — an offline safe no-op kept for installed (including legacy)
  managed shims; it makes no network call and no remote writes (see
  [transport.md](transport.md)). Warn-only, always exits 0; push never blocks.
  Notes are published explicitly with `promptpacket publish --push`.

`init` marks its shim structurally (exact `#!/bin/sh`, fixed sentinel line
`# promptpacket-managed-hook: installed by ...`, plus `hook_path`/`bin`
invocation markers) so re-runs replace only its own shim and leave user hooks
untouched — a user hook that merely mentions the sentinel text is
preserved/backed up (`<hook>.pre-promptpacket` is chained by the shim). Hook
shims currently embed the running binary's absolute path recorded at init time;
the wrapper/pin invocation paths below are planned follow-ups (re-run `init` if
the binary moves or upgrades).

## 4. Git-notes wiring (per clone, `git config --local`)

Notes do not travel by default, and this config is per-clone and not
committable, so `init` applies it locally and the README documents the manual
equivalent (see [Manual setup](#6-manual-setup-readme-documented)).

- **Fetch refspec** — add to the remote's fetch refspecs, idempotently (skip
  when the canonical value is already present exactly once; a conflicting
  mapping that names `refs/notes/promptpacket` on either side is replaced
  with the canonical forced refspec, duplicate canonical entries are collapsed,
  and all other refspecs — including wildcard notes mappings — are preserved):

  ```bash
  git config --local --add remote.<remote>.fetch \
    "+refs/notes/promptpacket:refs/notes/promptpacket"
  ```

  The `+` allows the notes ref to be updated on fetch when history was
  rewritten (amend/rebase note copying or squashed notes), matching how the
  Pro Git book wires notes refs. Trade-off (settled in #5): a forced fetch
  can overwrite local unpushed notes; publish notes promptly with the explicit
  `promptpacket publish --push` after committing, and the manual push remains
  the fallback.

- **Push** — the notes ref is `refs/notes/promptpacket`. There is no implicit
  notes push from branch pushes: the pre-push hook performs no remote writes
  (issue #92). Publish explicitly with `promptpacket publish --push` (preview
  by default; non-force) or push manually:

  ```bash
  git push <remote> refs/notes/promptpacket:refs/notes/promptpacket
  ```

  The explicit publish command and `promptpacket backfill --push` share a
  non-force push helper (`git push --no-verify`, never `--force`, never `+`,
  never delete) and exit non-zero with a value-free error and recovery hint on
  failure. `--dry-run` previews with `git ls-remote` without writes. A manual
  `git push <remote> refs/notes/promptpacket:refs/notes/promptpacket`
  remains the fallback and is documented in the README.

  Alternative rejected for v1: adding the notes refspec to `remote.<remote>.push`.
  Per git config semantics a configured `remote.<name>.push` replaces git's
  default ref selection for a bare `git push`, so it would stop normal branch
  pushes unless the default heads wildcard is also encoded, changing
  push/delete behaviour in surprising ways.

- **Rewrite following** — so amend/rebase copy notes to rewritten commits:

  ```bash
  git config --local notes.rewriteRef refs/notes/promptpacket
  git config --local notes.rewriteMode concatenate
  ```

  `notes.rewrite.amend` and `notes.rewrite.rebase` default to true in git;
  `concatenate` matches the architecture decision that multiple notes landing
  on one commit concatenate rather than overwrite, verified natively for
  amend, rebase and local squash in #5. Cherry-pick note copying remains an
  open question in the architecture and is not wired.

Worktrees share the notes ref and the clone's git config/hooks, so running
`init` once per clone covers all its worktrees.

## 5. Embedded skills install (opt-out)

The embedded skill family ships in this repository and must match the binary
version (skill/schema drift breaks review and mining silently), so it is
installed, not an example (unlike pipeline files). Every embedded skill
payload lives under `internal/skill/<skill>/SKILL.md`, is embedded in the
binary with `go:embed`, and its content contract is documented in
[skills.md](skills.md) (overview, shared mining-conventions fragment and all
paths) and [review.md](review.md) (review skill). The family currently
contains `promptpacket-review`, `promptpacket-skill-miner`,
`promptpacket-decision-miner`, `promptpacket-friction-map` and
`promptpacket-onboarding-tour`.

Implemented behaviour:

- Default: `init` installs every embedded skill payload into the supported
  harness skill directories, stamped with the binary's product version (a
  managed marker, `promptpacket-skill-version`, and a body hash after the
  frontmatter; shared mining-conventions fragments are expanded at render time
  before hashing) so drift is detected on the next `init` or upgrade. The
  installed files are committed so the team upgrades the skill family through
  reviewed pull requests alongside the wrapper pin.
- Supported harness skill roots and installed paths (every embedded skill ×
  every harness): see the full table in [skills.md](skills.md); each skill
  installs to `.opencode/skills/<skill>/SKILL.md`,
  `.claude/skills/<skill>/SKILL.md` and `.github/skills/<skill>/SKILL.md`.
- Opt-out: `--no-review-skill` (and `"reviewSkill": false` in
  `.promptpacket.json`) records the opt-out in committed config, skips
  installing/updating the whole embedded skill family and leaves any existing
  skill files untouched; `--review-skill` re-enables it and stores
  `reviewSkill: true`. The flags cannot be combined; a committed opt-out is
  respected by default reruns. Org-policy force/lock semantics on
  `reviewSkill` are unchanged.
- When the binary is upgraded and `init` is re-run, an unmodified
  version-mismatched (or template-changed) managed skill is updated to the
  binary's version. A locally modified managed skill (body hash mismatch) or
  an unrelated pre-existing file at any target path is left untouched with a
  warning naming the relative path instead of being overwritten; other
  unmodified targets still update.
- `--dry-run` plans config and skill writes without applying them.

## 6. Manual setup (README-documented)

`init` is a convenience over manual per-clone setup; the README documents the
manual steps (and they double as CI setup). The git-notes config commands and
hook wiring are implemented today; the README manual commands remain valid
equivalents:

```bash
# Fetch/push the notes ref explicitly (notes do not travel by default).
git config --add remote.origin.fetch "+refs/notes/promptpacket:refs/notes/promptpacket"
git config notes.rewriteRef refs/notes/promptpacket
git config notes.rewriteMode concatenate

# Publish notes explicitly (promptpacket publish previews; --push applies non-force;
# the pre-push hook performs no remote writes).
git push origin refs/notes/promptpacket:refs/notes/promptpacket
```

Remaining manual equivalents — installing the wrapper/pin, writing the
remaining `.promptpacket.json` pin fields (`version`, `ecosystem`,
`harnesses`), and ecosystem detection — are summarised in the README's Manual
setup section; they are not runnable until the corresponding implementation
issues land. The embedded skill family itself is installed by `init` (or opted
out). `--ecosystem` remains rejected as unimplemented.

## 7. Idempotence, safety, output

- Re-running `init` is safe: existing matching config, refspecs, hooks, skill
  files and wrapper pins are no-ops; mismatches are updated; unknown user files
  are never overwritten without being preserved/chained. (Implemented for the
  git-notes wiring, hook shims, public-repository lock config, `reviewSkill`
  config and embedded skill files in #5, the review-skill work and #79;
  wrapper/pin parts remain planned.)
- `--dry-run` lists every planned git config write, file write and external
  command without applying any of them, and respects the public-repository
  gate (no plan without a valid acknowledgment/flag). (Implemented for the
  shipped wiring, config and embedded skill files.)
- `init` never reads, writes or stores prompts; it touches repo config,
  wrapper manifests, git hooks and git config only.
- Output ends with next steps: commit the committed changes (config, wrapper
  pin, skill) as a reviewed pull request; note that per-clone wiring (hooks,
  notes config) must be run locally by each developer/CI checkout (or applied
  manually per README).

## 8. Uninstall (implemented, issue #64)

`promptpacket uninstall` reverses only what `promptpacket init` installed. It
is safe and idempotent on partial installs and already-clean repositories, and
reports every action (or, with `--dry-run`, every planned action) and warning.
The trust boundary is recorded in [ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md);
per-clone hook/notes removal details are also in [transport.md](transport.md).

```bash
promptpacket uninstall [--dry-run] [--json] [--delete-notes]
```

| Flag | Purpose |
| --- | --- |
| `--dry-run` | Print every planned removal without applying it (no files or git config changed). |
| `--json` | Print the value-free machine-readable report (`promptpacket-uninstall/0.1`, schema below). |
| `--delete-notes` | Explicit opt-in: delete **only the local** `refs/notes/promptpacket` ref (local `git update-ref -d`, no network). Never deletes notes without this flag; `--dry-run` only plans it (no deletion) with dry-run wording. |

Exit codes: `0` success (including already clean and `--dry-run`); `1` failure
(not a git work tree or a local read/write/git failure); `2` usage error
(unknown flag or unexpected argument). Warnings do not turn success into
failure.

### What uninstall removes and what it preserves

- **Hooks (`commit-msg`, `post-commit`, `pre-push`):** resolves the hooks
  directory through Git so `core.hooksPath` and linked worktrees behave like
  `init`/`doctor`. Removes only structurally recognized managed shims
  (`isManagedHook`). When the hook slot is free (or was just freed) and a
  preserved pre-existing hook exists, restores it to `<hook>` preserving its
  file mode: the canonical `<hook>.pre-promptpacket` backup is preferred;
  otherwise the first sorted `.pre-promptpacket.*` backup is restored. Extra
  numbered backups are conflicting artifacts and are left untouched with a
  warning (never deleted). Foreign/user hooks are left untouched. If a
  preserved backup exists but the hook slot is occupied by a non-managed file,
  the file and backup are both preserved with a warning. A hook file that
  looks PromptPacket-related (contains the managed sentinel prefix) but is not
  structurally recognized is left untouched with a warning; doctor also treats
  such sentinel-prefixed hooks as installed-artifact signals (not a clean
  uninstalled state) rather than as clean user hooks. Unrelated files in the
  hooks directory are never touched.
- **Embedded skills:** uses `skill.Inspect` for every embedded skill ×
  supported harness path. Unmodified managed skill files (`Managed &&
  ValidHeader && BodyMatches`) are removed, along with each skill's directory
  only when it becomes empty. Unmanaged files and locally modified managed
  skills (body/hash or header mismatch) are preserved with a warning; parent
  directories are not removed. Clean-state detection inspects all embedded
  skill targets, and `doctor --fix` still never writes skill files.
- **Committed `.promptpacket.json`:** removes the init-managed fields
  `reviewSkill` and `publicRepoAcknowledgment`. Removing the acknowledgment is
  deliberate: it is init-written config created by an explicit
  `--accept-public-repo` action, and a future `init` on a public/unknown repo
  should require fresh explicit acknowledgment rather than silently inheriting
  stale uninstalled config. All other fields (`version`, `ecosystem`,
  `harnesses`, `settings`, `orgRules`, `orgPolicy`, custom fields) are
  preserved; the file is re-encoded with the existing config encoder. If
  removing managed fields leaves no keys, `.promptpacket.json` itself is
  removed. Malformed JSON/non-object config, a non-boolean `reviewSkill`, or a
  malformed `publicRepoAcknowledgment` causes the whole file to be left
  untouched with a value-free warning (never destroyed/partially rewritten). As
  with `init`, validation errors never echo untrusted config values. A file
  that is an empty object `{}` with no managed fields is left untouched (it is
  already clean).
- **Per-clone git-notes wiring:** removes entries exactly equal to the canonical
  init-added fetch refspec `+refs/notes/promptpacket:refs/notes/promptpacket`
  from `remote.<remote>.fetch` for every configured remote (all duplicates
  removed; every other refspec, including heads wildcards and wildcard notes
  mappings, preserved). If another non-canonical fetch refspec naming
  `refs/notes/promptpacket` remains, it is left untouched with a warning (init
  cannot tell what conflicting mapping it may have replaced). Removes entries
  exactly equal to `refs/notes/promptpacket` from `notes.rewriteRef`, preserving
  all other values. Removes `notes.rewriteMode` only when it is a single value
  exactly equal to the init-set `concatenate`; a custom rewrite mode is
  preserved untouched. No other git config is touched (for example
  `promptpacket.excludeConversation`, other `notes.rewriteRef` values, custom
  sections). A manually configured exact value that happens to equal an
  init-set value cannot be distinguished and is removed; other notes values are
  never clobbered.

### Notes safety (hard rule)

Uninstall **never** deletes prompt notes or `refs/notes/promptpacket` by
default. `--delete-notes` is required to delete the **local** notes ref only
(no network, no remote ref changes). Even then it warns loudly that:

- other clones and remotes may retain notes;
- a fetch or a stale clone's explicit `promptpacket publish --push` (or
  `backfill --push`) can resurrect deleted notes (and
  the local notes-ref history/objects may remain until Git garbage collection);
- existing commit messages remain without PromptPacket trailers;
- remote notes deletion is manual and out of scope.

This follows the keep-forever default and prune caveats in
[ADR 0010](adr/0010-notes-retention-keep-forever-default.md); uninstall is not
a retention feature. Notes are preserved even on a clean default run, so a repo
that used PromptPacket keeps its logs unless the user explicitly opts in.

### Idempotence, partial installs and reporting

- Re-running uninstall on an already-clean repository reports `Already clean;
  no changes made.` (JSON: empty `actions`) and leaves everything untouched.
- If an action fails part-way (for example a git config write or file
  operation fails), uninstall still reports every action already applied (plain
  list / JSON `actions`), prints a value-free error (action description plus a
  category such as `git command failed (exit code N)` or `permission denied` —
  never command arguments, preserved config values or raw stderr/OS output),
  sets JSON `ok: false`, `exitCode: 1` with the sanitized `error`, and exits
  `1`. Re-running is idempotent and completes the remaining work.
- Partial installs (missing hooks, absent skill, absent/malformed config,
  backups only, missing notes wiring, foreign hooks) clean only the safely
  removable pieces and report warnings for skipped unsafe pieces; they do not
  fail merely because an init piece is absent.
- `--dry-run` lists every removal (including a planned `--delete-notes`
  deletion) plus warnings without applying any change.
- Warning/error output is value-free: paths and action descriptions only, never
  prompt content, note content, secrets, credentials or raw malformed config
  values.

### JSON report schema (`promptpacket-uninstall/0.1`)

`promptpacket uninstall --json` prints one JSON object (warnings are also
written to stderr, like `capture`/`backfill`):

```json
{
  "schemaVersion": "promptpacket-uninstall/0.1",
  "dryRun": false,
  "ok": true,
  "exitCode": 0,
  "repoRoot": "/path/to/repo",
  "hooksDir": "/path/to/repo/.git/hooks",
  "actions": ["remove managed commit-msg hook shim at ...", "..."],
  "warnings": [],
  "notesRef": "refs/notes/promptpacket",
  "notesRefExists": true,
  "notesRefDeleted": false,
  "notesRefPreserved": true,
  "deleteNotesRequested": false
}
```

`ok` is true on success and false on failure; `exitCode` is `0` or `1`; the
optional `error` field is a value-free failure summary (omitted on success)
and `actions` lists applied actions so far even on failure. In `--dry-run`,
`actions` lists planned operations and `notesRefDeleted` stays `false`; actual
deletion only happens on an applied `--delete-notes` run, and
`notesRefPreserved` is true unless the local notes ref was actually deleted.
`notesRefExists` reports whether the local ref existed when inspected.
`--delete-notes` warning wording is dry-run-specific when `--dry-run` is set
("would be deleted"; no deletion performed in a dry run) and explicitly says
nothing is deleted when the local ref is absent; plain output, stderr warnings
and JSON warnings agree.

- Hooks and per-clone git config are shared by linked worktrees (removed
  through the shared hooks dir/config); committed embedded-skill and
  `.promptpacket.json` files are working-tree files, so run uninstall in the
  worktree/checkout whose files you want cleaned (or pull/apply the committed
  removals) and re-run it per clone.

### Doctor clean state after uninstall

After a clean uninstall, `promptpacket doctor` detects the uninstalled (or
never-initialized) state conservatively and reports it honestly as healthy
(`exit 0`) instead of treating absent init pieces as broken; partial installs
and installed-but-broken setups are still diagnosed. See
[doctor.md](doctor.md#uninstalled-clean-state) for the exact detection signals.

## Open questions

- Which Python dependency manifest to pin when a repo has `pyproject.toml`
  only; whether `init` runs the install or only writes the pin.
- `init` ecosystem detection and automatic npm/pip wrapper pin installation
  (npm and pip wrapper packages and publish automation shipped in #44/#45;
  `init` pin execution still pending).
- Reconfirm harness skill paths and whether installed skills should always be
  committed or may be user-local for some harnesses. *(Initial implementation
  uses the OpenCode/Claude/Copilot paths above and writes them to be committed;
  reconfirm with real harnesses as capture integrations land.)*
- Where the verified config-pin binary is cached (per-clone under `.git/`
  vs user cache).
- Drift handling when `.promptpacket.json` `version` and the npm/pip pin
  disagree.
- Dev-container topology (host session files vs in-container repo) — settled
  for hooks by issue #50 without changing `init`: mount the host VS Code
  user-data directory (parent of `User`, e.g. `<mount>/Code`) and set the local
  per-clone `git config --local --add promptpacket.copilotideUserDataDir
  copilotide:<mount>/Code` override; OpenCode session data lives inside the
  container. Missing visibility warns loudly as a missing log; `init` does not
  write this local key automatically. See
  [configuration.md](configuration.md#harness-session-discovery-and-remote-ssh--dev-container-override).
