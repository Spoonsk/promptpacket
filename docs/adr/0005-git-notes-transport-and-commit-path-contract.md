# ADR 0005: Git-notes transport and commit-path contract

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2027-01-01); amended (2027-01-01); amended (2027-01-02)

## Context

Prompt logs have to travel with the commits they produced without changing
commit hashes or requiring a server. A log has to survive rewrites, worktrees,
clones and PR review, and a commit must never be blocked by capture, redaction
or note attachment. The implementation lives in `internal/transport` and
`internal/setup`; the shipped mechanics, verified edge cases and limitations
are detailed in [transport.md](../transport.md) and
[architecture.md](../architecture.md) §3.

The original issue #5 transport design (2026-12-25) chose git notes. Issue #25
added branch attribution, issue #26 audited log pollution, issue #27 added the
commit-path budget/timeout/no-network contract, and issue #28 wired behavior
settings. Issue #31 decided retention (ADR 0010).

## Decision

### Storage and attachment model

- Prompt logs live in **git notes** under `refs/notes/promptpacket`, not
  shadow refs (shadow refs are revisited only if notes-ref push conflicts prove
  real in practice). One note per commit matches Git's model and keeps v1 small.
- A note is a JSON container `{"entries":[...]}` per ADR 0004. The commit
  message stays clean: a `PromptPacket-*` trailer block carries identifiers
  only (`PromptPacket-Log`, `-Count`, `-Hash`, `-Session`, `-Model`). The hash
  matches the exact note-body bytes and lets readers detect a missing
  `commit-msg` hook or mismatch.
- Pending input is a per-worktree spool
  (`<git-dir>/promptpacket/pending.json`), already redacted by capture and
  defensively validated/re-redacted on attach. Note attach has a single commit
  point: the spool is consumed only after successful note write. Worktrees
  share the repo's notes ref.
- `init` wires per-clone configuration: forced fetch refspec
  `+refs/notes/promptpacket:refs/notes/promptpacket`,
  `notes.rewriteRef refs/notes/promptpacket`, and
  `notes.rewriteMode concatenate`. Notes are pushed/fetched explicitly because
  git notes do not travel by default. Manual setup commands in the README
  remain equivalent.

### Hooks are warn-only, chained and split honestly

- A real `post-commit` hook runs after the commit object exists and cannot add a
  trailer without rewriting the commit (hash change and hook recursion).
  Therefore:
  - `commit-msg` (chosen over `prepare-commit-msg` because it sees the final
    edited message) appends/replaces the trailer block via
    `git interpret-trailers` before the commit object is created;
  - `post-commit` recomputes the same filtering/attribution/note container,
    attaches the note on `HEAD`, drains the spool after success, and prints
    value-free terminal warnings;
  - `pre-push` pushes the notes ref to the remote, recursion-guarded.
- All hooks are **warn-only**: installed shims always exit 0, failures warn and
  attach nothing, and a commit or push is never blocked. Existing user hooks
  are preserved and chained (their non-zero status is discarded by the shim);
  init re-runs recognize and update only managed shims.
- Invalid pending entries or a redaction failure attach nothing (never raw)
  and warn value-free; invalid entries leave the spool for the author to fix
  rather than crashing or blocking the commit.

### Rewrites, squashes, merges and accepted limitations

- Native note rewriting copies notes on amend/rebase and local squash
  (`notes.rewriteMode concatenate`), including concatenation of multiple notes
  landing on one commit; readers dedupe entries.
- Merge commits and automatic cherry-pick/revert/rebase-pick commits skip
  pending attach, warn count-only/value-free, and keep the spool for the next
  ordinary commit. This includes a `git commit` that resolves a merge conflict:
  it is still a multi-parent merge commit and is skipped. Manual
  conflict-resolution `git commit`s during cherry-pick/revert/rebase instead
  attach normally. (`git merge --squash` is an ordinary commit; amending a merge
  commit with new pending entries attaches normally; server-side squash merge
  leaves no note on the merge commit — accepted v1, prompts remain in the PR.)
- Cherry-pick/revert note copying is Git-version/config dependent; no custom
  wiring is added in v1 and this is an accepted open limitation. `pre-push` can
  push notes before the branch is accepted and `git push --dry-run` can still
  update remote notes (documented; `PROMPTPACKET_PRE_PUSH_ACTIVE=1`
  suppresses the helper); these are accepted warn-only side effects.
- Branch deletion is safe (notes live on the notes ref) and worktrees share
  notes.

### Log pollution guards and branch attribution

- The issue #26 audit classifies ten pollution vectors in
  [architecture.md](../architecture.md); the attach window is a time window,
  not a relevance filter. Transport guards are warn-only, value-free (no prompt
  text or secrets; count/setting/source-id labels only) and local-only (one
  bounded `git config --local --get-all` read on the hook path; no network, no
  history scan). Commit hooks share the same filters/attribution so the
  trailer hash matches the note body.
- Guards include: local per-clone exclusion
  `git config --local --add promptpacket.excludeConversation <source>/<id>`
  (skips and intentionally drops matching entries, warns count/source-id,
  drains spool; privacy rules in ADR 0008); stale attach window
  (`attachStaleWindowDays`, default 30 days); default exclusion of
  `promptOrigin: "orchestrator"` entries; future-skew timestamps warned
  count-only and resolved to explicit `branchBasis: "unknown"`; merge/
  cherry-pick/revert/rebase-pick attach skips; per-worktree spool isolation;
  attach/extract triple dedupe. Accepted residuals and capture obligations
  (multi-root session targeting, capture-time opt-out, resume dedupe, one
  capture path per conversation, D11 non-human exclusions, optional author,
  incremental watermark) are recorded in [transport.md](../transport.md) and
  remain capture-slice work.
- **Branch attribution D13:** both commit hooks correlate each unattributed
  entry's timestamp against **this worktree's HEAD reflog only**; never another
  worktree/main reflog, never a history walk, never a guess. Detached,
  ambiguous, unestablished, orphan, missing/expired/malformed, out-of-order,
  same-second or skew transitions resolve to explicit `branchBasis: "unknown"`.
  Branch renames confirm old→new; orphan switches stay ambiguous. `post-commit`
  ignores the new commit's own reflog event (and reproduces the pre-commit
  unborn view for an orphan initial commit) so both hooks produce identical
  bytes/hash. Off-branch or spanning-switch entries attach with one value-free
  warn-only banner; splitting/holding/dropping is not implemented yet. Capture-
  time stamping (`branchBasis: "capture"`) is deferred capture work.

### Commit-path performance, timeout and no-network contract

- Commit-path work (both commit hooks, including capture sync implemented in
  the 2026-12-28 issue #50 amendment below,
  redaction, attribution and pollution guards) targets **~500ms typical**. A
  slow hook must degrade to "no new trailer/note attached" and exit 0, never to
  a visibly stalled commit.
- Hard internal timeout per hook from the effective `hookTimeoutSeconds`
  setting (built-in default 5s, range 1..300, layered per ADR 0007); timeout
  cancels child git processes, warns value-free naming the configured timeout,
  leaves the commit message byte-identical (trailer is computed in memory and
  written once) and preserves the spool before the commit point. A bootstrap
  common-git-dir lookup is bounded before the effective timeout is known;
  documented edge limitations stay in [transport.md](../transport.md).
- **No network calls on the commit path.** Commit hooks use only local git
  commands and file reads; org rules and org policy are served from per-clone
  caches refreshed only by `init`. Call sites are enumerated and proven by a
  runtime unreachable-remote test plus a source AST audit; `pre-push` is network
  by design and excluded.
- A real commit-path benchmark fixture (small and large synthetic long-lived
  workspace/history with all guards active) runs and reports latency in CI on
  Linux and Windows; no tight wall-clock failure threshold is enforced in CI.
  Real Windows work-machine latency measurement remains open (#27).
- Incremental capture obligation: capture must keep a per-clone uncommitted
  watermark of captured session entries and read only new appended data; a
  commit with no new prompts must not rescan history or workspace. Advance the
  watermark only after redacted entries are durably written to the per-worktree
  spool; triple dedupe absorbs the at-least-once crash window. This is
  implemented by the 2026-12-28 issue #50 amendment below.

## Consequences

- Logs travel with commits and clones through a native git mechanism; no
  daemon or server-side install is required and review can read the log
  directly.
- Rewrites/squashes preserve notes where Git supports it; server-side squash
  and cherry-pick note copying remain accepted v1 limitations.
- Warnings are value-free and hooks never break developer workflows; missing or
  skipped logs are diagnosed by `doctor` (ADR 0013).
- Some pollution vectors have accepted residuals; the capture obligations
  previously deferred are implemented by the #50 amendment.
- Commit-path latency is budgeted, bounded and audited offline; the capture
  watermark is implemented by the #50 amendment and real work-machine latency
  measurement remains open (#27).
- (2027-01-01, issue #92) Notes publication is never implicit on branch push:
  normal, `--dry-run` and later-rejected pushes leave every remote ref unchanged
  and an explicit, previewable `promptpacket publish --push` (or explicit
  `backfill --push`) is required to publish `refs/notes/promptpacket`.
- (2027-01-01, issue #93) Explicit publication is a shared safe
  reconciliation path (`promptpacket publish --push` and
  `promptpacket backfill --push`): it fetches remote notes into a temporary
  internal ref, merges both authors' notes without dropping either, pushes
  non-force with bounded retry, never force-pushes the notes ref, and surfaces
  an accurate synced/pending/failed publication status with a recovery path; a
  dropped or unverified note never presents as success.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: git-notes transport
  decision 2026-12-25 (issue #4 comment / commit `2a24fca`, issue #5, PR #19);
  branch attribution D13 2026-12-27 (issue #25, PR #33); pollution audit and
  maintainer decisions 2026-12-27 (issue #26, PR #34); commit-path budget/timeout/
  no-network 2026-12-27 (issue #27, PR #35); layered settings 2026-12-28
  (issue #28, PR #37); retention 2026-12-28 (issue #31, PR #42).
- Evidence: issues #4, #5, #25, #26, #27, #28, #31; PRs #19, #33, #34, #35,
  #37, #42; [transport.md](../transport.md),
  [architecture.md](../architecture.md) §3 and pollution table.
- Related: [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0010](0010-notes-retention-keep-forever-default.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md).

## Amendments

### 2026-12-28 — issue #50 hook-time capture integration

- **Capture hook phase:** capture runs in `commit-msg` before the pending
  spool is read (so captured entries get the same trailer hash and note body);
  `post-commit` never captures, preserving cross-hook consistency and avoiding
  duplicate capture. Capture makes no network calls, starts no daemon/watch and
  honors the same hard commit-path timeout/cancellation checkpoints.
- **Per-clone watermark and durable pending write:** the uncommitted watermark
  lives at `<common-git-dir>/promptpacket/capture-watermark.json` beside the
  org caches and stores only per-`(source, id)` cursor/scan metadata (no prompt
  text). New redacted entries are validated and atomically merged into
  `<git-dir>/promptpacket/pending.json` (temp+fsync+rename, preserving existing
  entries, deduped by triple); the watermark advances only after that durable
  pending write whenever new entries are written (see the 2026-12-29
  state-only persistence amendment below for zero-entry provider state/cursor
  updates). A failed/invalid existing spool leaves the spool untouched and
  the watermark unadvanced; an at-least-once crash window is absorbed by
  transport triple dedupe. A commit with no new prompts leaves the pending
  spool untouched and does not rescan session history; as amended 2026-12-29
  it persists changed provider identity/cursor state only, without a pending
  write, and otherwise leaves the watermark untouched.
- **Multi-repo targeting:** prompts are attributed from affected-file evidence
  (path hints/write-edit/shell paths); in multi-root/ancestor workspaces a
  prompt with no in-repo evidence is skipped, never leaked across sibling repos;
  both-repo prompts are emitted by each repo's own hook with repo-relative
  `filesChanged`.
- **Missing visibility:** configured override failures and Remote-SSH/dev
  container storage invisibility warn loudly as missing logs; capture failures
  are warn-only and never store raw/partial-unredacted entries.
- **Timeout/evidence honesty:** capture timeout cancellation is cooperative at
  provider/entry checkpoints plus SQLite query contexts with a 1s busy timeout;
  local file reads are size-bounded and Windows UNC/device paths are rejected
  before filesystem access. A blocking local read/SQLite operation is not
  preempted mid-syscall, so the commit-path timeout is a bounded cooperative
  guard, not a real-time preemption claim. The commit-path benchmark/test
  fixture now wires real synthetic OpenCode SQLite and Copilot workspaceStorage
  fixtures through explicit isolated discovery (`OPENCODE_DB` + local
  `promptpacket.copilotideUserDataDir`), pre-seeds a watermark for the large
  history and captures only new appended prompts on warmup; steady commits skip
  unchanged providers. `internal/capture` tests prove cancellation, fail-closed
  redaction, read-only OpenCode DB access and bounded reads.
- Evidence: issue #50; `internal/capture`, `internal/transport/hooks.go`,
  `internal/cli/commitpath_fixture_test.go`,
  `internal/cli/capture_e2e_test.go`;
  [transport.md](../transport.md#commit-path-performance-budget-issue-27);
  [transport.md](../transport.md#hard-internal-commit-path-timeout).

### 2026-12-29 — provider state-only watermark updates without pending writes

- **No-new-entries persistence (issue #62 / PR #71 review finding):** when a capture sync
  produces zero new redacted entries, provider identity and per-conversation
  cursor state updates are now persisted to the per-clone watermark when they
  actually changed from the loaded watermark; an unchanged provider set leaves
  the watermark file byte-identical (and `DryRun` never writes). This partially
  supersedes the 2026-12-28 statements above that "the watermark advances only
  after that durable pending write" and "a commit with no new prompts leaves
  both spool and watermark untouched": the pending-write-before-watermark
  ordering still holds whenever new redacted entries are written (nothing
  attaches without its entry), while a state-only cursor/file-identity update
  has no entries to attach and therefore no pending-write ordering hazard.
  Pending spool bytes are not read or written on the no-new-entries path.
  Example: a Claude Code transcript appended with assistant/tool records only
  persists its new file stamp/captured-id cursor so the next commit skips
  parsing instead of rescanning up to the 64 MiB file until the next human
  prompt. In dry-run and unchanged syncs the watermark still stays untouched.
- Evidence: `internal/capture/capture.go` (`captureStateChanged`), Claude Code
  append-only persistence tests; [transport.md](../transport.md#capture-time-obligations-implemented-in-issue-50);
  [architecture.md](../architecture.md);
  [configuration.md](../configuration.md#security-floor-and-fixed-constants).

### 2026-12-29 — issue #51 opt-in orchestrator include in both hook filters

- Default exclusion of `promptOrigin: "orchestrator"` entries is unchanged
  (count/source-id warning, skip and drop). When the effective ADR 0016 opt-in
  matcher is active (`orchestratorPromptCapture=true` plus at least one committed
  or local rule), both `commit-msg` and `post-commit` pass the same include flag
  to the pollution filter so opted-in orchestrator entries survive and attach
  with a matching trailer hash; no orchestrator exclusion warning is emitted for
  attached entries. Capture is the matching enforcement point; transport trusts
  that provenance and does not re-match title/agent fields (not stored on
  entries). Both hooks build the matcher identically from the layered setting,
  committed `orchestratorCaptureRules` and the local per-clone
  `promptpacket.captureOrchestratorSession` `<source>/<id>` key (malformed/empty
  values warn value-free naming the key only and are ignored; read errors fail
  open to no local rules). No network, no history scan beyond the existing local
  config reads.
- Evidence: issue #51; [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md);
  `internal/transport/filters.go`, `internal/transport/hooks.go`,
  `internal/orchestrator`; [transport.md](../transport.md#orchestrator-default-exclusion-vector-8).

### 2027-01-01 — issue #92 no implicit pre-push remote writes; explicit previewable publication

- **Pre-push performs no implicit remote writes, ever.** `HookPrePush` no
  longer runs a nested `git push`, makes no network call and never mutates any
  remote ref: normal branch pushes, `git push --dry-run` and later-rejected
  branch pushes all leave every remote ref (including
  `refs/notes/promptpacket`) unchanged. This supersedes the decision bullets
  above stating that `pre-push` pushes the notes ref and the
  `PROMPTPACKET_PRE_PUSH_ACTIVE` recursion guard (retired and ignored if set).
- **Superseded accepted limitation/tradeoff:** the documented dry-run remote
  notes writes and rejected-push notes writes (and the guard-env workaround)
  are no longer possible because the hook performs no remote write at all. The
  managed `pre-push` shim is kept installed/repaired/removed for hook-chaining
  and upgrade compatibility (ADR 0013 2027-01-01 amendment); a legacy shim
  invoking `promptpacket hook pre-push` becomes a silent safe success no-op.
- **Explicit stand-alone publication path:** `promptpacket publish` is the
  deliberate previewable notes publication command. Preview is the default
  (`--dry-run` an explicit synonym): it makes no remote write, no local
  `refs/notes/promptpacket` mutation and no worktree/index change, determines
  remote state read-only (`git ls-remote <remote> refs/notes/promptpacket`), and
  reports pending notes deterministically and bounded (target commit SHAs,
  note size bytes, parsed entry count bounded to 64 KiB read per note blob,
  remainder count; value-free, never note bodies or remote URLs). Network
  commands are bounded by internal timeouts (`ls-remote` 30s, push 2m). It
  reports remote-ahead/diverged states honestly and never claims local is a
  superset; full reconciliation is future work.
- **`promptpacket publish --push`** (and explicit `promptpacket backfill
  --push`, which shares the same non-force push helper) performs the explicit,
  user-initiated, **non-force** push of `refs/notes/promptpacket` to a configured
  remote: never `--force`, never a `+` refspec, never delete. Failures exit
  non-zero with value-free diagnostics and a clear recovery hint and never
  present as success; when the preview status is `no-notes`, `no-local-notes`
  or `synced`, `--push` is a safe success no-op, while `remote-ahead` and
  `diverged` (which report `pending: false`) still attempt the non-force push and
  fail non-zero with the remote unchanged. `backfill --push`
  does not depend on the pre-push hook.
- **Commit-path contract:** commit hooks stay network-free; `pre-push` is also
  offline (no network call, no remote writes) and is not a commit-path hook.
  The source AST audit now forbids `push` and `ls-remote` literals across the
  commit-path closure (`internal/transport` and its transitive internal
  imports); explicit publication lives in `internal/publish` (and
  `internal/backfill`), outside that closure.
- Evidence: issue #92; [transport.md](../transport.md) (offline pre-push hook
  and explicit publication sections); `internal/publish`,
  `internal/transport/hooks.go`, `internal/backfill/backfill.go`, `internal/cli`
  (`publish` command); `internal/transport/commitpath_audit_test.go`;
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md) 2027-01-01
  amendment; [ADR 0013](0013-init-and-doctor-trust-boundaries.md) 2027-01-01
  amendment.

### 2027-01-01 — issue #93 safe notes reconciliation, bounded retry and publication status

- **Shared safe publication path.** Explicit notes publication lives in one
  shared implementation in `internal/publish` used by both
  `promptpacket publish --push` and `promptpacket backfill --push`; backfill
  keeps its existing JSON/exit semantics plus additive publication status
  fields and a hard non-zero failure with failed status in JSON/output.
- **Safe remote fetch, never over local notes.** Publication inspects the
  remote with read-only `git ls-remote`, fetches `refs/notes/promptpacket` into
  a fresh temporary internal ref (`refs/promptpacket/publish-remote-*`) and
  deletes that ref afterwards. The fetch clears configured refspec mapping
  (`--refmap=`) and never writes `FETCH_HEAD`, so `init`'s forced remote fetch
  refspec (`+refs/notes/promptpacket:refs/notes/promptpacket`) can never
  overwrite or discard local unpushed notes. Stale internal temp refs under the
  exact temp prefix left by an interrupted run are swept on later runs (never
  user refs or note refs). Local `refs/notes/promptpacket` is
  only ever updated atomically (compare-and-swap against the observed local
  head) to a reconciled commit that includes both local and remote notes; a
  concurrent local attach is never overwritten.
- **Reconciliation preserves both authors' notes.** When local and remote notes
  trees differ, the merged tree keeps every local-only note, every remote-only
  note and (for a commit annotated by both authors) BOTH payloads. Different
  payloads for the same target commit are merged into a valid container stream
  by deterministic exact-container union (deduplicated and sorted by content,
  separating containers like native git-notes concatenation); non-container
  notes fall back to a deterministic blank-line concatenation preserving both
  bodies verbatim. Notes are keyed by target commit so mixed flat/fanout
  notes-tree layouts for the same target merge as one note (deterministic
  existing-path choice) instead of creating duplicate entries. No note entry is
  deleted by reconciliation (conservative union), and every reader (`extract`,
  `history`, `review-table`, backfill) parses the merged note; same-commit
  two-author entries are all readable. Merged commits record the reconciled
  histories as parents; a pure fast-forward keeps the existing local/remote
  commit object.
- **Never force-push the notes ref; bounded retry.** The push uses one
  centralized non-force invocation
  (`git push --no-verify <remote> refs/notes/promptpacket:refs/notes/promptpacket`):
  never `--force`, never a `+` refspec, never delete, never lease bypass. If a
  push is rejected because the remote advanced after our fetch (or any push
  fails), the attempt is retried after refetching and re-merging, bounded to 3
  total attempts. Each push is verified against the remote notes head
  (`ls-remote` equals the pushed merged commit) and the current local notes
  head (still equal to the pushed commit; newest local notes are not silently
  left behind). On exhaustion the command exits non-zero with a value-free
  error naming the precise failure cause (rejected non-force push, failed
  post-push verification, local notes head advancing during publication, or
  pre-push failure), the failed status and the exact recovery command
  (`promptpacket publish --push --remote <name>`), keeps the local merged notes
  (local and remote notes retained), leaves the remote at its last valid state
  (or explicitly unverified when verification failed) and never reports
  success/synced. Success is recorded only after the post-push verification
  confirms the remote notes ref contains the local notes head content.
- **Visible publication status model.** Results carry a detailed `status`
  (preview: `no-notes`, `no-local-notes`, `synced`, `pending`, `remote-ahead`,
  `diverged`; push: `published`, `synced`, `failed`) plus
  `publicationStatus` (`synced` | `pending` | `failed`), a `synced` boolean,
  recovery command, and last-failure record (value-free error, attempt count,
  timestamp, recovery). The per-clone uncommitted state file
  `<common-git-dir>/promptpacket/publish-status.json` (schema
  `promptpacket-publish-status/0.1`, atomic best-effort write) records per
  remote: remote name, notes ref, status, OIDs, attempts, timestamps and
  value-free last error/recovery; it never stores prompt text, note bodies,
  secrets or remote URLs. Live local-vs-remote state takes precedence when a
  stale failure no longer applies; preview reads a recorded failure and shows
  the failed state plus recovery path without writing state. Pending previews
  report local-only notes to publish (`pendingNotes`/`pendingCommits`) and notes
  that will be merged from remote (`mergeFromRemoteNotes`,
  `mergeFromRemoteNoteCount`, `reconcile`), bounded deterministically at 20 per
  list with 64 KiB note-entry read bound and remainder counts.
- **Preview stays read-only.** Preview never writes any remote ref, never
  mutates local `refs/notes/promptpacket`, and never changes the worktree or
  index. When the remote notes head object is not already present locally (for
  an accurate merge preview) it fetches objects into a temporary internal ref
  with `--refmap=` and removes that ref before returning, leaving no local
  ref/FETCH_HEAD/worktree change (stale internal temp refs from interrupted
  runs are swept; only the internal temp prefix is touched). This supersedes the issue #92 statements that
  `remote-ahead`/`diverged` previews have no reconciliation and that `--push`
  fails on those states: `--push` now fetches/reconciles (remote-ahead or
  no-local-notes integrates remote notes into local without a remote write;
  diverged/conflicting histories publish the merged commit non-force).
- **Commit-path contract unchanged.** All fetch/reconcile/status code lives in
  `internal/publish` and `internal/backfill`, outside the commit-path closure;
  `commit-msg`/`post-commit` remain local-only and `pre-push` remains an offline
  no-op. Networked commands remain bounded (ls-remote 30s, fetch/push 2m).
- Evidence: issue #93; `internal/publish` (`publish.go`, `reconcile.go`,
  `status.go`, real-git E2E tests incl. two-clone concurrent writers,
  retry-after-collision, same-commit two-author readability, never-force and
  verification/drop checks), `internal/backfill` (`backfill.go` shared path and
  tests), `internal/cli` (`publish`/`backfill` output and E2E tests);
  [transport.md](../transport.md#explicit-notes-publication-promptpacket-publish),
  [backfill.md](../backfill.md), [configuration.md](../configuration.md),
  [architecture.md](../architecture.md); [ADR 0004](0004-prompt-log-schema-and-versioning.md)
  2027-01-01 amendment; [ADR 0008](0008-privacy-visibility-and-network-boundary.md)
  2027-01-01 amendment.

### 2027-01-02 — issue #105 withhold evidence when required privacy layers are unavailable

- **Commit-path withholding (commit succeeds).** After the existing start step
  (phase/budget/timeout seams preserved), both `commit-msg` and `post-commit`
  evaluate the shared required-privacy predicate
  (`config.Effective.PrivacyLayerUnavailable(rulelayers.Loaded)`: a configured
  repo/org redaction layer could not be loaded/verified, or a configured
  orgPolicy pointer is not in force). When unavailable they print one clear
  value-free warning (`promptpacket: warning: prompt log withheld: configured
  repository/org privacy layer is not in force; no prompt log entry, trailer or
  note written, commit succeeds, pending spool retained; restore connectivity
  and re-pull policy/rules with promptpacket init, then use promptpacket
  backfill for missed commits`) and return nil/exit 0. `commit-msg` writes no
  capture/spool entry and no trailer; `post-commit` writes/replaces no note and
  does not drain the existing pending spool; the spool stays intact for later
  recovery. No network call, no implicit remote write, no change to hook
  timeout/merge/automated-sequence/filter semantics.
- **Explicit capture/backfill refusal.** `promptpacket capture` and
  `promptpacket backfill` fail non-zero (exit 1) with a value-free error and
  recovery guidance before writing a pending spool, advancing the capture
  watermark, attaching local notes or writing remotely; preview/read-only
  `publish` preview remains unchanged.
- **Publication gate.** The shared publication path gates `publish --push`
  (and `backfill --push` through the explicit backfill refusal) before any temp
  ref creation, local notes reconciliation or remote write: it returns failed
  `status`/`publicationStatus` with value-free error and `recovery` guidance
  (restore connectivity and re-pull policy/rules with `promptpacket init`,
  inspect `promptpacket config`/`doctor`, then retry publication), leaving
  every remote ref and the local notes ref unchanged and leaving no temp refs.
  Preview stays read-only and unaffected; in-force publication status/reconcile
  behavior is unchanged.
- Evidence: issue #105; [transport.md](../transport.md); `internal/transport`,
  `internal/cli`, `internal/publish` tests; [ADR 0003](0003-redaction-security-model-and-immutable-floor.md)
  2027-01-02 amendment; [ADR 0007](0007-layered-configuration-and-org-policy.md)
  2027-01-02 amendment; [ADR 0008](0008-privacy-visibility-and-network-boundary.md)
  2027-01-02 amendment.
