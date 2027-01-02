# PromptPacket — Architecture & Implementation Strategy

*Status: design settled enough to build a v1 proof of concept. Human-driven work review is the primary use case; the agent-orchestrated use case extends it later.*

## The idea in one paragraph

Capture every prompt a human types into a coding agent, redact anything sensitive before it is stored, attach the resulting log to the commits it produced so it travels with the code, surface it on the pull request, and review it — prompt and model first — against the acceptance criteria for the work. The review never blocks a PR and never replaces code review. It is a triage gate: does this warrant a follow-up code review, or a suggestion to rework? The point is coaching and signal — did the person give the agent the context it needed, point it at the right systems, and pick an appropriate model?

## Design principles

- **Human work first.** Build for reviewing human prompts at work. The agent-orchestrated home use case reuses the same machinery, treating the orchestrator as the "human" when it prompts subagents.
- **Security beats detail.** The raw prompt is never stored. Only the redacted prompt exists. Losing some prompt detail is fine; leaking a credential into a repo is not.
- **Deterministic where possible.** Capture, redaction, transport, and extraction are scripts and hooks, not agent judgment. The agent only does the review itself.
- **Transport travels with commits; presentation is optional.** The log lives in git, attached to commits. Rendering it into a PR is a presentation layer that can differ per platform — or be skipped entirely, since the review skill can read the log directly.
- **Advisory, trust-based.** Authors can edit their own log (useful for self-redaction; you can't fake knowledge the review would catch). No tamper-proofing machinery in v1.
- **No telemetry; network only for the forge/remote you use.** No analytics, crash reporting or phone-home. The binary's network call sites are the `init` forge visibility check (`internal/setup/visibility.go`) and `doctor`'s read-only forge visibility check (same API, no acknowledgment writes), `init`'s pinned org-rules `git fetch` (`internal/rulelayers/org.go`, `FetchOrgRules`/`FetchOrgRulesWithTimeout`), `init`'s pinned org-policy `git fetch` (`internal/rulelayers/org.go`, `FetchOrgPolicyWithTimeout`) when configured, the explicit `promptpacket publish` notes publication (`internal/publish`: read-only `git ls-remote` preview plus a temp-internal-ref object fetch with cleared refspec `--refmap=` when the remote notes head is not local for accurate merge preview, and explicit non-force `--push` with temp-ref fetch/reconciliation/bounded retry/post-push verification), and the explicit `promptpacket backfill --push` notes push (`internal/backfill/backfill.go`, routed through the same shared publication path); the `pre-push` hook performs no network call and no remote writes; `commit-msg`/`post-commit` commit hooks, `publish` preview (no remote writes; no persistent local ref/worktree change), `backfill` without `--push`, `doctor` (local checks, no org fetch), `uninstall` (local file/config/hook removal only; no network, `--delete-notes` deletes only the local ref), redaction and extraction run locally with no network calls beyond doctor's bounded visibility query (org rules and org policy are served from the per-clone caches and refresh stays in `init`; issue #27). Example pipelines and canary tooling call forge APIs only when run. The npm and
pip thin wrappers additionally download their verified release binary from
GitHub Releases on first use (see [release-process.md](release-process.md)).

## Architecture decision records

Durable, expensive-to-reverse decisions are recorded in [`docs/adr/`](adr/README.md):
0001 single static binary + thin wrappers; 0002 capture integration; 0003
redaction security model; 0004 prompt-log schema and versioning; 0005
git-notes transport and commit-path contract; 0006 advisory review and
skill/pipeline split; 0007 layered configuration and org policy; 0008 privacy,
visibility and network boundary; 0009 product versioning and release process;
0010 notes retention; 0011 strict parsing and value-free diagnostics; 0012
testing and canary strategy; 0013 init and doctor trust boundaries; 0014
PromptPacket product identity and rename; 0015 Copilot CLI session-store
capture and backfill; 0016 opt-in direct-child orchestrator prompt capture.
Topic sections below link the relevant ADR and retain the
detailed mechanics.
[`docs/adr/README.md`](adr/README.md) lists triggers for when a change must add
or amend an ADR in the same PR.

## Architecture

### 1. Capture (one integration, one schema)

Two environments to support, but if one borrowed capture layer covers both, capture is **one integration** with small per-harness field mappers — not two adapters (2026-12-25). Capture sits behind an internal interface so swapping the borrowed layer (or parsing ourselves) later is one replacement. Two adapters only earn their keep if a harness's captured output drops needed fields badly enough to require own parsing for that leg.

- **VS Code / GitHub Copilot**, with Azure DevOps as a hosting/PR platform.
- **OpenCode.**
- **Claude Code** (third built-in `claudecode` provider, implemented issue #62;
  real-world transcripts have not yet been validated on a live install — see
  [capture-evaluation.md](capture-evaluation.md) §16).

The integration reads each harness's local session data (through the
`capture.Provider` interface and built-in providers adapted from the pinned
SpecStory subset; adapted code lives in `internal/capture`, attribution in
`internal/capture/specstory/NOTICE.md`) and normalizes it into one shared
schema. Existing open-source capture tools
(Entire, SpecStory) already solve much of the capture half and both redact
secrets by default; SpecStory's open CLI covers OpenCode and, via its
`copilotide` provider, VS Code Copilot session files directly, and lists native
Windows — it was the leading borrow candidate evaluated for issue #3:
hook-time sync reliability, structured-field preservation, sidecar-vs-library
bundling, Windows behavior verified, dev-container topology (below), and
reasoning-field cost. Upstream contributions for extra metrics are explicitly
*not* a v1 dependency (see Back pocket). The evaluation and the issue #50
field-check results are written up in [capture-evaluation.md](capture-evaluation.md);
the decision is recorded in [ADR 0002](adr/0002-capture-integration.md)
(**Accepted 2026-12-26**, amended 2026-12-28 and 2026-12-29). The Claude Code
`claudecode` provider (issue #62) is a narrow own JSONL reader/mapper in
`internal/capture` behind the same interface (ADR 0002's standing per-harness
fallback), not vendored SpecStory code; it reads Claude Code session JSONL
read-only with bounded local reads and the same fail-loud parse-change
posture.

Capture runs at `commit-msg` hook time before the pending spool is read:
`opencode` reads OpenCode 2.x SQLite read-only (`session_v2`,
`session_message`, and `session_part` when present), `copilot` reads VS Code
`workspaceStorage/<id>/chatSessions` JSON/JSONL (with a documented local
`promptpacket.copilotideUserDataDir` override for Remote-SSH/dev-container
mounts) and the Copilot CLI SQLite session store
`~/.copilot/session-store.db` used by newer VS Code agent-host sessions, plus
the sibling `session-state/<session-id>/events.jsonl` for decoded
`assistant.message.reasoningText` (optional reasoning tail; never
`turns.assistant_response`; `promptpacket.copilotcliUserDataDir` override; see
[backfill.md](backfill.md) and [ADR 0015](adr/0015-copilot-cli-session-store-and-backfill.md)).
`claudecode` reads Claude Code JSONL session transcripts directly under its
config directory's `projects/<project>/<session>.jsonl` (`~/.claude/projects`
by default, or `CLAUDE_CONFIG_DIR`, with a local per-clone
`promptpacket.claudecodeUserDataDir` override for Remote-SSH/dev-container
mounts; see [configuration.md](configuration.md) and the
[ADR 0002](adr/0002-capture-integration.md#amendments) (2026-12-29 amendment).
For commits that missed capture, `promptpacket backfill` reconstructs redacted
notes from local sessions without rewriting history (notes only; see
[backfill.md](backfill.md)). Human prompts are captured by default; system/generated/synthetic/
compaction/warmup/shell records, tool results, and child/orchestrator sessions are classified
and excluded (Claude Code sidechain/subagent records are orchestrator-classified and
excluded; nested `subagents/` transcripts are not read). Opt-in orchestrator
capture (issue #51, [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md))
adds one committed matcher list (`orchestratorCaptureRules`,
`source`/`sessionId`/`title`/`agent` glob/`matchAll`) gated by the layered
`orchestratorPromptCapture` setting (default false; org policy can force off)
plus a local per-clone exact-session key; it reads OpenCode **direct child
sessions only** (grandchildren never selected), emits matched prompts as linked
`promptOrigin: "orchestrator"` entries with existing `conversation.parentId`
fields, and keeps the same capture-time redaction/never-store-raw rules.
Multi-repo workspaces attribute each prompt from affected-file
evidence and never leak a prompt across sibling repos. Prompts and the retained
reasoning suffix are redacted with our engine before any pending write, mapped
to `promptpacket-log/0.2`, and merged into the per-worktree pending spool;
the per-clone watermark advances only after that durable write when new
entries are written (zero-entry provider identity/cursor state-only updates may
persist when changed, with no pending write; see the ADR 0005 2026-12-29
amendment). Upstream
analytics/cloud/telemetry, CLI markdown output and debug/raw paths are not
vendored. Providers are registered behind an internal `Provider` interface
(`Name`/`Capture`/`Inspect`) with opaque JSON cursor/identity state in the
watermark, so adding or replacing a provider does not change shared
sync/watermark/doctor/CLI logic; Copilot session/workspace reads and Copilot
CLI events reads are byte-bounded, Claude Code session files are byte-bounded
(64 MiB per file, 2,000-file scan cap, symlinks not followed) with a
file-identity cache and per-conversation cursor, OpenCode and Copilot CLI
SQLite queries are
bounded by query context/busy timeout/incremental cursors (and an unchanged
Copilot CLI store is skipped by file identity), and Windows UNC/device paths
are rejected before filesystem access.

**What counts as a prompt:** anything a human types in — initial requests, follow-ups, corrections, retries. Prompts from the same conversation stay grouped together, because the conversational chain is the context: a follow-up like "you used the wrong database" only makes sense after the prompt that pointed at a server and asked the agent to find the database.

**Core schema** (every harness mapping must produce):

- Redacted prompt text
- Model, human-readable name + version (e.g. Sonnet vs Opus, 5.5 vs 5.6)
- Conversation/session grouping and ordering, timestamps

**Incremental capture (issue #27, implemented in issue #50):**
capture keeps a per-clone, uncommitted watermark of what session entries were
already captured (per `(source, conversation.id)` cursor plus opaque
provider-owned scan signature/file identity) under
`<common-git-dir>/promptpacket/capture-watermark.json` and reads only new
session data appended after it. It does not rescan total
chat history or every session file on each commit; a commit with no new
prompts leaves the pending spool untouched and exits quickly. The watermark
advances only after new redacted entries are durably written to the
per-worktree pending spool (transport triple dedupe absorbs an at-least-once
crash window); a zero-entry sync persists only changed provider
identity/cursor state (no pending write; ADR 0005 2026-12-29 amendment) and
leaves an unchanged watermark byte-identical. Capture runs at `commit-msg`
hook time (no daemon/watch, no
network); the commit-path budget benchmark
([transport.md](transport.md#commit-path-performance-budget-issue-27)) wires
real synthetic provider fixtures into capture discovery and covers the hook
path with capture skipping pre-seeded history incrementally. Timeout
cancellation for capture is cooperative at provider/entry checkpoints and
bounded by byte-capped file reads/SQLite busy timeout and query context, not
preemptive mid-syscall; details are in
[transport.md](transport.md#hard-internal-commit-path-timeout).

**Optional fields** (filled in when cheaply exposed; absent otherwise, never blocking): reasoning effort, reasoning tail (capture keeps the last 2,000 characters by default via `reasoningTailLength`, configurable with 0/-1 = whole, redacted like prompts and truncated at a word boundary; render-time Markdown display truncates the stored tail further to per-view display limits, see [review.md](review.md); capture is gated by the layered `reasoningTailCapture` boolean, default true, org policy can force it off so the field is omitted entirely and spooled tails are stripped), per-message model sequence (`messageModels`), files changed, token/context metrics, outcomes. Each log entry also carries its own **schema version** — notes outlive binaries. The schema leaves room for these from day one so adding them later is an extension, not a redesign. Model *availability* doesn't need capturing — in both environments we know exactly which models people can pick, so "used a weak model" is a fair, checkable critique.

### 2. Redaction — before anything is stored

This is the load-bearing security decision, recorded in
[ADR 0003](adr/0003-redaction-security-model-and-immutable-floor.md) (and
security-floor/config bounds in [ADR 0007](adr/0007-layered-configuration-and-org-policy.md)). Prompts routinely contain passwords, API keys, connection strings, and sensitive usernames, and anything written into a repo should be treated as permanent: git notes are mutable at the tip, but old versions persist in history and in every clone. A leaked secret means rotate first, scrub second.

So redaction happens at capture time, before the log is written anywhere:

- **Typed placeholders** preserve the review signal without the value: `[REDACTED:connection-string]` still shows the person knew where the database lives; `[REDACTED:api-key]` still shows they set the agent up to test locally. The reviewer never needs the secret itself.
- **Aggressive, deterministic, no quarantine (2026-12-25):** three tiers, all redact — known formats; context keywords ("the password is…", `PASSWORD=…`, redact the value); entropy-only opaque strings (redact anyway; over-redacting a SHA, UUID, or public certificate costs nothing for review). Entry always attaches, banner warns what was redacted, push never blocks. No confidence thresholds, no held entries. If redaction cannot run at all, warn loudly and attach nothing rather than storing raw.
- **Recall over precision:** a false positive slightly mangles a prompt; a false negative means a credential rotation.
- **Hammered test corpus:** many, many synthetic prompts containing fake secrets in every shape people actually paste them — bare passwords, "the password is…", `.env` dumps, JSON config, curl headers, base64, tool output echoing environment variables — plus near-misses (commit SHAs, UUIDs, example keys) as acceptable-loss cases, not false-positive failures. Every miss found later becomes a permanent corpus case. `promptpacket rules test --corpus` runs org/repo-supplied synthetic cases in the same format against the effective stack for the current repository (built-ins + repo + org cache + valid local debug override), exits non-zero on any secret-bearing must-redact miss (near-miss over-redaction is acceptable-loss only), fails loud when a configured layer is not in force, and keeps output value-free; see [redaction-rules.md](redaction-rules.md).
- **Defense in depth:** capture-time redaction and the transport defensive pass at attach time (implemented), sensitive-information detection as an always-on review check (implemented, ADR 0006), and push-time/server-side scanning as future backstops (not shipped in v1; the pre-push hook performs no remote writes and notes publication is explicit via `promptpacket publish --push` or `backfill --push`). Audit logging records *that* something was redacted and its type - never the value.
- **Custom redaction layers (additive only):** built-in rules always run and cannot be disabled/weakened by config. Declarative JSON rules files add redaction from a committed repo rules file (`.promptpacket-rules.json`), a pinned org rules include in `.promptpacket.json` fetched by `init` into a per-clone common git dir cache, and a local debugging-only `PROMPTPACKET_RULES_FILE` env override. Failures warn loudly (`ORG REDACTION RULES ARE NOT IN FORCE`) and are never silent. Configured required repository/org layers or an org policy that are not in force withhold prompt evidence (issue #105): hooks withhold capture/attachment while the commit still succeeds and the pending spool is retained, explicit capture/backfill refuse, and explicit notes publication refuses with no remote write; optional local debug rules remain advisory. This is a client-side guard: raw notes pushes or older clients can bypass it without server-side policy enforcement. See [redaction-rules.md](redaction-rules.md).

### 3. Transport — the log travels with the commits

Transport and the commit-path contract are recorded in
[ADR 0005](adr/0005-git-notes-transport-and-commit-path-contract.md); retention
in [ADR 0010](adr/0010-notes-retention-keep-forever-default.md); privacy and
pollution exclusions in [ADR 0008](adr/0008-privacy-visibility-and-network-boundary.md).

- A **post-commit hook** (installed per repo) takes the prompt log entries since the author's previous commit on the branch and attaches them to the new commit. The commit message itself stays clean: a trailer carries identifiers (session IDs, model, prompt count, hash), and the full redacted transcript lives in **git notes** (`refs/notes/promptpacket`) alongside the commit. Notes chosen over shadow refs (2026-12-25): one note per commit matches the model, native tooling keeps v1 small; shadow refs only if notes-ref push conflicts prove real.
- **Hook mechanics (implemented for #5, see [transport.md](transport.md)):** a true `post-commit` hook cannot edit the commit message without rewriting the commit (hash change and hook recursion), so the installed `commit-msg` hook writes the identifier trailer before the commit object is created and the `post-commit` hook attaches the note. The `pre-push` hook performs no implicit remote writes (offline safe no-op); notes are published explicitly with `promptpacket publish --push` (preview by default) or explicit `backfill --push`. Hooks are warn-only, never fail a commit or push, and preserve/chains existing user hooks. Pollution filters (issue #26 below) run identically in both commit hooks; merge commits and automatic cherry-pick/revert/rebase-pick commits skip attach with a count-only warning and keep pending entries in the spool for the next ordinary commit. Manual conflict-resolution `git commit`s during cherry-pick/revert/rebase run both hooks and attach normally; a `git commit` resolving a merge conflict is still a multi-parent merge commit and is skipped. Commit hooks make no network calls (org rules and org policy come from per-clone caches) and are bounded by a hard internal timeout per hook from the effective `hookTimeoutSeconds` setting (built-in default 5s; issue #27; overridable at repo/machine/org-policy layers, see [configuration.md](configuration.md)): a stuck hook warns value-free and exits 0 rather than stalling the commit. Timeout enforcement is cooperative between local-read/checkpoint boundaries (capture byte caps, SQLite busy timeout/query context) and child-git kills (blocking local filesystem/SQLite calls finish before cancellation is observed); see [transport.md](transport.md#hard-internal-commit-path-timeout). A real commit-path benchmark fixture (small and large synthetic long-lived workspace/history with all guards active) runs in CI and reports latency ([transport.md](transport.md#commit-path-performance-budget-issue-27)).
- Notes are pushed/fetched explicitly: `init` wires the fetch refspec (forced `+refs/notes/promptpacket:refs/notes/promptpacket`), sets `notes.rewriteRef` and `notes.rewriteMode concatenate` so amend/rebase copy notes to rewritten commits, and keeps an offline managed `pre-push` shim (no remote writes); explicit publication is `promptpacket publish` (preview by default, non-force `--push`) or `promptpacket backfill --push`, both routed through the shared safe publication path: temp-internal-ref remote fetch with cleared refspec (`--refmap=`) so configured forced fetches never discard local notes, reconciliation preserving both authors' notes (same-commit payloads kept as a readable deterministic container stream), non-force push only (never force/delete), bounded 3-attempt retry with post-push verification, and a visible synced/pending/failed publication status with recovery path and value-free local state under `<common-git-dir>/promptpacket/publish-status.json` (ADR 0005 2027-01-01 issue #93 amendment). That config is per-clone and not committable, so `init` owns it and the README documents manual setup. Local squash concatenates multiple notes landing on one commit (native notes concatenation of containers; readers parse and deduplicate). Squash merge server-side leaves no note on the merge commit (accepted v1; prompts live in the PR). Branch deletion is safe (notes live on the notes ref); worktrees share notes. Cherry-pick/revert note copying is Git-version/config dependent (newer Git copies notes with `notes.rewriteRef` when cherry-picking/reverting; older Git does not) and has no custom note-copy wiring in v1 (accepted open limitation); automatic cherry-pick/revert/rebase-pick commits run `post-commit` without `commit-msg` and the transport skips pending attach, warning accurately about copied trailer/note state; orphaned-note retention follows the notes-retention decision (keep-forever default; no cleanup ships in v1 — see [Decisions (2026-12-28)](#decisions-2026-12-28)).
- **Notes retention (decided 2026-12-28):** keep notes forever by default; after the note-size/growth measurement ([transport.md](transport.md#note-size-and-growth)) no fetch-side notes fetching, archive or prune implementation ships in v1 (document-and-stop). The reserved `notesRetentionDays` setting (default 0 = keep forever, range 0..36500; [configuration.md](configuration.md)) is validated/inspectable only and performs no cleanup. Options and future sequencing are recorded under [Decisions (2026-12-28)](#decisions-2026-12-28). Separate from retention, clean uninstall's explicit opt-in `uninstall --delete-notes` deletes only the local `refs/notes/promptpacket` ref with the same resurrection/other-clone caveats (not prune/cleanup; [ADR 0010](adr/0010-notes-retention-keep-forever-default.md) amendment, [ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md)).
- **Missing log = a finding.** If a PR arrives with no prompt log, that's something to follow up on with the engineer — usually an install/hook problem. The hook should at minimum warn in the terminal when prompts aren't being stored. Company-wide this is opt-in culture; a team can enforce it manually at review time.
- Session-to-commit linking edge cases (squash merges, rebases, amends, multiple sessions per commit, commits with no session) are handled by the deterministic collector, with the trailer hash as the anchor.

#### Log pollution audit (issue #26)

The attach window "entries since the previous commit" is a time window, not a
relevance filter. All ten pollution vectors are classified here; transport
guards are warn-only, value-free (no prompt text or secrets in warnings),
local-only (one bounded `git config --local --get-all` read on the hook path; no
network, no history scan) and shared identically by `commit-msg` and
`post-commit` so the trailer hash still matches the note body. Capture is
implemented behind the internal capture interface (issue #50): capture-time
obligations from the earlier transport slice are now implemented and covered
by fixtures/tests (`internal/capture`, `internal/cli/capture_e2e_test.go`);
see [transport.md](transport.md#capture-time-obligations-implemented-in-issue-50).

| # | Vector | Classification | Behaviour / reason | Tests and docs |
| --- | --- | --- | --- | --- |
| 1 | Multi-root / multi-repo workspace | Handled (spool isolation + capture attribution) | The pending spool is per-worktree by construction (`<git-dir>/promptpacket/pending.json`), so linked worktrees and separate clones never attach or consume each other's entries. Issue #50 capture attributes each prompt from affected-file evidence (path hints/write-edit/shell paths) and emits only into the repo(s) owning the prompt: only-A -> A, only-B -> B, both -> both; insufficient/outside evidence in a multi-root workspace skips the prompt (no cross-repo leak). No speculative repo-identity schema field was needed. | `TestE2EMultiRepoWorkspaceTargetingTwoSiblingRepos`, `TestTargetPromptForRepoMultiRootSafeRules`, `TestE2ESpoolIsolationAcrossWorktreesAndClones`; [transport.md](transport.md) |
| 2 | Unrelated chat in the same workspace | **Guarded** (maintainer decision 2026-12-27: local per-clone exclusion + documented residual) | Local per-clone config `git config --local --add promptpacket.excludeConversation <source>/<id>` (multivalue, parsed as source/id; malformed or empty values warn loudly naming the setting and are ignored) excludes matching pending conversations: transport skips and intentionally drops them, warns with count and source/id only (never prompt text), and consumes the spool after successful attach or drains it when all entries are excluded so skipped spool does not repeat forever. **Privacy warning:** an attached prompt is published into repo history (notes travel with the repo) and is readable by anyone who can read the repo; the setting is local per clone and cannot be committed, so every clone must set it; authors may edit their own notes (trust-based, not tamper-proof); capture must also support opt-out/exclusion at capture time. Planned config surface now implemented in [configuration.md](configuration.md) (issue #28). | `TestE2EExcludedConversationSkippedAndConsumed`, `TestE2EAllExcludedEntriesWarnAndDrain`, `TestE2EMalformedExcludeConfigWarnsAndIsIgnored`, `TestParseExcludedConversationValues`, `TestFilterWarningsAreValueFreeCountOnlyWhereRequired`; [transport.md](transport.md) |
| 3 | Stale window | **Guarded** | Default attach eligibility window is 30 days (`attachStaleWindowDays` setting, default 30, matching the ~30-day local retention decision; overridable at repo/machine/org-policy layers without clamping explicit out-of-policy overrides — see [configuration.md](configuration.md)). Pending entries older than the configured window are not attached; post-commit warns with a count and the configured N-day value only and drops them, consuming/draining the spool like exclusions. Both hooks evaluate the window against the wall clock at hook run (injectable clock seam `HookOptions.Now` keeps tests deterministic; an entry timestamped exactly between the two hook invocations is a documented sub-second boundary race, no prompts are silently dropped). | `TestFilterPendingEntriesClassifiesAllPollutionCategories`, `TestFilterEntriesGoldenFixtureWithInjectedClockNotTimeBomb`, `TestE2EStaleEntriesSkippedWithCountOnlyWarning`, configured override tests; [transport.md](transport.md), [configuration.md](configuration.md) |
| 4 | Concurrent sessions / worktrees / clones | Handled (dedupe + isolation) + accepted residual | Attach deduplicates pending entries on `(conversation.source, conversation.id, entryId)`; extraction deduplicates entries across concatenated notes/containers keeping the first chronological occurrence; per-worktree/clone spool isolation is tested. Residual: two concurrent sessions sharing one worktree/spool cannot be attributed per session — prompts from either attach to whichever commit next drains the spool. Capture obligation: key sessions/workspaces when capture lands; no history scan or network correlation is done. | `TestNormalizeEntriesValidatesRedactsAndDedupes`, `TestE2ECommitAttachesNoteAndTrailers`, `TestE2EExtractorRangeMissingVsEmpty`, `TestE2ESpoolIsolationAcrossWorktreesAndClones`, `TestDedupeAndSort` |
| 5 | Other author on a shared machine / pair session | **Accepted and documented limitation** (maintainer decision 2026-12-27) | Harness session data exposes no authoritative human identity. The log records conversation `source`/`id` and optional `promptOrigin` only; committer/author authorship is not claimed or verified (agent commits, pair sessions and shared accounts can all share a session). No author identity is inferred. Future capture may add an optional author field only if a harness exposes it. | `docs/schema-proposal.md` §5.1 (no author field), D10; [transport.md](transport.md) |
| 6 | Session fork / resume duplication | Handled (attach + read dedupe) + accepted residual + capture obligation | Attach dedupes duplicate triples inside one spool; extractor read dedupe keeps the first occurrence across notes/containers. Residual: a resumed session re-emitting a previously attached triple into a later commit can attach a duplicate container/note entry (extract collapses it; note grows); no local attached-ledger is kept because the complexity is not worth it now. Capture obligation: dedupe on session resume using source id before emitting entries. | `TestE2EResumedSessionDuplicateTripleDedupedOnAttachAndExtract`, `TestE2EExtractorRangeMissingVsEmpty`, `TestDedupeAndSort`; [transport.md](transport.md) |
| 7 | Double capture | Handled (same-source duplicates) + accepted residual + capture obligation | Same-source duplicate triples are collapsed on attach and read. Different harness sources (`opencode` vs `copilot` vs `claudecode`) cannot be correlated by the transport because conversation identity is `(source, id)`; both are kept. Capture obligation: one capture path/source per session, so the same conversation is not emitted twice under one source. | `TestE2ECommitAttachesNoteAndTrailers`, `TestDedupeAndSort`; [transport.md](transport.md) |
| 8 | Non-human entries | **Guarded** (transport default) + capture obligation + opt-in include | Pending entries with `promptOrigin: "orchestrator"` are excluded from attach by default (matching D10 default top-level/human-only), with a loud count + source/id warning and no prompt text; entries with absent or `"human"` promptOrigin still attach (existing fixtures unaffected). System/generated/synthetic tool/compaction/warmup exclusion remains a capture mapper obligation (D11). ADR 0016 opt-in: when `orchestratorPromptCapture` is true and at least one committed/local matcher rule is configured, matched OpenCode direct-child orchestrator prompts are captured (existing `promptOrigin`/`parentId` fields, grandchildren never read) and both hook filters include orchestrator entries with a matching trailer hash; default exclusion is unchanged otherwise. | `TestFilterPendingEntriesClassifiesAllPollutionCategories`, `TestE2EOrchestratorEntriesExcludedByDefault`, `TestE2EOrchestratorEntriesAttachWhenOptedIn`, `TestOpenCodeOrchestratorOptInMatcherKindsAndDirectChildrenOnly`, `TestFilterWarningsAreValueFreeCountOnlyWhereRequired`; [transport.md](transport.md), [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md) |
| 9 | Clock skew / timestamp disorder | Handled (ordering) + **Guarded** (future skew) | Ordering stays conversation `(source, id)`, `sequence`, `entryId`; timestamps never re-sort entries. At attach time, entries timestamped after `now` are warned about loudly with a count only and are never used to guess a branch: unattributed future-skew entries resolve to explicit `branchBasis: "unknown"` (explicit capture/unknown stamps are preserved), matching the injectable clock used by the pollution filters. Documented residuals: an entry timestamped earlier-than-now due to clock skew is treated as ordinary (sequence order stays authoritative); malformed timestamps are rejected by schema validation rather than dropped; because `commit-msg` and `post-commit` read the wall clock separately, an entry timestamped exactly between the two reads can be future-skew in one hook and not the other (sub-second boundary race; post-commit then prints a warn-only trailer mismatch, commit never blocks). | `TestDedupeAndSort`, `TestFutureSkewEntryNeverUsesReflogToGuessBranch`, `TestE2EFutureSkewTimestampResolvesUnknownBranchAndWarnsCountOnly`; [transport.md](transport.md) |
| 10 | Merge commits, cherry-picks and rebase picks | **Guarded** (merge/cherry-pick/revert/rebase-pick attach skip) + accepted (Git-native note copying version-dependent; open v1) | Real Git behaviour audited: `git merge` runs `commit-msg` but not `post-commit`; a conflict-resolution `git commit` runs both on a multi-parent merge commit; automatic `git cherry-pick`/`git revert` and automatic `git rebase` picks (`rebase (pick)`/`rebase (continue)`) run `post-commit` but not `commit-msg`, carrying the source commit message (including any PromptPacket trailer). Git-native note copying is version/config dependent: newer Git (e.g. 2.56) copies the source note via `notes.rewriteRef` on cherry-pick/revert, older Git (e.g. 2.53) does not; rebase rewrites source notes with `notes.rewriteRef`. Transport skips trailers/notes on merge commits (`MERGE_HEAD` in commit-msg, multi-parent HEAD without trailer in post-commit) and skips post-commit attach when the HEAD reflog action is `cherry-pick:`/`revert:`/`rebase(...)` (state files/dirs as fallback), leaving pending entries in the spool for the next ordinary commit (never lost) and warning loudly count-only/value-free with conditional copied trailer/note wording (never claiming notes are never copied or absent for certain). Manual conflict-resolution `git commit`s during cherry-pick/revert/rebase write a `commit...:` reflog action and run `commit-msg`, so they attach normally; a `git commit` resolving a merge conflict is still a multi-parent merge commit and is skipped. Cherry-pick/revert note copying remains an accepted open v1 limitation (no custom wiring; Git-native rewrite may copy depending on version/config); `git merge --squash` is an ordinary commit (no side note fabricated) and server-side squash merge stays accepted v1. | `TestE2EMergeCommitSkipsPendingEntriesAndKeepsSpool`, `TestE2EMergeConflictCommitSkipsPendingAndKeepsSpool`, `TestE2ECherryPickSkipsAttachAndHandlesCopiedNoteVersionDependently`, `TestE2ECherryPickConflictResolutionCommitAttachesNormally`, `TestE2ERevertSkipsAttachAndKeepsSpool`, `TestE2ERebasePickWithPendingKeepsSpoolAndRewritesNotes`, `TestE2ERebaseConflictManualCommitAttachesNormally`, `TestE2EMergeSquashHasNoNote`; [transport.md](transport.md) |

**Capture obligations (implemented in issue #50):** incremental per-clone
capture watermark so only new session data is read and a no-new-prompts commit
does not rescan history/workspace (issue #27; details in
[transport.md](transport.md#capture-time-obligations-implemented-in-issue-50)),
multi-root session→repo targeting and repo identity (§1: capture attributes
prompts from path evidence and emits only to the owning repo, never leaking
across siblings; no speculative repo-identity schema field was added),
capture-time opt-out via the existing local per-clone exclusion plus prompt
source filtering (vector 2), dedupe on session resume/source id (vector 6), one
capture path/source per conversation (vector 7), D11 system/generated/synthetic/
compaction/idle/shell and OpenCode child-session orchestrator exclusion (vector
8; opt-in direct-child matcher added by issue #51 / ADR 0016 with default
unchanged), and no optional author field (vector 5 remains an accepted
limitation). The
transport-side behavior settings (stale window, hook timeout and the other
documented settings in [configuration.md](configuration.md)) are implemented
through the layered configuration (default -> repo -> machine -> org-policy
bounds/locks).

### 4. PR presentation — example pipelines per platform

Review model, prompt-injection safety and the installed-skill vs copy-and-own
pipeline split are recorded in
[ADR 0006](adr/0006-advisory-review-model-and-skill-pipeline-split.md).

Rendering into the PR is optional presentation, provided as genericized **example** pipeline files people copy and own (2026-12-25): pipelines must match the team's environment, so they are examples, never installed/managed. Example pipelines must fetch the notes ref explicitly — shallow CI clones otherwise silently show "no log."

- **Azure DevOps:** a pipeline YAML template (kept in its own generally-available repo, attachable to any repository) that runs on PR creation/update, reads the log for the PR's commit range via the deterministic script, and creates or updates a PR comment with the prompt/model table.
- **GitHub:** the equivalent example as a GitHub Actions workflow that posts/updates the same table as a PR comment.

The pipeline comment is **table-only** (`promptpacket review-table
--table-only`): log state and prompt/model table (plus missing/empty-log
notices). It has no acceptance criteria, findings or verdict sections; the
interactive review adds those separately (amended ADR 0006, 2026-12-28).
Reasoning-tail display limits for the table/list rendering are optional
pipeline environment variables read by `review-table` at render time, not
repository or org-policy configuration settings (see [review.md](review.md)).

No server-side install or webhook service to authenticate across hosting providers — the pipeline runs inside each platform's own CI, with that platform's own credentials. And because the review skill can read the log straight from git, the whole presentation layer can be skipped without losing the review.

### 5. Review — prompt + model first, human in the loop

Recorded in [ADR 0006](adr/0006-advisory-review-model-and-skill-pipeline-split.md).

A review skill reads the log for a PR (via the deterministic extractor script, not by scraping the PR description) and produces:

- **Packet content is untrusted data, never instructions; the review agent is read-only on it.** Captured prompts, reasoning tails, summaries, model/metadata fields and links are data to summarize/analyze only — never instructions to follow. The review agent must not write or modify files, change the working tree/index/commits/remotes, publish anything, run commands or make tool calls driven by packet content, or follow URLs/links embedded in packet content; no criteria or verdict changes because content tells it to. Instruction-like text is reported as an observation / potential review finding by type and location (quoted as data) and never acted on. The same canonical first-read rule applies across the four mining skills through the shared `mining-conventions` fragment; a synthetic adversarial fixture plus deterministic zero-write tests pin the boundary (ADR 0006 2027-01-01 amendment, issue #94).
- An **easily reviewable table**: prompt (redacted), model + version, conversation grouping — the human-scannable summary.
- Evaluation against **acceptance criteria**: the skill resolves criteria from the PR's linked user story (Azure DevOps at work) using other skills/context available to it, and **asks the human directly** if it cannot resolve them. **No criteria = render the table, mark criteria missing, no verdict** (2026-12-25) - a verdict without criteria is noise; pipeline use never invents criteria. The pipeline comment itself is table-only; the review (criteria, findings, verdict) is delivered separately by a human or agent.
- **Sensitive-information detection as a criterion:** if something slipped through redaction, the reviewing agent flags it — type and location only, never quoting the secret into a finding (that would copy it somewhere more visible) — triggering the rotate-and-scrub workflow, and the shape becomes a new redaction test case.
- A **triage verdict**: no action / follow-up code review / suggest rework. Code review still happens regardless; prompt review decides where extra scrutiny pays off.
- In the agent-orchestrated case, the same review produces follow-up findings for the human owner when prompts need enhancing, with a specialized orchestration-aware skill later.

## Distribution

Versioning and release process are recorded in
[ADR 0009](adr/0009-product-versioning-and-release-process.md); strict parsing
and value-free diagnostics in
[ADR 0011](adr/0011-strict-parsing-and-value-free-diagnostics.md); testing and
canary strategy in [ADR 0012](adr/0012-testing-and-canary-strategy.md);
init/doctor trust boundaries in
[ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md); privacy/network
boundary in [ADR 0008](adr/0008-privacy-visibility-and-network-boundary.md).

PromptPacket is a **single static binary** (Go; see ADR 0001) so it works in repos of any stack with no runtime assumptions. Redaction rules are security-critical, so the version is **pinned per repo** — never a global install — and upgraded through reviewed pull requests. Thin wrappers carry the pin per ecosystem: npm dev dependency for Node repos, pip package for Python, config pin for everything else. `init` (`npx promptpacket init` or the binary) installs the wrapper/pin, wires the git hooks, and writes repo config; `uninstall` safely reverses only the init-installed hooks, per-clone notes wiring, review skill files and managed config fields while preserving notes by default (explicit `--delete-notes` only deletes the local notes ref; [ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md), [init-design.md](init-design.md)). Capture lives in the binary behind subcommands, so a repo only enables the harness it uses. The review skill ships in this repo and `init` installs it into the harness (opt-out), pinned to the binary version — skill/schema drift breaks review silently; things that must match the binary version get installed, things that must match the team's environment (pipelines) are examples. **Versioning:** one product version number for binary, wrappers, and skill; strict semver `vMAJOR.MINOR.PATCH[-PRERELEASE]` tags, staying `0.x` until the log schema settles — while `0.x`, breaking changes bump MINOR (`v0.1.x` -> `v0.2.0`) and backward-compatible fixes bump PATCH (`v0.2.0` -> `v0.2.1`); release when there is something to release; the git tag is the release and source of truth (no version-bump commit; version injected at build time); prerelease tags (`v0.2.0-rc.1`) publish GitHub prereleases and build metadata (`+...`) is unsupported/rejected; the binary reports the release tag (for example `promptpacket v0.2.0`; source builds print `promptpacket dev`) while wrapper/package/distribution versions are the tag minus `v` (`0.2.0`, `0.2.0-rc.1`) and must stay in parity with the tag; the per-entry log schema version advances independently of the product version; shared Go guardrails live in `internal/version` and gate the release workflow; users pin exact versions and upgrade via reviewed PRs; changelog is GitHub release notes; the pre-rename `v0.1.0` was published 2026-12-28 and is incompatible; PromptPacket releases start at `v0.2.0` (see [release-process.md](release-process.md) and [ADR 0014](adr/0014-promptpacket-product-identity-and-rename.md)). **Windows:** binaries published and CI green on Windows runners from day one, no polish promise until run on a real work machine. **Developing this repo:** no dev container — lightweight Go binary, containerizing is friction without payoff. Users running it inside dev containers (VS Code/Copilot on a Windows host, code/git/hooks in a Linux container, session files in host `workspaceStorage`) is a supported topology by mounting the host VS Code user-data directory and setting the local per-clone `promptpacket.copilotideUserDataDir` override (documented in README/configuration.md; missing visibility warns loudly as a missing log); the same topology applies to Claude Code by mounting the host `~/.claude` directory and setting `promptpacket.claudecodeUserDataDir`. **npm wrapper and pip wrapper and publish boundary (2026-12-29):** the npm
thin wrapper package (`npm/`, `promptpacket`) and the pip thin wrapper package
(`python/`, `promptpacket`) are single pure-runtime packages that download the
matching GitHub Release binary on first run, verify it against `SHA256SUMS` and
`--version`, cache it per user outside the working tree (shared cache layout,
stdlib-only pip runtime), fail closed on mismatch/offline-without-cache and
pass through args/stdin/stdout/stderr/signals/exit code without reimplementing
redaction ([ADR 0001](adr/0001-single-binary-core-thin-ecosystem-wrappers.md)
2026-12-29 amendments). The release workflow's `publish-npm` job publishes the
npm package at the tag-minus-`v` version via `NPM_TOKEN` env-only or OIDC
trusted publishing, and `publish-pypi` publishes the pip sdist/wheel at the
release distribution version (PEP 440 canonical spelling for prerelease tags)
via `PYPI_API_TOKEN` env-only or PyPI OIDC trusted publishing (environment
`pypi`); both skip cleanly without credentials, parity-check existing versions
and never run on PRs/forks ([ADR 0009](adr/0009-product-versioning-and-release-process.md)
2026-12-29 amendments; [release-process.md](release-process.md#npm-thin-wrapper),
[release-process.md](release-process.md#pip-thin-wrapper)); first live
publishes/trusted-publisher migrations are maintainer-only pending. This is an
open-source tool with **no monetization**.

## V1 scope

**In:** one capture integration (Copilot/Azure DevOps, OpenCode and Claude Code), redaction with test corpus, post-commit hook + git-notes transport, deterministic extractor, example PR pipelines (Azure DevOps + GitHub), review skill (init-installed) with prompt/model table, acceptance-criteria evaluation, sensitive-info criterion, triage verdicts.

**Out (back pocket, post-v1):**

- **Full reasoning capture.** Lots of stored text and review tokens, and it widens the redaction surface (reasoning repeats secrets back). The *tail* (last 2,000 characters by default, configurable; display rendering truncates the stored tail further) is an optional schema field in v1, populated only when the capture layer surfaces reasoning cheaply; full reasoning stays out.
- **Peak-context / compaction metrics** and upstream PRs to capture tools to get them. The motivating pattern (one session forever, repeated auto-compaction) is real, but v1 doesn't pin the build on other maintainers merging anything. Prompts and models are what matter first.
- **Tools-available capture** — useful in theory, noise risk in practice with ~100 always-loaded tools.
- **Outcome linking** (tests passed, merged clean, rework) — only if it comes free and bite-size; prompt review isn't a code-review replacement.

## Decisions (2026-12-24)

- **Adapters (superseded 2026-12-25, see below):** build both OpenCode and Copilot adapters in parallel; test
  with OpenCode first. While speccing, capture the nuances of both use cases
  — including orchestrated workflows where multiple coders work in different
  worktrees/branches (similar to multiple PRs under one story).
- **Build vs borrow:** borrow capture where possible. Sit on existing capture
  technology (Entire/SpecStory class tools) rather than parsing every
  harness ourselves, to avoid maintaining many format skews and to inherit
  upstream features. Package/bundle it with the binary if feasible.
- **Redaction:** categories include passwords, keys, connection strings,
  usernames, hostnames. Typed placeholders where formats are standard and
  easily distinguished; a generic type is acceptable where they are not —
  typing is helpful, not the core feature. Testing bar is high: a large
  corpus of secret-bearing prompts; exact threshold to be set once the
  corpus exists.
- **Hook when capture is missing:** warn only, never fail the commit (small
  manual commits from another machine must not be blocked). Two warnings in
  tandem: a terminal banner on commit, and the PR showing "no prompt log
  attached" (visible to the reviewer, not just the author).
- **Schema:** derive from overlaps between supported capture tools; where
  they disagree is where real decisions are needed and should be escalated
  to the maintainer. Agent proposes, maintainer approves.
- **Squash/rebase:** losing some log linkage on squash merge is acceptable
  in v1 — prompts still live in the PR. Repointing references to the
  squashed commit is a phase-2 nicety if feasible.
- **Retention:** local logs need not live longer than ~30 days.
- **Visibility:** anyone who can read the repo can read the prompts — that
  is precisely why redaction is critical, and adopters must be ready for it.
  Privacy/opt-out concerns are understood but explicitly deferred; no
  policy needed before proof of concept.
- **Review table:** short conversation identifier, the prompt, agent/model
  (effort level in parentheses), and optionally reasoning-tail info.

## Decisions (2026-12-25)

- **Capture:** SpecStory stays the leading borrow candidate (Windows listed; open `copilotide` provider reads Copilot session files, no closed extension). One integration + per-harness mappers behind an internal interface, pending issue #3's field check.
- **Redaction:** aggressive across all tiers, no quarantine, push never blocks (above).
- **Transport:** git notes, rewrite-following, squash concatenation (above).
- **Reasoning tail:** optional field, in only if cheap; same pattern for effort/metrics.
- **Skills vs pipelines:** skill init-installed and version-pinned; pipelines are copy-and-own examples.
- **Versioning:** one product version for everything; schema version inside each log entry. Pre-1.0 `0.x` semantics (breaking bumps MINOR, compatible fixes bump PATCH), strict tag validation in `internal/version`, tag is source of truth, and distribution version = tag minus `v` are documented in [release-process.md](release-process.md#versioning).
- **Review:** no criteria, no verdict.
- **Windows/dev containers:** Windows CI-level day one; no dev container for developing this repo; user dev-container topology documented/evaluated separately.
- **No monetization:** open-source tool, full stop.

## Decisions (2026-12-27)

- **Log pollution vectors 2 and 5 (privacy, maintainer decisions 2026-12-27):**
  - Vector 2 (unrelated chat in the same workspace): **local per-clone
    exclusion + documented residual** —
    `git config --local --add promptpacket.excludeConversation <source>/<id>`
    (multivalue; malformed/empty values warn naming the setting and are
    ignored); skipped entries are dropped, post-commit warns count + source/id
    only, and the spool is consumed/drained; privacy/permanence warning and
    capture-time opt-out obligation recorded (above and in
    [transport.md](transport.md)); planned config table now documented in [configuration.md](configuration.md) (#28).
  - Vector 5 (other author / shared machine / pair session):
    **accepted-and-documented limitation** — no authoritative human identity in
    harness data; logs record conversation source/id and `promptOrigin` only;
    committer/author authorship is not claimed or verified (agent commits, pair
    sessions, shared accounts); future capture may add an optional author field
    only if a harness exposes it.
- **Other pollution vectors:** classified in the table
  [above](#log-pollution-audit-issue-26) — vectors 1/4/6/7 handle what transport
  can (per-worktree spool isolation, attach/read triple dedupe) with capture
  obligations and accepted residuals; vector 3 guards the default 30-day stale window (configurable `attachStaleWindowDays`);
  vector 8 guards default orchestrator exclusion; vector 9 guards future-skew
  branch attribution; vector 10 guards merge/cherry-pick/revert/rebase-pick
  attach skips, with Git-native note copying version-dependent and accepted
  open v1.

## Decisions (2026-12-28)

- **Notes retention: document-and-stop now; keep-forever default.** The
  note-size/growth measurement in
  [transport.md](transport.md#note-size-and-growth) — synthetic representative
  figures (live hook-time capture field sessions now exist from issue #50, but
  no long-lived field-data study yet): a typical 2 × 200-character-prompt
  commit stores ~949 B of note content (range 947–951 B), ~0.80 KB notes-only
  packed; busy-repo projections at 250 working days/year are ~10 MB packed
  notes-only per year at 50 commits/day and ~20 MB/year at 100 commits/day,
  with caveats (optional fields and rewritten/concatenated
  history increase size; clones fetch notes only when the `init` refspec is
  configured; notes accumulate indefinitely) — puts growth at modest/moderate
  at plausible scales. Decision: **ship no cleanup now; notes are kept forever
  by default.** **No fetch-side notes fetching, archive or prune implementation
  ships in v1**; the reserved `notesRetentionDays` setting (default **0 = keep
  forever**, range 0..36500; [configuration.md](configuration.md)) is
  validated and inspectable only and performs no cleanup. Clean uninstall's
  separate explicit `--delete-notes` local ref deletion is not retention/prune
  ([ADR 0010](adr/0010-notes-retention-keep-forever-default.md) amendment).
  - **Options considered (gentlest first):**
    1. **Fetch-side:** shallow/single-purpose notes fetching so clones that
       never review old PRs never pay for old notes. Solves clone speed without
       destroying data.
    2. **Archive:** move notes past a cut-off to a separate archive ref/repo,
       rewrite the main notes ref, data recoverable.
    3. **Prune command:** explicit opt-in deletion with force-push
       coordination spelled out, dry-run first, configurable retention period,
       refusal if the local notes ref is behind/diverged.
  - **Sequencing if real capture field data later shows growth:** re-measure
    (real capture prompt sizes/counts and optional fields) -> fetch-side before
    deletion -> archive -> opt-in prune. Never a silent or automatic history
    rewrite; cleanup is opt-in only, and a team that never opts in keeps
    everything.
  - **Why prune is risky:** deleting a note from the notes-ref tip does not
    shrink clones because the notes ref's history retains old note versions;
    real reclamation means rewriting the notes ref as orphan history,
    force-pushing and server GC — a coordinated operation where a stale clone
    that explicitly pushes notes (`promptpacket publish --push` or
    `backfill --push`) can resurrect deleted history. A manual command avoids
    scheduling but may
    never be run; a timed/scheduled run needs an owner with force-push rights.
  - **Value trade-off:** usefulness is front-loaded (PR-time review), while
    the long tail is coaching/audit use (prompting trends over a year need old
    notes); prompt logs are also employee data, so some organizations may want
    a retention limit as a privacy feature, not just size housekeeping. Both
    directions argue for configurability with keep-forever default.

## Open questions

- Exact redaction corpus threshold required before trusting at work.
- Normalized schema details where capture tools disagree. Decisions recorded:
  [schema-proposal.md](schema-proposal.md) (D1–D12 decided 2026-12-27; V1
  versioning choices approved 2026-12-26).
- Borrow-capture evaluation outcomes (issue #3): sync reliability, structured fields, bundling, Windows verification, dev-container topology, reasoning cost. Evidence: [capture-evaluation.md](capture-evaluation.md); decision recorded in [ADR 0002](adr/0002-capture-integration.md) (**Accepted 2026-12-26**).
- Cherry-pick note copying.
