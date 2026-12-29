# ADR 0002: Borrowed capture layer — SpecStory providers behind one capture integration

Status: Accepted (2026-12-26); amended (2026-12-28); amended (2026-12-29)

## Context

Issue #3 evaluates borrowing capture from existing tools (Entire,
SpecStory) versus parsing harness session data ourselves. The 2026-12-24
decision was to borrow where possible; the 2026-12-25 working direction made
SpecStory the leading borrow candidate, with one capture integration and
per-harness field mappers behind an internal interface, pending the
evaluation of hook-time sync reliability, structured-field preservation,
bundling, Windows behaviour, dev-container topology and reasoning-field
cost.

[`docs/capture-evaluation.md`](../capture-evaluation.md) records the
evidence (checked 2026-12-26) and compares both tools against every schema
need. In short:

- SpecStory's open Go CLI has providers that read native session files for
  VS Code Copilot (`copilotide`, JSON/JSONL workspace storage), OpenCode
  (`opencode`, read-only 2.x SQLite) and Claude Code (`claudecode`, JSONL),
  producing a normalised in-memory `SessionData` (prompts, per-message
  model, exchanges, timestamps, thinking, tool path hints, usage).
- Its CLI output is redacted markdown only; structured fields are available
  only by importing the provider/schema packages (the `--debug-raw` path
  writes raw unredacted session data, which violates our never-store-raw
  rule).
- SpecStory ships no commit linkage or git hooks, so it composes cleanly
  with our post-commit hook and git-notes transport. Entire instead brings
  its own agent hooks, `Entire-Checkpoint` trailer and
  `refs/entire/checkpoints/...` storage, and stores pasted images
  unredacted by default.
- SpecStory is Apache-2.0, pure-Go (`CGO_ENABLED=0` release builds,
  pure-Go SQLite driver), and runs on Windows; the Windows binary, checksum
  verification and `copilotide` sync were exercised on a real Windows
  machine. Its `specstory-cli/v2.x` git tags are not valid Go module
  versions for the `/specstory-cli` module path (no `/v2` suffix), so
  consuming v2.17.0 requires a commit pseudo-version, `replace` or
  vendoring (or an upstream module-path fix).
- Both tools rely on the MIT `betterleaks` scanner as their known-format
  redaction tier. Neither replaces our typed placeholders, context-keyword
  and entropy tiers, or image policy.

## Options considered

1. **Borrow SpecStory in-process as the one capture integration (all three
   harnesses)** — import/vendor the Go provider packages and
   `pkg/spi/schema`, map `SessionData` to our schema with per-harness field
   mappers, keep our redaction and git-notes transport.
2. **Borrow per-harness** — use SpecStory for harnesses where it maps
   cleanly, and add a narrow own parser for a harness or field that fails
   the field check (e.g. an unresolved VS Code Copilot model).
3. **Borrow Entire** — adopt Entire's hook/checkpoint capture.
4. **Parse ourselves** — write and maintain native parsers for VS Code
   Copilot, OpenCode and Claude Code.

## Decision (accepted recommendation)

Adopted option 1, with option 2 as the standing fallback for any harness or
field that fails the pre-implementation field check. The capture interface
stays open to other capture tools in the future. Use whatever dependencies
make sense to integrate the chosen capture tools (for example
Apache-2.0-licensed providers with attribution/vendoring, and `betterleaks`
for known-format detection). Explicitly:

- **Capture:** one internal capture interface; inside it, borrowed
  SpecStory providers for `copilotide`, `opencode` and `claudecode`,
  returning structured session data in memory. Pin a release/commit, vendor
  the needed subset (strip analytics/cloud), and keep per-harness field
  mappers from `SessionData` to our schema (prompt text, model, grouping,
  ordering, timestamps core; thinking tail, files, usage optional when
  present). Do not use `--debug-raw` or any path that writes raw prompts.
- **Redaction:** our capture-time layer runs before anything is stored,
  with typed placeholders, context-keyword and entropy tiers, recall over
  precision, and the image policy; `betterleaks` (MIT) may be reused
  directly for known-format detection. Never trust the borrowed layer alone
  and never write its intermediate markdown/raw artefacts into the repo.
- **Transport:** unchanged — post-commit hook, trailer identifiers, git
  notes (`refs/notes/promptpacket`); SpecStory has no competing transport.
- **Hook-time sync over watch:** read persisted session data at hook time
  (stateless, no daemon); accept that a commit made mid-turn may miss the
  latest turn until the next commit, reported as a missing-log finding.
- **Not Entire:** reject option 3 for v1 (transport/hook conflict, bare
  `REDACTED` placeholders, raw images by default, heavier platform
  coupling, contradictory/unverified VS Code Copilot support).
- **Not own parsing for v1:** reject option 4 globally; own parsing is a
  per-harness fallback only, not an up-front requirement.

## Consequences

- One static Go binary keeps working with no extra install and no runtime
  assumption; the borrowed layer sits behind an interface so swapping to
  own parsing (or another tool) later is one replacement.
- Apache-2.0 obligations apply to borrowed files: keep licence/attribution
  notices, do not use the SpecStory name to endorse the product, and avoid
  its trademark in user-facing branding.
- Upstream `pkg/` packages are internal-by-convention with no documented
  library compatibility promise; harness format churn will require periodic
  pin refreshes or a vendored fork. No upstream contributions are planned
  as a v1 dependency.
- Field gaps to verify/settle before locking the contract: unresolved
  `copilot/auto` model on tested VS Code sessions; files-changed needs
  aggregation from tool/path hints; reasoning effort absent; thinking
  partial (encrypted OpenCode reasoning); token usage varies per harness.
- Dev-container topology (VS Code Copilot session files on the Windows host,
  git/hooks in a Linux container) needs the host VS Code user-data directory
  mounted plus `--user-data-dir copilotide:<mount>/Code` (the override is
  the IDE user-data directory, the parent of `User`; `User/workspaceStorage`
  is appended); without it, VS Code Copilot capture produces no log and
  falls to the missing-log finding. Document in `init`/README.
- Windows behaviour is verified for the SpecStory binary and `copilotide`
  sync; live agents, OpenCode/Claude Code on Windows, Entire capture and
  dev-container runs remain unverified and require a real-machine field
  check before implementation locks behaviour.
- Prompt review stays advisory and authors remain trust-based; nothing in
  the borrow changes the redaction or PR-advisory non-negotiables.

## Decision record

- Status: **Accepted** (2026-12-26). Amended 2026-12-28 (see below).
  Further amended 2026-12-29 (Claude Code provider, below).
- Decided: adopt option 1 (in-process SpecStory providers behind one capture
  interface), keeping option 2 as the per-harness fallback. The capture
  interface remains open to other capture tools in the future; dependency
  choices that make sense to integrate them are permitted (Apache-2.0
  attribution/vendoring, `betterleaks`, etc.). Capture implementation begins
  in later work, not in this decision.

## Amendments

### 2026-12-28 — image policy and dependency shape

- **Image policy:** no binary or image content is captured or stored. SpecStory
  session data exposes no image type to carry through; mappers must reject/drop
  any binary/non-text field and record that images are not captured. This
  closes the image-policy open item from the capture evaluation
  (`docs/capture-evaluation.md` §13) without changing the never-store-raw rule.
  (`reasoningEffort` was absent from the OpenCode and legacy VS Code Copilot
  sources checked here; the second Copilot CLI session-store source in
  [ADR 0015](0015-copilot-cli-session-store-and-backfill.md) populates it from
  `assistant_usage_events.reasoning_effort`, recorded in the ADR 0004
  amendment dated 2026-12-28.)
- **Dependency shape:** prefer an in-process Go module dependency or vendored
  pinned subset (exact version in `go.mod`/`go.sum`/vendor, deliberate upgrades
  through reviewed PRs gated by field/contract tests) so the single static
  binary is preserved. A pinned, checksum-verified sidecar binary is a fallback
  only if in-process integration cannot meet the structured-field or
  single-binary needs; never a floating/auto-updated dependency on user
  machines, and no upstream contributions are a v1 dependency. (The
  "remains future work" status in this paragraph is superseded by the issue
  #50 implementation amendment below.)

### 2026-12-28 — issue #50 implementation: vendored subset, field adaptation, override

- **Chosen dependency approach (vendored subset over direct module):** issue
  #50 vendors a minimal adapted subset of SpecStory CLI `v2.17.0` (tag commit
  `7f45c94839e725957adc67bb4bd6f02fa9ebac0c`) as Go files in `internal/capture`
  (the `internal/capture/specstory/` directory holds only the upstream
  Apache-2.0 `LICENSE` and `NOTICE.md` attribution) with an upgrade path. A
  direct module import of `pkg/providers/{opencode,copilotide}` was rejected
  because those packages compile `pkg/analytics` (PostHog) and pull the
  upstream CLI/watcher/exec/markdown/debug-raw/telemetry/cloud surface; the
  adapted subset removes analytics/cloud/telemetry/watchers/exec/debug-raw/
  markdown output and adds only our mapper/redaction/schema/watermark logic.
  `modernc.org/sqlite v1.61.1` (upstream's pinned version) is a normal
  checksummed pure-Go module dependency; no CGO/network at runtime.
- **Live field-check adaptation:** live OpenCode 2.4.3 stores assistant content
  parts in `session_part` (not in `session_message.data.content` as upstream
  v2.17.0 assumes); the vendored subset reads both shapes. Live VS Code Copilot
  sessions resolve `copilot/auto` through `autoModeResolution` when present,
  keep unresolved `copilot/auto` literal, and expose
  `result.metadata.promptTokens`/`outputTokens` on some requests (mapped to
  usage). Attachments/images are never decoded or stored; binary/NUL/invalid
  UTF-8 text is rejected. Human prompts are captured by default; OpenCode
  child sessions (`parent_id`) are classified orchestrator and excluded (no
  opt-in added here; follow-up ADR issue).
- **Remote-SSH / dev-container override:** hooks and `doctor` honor the local
  per-clone git config key `promptpacket.copilotideUserDataDir` (path or
  `copilotide:<path>`, the IDE user-data dir parent of `User` whose
  `User/workspaceStorage` is read) so a container can mount host VS Code
  storage; missing/unreadable overrides or invisible storage in a remote
  container warn loudly as a missing log. This is machine topology config like
  `excludeConversation`, not a layered behavior setting.
- **Provider seam (ADR 0002 one-replacement contract):** `internal/capture`
  defines the `Provider` interface (`Name`, `Capture`, `Inspect`) with a
  default registry and shared generic `ProviderOptions`/`ProviderResult`/
  `ProviderInspection`. Provider-owned per-conversation cursors live opaquely
  in `ConversationState.Cursor` and provider-level identity state in
  `Watermark.Providers[name]`; shared `Sync`, watermark, doctor and CLI code
  loop over registered providers without interpreting provider state or
  switching on source ids. Adding or replacing a provider requires only its
  implementation plus a registry entry; doctor `ProviderInfo` is normalized/
  generic. The interface contract is documented on `Provider` in
  `internal/capture/types.go`.
- **Read-only/bounded local reads and path safety:** providers read harness
  stores read-only (OpenCode SQLite `mode=ro`, verified not to modify the
  database), cap local reads (session files/workspace metadata/pending/
  watermark), and reject Windows UNC/device namespace paths before filesystem
  access. Timeout cancellation is cooperative at provider/entry checkpoints,
  not preemptive mid-syscall (ADR 0005 amendment).
- Evidence: issue #50; `internal/capture`;
  [capture-evaluation.md](../capture-evaluation.md) §15;
  [schema-proposal.md](../schema-proposal.md) §8;
  [configuration.md](../configuration.md#harness-session-discovery-and-remote-ssh--dev-container-override);
  `internal/capture/specstory/NOTICE.md`.

### 2026-12-29 — issue #62 Claude Code provider

- **Third built-in provider (`claudecode`):** issue #62 registers
  `claudeCodeProvider` in `defaultCaptureProviders()` behind the existing
  `capture.Provider` interface (`Name`/`Capture`/`Inspect`) with source id
  `claudecode` (visible name `Claude Code`) in
  `internal/capture/claudecode.go`. It is a narrow own JSONL reader/mapper in
  `internal/capture` (the standing per-harness fallback under ADR 0002's option
  2), not vendored SpecStory code, because only a subset of the Claude Code
  JSONL format is needed and the upstream provider carries
  analytics/cloud/debug-raw surfaces. No shared sync/watermark/doctor/CLI logic
  changed beyond the registry entry; the shared `Provider` seam and
  provider-owned opaque cursor/identity state are used unchanged.
- **Source and read bounds:** reads Claude Code session transcripts read-only
  as direct `<config>/projects/<encoded-project>/<session>.jsonl` children
  (`~/.claude` by default, or `$CLAUDE_CONFIG_DIR`). Nested
  `subagents/`/`tool-results/` files are not read; `*.orphaned-*` backups are
  skipped; symlink entries are not followed; Windows UNC/device paths are
  rejected before filesystem access; each file is bounded at 64 MiB and the
  scan at 2,000 files. No network calls and no writes outside the shared
  capture pending spool/watermark.
- **Override topology:** local per-clone git config key
  `promptpacket.claudecodeUserDataDir` (multivalue, optional `claudecode:`
  prefix) names a Claude config directory (containing `projects/`) or a
  `projects` directory for Remote-SSH/dev-container mounts and tests;
  missing/unreadable/empty/UNC values warn loudly value-free as a missing log
  naming the key. Like `promptpacket.copilotideUserDataDir`/
  `promptpacket.copilotcliUserDataDir`, it is machine topology config, not a
  layered behavior setting. `$CLAUDE_CONFIG_DIR` is honoured as Claude Code's
  own harness-native location when no override/explicit location is configured.
- **Fail-loud strict parsing and human-first classification:** malformed JSONL
  lines, malformed record metadata/flag fields (JSON decode failures), or
  malformed required prompt-bearing/attributable `user`/`assistant` record
  structure produce a loud value-free warning (safe session label and count
  only) and skip that session's prompts instead of silently dropping them;
  unknown unrelated record/content block types are tolerated
  forward-compatibly, and exclusion-flagged records (meta/sidechain/compact/
  API-error/non-human-origin/synthetic) skip strict message/content validation
  only because they are never prompt-bearing (malformed JSON lines or invalid
  record metadata/flag fields still fail loud). Human prompts are `type:"user"` text records;
  tool results, sidechain/subagent records (orchestrator-classified),
  meta/compaction/warmup/slash-command/shell `!` records and attachments are
  excluded; non-human-origin/environment records that follow a human prompt
  close the open turn so later assistant model/usage/evidence cannot attach to
  the previous prompt, while task/peer notifications stay in-turn. Warmup and
  shell-`!` classification is narrow (known warmup sentinel phrases and
  `<bash-*>`/shell-looking `!` commands) so near-miss human prompts such as
  "Warmup the cache…" or "!important: …" are captured. Decoded thinking blocks
  feed the optional redacted/truncated reasoning tail (opaque ignored),
  `message.model` gives model identity, tool-use paths give file
  evidence/multi-repo targeting (session-wide evidence is accumulated from all
  parsed attributable assistant records, including already-captured prompts/
  orphan tool records, so incremental and full/backfill directness match), and
  timestamps are parsed once as RFC 3339 chronological `time.Time` values for
  ordering (mixed precision/offsets correct; file/append line tiebreak) and
  emitted as prompt UTC timestamps. Incremental file-identity and
  per-conversation cursor state (file stamps + captured native prompt ids) skips
  unchanged transcripts, dedupes resume/rewrite, and handles
  truncation/rotation/reset loudly at-least-once; state-only updates can persist
  when a sync emits no new entries (ADR 0005 2026-12-29 amendment); no branch is
  capture-stamped (ambiguous attribution stays explicit `unknown` downstream).
  Diagnostics echo only safe identifier-charset session labels (rune-truncated,
  else `(unnamed session)`), never arbitrary field values.
- **No schema or redaction-floor change:** writer schema stays
  `promptpacket-log/0.2`; capture-time redaction, never-store-raw and
  value-free diagnostics rules are unchanged; doctor `Inspect` stays read-only
  and inspects project/file metadata plus leading `sessionId`/`cwd` header
  fields only (message content is never extracted into inspection data or
  reported).
- **Known unknown / validation posture:** no live real-world Claude Code
  transcript validation was run in issue #62 (maintainer does not use Claude
  Code day-to-day); format assumptions are grounded in public Claude Code JSONL
  descriptions and SpecStory's open `claudecode` provider and covered by
  synthetic fixtures only. A volunteer Claude Code tester should run a live
  field pass before assumptions are treated as settled.
- **Evidence:** issue #62; `internal/capture/claudecode.go`,
  `internal/capture/claudecode_test.go`; [capture-evaluation.md](../capture-evaluation.md)
  §16; [schema-proposal.md](../schema-proposal.md) §8;
  [configuration.md](../configuration.md#harness-session-discovery-and-remote-ssh--dev-container-override);
  [doctor.md](../doctor.md); [backfill.md](../backfill.md).

### 2026-12-29 — issue #51 opt-in direct-child orchestrator capture

- **Capture interface preserved; one provider extended:** the OpenCode provider
  (`internal/capture/opencode.go`) uses the existing `Provider` interface and
  `ProviderOptions`/`Options` seam unchanged apart from an additive in-memory
  `orchestrator.Matcher` field. By default it still queries only top-level
  sessions (`parent_id IS NULL`) and ignores child sessions. When the effective
  opt-in matcher is active (ADR 0016: `orchestratorPromptCapture=true` plus at
  least one rule), it also selects **direct child sessions only** whose
  `parent_id` is a top-level session id; grandchildren are never queried, and
  obviously unmatched child history is skipped via metadata prefiltering.
- **Structural classification and metadata:** child-session prompts are
  classified `promptOrigin: "orchestrator"` with the existing
  `conversation.parentId` link to the top-level parent. Session `title` and the
  responding assistant `agent` are carried in memory for matcher evaluation only
  and are never stored in the schema. Shared `Sync` applies the exact per-prompt
  matcher, sets the internal opt-in flag that `mapPromptEntry` requires before
  mapping an orchestrator record (defense in depth), and redacts with the same
  capture-time engine as human prompts. Non-matched child prompts are excluded
  (count only) and unmatched child sessions are not watermarked so a later rule
  can select them; active opt-in re-reads session metadata even when the
  OpenCode database file is unchanged so a changed rule can target an existing
  child session, while unchanged message histories still skip via per-session
  signatures.
- **Scope limitation:** issue #51 implements opt-in structural child capture for
  OpenCode only; Claude Code sidechain/subagent records and Copilot formats
  remain excluded as before. A future provider with structural child sessions
  can use the shared matcher seam without reshaping the configuration.
- Evidence: issue #51; [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md);
  `internal/orchestrator`, `internal/capture/opencode.go`,
  `internal/capture/capture.go`, `internal/capture/mapper.go`,
  `internal/capture/orchestrator_capture_test.go`;
  [configuration.md](../configuration.md); [transport.md](../transport.md).
