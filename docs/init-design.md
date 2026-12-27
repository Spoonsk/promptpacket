# `init` design — wrapper/pin install, git hooks, notes wiring, review skill

*Status: **Proposal** for issue #4 (skeleton), **partially implemented**.
Transport work (#5) implements the per-clone git-notes wiring, hook shims
(`commit-msg`, `post-commit`, `pre-push`) and the manual setup equivalents; see
[transport.md](transport.md) for shipped hook mechanics. Review-skill
installation and the `reviewSkill` field in committed `.promptreceipts.json`
are implemented too; see [review.md](review.md). Wrapper/pin installation,
ecosystem detection and the remaining repository config pin fields remain
planned; `init` reports those parts as unimplemented. Items under
[Open questions](#open-questions) are not decided unless noted.*

## Purpose

`init` is the convenience entry point for adopting promptreceipts in one
repository, per [ADR 0001](adr/0001-single-binary-core-thin-ecosystem-wrappers.md)
and the Distribution section of [architecture.md](architecture.md). It can be
invoked through the pinned wrapper (`npx promptreceipts init`, the pip
wrapper) or directly from the binary, and it:

1. installs the ecosystem-appropriate **thin wrapper / version pin** at the
   same version as the running binary;
2. wires the **git hooks** in the local clone, warn-only;
3. wires the per-clone **git-notes configuration** (`refs/notes/promptreceipts`
   fetch/push refspecs and `notes.rewriteRef`);
4. writes the committed **repository config**;
5. installs the **review skill** into the harness, version-pinned, with an
   opt-out.

The version pin is always per repository and exact — never a global install.
`init` is idempotent and safe to re-run after upgrading the pinned version.

Out of scope for the original skeleton: capture, redaction, hook execution
logic, notes transport mechanics (own issue), review-skill content/behaviour
(own issue; implemented and documented in [review.md](review.md)), and PR
pipeline examples (own issues, copy-and-own examples).

## Proposed CLI surface

`--dry-run`, `--remote <name>`, `--no-review-skill` and `--review-skill` are
implemented (the latter two manage `reviewSkill` config and the review skill).
`--ecosystem` is still design intent and is rejected with a "not implemented
yet" message until wrapper/config pin work lands.

| Flag | Purpose |
| --- | --- |
| `--dry-run` | Print the planned file writes, git config changes and hook commands without applying them. |
| `--ecosystem auto\|npm\|pip\|config` | Override ecosystem detection. Default `auto`. |
| `--no-review-skill` | Do not install the review skill; records the opt-out in repo config. |
| `--review-skill` | Re-enable and install the review skill, overriding an existing opt-out. |
| `--remote <name>` | Remote whose notes refspecs are wired. Default: the remote of the current branch, falling back to `origin`. |

`init` locates the repository root with `git rev-parse --show-toplevel` and
refuses to run outside a git work tree.

## 1. Wrapper / pin installation

Identity is the running binary's version (`promptreceipts --version`, i.e. the
single product version shared by binary, wrappers and skill).

| Ecosystem | Detection (proposed) | What `init` installs |
| --- | --- | --- |
| Node | `package.json` at repo root | Exact `promptreceipts` dev dependency: `npm install --save-dev --save-exact promptreceipts@<version>` (lockfile pins it). `node_modules/.bin/promptreceipts` is the invocation path hooks use. |
| Python | `pyproject.toml` and/or `requirements*.txt` without `package.json` | Exact `promptreceipts==<version>` pin in the repository's existing dependency manifest, plus `pip install` instructions/execution for the active environment. The pip package is a thin wrapper that resolves the matching binary. |
| Everything else (`config`) | No Node/Python manifest | Writes the pinned version into repository config (`.promptreceipts.json`, see below). The hook installer/launcher fetches the platform binary for that exact version from the GitHub release and verifies it against the release checksums (`SHA256SUMS`) before caching it outside the working tree (per-clone cache under `.git/promptreceipts/` or the user cache; not committed). |

The wrapper packages themselves (binary selection/download, checksum
verification, CLI forwarding) are implementation work in their own follow-up
issues; `init` only pins them. For Node and Python repos the wrapper manifest
is the authoritative pin; `.promptreceipts.json` mirrors the same version so
all repos have one inspectable declaration (see open question about drift).

## 2. Repository config (committed)

Proposed file: `.promptreceipts.json` at the repository root, committed and
updated through reviewed pull requests like the wrapper pin.

```json
{
  "version": "0.1.0",
  "ecosystem": "config",
  "harnesses": ["copilot", "opencode"],
  "reviewSkill": true
}
```

- `version` — exact product version pinned for the repo (binary, wrapper,
  skill). Matches the wrapper manifest for npm/pip ecosystems.
- `ecosystem` — `npm`, `pip` or `config`.
- `harnesses` — capture harnesses this repo enables (written for the
  capture integration to read; no capture logic is part of this issue).
- `reviewSkill` — whether `init` installs/updates the review skill. Set to
  `false` by `--no-review-skill`; default `true`; `--review-skill` stores
  `true` and overrides an existing opt-out.

Current implementation: `init` creates/updates `.promptreceipts.json` to
manage `reviewSkill` (default `true`; flags override; committed `false` is
respected) and preserves any other fields present in an existing file. The
remaining `version`, `ecosystem` and `harnesses` pin fields arrive with
wrapper/pin installation; malformed JSON or a non-boolean `reviewSkill` fails
`init` rather than being overwritten.

The file has no separate format-version number in v1: the product keeps one
version number (binary, wrappers, skill), and the config format stays
additive/backward-compatible so older binaries ignore unknown fields.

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
  warn-only decision);
- preserves any pre-existing user hook: if `.git/hooks/post-commit` already
  exists and is not ours, `init` moves it aside (e.g.
  `post-commit.pre-promptreceipts`) and the shim chains it, keeping its output
  and discarding its non-zero exit status (`|| true`) so a failing user hook
  never blocks a commit or push after `init` (warn-only design).

Hooks `init` wires (implemented in #5; see [transport.md](transport.md)):

- `commit-msg` — appends the `Promptreceipts-*` identifier trailer to the
  commit message before the commit object is created. A `post-commit` hook
  cannot edit the commit message without rewriting the commit (hash change and
  hook recursion), so the trailer is written here and the note attaches below.
- `post-commit` — the transport hook that attaches the pending redacted prompt
  log as a git note for the commit and drains the pending spool (warn-only,
  prints terminal banners when capture/redaction is missing or entries are
  rejected).
- `pre-push` — runs the notes-ref push helper (see below); warn-only, always
  exits 0. Push never blocks.

`init` marks its shim structurally (exact `#!/bin/sh`, fixed sentinel line
`# promptreceipts-managed-hook: installed by ...`, plus `hook_path`/`bin`
invocation markers) so re-runs replace only its own shim and leave user hooks
untouched — a user hook that merely mentions the sentinel text is
preserved/backed up (`<hook>.pre-promptreceipts` is chained by the shim). Hook
shims currently embed the running binary's absolute path recorded at init time;
the wrapper/pin invocation paths below are planned follow-ups (re-run `init` if
the binary moves or upgrades).

## 4. Git-notes wiring (per clone, `git config --local`)

Notes do not travel by default, and this config is per-clone and not
committable, so `init` applies it locally and the README documents the manual
equivalent (see [Manual setup](#6-manual-setup-readme-documented)).

- **Fetch refspec** — add to the remote's fetch refspecs, idempotently (skip
  when the canonical value is already present exactly once; a conflicting
  mapping that names `refs/notes/promptreceipts` on either side is replaced
  with the canonical forced refspec, duplicate canonical entries are collapsed,
  and all other refspecs — including wildcard notes mappings — are preserved):

  ```bash
  git config --local --add remote.<remote>.fetch \
    "+refs/notes/promptreceipts:refs/notes/promptreceipts"
  ```

  The `+` allows the notes ref to be updated on fetch when history was
  rewritten (amend/rebase note copying or squashed notes), matching how the
  Pro Git book wires notes refs. Trade-off (settled in #5): a forced fetch
  can overwrite local unpushed notes; the `pre-push` helper below pushes notes
  promptly on every branch push, and the manual push remains the fallback.

- **Push** — the notes ref is `refs/notes/promptreceipts`. `init` wires the
  `pre-push` hook helper to push it explicitly to the same remote (settled in
  #5):

  ```bash
  git push <remote> refs/notes/promptreceipts:refs/notes/promptreceipts
  ```

  run with an environment guard (`PROMPTRECEIPTS_PRE_PUSH_ACTIVE`) and
  `--no-verify` so the helper's nested push does not recurse into the hook.
  The helper is warn-only: a notes push failure prints a banner and still
  exits 0 so the branch push proceeds. A manual
  `git push <remote> refs/notes/promptreceipts:refs/notes/promptreceipts`
  remains the fallback and is documented in the README.

  Known side effects (settled in #5, documented in
  [transport.md](transport.md)): Git runs the `pre-push` hook for
  `git push --dry-run` with identical arguments/environment/stdin, so the
  helper's nested notes push can update the remote notes ref during a dry-run
  (set `PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1` to skip the helper for that push);
  and because the hook runs before branch acceptance, a branch push rejected
  later can still leave the notes ref pushed.

  Alternative rejected for v1: adding the notes refspec to `remote.<remote>.push`.
  Per git config semantics a configured `remote.<name>.push` replaces git's
  default ref selection for a bare `git push`, so it would stop normal branch
  pushes unless the default heads wildcard is also encoded, changing
  push/delete behaviour in surprising ways.

- **Rewrite following** — so amend/rebase copy notes to rewritten commits:

  ```bash
  git config --local notes.rewriteRef refs/notes/promptreceipts
  git config --local notes.rewriteMode concatenate
  ```

  `notes.rewrite.amend` and `notes.rewrite.rebase` default to true in git;
  `concatenate` matches the architecture decision that multiple notes landing
  on one commit concatenate rather than overwrite, verified natively for
  amend, rebase and local squash in #5. Cherry-pick note copying remains an
  open question in the architecture and is not wired.

Worktrees share the notes ref and the clone's git config/hooks, so running
`init` once per clone covers all its worktrees.

## 5. Review-skill install (opt-out)

The review skill ships in this repository and must match the binary version
(skill/schema drift breaks review silently), so it is installed, not an
example (unlike pipeline files). The payload lives at
`internal/skill/promptreceipts-review/SKILL.md`, is embedded in the binary with
`go:embed`, and its content contract is documented in [review.md](review.md).

Implemented behaviour:

- Default: `init` installs the embedded skill payload into the supported
  harness skill directories, stamped with the binary's product version (a
  managed marker, `promptreceipts-skill-version`, and a body hash after the
  frontmatter) so drift is detected on the next `init` or upgrade. The
  installed files are committed so the team upgrades the skill through reviewed
  pull requests alongside the wrapper pin.
- Supported target paths:

  | Harness | Path |
  | --- | --- |
  | OpenCode | `.opencode/skills/promptreceipts-review/SKILL.md` |
  | Claude Code | `.claude/skills/promptreceipts-review/SKILL.md` |
  | VS Code/Copilot | `.github/skills/promptreceipts-review/SKILL.md` |

- Opt-out: `--no-review-skill` (and `"reviewSkill": false` in
  `.promptreceipts.json`) records the opt-out in committed config, skips
  installing/updating the skill and leaves any existing skill files untouched;
  `--review-skill` re-enables it and stores `reviewSkill: true`. The flags
  cannot be combined; a committed opt-out is respected by default reruns.
- When the binary is upgraded and `init` is re-run, an unmodified version-
  mismatched (or template-changed) managed skill is updated to the binary's
  version. A locally modified managed skill (body hash mismatch) or an
  unrelated pre-existing file at the target path is left untouched with a
  warning instead of being overwritten.
- `--dry-run` plans config and skill writes without applying them.

## 6. Manual setup (README-documented)

`init` is a convenience over manual per-clone setup; the README documents the
manual steps (and they double as CI setup). The git-notes config commands and
hook wiring are implemented today; the README manual commands remain valid
equivalents:

```bash
# Fetch/push the notes ref explicitly (notes do not travel by default).
git config --add remote.origin.fetch "+refs/notes/promptreceipts:refs/notes/promptreceipts"
git config notes.rewriteRef refs/notes/promptreceipts
git config notes.rewriteMode concatenate

# Push notes (also done by init's pre-push helper once installed).
git push origin refs/notes/promptreceipts:refs/notes/promptreceipts
```

Remaining manual equivalents — installing the wrapper/pin, writing the
remaining `.promptreceipts.json` pin fields (`version`, `ecosystem`,
`harnesses`), and ecosystem detection — are summarised in the README's Manual
setup section; they are not runnable until the corresponding implementation
issues land. The review skill itself is installed by `init` (or opted out).
`--ecosystem` remains rejected as unimplemented.

## 7. Idempotence, safety, output

- Re-running `init` is safe: existing matching config, refspecs, hooks, skill
  files and wrapper pins are no-ops; mismatches are updated; unknown user files
  are never overwritten without being preserved/chained. (Implemented for the
  git-notes wiring, hook shims, `reviewSkill` config and review-skill files in
  #5 and the review-skill work; wrapper/pin parts remain planned.)
- `--dry-run` lists every planned git config write, file write and external
  command without applying any of them. (Implemented for the shipped wiring,
  config and review-skill files.)
- `init` never reads, writes or stores prompts; it touches repo config,
  wrapper manifests, git hooks and git config only.
- Output ends with next steps: commit the committed changes (config, wrapper
  pin, skill) as a reviewed pull request; note that per-clone wiring (hooks,
  notes config) must be run locally by each developer/CI checkout (or applied
  manually per README).

## Open questions

- Which Python dependency manifest to pin when a repo has `pyproject.toml`
  only; whether `init` runs the install or only writes the pin.
- Reconfirm harness skill paths and whether installed skills should always be
  committed or may be user-local for some harnesses. *(Initial implementation
  uses the OpenCode/Claude/Copilot paths above and writes them to be committed;
  reconfirm with real harnesses as capture integrations land.)*
- Where the verified config-pin binary is cached (per-clone under `.git/`
  vs user cache).
- Drift handling when `.promptreceipts.json` `version` and the npm/pip pin
  disagree.
- Dev-container topology (host session files vs in-container repo) — a
  separate documented question per architecture, not settled by `init`.
