# Normalized prompt-log schema — proposal (issue #2)

*Status: **Proposed schema, decisions recorded** — drafted 2026-12-26. V1
versioning choices (`promptpacket-log/0.1`, non-breaking/optional-additive
bumps minor, generic `[REDACTED:secret]`) were approved 2026-12-26; D1–D12
decisions were recorded 2026-12-27 (see §7 and §10). Writer schema version is
now `promptpacket-log/0.2` (2026-12-27, issue #25): additive optional
per-entry branch attribution (`branch`, `branchBasis`); readers accept legacy
`promptpacket-log/0.1` and `0.2` without warning. This document is the schema
design and decision record; the implementation lives in `internal/logschema`,
`internal/transport` and `internal/reviewtable` (issue #2 itself added no
implementation code). [ADR 0002](adr/0002-capture-integration.md) was accepted
2026-12-26; this document derives the schema from the overlaps and disagreements
between the capture sources surveyed below; where they disagree, the decision is
recorded in
[Disagreements and decisions requested](#7-disagreements-and-decisions-requested)
rather than silently chosen. Recorded in
[ADR 0004](adr/0004-prompt-log-schema-and-versioning.md).*

## 1. Recommendation in brief

- **Core schema** (required on every log entry): redacted prompt text (typed
  placeholders), human-readable model name + version (or an explicitly marked
  unresolved raw id), conversation identity and ordering, timestamp, and a
  per-entry schema version.
- **Optional schema** (absent unless the capture source exposes it cheaply, never
  blocking): reasoning effort, reasoning tail (capture keeps the last 2,000
  characters by default, configurable, redacted like prompts and truncated at a
  word boundary; Markdown rendering truncates the stored tail further to
  per-view display limits; omitted entirely when `reasoningTailCapture` is
  false — no schema change), per-message model sequence (`messageModels`),
  files changed, token/context metrics, outcomes, an optional prompt-origin
  label for orchestrated work, and optional per-entry branch attribution
  (`branch`/`branchBasis`).
- **Entry, not note, is the unit of grouping and versioning.** Every entry is
  self-describing (conversation key, order, timestamp, schema version), so a
  conversation survives being split across commits, branches, worktrees, notes
  and PRs/stories.
- **Conversation identity is scoped to `(source, native session id)`** and is
  never derived from branch, worktree, commit or PR. Subagent/child sessions
  link via an optional parent conversation id only where the source exposes a
  reliable link.
- **Two independent versions:** one product semver (`0.x.y`) for binary +
  wrappers + skill (pinned per repo, release = tag), and a per-entry log-schema
  version (current writer `promptpacket-log/0.2`; legacy `0.1` accepted) that
  readers use per entry because notes outlive binaries.
- **12 disagreement items** (D1–D12) have recorded decisions (2026-12-27, §7);
  D13 (branch attribution, 2026-12-27, issue #25) adds the optional
  `branch`/`branchBasis` fields and the 0.2 minor bump; see §7. The V1
  versioning choices (identifier `promptpacket-log/0.1` and the
  optional-additive bump rule) were approved 2026-12-26; the 0.x /
  bump-minor-on-breaking rules were already settled.

## 2. Evidence and method

Reused evidence from [capture-evaluation.md](capture-evaluation.md) (issue #3,
checked 2026-12-26) and did targeted additional source checks on 2026-12-26 by
reading upstream files at the branches named below (not pinned to a commit; treat
as snapshots). No live agent sessions were run for this survey, and no raw prompt
content was read or recorded.

| Ref | Source checked (2026-12-26) | Grounds |
| --- | --- | --- |
| [E] | Entire CLI — [`api/checkpoint/metadata.go`](https://github.com/entireio/cli/blob/main/api/checkpoint/metadata.go), [`interfaces.go`](https://github.com/entireio/cli/blob/main/api/checkpoint/interfaces.go) at `main`; docs via [capture-evaluation.md](capture-evaluation.md) §2–§4 | Entire checkpoint metadata, session prompt text, token usage, summary, redaction |
| [S] | SpecStory CLI — [`pkg/spi/schema/types.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/spi/schema/types.go), [`docs/SPI-SESSION-DATA-SCHEMA.md`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/docs/SPI-SESSION-DATA-SCHEMA.md) at `dev` | Normalized `SessionData` shape, usage union, thinking/thinking-metadata |
| [SC] | SpecStory `copilotide` provider — [`COPILOTIDE-FORMAT.md`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/copilotide/COPILOTIDE-FORMAT.md), [`types.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/copilotide/types.go), [`agent_session.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/copilotide/agent_session.go) at `dev` | VS Code/Copilot session format and mapper |
| [SO] | SpecStory `opencode` provider — [`OPENCODE-FORMAT.md`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/opencode/OPENCODE-FORMAT.md), [`agent_session.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/opencode/agent_session.go) at `dev` | OpenCode 2.x SQLite session format and mapper (verified by provider against OpenCode 2.0.14) |
| [SL] | SpecStory `claudecode` provider — [`agent_session.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/claudecode/agent_session.go), [`jsonl_parser.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/claudecode/jsonl_parser.go), [`provider.go`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/claudecode/provider.go) at `dev` | Claude Code JSONL transcript shape and mapper |
| [W] | Real Windows 11 run in [capture-evaluation.md](capture-evaluation.md) §9 (SpecStory CLI v2.17.0 `copilotide` sync, 2026-12-26) | Observed markdown output: `**User (timestamp)**`, `**Agent (model timestamp)**` with `copilot/auto`, Thought Process blocks, `[REDACTED:generic-credential-uri]` |
| [C] | [capture-evaluation.md](capture-evaluation.md) (2026-12-26) | Prior comparison of both tools, redaction behaviour, limitations and open items |

Native OpenCode, VS Code/Copilot and Claude Code rows are grounded in
SpecStory's format specifications and parser code for those native formats
(the OpenCode spec was verified by the provider against OpenCode 2.0.14; the
Copilot spec says every claim is backed by the shipped parser and captured
data); this survey did not open live native session files or databases or run
a live agent.

**Second Copilot source (added 2026-12-28, [ADR 0015](adr/0015-copilot-cli-session-store-and-backfill.md)):**
newer VS Code Copilot agent-host sessions are stored in the Copilot CLI
session store (`~/.copilot/session-store.db`: SQLite tables `sessions`,
`turns`, `session_files`, `assistant_usage_events`) rather than legacy
`workspaceStorage/chatSessions`, with sibling
`session-state/<session-id>/events.jsonl` carrying decoded
`assistant.message.reasoningText`. The `copilot` provider reads turns as
`copilot`-sourced conversations: `user_message` prompt text (redacted before
storage), turn `timestamp` (completion time), model (`assistant_usage_events.model`),
dedicated `reasoningEffort` (`assistant_usage_events.reasoning_effort`), per-turn
file evidence (`session_files`) and optional redacted `reasoningTail` from the
session-state events (never `turns.assistant_response`; opaque/encrypted
reasoning ignored). Token `usage` and `outcomes` stay absent.

Every cell below is backed by [E], [S], [SC], [SO], [SL], [W] or [C] unless
marked **unverified**. This survey did not exercise a live IDE, a live Claude
Code install, or a live OpenCode database.

## 3. What each source exposes (comparison tables)

### 3.1 Core fields

| Field | Entire [E] | SpecStory `SessionData` [S] | SpecStory markdown output [W] | OpenCode native [SO] | VS Code/Copilot native [SC] | Claude Code native [SL] |
| --- | --- | --- | --- | --- | --- | --- |
| Redacted prompt text | Session-level joined prompt text: `SessionContent.Prompts string` (backed by `prompt.txt`, path in `SessionFilePaths.Prompt`); write side takes `WriteOptions.Prompts []string`; redacted before persisting; no per-prompt objects/timestamps in metadata; redacted full JSONL transcript alongside | User `Message.content[].text` (content parts); exchanges/messages, stable IDs when source gives them; `Exchange.Metadata.openedBySpecStory` flags prompts SpecStory injected (greeting/transcript) rather than a user typing | `**User (timestamp)**` sections, already redacted; no per-prompt IDs or structured fields | `session_message` `type:"user"` → `data.text` (slash commands expanded before storage, command name lost); `files[]` attachments (bodies not rendered); `shell` (`!command`) is user-typed but not a model prompt; `synthetic`/`compaction`/`idle` are scaffolding | `requests[].message.text` (plus optional `parts`); one request block = one user prompt + response; `confirmation` items inside `response` are answered prompts, not separate requests | JSONL `type:"user"` records, `message.content` text blocks; tool-result-only records and `isSidechain` user records are not human prompts (SpecStory folds sidechain records into agent messages); warmup filtered; `type:"summary"` is a title/summary, not a prompt |
| Prompt identity / entry unit | Session-level joined prompt text (no per-prompt objects in metadata); `TurnID` correlates checkpoints of one agent turn; checkpoint per commit | `Exchange.exchangeId` + `Message.id`; exchange ID format provider-defined (Claude: `sessionId:index`); message IDs when the source gives them | None per prompt (headings only) | Record `id` (`msg_…`), `session_id`, `seq`; each user row is one record | Request `requestId`; current provider code pairs metadata tool calls with response invocations by exact ID after stripping the `__vscode-<n>` suffix, falling back to positional order for older UUID-style sessions (`COPILOTIDE-FORMAT.md` §3.5 lags, describing only positional matching) | Record `uuid` + `parentUuid`; duplicates eliminated by `uuid` keeping earliest timestamp |
| Model name + version | `Metadata.Model` one model string per session/checkpoint (always written, empty when unknown); subagent task record has no model field | `Message.model` per agent message; `copilotide` uses `request.modelId`, overridden by `autoModeResolution` when present (tested Feb-2026 sessions emitted unresolved `copilot/auto`); `opencode` uses assistant step model ref; `claudecode` uses `message.model` | Printed in agent heading (`**Agent (model timestamp)**`); observed `copilot/auto` unresolved [W] | Assistant step `model {id, providerID, variant}`; `model-switched` lifecycle record exists | Per request `modelId`; auto mode is stored as `copilot/auto` and may be resolved by an `autoModeResolution` response item when present | `message.model` per assistant message (raw model id string) |
| Conversation / session grouping | Checkpoint `SessionID`, `TurnID` across checkpoints/commits, `PreviousCheckpointID`; checkpoint can reference multiple sessions (`Sessions[]`, session-index readers); subagent tasks stored under checkpoint | `SessionID` + provider id + ordered `Exchanges`; `Slug`, `WorkspaceRoot`, `Notes` (content the provider could not recover) | One file per session (timestamped filename, session comment metadata) | `session_v2.id`; `parent_id` for subagent child sessions (child sessions are not listed on their own); `directory` is the project association; `project` table not used for matching | `sessionId` under a per-workspace `workspaceStorage/<id>/chatSessions/` directory (`workspace.json`); no subagent/parent link found in the format doc | `sessionId`; parser merges DAGs sharing a `sessionId` (resumed sessions); `isSidechain`/`parentUuid` mark subagent conversation; `cwd` for workspace; `summary` attached to prior record |
| Ordering | Session-level joined prompt text order (`prompt.txt`); checkpoint order via `CreatedAt`/`PreviousCheckpointID`/`TurnID`; `CheckpointTranscriptStart` = transcript line offset | Ordered exchanges → ordered messages; `id`s; timestamps optional | Document order | `session_message.seq` within session (sparse; gaps are normal; order by `seq`) | `requests[]` order; `.jsonl` envelopes applied in order (`kind 2` appends, not replaces); tool invocations deduped keeping first position/last data | Parent/child DAG flattened ordered by timestamp, ties broken by JSONL append order; resumed sessions merged by `sessionId` |
| Timestamps | `Metadata.CreatedAt` per checkpoint (Go time); no per-prompt timestamp in metadata (they exist only inside the native/full transcript) | `createdAt`/`updatedAt` (ISO 8601), exchange `startTime`/`endTime` optional, message `timestamp` optional; Claude `createdAt` = earliest record timestamp | Timestamps in headings and filename | `session_v2.time_created`/`time_updated`, `session_message.time_created`/`time_updated`, assistant `time.{created,streamed,completed}` — Unix ms | Composer `creationDate`/`lastMessageDate`, request `timestamp` — epoch ms | JSONL `timestamp` string (ISO 8601); exact offset/precision handling **unverified** |

### 3.2 Optional fields

| Field | Entire [E] | SpecStory `SessionData` [S] | SpecStory markdown output [W] | OpenCode native [SO] | VS Code/Copilot native [SC] | Claude Code native [SL] |
| --- | --- | --- | --- | --- | --- | --- |
| Reasoning / thinking text | Full redacted JSONL transcript retains native thinking; metadata has no normalized thinking field (`Summary` is an AI summary, not reasoning) | `ContentPart{type:"thinking"}` per agent message: `copilotide` extracts it from `toolCallRounds[].response` narration via `ExtractThinkingFromMetadata` (deduped; the `kind:"thinking"` response item itself is an opaque blob); `opencode` reasoning parts with non-empty text only (encrypted-only skipped); `claudecode` thinking blocks with non-empty text preserved (JSONL records deduped by `uuid`; thinking-signature handling **unverified**) | Collapsible `Thought Process` `<details>` blocks [W] | Assistant content part `type:"reasoning"` with `text` and `state.reasoningEncryptedContent`; some providers expose only the encrypted blob with empty `text` | `response` item `kind:"thinking"` is an opaque blob, not rendered; `result.metadata.toolCallRounds[].response` carries visible streamed narration | `message.content[]` `type:"thinking"` blocks preserved with non-empty text; duplicate JSONL records deduped by `uuid`; thinking-signature handling **unverified** |
| Reasoning effort | Not found | Not found in `SessionData` or checked provider mappings | Not present | No effort field; model ref has a provider-specific `variant` (not documented as effort) | Not found | Not found |
| Files changed | `Metadata.FilesTouched []string` (files modified during session/checkpoint); subagent task record `Files` | No single list: per-message `pathHints` plus write/edit `Tool` info; needs aggregation (real markdown showed `Edit: <file>` summaries) | Tool/edit summaries in collapsible blocks; not structured | Tool parts `write`/`edit` carry `path`; `edit` `metadata.files[]` has patch/additions/deletions; no session-level list | Optional `chatEditingSessions/<sessionId>/state.json` (`create`/`textEdit`/`delete`; two schema versions); `response` `textEditGroup`/`notebookEditGroup`; tool invocations | `tool_use` write/edit/multiedit calls; `toolUseResult.filePath`; no single list |
| Token / context metrics | `TokenUsage` per checkpoint + `SessionTokenUsage` running total + `SessionMetrics` (hook-provided duration, turns, context usage) + `TaskRecord.TokenUsage`; also `Redaction` counts | `Message.usage` union; provider table covers claude/codex/gemini/droid; `opencode` provider maps assistant tokens; `copilotide` usage mapping not found in checked provider/types | None rendered in observed output [W] (general **unverified**) | Assistant step `tokens {input, output, reasoning, cache.read, cache.write}` and `cost`; per step; session export requires `info.tokens`/`info.cost` | No usage field found in `types.go` or format doc (**unverified** whether newer VS Code adds one) | `message.usage` per assistant message: `input_tokens`, `output_tokens`, `cache_creation_input_tokens`, `cache_read_input_tokens` |
| Outcomes | `Summary.Outcome`/`Intent`/`Learnings`/`Friction`/`OpenItems` (AI-generated checkpoint summary); `Kind` review/investigate flags; not a normalized acceptance/test/merge outcome | Not found | Not found | Turn lifecycle only: `idle.outcome` (`succeeded`/`failed`/`interrupted`), assistant `finish`/`error`, shell `status`/`exit`, `compaction` status | `confirmation`/`warning`/`undoStop` items; no task outcome | Tool result success/error inside content; no normalized outcome |

### 3.3 Format, extras and redaction

| Field | Entire [E] | SpecStory `SessionData` [S] | SpecStory markdown output [W] | OpenCode native [SO] | VS Code/Copilot native [SC] | Claude Code native [SL] |
| --- | --- | --- | --- | --- | --- | --- |
| Format / schema version marker | `CLIVersion` per checkpoint; strategy; no transcript schema version | `schemaVersion` required, must be `"1.0"`; `provider.version`; published JSON Schema (`session-data-v1.json`) | No schema version marker observed [W]; comment metadata/headings only (**unverified** for other releases) | `session_v2.version` = OpenCode version that created the session; DB schema verified for 2.0.14+; no message schema version | Composer `version` int; `state.json` `Version` int (v1/v2); JSONL envelope `kind` 0/1/2 (unknown kinds skipped) | None seen in JSONL; record `type` discriminates shapes |
| Redaction | Multi-tier before writing git objects (entropy >4.5, betterleaks, goredact, provider shapes, DB URIs, shell-stdin, credential values); placeholders bare `REDACTED`; pasted images raw by default; blanks attached request text | betterleaks default ruleset on markdown/cloud; placeholders `[REDACTED:<rule-id>]`; no context-keyword/entropy/image tier exposed; in-memory `SessionData` is pre-redaction | Observed `[REDACTED:generic-credential-uri]` (4 occurrences) [W] | Raw native store; source-side redaction not found in checked docs/types/snapshots (**unverified**) | Raw native store; source-side redaction not found in checked docs/types/snapshots (**unverified**) | Raw native store; source-side redaction not found in checked docs/types/snapshots (**unverified**) |
| Source-only extras worth noting | Redaction counts; AI `Summary`; `ReviewPrompt`; `SkillEvents`; `CrossRepo`; `CheckpointsCount`/`SaveStepCount`; branch; task records | `Notes[]`; `Slug`; `WorkspaceRoot`; `Tool.formattedMarkdown`; `isSidechain` metadata; provider version | — | `title`, `slug`, `directory`, `parent_id`, `version`; assistant `agent`/`finish`/`error`/`cost`; `compaction` summary; shell records; `model.variant` | `name`/`customTitle`, `isImported`, `chatEditingSessions`, `autoModeResolution`, workspace storage | `summary`, `cwd`, `isSidechain`, `parentUuid` |

**Boundary:** both borrowed tools expose more than this schema needs (full
transcripts, tool output/inputs, subagent transcripts, images, AI summaries).
The schema deliberately extracts only the fields above; mappers must not copy
tool inputs/outputs, full transcripts, or binary/image data into the log.
That is both an extra-redaction-surface decision and a size decision.

## 4. Proposed core schema

One **entry** = one prompt event in one conversation (a top-level/human prompt by default; deeper nested/orchestrator prompt events only when configured — see §5.2 and D10). Every required field below is written for every entry by every harness mapper.

| Field | Type | Rule |
| --- | --- | --- |
| `schemaVersion` | string | Version of the entry schema: current writer stamps `promptpacket-log/0.2` (2026-12-27, issue #25); legacy `promptpacket-log/0.1` (approved 2026-12-26) remains accepted without warning; see §6 and V1 in §7. Stamped on every entry; readers parse each entry by its own version. |
| `entryId` | string | Stable identifier of the prompt entry **within its conversation** (not guaranteed globally unique). Use the source-native prompt/exchange/message id when exposed; otherwise a deterministic id derived from conversation + sequence (e.g. `conversationId#sequence`). The entry identity used for ordering ties and de-duplication is the full triple `(conversation.source, conversation.id, entryId)`, never `entryId` alone. |
| `conversation` | object | Grouping identity: `source` = harness/provider id (`copilot`, `opencode`, `claudecode`, distribution-qualified if relevant); `id` = native session id; optional `parentId` = native parent conversation id only when the source exposes a reliable link (§5). |
| `sequence` | integer >= 1 | Normalized 1-based ordinal position of this prompt within its conversation in the source's authoritative conversation order (no timestamp sorting). Ordering key within a conversation. OpenCode emitted prompts are contiguous within captured conversation state; Copilot uses the 1-based source `requests[]` position, so gaps are accepted when empty/excluded requests or entries not attributed to this repository are skipped (see §8). Sequence values are stable source-order positions, never renumbered per repository note. |
| `timestamp` | string | RFC 3339 UTC timestamp of the prompt, at millisecond precision when the source has milliseconds. Where the source exposes no prompt-level time, the enclosing exchange/checkpoint time is used and flagged with optional `timestampBasis` (see D7). |
| `prompt` | string | The **redacted** prompt text. Raw prompt text is never stored; the mapper redacts in memory before producing the entry. Placeholder format below. |
| `model` | object | Primary display model: the model of the first/primary assistant message answering the prompt. `name`: required non-empty human-readable display name (e.g. `Claude Sonnet`, `GPT-4o`), except when `unresolved: true` it holds the raw source id verbatim (e.g. `copilot/auto`). `version`: required non-empty when the version is separable from the name and `unresolved` is not true (e.g. `4.5`); omitted when the version is embedded in `name` (e.g. `GPT-4o`) or when `unresolved: true`. `rawId` (required, always written): source identifier verbatim. `unresolved` (optional boolean): true only when no human-readable mapping exists; then `version` is omitted and rendering must visibly mark the model unresolved. Model is recorded per message/step (D2); `model` is the entry's display model, `messageModels` holds the per-message sequence when exposed. Mapping raw ids to name/version is a per-harness mapper concern (D1). |

### 4.1 Placeholder format in `prompt`

- Placeholders are inline text with the shape `[REDACTED:<type>]` when a type
  is cheaply distinguishable (decided 2026-12-27: typed placeholders are
  optional, not worth significant complexity); otherwise generic
  `[REDACTED:secret]` (approved 2026-12-26) is used. The vocabulary itself is
  owned by the redaction policy, not by this log schema.
- Only placeholders produced by our capture-time redaction layer exist in the
  entry. Borrowed-tool placeholders (`[REDACTED:<rule-id>]` from SpecStory,
  bare `REDACTED` from Entire) are never copied through; if such text appears in
  captured content, it goes through our redaction layer like any other text.
  Upstream rule ids are not stored as a second placeholder syntax (audit metadata
  only if cheap; D9).
- No raw value, no partial value, and no ciphertext is stored in or alongside a
  placeholder. Typing is useful for review signal; generic typing is acceptable
  where formats are indistinguishable.

### 4.2 What every mapper must produce

Every harness mapping produces all seven core fields. Two core fields are the
"must not silently degrade" ones — model identity and conversation identity —
and both have decisions recorded in §7 (D1, D2, D10); model identity is recorded
per message via `messageModels` when the source exposes it (D2).

## 5. Proposed optional schema, orchestration and log shape

### 5.1 Optional fields

Optional fields are populated **only when the borrowed capture layer exposes
them without extra parsing work or API calls**, are absent otherwise, and never
block capture, commit, or review. Readers ignore unknown optional fields. Absence
representation is D8; per-field population rules are below.

| Field | Shape | Population rule | Where it comes from |
| --- | --- | --- | --- |
| `reasoningEffort` | string | Only when a source exposes a dedicated effort value; never inferred from model name/variant. Populated from Copilot CLI `assistant_usage_events.reasoning_effort` (2026-12-28, ADR 0015 / ADR 0004 amendment); absent for sources that do not expose effort (D3, originally "absent until a source exposes it"). Claude Code JSONL exposes no authoritative effort field, so `claudecode` leaves it absent. | Copilot CLI session store `assistant_usage_events.reasoning_effort` |
| `reasoningTail` | string | Last N characters of the redacted reasoning text (`reasoningTailLength`; capture default 2000, configurable; `0`/`-1` = whole), **redacted in memory first, then truncated at a word boundary**, never storing full reasoning or raw reasoning. Render-time Markdown display may show less (per-view display limits); the stored field, `extract` output and `--json` report retain the captured tail. Populated only when the source exposes non-empty decoded reasoning text cheaply; absent when reasoning is encrypted-only or only an opaque blob exists (D4, approved; 2026-12-31 update). | SpecStory `thinking` parts; native OpenCode reasoning text; Claude Code thinking blocks |
| `messageModels` | array of model objects | Per-message/per-step assistant model sequence in response order when the source exposes it; each element has the same shape as core `model` (`name`, always-written `rawId`, optional `version`/`unresolved`). Records mid-turn/mid-session model switches; `model` stays the first responding model for display (D2, decided 2026-12-27). | SpecStory per-message model; OpenCode per-step/model-switched; VS Code per-request `modelId`; Claude `message.model` |
| `filesChanged` | array of strings | Repo-relative paths of files written/edited/deleted in response to the prompt, when cheaply derivable from write/edit tool data or an explicit list; reads/existing `pathHints` alone do not qualify. Semantics/session fallback decided in D5. | Entire `FilesTouched` (session-level), OpenCode edit tool metadata, VS Code edit ops, Claude tool calls, SpecStory tool/path-hint aggregation |
| `usage` | object: optional integer fields `inputTokens`, `outputTokens`, `cacheReadTokens`, `cacheWriteTokens`, `reasoningTokens`, and an unambiguous context metric if one exists | Only fields the source actually reports are present; never zero-filled; no cross-source summing. Missing/per-vendor fields stay absent. Names/granularity/scope label decided in D6; cost stays out of v1. | OpenCode assistant step tokens/cost; Claude `message.usage`; SpecStory `Message.usage` where present; Entire checkpoint/session token usage |
| `outcomes` | array/object of bite-size facts (e.g. tests passed, merged clean, rework) | Only if a source or hook produces it for free; never synthesized from AI summaries or turn-lifecycle status. Decided: absent throughout v1 (D12). | None yet found |
| `promptOrigin` | string enum, proposed `human` / `orchestrator` | Optional orchestration label: set when the source lets the mapper distinguish a human-typed prompt from an orchestrator/subagent-generated prompt; absent when unknown. Nested/deeper prompts are excluded by default per D10 and only included when configured. ADR 0016 opt-in: when `orchestratorPromptCapture` is true and a committed/local matcher rule selects an OpenCode direct child session, matched child prompts are emitted with `promptOrigin: "orchestrator"` and existing `conversation.parentId` (child `conversation.id`, grandchildren never selected); no schema version bump or new field. Transport excludes entries labelled `promptOrigin: "orchestrator"` from attach by default with a count/source warning (issue #26) and includes them only while that effective opt-in matcher is active; entries with `human` or absent still attach. Copilot request entries are labelled `human` (user chat turns; the format exposes no parent/orchestrator signal, see §8); Claude Code human prompts are labelled `human` and sidechain/subagent records are orchestrator-classified and excluded. Review-table renders a conditional Origin column when any orchestrator entry is present. | OpenCode child sessions (`parent_id`), Claude Code sidechain/subagent records; VS Code request entries carry `human` with no orchestrator signal in the format |
| `timestampBasis` | string enum, proposed `prompt` / `exchange` / `checkpoint` | Optional fidelity marker set when core `timestamp` is not the prompt-submission time but the enclosing exchange or checkpoint time (D7); omitted when the timestamp is the prompt's own. | Entire metadata (checkpoint only) and any source lacking prompt-level times |
| `branch` | string (short git branch name, e.g. `main`, `feature/x`) | Optional per-entry branch active when the prompt was typed, set only when known. Attach-time correlation from this worktree's HEAD reflog stamps `branchBasis: "reflog"`; future capture-time stamping uses `branchBasis: "capture"`. Omitted when unknown/absent — never `null` (D8). Validation: trimmed, non-empty, no control chars/whitespace, reasonable git branch shape; errors never echo the value. | Reflog correlation at attach time (D13); capture-time watcher is deferred future capture work |
| `branchBasis` | string enum `reflog` / `capture` / `unknown` | Provenance/marker for `branch`: `reflog` = correlated from this worktree's HEAD reflog at attach time; `capture` = reserved for future capture-time stamping; `unknown` = attribution was attempted and ambiguous/unavailable (first-class value, distinguishable from old logs that omit both). `unknown` requires `branch` absent; `reflog`/`capture` require a valid non-empty `branch`; `branch` without a non-unknown basis is invalid; `branchBasis: "unknown"` alone is valid. Old 0.1 logs omit both fields and parse unchanged. | Issue #25 (D13) |

### 5.2 Orchestrated workflows: multiple coders, worktrees, branches, stories

The scenario: one orchestrator runs several coders in different worktrees and
branches, analogous to several PRs under one user story. The architecture
originally treated the orchestrator as the "human" when it prompts subagents for
the home-use case; D10 now sets the default to top-level/human prompts only,
with deeper/nested levels included only when configured. Worktrees share the git
notes ref ([architecture.md](architecture.md) §3). The schema must keep
conversation grouping intact through that split:

- **Conversation identity is per harness session, scoped by source.** An entry's
  `conversation` key is `(source, native session id)`; it is never derived from
  branch, worktree, commit, PR or repository. Splitting work across worktrees or
  branches therefore cannot split or merge a conversation, and a conversation
  stays one group when its entries appear across commits/branches/PRs.
- **Every entry is self-describing.** A commit note may contain entries from one
  conversation only (typical post-commit case), entries from several
  conversations (multiple sessions contributing to one commit), or only the
  subset of a conversation since the previous commit on that branch. Grouping is
  rebuilt from entry fields (`conversation`, `sequence`), never from note
  boundaries. Consumers de-duplicate on `(conversation.source, conversation.id,
  entryId)` when concatenated notes contain the same entry (e.g. local squash
  concatenation of notes, or a branch shared across worktrees).
- **Ordering survives splitting.** Within a conversation, `sequence` (source
  order) is authoritative across notes and branches; timestamps are secondary.
  A conversation whose entries land in different notes/PRs is re-ordered by
  `sequence`, not by commit history.
- **Branches and worktrees stay additive.** Each branch's post-commit hook
  attaches that branch's entries since its previous commit; coder worktree
  commits do not interfere with each other, and notes are per commit. Merging or
  squash-merging branches concatenates notes on the receiving commit as
  described in the architecture; no conversation key changes.
- **Top-level/human prompts are the default; child conversations stay linked, not merged, where the source exposes a link.** Where the harness reports a reliable parent (OpenCode `parent_id` for child sessions, Claude `isSidechain`/`parentUuid` context, Entire task records), the child can be represented as its own conversation with `conversation.parentId`; where the harness folds subagent turns into the parent conversation, they stay in the parent with `promptOrigin: "orchestrator"` where determinable. Decided 2026-12-27 (D10): **default includes only top-level/human prompts** — nested subagent/orchestrator prompts are noise for review; include deeper/nested prompts only via configuration. Updated 2026-12-29 (issue #51, [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md)): the opt-in is one repo-config matcher list (`orchestratorCaptureRules`) plus the `orchestratorPromptCapture` setting (default false; org policy can force off) and a local per-clone exact-session mirror key; it captures OpenCode **direct child sessions only** (grandchildren are never walked), structurally identified by `parent_id`, and keeps `parentId`/`promptOrigin` metadata for grouping/navigation; folded subagent messages in the parent remain excluded by default unless a future opt-in covers them; never invent a parent link or a conversation id the source did not expose.
- **Story-level grouping is additive at the PR/review layer, not part of
  conversation identity.** Multiple coder conversations under one story
  (multiple PRs/branches) are gathered by the review/extraction layer from the
  PRs/commit ranges (or from shared `parentId` when an orchestrator session is
  itself captured). The schema does not force one conversation id across coders;
  conversation grouping survives because it is preserved per entry while story
  grouping is layered on top.

### 5.3 High-level log shape and commit attachment

Illustrative shape only (not implementation code; field values are placeholders):

```json
{
  "entries": [
    {
      "schemaVersion": "promptpacket-log/0.2",
      "entryId": "<stable id within conversation>",
      "conversation": {
        "source": "opencode",
        "id": "<native session id>",
        "parentId": "<optional, only when source exposes it>"
      },
      "sequence": 1,
      "timestamp": "2026-12-26T12:34:56.789Z",
      "prompt": "Fix the login test … [REDACTED:api-key] …",
      "model": {
        "name": "Claude Sonnet",
        "version": "4.5",
        "rawId": "claude-sonnet-4-5-20250929"
      },
      "promptOrigin": "human",
      "reasoningTail": "…[REDACTED:password]…",
      "filesChanged": ["src/login.ts"],
      "branch": "feature/login",
      "branchBasis": "reflog"
    }
  ]
}
```

- **Entry → conversation:** entries group by `conversation` (`source`, `id`);
  optional `parentId` links child conversations to a parent conversation for
  reading/navigation. `sequence` orders entries inside the group.
- **Conversation → commit note:** the post-commit hook takes the entries since the
  author's previous commit on the branch and writes them into the git note under
  `refs/notes/promptpacket` for that commit. The commit message stays clean;
  the trailer carries the identifiers (session ids, model, prompt count, hash)
  as settled in the architecture. A note is a container of entries; **each entry
  carries its own schema version**, so concatenating notes from different
  binaries/versions never requires one note-level version to describe every
  entry. The container is a minimal JSON document with an `entries` array; an
  envelope version is deliberately not introduced now (the per-entry version is
  the compatibility unit).
- **Cross-note assembly:** the extractor/skill reads the notes for a commit
  range, flattens entries, groups by `conversation`, orders by `sequence`,
  de-duplicates on `(conversation.source, conversation.id, entryId)`, and renders
  the review table (short conversation
  identifier, prompt, model with optional effort in parentheses, optional
  reasoning-tail info). Authors may still edit their own log (trust-based);
  nothing here adds tamper-proofing.

## 6. Versioning proposal

Settled decisions (`architecture.md`, 2026-12-25, and the issue #2 decision):
one product version for binary/wrappers/skill; schema version inside each log
entry; notes outlive binaries; semver, stay 0.x until the schema settles; release
= tag; **breaking schema changes bump the minor version in 0.x**.

**Two independent version numbers:**

1. **Product version (settled)** — one semver `0.x.y` for the binary, all
   wrappers (npm, pip, config pin) and the review skill. Pinned per repo and
   upgraded through reviewed PRs. A release is a git tag `v0.x.y`; changelog is
   GitHub release notes. The binary, wrappers and skill never drift from each
   other.
2. **Log schema version** — stamped on **each log entry (settled)**; approved
   identifier `promptpacket-log/0.1` (`<name>/<major>.<minor>`; distinct from
   the product version so the two cannot be confused). It advances independently
   of the product release: a release may ship a new schema version, and old notes
   keep the schema version they were written with forever. The current writer
   stamps `promptpacket-log/0.2` (2026-12-27, issue #25): optional-additive
   branch attribution fields `branch` and `branchBasis` (§5.1, D13), bumped
   minor for explicit provenance; `promptpacket-log/0.1` remains accepted by
   readers and validation without warning so old logs parse unchanged.

**Rules:**

- The writer stamps the schema version it produces on every entry it writes.
- Readers accept legacy `promptpacket-log/0.1` and `promptpacket-log/0.2`
  without warning (including extraction and review-table rendering); old 0.1
  logs carry no branch fields and render no Branch column.
- Readers read every entry according to that entry's own `schemaVersion`,
  because notes outlive binaries and entries from several binary versions can
  coexist (git history, clones, concatenated notes, teams on different pinned
  versions).
- Breaking schema changes bump the minor version while in 0.x (settled).
- Non-breaking/optional-additive-only changes also bump the minor version
  (approved 2026-12-26, for explicit provenance); readers still ignore unknown
  optional fields inside a known minor.
- Reader rule for an unknown/newer entry schema version: do not drop
  silently and do not crash; render the fields it recognises and surface a
  visible warning that the entry is newer than the reader (schema/skill drift
  must not break review silently). Once the schema reaches 1.0, normal
  major/minor rules apply (optional additive = minor; required/breaking = major).
- Unknown optional fields inside a known minor are ignored, not treated as
  errors. Missing optional fields are never errors.
- No schema-version tags/releases of their own: schema changes are recorded in
  the product release notes alongside the product version.

**V1 (approved 2026-12-26):** the identifier format
(`promptpacket-log/0.1`) and the non-breaking/optional-additive bump choice
above are approved. The 0.x line, breaking-bumps-minor rule, product semver, and
release = tag were already settled.

## 7. Disagreements and decisions requested

Items D1–D13 below record the decisions (2026-12-27); each section keeps its
source evidence and recommendation, with the resolved decision appended. V1
versioning choices were approved 2026-12-26 (see §6 and V1 below).

### D1 — `copilot/auto` and human-readable model identity (core)

- **Sources:** raw provider model ids differ (`copilot/auto`, `claude-sonnet-4-…`,
  OpenCode `{id, providerID, variant}`, Claude `message.model`); the real VS
  Code Copilot run emitted `copilot/auto` unresolved [W]; `autoModeResolution`
  resolves some auto-mode turns but not the tested sessions; Entire exposes one
  model string per session and may write empty when unknown.
- **Disagreement/gap:** the core schema requires human-readable model name +
  version, but no source provides that consistently; some expose only opaque
  routing ids, and Entire is session-level while others are per-message.
- **Recommendation:** mapper table maps known raw ids to human-readable
  `name` (+ `version` when separable); keep `rawId` verbatim; never guess. When
  only an unresolved id is available, set `unresolved: true` and put the raw id
  in `name` with `version` omitted (per §4 model presence rules), rendering it
  visibly as unresolved (e.g. `copilot/auto (unresolved)`) rather than inventing
  a display name; field-check a fresh VS Code session before freezing, and use
  the per-harness fallback parser only if the maintainer requires resolved names.
- **Decision (2026-12-27):** approved as recommended. An explicit unresolved model is acceptable in the review table, and the raw id is always stored (`rawId`; `name` holds the raw id when `unresolved: true`, with `version` omitted).

### D2 — Model granularity: per message vs per session, and model switches

- **Sources:** per-message/per-step model in SpecStory, OpenCode (`model-switched`
  plus per-step model), VS Code (`modelId` per request), Claude Code
  (`message.model`); Entire has one model per session/checkpoint. OpenCode and
  Claude can switch models mid-conversation (and potentially mid-turn).
- **Disagreement:** whether the entry model is per prompt, per assistant
  message, or per session; what to record when one prompt's response uses more
  than one model.
- **Recommendation:** entry-level `model` = model of the first/primary assistant
  step answering that prompt; allow it to vary per entry within a conversation;
  Entire repeats its session model on entries; if multiple distinct models answer
  one prompt, record the first in core `model` and defer a full model sequence to
  a future optional field (do not silently pick without this decision).
- **Decision (2026-12-27):** record model per message/step because models can switch partway through a session or response. `model` remains the first responding model for display and `messageModels` retains the ordered per-message sequence when exposed; mid-turn switches are recorded now, not deferred.

### D3 — Reasoning effort (absent until a source exposes an authoritative value)

- **Sources:** no dedicated effort field in SpecStory `SessionData`, Entire
  metadata, the OpenCode record model (only a provider-specific `variant`), VS
  Code types/format doc, or the Claude parser. Effort is optional and currently
  cannot be populated from those sources.
- **Disagreement/gap:** whether to leave the optional field permanently absent
  for now, or reinterpret `model.variant`/model id suffixes as effort.
- **Recommendation:** leave `reasoningEffort` absent until a source exposes an
  authoritative value; do not synthesize effort from model names or `variant`;
  keep the field reserved and absent (never blocking).
- **Decision (2026-12-27):** approved as recommended. Keep `reasoningEffort` absent until a source exposes a dedicated authoritative value; no inference rule (including OpenCode `variant`).
- **Update (2026-12-28, ADR 0015; ADR 0004 amendment):** the Copilot CLI
  session store exposes a dedicated authoritative per-turn column,
  `assistant_usage_events.reasoning_effort`, so the `copilot` provider now
  populates optional `reasoningEffort` from that column. The no-inference rule
  is unchanged (OpenCode `variant` is still not mapped), and sources without a
  dedicated effort value still omit the field.

### D4 — Partial/encrypted reasoning and the reasoning tail

- **Update (2026-12-31, issue #69 / ADR 0004 amendment):** capture stores a
  longer redacted reasoning tail by default (`reasoningTailLength` default
  **2,000** characters, range still `-1..10000` with `0`/`-1` = whole); the
  capture and render truncations cut at a word boundary, and Markdown rendering
  truncates the stored tail further to per-view display limits (table defaults
  floor 180 / scale 100% / ceiling 1000, list 500) read from pipeline
  environment variables, not configuration settings. `redact-then-truncate`
  and the optional `reasoningTail` schema field/version are unchanged (see
  [review.md](review.md#reasoning-tail-display-truncation-pipeline-environment-variables)
  and [configuration.md](configuration.md)).

- **Sources:** SpecStory copilotide thinking comes from visible tool-call
  narration (deduped), while VS Code's `kind:"thinking"` response item is an
  opaque blob not rendered; OpenCode reasoning parts can be encrypted-only with
  no text; Claude Code preserves thinking blocks but coverage and signature
  handling are **unverified**; Entire keeps thinking only in the raw transcript
  (not normalized). The real
  run had 5 Thought Process blocks [W].
- **Disagreement/gap:** whether partial/visible narration counts as reasoning
  tail, what to do for encrypted-only reasoning, and redaction/truncation order.
- **Recommendation:** populate `reasoningTail` only when decoded non-empty
  reasoning text exists cheaply; take the last ~180 chars (configurable;
  amended 2026-12-31: default 2000 with word-boundary truncation, see the
  2026-12-31 update above) after
  redacting the full reasoning text in memory (never store raw or full
  reasoning); omit the field for encrypted-only/opaque-only cases (optionally a
  presence flag without ciphertext, but do not store ciphertext); do not treat
  visible narration as hidden reasoning unless the maintainer accepts it.
- **Decision (2026-12-27):** approved as recommended. Populate `reasoningTail` only from cheaply available decoded non-empty reasoning text; redact full reasoning in memory first, then take the last ~180 characters (configurable, default 180 at the time of this decision; capture default is 2000 with word-boundary truncation and render-time display truncation per the 2026-12-31 update above); omit for encrypted-only/opaque-only reasoning. Visible narration-derived thinking may populate the tail where it is the cheaply available non-empty reasoning text, but is not represented as hidden reasoning.

### D5 — Files-changed semantics, granularity and aggregation

- **Sources:** Entire gives a direct `FilesTouched []string` per session/
  checkpoint (subagent `TaskRecord.Files`); OpenCode has per-tool edit metadata
  (`metadata.files[]` with patch/additions/deletions); VS Code has optional
  `chatEditingSessions` operations plus `textEditGroup` items and tool calls;
  Claude has write/edit tool calls with `toolUseResult.filePath`; SpecStory
  exposes only per-message `pathHints` plus write/edit `Tool` info, so it needs
  aggregation.
- **Disagreement:** "files changed" vs "files touched" (Entire's list may include
  files merely modified/touched; path hints include reads); per-entry vs
  per-session/commit granularity; relative roots; renames/deletes.
- **Recommendation:** optional `filesChanged` per entry = files written, edited,
  created or deleted in response to that prompt, aggregated from write/edit
  operations, repo-relative when the workspace root is known; do not use read
  path hints; Entire's session-level list is attached at conversation scope (or
  repeated per entry only if the maintainer accepts coarse granularity) and
  marked as such; absent when only path hints exist.
- **Decision (2026-12-27):** approved as recommended. Per-entry `filesChanged` = files written/edited/created/deleted in response to the prompt (changed, not merely touched), aggregated from write/edit operations, repo-relative when workspace root is known; do not use read path hints; Entire's session-level list attaches at conversation scope and is marked as such (not repeated per entry); absent when only path hints exist.

### D6 — Token/context metric variance and field naming

- **Sources:** SpecStory `Message.usage` is a union whose populated fields differ
  by provider (cache input has three different names: `cacheReadInputTokens`,
  `cachedInputTokens`, `cachedTokens`; plus `reasoningOutputTokens`,
  `thoughtTokens`, `thinkingTokens`, `toolTokens`); the schema doc's coverage
  table lists claude/codex/gemini/droid, the OpenCode provider maps assistant
  tokens, and copilotide usage was not found; Entire has per-checkpoint
  `TokenUsage`, a `SessionTokenUsage` running total, hook-provided
  `SessionMetrics` (context usage) and per-subagent usage; OpenCode has per-step
  `{input, output, reasoning, cache.read, cache.write}` and cost; Claude has
  four `message.usage` fields; VS Code had no usage field found (**unverified**
  for newer versions).
- **Disagreement:** which token fields are common, how to normalize differently
  named cache fields, per-entry vs session-total vs running total vs context
  metrics, and whether cost is part of the schema (it is not in the settled
  optional list).
- **Recommendation:** optional `usage` with only unambiguous normalized fields
  (`inputTokens`, `outputTokens`, `cacheReadTokens`, `cacheWriteTokens`,
  `reasoningTokens`) populated per source, never zero-filled and never summed
  across incompatible granularities; cache-name mapping is explicit in the
  mapper, not guessed in the schema; per-entry usage where the source gives
  per-step usage, session/checkpoint metrics where it only gives totals with a
  scope label; context metrics only when an unambiguous value exists; keep cost
  out of v1 unless the maintainer wants it.
- **Decision (2026-12-27):** approved as recommended. Optional `usage` uses only the normalized unambiguous fields (`inputTokens`, `outputTokens`, `cacheReadTokens`, `cacheWriteTokens`, `reasoningTokens`), populated per source, never zero-filled or summed across incompatible granularities; cache-field mapping is explicit in the mapper; per-entry usage where per-step data exists, session/checkpoint metrics with a scope label where only totals exist; context metrics only when unambiguous; cost stays out of v1.

### D7 — Timestamps, ordering and timezone

- **Sources:** VS Code and OpenCode use epoch/unix milliseconds; Claude Code uses
  ISO 8601 strings; SpecStory uses ISO 8601 strings with optional fields; Entire
  metadata has only checkpoint `CreatedAt` (no per-prompt timestamp; native
  transcript has them). Ordering authority differs: VS Code `requests[]` order;
  OpenCode sparse `seq`; Claude parent/child DAG with timestamp + append-order
  tiebreak; SpecStory exchange order; Entire prompt-list/checkpoint order.
- **Disagreement:** (a) missing per-prompt timestamps for Entire metadata;
  (b) ordering by timestamp vs native sequence; (c) timezone and precision
  normalization; (d) whether an entry timestamp is prompt-submit, response,
  checkpoint write, or commit time.
- **Recommendation:** order primarily by normalized `sequence` (source-native
  conversation order), never re-sort by timestamp; store timestamps as RFC 3339
  UTC with source precision (ms where the source has ms); entry `timestamp` =
  prompt submission where exposed, otherwise enclosing exchange/checkpoint time
  with optional `timestampBasis` (`prompt`/`exchange`/`checkpoint`) so the
  fallback is visible and never mistaken for prompt time; do not store local
  offsets in the normalized value.
- **Decision (2026-12-27):** approved as recommended. Order primarily by normalized narrative/source sequence, never re-sort by timestamp when sequence identifiers exist; store timestamps as RFC 3339 UTC with source precision (ms where available); entry `timestamp` = prompt submission where exposed, otherwise enclosing exchange/checkpoint time flagged with optional `timestampBasis` (`prompt`/`exchange`/`checkpoint`); do not store local offsets. Timestamps are only a fallback where no sequence/narrative order exists.

### D8 — Optional field absence representation

- **Sources:** all sources omit inconsistently (`omitempty`, empty strings such
  as Entire's model, partial usage unions, encrypted reasoning with empty text,
  optional VS Code state files). Upstream does not distinguish "source never
  exposes this" from "captured but empty" from "capture failed".
- **Disagreement:** schema representation of absence: omitted key, `null`, empty
  string/array, or an explicit availability marker.
- **Recommendation:** omitted key = absent/not captured (including known
  non-exposure by a harness); never emit `null`; emit zero/empty only when the
  source genuinely reports zero/empty; never treat absence as an error or block
  capture/commit/review; keep the optional-field list closed for v1 so consumers
  can rely on "unknown keys are future additions and are ignored".
- **Decision (2026-12-27):** approved as recommended. Omitted key = absent/not captured (including known non-exposure by a harness); never emit `null`; emit zero/empty only when the source genuinely reports zero/empty; absence is never an error and never blocks capture/commit/review; keep the optional-field list closed for v1 so unknown keys are ignored future additions; no explicit availability-marker field.

### D9 — Placeholder typing and upstream rule ids

- **Sources:** our policy is typed `[REDACTED:<type>]` with a generic type
  acceptable; SpecStory emits `[REDACTED:<rule-id>]` (e.g.
  `generic-credential-uri`, observed 4 times [W]); Entire emits bare `REDACTED`
  (labels diagnostic only). In-process SpecStory `SessionData` is pre-redaction,
  so our layer can own the output; Entire's placeholders would be inherited only
  if Entire were used (it is not the recommended capture direction).
- **Disagreement:** should placeholders use our stable type vocabulary, keep
  detector rule ids as types, or carry both; and whether to keep upstream rule
  ids for audit.
- **Recommendation:** normalize all stored placeholders to our type vocabulary
  `[REDACTED:<type>]` with the generic fallback for untyped matches; map
  detector/rule ids into that vocabulary inside the redaction layer (preserve the
  original rule id as audit metadata only if the maintainer wants it, never as a
  second syntax inside prompt text); borrowed placeholders from markdown are
  never copied verbatim and captured literal placeholder-like text is treated as
  ordinary input to our redaction pass.
- **Decision (2026-12-27):** typed placeholders (`[REDACTED:<type>]`) are used where a type is cheaply distinguishable; do not add significant complexity for typing. Generic `[REDACTED:secret]` is acceptable/used otherwise. Stored placeholders normalize to our vocabulary; upstream rule ids are never copied verbatim as a second syntax and are retained only as cheap audit metadata if at all.

### D10 — Conversation grouping for subagents, orchestrator prompts, and multi-session checkpoints

- **Sources:** OpenCode has child sessions via `parent_id` (not listed on their
  own); Claude sidechain/subagent records (`isSidechain`, `parentUuid`) are folded
  into the parent exchange as agent messages by SpecStory; Entire stores subagent
  task records under a checkpoint alongside `SessionID`/`TurnID` and can
  reference multiple sessions per checkpoint; VS Code chat sessions show no
  parent/subagent link; SpecStory `openedBySpecStory` marks injected prompts.
  Human vs orchestrator authorship is not a unified field.
- **Disagreement:** are subagent/child conversations separate conversations or
  part of the parent; are orchestrator-authored prompts included and how are they
  labelled; how are same session ids from different harnesses scoped; how are
  multiple coder sessions grouped under one orchestrator story when no parent
  link exists; how does the session-as-conversation mapping survive Entire's
  checkpoint-per-commit model.
- **Recommendation:** scope conversation key as `(source, native session id)`;
  keep native session identity stable across commits (Entire: session id, not
  checkpoint id; checkpoint per commit is transport, not conversation
  identity); where a reliable parent link exists, child is a separate
  conversation with `parentId`; where the harness folds subagent messages into
  the parent, keep them in the parent and label `promptOrigin: "orchestrator"`
  when determinable; include orchestrator prompts as reviewable prompts
  (architecture treats the orchestrator as the "human"); never invent parent
  links; group multiple coder conversations under a story additively at the
  PR/story/review layer, not by merging ids.
- **Decision (2026-12-27):** default to top-level/human prompts only — nested subagent/orchestrator prompts are noise for review; keep a configurable option to include deeper/nested prompt levels (configuration retained with the repo config). Folded subagent messages in the parent (labelled `promptOrigin: "orchestrator"`) are excluded by default unless deeper levels are configured. Keep `parentId`/`promptOrigin` metadata where cheaply exposed for grouping/navigation and that configuration; where the harness folds subagent messages into the parent, keep them in the parent labelled `promptOrigin: "orchestrator"` when determinable; never invent parent links; story-level grouping stays additive at the PR/story/review layer.
- **Update (2026-12-29, issue #51, [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md)):** the retained opt-in is implemented as one matcher list (`orchestratorCaptureRules`, strict fields `source`/`sessionId`/`title`/`agent`/`matchAll`), gated by `orchestratorPromptCapture` (default false; org policy can force off), plus the local per-clone `promptpacket.captureOrchestratorSession` exact-session key. Structural identification (parent link) permits direct-child OpenCode orchestrator prompts; grandchildren/deeper hierarchy are not captured, and no schema/optional-field change was needed (existing `promptOrigin` + `parentId`). Folded-at-parent messages remain excluded.

### D11 — What counts as a prompt (prompt boundary)

- **Sources:** OpenCode stores expanded slash commands as `user` text (command
  name lost), `!command` as `shell` records, plus `synthetic`, `compaction`,
  `idle`, `agent-switched`, `model-switched` records; Claude JSONL has tool-result
  user records, warmup records, sidechain user records and `summary` records;
  VS Code has `confirmation` items and request blocks; SpecStory flags
  SpecStory-injected prompts (`openedBySpecStory`); Entire prompts are user
  prompts per session (joined session-level prompt text).
- **Disagreement:** which records become entries: shell `!command`s, expanded
  slash-command templates, confirmations, plan-mode/system reminders, compaction
  summaries, warmup/tool-result/sidechain content, or prompts injected by a
  capture tool.
- **Recommendation:** entries are user-typed natural-language prompts (initial,
  follow-ups, corrections, retries), including expanded slash-command prompt
  text when the source stores it that way; exclude tool results, synthetic/
  system/compaction/idle/lifecycle records, warmup messages and tool-injected
  prompts (`openedBySpecStory`); do not count `!` shell commands as model prompts
  (they are terminal actions, not agent prompts); sidechain/orchestrator prompts
  follow D10; document the excluded record types in the mapper contract.
- **Decision (2026-12-27):** user-typed natural-language prompts are the gold standard: entries are user-typed prompts (initial requests, follow-ups, corrections, retries), including expanded slash-command prompt text when the source stores it as user-typed text. Exclude tool results/tool calls, synthetic/system/compaction/idle/lifecycle records, warmup messages, and tool-injected prompts; `!` shell commands are not model prompts. If a source cannot cheaply isolate human-typed prompts, agent-kicked prompts may be included only as close to that standard as possible, labelled with `promptOrigin`, with top-level filtering per D10 default/config; document excluded record types in the mapper contract and avoid polluting the log with tool calls.

### D12 — Outcomes are not exposed by any source

- **Sources:** Entire has an AI-generated checkpoint `Summary` (`Intent`,
  `Outcome`, `Learnings`, `Friction`, `OpenItems`) plus review/investigate flags,
  not a normalized task outcome; OpenCode has turn `idle.outcome` and
  `finish`/`error`/shell exit; VS Code and Claude expose tool-level success/
  error and UI markers; SpecStory has no outcome field.
- **Disagreement/gap:** whether "outcomes" should be absent in v1, or populated
  from AI summaries or lifecycle/error statuses.
- **Recommendation:** keep `outcomes` reserved and absent in v1; do not
  synthesize it from AI summaries, turn-lifecycle outcomes, or tool errors; only
  include bite-size factual outcomes if a source/hook produces them for free
  later.
- **Decision (2026-12-27):** approved as recommended. Keep `outcomes` reserved and absent in v1; do not synthesize from AI summaries, turn lifecycle statuses, or tool errors; only factual free outcomes later.

### D13 — Branch attribution (issue #25)

- **Sources:** harness session files (VS Code Copilot, OpenCode, Claude Code)
  identify the workspace but expose no per-prompt branch field that capture
  reads; attach takes entries since the author's previous commit, so prompts
  typed on branch A ride onto a commit made on branch B. Git records checkouts
  in each worktree's HEAD reflog (timestamps have one-second resolution, expire,
  and detached/rebase intervals are ambiguous), while capture-time stamping
  would need a live prompt-time watcher that hook-time capture does not have.
- **Disagreement/gap:** whether branch should be inferred at attach time from
  the HEAD reflog, stamped at capture time, or omitted; how to represent
  unknown vs pre-feature absence; and what to do with off-branch entries.
- **Recommendation:** add optional per-entry `branch` + `branchBasis` under a
  minor schema bump (`promptpacket-log/0.2`); correlate each pending entry's
  timestamp against **this worktree's** HEAD reflog at attach time with
  conservative unknown outcomes (detached HEAD, missing/expired/unreadable
  reflog, timestamp before oldest record, same-second transition ambiguity,
  unsupported/ambiguous transition syntax, a checkout from an unconfirmed or
  unestablished branch, orphan-switch intervals before a root `commit
  (initial)`, never guessed); branch renames are confirmed old-to-new
  transitions; make `branchBasis: "unknown"` a first-class explicit value and
  omit `branch`, never `null`; keep old 0.1 logs parsing without change; keep
  attribution deterministic between `commit-msg` and `post-commit` so the
  trailer hash matches after the new commit's reflog event exists (the
  post-commit run ignores the commit's own event and reproduces the pre-commit
  unborn view for an orphan initial commit); warn warn-only
  when pending entries span a branch switch or include off-branch entries
  (attributed individually, unknown marked) while attaching all entries — no
  split/hold/drop in this slice, prompts are never lost; surface an optional
  Branch column in review-table when known or explicitly unknown. Capture-time
  stamping (`branchBasis: "capture"`) remains deferred future work (capture runs
  at hook time without a prompt-time watcher): when prompt-time stamping lands,
  capture stamps the current branch and basis `capture` (which attach-time
  attribution preserves instead of overwriting).
- **Decision (2026-12-27):** accepted as recommended. Schema `0.2` additive
  fields; attach-time conservative per-worktree HEAD reflog correlation; branch
  renames (`Branch: renamed refs/heads/<old> to refs/heads/<new>`) are confirmed
  old-to-new transitions, while orphan switches (`git checkout --orphan` logs no
  HEAD reflog line, so a later root `commit (initial)` makes the preceding
  interval ambiguous) and checkouts leaving an unestablished/unborn orphan
  branch resolve to unknown rather than the current branch; explicit `unknown`;
  deterministic shared attribution (trailer hash match, including orphan
  initial commits); warn-only spanning-switch warning; no split/hold/drop yet;
  capture-time stamping deferred as a capture obligation for future capture
  work.

### V1 — Versioning choices (approved 2026-12-26; not a source disagreement; see §6)

- **Already settled (issue #2 and architecture):** semver, stay 0.x until the
  schema settles; breaking schema changes bump the minor version in 0.x; one
  product semver `0.x.y` for binary/wrappers/skill; release = tag; per-entry
  schema version; notes outlive binaries.
- **Approved 2026-12-26:** schema identifier `promptpacket-log/0.1`; and
  non-breaking/optional-additive-only changes also bump the minor version
  (explicit provenance); readers still ignore unknown optional fields within a
  known minor.

## 8. Field-check results and mapper notes (issue #50, 2026-12-28)

The pre-implementation unverified items were checked against live Windows
sessions in issue #50 (details in
[capture-evaluation.md](capture-evaluation.md#15-issue-50-implementation-field-check-and-dependency-approach-2026-12-28)):

- **VS Code Copilot model resolution (resolved):** live requests carry
  `modelId` (`copilot/gpt-5-mini` or `copilot/auto`) and `autoModeResolution`
  response items resolve auto mode when present; unresolved `copilot/auto`
  stays literal with `model.unresolved: true` (no version). The mapper prefers
  the resolved id, then request `modelId`, and falls back to
  `copilot/unknown` unresolved only when a request names no model at all.
  Human-readable display names are `internal/capture` mapper logic; `rawId`
  stays verbatim.
- **VS Code Copilot usage (partially resolved):** some live requests carry
  `result.metadata.promptTokens`/`outputTokens`; mapped to `inputTokens`/
  `outputTokens` only when present (cache/reasoning fields stay absent; never
  zero-filled). Metadata without those keys omits `usage`.
- **Copilotide reasoning:** opaque `kind:"thinking"` items remain opaque and
  are not decoded; the tail is narration-derived from tool-call rounds when
  present (D4 partial/narration-derived rule), redacted then truncated.
- **OpenCode listener/parts schema (resolved with adaptation):** live OpenCode
  2.4.3 stores assistant content parts in the `session_part` table
  (`message_id`, `ordinal`, `type`, `data`) rather than only in
  `session_message.data.content`; the vendored provider subset merges
  `session_part` parts when present and still accepts embedded `content` for
  older databases. `session_v2.directory` is matched case/slash-normalized on
  Windows. `model.variant` is not mapped to `reasoningEffort` (D3: never
  inferred; Copilot CLI populates it from
  `assistant_usage_events.reasoning_effort`, see the Copilot CLI note below).
  Encrypted-only reasoning has empty text and is omitted. Child sessions
  (`parent_id` set) are classified orchestrator and excluded by default.
  `session_v2.title` and per-message assistant `agent` are structural metadata
  available for opt-in matching only (never stored).
- **Opt-in direct-child orchestrator capture (2026-12-29, issue #51, [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md)):**
  default remains human-only (`orchestratorPromptCapture` false; child sessions
  not read). When enabled with a matching `orchestratorCaptureRules` or local
  `promptpacket.captureOrchestratorSession` rule, the OpenCode provider selects
  direct children only (`parent_id` is a top-level session id; grandchildren are
  never queried), matches rule fields against source, child session id, session
  title glob, responding agent glob or match-all (all specified fields AND), and
  emits matched prompts as their own linked conversations: `conversation.id` is
  the child session id, `conversation.parentId` the top-level parent, and
  `promptOrigin: "orchestrator"` (existing optional fields; writer version stays
  `promptpacket-log/0.2`). Capture-time redaction runs identically before any
  pending write; title/agent matching metadata is in memory only. Unmatched
  child sessions are not watermarked; active opt-in re-reads session metadata on
  an unchanged database file so a changed rule can select an existing child,
  while unchanged message histories still skip via per-session signatures.
  Child-session watermarks are per-session: once a child session matches and
  advances, an earlier unmatched prompt in that same session (mixed-agent turns)
  cannot be re-captured by a later rule.
- **Copilot CLI session-store source (2026-12-28, ADR 0015):** the `copilot`
  provider also reads `~/.copilot/session-store.db` read-only and maps `turns`
  (`user_message`, `timestamp` as turn completion time, `sequence =
  turn_index + 1`, `entryId = turn-<turn_index>`) with model and
  `reasoningEffort` from `assistant_usage_events` and per-turn `filesChanged`
  from `session_files`; `turns.assistant_response` is never read. Optional
  `reasoningTail` comes from the sibling
  `session-state/<session-id>/events.jsonl` decoded
  `assistant.message.reasoningText` (user-message turns aligned to the store's
  ordered `turn_index` values; mismatch/oversized files omit the tail with a
  value-free warning), redacted then truncated. Sparse/1-based/gapped
  `turn_index` values are valid source positions; the capture cursor compares
  the last seen `turn_index` against the store maximum rather than row count.
- **OpenCode reasoning size (contract note):** live long sessions held
  ~1.4M characters of reasoning; full reasoning redaction exceeded the hook
  time budget. For a positive `reasoningTailLength` (capture default 2000),
  capture redacts a bounded raw suffix (`max(2*N+512, 1024)` runes) and then
  truncates to the last N redacted runes at a word boundary; leading reasoning
  can never be stored and the retained suffix still preserves
  redact-then-truncate. `0`/`-1` keeps whole redacted reasoning. Never stores
  full/raw reasoning. **Documented residual:** a
  secret that straddles the raw-suffix cut is redacted only by its suffix
  portion; a prefix-anchored pattern could miss it if that portion also reaches
  the stored tail (the cut-to-tail margin is at least N+512 runes for large N
  and 1024-N for small N, so this requires an unusually long secret), while the
  entropy tier still covers high-entropy suffixes. The full prompt is always
  redacted without a suffix cut; `0`/`-1` reasoning has no cut. This bounded
  suffix trade-off is also recorded in `docs/configuration.md`.
- **Files/path mapper notes:** `filesChanged` = write/edit/create/delete tool
  or `textEditGroup` paths only, repo-relative, filtered to the repo being
  captured, deduped; read/search/glob/grep path inputs and shell/workdir path
  hints are targeting evidence only (never stored as changed files). Shell
  path hints are conservative (absolute paths, paths with separators/`.`/file
  extension, assignments); bare words/flags/URLs are ignored. OpenCode shell
  tool commands and read paths only hint; edit/write (`path`/`filePath`) set
  `filesChanged`.
- **OpenCode prompt record classification:** `user` records with non-empty text
  are human prompts; `shell` (`!` commands), `synthetic`, `system`, `skill`,
  `compaction`, `idle`, `agent-switched`, `model-switched`,
  `location-switched` and unknown records are excluded/consumed; attachment-
  only user rows and binary/NUL/invalid-UTF-8 prompt text are dropped and
  images/attachments are never captured. Child sessions (`parent_id`) are
  orchestrator-classified; by default they are excluded without reading their
  message history, and with the ADR 0016 opt-in matcher only matched direct
  children are read/emitted as described above.
- **Copilot prompt record classification:** request `message.text` with usable
  text is user-authored chat prompt text; whitespace/empty requests are skipped
  while retaining their source request position. `sequence` is the 1-based
  source request index, so gaps are accepted when empty/excluded requests or
  entries not attributed to this repository are skipped (source order is still
  authoritative, never timestamp sorted). Because VS Code Copilot's
  `chatSessions` request format exposes no parent/subagent/orchestrator signal,
  every captured request entry is labelled `promptOrigin: "human"` (these are
  the user chat turns in `requests[]`, not agent-internal turns); no child
  conversation is emitted. Editing-only sessions with no requests produce no
  entries.
- **Message-level models:** OpenCode assistant steps can switch models within a
  prompt; `model` is the first step and `messageModels` lists distinct model
  ids in order only when more than one distinct model appears (a single model
  is already carried by `model`). Copilot entries carry the per-request model
  and omit `messageModels`.
- **Claude Code source (2026-12-29, issue #62):** the third built-in provider
  (`claudecode`) reads Claude Code JSONL session transcripts directly under
  `~/.claude/projects/<encoded-project>/<session-id>.jsonl` (or
  `$CLAUDE_CONFIG_DIR`; local per-clone `promptpacket.claudecodeUserDataDir`
  override for mounts/tests) read-only with a 64 MiB per-file cap, a 2,000-file
  scan cap and no symlink following. Human prompts are `type:"user"` records
  with string or text-block content, excluding tool-result envelopes
  (`tool_result` blocks), sidechain/subagent records (`isSidechain`, classified
  orchestrator and excluded), `isMeta` injected records, `isCompactSummary`
  compaction summaries, narrow warmup-sentinel/slash-command/local-command/
  task-notification/hook/injected-system-reminder messages, shell `!` commands
  (`<bash-input>`/`<bash-stdout>`/`<bash-stderr>` or shell-looking `!`
  commands; near-miss `!important: …` human prompts are kept) and
  attachment-only records; captured entries carry `promptOrigin: "human"`.
  Non-human origin/turnOrigin user records excluded mid-turn close the open
  prompt turn so later assistant model/usage/evidence cannot attach to the
  prior human prompt. Unknown record and content
  block types are ignored forward-compatibly; malformed JSONL lines, invalid
  record metadata/flag fields (JSON decode failures), or malformed required
  prompt-bearing/attributable `user`/`assistant` structure
  fail loud value-free (safe identifier-charset session label/count only) and
  skip that session's prompts rather than silently dropping them;
  exclusion-flagged (meta/sidechain/compact/API-error/non-human-origin/
  synthetic) records skip strict message/content validation only (malformed
  JSON lines or invalid record metadata/flag fields still fail loud). Assistant `message.model` gives the primary model (first
  responding model) and distinct models in the response populate
  `messageModels`. Decoded `type:"thinking"` blocks supply the optional
  reasoning tail after redact-then-truncate at a word boundary in the shared
  mapper; empty/
  signed-only/`redacted_thinking` opaque blocks are omitted, duplicate thinking
  text is deduped, and full/raw reasoning is never stored. Assistant
  `tool_use` write/edit tools supply `filesChanged` and all path/shell inputs
  supply path hints; relative paths resolve from the record `cwd`; session-wide
  evidence accumulates all parsed attributable assistant tool paths (including
  already-captured prompts/orphan tool records) so incremental and full/backfill
  multi-root targeting match.
  `message.usage` maps the four Claude token fields to `inputTokens`/
  `outputTokens`/`cacheWriteTokens` (`cache_creation_input_tokens`)/
  `cacheReadTokens` (`cache_read_input_tokens`), deduping repeated assistant
  records by `message.id`. `sequence` is the 1-based human-prompt ordinal in
  parsed-chronological timestamp (RFC 3339 `time.Time` total order: parseable
  records rank before unparseable records, mixed precision/offsets ordered
  correctly, file/append-line tiebreak) and `entryId` is the native
  prompt record `uuid` (fallback `session#sequence`); duplicate records by
  `uuid` keep the earliest.
  Per-conversation cursors store consumed file stamps plus emitted native
  prompt ids so resumed/rewritten transcripts dedupe already-captured prompts;
  unchanged file sets skip parsing; a zero-entry sync persists changed
  file/cursor state without a pending write (ADR 0005 2026-12-29 amendment);
  truncation/rotation/reset warns value-free
  and reprocesses at-least-once (transport triple dedupe). Branch is never
  capture-stamped (attach-time reflog; ambiguous stays explicit `unknown`).
  **Known unknowns:** no live real-world Claude Code transcript validation was
  run in issue #62 (the maintainer does not use Claude Code day-to-day); the
  record shapes/markers are grounded in public format descriptions and
  SpecStory's open `claudecode` parser and must be field-checked by a
  volunteer Claude Code tester. See
  [capture-evaluation.md](capture-evaluation.md) §16.
- **Timestamps:** both mapped providers emit UTC RFC 3339 with source
  millisecond precision from prompt timestamps; `timestampBasis` is omitted for
  prompt-level timestamps and set to `exchange` only when a provider falls
  back to enclosing/session creation time.
- **Native-store source-side redaction** remains unverified/irrelevant: our
  capture-time engine redacts before anything is stored.
- **Still unverified/future:** live real-world Claude Code transcripts (provider
  implemented with synthetic fixtures in issue #62; needs a volunteer tester),
  VS Code Insiders/VSCodium variants, live Remote-SSH/dev-container host run,
  and future harness format versions' record lists.

## 9. Non-goals and explicit boundaries

- No implementation code in issue #2: no Go structs, mappers, hooks, scripts or
  parsers are added there. The JSON block in §5.3 is an illustrative schema
  shape, not an implementation. Capture implementation lives in issue #50
  (`internal/capture`).
- No raw prompt, no raw reasoning, no raw tool output or full transcripts in the
  log; no binary/image content (mapper drops/rejects non-text fields; the image
  policy is recorded in the ADR 0002 amendment). OpenCode/Copilot attachments
  and tool output/file payloads are never decoded or stored.
- No capture-time branch watcher or prompt-time stamping in issue #25 or #50;
  attach-time reflog correlation only, with `capture` reserved and documented
  as future work. No split/hold/drop of off-branch entries: all pending entries
  attach and no prompts are dropped.
- No tamper-proofing; authors may edit their own log (trust-based).
- No re-opening of settled 2026-12-24/25 decisions or the capture evaluation;
  ADR 0002 is Accepted (2026-12-26) and amended 2026-12-28 for the vendored
  dependency approach and live field-check adaptation.

## 10. Decision status

- Document status: **Proposed schema, decisions recorded** (drafted 2026-12-26).
  V1 versioning choices (`promptpacket-log/0.1`, non-breaking/optional-additive
  minor bump rule, generic `[REDACTED:secret]`) approved 2026-12-26; D1–D12
  decisions recorded 2026-12-27 (see §7 resolutions). Current writer schema
  version `promptpacket-log/0.2` (2026-12-27, issue #25) adds branch
  attribution; readers accept `0.1` and `0.2` without warning.
- Disagreement items D1–D12 are decided (2026-12-27): D1 approved; D2 per-message
  model recording; D3 approved (absent until source; Copilot CLI session-store
  `assistant_usage_events.reasoning_effort` source recorded 2026-12-28 via ADR
  0015 and the ADR 0004 amendment); D4 approved; D5 approved;
  D6 approved (cost out v1); D7 approved (sequence primary); D8 approved; D9
  typed only when cheap, generic accepted; D10 top-level/human prompts default,
  configurable deeper levels; D11 user-typed natural-language prompts gold
  standard; D12 outcomes absent v1. D13 (branch attribution, issue #25) is
  accepted (2026-12-27): optional `branch`/`branchBasis`, attach-time reflog
  correlation with conservative explicit unknown, deterministic commit-msg /
  post-commit attribution, warn-only spanning-switch warning, no split/hold/drop
  yet, capture-time stamping deferred as a capture obligation. The 0.x,
  breaking→minor, product semver and release = tag rules are settled.
- ADR 0002 status: **Accepted** (2026-12-26), amended 2026-12-28. Capture
  implementation landed in issue #50 behind the internal capture interface;
  the schema itself is unchanged (writer remains `promptpacket-log/0.2`).
