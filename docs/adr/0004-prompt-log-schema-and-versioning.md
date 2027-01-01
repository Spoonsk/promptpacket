# ADR 0004: Prompt-log schema and independent schema versioning

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2026-12-31); amended (2027-01-01)

## Context

Notes outlive binaries: a commit attached by one tool version may be read by a
newer clone, a team member on a different pinned release, concatenated notes,
or extracted long after the writer changed. The normalized schema therefore has
to be derived from capture-source overlaps and remain self-describing per entry
rather than per note or binary release (issue #2, [schema-proposal.md](../schema-proposal.md)).
The product version (ADR 0009) and the log schema version are separate.

The schema decisions in issue #2 were escalated as disagreements D1–D12 and
decided by the maintainer on 2026-12-27; D13 (branch attribution, issue #25) was
accepted on 2026-12-27 and bumped the writer schema to
`promptpacket-log/0.2`. The detailed field rules, source comparison tables and
evidence live in [schema-proposal.md](../schema-proposal.md).

## Decision

### Entry as the unit; self-describing log container

- One **entry** is one prompt event in one conversation. The log container is a
  minimal JSON document `{"entries":[...]}`; each entry carries its own
  `schemaVersion`. A separate envelope version is deliberately not introduced:
  per-entry versioning is the compatibility unit.
- Core fields are redacted `prompt`, `model`, `conversation`, `sequence`,
  `timestamp`, `entryId` and `schemaVersion`. Optional fields are populated
  only when the capture source exposes them cheaply, never block capture,
  commit or review.
- Conversation identity is `(source, native session id)`, never derived from
  branch, worktree, commit, PR or repository. Entry identity and de-duplication
  use the full triple `(conversation.source, conversation.id, entryId)`.
- Ordering inside a conversation is `sequence`-primary (source conversation
  order); timestamps never re-sort entries. Timestamps are RFC 3339 UTC with
  source precision; when a timestamp is not the prompt's own it is flagged with
  `timestampBasis` (`prompt`/`exchange`/`checkpoint`). Cross-note reads
  de-duplicate keeping the first chronological occurrence and group/order by
  conversation and sequence.

### Two independent versions and compatibility rules

- Product version: one semver for binary, wrappers, skill and config pin (ADR
  0009). Log schema version: `<name>/<major>.<minor>` per entry; current writer
  is `promptpacket-log/0.2`.
- Readers accept legacy `promptpacket-log/0.1` and `promptpacket-log/0.2`
  without warning; old 0.1 logs have no branch fields and render no Branch
  column. Readers read each entry by its own `schemaVersion` because entries
  from several binary versions can coexist.
- While in `0.x`, **both** breaking schema changes and non-breaking
  optional-additive changes bump the MINOR schema version (the latter for
  explicit provenance). Unknown optional fields inside a known minor are
  ignored, never errors; missing optional fields are never errors.
- Unknown/newer entry schema versions are not dropped silently and do not crash:
  readers render the fields they recognise and surface a visible warning that
  the entry is newer than the reader (schema/skill drift must not break review
  silently). Once schema 1.0 is reached, normal major/minor rules apply.
- Old notes keep the schema version they were written with forever. Schema
  changes are recorded in product release notes; there are no separate
  schema-version tags or releases.

### Recorded field decisions (D1–D13)

- **D1 model identity:** unresolved models are acceptable; the raw id is always
  stored (`rawId`), with `unresolved: true` and the raw id in `name` when no
  human-readable mapping exists. Never invent a model name or version.
- **D2 granularity:** model is recorded per message/step; `model` is the first
  responding model for display and `messageModels` keeps the ordered per-message
  sequence when exposed.
- **D3 reasoning effort:** absent until a source exposes an authoritative effort
  value; never inferred from model name or variant.
- **D4 reasoning tail:** only cheaply available decoded non-empty reasoning text;
  redact the full reasoning text in memory first, then keep the last ~180
  characters (`reasoningTailLength`, configurable); omit encrypted-only or
  opaque-only reasoning. Visible narration may populate the tail but is not
  represented as hidden reasoning. (Amended 2026-12-31: capture default is now
  2000 characters with word-boundary truncation; see the 2026-12-31 amendment
  below.)
- **D5 files changed:** per-entry `filesChanged` means written/edited/created/
  deleted files in response to the prompt, repo-relative when the workspace root
  is known; read path hints do not qualify; Entire's session-level list is
  conversation-scope and marked as such, not repeated per entry.
- **D6 usage:** only unambiguous normalized fields (`inputTokens`,
  `outputTokens`, `cacheReadTokens`, `cacheWriteTokens`, `reasoningTokens`),
  per source, never zero-filled or summed across incompatible granularities;
  cost stays out of v1.
- **D7 ordering/timestamps:** sequence/narrative order is primary; timestamps
  are RFC 3339 UTC with source precision and `timestampBasis` fallback visible;
  local offsets are not stored.
- **D8 absence:** omitted key means absent/not captured; never emit `null`;
  emit zero/empty only when the source genuinely reports it; absence is never
  an error or a blocker; the v1 optional-field list is closed and no
  availability marker exists.
- **D9 placeholders:** owned by the redaction policy (ADR 0003); typed only
  where cheap, generic `[REDACTED:secret]` otherwise; upstream rule ids are
  never a second placeholder syntax.
- **D10 prompt level/orchestration:** default includes top-level/human prompts
  only; deeper/nested orchestrator prompts stay excluded by default and may be
  configurable later; keep optional `parentId`/`promptOrigin` metadata where
  cheap and never invent links. Subagent/child conversations stay linked, not
  merged.
- **D11 prompt boundary:** user-typed natural-language prompts are the gold
  standard; exclude tool results/calls, synthetic/compaction/idle/lifecycle/
  warmup and tool-injected entries; `!` shell commands are not prompts;
  agent-kicked prompts are excluded unless human isolation is not cheap, and
  are labelled if included.
- **D12 outcomes:** absent throughout v1; never back-filled from AI summaries or
  turn-lifecycle status.
- **D13 branch attribution:** optional per-entry `branch` and `branchBasis`
  (`reflog` for attach-time correlation from this worktree's HEAD reflog,
  `capture` reserved for future capture-time stamping, `unknown` as a
  first-class explicit value). `unknown` requires `branch` absent; `branch`
  without a non-unknown basis is invalid; `branch` is never `null`. Capture-time
  stamping remains a capture obligation; attach-time mechanics are in ADR 0005.

### Boundaries and validation

- Mappers copy only the schema fields above: no raw prompt, raw reasoning, tool
  inputs/outputs, full transcripts, or binary/image content. The mapper redacts
  in memory before producing entries.
- Schema validation is strict about core fields, enum values, timestamps and
  branch shape, and errors are value-free (they never echo untrusted values).
  Canonical note bytes are compact and stable; the trailer hash covers the exact
  note-body bytes plus newline. Concatenated note containers are accepted.
- Mapping per harness remains implementation work behind the capture interface
  (ADR 0002); listed unverified field behaviours in
  [schema-proposal.md](../schema-proposal.md) §8 are settled for the built-in
  OpenCode/Copilot mappers in the 2026-12-28 issue #50 amendment below.
  (Claude Code was future work at this decision point; it is implemented by the
  2026-12-29 issue #62 amendment below with no schema version or optional-field
  change.)

## Consequences

- Entries are self-describing across note boundaries, rewrites, squashes and
  concatenated history; old logs remain readable without migration.
- Schema evolution and product releases are independent; a product release can
  carry schema changes, and old notes never require a schema migration.
- Readers must keep a visible unknown-version warning path; silently dropping
  newer entries is forbidden.
- Capture mappers have a closed optional-field list for v1 and must not copy
  extra transcript/image material; capture implementation landed in issue #50
  (see amendment below).

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: schema proposal from issue
  #2 (PR #12); V1 versioning choices approved 2026-12-26 (`promptpacket-log/0.1`,
  optional-additive bump rule, generic placeholder) recorded with ADR 0002 in
  PR #17; D1–D12 recorded 2026-12-27 (PR #18); D13 and 0.2 writer 2026-12-27
  (issue #25, PR #33).
- Evidence: issues #2, #25; PRs #12, #17, #18, #33; implementation in
  `internal/logschema`, `internal/transport`, `internal/extract`,
  `internal/reviewtable`; [schema-proposal.md](../schema-proposal.md) §4–§10.
- Related: [ADR 0002](0002-capture-integration.md),
  [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md),
  [ADR 0009](0009-product-versioning-and-release-process.md),
  [ADR 0015](0015-copilot-cli-session-store-and-backfill.md).

## Amendments

### 2026-12-28 — issue #50 capture mapper field results

- The issue #50 implementation lives in `internal/capture` and keeps the
  written schema unchanged (`promptpacket-log/0.2`). Field-check results and
  mapper notes (live OpenCode 2.4.3 `session_part` parts table, Copilot model
  resolution/usage, messageModels only on model switches, source-order
  sequences with gaps only for dropped source records, prompt-level UTC
  millisecond timestamps) are recorded in
  [schema-proposal.md](../schema-proposal.md) §8 and
  [capture-evaluation.md](../capture-evaluation.md) §15.
- **D4 reasoning tail precision:** full reasoning can be megabytes in live
  sessions; for a positive `reasoningTailLength` capture redacts a bounded raw
  suffix (`max(2*N+512, 1024)` runes) before keeping the last N redacted runes.
  Leading reasoning could never be stored, and the retained suffix still obeys
  redact-then-truncate; `0`/`-1` keeps the whole redacted reasoning. Full or raw
  reasoning is never stored. **Documented residual:** a long secret straddling
  the raw-suffix cut is redacted only by its suffix portion; a prefix-anchored
  rule could miss it if that portion also survives into the stored tail (the
  cut-to-tail margin is at least `N+512` runes for large `N`, or `1024-N` for
  small `N`; entropy rules still cover high-entropy suffixes). Prompt text is
  never suffix-cut and `0`/`-1` has no cut; recorded in
  [configuration.md](../configuration.md#canonical-settings-table) and
  [schema-proposal.md](../schema-proposal.md) §8.
- **Sequence granularity:** `sequence` remains source-order primary. OpenCode
  emits contiguous sequences per captured conversation state; Copilot uses the
  1-based source `requests[]` index, so gaps are accepted when empty/excluded
  requests or entries not attributed to this repository are skipped. Sequence
  values are stable source positions (not renumbered per repo note).
- **Copilot `promptOrigin` semantics:** VS Code Copilot chat requests are the
  user chat turns in `requests[]` and the format exposes no parent/subagent/
  orchestrator signal, so every captured Copilot request carries
  `promptOrigin: "human"`; no child conversation is emitted. OpenCode child
  sessions (`parent_id`) are classified orchestrator and excluded.
- **Classification:** human prompts are captured by default; OpenCode
  `system`/`synthetic`/`skill`/`compaction`/`idle`/lifecycle/`shell` records and
  child sessions (`parent_id`, classified orchestrator) are excluded without
  adding a top-level/orchestrator opt-in; attachments/images and tool-output
  payloads are never decoded or stored. Identical repeated OpenCode reasoning
  text is deduped by text, not builder length.
- Evidence: issue #50; `internal/capture`; `docs/schema-proposal.md` §8;
  `docs/capture-evaluation.md` §15; `docs/configuration.md`.

### 2026-12-28 — Copilot CLI session-store `reasoningEffort` source (PR #66)

- **D3 is no longer "absent everywhere":** the second Copilot source in
  [ADR 0015](0015-copilot-cli-session-store-and-backfill.md) reads the Copilot
  CLI session store and maps `assistant_usage_events.reasoning_effort` (a
  dedicated authoritative per-turn column, taken from the first usage event for
  the turn when non-empty) into the existing optional `reasoningEffort` schema
  field (`internal/capture/copilot_store.go`, `internal/capture/mapper.go`).
  The original D3 rule is unchanged: the value is populated only when a source
  exposes a dedicated authoritative effort value, is never inferred from a
  model name or variant (OpenCode `model.variant` remains unmapped), and
  absence still renders no placeholder.
- **No schema version change:** `reasoningEffort` was already an optional field
  in `promptpacket-log/0.2`, so the writer version stays `0.2` (optional field
  absent on sources that do not expose effort; D8 absence rules unchanged).
- Topic docs updated to match: [schema-proposal.md](../schema-proposal.md)
  (§5.1, D3, §8 Copilot CLI source, §10), [review.md](../review.md),
  [architecture.md](../architecture.md), and
  `internal/skill/promptpacket-review/SKILL.md`. The issue #50 field-check note
  in ADR 0002 covers the OpenCode and legacy VS Code Copilot sources only; the
  Copilot CLI session-store source is recorded in ADR 0015.
- Evidence: `internal/capture/copilot_store.go`, `mapper.go`,
  `copilot_store_test.go`; `docs/schema-proposal.md` §8; `docs/backfill.md`.

### 2026-12-29 — issue #62 Claude Code mapper (no schema change)

- **Claude Code is no longer future work:** the third built-in provider
  (`claudecode`) in `internal/capture/claudecode.go` maps Claude Code JSONL
  session transcripts (see [ADR 0002](0002-capture-integration.md) 2026-12-29
  amendment and [capture-evaluation.md](../capture-evaluation.md) §16) as
  human-origin prompts with per-message `message.model` / `messageModels`,
  decoded thinking-block `reasoningTail` (opaque omitted), assistant tool_use
  `filesChanged`/path evidence, normalized usage and prompt RFC 3339 UTC
  timestamps; `reasoningEffort` stays absent (no authoritative effort field);
  sidechain/subagent records are orchestrator-classified and excluded.
- **No schema or optional-field change:** `promptpacket-log/0.2` stays the
  writer version and the closed v1 optional-field list is unchanged; D4/D5/D7
  behavior uses the existing optional-field and mapper rules. Real-world
  Claude Code transcript validation still needs a volunteer tester (synthetic
  fixtures only in issue #62); this amendment records the mapper implementation
  and does not settle unobserved format assumptions.
- Topic docs updated: [schema-proposal.md](../schema-proposal.md) §8,
  [capture-evaluation.md](../capture-evaluation.md) §16,
  [configuration.md](../configuration.md), [doctor.md](../doctor.md),
  [backfill.md](../backfill.md).
- Evidence: issue #62; `internal/capture/claudecode.go`,
  `internal/capture/claudecode_test.go`; `docs/schema-proposal.md` §8.

### 2026-12-29 — issue #51 opt-in orchestrator entries use existing optional fields

- **D10 default unchanged; opt-in uses existing fields:** ADR 0016 adds opt-in
  direct-child orchestrator capture (`orchestratorPromptCapture` default false +
  one matcher list). Captured orchestrator entries carry the existing optional
  `promptOrigin: "orchestrator"` value and the existing optional
  `conversation.parentId` (parent top-level session id) while
  `conversation.id` stays the child session id (child conversations stay linked,
  not merged; never invented links). Copilot/Claude Code mapping is unchanged
  (still excluded).
- **No schema version bump or new optional field:** writer schema stays
  `promptpacket-log/0.2`; the closed v1 optional-field list is unchanged, and
  matcher-only metadata (session title, responding agent) is never stored in the
  schema. Existing readers/validation already accept `promptOrigin: "orchestrator"`
  and `conversation.parentId`; old logs parse unchanged. Redaction runs at
  capture before storage for opted-in entries exactly as for human prompts.
- Evidence: issue #51; [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md);
  `internal/logschema` (unchanged validation), `internal/capture/mapper.go`,
  `internal/capture/orchestrator_capture_test.go`;
  [schema-proposal.md](../schema-proposal.md) §5.1/§5.2/§8.

### 2026-12-31 — D4 reasoning-tail capture default 2000 with render-side display truncation (issue #69)

- **D4 capture default changes to 2,000 characters:** `reasoningTailLength`
  keeps its absolute capture-length semantics and existing `-1..10000` range
  (`0`/`-1` = whole redacted reasoning text; org policy bounds can cap lower),
  but its built-in default changes `180` -> **2000** so the note stores a
  longer redacted reasoning tail for review and mining. Capture still redacts
  first, then truncates the redacted tail at a word boundary (the cut advances
  to the next word start instead of starting inside a word; when there is no
  next word start inside the window — a single long token or only trailing
  whitespace to the end of the text — it falls back to the exact last-N-rune
  suffix; text at or under N runes is unchanged), still using the bounded raw
  reasoning suffix
  (`max(2*N+512, 1024)` runes) before redaction; `redact-then-truncate` and the
  never-store-raw rule are unchanged.
- **Render decides display length:** Markdown rendering (`review-table`) now
  truncates the already-redacted stored tail further to per-view display
  limits (table floor 180 / scale 100% / ceiling 1000; list 500), cut at a word
  boundary, with the deterministic scaling formula and pipeline environment
  variables recorded in
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md) and
  [review.md](../review.md). The full captured tail stays in the note.
- **No schema change:** the optional `reasoningTail` field semantics,
  validation, writer schema version (`promptpacket-log/0.2`) and readers are
  unchanged; no schema bump. `extract` output and the structured `--json`
  report keep the full stored tail.
- Evidence: issue #69; [configuration.md](../configuration.md#canonical-settings-table);
  [schema-proposal.md](../schema-proposal.md) §5.1/D4/§8;
  `internal/reasoningtail`, `internal/config`, `internal/capture`,
  `internal/reviewtable`.

### 2027-01-01 — issue #93 same-commit note merge uses existing container stream semantics (no schema change)

- **Same-commit two-author merge semantics:** when explicit notes publication
  reconciles one target commit annotated by both local and remote authors, the
  differing note payloads are kept together as a valid stream of existing
  `{"entries":[...]}` containers separated like native git-notes concatenation
  (deterministic exact-container union: duplicate identical containers are
  omitted and remaining containers are ordered deterministically by content;
  non-container notes fall back to a deterministic blank-line concatenation
  preserving both bodies). Readers already parse a stream of containers and
  flatten/deduplicate entries by the `(conversation.source, conversation.id,
  entryId)` triple, so `extract`, `history`, `review-table` and backfill readers
  read every author's entries from the merged note without any parser change.
- **No schema or version bump:** `promptpacket-log/0.2` remains the writer
  version and the container/entry schema is unchanged; per-entry self-describing
  versioning and the existing concatenated-container acceptance rule cover the
  merged note (no new envelope version, no new optional field). A merged note
  body is a new blob/tree/commit under `refs/notes/promptpacket`, never a
  rewrite of existing note objects.
- Evidence: issue #93; `internal/publish` (`mergeNoteBodies`, tree merge),
  `internal/logschema` (`ParseStream`, `Dedupe`); [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  2027-01-01 issue #93 amendment; [transport.md](../transport.md#explicit-notes-publication-promptpacket-publish).
