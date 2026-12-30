# ADR 0015: Copilot CLI session-store capture and git-notes backfill

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-30)

## Context

VS Code 1.151 runs GitHub Copilot agent sessions through Copilot CLI and
stores those sessions outside the legacy `workspaceStorage/<id>/chatSessions`
files: prompts and turns live in the Copilot CLI session store
(`~/.copilot/session-store.db` SQLite tables `sessions`, `turns`,
`session_files`, `assistant_usage_events`), with additional VS Code
agent-host state under `agentSessionData/` and `globalStorage/agent-host.db`.
The original Copilot provider read only `chatSessions`, so these sessions
were invisible to capture; no pending spool, watermark, note or trailer was
created and PR pipelines correctly reported a missing prompt log.

A missed capture can also happen for older reasons (hooks not installed yet,
temporary misconfiguration). Those commits may have no prompt log even though
the local harness sessions still exist. There was no supported repair path
short of manually seeding a pending spool and making new commits (which
cannot attach to the already-created commits).

## Decision

- **Read the Copilot CLI session store as a second Copilot source.** The
  built-in `copilot` provider also reads `~/.copilot/session-store.db`
  read-only (SQLite `mode=ro`, 1s busy timeout) and maps `turns` as
  `copilot`-sourced conversation turns: prompt text (redacted before
  storage), `entryId` `turn-<turnIndex>`, sequence `turnIndex + 1`, turn
  timestamp, model and `reasoningEffort` from `assistant_usage_events`, and
  per-turn file evidence from `session_files`. It never reads assistant
  response text (`turns.assistant_response`); optional `reasoningTail` comes
  from the sibling `session-state/<session-id>/events.jsonl` as amended
  below. It keeps per-conversation cursors in the existing opaque
  `capture-watermark.json` (`cursor.store = "copilotcli"`,
  `lastTurnIndex`). A local per-clone git config key
  `promptpacket.copilotcliUserDataDir` (optional `copilotcli:` prefix,
  never committed) overrides the default directory for Remote-SSH/dev-
  container mounts and tests; explicit `copilotcli:` test locations suppress
  the home default alongside legacy `copilotide:` paths.
- **Multi-repo attribution without workspace-folder metadata.** A session
  rooted in this repository with no evidence outside it is treated as a
  direct single-repo session; a session rooted elsewhere, or one that touched
  files outside this repository, requires in-repository file evidence per
  prompt. Prompts with no evidence in an evidence-required session are
  skipped rather than guessed across sibling repositories.
- **Add `promptpacket backfill` as a repair command.** `backfill --range
  <range> [--dry-run] [--json] [--push] [--remote <name>]` runs a full
  cursor-independent scan through the same capture providers and redaction
  layers, attributes prompts to commits in the requested range by committer
  timestamp windows (merge commits skipped like live transport), applies
  local exclusion/stale guards, and attaches `promptpacket-log/0.2` notes to
  commits that lack notes. Existing notes are never overwritten. Backfill
  writes notes only: existing commit messages are **not** rewritten and gain
  no `PromptPacket-*` trailers. It advances the capture watermark only when
  every scanned entry was accounted for (no skipped pre-range/existing-note/
  excluded/stale entries) and no scanned prompt is newer than the last
  processed range commit. `--push` explicitly pushes
  `refs/notes/promptpacket` non-force and is recorded as a user-invoked network
  call site in the ADR 0008 amendment.
- **Backfill is honest about fidelity.** It uses current redaction rules,
  turn-record timestamps (Copilot CLI `turns.timestamp` is turn completion
  time), reflog-at-backfill-time branch attribution, and the subset of
  optional fields available in the session store plus the sibling session
  events (reasoning tail when available; no token usage/outcomes). It is a
  repair path, not a substitute for live hook-time capture; the full matrix
  lives in [backfill.md](../backfill.md).
- **No schema or redaction-floor change.** Entries remain
  `promptpacket-log/0.2`; built-in redaction remains immutable and
  redaction-before-storage remains mandatory for both capture and backfill.
  `reasoningEffort` is mapped through the existing optional schema field.

## Consequences

- Newer VS Code/Copilot agent-host sessions become visible to normal capture
  and `doctor` on the next commit/sync; existing sessions can be repaired
  through `promptpacket backfill --range ... --push` and the PR pipeline
  surface updates after rerun/fetch.
- Backfilled commits lack trailer parity and optional fields and can have
  approximate timestamps/branch attribution; the pipeline and review table
  continue to work from notes, and `doctor` reports a note-without-trailer HEAD
  as broken (expected for backfilled commits until normal hooked commits
  resume).
- Local-only session data remains read-only and unredacted text is never
  persisted; multi-root prompts with insufficient evidence stay skipped.
- Backfill can recover proactively from future capture gaps only when the
  harness storage format is readable by the installed provider; a new format
  still requires provider support first.

## Amendments

### 2026-12-28 — Copilot CLI reasoning tail from session-state events

- The Copilot CLI source also reads `<store-dir>/session-state/<session-id>/events.jsonl`
  read-only when present (local paths only, 64 MiB cap, session id must be a
  single safe path segment), extracting only decoded
  `assistant.message.reasoningText`. `user.message` events delimit turns in
  session-store turn order; the per-assistant-step `turnId` resets for each
  user message and is not the store `turn_index`. Only turns after the capture
  cursor are read; raw text is passed in memory to the existing capture mapper,
  which redacts it and truncates to `reasoningTailLength` (redact-then-truncate;
  raw/full reasoning is never stored).
- Encrypted/opaque reasoning (`reasoningOpaque`) is ignored. Session-store
  `turns.assistant_response` is the final assistant answer, not reasoning, and
  is never substituted as a reasoning tail. A missing events file simply omits
  the optional tail; unreadable/oversized files warn value-free. Backfill uses
  the same capture scan, so rebuilt notes include the redacted tail when the
  local session-state events exist. Evidence: `internal/capture/copilot_events.go`,
  `internal/capture/copilot_store.go`, `internal/capture/copilot_store_test.go`;
  details in [backfill.md](../backfill.md) and [configuration.md](../configuration.md).

### 2026-12-30 — Branch targeting, stale-window override, notes-only pipeline comment (issue #63)

- **Branch/base targeting sugar.** `promptpacket backfill --branch <branch>
  --base <base-ref>` resolves the target range deterministically to
  `<base-ref>..<branch>` using the existing `--range` semantics (chronological
  committer-timestamp sort, merge skips, parent-time lower bound, existing
  notes preserved) and reports the resolved range in human and JSON output.
  `--base` is required with `--branch` (no default base branch is inferred);
  `--branch` combined with `--range` and `--base` without `--branch` are usage
  errors (exit 2). Values must be non-empty, non-option-like valid git ref
  names (literal `HEAD` accepted; revision syntax belongs in `--range`) and
  are validated without trimming: leading/trailing or internal whitespace,
  control characters and invalid syntax fail with value-free errors. No
  PR-number resolution, forge lookup, `--pr` flag, forge token or comment POST
  exists.
- **Explicit stale-window override.** `--include-stale` bypasses only the
  effective `attachStaleWindowDays` entry cutoff for that backfill run
  (default still skips stale entries), emitting a loud value-free warning with
  the effective N-day value and an additive `includeStale` boolean in the
  `promptpacket-backfill/0.1` JSON report. It works with `--dry-run` (writes
  nothing) and explicit `--push`; existing notes are never overwritten, local
  exclusions still apply, and the watermark-advance gate is unchanged (advance
  only when no entries were skipped and the newest scanned entry is not newer
  than the last processed commit). Normal capture/hooks never bypass the
  cutoff. `--include-stale` is an explicit manual repair override for that one
  backfill run and bypasses the effective `attachStaleWindowDays` cutoff even
  when config layers or an org policy clamp or lock the setting; it is not a
  config override, and normal capture/hooks still enforce the effective policy.
- **Watermark-passed entries clarified (no new flag).** `capture.FullScan`
  already ignores capture-watermark cursors, so entries behind the capture
  watermark are eligible whenever local session data still exists. No separate
  watermark override flag is added; the hard limits remain that local harness
  session data must still exist, existing notes are never overwritten, and
  commit-message trailers cannot be added without rewriting history.
- **Binary stays notes-only; PR comment update remains pipeline-owned.**
  `backfill --push` publishes `refs/notes/promptpacket`; refreshing a PR
  comment stays with the copy-and-own PR pipeline/upsert helper on rerun
  ([examples/README.md](../../examples/README.md)). No forge API call,
  comment POST or token config is added, so there is no new network call site
  and the [ADR 0008](0008-privacy-visibility-and-network-boundary.md) network
  enumeration is unchanged.
- Evidence: `internal/backfill/backfill.go`,
  `internal/backfill/backfill_test.go`, `internal/cli/cli.go`,
  `internal/cli/backfill_e2e_test.go`; details in
  [backfill.md](../backfill.md) and
  [examples/README.md](../../examples/README.md).

## Decision record

- Status: **Accepted** (2026-12-28), prompted by an investigate request with
  live Azure DevOps two-repo test data on 2026-12-28/29; implementation in
  this change (`internal/capture/copilot_store.go`,
  `internal/backfill/backfill.go`, `promptpacket backfill` CLI,
  `docs/backfill.md`, `docs/configuration.md`, `README.md`).
- Evidence: live `~/.copilot/session-store.db` contained 2 sessions and 8
  turns across the two bio-page repositories while v0.2.0 `capture --dry-run`
  reported 0 entries; after this change capture previews 6 entries for
  `basic-bio-page` and 3 for `second-bio-page` (the shared multi-repo prompts
  appear in both; two no-evidence prompts are skipped).
- Related: [ADR 0002](0002-capture-integration.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md); details in
  [backfill.md](../backfill.md) and
  [configuration.md](../configuration.md#harness-session-discovery-and-remote-ssh--dev-container-override).
- The ADR 0004 D3 field decision is amended 2026-12-28 to record this
  Copilot CLI session-store `assistant_usage_events.reasoning_effort` source as
  the first source that populates optional `reasoningEffort` (see
  [ADR 0004](0004-prompt-log-schema-and-versioning.md), Amendments 2026-12-28).
