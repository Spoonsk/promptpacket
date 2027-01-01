# Backfilling missing prompt logs

*Status: implemented. `promptpacket backfill` reconstructs missing
`refs/notes/promptpacket` notes for existing commits from local harness
session data, using the same capture providers, redaction engine and
`promptpacket-log/0.2` schema as normal hook-time capture. Recorded in
[ADR 0015](adr/0015-copilot-cli-session-store-and-backfill.md); Claude Code
capture provider posture in the
[ADR 0002](adr/0002-capture-integration.md#amendments) (2026-12-29 amendment).*

## When to use it

Use backfill to repair commits made while:

- PromptPacket hooks/config were not active yet;
- a harness session storage format was not yet readable by the installed
  PromptPacket version (for example VS Code 1.151 Copilot agent-host sessions
  stored by Copilot CLI);
- or capture was otherwise missed but the raw session data still exists on
  this machine.

Backfill never invents prompts. It only reads sessions currently available to
the capture providers.

## Usage

```bash
promptpacket backfill --range main..HEAD --dry-run --json
promptpacket backfill --range main..HEAD
promptpacket backfill --range main..HEAD --include-stale
promptpacket backfill --branch feature/my-branch --base main --dry-run --json
promptpacket backfill --branch feature/my-branch --base main --include-stale
promptpacket backfill --branch feature/my-branch --base main --push
```

Options:

| Option | Meaning |
| --- | --- |
| `--range <range>` | Commits to consider: a git range such as `main..HEAD` (recommended) resolved with `git rev-list --reverse`, or a single commit-ish such as `HEAD` (default) resolved with `git rev-parse`. Cannot be combined with `--branch`/`--base`. The lower time bound is the first range commit's parent committer time; for a parentless root commit there is no lower time bound, so all scanned prompts up to its committer time are eligible. If the range base has a parent but its timestamp cannot be read (for example a shallow clone with a missing parent object), backfill fails loudly rather than applying an unbounded window. |
| `--branch <branch>` | Target branch for explicit `<base-ref>..<branch>` targeting with the same range resolution semantics as `--range`. Requires `--base`; no default base branch is inferred and there is no PR-number or forge resolution (`--pr`, forge API lookup, comment POST and forge tokens do not exist in the binary). Mutually exclusive with `--range`. The value must be a non-empty, non-option-like git ref name (or literal `HEAD`; arbitrary revision expressions belong in `--range`); leading/trailing or internal whitespace, control characters, invalid/empty/option-like values are rejected with value-free errors and never trimmed. The resolved `<base-ref>..<branch>` range is reported in human and JSON output. |
| `--base <ref>` | Explicit base ref required with `--branch` for `<base-ref>..<branch>` targeting (for example `main`, `origin/main`, a tag or a ref name); no default is inferred. Same value validation (whitespace rejected, not trimmed) and value-free errors as `--branch`. |
| `--include-stale` | Bypasses **only** the effective `attachStaleWindowDays` entry cutoff for this backfill run. Default remains skip stale entries. When active, backfill emits a loud value-free warning naming the override and the effective N-day value, and the JSON report carries `includeStale: true`. Works with `--range` or `--branch`/`--base`, with `--dry-run` (still writes nothing) and explicit `--push`. It is an explicit manual repair override for that one run: it bypasses the effective cutoff even when config layers or an org policy clamp or lock the setting; it is not a config override, and normal capture/hooks still enforce the effective policy. Existing notes are never overwritten; capture exclusions still apply; the watermark-advance gate is unchanged. |
| `--dry-run` | Read, redact and plan without writing notes, updating the capture watermark or pushing. Cannot be combined with `--push`. |
| `--json` | Value-free JSON report (`promptpacket-backfill/0.1`): `schemaVersion`, `ok`, `exitCode`, `error` (value-free, omitted on success; present when a failing `--push` run still emits JSON), plus `range` (the resolved `<base-ref>..<branch>` when branch-targeting), `dryRun`, `includeStale` (additive boolean field; always present), `commitsConsidered`, `commitsAttached`, `entriesAttached`, `commitsAlreadyLogged`, `entriesSkipped`, `excludedCount`, `attachments` (commit SHA/short SHA and entry count), `warnings`, and publication fields when `--push` ran: `pushed`, `pushRemote`, `publicationStatus` (`synced`/`pending`/`failed`), additive `pushAttempts`, `mergedFromRemoteNoteCount`, `reconciled` and `recovery` — counts, SHAs, warning text, status flags and value-free diagnostics only, never prompt text. |
| `--push` | After writing notes, publish `refs/notes/promptpacket` to the selected remote through the same shared safe publication/reconciliation path as `promptpacket publish --push` (temp-ref fetch with configured refspec mapping cleared, both-authors note merge, non-force push only never force/delete, bounded 3-attempt retry, post-push verification, synced/pending/failed publication status and local value-free status state). This is the only network operation in `backfill`; it uses existing git credentials, never force-pushes the notes ref and cannot overwrite another author's remote notes. Failures exit non-zero, report value-free failed status/recovery and retain local notes (remote arguments/credentials are not echoed). The binary stays notes-only and never posts forge comments or takes forge tokens; to refresh a PR comment, rerun your copy-and-own PR pipeline (or its upsert helper) after the push. |
| `--remote <name>` | Remote for `--push` (default `origin`). Requires `--push`; names beginning with `-` or containing whitespace are rejected. |

Exit codes: `0` success (including nothing to do), `1` repository/git/backfill
error (including `--push` when no local `refs/notes/promptpacket` ref exists, or
the non-force push/reconciliation fails or exhausts its bounded retries; with
`--json` a failed push still prints a value-free JSON report carrying
`ok:false`, `exitCode:1`, `error`, `publicationStatus:"failed"` and `recovery`),
`2` usage error (including `--branch`
combined with `--range`, `--base` without `--branch`, `--branch` without
`--base`, and empty/option-like/invalid ref values).

## What it does

1. Performs a full, cursor-independent scan of the configured capture
   providers for this repository (OpenCode SQLite, legacy VS Code Copilot
   `workspaceStorage/chatSessions`, the Copilot CLI session store
   `~/.copilot/session-store.db` plus its sibling
   `~/.copilot/session-state/<session-id>/events.jsonl` used by newer VS Code
   agent-host sessions, and Claude Code JSONL session transcripts under
   `~/.claude/projects` / `$CLAUDE_CONFIG_DIR` / `promptpacket.claudecodeUserDataDir`).
   Prompts and reasoning text are redacted with the
   current built-in plus repo/org/local rule layers before they leave the
   capture package; raw prompt/reasoning text is never written to notes.
2. Considers commits in the requested range (`--range`, or the resolved
   `<base-ref>..<branch>` for `--branch`/`--base` targeting) ordered
   chronologically by committer timestamp (stable tie-break for equal times; a
   value-free warning is emitted if `git rev-list --reverse` order was not
   chronological). For each ordinary commit, prompts whose timestamps fall
   after the previous commit and up to this commit's committer time form that
   commit's bucket. Merge commits are skipped with their prompts left pending
   for the next ordinary commit.
3. Skips commits that already have a `refs/notes/promptpacket` note without
   modifying them (every ordinary commit with a note is counted in
   `commitsAlreadyLogged`), and honours local
   `promptpacket.excludeConversation` exclusions and the effective
   `attachStaleWindowDays` window (measured against each commit's time) unless
   `--include-stale` explicitly overrides only that entry cutoff for the run.
   Exclusions and existing-note preservation are never bypassed.
4. Attributes branches with this worktree's reflog at each prompt timestamp
   using the same branch-attribution algorithm as the hooks, then runs the same
   transport defensive redaction/normalization pass as live attach (built-in
   plus effective repo/org/local rules, value-free redaction warning if it
   replaced anything), encodes the `promptpacket-log/0.2` container and writes
   the note with a **non-force** `git notes --ref=refs/notes/promptpacket add`.
   If a note appears concurrently between the read and write, git refuses the
   non-force add and the existing note is preserved (entries counted skipped,
   value-free warning).
5. Updates the per-clone capture watermark only when every scanned entry was
   accounted for (no skipped pre-range/existing-note/excluded/stale entries)
   and no scanned prompt is newer than the last commit processed, so neither a
   skipped prompt nor a future commit's prompt is silently marked consumed.
   This gate is unchanged under `--include-stale`: stale entries attached by
   the override count as attached, while any skipped entry (including an
   existing note's bucket) still keeps the watermark untouched.
   `--push` then publishes the notes ref through the shared safe
   publication/reconciliation path (non-force; reconciles remote notes with
   local notes preserving both authors, retries collisions up to 3 attempts,
   reports synced/pending/failed publication status, and on ultimate failure
   exits non-zero with a value-free failed status + recovery path while
   retaining local notes).

## Branch and base targeting (`--branch`/`--base`)

`--branch <branch> --base <base-ref>` is sugar for the range
`<base-ref>..<branch>`: both are required (there is no default base branch),
the pair cannot be combined with `--range`, and the resolved range is reported
in human and JSON output. Both values must be non-empty, non-option-like git ref names (for example
`feature/my-branch` and `main`/`origin/main`; literal `HEAD` is accepted,
arbitrary revision syntax like `HEAD~1` belongs in `--range`), validated
without trimming: leading/trailing or internal whitespace, control characters,
empty/option-like values and revision syntax are rejected with value-free
errors that do not echo the values.
Resolution uses the same `git rev-list --reverse` range semantics, chronological
commit sort, merge skips, parent-time lower bound and existing-note preservation
as `--range`. There is no PR-number resolution, forge lookup, `--pr` flag,
forge token or comment POST: the binary remains notes-only and adds no network
call site.

## Stale-window override and watermark-passed entries

By default backfill applies the effective `attachStaleWindowDays` cutoff
(measured against each commit's committer time) and skips stale entries, just
like hook-time attach. `--include-stale` bypasses **only** that entry cutoff
for the current backfill run: stale entries become eligible, a loud value-free
warning names the override and the effective N-day value, and `--json` reports
`includeStale: true` (additive to `promptpacket-backfill/0.1`). It works with
`--dry-run` (still writes no note/watermark) and with explicit `--push`.
Existing notes are never overwritten, local conversation exclusions still
apply, and the watermark-advance gate is unchanged (advance only when no entries
were skipped and the newest scanned entry is not newer than the last processed
commit). Normal capture/hooks never bypass the cutoff. `--include-stale` is an
explicit manual repair override for that one backfill run and bypasses the
effective `attachStaleWindowDays` cutoff even when config layers or an org
policy clamp or lock the setting; it is not a config override, and normal
capture/hooks still enforce the effective policy.

**Watermark-passed entries need no override:** backfill performs a full scan
through `capture.FullScan`, which already ignores capture-watermark cursors, so
entries behind the capture watermark are eligible whenever the local session
data still exists on this machine. There is no separate watermark override flag
(and none is added); the hard limits are that the local harness session data
must still exist, existing notes are never overwritten, and commit-message
trailers cannot be added without rewriting history.

## Pipeline-owned PR comment after `--push`

Backfill is notes-only and never posts to forges (no forge API call, comment
POST, token config or `--pr`; ADR 0008's network call site list is unchanged —
only the explicit `--push` notes push). The repair flow for an existing PR is:
run `promptpacket backfill ... --push` to publish `refs/notes/promptpacket`,
then rerun your copy-and-own PR pipeline (or its upsert helper) so it fetches
the notes ref and updates the existing marker PR comment in place rather than
creating a duplicate. The review table reads notes, so the prompt table appears
for the backfilled commits after the pipeline rerun.

## Copilot CLI session store support

Newer VS Code releases run Copilot agent sessions through Copilot CLI and
store them outside `workspaceStorage/<id>/chatSessions`:

- `~/.copilot/session-store.db` (SQLite: `sessions`, `turns`,
  `session_files`, `assistant_usage_events`), used by capture, doctor and
  backfill;
- `~/.copilot/session-state/<session-id>/events.jsonl` and `workspace.yaml`,
  and VS Code's `agentSessionData`/`agent-host.db`/`state.vscdb`. PromptPacket
  reads only `events.jsonl` (read-only) to recover decoded
  `assistant.message.reasoningText` for the optional `reasoningTail`; the
  other VS Code agent-host state is not read.

Capture reads the session store read-only via SQLite and maps `turns` as
conversation turns (source `copilot`); `turn_index` values are treated as
source-order positions and may be sparse, 1-based or gapped (the per-conversation
cursor compares the last seen `turn_index` against the store maximum rather than
row count). When the sibling `session-state/<session-id>/events.jsonl` exists,
its `assistant.message.reasoningText` values are grouped by user turn
(`user.message` events delimit turns positionally in the store's ordered
`turn_index` list; the per-assistant-step `turnId` resets per user message and
is not the store's turn index), mapped to the actual store `turn_index`, passed
through the existing capture redaction step, and truncated to
`reasoningTailLength` at a word boundary before storage (capture default 2,000
characters). If the events user-message count does not
match the store's turn count, the optional tail is omitted with a value-free
warning rather than shifted to the wrong turn. Encrypted/opaque reasoning
(`reasoningOpaque`) is ignored. The store's `turns.assistant_response` is the
final assistant answer, not reasoning, and is never used as a reasoning tail;
a missing/unreadable/oversized events file simply leaves the optional
`reasoningTail` absent (unreadable/oversized warns value-free). Local config
key `promptpacket.copilotcliUserDataDir` (local git config, never committed;
optional `copilotcli:` prefix) points at another `.copilot` directory for
Remote-SSH/dev-container mounts or controlled runs; a missing default store in
a Remote-SSH/dev-container environment warns loudly as a missing log, matching
the legacy Copilot source. `doctor` reports the store path, visible
sessions/turns and cursor-ahead checks without reading prompt text.

## Claude Code JSONL support

Claude Code writes local session transcripts as JSONL under its config
directory's `projects/` tree (`~/.claude/projects/<encoded-project>/<session-id>.jsonl`
by default, or `$CLAUDE_CONFIG_DIR/projects`; a local per-clone
`promptpacket.claudecodeUserDataDir` override names either the Claude config
directory containing `projects/` or a `projects` directory for mounts/tests).
Backfill works automatically through the same provider scan with no Claude
Code special-case:

- only direct `*.jsonl` session transcripts under project directories are read
  (nested `subagents/` and `tool-results/` are not prompts; `*.orphaned-*`
  backups are skipped; symlinks are not followed; 64 MiB per file and a
  2,000-file scan cap); reads are read-only with no network calls;
- human prompts are `type:"user"` text records, excluding tool results,
  sidechain/subagent records, meta/compaction/warmup/slash-command and `!`
  shell records; malformed transcript structure fails loud value-free and skips
  that session's prompts;
- assistant `message.model` supplies model identity, decoded `thinking` blocks
  supply the optional redacted/truncated `reasoningTail` (opaque ignored),
  write/edit `tool_use` paths supply `filesChanged` and path/shell inputs give
  multi-repo evidence, and timestamps are the prompt record's RFC 3339 UTC time;
- deterministic `entryId` is the native prompt `uuid` and `sequence` is the
  human-prompt ordinal; backfill's full scan ignores the capture cursor and
  attaches matching notes to commits whose committer-time window includes the
  prompt; the normal capture watermark advances only under the generic backfill
  conditions above;
- branch attribution uses the worktree reflog at backfill time (ambiguous
  remains explicit `unknown`); the provider never stamps branch;
- **validation note:** no live real-world Claude Code transcript validation was
  run for the provider (synthetic fixtures only); a volunteer Claude Code
  tester should confirm real record shapes/markers before relying on backfill
  for a live Claude Code install (see
  [capture-evaluation.md](capture-evaluation.md) §16).

## Backfill caveats (what backfill cannot fully reproduce)

Backfill is a repair path, not identical to live hook-time capture:

| Area | Live capture | Backfill |
| --- | --- | --- |
| Commit trailers | `commit-msg` writes `PromptPacket-*` trailers; `post-commit` hash matches the note | **No trailers.** Existing commit messages are history; backfill only adds notes and never rewrites commits. The pipeline/table works from notes; `doctor` reports a note-without-trailer HEAD as broken (missing/mismatched trailer), so treat that as expected for a backfilled commit rather than a hook failure. |
| Prompt timestamp | Capture stores the prompt timestamp available in the session record | Copilot CLI turns are timestamped when the turn record completes (assistant response time), not exact keystroke time. A commit made before the turn finishes or right at a boundary can be bucketed to a neighbouring commit. |
| Commit assignment | Pending prompts attach to the next ordinary commit at real time | Assigned by committer timestamp windows inside the requested range (`--range`, or `<base-ref>..<branch>`), ordered chronologically by committer timestamp (stable tie-break; value-free warning if rev-list order was not chronological); prompts outside the range, after the last commit, or before the range base parent time are skipped (and prompt buckets for merge commits wait for the next ordinary commit by timestamp order). A shallow/missing range-base parent fails loudly rather than opening an unbounded window. |
| Optional fields | Reasoning tail/usage/outcomes where the provider exposes them | Copilot CLI capture maps prompt, model, `reasoningEffort`, `filesChanged` and timestamp; `reasoningTail` comes from the sibling `session-state/<session-id>/events.jsonl` `assistant.message.reasoningText` when available (redacted then truncated). Token `usage` and `outcomes` remain unavailable from the session-store tables and omitted. |
| Reasoning source | Hook-time reasoning text from the harness | Decoded `assistant.message.reasoningText` from `session-state/<session-id>/events.jsonl` when present; absent/opaque-only reasoning leaves the optional tail out. `turns.assistant_response` is the final assistant answer, not reasoning, and is never substituted. |
| Multi-root attribution | New Copilot provider classifies by file evidence too; legacy workspace metadata lists workspace folders | The session-store DB records the session cwd, not workspace folder membership. A session whose cwd is this repo with no file evidence outside it is treated as direct; a session that touched files outside is evidence-required, so evidence-less prompts (questions/analysis) can be skipped instead of guessed. |
| Branch attribution | Reflog at commit time | Reflog at backfill time; trimmed/expired reflog, branch renames, detached/orphan switches and future-skew guards still resolve conservatively to `unknown` as documented in [transport.md](transport.md#branch-attribution-schema-v02-issue-25). |
| Redaction rules | Rules in force when the prompt was captured | Current built-in plus repo/org/local rules in force when backfill runs (stronger/newer rules apply; old rule versions are not replayed). |
| Existing notes | Hooks append/update carefully | Never overwritten (even with `--include-stale`); commits with a note are counted and skipped (non-force note add also refuses a concurrently appearing note). A note created before a newly supported optional field existed (for example Copilot CLI `reasoningTail`) is not upgraded on rerun unless that note is deliberately removed and backfilled again. |
| Stale window | Pending entries older than `attachStaleWindowDays` are skipped; hooks never bypass | Same default skip by effective `attachStaleWindowDays` against each commit's time; `--include-stale` bypasses only that entry cutoff for the backfill run with a loud value-free warning naming the effective N-day value and `includeStale: true` in JSON. Local exclusions, existing-note preservation and the watermark gate are unchanged; normal capture/hooks never bypass the cutoff. |
| Redaction enforcement | Capture redaction then transport defensive pass before attach | Backfill entries pass the same capture redaction plus the same transport defensive redaction/normalization pass (built-in + effective repo/org/local rules) before encoding/writing the note; any replacement is warned value-free. |
| Capture watermark | Advances on hook capture | `capture.FullScan` ignores capture-watermark cursors, so watermark-passed entries are already eligible whenever local session data exists (no separate override flag). The normal watermark advances only if no scanned entry was skipped (pre-range, existing-note bucket, excluded or stale) and no scanned prompt is newer than the last backfilled range commit; otherwise it is left untouched so skipped/newer prompts are not silently consumed (subsequent normal capture may re-emit prompts; transport deduplicates). Under `--include-stale`, entries attached by the override count as attached and the same gate applies. |
| Push | Explicit `promptpacket publish --push` (preview by default) or `backfill --push`; pre-push hook never pushes | `--push` publishes `refs/notes/promptpacket` explicitly through the shared safe reconciliation path (non-force, never force/delete; bounded retry; both authors' notes preserved; synced/pending/failed publication status + recovery path). A diverged remote is reconciled and published rather than overwritten; a persistent failure exits non-zero with failed status in output/JSON and local notes retained. The pre-push hook performs no implicit remote writes. |
| PR comment | Pipeline renders the prompt table from notes it fetches on the PR event | The binary never posts forge comments, takes no forge token and has no `--pr`. After `backfill --push` publishes the notes ref, rerun the copy-and-own PR pipeline (or its upsert helper) to update the existing marker comment in place. |

Backfill never stores raw prompt text and never changes code, commits or
working-tree files; it writes local git notes, may update the local capture
watermark under the conditions above, and (with `--push`) publishes the notes
ref through the shared safe reconciliation path (non-force, bounded retry,
synced/pending/failed publication status with recovery path; a failed push
still emits failed status in JSON/human output and retains local notes). It never posts forge comments or takes forge tokens: PR-comment refresh is
owned by your copy-and-own pipeline after the push and a rerun. Writes are one
note per commit: if a run fails mid-way, earlier notes
remain written; re-running backfill is idempotent and skips commits that
already have notes. To refresh existing notes with newly supported fields,
remove the affected notes deliberately, re-run backfill, and push the
fast-forward notes ref update (non-force).
