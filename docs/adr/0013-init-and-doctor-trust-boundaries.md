# ADR 0013: Init and doctor trust boundaries

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2027-01-01)

## Context

`init` is the adoption entry point: it wires git hooks and per-clone notes
config, validates repo rules/pointers, fetches/pins org includes, installs the
version-stamped review skill and records the public-repo acknowledgment. It
must be safe to re-run, never overwrite user work, never store or read prompt
content, and must stay warn-only where network/org fetch failures happen.

`doctor` explains why no prompt log attached by checking each link in the
chain. By default it must be read-only; `--fix` must be narrowly limited to
safe, reversible repairs and never rewrite history, touch prompt data or
committed config. At the time of this decision capture was still a stub, so
capture-dependent checks had to be
reported honestly as deferred rather than faked.

Details live in [init-design.md](../init-design.md), [doctor.md](../doctor.md),
[transport.md](../transport.md), [configuration.md](../configuration.md) and
[redaction-rules.md](../redaction-rules.md); implementations are in
`internal/setup`, `internal/skill`, `internal/cli` and `internal/transport`.

## Decision

### `init` safety and idempotence

- `init` is idempotent and safe to re-run after upgrading the pinned version.
  `--dry-run` prints planned file writes, git config changes, hook commands,
  fetch/cache actions and skill writes without applying anything (validates
  local committed config/rules/pointers and respects the public-repo gate).
- It preserves existing user hooks by moving them aside to
  `<hook>.pre-promptpacket` (numbered if needed) and chaining them from a
  managed shim. Managed shims are recognized structurally (exact shebang,
  sentinel, invocation markers) so reruns update only their own shim. A
  pre-existing hook's non-zero exit status is intentionally discarded by the
  shim (`|| true`): hooks are warn-only and never block commits/pushes after
  `init` (documented; a previously blocking user hook becomes warn-only).
- It refuses to run outside a git work tree; respects `core.hooksPath` and
  worktrees; installs hooks per clone and wires notes config per clone
  (forced fetch refspec, rewriteRef, concatenate); never overwrites unknown
  user files or locally modified managed embedded skill files (preserved with
  a warning); never installs example pipelines; never reads or writes prompt
  content; never stores secrets or credentials in config.
- Committed repo config is validated before applying changes: invalid repo
  rules, malformed `orgRules`/`orgPolicy` pointers or malformed committed config
  fail `init` loudly with value-free messages; valid match-nothing rules only
  warn. Unrelated top-level committed fields are preserved.
- Org rules/policy fetches happen only in `init` (pinned commit + exact sha256 +
  validation, local git executable, developer's existing credentials, bounded
  timeout, no shell, no terminal prompt); verified files/meta are cached under
  the per-clone common git dir (`0o600`, shared by linked worktrees, not
  committed). Fetch/verify failures are **warn-only** for `init` (exit 0) with
  loud `... ARE NOT IN FORCE` banners and stale cache removal; hooks and
  `config` read cache only and never fetch (ADR 0003/0007).
- Public-repository lock: see ADR 0008 — best-effort visibility check before
  planned action, public/unknown requires typed matching
  `--accept-public-repo`, committed `publicRepoAcknowledgment`, no bypass;
  init only writes acknowledgment when explicitly accepted.
- Wrapper/pin installation, ecosystem detection (`--ecosystem`) and remaining
  repository config pin fields are design intent still planned and reported
  honestly as unimplemented; the installed hook shim embeds an absolute binary
  path until wrapper/pin work lands.

### `doctor` diagnostic and repair boundary

- `doctor` is **read-only by default**: writes no files, git config, hooks,
  notes, org caches, skill files or public-repo acknowledgment. It checks the
  chain: `hooks` (managed shims/chain/binary), `git-notes-config` (refspec,
  rewriteRef, rewriteMode), `capture` (honest stub status, spool validity/count
  without prompt content), `redaction` layers, `configuration` effective
  settings/sources/policy state, `last-commit` note/trailer/hash/spool state
  and `visibility-acknowledgment` comparison.
- `--fix` applies **only safe, reversible, announced, numbered, idempotent
  repairs**: reinstall/repair managed `commit-msg`/`post-commit`/`pre-push` hook
  shims (existing user hooks preserved/chained) and rewire per-clone notes
  configuration (canonical forced fetch refspec, `notes.rewriteRef`,
  `notes.rewriteMode concatenate`). `--fix` never uses the network, never
  fetches org rules/policy, never writes committed config, org caches, review
  skill files, public-repo acknowledgment/visibility state, prompt data, pending
  spool, notes or history. Unfixable issues are named in fix text but not
  applied (invalid committed config, cache refresh, invalid spool, missing
  acknowledgment, missing note/trailer on existing commit).
- Statuses per check are `ok`, `warn`, `broken` and `deferred`; exit codes are
  scripting-stable: `0` healthy (deferred checks do not degrade), `1` degraded
  warning-only, `2` CLI usage error, `3` broken (a link prevents attach or
  committed config is invalid). `--json` emits `promptpacket-doctor/0.1` with
  stable check order, status, exitCode, checks/details/fixes and deferred list.
- Doctor's visibility check is the same best-effort forge query as `init`,
  bounded by `visibilityCheckTimeoutSeconds`; offline/timeout/missing token/
  non-2xx/ambiguous/unrecognized remotes map to unknown (treated like public);
  doctor never writes acknowledgment.
- Capture-dependent checks are reported as **deferred** honestly, never guessed
  or faked: harness session locations, recent sessions visible, capture
  watermark state sane, staleness cutoff not excluding everything (effective
  `attachStaleWindowDays` shown), and stale-watermark fixture (open items #29).
- All output is value-free per ADR 0011: never prints prompt content, entry
  content, secrets, credentials, rule patterns or raw untrusted values;
  details sanitized/bounded; malformed config/pointer errors never echo values.

## Consequences

- Adoption and diagnosis are safe around user hooks, committed files, notes,
  history and prompt data; `--fix` cannot become an accidental history rewrite
  or config overwrite, and network failures degrade with loud value-free
  warnings.
- `init` can turn a previously blocking pre-existing user hook into a
  warn-only chained hook (explicitly documented); wrapper/config-pin
  installation remains pending.
- Doctor's honest `deferred` capture checks make capture-stub status visible
  and keep remaining #29 items tracked rather than silently claimed healthy.
- Value-free doctor output is safe to share in issues/PRs and stable for
  scripts via check IDs, statuses and exit codes.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: hook warn-only/chaining
  and init design 2026-12-24 (commit `c4a6229`, issue #4); init wiring #5/#19;
  init safety/idempotence/public lock #13/#22; review skill install opt-out
  #6/#20; org cache/fetch fail-loud #14/#23 and #28/#37; doctor issue #29 /
  PR #41.
- Evidence: issues #4, #6, #13, #14, #28, #29; PRs #19, #20, #22, #23, #37,
  #41; [init-design.md](../init-design.md), [doctor.md](../doctor.md),
  `internal/setup`, `internal/cli/doctor_e2e_test.go`.
- Related: [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0011](0011-strict-parsing-and-value-free-diagnostics.md).

## Amendments

### 2026-12-28 — issue #50 capture-dependent doctor checks live

- The five previously deferred capture-dependent checks are now live in the
  `capture` check: harness session locations, recent sessions visible, capture
  watermark state (invalid/stale/ahead of reality), configured
  Remote-SSH/dev-container overrides, and the staleness cutoff/stale-watermark
  fixture. `deferred` is now an empty report list.
- Trust boundaries are unchanged: doctor stays read-only, writes no watermark/
  spool/state, never prints prompt or session content (paths/counts only), and
  `--fix` still only repairs managed hooks and per-clone notes config. Missing
  configured visibility warns loudly as a missing log (degraded), never a
  silent healthy pass.
- Provider diagnostics are normalized into generic `ProviderInspection`
  details/warnings/fixes and aggregated without provider-specific switches;
  the healthy summary does not claim harness locations are readable when both
  providers are absent (it says no local harness locations were found), and
  warnings carry real value-free fixes (empty/malformed Copilot override,
  `OPENCODE_DB=:memory:`, invalid/missing-timestamp watermark, etc.) rather
  than a bare `"."` fix. The dead `spoolBroken` fallback was removed.
- Evidence: issue #50; [doctor.md](../doctor.md);
  `internal/setup/doctor.go`, `internal/capture/doctor.go`,
  `internal/setup/doctor_test.go`, `internal/cli/doctor_e2e_test.go`.

### 2026-12-28 — issue #64 clean uninstall trust boundary

- **Reverse only init-installed artifacts.** `promptpacket uninstall`
  ([init-design.md §8](../init-design.md#8-uninstall-implemented-issue-64),
  [transport.md](../transport.md), [doctor.md](../doctor.md)) is
  idempotent/partial-install safe, supports `--dry-run` (no writes) and
  value-free `--json` (`promptpacket-uninstall/0.1`), exits `0` on success
  including already-clean/dry-run, `1` failure, `2` usage error, and never
  touches prompts, notes, history, pending spools, watermarks or unrelated
  user files/config/git config. On a mid-run failure it still reports the
  actions applied so far in plain output and JSON (`ok: false`, `exitCode: 1`,
  sanitized `error`, applied `actions`), is re-runnable/idempotent, and
  sanitizes uninstall errors to action/key plus exit-status/reason category
  without command args, preserved config values, raw git stderr or raw OS
  errors (ADR 0011); CLI outside-work-tree errors are value-free too.
- **Hooks:** removes only structurally recognized managed `commit-msg`,
  `post-commit` and `pre-push` shims (`isManagedHook`), respecting
  `core.hooksPath` and linked worktrees via `HooksDir`. Restores a preserved
  pre-existing hook (`<hook>.pre-promptpacket` preferred, else first sorted
  `.pre-promptpacket.*`) to `<hook>` only when the slot is free, preserving
  file mode; conflicting extra backups, foreign/unrecognized files and backups
  blocked by an occupied slot are preserved with value-free warnings, never
  deleted/overwritten.
- **Review skill/config:** removes only unmodified managed skill files
  (`skill.Inspect`: managed marker, valid header, body hash matches) and the
  now-empty `promptpacket-review` directory; unmanaged and locally modified
  skills are preserved with warnings. Removes the two init-managed committed
  config fields `reviewSkill` and `publicRepoAcknowledgment` (the latter is
  deliberately removed as init-created config so a future `init` on a
  public/unknown repo requires fresh explicit acknowledgment; intended rationale
  is committed config owned by `init`). All unrelated fields are preserved via
  the existing config encoder; malformed config/non-object or malformed managed
  fields leave the whole file untouched with a value-free warning; if removing
  managed fields leaves zero keys the file is removed; an already-empty object
  without managed fields is left untouched.
- **Per-clone notes wiring:** removes exact canonical
  `+refs/notes/promptpacket:refs/notes/promptpacket` entries from
  `remote.<remote>.fetch` for configured remotes (all duplicates; preserving
  every other refspec, warning on leftover non-canonical notes mappings),
  exact `refs/notes/promptpacket` entries from `notes.rewriteRef` (preserving
  other values), and `notes.rewriteMode` only when it is a single exact
  init-set `concatenate` value. Custom rewrite mode/other refs/unrelated git
  config are never clobbered; pre-existing exact values indistinguishable from
  init-set values are removed (documented limitation).
- **Notes safety:** uninstall **never deletes** prompt notes or
  `refs/notes/promptpacket` by default. Only explicit `--delete-notes` deletes
  the **local** notes ref (`git update-ref -d`, no network, no remote changes)
  and warns loudly with the ADR 0010 caveats: other clones/remotes may retain
  notes, fetch or a stale clone's `pre-push` push can resurrect deleted notes
  (local notes history/objects may remain until GC), commits remain
  trailer-less, and remote notes deletion is manual/out of scope. `--dry-run`
  only plans deletion, performs no deletion, and uses dry-run warning wording
  ("would be deleted"); absent-ref wording is accurate too. Keep-forever
  default (ADR 0010) is unchanged; uninstall is not a retention feature.
- **Doctor clean state:** doctor conservatively detects an uninstalled or
  never-initialized repository only when **no** managed hook shim or preserved
  hook backup exists (a sentinel-prefixed but non-structurally-managed hook is
  also treated as an installed-artifact signal/not clean, and diagnosed as
  promptpacket-related/unrecognized), **no** managed notes wiring
  (canonical/conflicting notes fetch refspec, `notes.rewriteRef
  refs/notes/promptpacket`, single `notes.rewriteMode concatenate`), **no**
  init-managed config field (`reviewSkill`/`publicRepoAcknowledgment`;
  unreadable/malformed config does not qualify), and **no** unmodified managed
  skill file remains. Preserved notes ref, pending spool, capture watermark,
  caches and preserved unrelated config fields do not block clean detection. In
  that state hooks/notes checks are `ok` with explicit uninstalled wording and
  no fix/auto-repair plans, last-commit with no note/trailer (including unborn
  HEAD) is `ok`, and no public-repo acknowledgment is required (visibility
  check `ok`); capture, redaction and configuration checks still report real
  issues. Partial installs or installed-but-broken setups (any remaining
  signal) keep the normal diagnosis where missing hooks/notes wiring/config are
  broken. `--fix` scope is unchanged and performs no repairs/writes in the
  clean state.
- Evidence: issue #64; [init-design.md](../init-design.md#8-uninstall-implemented-issue-64),
  [transport.md](../transport.md),
  [doctor.md](../doctor.md#uninstalled-clean-state); `internal/setup/uninstall.go`,
  `internal/setup/uninstall_test.go`, `internal/setup/doctor.go`,
  `internal/cli/uninstall_e2e_test.go`, CLI help/README command docs.

### 2026-12-29 — embedded skill family install/uninstall/doctor scope (issue #79)

- `init` installs/updates every embedded skill (`promptpacket-review` and
  `promptpacket-skill-miner`, plus future mining skills) across all supported
  harness paths under the existing `reviewSkill` opt-out/policy semantics.
  Per-file unmanaged or locally modified/invalid-header skill files are
  preserved with a warning naming the relative path, and `--dry-run` still
  plans without applying.
- `uninstall` removes only unmodified promptpacket-managed skill files for
  every embedded skill × harness target plus each now-empty skill directory;
  unmanaged and locally modified skill files are preserved with warnings.
- Clean-state detection for `doctor` inspects all embedded skill targets (no
  unmodified managed skill file at any embedded skill/harness path qualifies
  as clean), and `doctor --fix` still never writes skill files.
- Evidence: issue #79; [skills.md](../skills.md);
  [init-design.md](../init-design.md); `internal/setup`, `internal/skill`.

### 2027-01-01 — issue #92 pre-push hook shim is offline; explicit publish outside init/doctor

- `init`, `doctor --fix` and `uninstall` still install, repair and remove the
  managed `pre-push` hook shim for compatibility (including legacy managed
  shims). The shim now invokes a silent, safe no-op `promptpacket hook pre-push`
  that makes no network call and no remote writes; hook chaining/preservation
  and the warning-only trust boundaries are unchanged, and `--fix` still never
  uses the network or changes notes/remote refs.
- `promptpacket publish` is a separate explicit command (preview by default;
  `--push` explicit non-force push) and is not part of init/doctor's repair or
  trust boundary. Uninstall notes-safety caveats now name explicit
  `publish --push`/`backfill --push` as the stale-clone push paths because
  pre-push no longer pushes notes.
- Evidence: issue #92; `internal/setup`, `internal/transport/hooks.go`,
  `internal/cli` (`publish` command); [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  2027-01-01 amendment.
