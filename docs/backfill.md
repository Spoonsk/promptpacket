# Backfilling missing prompt logs

*Status: implemented. `promptpacket backfill` reconstructs missing
`refs/notes/promptpacket` notes for existing commits from local harness
session data, using the same capture providers, redaction engine and
`promptpacket-log/0.2` schema as normal hook-time capture. Recorded in
[ADR 0015](adr/0015-copilot-cli-session-store-and-backfill.md).*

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
promptpacket backfill --range main..HEAD --push
```

Options:

| Option | Meaning |
| --- | --- |
| `--range <range>` | Commits to consider: a git range such as `main..HEAD` (recommended) resolved with `git rev-list --reverse`, or a single commit-ish such as `HEAD` (default) resolved with `git rev-parse`. For a parentless root commit there is no lower time bound, so all scanned prompts up to its committer time are eligible. |
| `--dry-run` | Read, redact and plan without writing notes, updating the capture watermark or pushing. Cannot be combined with `--push`. |
| `--json` | Value-free JSON report (`promptpacket-backfill/0.1`): counts and commit SHAs only, never prompt text. |
| `--push` | After writing notes, push `refs/notes/promptpacket` to the selected remote so a PR pipeline can fetch it. This is the only network operation in `backfill`; it is non-force and uses existing git credentials. |
| `--remote <name>` | Remote for `--push` (default `origin`). Requires `--push`; names beginning with `-` or containing whitespace are rejected. |

Exit codes: `0` success (including nothing to do), `1` repository/git/backfill
error, `2` usage error.

## What it does

1. Performs a full, cursor-independent scan of the configured capture
   providers for this repository (OpenCode SQLite, legacy VS Code Copilot
   `workspaceStorage/chatSessions`, and the Copilot CLI session store
   `~/.copilot/session-store.db` plus its sibling
   `~/.copilot/session-state/<session-id>/events.jsonl` used by newer VS Code
   agent-host sessions). Prompts and reasoning text are redacted with the
   current built-in plus repo/org/local rule layers before they leave the
   capture package; raw prompt/reasoning text is never written to notes.
2. Considers commits in `--range` in chronological order. For each ordinary
   commit, prompts whose timestamps fall after the previous commit and up to
   this commit's committer time form that commit's bucket. Merge commits are
   skipped with their prompts left pending for the next ordinary commit.
3. Skips commits that already have a `refs/notes/promptpacket` note without
   modifying them, and honours local `promptpacket.excludeConversation`
   exclusions and the effective `attachStaleWindowDays` window (measured
   against each commit's time).
4. Attributes branches with this worktree's reflog at each prompt timestamp
   using the same branch-attribution algorithm as the hooks, encodes the
   `promptpacket-log/0.2` container and writes the note with
   `git notes --ref=refs/notes/promptpacket add`.
5. Updates the per-clone capture watermark only when every scanned entry was
   accounted for (no skipped pre-range/existing-note/excluded/stale entries)
   and no scanned prompt is newer than the last commit processed, so neither a
   skipped prompt nor a future commit's prompt is silently marked consumed.
   `--push` then pushes the notes ref (non-force; a diverged remote notes ref
   fails loudly).

The PR pipeline and review table read notes, so once the notes ref is pushed
and the pipeline runs again the prompt table appears for the backfilled
commits.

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
conversation turns (source `copilot`). When the sibling
`session-state/<session-id>/events.jsonl` exists, its
`assistant.message.reasoningText` values are grouped by user turn
(`user.message` events delimit turns in session-store turn order; the
per-assistant-step `turnId` resets per user message and is not the store's
turn index), passed through the existing capture redaction step, and truncated
to `reasoningTailLength` before storage. Encrypted/opaque reasoning
(`reasoningOpaque`) is ignored. The store's `turns.assistant_response` is the
final assistant answer, not reasoning, and is never used as a reasoning tail;
a missing/unreadable/oversized events file simply leaves the optional
`reasoningTail` absent (unreadable/oversized warns value-free). Local config
key `promptpacket.copilotcliUserDataDir` (local git config, never committed;
optional `copilotcli:` prefix) points at another `.copilot` directory for
Remote-SSH/dev-container mounts or controlled runs. `doctor` reports the
store path, visible sessions/turns and cursor-ahead checks without reading
prompt text.

## Backfill caveats (what backfill cannot fully reproduce)

Backfill is a repair path, not identical to live hook-time capture:

| Area | Live capture | Backfill |
| --- | --- | --- |
| Commit trailers | `commit-msg` writes `PromptPacket-*` trailers; `post-commit` hash matches the note | **No trailers.** Existing commit messages are history; backfill only adds notes and never rewrites commits. The pipeline/table works from notes; `doctor` reports a note-without-trailer HEAD as broken (missing/mismatched trailer), so treat that as expected for a backfilled commit rather than a hook failure. |
| Prompt timestamp | Capture stores the prompt timestamp available in the session record | Copilot CLI turns are timestamped when the turn record completes (assistant response time), not exact keystroke time. A commit made before the turn finishes or right at a boundary can be bucketed to a neighbouring commit. |
| Commit assignment | Pending prompts attach to the next ordinary commit at real time | Assigned by committer timestamp windows inside `--range`; prompts outside the range, after the last commit, or before the range base are skipped (and prompt buckets for merge commits wait for the next ordinary commit). |
| Optional fields | Reasoning tail/usage/outcomes where the provider exposes them | Copilot CLI capture maps prompt, model, `reasoningEffort`, `filesChanged` and timestamp; `reasoningTail` comes from the sibling `session-state/<session-id>/events.jsonl` `assistant.message.reasoningText` when available (redacted then truncated). Token `usage` and `outcomes` remain unavailable from the session-store tables and omitted. |
| Reasoning source | Hook-time reasoning text from the harness | Decoded `assistant.message.reasoningText` from `session-state/<session-id>/events.jsonl` when present; absent/opaque-only reasoning leaves the optional tail out. `turns.assistant_response` is the final assistant answer, not reasoning, and is never substituted. |
| Multi-root attribution | New Copilot provider classifies by file evidence too; legacy workspace metadata lists workspace folders | The session-store DB records the session cwd, not workspace folder membership. A session whose cwd is this repo with no file evidence outside it is treated as direct; a session that touched files outside is evidence-required, so evidence-less prompts (questions/analysis) can be skipped instead of guessed. |
| Branch attribution | Reflog at commit time | Reflog at backfill time; trimmed/expired reflog, branch renames, detached/orphan switches and future-skew guards still resolve conservatively to `unknown` as documented in [transport.md](transport.md#branch-attribution-schema-v02-issue-25). |
| Redaction rules | Rules in force when the prompt was captured | Current built-in plus repo/org/local rules in force when backfill runs (stronger/newer rules apply; old rule versions are not replayed). |
| Existing notes | Hooks append/update carefully | Never overwritten; commits with a note are counted and skipped. A note created before a newly supported optional field existed (for example Copilot CLI `reasoningTail`) is not upgraded on rerun unless that note is deliberately removed and backfilled again. |
| Capture watermark | Advances on hook capture | Advanced only if no scanned entry was skipped (pre-range, existing-note bucket, excluded or stale) and no scanned prompt is newer than the last backfilled range commit; otherwise it is left untouched so skipped/newer prompts are not silently consumed (subsequent normal capture may re-emit prompts; transport deduplicates). |
| Push | Pre-push helper runs on branch push | `--push` pushes `refs/notes/promptpacket` explicitly, non-force; a diverged remote notes ref fails loudly. |

Backfill never stores raw prompt text and never changes code, commits or
working-tree files; it writes local git notes, may update the local capture
watermark under the conditions above, and (with `--push`) publishes the notes
ref. Writes are one note per commit: if a run fails mid-way, earlier notes
remain written; re-running backfill is idempotent and skips commits that
already have notes. To refresh existing notes with newly supported fields,
remove the affected notes deliberately, re-run backfill, and push the
fast-forward notes ref update (non-force).
