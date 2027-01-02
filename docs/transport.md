# Git-notes transport — hooks, spool, trailers and extractor

*Status: implemented for issue #5, with attach-time branch attribution added
for issue #25 (schema `promptpacket-log/0.2`), log-pollution guards added
for issue #26 (local conversation exclusion, 30-day stale window, orchestrator
default exclusion, future-skew branch-unknown guard, merge/cherry-pick/revert/
rebase-pick attach guards) and the commit-path performance-budget slices added
for issue #27 (real commit-path CI benchmark fixture and latency reporting,
hard internal commit-path timeout, no-network-on-commit proof/audit, and the
incremental-capture watermark obligation) and behavior settings plus org-policy
bounds/locks for issue #28 (canonical table in
[configuration.md](configuration.md): `attachStaleWindowDays` and
`hookTimeoutSeconds` wired end to end with repo/machine/org-policy overrides),
capture integration implemented for issue #50 (hook-time OpenCode/Copilot/Claude
Code session capture behind the internal capture interface, redaction before pending
write, per-clone watermark and multi-repo targeting; Claude Code third provider
in issue #62, see [capture-evaluation.md](capture-evaluation.md) §16), and notes retention
decided for issue #31 (document-and-stop, keep-forever default, reserved
`notesRetentionDays` setting, no retention cleanup implementation — the
separate `uninstall --delete-notes` local notes-ref opt-in is not retention;
see [retention decision](#retention-decision-and-future-options-2026-12-28) and
[ADR 0010 amendment](adr/0010-notes-retention-keep-forever-default.md)), and
pre-push performs no implicit remote writes while explicit previewable notes
publication (`promptpacket publish`, preview by default, non-force `--push`)
was implemented for issue #92 and made safe under concurrent authors with
shared reconciliation, bounded retry and a visible publication status model
for issue #93.
Recorded in [ADR 0005](adr/0005-git-notes-transport-and-commit-path-contract.md)
and [ADR 0010](adr/0010-notes-retention-keep-forever-default.md).
Notes live under
`refs/notes/promptpacket` (2026-12-25 decision); capture runs at commit-msg
hook time and writes only redacted pending entries (capture-time branch
stamping remains future work), and PR presentation pipelines are copy-and-own
examples under [`examples/`](../examples/README.md). This document describes
the shipped mechanics, automatic capture input, and the verified
rewrite/squash behaviour. `promptpacket doctor` diagnoses why a prompt log
was not attached across the hooks, per-clone notes config, capture harness
locations/watermark/pending spool, redaction/configuration layers, last commit
and public-repo acknowledgment (read-only by default, safe reversible `--fix`
for hooks/notes wiring); see [doctor.md](doctor.md).*

## What travels where

| Piece | Location | Contents |
| --- | --- | --- |
| Identifier trailer | Commit message bottom trailer block | `PromptPacket-*` trailers: log schema, prompt count, note-body hash, session ids, model labels |
| Redacted transcript | Git note for the commit under `refs/notes/promptpacket` | JSON container `{"entries":[...]}` per [schema-proposal.md](schema-proposal.md) §5.3; every entry carries its own `schemaVersion` (`promptpacket-log/0.2`); entries include optional attach-time branch attribution (`branch`, `branchBasis`) |
| Pending input | `<git-dir>/promptpacket/pending.json` (normal clone: `.git/promptpacket/pending.json`) | Already-redacted container(s) written by hook-time capture or fixtures, waiting for the next commit |
| Capture watermark (local) | `<common-git-dir>/promptpacket/capture-watermark.json` (per-clone, uncommitted) | Per `(source, conversation.id)` captured cursor and provider scan signature/file identity; never prompt text |
| Publication status (local) | `<common-git-dir>/promptpacket/publish-status.json` (per-clone, uncommitted) | Per-remote value-free publication bookkeeping from explicit `publish --push`/`backfill --push`: remote name, notes ref, synced/pending/failed status, object ids, attempt count, timestamps, value-free last error and recovery command; never prompt text, note bodies, secrets or remote URLs |

Notes are pushed and fetched explicitly; notes do not travel by default:

- `promptpacket init` adds the remote fetch refspec
  `+refs/notes/promptpacket:refs/notes/promptpacket` (forced so rewritten
  notes refs update cleanly; see the trade-off below).
- The `pre-push` hook performs **no implicit remote writes, ever**: normal,
  `--dry-run` and later-rejected branch pushes all leave every remote ref
  unchanged. `promptpacket init` keeps a managed `pre-push` shim for
  hook-chaining/upgrade compatibility (it invokes an offline safe no-op).
- **Explicit publication:** `promptpacket publish` previews by default and
  writes nothing; `promptpacket publish --push` performs the explicit non-force
  push of `refs/notes/promptpacket` to a configured remote (see
  [Explicit notes publication](#explicit-notes-publication-promptpacket-publish)).
  `promptpacket backfill --push` remains an explicit non-force publication path.
- Manual setup commands in the [README](../README.md#manual-setup-what-init-will-automate)
  remain valid equivalents, including
  `git push origin refs/notes/promptpacket:refs/notes/promptpacket`.

## Hook mechanics (and the one deviation from "post-commit only")

The architecture describes a post-commit hook that attaches entries and a
commit-message trailer carrying identifiers. A real `post-commit` hook runs
*after* the commit object exists, so it cannot add a trailer without amending
the commit (which changes its hash and can recurse into commit hooks). The
shipped hooks split the work honestly:

| Hook | Role |
| --- | --- |
| `commit-msg` | If valid pending entries remain after the pollution filters, stamp the current schema version, derive per-entry branch attribution, and append the `PromptPacket-*` trailer to the commit message before the commit object is created; skip merge commits (`MERGE_HEAD`) |
| `post-commit` | Recompute the same filtering, attribution and note container, attach the pending redacted entries as a note on `HEAD`, drain the spool after success, and print all terminal warning banners (including filtering, spanning-switch and merge/cherry-pick/rebase skip warnings); skip attach on merge commits and automatic cherry-pick/revert/rebase-pick commits |
| `pre-push` | Offline safe no-op kept for installed (including legacy) managed shims: no network call, no remote writes; notes are published explicitly with `promptpacket publish --push` (or explicit `backfill --push`) |

`commit-msg` was chosen over `prepare-commit-msg` because it runs after the
user finishes editing the message, so it sees the final content (and can avoid
turning an empty message into a commit by adding a trailer to an all-comments
template). Removing an existing `PromptPacket-*` block and adding fresh
trailers happens through `git interpret-trailers`, which places the trailer
block before Git's comment/scissors block so Git's message cleanup keeps it.

Both commit hooks are warn-only: the installed shims always exit 0, failures
print a terminal banner and attach nothing, and a commit is never blocked. A
fetch/push never blocks either (`pre-push` always exits 0 and performs no
network call or remote write). When a configured required privacy layer is
unavailable (a required repo/org redaction layer cannot be loaded/verified or a
configured org policy is not in force), both hooks warn value-free and withhold
capture/trailer/note while the commit succeeds and the pending spool is
retained (issue #105). Commit hooks also
make **no network calls** and run under a hard internal timeout per hook from
the effective `hookTimeoutSeconds` setting (`DefaultHookTimeout` default 5s,
issue #27; overridable at repo/machine/org-policy layers — see
[configuration.md](configuration.md)): a stuck hook warns once naming the
configured timeout, stops work promptly and exits 0 instead of stalling the
commit. See the
[commit-path performance budget](#commit-path-performance-budget-issue-27)
section for fixture/method/latency numbers, timeout semantics and the
no-network proof.

`init` preserves pre-existing user hooks by moving them aside and chaining them
from the managed shim. Their output streams through unchanged, and their
non-zero exit status is intentionally discarded (`|| true` in the shim): a
pre-existing failing hook never blocks a commit or push after `init` (warn-only
design; maintainers should be aware that this changes a previously-blocking
user hook into a warn-only one).

### Pre-push hook is offline (issue #92)

The installed `pre-push` shim (kept for hook chaining/upgrade compatibility,
including legacy managed shims from older versions) invokes
`promptpacket hook pre-push <remote> [remote-url]`, which is a **silent, safe
success no-op**: it makes no network call, runs no `git push`, never mutates any
local or remote ref and always exits 0. There is no implicit notes publication
from a branch push:

- **`git push --dry-run`** leaves every remote ref unchanged; the pre-push hook
  does not write notes.
- **A rejected branch push** (non-fast-forward, server hook, auth/network
  failure) also leaves every remote ref unchanged; notes are never pushed
  before branch acceptance.
- **A normal branch push** leaves `refs/notes/promptpacket` on the remote
  unchanged; publish notes explicitly after pushing when you want them on the
  remote.
- The obsolete `PROMPTPACKET_PRE_PUSH_ACTIVE` recursion-guard environment
  variable is retired: the hook does no nested push, so the variable has no
  effect and is harmless/ignored if set.

### Explicit notes publication (`promptpacket publish`)

`promptpacket publish` is the deliberate, previewable publication path for
`refs/notes/promptpacket` (recorded in [ADR 0005](adr/0005-git-notes-transport-and-commit-path-contract.md)
2027-01-01 amendments and [ADR 0008](adr/0008-privacy-visibility-and-network-boundary.md)
2027-01-01 amendments). Preview is the default and `--dry-run` is an explicit
synonym; `--push` applies. `--remote <name>` selects a configured git remote
(default `origin`; must be a configured remote name, not a URL).

```bash
promptpacket publish                         # preview: no remote or ref writes
promptpacket publish --dry-run --json        # same preview, machine-readable
promptpacket publish --push                  # explicit reconciled non-force publication
promptpacket publish --push --remote origin  # explicit remote name
```

- **Preview makes no remote writes and no persistent local changes.** It
  performs a read-only `git ls-remote <remote> refs/notes/promptpacket` and
  NEVER writes to the remote, mutates local `refs/notes/promptpacket`, or
  changes the worktree/index. It reports accurately what `--push` would do:
  pending local-only notes to publish (`pending`, with `pendingNotes` /
  `pendingCommits`), remote notes that will be merged from remote
  (`mergeFromRemoteNoteCount`, `mergeFromRemoteNotes`, `reconcile`),
  same-commit conflicts (both payloads preserved), and whether local and remote
  are already `synced` (`synced` boolean / `publicationStatus`). When the
  remote notes head commit object is not already present locally, preview
  fetches the remote notes objects into a fresh temporary internal ref
  (`refs/promptpacket/publish-remote-*`) with configured refspec mapping
  cleared (`--refmap=`) and deletes that ref before returning; no persistent
  local ref, `FETCH_HEAD`, worktree or index change remains. Preview detail
  states: `no-notes`, `no-local-notes`, `synced`, `pending` (local-only),
  `remote-ahead` (remote-only notes to merge into local), `diverged` (both
  sides have unique/conflicting content).
- **Preview is deterministic and bounded.** Notes are listed as target commit
  SHAs with note blob size (bytes) and parsed entry count, up to 20 notes per
  list with remainder counts (`pendingNotesRemainder`,
  `pendingCommitsRemainder`, `mergeFromRemoteNotesRemainder`); note bodies and
  prompt text are never included. Entry-count parsing reads at most 64 KiB per
  note blob; a larger note reports its size with `entriesTruncated: true` and
  `entries: 0` instead of loading the full body.
- **Network timeouts:** the read-only `ls-remote` query is bounded to 30s and
  fetch/push operations to 2m; a timeout fails value-free instead of blocking
  indefinitely.
- **`--push` is explicit, reconciled and never force-pushes.** Publication is
  shared with `promptpacket backfill --push` (`internal/publish`):
  0. **Required privacy layer gate (issue #105):** before any temp ref
     creation, fetch, reconcile or push, `--push` checks the shared required
     privacy predicate (configured `orgPolicy` not in force or a required
     repo/org redaction layer unavailable) and config hard errors. When
     unavailable it returns failed `status`/`publicationStatus` with a
     value-free error and `recovery` guidance (restore connectivity and re-pull
     policy/rules with `promptpacket init`, inspect `promptpacket config`/
     `doctor`, then retry), makes **no remote write**, does not reconcile
     remote notes into local and leaves no temp refs; the local notes ref and
     every remote ref are unchanged. Preview remains read-only and unaffected.
     Explicit `backfill --push` also refuses before attaching local notes or
     attempting publication while required layers are unavailable.
  1. **Safe remote fetch:** read the remote notes ref with `ls-remote`, then
     fetch `refs/notes/promptpacket` into a temporary internal ref
     (`refs/promptpacket/publish-remote-*`) with `--refmap=` so `init`'s forced
     remote fetch refspec cannot overwrite local unpushed notes. The temporary
     ref is removed after use, and stale internal temp refs left by an
     interrupted/crashed run (older than a short age guard) are swept on later
     runs; the sweep touches only the internal temp prefix, never user refs or
     note refs. Local `refs/notes/promptpacket` is never force-fetched or
     discarded.
  2. **Reconcile both authors' notes:** build a merged notes tree keeping every
     local-only note, every remote-only note and, for a commit annotated by
     both authors, BOTH payloads. Same-commit differing payloads merge into a
     valid container stream by deterministic exact-container union separated
     like native git-notes concatenation (non-container notes fall back to
     deterministic blank-line concatenation preserving both bodies). No note
     entry is deleted by reconciliation. Notes are keyed by target commit so
     mixed flat/fanout notes-tree layouts for the same target merge as one note
     (deterministic existing-path choice) rather than producing duplicate tree
     entries. Readers (`extract`, `history`, `review-table`, backfill) parse the
     merged stream and expose every author's entries (ADR 0004 2027-01-01
     amendment; no schema/version bump).
     Local `refs/notes/promptpacket` is moved atomically (compare-and-swap) to
     the reconciled commit that includes both local and remote notes; a
     concurrent local note attach is never overwritten. A pure fast-forward
     reuses an existing commit object; remote-ahead or local-empty states
     integrate remote notes into local without any remote write.
  3. **Non-force push only:** one centralized invocation
     `git push --no-verify <remote> refs/notes/promptpacket:refs/notes/promptpacket`
     with `GIT_TERMINAL_PROMPT=0`: never `--force`, never a `+` refspec, never
     delete, never lease bypass. The reconciled commit descends from the remote
     notes head so the push is a fast-forward; a remote that advanced after
     our fetch rejects it.
  4. **Bounded retry and verification:** on a rejected/failed push (including
     a collision where the remote notes ref advanced after our fetch) the
     attempt is retried after refetching and re-merging, bounded to **3 total
     attempts**. Each push is verified after the fact: `ls-remote` must equal
     the pushed reconciled commit AND the current local notes head must still
     equal it (newest local notes are not left behind). Only verified
     success records `published`/`synced`; a dropped or unverified note never
     presents as success. On ultimate failure the command exits non-zero with
     a value-free error naming the precise failure cause (rejected non-force
     push, failed post-push verification, local notes head advancing during
     publication, or pre-push failure), keeps local reconciled notes (including
     fetched remote notes), leaves the remote at its last valid state (or
     explicitly unverified when verification failed) and prints the exact
     recovery command (`promptpacket publish --push --remote <name>`).
- **Statuses:** detailed `status` is `no-notes` (neither ref exists),
  `no-local-notes` (remote has notes, local clone has none; `--push` integrates
  them into local), `synced` (local and remote notes content match), `pending`
  (publishable local-only notes), `remote-ahead` (remote-only notes to merge
  into local), `diverged` (both sides/conflicts), `published` (verified push
  succeeded), or `failed` (error exit). The publication status model
  (`publicationStatus`) is `synced` | `pending` | `failed`, with `synced`
  boolean, `recovery`, and `lastFailure` (`error`, `attempts`, `at`,
  `recovery`) fields. Preview also surfaces a recorded failed state and
  recovery path while staying read-only. Preview inspection failures print
  preview-specific wording (no publication/retained-note claims and no blank
  recovery line) and never echo a credential-bearing `--remote` value.
- **Publication status state:** per-clone value-free bookkeeping is stored at
  `<common-git-dir>/promptpacket/publish-status.json` (schema
  `promptpacket-publish-status/0.1`; atomic best-effort write; never committed,
  no prompt text, note bodies, secrets or remote URLs) keyed by configured
  remote name with status, notes ref, object ids, attempt count, timestamps,
  value-free last error and recovery command. Live local-vs-remote state takes
  precedence over an obsolete failure record; later notes attached locally show
  `pending`.
- **JSON (`--json`)** prints one value-free object with schemaVersion
  `promptpacket-publish/0.1`: `schemaVersion`, `ok`, `exitCode`, `error`
  (value-free, omitted on success), `remote`, `notesRef`, `dryRun`, `status`,
  `publicationStatus`, `synced`, `recovery?`, `lastFailure?`, `localRefPresent`,
  `remoteRefPresent`, `localOid?`, `remoteOid?` (state before any push),
  `pending`, `pendingCommitCount`, `pendingCommits` (bounded),
  `pendingCommitsRemainder`, `pendingNoteCount`, `pendingNotes` (bounded; each
  entry carries `action` `added`/`updated`, `commit`, `shortCommit`, `bytes`,
  `entries` and optional `entriesTruncated`), `pendingNotesRemainder`,
  `reconcile`, `mergeFromRemoteNoteCount`, `mergeFromRemoteNotes` (bounded),
  `mergeFromRemoteNotesRemainder`, `pushed`, `pushAttempts?`,
  `mergedFromRemote?`, `reconciled?`, `pushedOid?`. Never prompt text, note
  bodies, secrets, remote URLs or raw git output.
- **Exit codes:** 0 success (preview, published/synced or safe no-op), 1
  repository/remote/git failure (unconfigured remote, ls-remote/fetch/push
  failure, retry exhaustion, failed verification, not a git work tree), 2
  usage error (unknown flag, unexpected argument, missing/invalid `--remote`,
  `--push` with `--dry-run`).
- **Explicit `backfill --push`** shares the same safe publication/reconciliation
  path (same temp-ref fetch, both-authors merge, non-force push, bounded retry,
  verification and publication status state); it does not depend on the
  pre-push hook and never double-pushes. `promptpacket publish --push` is the
  stand-alone publication path for notes already attached locally.
- **Manual `git push origin refs/notes/promptpacket:refs/notes/promptpacket`**
  remains a manual fallback (non-force) but does not reconcile concurrent
  remote notes automatically; prefer `promptpacket publish --push`.

### Warning banners

- **Missing capture/redaction:** a commit with no pending entries and no
  `PromptPacket-*` trailer prints a warning that no prompt log was attached,
  that capture/redaction may be missing, and that the PR will show no prompt
  log attached. The commit succeeds. (`extract` reports the same state as
  `"missing"`.)
- **Invalid pending entries:** entries that fail validation (wrong
  `schemaVersion`, missing core fields, non-UTC timestamp, etc.) are rejected
  with a warning; no trailer is added, no note is attached, the commit
  succeeds, and the pending spool is left for the author to fix.
- **Redaction safety net:** entries are assumed already redacted by capture.
  Transport still runs the redaction engine over `prompt` and `reasoningTail`
  before writing (built-in rules plus any additive repo rules, valid org rules
  cache and local `PROMPTPACKET_RULES_FILE` debug override loaded for the
  repository); if it replaces anything it prints a value-free summary
  (placeholder types/counts only) and stores the redacted text. Rules-layer
  problems warn loudly on stderr (`REPO REDACTION RULES ARE NOT IN FORCE` /
  `ORG REDACTION RULES ARE NOT IN FORCE` / `LOCAL REDACTION RULES ARE NOT IN
  FORCE`). A **configured required repository/org redaction layer or org policy
  that is not in force withholds hook-time capture/attachment** (issue #105):
  both `commit-msg` and `post-commit` print one clear value-free warning
  (`prompt log withheld: ... pending spool retained; restore connectivity and
  re-pull policy/rules with promptpacket init, then use promptpacket backfill
  for missed commits`), write no capture entry, trailer or note, do not drain
  the existing pending spool, and return 0 so the Git commit still succeeds.
  Invalid optional local `PROMPTPACKET_RULES_FILE` debug rules remain advisory
  warnings only and never withhold. Built-in rules always still run; if
  redaction cannot run at all, entries are not attached and a warning is
  printed - raw prompt data is never stored. See [redaction-rules.md](redaction-rules.md).
- **Trailer mismatch:** if a note was attached but the commit message lacks a
  matching `PromptPacket-Hash` (for example the `commit-msg` hook is
  missing), post-commit warns that the `commit-msg` hook may not be installed.
  Attributing branches identically in both hooks keeps this hash matched on
  branch-switch commits (the post-commit run ignores the new commit's own
  reflog event).
- **Spanning branch switch / off-branch entries (warn-only, once in
  post-commit):** when pending entries span more than one attributed branch or
  include entries attributed to a branch other than the commit's, post-commit
  prints one value-free banner (no branch names or prompt text) telling the
  author entries were attributed individually from this worktree's HEAD reflog,
  that entries not determinable are marked unknown, and that all entries were
  attached to this commit — splitting/holding off-branch entries is not
  implemented yet and no prompts are dropped. All entries still attach and the
  commit succeeds.
- **Empty pending spool:** a valid zero-entry container (`{"entries":[]}` or a
  blank spool file) behaves as no pending entries: it warns when the commit
  message has no `PromptPacket-*` trailer, attaches no note, and is removed by
  post-commit so a stale empty spool file does not repeat the warning on every
  commit. Invalid spool content is not consumed (the author can fix it).
- **Pollution filters (issue #26, warn-only in post-commit):** filtered entries
  are skipped and intentionally dropped, then warned about without prompt text
  or secrets:
  - locally excluded conversations (`promptpacket.excludeConversation`):
    count and `<source>/<id>` labels only; malformed/empty config values warn
    naming the setting only and are ignored;
  - `promptOrigin: "orchestrator"` entries: count and `<source>/<id>` labels
    only (only top-level/human prompts attach by default, D10);
  - stale entries older than the configured attach window
    (`attachStaleWindowDays`, default 30 days): count and the configured N-day
    value only;
  - future-skew timestamps after the commit/now: count only, and unattributed
    entries resolve to explicit unknown branch;
  - when every pending entry is filtered post-commit also warns that all entries
    were skipped and drains the spool; partial filtering attaches the remaining
    entries and consumes the spool after success.
- **Merge commit skipped:** when `MERGE_HEAD` exists during `commit-msg`, or
  post-commit sees a multi-parent merge commit without a trailer (conflict
  resolution committed with `git commit`), pending entries are not attached to
  the merge commit; post-commit warns with a count only and leaves the spool
  pending for the next non-merge commit (commit succeeds).
- **Cherry-pick / revert / rebase-pick skipped:** automatic `git cherry-pick`/
  `git revert` and automatic `git rebase` picks run `post-commit` without
  `commit-msg`; when the new HEAD reflog action is `cherry-pick:`/`revert:`/
  `rebase...` (state files/dirs as fallback) post-commit skips attach and leaves
  the spool pending for the next ordinary commit, warning with a count only
  (rebase picks use rebase wording and are never mislabeled cherry-pick). The
  warning about a copied or possibly copied trailer/note is conditional on what
  is present on the commit at hook time: Git-native note copying is
  version/config dependent (newer Git may copy the source note with
  `notes.rewriteRef` on cherry-pick/revert; older Git does not; rebase rewrite
  copies the source note), and the hook attaches no new note or pending entries.
  Manual conflict-resolution `git commit`s (`commit...:` reflog action) attach
  normally.

## Commit-path performance budget (issue #27)

Commit-path work (`commit-msg` + `post-commit` hooks, including hook-time
capture, capture-spool read, pollution filters, validation, defensive
redaction, branch attribution and the #25/#26 guards) targets **~500ms
typical**. A slow hook must degrade to "no new trailer/note attached" and exit
0, never to a visibly stalled commit. Capture runs in `commit-msg` before the
spool read: it reads only newly appended session data for this repository
(OpenCode SQLite read-only, VS Code `workspaceStorage`/Copilot CLI session
store and Claude Code JSONL transcripts, with a per-clone watermark), redacts
prompts and a bounded reasoning suffix in memory, maps `promptpacket-log/0.2`
entries and durably merges them into the pending spool before advancing the
watermark whenever new entries are written. A zero-entry sync persists only
changed provider identity/cursor state without a pending write (ADR 0005
2026-12-29 amendment); an unchanged commit leaves the spool and watermark
untouched and exits quickly. No network call, no daemon/watch and no session
history rescan runs on the commit path.

### Benchmark fixture, method and CI reporting

- **What runs:** the real commit path, not a mocked hook call: a temporary git
  repo wired by `promptpacket init` (built binary, installed
  `commit-msg`/`post-commit` shims, notes config), a pending spool written per
  commit, and `git commit --allow-empty` driven through the hooks. The timed
  value includes git plus both hook processes (what a developer waits for);
  staging the pending spool file is excluded from the timed region.
- **Small fixture (typical):** short repo history (1 commit), explicitly
  configured discoverable synthetic provider sessions (one OpenCode SQLite
  session with 2 prompts and one Copilot `.jsonl` session with 2 requests,
  outside the repo; `OPENCODE_DB` and local
  `promptpacket.copilotideUserDataDir` point at them), pending spool of 2
  synthetic already-redacted prompts (~200 characters each), one local
  `promptpacket.excludeConversation` config entry read (unmatched),
  attach-time reflog branch attribution active, built-in redaction only; the
  warmup commit captures the 4 fixture prompts, and steady commits attach the
  2 pending entries (capture skips unchanged providers via the watermark).
- **Large-history/guards fixture:** 25 synthetic historical commits before
  init (long-lived HEAD reflog), a synthetic discovery-isolated workspace with
  150 OpenCode sessions (one SQLite DB) and 150 Copilot `.jsonl` session files
  (300 session units / 6,000 historical synthetic prompts) plus a pre-seeded
  per-clone capture watermark and one newly appended prompt per provider
  (warmup captures only those 2 new incremental prompts; steady commits attach
  pending entries), pending spool of 12 raw entries exercising every #26 guard
  category (7 ordinary human entries across 3 conversations, 1 duplicate
  triple, 1 locally excluded conversation, 1 `promptOrigin: "orchestrator"`,
  1 stale >30 days, 1 future-skew +2h) plus committed repo redaction rules and
  a valid pinned org-rules cache in the per-clone common git dir (the synthetic
  pointer source is unreachable; the cache is pre-seeded so the hook reads it
  locally and never fetches). Net 8 stored pending entries per steady commit:
  duplicate deduped, excluded/orchestrator/stale dropped, future-skew kept with
  explicit unknown branch and count-only warning, ordinary entries attributed
  `main`/`reflog`. All fixture data is synthetic (fake session ids/prompts/
  redaction placeholders; no real prompt or secret); ambient host discovery is
  isolated in the E2E environment.
- **Reporting:** `go test ./internal/cli -run '^$' -bench '^BenchmarkCommitPath$' -benchtime=3x -v`
  runs `BenchmarkCommitPath/small` and
  `BenchmarkCommitPath/large_history_guards`, prints fixture facts and `ns/op`
  (mean per-commit latency) in **CI on both ubuntu-latest and windows-latest**
  (`.github/workflows/ci.yml` step "Commit-path latency benchmark").
  `TestCommitPathLatencyReport` (part of `go test ./...`) runs 5 measured
  commits per fixture, verifies each commit attaches the expected note and
  does not hit the hook timeout, and logs median/mean/min/max. CI does **not**
  fail on a tight wall-clock threshold because CI runner hardware, OS and load
  vary and are not representative of a real work machine (CI timings can be
  faster or slower than a developer machine); regressions are visible in the
  reported numbers/benchmark output. The report test's only guard is a
  generous 60s pathological-stall bound. Existing golden/e2e tests are not
  weakened.
- **Representative local measurement (not a work-machine claim;
  environment-dependent):** a representative run on a local development
  checkout reported:
  - baseline `git commit --allow-empty` with no hooks installed: ~107 ms median
    (5 commits);
  - small fixture: median **~915 ms**, mean ~917 ms (min ~903 ms, max ~931 ms);
  - large-history/guards fixture: median **~957 ms**, mean ~965 ms (min
    ~948 ms, max ~997 ms);
  - benchmark `ns/op` varies run-to-run.
  The large-history/guards fixture adds only ~42 ms (~4.5%) over the small
  case: the 6,000 pre-seeded history prompts are not scanned (only the 2
  appended prompts are captured during warmup, and steady commits skip
  unchanged providers), and the #25/#26 guards plus rule layers are bounded
  work. The ~0.9 s local total is dominated by Windows process startup /
  child-git process launches (concern #3 in issue #27), not by history or
  guards. CI timings differ by runner and are reported per run by the CI
  benchmark step (a Windows CI runner has reported a lower number than this
  local measurement; do not extrapolate either direction); **Windows latency
  on a real work machine remains unmeasured** (deferred, requires a maintainer
  work-machine measurement; no work-machine polish promise).

### What the commit path actually does (bounded work)

- **`commit-msg`:** rule-layer filesystem reads plus one
  `git rev-parse --git-common-dir` lookup; hook-time capture (registered
  providers—OpenCode read-only SQLite metadata/new rows and Copilot workspace
  storage stat/list with watermark skip; Copilot session/workspace metadata
  reads are byte-capped, OpenCode SQLite queries are bounded by hook context,
  1s busy timeout and incremental cursors (not a per-row byte cap), Windows
  UNC/device paths are rejected; redaction over prompts and a bounded reasoning
  suffix; opaque watermark validation/merge; atomic pending merge and watermark
  write only after the merge); pending-spool read/parse in the capture write
  path is byte-bounded, while the transport hook reader is bounded by the hook
  timeout/spool-size contract rather than a byte cap (tens of entries); #26
  filters in memory; validation + built-in/custom redaction over prompt
  kilobytes; branch attribution (below);
  up to two `git config --get core.commentString` / `core.commentChar` lookups
  when pending entries normalize; one `git interpret-trailers` run reading the
  candidate message from stdin; one message-file write only after success.
  `post-commit` never captures (both hooks must see the same pending entries so
  the trailer hash matches the note body).
- **`post-commit`:** rule-layer reads + one common-git-dir lookup; one
  `git log -1 --format=%B HEAD` (single commit, no history walk); spool
  read/parse; one `git config --local --get-all promptpacket.excludeConversation`
  call; #26 filters in memory; validation/redaction; attribution; one
  `git rev-list --parents -n 1 HEAD` (HEAD's parents only); note read
  (`git show-ref`, `git notes list`, plus `git cat-file blob` only when an
  existing note is present); one `git notes add -f -F -` write; local spool
  removal.
- **Branch attribution (both hooks):** `git rev-parse --verify HEAD^{commit}`,
  `git symbolic-ref -q HEAD`, `git for-each-ref --format=%(refname) refs/heads`
  (local branches only), and one read + linear parse of this worktree's
  `logs/HEAD` reflog; no fallback to another worktree/main reflog and no commit
  history walk.
- **Behavior config (both hooks) and capture paths:** one bootstrap
  `git rev-parse --path-format=absolute --git-common-dir` lookup (local git
  child, no network) to locate the shared per-clone caches, followed by local
  file reads of `.promptpacket.json` settings, the per-machine user config
  and the per-clone org policy cache (meta + policy); capture additionally
  reads one local `git config --get-all promptpacket.copilotideUserDataDir`
  override (a no-op when unset) and resolves harness session paths/files with
  local filesystem reads only. The effective
  `hookTimeoutSeconds` value is not known until this config is loaded, so the
  bootstrap lookup is bounded by the test-seam `HookOptions.Timeout` or the
  built-in default 5s; the wrapper then deducts elapsed time and enforces the
  configured timeout on the remaining hook budget (if elapsed already exceeds
  the configured value it warns and returns 0 before any hook phase). Problems
  warn loudly naming the setting/key and fall back safely per setting; bounded
  by small files.
- **Bounds:** work is bounded by the pending entry count (tens), local branch
  count, this worktree's HEAD reflog length, prompt kilobytes and only new
  session rows appended since the per-clone watermark (live OpenCode sessions
  can hold megabytes of full reasoning; capture redacts only a bounded suffix
  when a positive `reasoningTailLength` (default 2000) is configured, then
  truncates to the last N redacted runes at a word boundary, with the
  documented long-secret-straddling-cut residual in
  [configuration.md](configuration.md#canonical-settings-table)). Capture-side
  local file reads are capped (Copilot session file 32 MiB, `workspace.json`
  1 MiB, `.code-workspace` 4 MiB, capture pending-spool read 32 MiB, capture
  watermark 16 MiB); oversized Copilot session files are skipped with a
  value-free missing-log warning. OpenCode SQLite message/part queries have no
  per-row byte cap; they are bounded by the hook query context, the 1s SQLite
  busy timeout and incremental per-conversation cursors. The transport hook's
  pending-spool reader (`internal/transport/pending.go`) is not byte-capped; it
  is bounded by the hook timeout/spool-size contract (tens of spool entries).
  Windows UNC/device paths (`\\...`, `//...`, `\\?\...`, `\\.\...`) are
  rejected before any filesystem access for session, workspace and evidence
  paths. There is one local exclusion-config call per hook, one
  single-commit `rev-list`, no commit
  history traversal, no total session-history rescan and no network. The
  measured small-to-large fixture delta above is what the #25/#26 guards and
  rule layers cost with all of them active; live hook-time capture timing on
  Windows is exercised by the fixture E2E tests (`internal/cli/capture_e2e_test.go`)
  and the wired commit-path fixture (`internal/cli/commitpath_fixture_test.go`).

### Hard internal commit-path timeout

- **Value:** the effective `hookTimeoutSeconds` setting (built-in default 5,
  `DefaultHookTimeout = 5 * time.Second`; range 1..300 seconds), applied
  independently to each `commit-msg` and `post-commit` run; generous above the
  ~500ms budget and short enough not to visibly stall a commit. The hook loads
  the effective configuration locally (default -> repo -> machine -> org policy
  cache; no network); the timeout warning names the configured value and an
  invalid/out-of-policy setting warns loudly with a safe default fallback.
  **Bootstrap limitation (documented accurately):** locating the shared common
  git dir for the org policy cache requires one local `git rev-parse` child
  before the effective configuration is loaded, so that single bootstrap lookup
  is bounded by the test-seam `HookOptions.Timeout` or built-in default 5s —
  not yet by the effective configured value. The wrapper records the start
  time before bootstrap, deducts elapsed time from the configured timeout after
  config resolution, and stops with the timeout warning before any hook phase if
  the budget is already exhausted; consequently a configured value below the
  bootstrap bound can be overshot wall-clock by a stuck bootstrap git lookup by
  at most the difference between that bootstrap bound and the configured value,
  while all hook work and the remaining budget still honour the configured
  timeout. `pre-push` is not on the commit path and performs no network call or
  remote writes (offline no-op shim) and has no commit-path timeout.
- **Behaviour:** when the deadline fires, the hook prints one value-free
  warning naming only the hook and timeout (for example
  `commit-msg hook exceeded the 5s internal commit-path timeout; ... the
  commit message is unchanged and the commit succeeds; warn-only`), cancels
  pending git child commands, stops at the next in-memory capture/provider
  checkpoint, and returns nil so the installed shim exits 0. No prompt text,
  secrets, entry content, branch/config values or model text appear in the
  warning. Capture cancellation is **cooperative, not preemptive**: `Sync`
  checks `ctx` before/after each provider and at each prompt-entry mapping,
  passes `ctx` to SQLite query calls (with the 1s busy timeout) and caps local
  session/workspace/spool/watermark reads. A blocking local filesystem read or
  SQLite internal operation is not interrupted mid-call; it finishes or hits
  its bound before the hook observes cancellation at the next checkpoint, so
  "stops promptly" means bounded by those caps/checkpoints, not real-time
  preemption.
  - `commit-msg` builds the trailer output with a single
    `git interpret-trailers` call over an in-memory candidate (stdin) and
    writes the message file once only after success; a timeout leaves the
    commit message byte-identical (no partial strip, no dangling trailer).
  - `post-commit` checks the deadline before the note write. A timeout before
    the commit point attaches no new note, leaves any existing note untouched
    and leaves the pending spool for the next commit. Once `git notes add`
    succeeds (the commit point), the spool is drained and the remaining
    value-free banners are printed without further timeout checkpoints so the
    note and spool stay consistent.
- **Cancellation mechanics:** commit-path git commands use
  `exec.CommandContext` with `WaitDelay = 250ms` (in `internal/gitutil`), so a
  timed-out child git process is killed and Wait does not hang on inherited
  pipes. `TestRunContextKillsStuckGitChild` (`internal/gitutil/git_test.go`)
  directly proves the kill path by copying the test binary as a fake `git`
  that starts, writes a marker and sleeps 60s; cancelling the context makes
  `RunContext` return promptly with an error and the caller goroutine
  unblocks. `WaitDelay` itself is not directly asserted by that test (it is a
  bounded fallback for surviving-grandchild pipe holders on the production
  path). Non-git phases have cancellation checkpoints where cheap: before/after
  spool read+parse, before/after each entry's validation and redaction pass,
  before/after message read, and periodic checks in reflog parse/state
  inference; local file reads and a single regex call are not preemptible
  mid-call. Tests also use the injectable `HookOptions.Timeout` and
  `HookOptions.HookStep` phase seam, which runs on the hook goroutine and
  blocks on `ctx.Done()` — tests return promptly without waiting the production
  timeout or leaving goroutines/processes.
- **Documented limitations:** the commit itself has already succeeded (or
  continues) and cannot be rolled back; timeout cancellation is observed at
  the next checkpoint or git process kill, so a single local file read,
  SQLite busy wait (1s cap), regex call or provider blocking read can
  finish before the hook returns (bounded in practice by the capture byte
  caps above where they apply, the transport spool-size contract/tens of spool
  entries, prompt kilobytes and this worktree's reflog; "stops promptly" means
  no further phases run after the timeout is observed, not preemptive
  interruption mid-syscall/mid-regex); a timeout after the note commit point
  leaves the note attached; a timeout while `git notes add` is in flight may
  leave no new note, or rarely its atomic ref update may have already landed
  when the kill fires, and a forcibly killed git process can rarely leave a
  stale git lockfile for manual removal, with the spool intact for the next
  commit; a
  `commit-msg` timeout with no trailer followed by a successful `post-commit`
  attach triggers the existing warn-only trailer-mismatch banner; entries left
  in the spool after a timeout are never lost and may attach to the next
  ordinary commit.

### No network on the commit path

- **Call sites:** the binary's network call sites remain the `init` forge
  visibility check (`internal/setup/visibility.go`), `init`'s pinned org-rules
  `git fetch` (`internal/rulelayers/org.go`,
  `FetchOrgRules`/`FetchOrgRulesWithTimeout`), `init`'s pinned org-policy
  `git fetch` (`internal/rulelayers/org.go`, `FetchOrgPolicyWithTimeout`), the
  explicit `promptpacket publish` command (`internal/publish`: preview does a
  read-only `git ls-remote`, plus a temp-internal-ref object fetch with
  `--refmap=` when the remote notes head is not local and must be merge-planned;
  `--push` fetches remote notes into a temp internal ref, reconciles both
  authors' notes, performs the explicit non-force notes push bounded to 3
  attempts and verifies it afterwards) and the explicit `promptpacket backfill
  --push` notes push (`internal/backfill/backfill.go`, only when requested;
  never `--dry-run`, routed through the same shared publication/reconciliation
  path). The `pre-push` hook performs no network call and no remote writes.
  `commit-msg` and `post-commit` use only local git commands and file reads;
  org rules are served from the per-clone cache (`rulelayers.CheckOrgCache`
  reads files, verifies the pinned sha256 and parses rules), org policy is
  served from its per-clone cache (`rulelayers.CheckOrgPolicyCache` +
  `internal/config` parse; read-only), and the refresh stays off the commit
  path (`init` only). Explicit `publish` and `backfill --push` are real
  network operations by design and are not the commit path; `backfill` without
  `--push` and `publish` preview never write remote refs, and preview removes
  its temporary internal ref so no persistent local ref/worktree change stays.
- **Proofs:** `TestE2ECommitPathMakesNoNetworkCalls` points both `origin` and
  the committed `orgRules` source at unreachable URLs with the org cache
  absent: the commit succeeds, attaches its note with a synthetic fake key
  redacted (raw synthetic key never stored/echoed), warns that cached org rules
  are missing (not "download failed"/timeout), and `GIT_TRACE` shows
  commit-path git invocations with no `fetch`/`push`/`ls-remote`/remote-helper
  call. `TestCommitPathSourceAuditNoNetworkCalls` uses Go AST parsing over
  `internal/transport` and its transitive internal import closure (currently
  `gitutil`, `logschema`, `redaction`, `rulelayers`, `strictjson`, `config`)
  plus the CLI `runHook` entry: no `net`/`net/*` imports except the documented
  `net/url` syntax validator in init-only `rulelayers/org.go`; no
  `FetchOrgRules`/`FetchOrgRulesWithTimeout`/`FetchOrgPolicyWithTimeout`/
  `fetchPinnedOrgBlob` call anywhere in the closure (the init-only definitions
  stay in `org.go`; the loaders still call `CheckOrgCache` and
  `CheckOrgPolicyCache`); the `"fetch"` git literal only inside
  `rulelayers.fetchPinnedOrgBlob` (reached only from the init-only fetchers);
  no `"ls-remote"` or `"push"` literal anywhere in the closure (explicit
  publication lives in `internal/publish` and `internal/backfill`, outside the
  commit-path closure); and `runHook` dispatches only to
  `HookCommitMsg`/`HookPostCommit`/`HookPrePush` (the pre-push dispatch is an
  offline no-op) without referencing the org fetchers or the `setup` init
  package.
- **Static audit limitations (not overclaimed):** the AST audit is a
  source-level import/call/literal check on the commit-path Go closure, not a
  full compiler call-graph proof; it does not cover reflection/dynamic
  dispatch, external helper binaries, or `internal/cli`/`internal/setup`
  packages beyond `runHook` (the CLI imports `setup` for other subcommands,
  and `setup` contains the init-only visibility/org-fetch network calls). The
  runtime `GIT_TRACE` proof observes git child invocations (fetch/push/
  ls-remote/remote helpers) on the actual hook path, not arbitrary Go HTTP made
  by a callee; the transitive import audit closes the static Go-import gap
  except for the documented `net/url` parser and local `os/exec` git calls.

## Log pollution filters, privacy and authorship (issue #26)

Attach takes entries since the previous commit, which is a time window rather
than a relevance filter. The transport applies deterministic, warn-only,
value-free filters in **both** `commit-msg` and `post-commit` before validation,
normalization and branch attribution, so both hooks see the same entries and
the trailer hash still matches the note body. Warnings never contain prompt
text, secrets or model text; local config is read with one bounded
`git config --local --get-all`; no history scan and no network happens on the
commit path. The full ten-vector classification table is in
[architecture.md](architecture.md#log-pollution-audit-issue-26).

### Local per-clone conversation exclusion (vector 2)

Set one or more excluded conversations (the privacy-relevant default is opt-in
per clone; the key is not committable):

```bash
git config --local --add promptpacket.excludeConversation opencode/ses_abc
git config --local --add promptpacket.excludeConversation copilot/session-123
```

- Values are `<source>/<id>` (source is the conversation source, id the native
  session id; parse splits at the first `/`). The key is multivalue and shared
  across worktrees of the clone (Git local config is per-repository), but not
  across clones.
- Pending entries whose `conversation.source`/`conversation.id` match an
  excluded key are skipped and **intentionally dropped**: they are not attached
  and never stored. Post-commit warns with the count and the `<source>/<id>`
  labels only (no prompt text, no other entry content). The spool is consumed
  after a successful attach (or drained when every entry is excluded/skipped),
  so stale excluded entries do not repeat forever.
- Malformed or empty values (missing source or id, slash-less, whitespace or
  control characters) warn loudly naming
  `promptpacket.excludeConversation` (never echoing the malformed value) and
  are ignored; the rest of the exclusions still apply.
- **Privacy warning:** any attached prompt becomes part of the repository's
  history via git notes and is readable by anyone who can read the repo. This
  setting is local and per clone (it does not travel with the remote, so every
  clone that wants it must set it). Authors may edit their own notes
  (trust-based, not tamper-proof). Capture must also honour opt-out/exclusion
  at capture time once capture lands (documented capture obligation). The
  canonical settings table is now [configuration.md](configuration.md) (#28);
  this transport document remains authoritative for the transport mechanics.

### Stale attach window (vector 3)

- Default eligibility window is **30 days** (`attachStaleWindowDays` setting
  default 30; `DefaultStaleWindow` constant remains the documented default
  seam), matching the ~30-day local log retention decision. Entries timestamped
  before `now - 30 days` are not attached; they are dropped, post-commit warns
  with a count and the configured N-day value only (no source/id, no prompt
  text), and the spool is consumed/drained like exclusions. Entries exactly at
  the cutoff are still eligible. The window is overridable at repo, machine and
  org-policy layers (see [configuration.md](configuration.md)); out-of-policy
  explicit overrides fail loud at init/config and warn loudly with a safe
  default fallback in hooks, never silently clamped. Both hooks load the
  effective setting locally (no network).
- Both hooks read the wall clock at hook run (test seam `HookOptions.Now` in
  `internal/transport`; the pure filter takes `now` explicitly so golden/static
  fixtures stay deterministic). Because the hooks run within the same commit
  invocation, an entry timestamped exactly between them is a documented
  sub-second boundary race (the same race exists for the future-skew clock
  check below); no prompts are silently held or lost. The configured N-day
  value appears in the stale count-only warning.

### Orchestrator default exclusion (vector 8)

Pending entries with `promptOrigin: "orchestrator"` are excluded from attach by
default (matching D10 default top-level/human-only; existing entries with
`promptOrigin` absent or `"human"` are unaffected). Post-commit warns loudly
with a count and sanitized `<source>/<id>` labels only. System/generated/
synthetic/tool/compaction/warmup exclusion remains a capture mapper obligation
(D11); orchestrator entries never attach by default.

**Opt-in (issue #51, [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md)):**
when the effective `orchestratorPromptCapture` setting is true **and** at least
one matcher rule is configured (committed `orchestratorCaptureRules` and/or
local per-clone `git config --local --add
promptpacket.captureOrchestratorSession <source>/<id>` exact-session rules), both
`commit-msg` and `post-commit` pass the same include flag so opted-in
orchestrator entries survive the pollution filter and attach with a matching
trailer hash; the default orchestrator count/source-id warning is not emitted
for attached entries. Capture is the matching enforcement point (only matched
OpenCode direct-child entries are emitted; grandchildren are never read) and
transport trusts that provenance rather than re-matching title/agent metadata
(not stored on entries). Local malformed/empty values warn loudly naming
`promptpacket.captureOrchestratorSession` only (never echoed) and are ignored;
read errors fail open to no local rules with a value-free warning. An org policy
force/lock-off (`{"forced":false}`/`{"allowed":[false]}`) or the setting
resolving false keeps the default exclusion. Documented residual: a manually
seeded or stale orchestrator pending entry attaches when the effective opt-in is
active even if it would not match a committed rule.

### Future-skew guard (vector 9)

Ordering remains sequence-primary: conversation `(source, id)`, then
`sequence`, then `entryId`; timestamps never re-sort entries (schema D7).
Entries timestamped after the commit/now are still attached but warned about
with a count only, and are never used to guess a branch: unattributed
future-skew entries resolve to explicit `branchBasis: "unknown"` instead of a
reflog-inferred branch (entries already carrying an explicit valid
`branchBasis`, for example a future capture-time stamp, keep it). The same
injected clock feeds filtering and attribution so `commit-msg` and
`post-commit` agree and the trailer hash matches within one hook run. Because
the two hooks read the wall clock separately (no cross-hook state is shared),
an entry timestamped exactly between the two reads can be future-skew in
`commit-msg` (branch unknown) and not in `post-commit` (branch inferred) —
a documented sub-second boundary race alongside the stale-window boundary;
when it happens post-commit recomputes a different note body and prints the
warn-only trailer mismatch banner (commit never blocks and no prompt is lost).
The injectable seam makes tests deterministic; eliminating this tiny race would
need cross-hook state persisted between hook runs (not worth adding now).
Earlier-than-now clock skew is treated as ordinary time (sequence remains
authoritative); malformed timestamps are rejected by validation rather than
dropped.

### Authorship limitation (vector 5, accepted and documented)

Harness session data exposes no authoritative human identity. The log records
conversation `source`/`id` and optional `promptOrigin` only. **Committer and
author identity is not claimed or verified:** prompts may have been typed by
the committer, an agent acting on their behalf, a pair partner or another user
of a shared machine/account, and the transport cannot tell them apart. No
author identity is inferred; a future capture layer may add an optional author
field only if a harness exposes one. This is a documented accepted limitation,
not a silent default.

### Merge commits, cherry-picks, rebase picks and reverts (vector 10)

Real Git behaviour verified in the real-git tests:

- **`git merge` (automatic merge commit):** Git runs `commit-msg` but **not**
  `post-commit`. Writing a trailer there would leave a dangling identifier with
  no note, so `commit-msg` skips merge commits (`MERGE_HEAD` present) and leaves
  the pending spool intact for the next non-merge commit; it warns with a count
  only. The merge commit carries no prompt log and no side-branch note is
  copied. Fast-forward merges create no commit and run no hooks.
- **Conflict-resolution `git commit` on a merge commit:** Git runs both
  `commit-msg` and `post-commit`; `commit-msg` skips the trailer and
  `post-commit` sees a multi-parent merge commit without a trailer, skips note
  attach, warns with a count only and keeps the spool pending for the next
  non-merge commit (no dangling trailer, nothing lost).
- **Amending a merge commit with new pending entries:** `commit-msg` is not in
  a merge sequence, writes a matching trailer, and `post-commit` attaches
  normally (the multi-parent skip applies only when no trailer is present).
- **`git cherry-pick` / `git revert` (automatic commits):** Git runs
  `post-commit` but **not** `commit-msg`, and copies the source commit message
  (including any `PromptPacket-*` trailer). Git-native note copying is
  version/config dependent: newer Git (for example 2.56) copies the source note
  with `notes.rewriteRef` on cherry-pick/revert, older Git (for example 2.53)
  does not, and a copy may land before or after the hook. `post-commit` detects
  the `cherry-pick:`/`revert:` HEAD reflog action (or
  `CHERRY_PICK_HEAD`/`REVERT_HEAD` state file), skips attach so pending prompts
  are not misattributed to the cherry-picked/reverted commit, leaves the spool
  pending for the next ordinary commit and warns with a count only; when a
  copied trailer/note exists or may exist it adds a conditional warning stating
  what is present at hook time (never claiming notes are never copied or absent
  for certain), and no new note or pending entries are attached by the hook. A
  conflict-resolution `git commit` during cherry-pick/revert writes a
  `commit (...)` reflog action (Git clears the state files before `post-commit`),
  so it attaches normally. Cherry-pick/revert note copying remains an accepted
  open v1 limitation (no custom wiring; Git-native rewrite may copy depending
  on version/config); pending entries are never lost.
- **`git rebase` picks (automatic commits):** Git runs `post-commit` but not
  `commit-msg` for `rebase (pick)`/`rebase (continue)` commits, and the message
  carries the source commit's `PromptPacket-*` trailer; the rebase rewrite
  copies the source note with `notes.rewriteRef` after the hook. `post-commit`
  detects the `rebase...` reflog action (with `rebase-merge`/`rebase-apply` and
  `REBASE_HEAD` as fallback; manual `git commit` actions start `commit` and are
  not misclassified), skips pending attach, leaves the spool pending for the
  next ordinary commit, warns with the count and rebase wording (never
  mislabeled cherry-pick), and adds the conditional copied/rewritten
  trailer/note note; rebased commits keep their rewritten source notes intact.
  A manual `git commit` during a rebase conflict (`commit...` action) runs
  `commit-msg` and attaches pending entries normally.
- **`git merge --squash`:** no `MERGE_HEAD`, ordinary commit; pending entries
  attach normally and no note is fabricated from the side branch (existing
  test). Server-side squash merge stays accepted v1 (no client hooks).

### Capture-time obligations (implemented in issue #50)

The capture integration (`internal/capture`, hook-time at `commit-msg`) now
implements these obligations:

- **Multi-root / multi-repo workspace (implemented):** each prompt is
  attributed from affected-file evidence (path hints, write/edit tool paths and
  shell path hints). A prompt touching only repo A is emitted only by repo A's
  hook; only repo B by repo B's hook; both in both repos; when evidence is
  insufficient or outside the repo in a multi-root/ancestor workspace the prompt
  is skipped (never leaked across sibling repositories). A direct single-repo
  session attributes its human prompts to that repo. `filesChanged` keeps only
  repo-relative changed paths for the repo being captured. Covered by
  `TestTargetPromptForRepoMultiRootSafeRules`,
  `TestCopilotRemoteDevContainerTopologyAndMissingOverrideWarning` and
  `TestE2EMultiRepoWorkspaceTargetingTwoSiblingRepos`.
- **Opt-out and privacy notice (implemented):** capture-time filtering excludes
  non-human/child-orchestrator records by default; ADR 0016 adds the opt-in
  matcher for matched OpenCode direct-child sessions (same capture-time
  redaction and never-store-raw rules); the local per-clone
  `promptpacket.excludeConversation` key remains the transport-side drop for
  conversations already spooled; the privacy warning that attached prompts are
  published into repo history and readable by anyone with repo access remains
  in README/transport docs.
- **Session resume/fork (implemented):** the per-clone watermark stores per
  `(source, conversation.id)` cursors and the pending merge deduplicates on
  `(source, id, entryId)`; resumed OpenCode (same session id, appended rows) or
  Copilot (same session file, appended requests) emits only new prompts and does
  not re-emit captured entries. A truncated/replaced Copilot file resets the
  cursor with a loud value-free warning (at-least-once; transport dedupe).
- **Double capture (implemented):** one capture path per source/provider and
  one watermark key per `(source, conversation.id)`.
- **Non-human entries (implemented; opt-in orchestrator extension issue #51):**
  mappers exclude OpenCode
  `system`/`synthetic`/`skill`/`compaction`/`idle`/lifecycle and `shell` (`!`
  command) records; OpenCode direct child sessions (`parent_id` set,
  classified orchestrator) are not read/emitted by default and, when the ADR
  0016 matcher is active, only matched direct children are captured with
  `promptOrigin: "orchestrator"` + `conversation.parentId` (grandchildren never
  selected); Copilot empty/synthetic editing-only requests are skipped;
  images/attachments are never captured (attachment bodies are not read,
  binary/NUL/invalid-UTF-8 prompt text is dropped). Human prompts carry
  `promptOrigin: "human"`.
- **Optional author identity:** unchanged accepted limitation (vector 5); no
  author field is inferred.
- **Clock skew (implemented):** mappers emit prompt timestamps in UTC RFC 3339
  with source millisecond precision; transport's future-skew guard remains a
  safety net.
- **Incremental capture watermark (issue #27, implemented):** the per-clone
  uncommitted watermark lives at
  `<common-git-dir>/promptpacket/capture-watermark.json` (beside org caches,
  never committed) and records per `(source, conversation.id)` the last
  captured entry id/sequence/timestamp plus opaque provider-owned cursor JSON,
  and per provider an opaque identity JSON under `providers.<source>` (for
  example OpenCode database/WAL file identity). Shared watermark/doctor code
  never interprets provider cursor/identity JSON, so adding or replacing a
  provider behind the `Provider` (`Name`/`Capture`/`Inspect`) interface does
  not change shared sync/watermark/doctor/CLI logic. On each sync only new
  appended session data is read: an unchanged session skips message reads
  (OpenCode signature) or file parsing (Copilot file identity); when the ADR
  0016 orchestrator opt-in matcher is inactive an unchanged OpenCode
  database/WAL file identity skips reopening SQLite entirely, while an active
  matcher always re-reads session metadata so a changed rule can select an
  existing direct child (unchanged message histories still skip via per-session
  signatures; unmatched children are skipped before message reads and are not
  watermarked). Child-session watermarks are per-session: once a child session
  matches and advances, an earlier unmatched prompt in that same session
  (mixed-agent turns) cannot be re-captured by a later rule. A commit with no
  new prompts leaves the pending spool untouched. The watermark
  advances only after new redacted entries are durably written (temp + fsync +
  atomic rename) to the per-worktree pending spool; a failed pending write
  leaves the watermark unchanged, and a failed watermark write after a pending
  write is warned (at-least-once absorbed by transport triple dedupe). A
  zero-entry sync persists only changed provider identity/cursor state to the
  watermark (no pending write; no attach ordering hazard) and leaves both the
  pending spool and an unchanged watermark untouched; `--dry-run` never writes
  either (ADR 0005 2026-12-29 amendment). Pending entries are validated and merged preserving existing spool
  entries; a corrupt/invalid existing spool is left untouched and warned.
  OpenCode SQLite reads use `mode=ro` and a read-only connection (verified not
  to modify the database); Copilot session/workspace reads and capture-side
  pending/watermark reads are byte-bounded, while OpenCode SQLite queries are
  bounded by query context/busy timeout and incremental cursors; Windows
  UNC/device paths are rejected. Covered by `internal/capture` tests and the
  CLI E2E hook test.
- **Capture-time branch stamping (`branchBasis: "capture"`) remains future
  work:** capture does not watch/persist at prompt time; attach-time reflog
  attribution still stamps the branch as documented below.

The already-redacted spool keeps its meaning: filters run before validation and
redaction, so dropped entries are never stored; remaining entries still go
through validation, defensive redaction and dedupe.

## Branch attribution (schema v0.2, issue #25)

Each log entry may carry two optional additive fields (`promptpacket-log/0.2`):

- `branch` — short branch name active when the prompt was typed (for example
  `main`, `feature/x`); omitted when unknown/absent, never `null`.
- `branchBasis` — provenance enum: `reflog` (correlated from this worktree's
  HEAD reflog at attach time), `capture` (reserved for future capture-time
  stamping), `unknown` (attribution was attempted and ambiguous/unavailable).
  A known pair is `{"branch":"feature/x","branchBasis":"reflog"}`; explicit
  unknown is `branchBasis: "unknown"` with `branch` absent. Old `0.1` entries
  omit both fields and parse unchanged.

**Validation:** `branchBasis` must be `reflog`, `capture` or `unknown`;
`unknown` requires `branch` absent; `reflog`/`capture` require a non-empty
trimmed valid short branch name (no whitespace/control characters, git
ref-format-invalid shapes rejected, valid git names not over-rejected —
including `@`, hex-looking names such as `cafe`/`deadbeef` and
`refs/heads/`-shaped names); `branch` without a non-unknown `branchBasis` is
invalid; `unknown` alone is valid. Error messages name the field only and
never echo the value.

**Attach-time attribution (shared and deterministic):** both `commit-msg` and
`post-commit` derive unattributed entries' branches by correlating each
entry's `timestamp` against **this worktree's** HEAD reflog
(`<git-dir>/logs/HEAD`; for a linked worktree that is
`.git/worktrees/<name>/logs/HEAD`). It never falls back to another worktree's
or the main repository's reflog and never guesses an earlier interval from the
commit's current branch: the worktree's attached branch (only when HEAD
resolves to a commit, not detached or unborn/orphan) anchors only the newest
reflog segment where no branch change is recorded after its last event, and the
origin segment only when the reflog starts at repo/worktree origin and no other
evidence fixes it. The inference is deliberately conservative — a branch is
used only when the interval is unambiguous from the reflog; everything else
becomes the explicit `unknown` value:

- detached HEAD intervals, checkout destinations that cannot be confirmed
  (for example `checkout --detach <branch>` produces the same message as a
  normal checkout until a later checkout/current state confirms it, and a
  same-branch no-op/detach `moving from X to X` remains ambiguous);
- a checkout `from` branch that is not an established local branch (current
  local refs or a branch name introduced by an earlier reflog destination,
  rename or rebase return): leaving an unborn orphan branch logs
  `checkout: moving from <orphan> to <branch>` even though the orphan branch
  never existed as a ref/history, so that prior interval is unknown rather
  than guessed from the name;
- branch renames (`Branch: renamed refs/heads/<old> to refs/heads/<new>`,
  written as two HEAD reflog lines when the checked-out branch is renamed):
  treated as confirmed `old` → `new` transitions, so prompts before the
  rename attribute to the old branch (never the post-rename current branch)
  and prompts after the second line attribute to the new branch; the
  conservative interval between the two lines (or their same-second window)
  is unknown;
- orphan branches (`git checkout --orphan` writes no HEAD reflog line): a
  later root `commit (initial)` event is an orphan-start boundary. When it
  follows prior history, the unlogged orphan switch makes the interval after
  the previous event ambiguous (unknown); prompts after the orphan commit are
  attributed to the new branch only from later/confirmed reflog evidence or an
  attached current branch at/after that commit, never backwards across the
  boundary. During `commit-msg` for the orphan's first commit HEAD is unborn
  (`HEAD^{commit}` cannot resolve), so attribution is unknown; `post-commit`
  drops the new orphan commit's own event but reproduces that unborn view
  (including removing the just-created branch ref from establishment
  evidence), keeping the trailer hash matched;
- missing, empty, unreadable or malformed reflog; out-of-order (clock-skewed)
  reflog timestamps; a prompt timestamp before the oldest reflog record
  (expired/trimmed coverage);
- one-second reflog timestamp resolution: a prompt in the same UTC second as a
  state-changing transition is attributed only when every candidate state in
  that second agrees, otherwise unknown;
- unrecognized/ambiguous transition actions (rebase internals and other
  actions not known to preserve branch state); `rebase (finish|abort|quit):
  returning to refs/heads/<branch>` (and other explicit rebase return forms)
  restores a known branch afterwards.

State-preserving reflog actions (`commit*` except initial root commits,
`merge*`, `reset:`, `pull`, `cherry-pick:`, `revert:`, `am:`, `clone:`, the
message-less worktree initial line) keep the surrounding branch; a checkout
event's `from` field names the prior branch when it resolves to a valid
established branch (or a detached full 40- or 64-hex OID or `HEAD`, which is
unknown; abbreviated hex-looking names such as `cafe`/`deadbeef`, `@`, and
`refs/heads/<name>` forms are handled via `resolveBranchDescriptor` and never
mistaken for detached OIDs); the newest event is anchored by the worktree's
current attached branch only where confirmed (or unknown when detached/unborn).
Conflicting candidates resolve to unknown.

`post-commit` ignores the new commit's own HEAD reflog event (the newest event
whose `newOID` is the commit) so it sees the same reflog state `commit-msg`
saw before the commit existed; for an orphan initial commit it also reproduces
the pre-commit unborn-HEAD view. Entry fields and the note container are
byte-identical and the trailer hash matches with no false mismatch warning.
Entries that already carry an explicit valid `branchBasis` (for example a
future capture-time `capture` stamp or an explicit `unknown`) are preserved;
the writer stamps `promptpacket-log/0.2` on every entry it writes.

**Deferred capture-time branch stamping:** capture currently runs at hook time
with no prompt-time watcher/persistence, so stamping the branch when the prompt
is typed (option 2, `branchBasis: "capture"`) remains future work. When that
lands it must stamp the current branch and basis `capture` at prompt time;
attach-time attribution then preserves that value instead of correlating the
reflog. No split, hold or drop of off-branch entries exists: all pending
entries attach to the commit (never losing a prompt) and spanning/off-branch
cases are warn-only.

**Schema/reader compatibility:** the writer stamps `promptpacket-log/0.2`;
readers (extractor and review-table) accept legacy `promptpacket-log/0.1`
and `0.2` without warning. Old `0.1` logs parse unchanged and render no Branch
column; unknown/newer versions still produce the visible warn-and-render
warning.

## Pending spool — the local input path (automatic capture and fixtures)

Hook-time capture writes newly redacted entries to the per-worktree spool
automatically; fixtures and manual fallback write the same already-redacted
container format to the per-worktree spool:

```text
<git-dir>/promptpacket/pending.json
```

- In a normal clone this is `.git/promptpacket/pending.json`; a linked
  worktree keeps its own spool under its per-worktree git dir while sharing
  hooks and the notes ref with the common repository.
- Format: the same JSON container as the note, `{"entries":[...]}`, with entries
  following [schema-proposal.md](schema-proposal.md) v0.2 (legacy v0.1 entries
  are accepted and upgraded to v0.2 on attach). One or more
  whitespace-separated containers are accepted (append-friendly); a fixture can
  write a single container atomically.
- Every entry must carry `schemaVersion: "promptpacket-log/0.2"` (or legacy
  `"promptpacket-log/0.1"`). Before validation, transport applies the
  pollution filters (local conversation exclusions, default orchestrator
  exclusion unless the ADR 0016 opt-in matcher is active, 30-day stale window)
  and drops matched entries intentionally; it
  then validates each remaining entry (including any `branch`/`branchBasis`
  fields), deduplicates on `(conversation.source, conversation.id, entryId)`,
  applies attach-time branch attribution, stamps the current schema version, and
  applies the redaction safety net described above. Filtered entries are never
  redacted or stored; warnings name counts and (where documented) sanitized
  source/id labels only.
- The spool represents entries since the author's previous commit on this
  branch/worktree by construction: the post-commit hook removes the file after
  a successful note write, so the next commit sees only later entries. A failed
  note write leaves the spool intact for the next commit. A valid zero-entry
  container (`{"entries":[]}`) or blank spool is also drained by post-commit
  after warning if no trailer exists, rather than persisting stale. When every
  pending entry is filtered (excluded/orchestrator/stale), post-commit warns
  and drains the spool; merge/cherry-pick/revert/rebase-pick skips keep the
  spool intact for the next ordinary commit. When required privacy layers are
  unavailable (issue #105), both hooks withhold capture/trailer/note and keep
  the existing pending spool intact/drained nothing so a later ordinary commit
  can attach it after policy/rules are restored.
- The note is authoritative; author edits to the note are trust-based, as
  documented in [architecture.md](architecture.md).

## Manual capture and redact JSON shapes

Both manual commands print value-free JSON when `--json` is passed; prompts
and reasoning are never printed to stderr. Shapes are stable at version `0.1`:

**`promptpacket capture [--dry-run] --json`** (`promptpacket-capture/0.1`):

```json
{
  "schemaVersion": "promptpacket-capture/0.1",
  "dryRun": false,
  "capturedEntries": 1,
  "pendingEntries": 2,
  "pendingWritten": true,
  "watermarkUpdated": true,
  "excludedCount": 0,
  "warnings": ["value-free warning text"],
  "providers": [
    {
      "source": "opencode",
      "present": true,
      "locations": ["/home/me/.local/share/opencode/opencode.db"],
      "visibleCount": 3,
      "scannedCount": 1,
      "cachedSkip": false,
      "notes": ["value-free provider note"]
    }
  ]
}
```

- `capturedEntries` is the number of new redacted entries mapped in this run
  (for a `--dry-run`, what would be captured); `pendingEntries` is the total
  pending spool size after a write (0 for a dry run); `pendingWritten` and
  `watermarkUpdated` report durable writes; `excludedCount` counts classified
  or non-target records.
- `warnings` and `providers` are omitted when empty. `providers` follows the
  registered provider order; each `ProviderInfo` has the generic normalized
  fields shown (`source`, `present`, `locations`, `visibleCount`,
  `scannedCount`, `cachedSkip`, `notes`) and never contains prompt or session
  content. Provider-specific diagnostics stay in value-free warning/note text.
- `--dry-run` performs read/redaction/mapping but writes neither pending spool
  nor watermark. Exit codes: 0 success, 1 capture/config error, 2 usage error.

**`promptpacket redact --json < prompt.txt`** (`promptpacket-redact/0.1`):

```json
{
  "schemaVersion": "promptpacket-redact/0.1",
  "redacted": "Example with [REDACTED:api-key]",
  "placeholders": { "api-key": 1 },
  "totalPlaceholders": 1,
  "summary": "api-key=1"
}
```

- `redacted` is the idempotent redaction result using the built-in engine plus
  additive repo/org-cache/local rule layers; `placeholders` maps placeholder
  type names to counts; `totalPlaceholders` is their sum; `summary` is a
  value-free `type=count, ...` list (omitted when no placeholder matched). On
  redaction failure the command writes no JSON
  to stdout (exit 1, value-free stderr). Plain `redact` (without `--json`)
  writes only the redacted text and no trailing newline.

## Trailer format

Trailers are standard Git trailers at the end of the commit message:

```text
PromptPacket-Log: promptpacket-log/0.2
PromptPacket-Count: 2
PromptPacket-Hash: sha256:<hex>
PromptPacket-Session: opencode/ses_abc
PromptPacket-Session: copilot/session-123
PromptPacket-Model: Claude Sonnet 4.5
PromptPacket-Model: copilot/auto
```

- `PromptPacket-Log` — log schema identifier and presence marker.
- `PromptPacket-Count` — number of entries attached by this hook run.
- `PromptPacket-Hash` — `sha256:` of the exact JSON note-container bytes
  attached by this hook run (including the trailing newline stored by git
  notes). It anchors the note to the identifiers. When native notes
  concatenation leaves multiple containers in one note (amend/rebase/squash),
  the hash anchors the segment written by this hook run; consumers flatten and
  deduplicate entries from the note.
- `PromptPacket-Session` — repeated, one per distinct
  `<conversation.source>/<conversation.id>` in first-appearance order.
- `PromptPacket-Model` — repeated, one per distinct display model label
  (`name` plus `version` when present; unresolved models show their raw id).

`commit-msg` strips any existing `PromptPacket-*` lines before adding fresh
ones when new pending entries exist; with no pending entries it leaves the
message untouched (so amend/rebase messages keep their old trailers while
Git's notes rewrite copies the old note).

## Notes, native concatenation and rewrites

The note body is the JSON container documented in
[schema-proposal.md](schema-proposal.md) §5.3. Native Git notes concatenation
(`notes.rewriteMode concatenate`) joins note bodies with a blank line, producing
a stream of containers in one note. The reader (`internal/logschema`) parses
one or more containers, flattens entries, deduplicates on the entry triple and
(extractor) orders by conversation then sequence.

`promptpacket init` configures per-clone:

```bash
git config --local --add notes.rewriteRef refs/notes/promptpacket
git config --local --replace-all notes.rewriteMode concatenate
```

Verified native behaviour (real-git tests):

- **Amend:** Git copies the note to the amended commit (`notes.rewriteRef`,
  `notes.rewrite.amend` defaults true). If new pending entries were also
  attached, Git appends the old note container after the new one; the
  extractor returns both entries. A note on an amended commit survives.
- **Rebase:** Git copies each rewritten commit's note to its new commit during
  the rewrite (plain and interactive rebase).
- **Local squash:** An interactive rebase squash/fixup combines the old notes
  onto the single new commit as concatenated containers; extracted entries
  include every squashed commit's entries. No custom `post-rewrite` hook is
  needed or installed.
- **Server-side squash merge:** The server creates the merge commit without
  client hooks, so there is no note on the merge commit. Accepted for v1; the
  prompts still live in the PR's commits/description.
- **`git merge --squash` locally:** Creates an ordinary commit with no
  `MERGE_HEAD` and no pending entries, so no note is fabricated on it from the
  side branch (pending entries, if any, attach normally as an ordinary commit).
- **Automatic merge commit:** `git merge` runs `commit-msg` without
  `post-commit`; the merge guard skips the trailer, leaves pending entries in
  the spool and warns count-only (real-git merge fixtures cover automatic,
  conflict-resolution and squash cases; see the pollution section above).
- **Cherry-pick / revert / rebase picks:** Git-native note copying is
  version/config dependent: with `notes.rewriteRef` newer Git (for example 2.56)
  copies the source note on cherry-pick/revert while older Git (for example
  2.53) does not; rebase rewrites source notes. No extra note-copy hook is wired
  (accepted open v1). The transport skips attach on automatic
  cherry-pick/revert/rebase-pick commits (reflog `cherry-pick:`/`revert:`/
  `rebase...` actions; state files/dirs fallback), warns conditionally on the
  copied/maybe-copied trailer/note state present at hook time, and leaves
  pending entries for the next ordinary commit; conflict-resolution
  `git commit`s attach normally.
- **Orphaned-note pruning:** Not implemented in v1 — no cleanup ships
  (keep-forever default); notes for unreachable commits can remain in the notes
  ref. See
  [Retention decision and future options](#retention-decision-and-future-options-2026-12-28).

Trade-off of the forced (`+`) fetch refspec: a fetch updates
`refs/notes/promptpacket` even after a rewritten remote notes ref, matching
the Pro Git notes pattern; an explicit or automatic forced fetch can overwrite
local unpushed notes. Explicit publication (`promptpacket publish --push` /
`backfill --push`, issue #93) avoids that hazard by fetching into a temporary
internal ref with configured refspec mapping cleared (`--refmap=`), reconciling
both authors' notes without discarding local notes and never force-pushing the
notes ref. Publish notes promptly after committing to keep the ordinary fetch
window small; branch pushes no longer publish notes implicitly. The rejected
alternative was adding the notes ref to `remote.<remote>.push` (it changes
default push ref selection).

## Note size and growth

Live field sessions now exist (issue #50 verified real local OpenCode and VS
Code/Copilot sessions through the installed hooks), but these measurements
remain **synthetic representative** estimates rather than a long-lived
field-data study. They informed the notes-retention decision
(2026-12-28; [below](#retention-decision-and-future-options-2026-12-28)):
document-and-stop now, keep-forever default. No pruning, archive or fetch-side
implementation ships in v1 (orphaned notes and rewritten history accumulate in
`refs/notes/promptpacket`); the reserved `notesRetentionDays` setting
(default 0 = keep forever) is documented in
[configuration.md](configuration.md). The separate explicit local
`refs/notes/promptpacket` ref deletion in `uninstall --delete-notes` is not
retention/prune cleanup (ADR 0010 amendment).

### Method

- **Fixture / inputs (100 commits, git 2.53.0):** a temporary git repository
  with 100 synthetic commits, each given a pending spool of two prompts with
  ~200 characters of redacted prompt text per prompt (varied synthetic prose
  and `[REDACTED:...]` placeholders; varied conversation ids, entry ids and
  timestamps; core schema fields with a resolved model and an unresolved
  model). Every commit was attached through the real `promptpacket hook
  post-commit` path (which validates, encodes and writes the note with
  `git notes add`). Two sensitivity fixtures were measured the same way: 1
  prompt × 120 chars and 2 prompts × 800 chars.
- **Note content bytes:** `git notes --ref refs/notes/promptpacket list` and
  `git cat-file --batch-check=%(objectsize) %(objecttype)` on the note blob
  object ids (container JSON + trailing newline).
- **Git object bytes:** all objects reachable from
  `refs/notes/promptpacket` via `git rev-list --objects
  refs/notes/promptpacket` summed with `git cat-file
  --batch-check=%(objecttype) %(objectsize)` (note blobs, rewritten notes trees
  and notes commits).
- **Compressed estimate:** `git pack-objects --stdout --revs` over
  `refs/notes/promptpacket` (notes-only pack size), using the varied-prose
  fixture so repeating filler does not over-compress. Real clone growth also
  depends on how the server packs notes with repository objects.

### Measured sizes (per commit)

| Fixture (entries × prompt chars) | Note content per commit | Uncompressed notes-ref objects per commit | Notes-only packed (avg) |
| --- | --- | --- | --- |
| 1 × 120 (small) | 408 B | 3.5 KB (note blob 408 B + trees/commits) | not used |
| 2 × 200 (typical, varied prose) | 949 B (range 947–951 B) | 4.2 KB (note blobs 0.95 KB + trees ~3.0 KB + commits 0.27 KB) | ~0.80 KB (79,964 B / 100) |
| 2 × 800 (large) | 2,151 B | 5.9 KB (note blobs 2.15 KB + trees/commits) | not used |

- Note content scales roughly linearly with prompt text (about 1 byte per
  prompt character) plus per-entry schema JSON overhead; optional fields
  (`reasoningTail`, `filesChanged`, `usage`, etc.) add more per entry.
- Each attach creates a notes commit and rewrites notes tree objects, so
  uncompressed object bytes are much larger than the note text (and tree
  overhead depends on the number of notes/fanout; the 100-note figure is
  indicative rather than linear). Packed notes-ref growth is the better
  clone-size proxy.
- **Per prompt / per PR:** at a 200-character redacted prompt, one entry is
  ~475 B of note content, so a 5–10 prompt PR stores roughly 2.4–4.8 KB of
  note content (before notes commit/tree overhead), typically spread across a
  few commits depending on the prompts-per-commit pattern.

### Expected growth for a busy repository

Projected at ~1 commit attach per commit, 250 working days/year, using the
typical 2 × 200-character fixture (decimal MB; actuals vary with prompt length
and count, optional fields and git packing):

| Commits per day | Commits per year | Note content per year | Compressed notes-only estimate per year | Uncompressed notes-ref objects per year (100-note sample rate) |
| --- | --- | --- | --- | --- |
| 10 | 2,500 | ~2.4 MB | ~2.0 MB | ~10.6 MB |
| 50 (busy) | 12,500 | ~11.9 MB | ~10.0 MB | ~53.0 MB |
| 100 (very busy) | 25,000 | ~23.7 MB | ~20.0 MB | ~106.0 MB |

Caveats: capture sizes are not measured from real sessions yet; real prompts
can be much longer (the 2 × 800-char fixture stores ~2.3× the note content of
the typical fixture), optional fields increase entry size, and rewritten
commits/amends/rebases retain copied or concatenated notes because no cleanup
ships in v1 (keep-forever default). Notes are only fetched by clones when the
notes fetch refspec is configured (`promptpacket init` adds it), and the
compressed figure assumes notes compress at the measured ratio.

### Retention decision and future options (2026-12-28)

Decision after the measurement above: **document-and-stop now, keep-forever
default.** Growth is modest/moderate at plausible repository scales, so **no
fetch-side notes fetching, archive or prune implementation ships in v1**;
notes accumulate indefinitely in `refs/notes/promptpacket` (including
orphaned notes and rewritten/concatenated history). The reserved
`notesRetentionDays` setting (default **0 = keep notes forever**; range
0..36500; positive values are validated/inspectable only) is documented in the
canonical settings table in [configuration.md](configuration.md); it performs
no cleanup. The decision is also recorded in
[architecture.md](architecture.md#decisions-2026-12-28).

**Options considered, gentlest first:**

1. **Fetch-side:** shallow/single-purpose notes fetching so clones that never
   review old PRs never pay for old notes. Solves clone speed without
   destroying data.
2. **Archive:** move notes past a cut-off to a separate archive ref/repo,
   rewrite the main notes ref; data recoverable.
3. **Prune command:** explicit opt-in deletion with the force-push
   coordination spelled out, dry-run first, retention period configurable,
   refusal if the local notes ref is behind/diverged.

**Sequencing if real capture field data later shows growth:** re-measure
(real capture prompt sizes/counts and optional fields) -> fetch-side before
deletion -> archive -> opt-in prune. No silent or automatic history
rewrite/cleanup at any step; a team that never opts in keeps everything.

**Why prune is risky:** deleting a note from the notes-ref tip does not shrink
clones; the notes ref's history retains old note versions and existing clones
keep them. Real reclamation means rewriting the notes ref as orphan history,
force-pushing and server GC — a coordinated operation where a stale clone
explicitly pushing notes (`promptpacket publish --push` / `backfill --push`)
can resurrect deleted history. A manual command avoids the scheduling problem
but may never
be run; a timed/scheduled run needs an owner and credentials with force-push
rights (a much bigger ask).

**Value trade-off:** usefulness is front-loaded (PR-time review), while the
long tail is coaching/audit use (prompting trends over a year need old notes);
prompt logs are also employee data, so some organizations may want a retention
limit as a privacy feature, not just size housekeeping. Both directions argue
for configurability with a keep-forever default.

**Future prune requirements if it is ever shipped** (prerequisite spec, not
implemented now):

- **Opt-in only.** Never automatic deletion; a team that never opts in keeps
  everything.
- **Dry-run default.** Preview the notes that would be removed and change
  nothing unless an explicit apply/confirm flag is given.
- **Diverged-ref refusal.** Refuse when the local
  `refs/notes/promptpacket` is behind or diverged from the remote notes ref;
  the force-push coordination is spelled out before applying.
- **Resurrection risk documented.** State that a stale clone explicitly
  pushing notes (`promptpacket publish --push` or `backfill --push`) can
  resurrect deleted history, and
  that reclaiming server space needs the rewritten notes ref plus server GC.
- **Fixture proof.** A real-git fixture must prove kept notes survive
  unchanged and deleted notes are gone from both the notes-ref tip and the
  notes-ref history.
- **Who runs it.** Default is a manual operator-run command; any timed or
  scheduled run names an owner with force-push rights
  (credentials with force-push rights are required).
- **Retention period configurable.** Use the documented `notesRetentionDays`
  setting (positive cut-off) with the same layered/policy validation; keep the
  keep-forever default.

**Separate clean-uninstall opt-in (not retention/prune):** the clean uninstall
command's explicit `promptpacket uninstall --delete-notes` flag
([Removing init wiring](#removing-init-wiring-promptpacket-uninstall)) deletes
only the **local** `refs/notes/promptpacket` ref (`git update-ref -d`, no
network; `--dry-run` plans only) and carries the same resurrection,
other-clone/remote and trailer caveats. This is not a fetch-side/archive/prune
retention implementation: the keep-forever default, `notesRetentionDays=0` and
the future prune requirements above are unchanged (ADR 0010 2026-12-28
amendment). Default uninstall never deletes notes or the notes ref.

## `promptpacket init` wiring

Implemented by this transport work:

- Notes fetch refspec on the selected remote (default: current branch's
  configured remote, else `origin`; override with `--remote <name>`), added
  idempotently. A conflicting mapping that names `refs/notes/promptpacket` on
  either side (for example an unforced mapping or a variant destination) is
  replaced with the canonical forced refspec, duplicate canonical refspecs are
  collapsed, and every other fetch refspec (including wildcard notes mappings
  such as `+refs/notes/*:refs/notes/*`) is preserved.
- `notes.rewriteRef refs/notes/promptpacket` (added if absent; existing other
  values preserved) and `notes.rewriteMode concatenate`.
- Hook shims for `commit-msg`, `post-commit` and `pre-push` in the clone's
  hooks directory (respecting `core.hooksPath` and linked worktrees). The
  managed `pre-push` shim is an offline safe no-op (no network, no remote
  writes) kept for legacy/upgrade compatibility; publish notes explicitly via
  `promptpacket publish --push`.
  Pre-existing user hooks are moved aside to `<hook>.pre-promptpacket` (or a
  numbered name if that exists) and chained by the shim; a failing user hook
  never blocks the commit (non-zero exit status discarded; output streams
  through). Our shim is recognized structurally (exact `#!/bin/sh`, exact
  sentinel line, and `hook_path`/`bin` markers), so a user hook that merely
  mentions the sentinel text is preserved/backed up and re-running `init`
  updates only our own shim idempotently.
- Hook shims invoke the running binary's absolute path recorded at init time
  (the wrapper/version-pin installation is still planned, so re-run `init` if
  the binary moves or is upgraded).
- `--dry-run` prints the planned config changes and hook installations without
  applying them.

Still unimplemented and reported as such by `init`:

- wrapper / version pin installation (`promptpacket` npm dev dependency, pip
  pin, or config pin + verified binary cache);
- ecosystem detection and `--ecosystem` override;
- the `version` / `ecosystem` / `harnesses` pin fields in `.promptpacket.json`
  (`reviewSkill` and review-skill installation are implemented; see
  [review.md](review.md)).

The remaining `init` flag from [init-design.md](init-design.md) (`--ecosystem`)
is deliberately rejected with a "not implemented yet" message rather than
silently ignored.

### Removing init wiring (`promptpacket uninstall`)

`promptpacket uninstall` reverses only the per-clone wiring above
([init-design.md §8](init-design.md#8-uninstall-implemented-issue-64), ADR 0013):

- Hook shims `commit-msg`, `post-commit` and `pre-push` are removed only when
  structurally recognized as managed shims; pre-existing hooks preserved as
  `<hook>.pre-promptpacket` (or a `.pre-promptpacket.*` backup) are restored to
  the hook slot when it is free, preserving mode. Conflicting extras, foreign
  hooks and unrecognized files are left untouched with warnings; the hooks
  directory resolution respects `core.hooksPath` and linked worktrees.
- The canonical fetch refspec `+refs/notes/promptpacket:refs/notes/promptpacket`
  is removed from `remote.<remote>.fetch` for configured remotes while all
  other refspecs are preserved; a conflicting non-canonical notes mapping left
  by the user is preserved with a warning. Exact `refs/notes/promptpacket`
  entries are removed from `notes.rewriteRef`, preserving other values, and
  `notes.rewriteMode` is removed only when it is exactly the init-set
  `concatenate` value. No other git config is touched.
- **Notes are never deleted by default.** `refs/notes/promptpacket` and all
  prompt notes stay in place unless `promptpacket uninstall --delete-notes` is
  explicitly passed; that flag deletes only the **local** ref (no network) and
  warns loudly about the ADR 0010 caveats: other clones/remotes may retain
  notes, fetch or a stale clone's explicit `promptpacket publish --push` (or
  `backfill --push`) can resurrect deleted notes, existing commits remain
  trailer-less, and remote deletion is manual/out of
  scope.

## Extractor: `promptpacket extract <range>`

The deterministic extractor reads notes directly from git; it never scrapes a
PR description.

- `<range>` containing `..` is resolved with `git rev-list --reverse <range>`
  (chronological commit order; `A..B` and `A...B` follow Git semantics).
- Any other `<range>` is a single commit-ish (for example `HEAD`).
- Output is deterministic JSON:

```json
{
  "range": "A..B",
  "state": "present",
  "commits": ["<sha>", "..."],
  "commitsWithoutNotes": ["<sha>"],
  "notesFound": 1,
  "warnings": [],
  "entries": []
}
```

- `state` explicitly distinguishes a missing log from an empty one:
  - `"missing"` — no commit in the range has a `refs/notes/promptpacket` note
    (the "no prompt log attached" finding); `notesFound` is 0.
  - `"empty"` — at least one note exists, but all entries flatten to zero;
    `notesFound` > 0 and `entries` is `[]`.
  - `"present"` — at least one entry.
- `commitsWithoutNotes` lists commits in the range lacking a note even when
  other commits have one.
- Entries are flattened across containers/notes, deduplicated on
  `(conversation.source, conversation.id, entryId)` (first occurrence in
  chronological commit/container order wins), then ordered by conversation
  `(source, id)`, `sequence`, then `entryId` (schema §5.3).
- Entries with a `schemaVersion` other than the supported
  `promptpacket-log/0.1` or `promptpacket-log/0.2` are still rendered with
  recognised fields and surfaced in `warnings` and on stderr (reader rule: do
  not drop silently, do not crash). Legacy `0.1` entries render without a
  warning and carry no branch fields/Branch column.
- Malformed JSON in a note is an error (exit 1), not silently treated as
  missing/empty.
- Exit codes: `0` for a valid range (including `missing`/`empty` states),
  `1` for a Git error or malformed note, `2` for usage errors.
- Exit status 0 on `missing` keeps pipelines non-blocking: prompt review is
  advisory, and the missing log is reported through `state`/`notesFound`.

`promptpacket extract` output feeds `promptpacket review-table <range>`,
which renders the prompt/model table and explicit log/criteria/verdict states
deterministically from the same extractor data (`--table-only` renders the
table/log state without criteria/findings/verdict sections for the PR pipeline
comments); see [review.md](review.md).

## Hook entry point

Installed shims call internal `promptpacket hook` subcommands:

```bash
promptpacket hook commit-msg <message-file>
promptpacket hook post-commit
promptpacket hook pre-push <remote> [remote-url]
```

These always exit 0 for the real hook invocations; warnings go to stderr.
`hook pre-push` is an offline safe no-op kept for installed (including legacy)
shims: no network call, no remote writes, silent success. Notes publication is
explicit via `promptpacket publish --push` (preview by default) or
`promptpacket backfill --push`. Normal use is through `promptpacket init`;
invoking `hook` manually is for testing/scripts.

## Testing and CI

Real-git tests build the binary and exercise temporary repositories:

- init wiring (refspec, rewrite config, dry-run, idempotence, conflicting
  refspec replacement variants and duplicate collapse, existing-hook
  backup/chaining including a user hook that mentions the sentinel text,
  outside-repo refusal, unimplemented flags);
- commit attach (trailer identifiers, note container, hash anchor, spool
  drain, dedupe, empty/blank zero-entry spool drain);
- fresh clone fetching notes with init-configured refspecs (branch push leaves
  the notes ref unpublished; explicit publish pushes it non-force);
- amend, rebase, interactive local squash concatenation, merge-squash;
- missing capture warning with successful commit, invalid entries rejection,
  defensive redaction warning, empty-message abort with a trailer-safe hook,
  verbose editor commit comments/scissors cleanup;
- extractor range/order/dedupe, missing vs empty states, unknown schema
  warning, legacy 0.1 compatibility (no warning, no branch fields), malformed
  note error, invalid range;
- pollution guards (issue #26, plus ADR 0016 opt-in orchestrator include):
  local per-clone `excludeConversation`
  multivalue exclusion (partial and all-excluded spool consumption, malformed
  config warning naming setting only), local per-clone
  `promptpacket.captureOrchestratorSession` exact-session matcher key (malformed
  warning naming key only), stale window (default 30-day with
  configured override test) with count-only warning naming the configured days
  and drain, orchestrator default exclusion with count/source warning and
  opt-in include surviving both hooks with matching trailer hash (default
  unchanged),
  future-skew count-only warning with branch attribution unknown, per-worktree
  and clone spool isolation, resumed-session duplicate triple attach/read dedupe,
  real-git merge commit skip (automatic and conflict-resolution), automatic
  cherry-pick/revert/rebase-pick skip with version-adaptive copied-note/trailer
  fixtures and accurate warnings, cherry-pick and rebase conflict-resolution
  attach, and deterministic unit filter tests with an injected clock plus a
  golden fixture fixed-clock test;
- branch attribution: real-git branch-switch session with per-entry attribution
  and trailer hash match, real-git `git branch -m` rename fixture (entries
  before/between/after the two rename reflog lines), real-git `checkout
  --orphan` fixtures (direct-from-main, after another branch, leaving an unborn
  orphan) proving pre-orphan intervals are unknown/prior-branch and never the
  orphan branch, real-git hex-named branch (`cafe`) attribution, detached HEAD
  / missing / expired-or-trimmed reflog resolving to unknown, linked worktree
  using its own reflog (never the main reflog), spanning-switch warning once in
  post-commit, legacy 0.1 pending upgrade, reflog parsing/conservative-state/
  warning unit coverage (including rename transitions, orphan-start boundaries,
  rebase abort/quit/finish returns, and `@`/hex/`refs/heads` branch-name
  descriptors), and review-table Branch column/JSON plus legacy no-column
  checks;
- pre-push is an offline safe no-op (normal, --dry-run and rejected pushes
  leave every remote ref unchanged; legacy shim compatibility, retired guard
  env ignored); explicit `promptpacket publish` preview/--push and explicit
  `backfill --push` through the shared safe publication path: preview no
  writes/states/bounded metadata and local notes untouched even with `init`'s
  forced fetch refspec, two-clone concurrent writers both notes land via
  reconciliation, retry-after-collision (first push genuinely rejected then
  retried/reconciled without loss), same-commit two-author notes preserved and
  readable by logschema/`extract`/`history`/`review-table`, never force-push
  (old remote head ancestor of new; args contain no force/+ /delete), bounded
  retry exhaustion failing non-zero with local notes retained/remote unchanged
  and failed status state, dropped-note verification never reporting success,
  remote-ahead integration without a remote write, pending/failed/synced
  publication status + recovery path in human/JSON/state file, and backfill
  `--push` shared reconciliation/status; existing user-hook chaining;
- commit-path budget (issue #27): `TestCommitPathLatencyReport` and
  `BenchmarkCommitPath` run the small and large-history/guards fixtures through
  the real built binary/hooks with fixture facts and median/mean latency logged
  in CI (reporting benchmark step on Linux and Windows); fixture reflog
  timestamps are spaced deterministically in the past so attribution is
  strictly-later and never same-second flaky; timeout unit tests
  (`DefaultHookTimeout` default 5s, configurable `hookTimeoutSeconds`; phase-seam cancellation returns promptly/exit 0
  with value-free warning, non-git `ReadPendingContext`/
  `NormalizeEntriesWithRulesContext` checkpoints, commit message/spool/note
  safety); `TestRunContextKillsStuckGitChild` directly kills a real stuck fake
  git child; no-network proof (`GIT_TRACE` + unreachable remotes/missing org
  cache + synthetic key redaction) and AST import/call/literal audit over the
  commit-path internal closure and CLI `runHook`; hook-time capture E2E tests
  (`internal/cli/capture_e2e_test.go`: OpenCode fixture through installed hooks
  to note/extract/review-table/doctor, no-new-prompts commit leaves spool and
  watermark unchanged, incremental append captures only new prompts;
  two-sibling-repo multi-root workspace targeting with no cross-repo leak),
  plus `internal/capture` provider/redaction/watermark/pending unit tests.

CI's build/vet/test/gofmt/cross-compile matrix runs these on Linux and Windows,
plus the commit-path latency benchmark reporting step in `ci.yml` (no tight
wall-clock failure; numbers are reported for regression visibility).
