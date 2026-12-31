# Capture evaluation: SpecStory vs Entire vs own parsing

*Evaluation for issue #3, evidence checked 2026-12-26. Decision recorded in
[ADR 0002](adr/0002-capture-integration.md), **Accepted 2026-12-26**, amended
2026-12-28 for image policy, dependency shape and the issue #50 implementation
field check (§15), and 2026-12-29 for the issue #62 Claude Code provider
(§16). This document records the evaluation; the implemented capture slice,
live field check and Claude Code provider assumptions are in §15–§16.*

## Recommendation in brief

**Borrow SpecStory's capture layer in-process (behind our internal capture
interface) as the one integration for all three harnesses** — VS Code
Copilot (`copilotide`), OpenCode (`opencode`) and Claude Code
(`claudecode`) — then keep PromptPacket's own per-harness field mappers,
capture-time redaction, post-commit hook and git-notes transport.

- **Not Entire.** Its capture is tied to its own agent hooks, its own
  commit-link model (`Entire-Checkpoint` trailer + `refs/entire/checkpoints/…`)
  and a heavier commercial platform; adopting it either replaces our settled
  git-notes transport or runs a second capture pipeline beside it.
- **Not own parsing for v1.** Three native formats (VS Code Copilot's
  incremental JSONL snapshots, OpenCode's 2.x SQLite tables, Claude Code's
  JSONL) with demonstrated format churn is the maintenance burden the
  2026-12-24 decision said to avoid.
- **Keep our redaction layer on top.** Both candidates use the MIT
  `betterleaks` scanner as their known-format tier; neither replaces our
  typed placeholders, context-keyword and entropy tiers, or image policy.
- **Fallback is per-harness, not all-or-nothing.** If the field check shows a
  required schema field missing for a harness (the unresolved `copilot/auto`
  model observed below is the live candidate), add a small own mapper/parser
  for that field or that one harness, still behind the same interface.

## Evidence checked (2026-12-26)

| Source | What was checked |
| --- | --- |
| [specstoryai/getspecstory](https://github.com/specstoryai/getspecstory) (default branch `dev`) | GitHub repo metadata, tags, releases, contributors (API), repo tree, `.github/workflows/ci.yml`, `.goreleaser.yml` |
| [SpecStory CLI README](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/README.md) | Providers and data formats, install, redaction, config, `--debug-raw`, telemetry |
| [SpecStory CLI docs](https://docs.specstory.com/integrations/terminal-coding-agents) and [CLI reference](https://docs.specstory.com/integrations/terminal-coding-agents/usage) | Commands (`sync`/`watch`/`run`/`list`), flags (`--user-data-dir`, `--json`, `--print`, `--no-redact-secrets`), Windows install |
| SpecStory source files (raw at `dev`, 2026-12-24 push) | `pkg/spi/schema/types.go`, `docs/SPI-SESSION-DATA-SCHEMA.md`, `docs/SECRET-REDACTION-PERFORMANCE.md`, `pkg/redact/redact.go`, `pkg/session/session.go`, `pkg/providers/{copilotide,opencode,claudecode}/…`, `pkg/providers/vscode/{workspace.go,workspace_id.go,workspace_id_windows.go}`, `pkg/cmd/{watch,list,autosave}.go`, `pkg/providers/copilotide/COPILOTIDE-FORMAT.md` |
| [SpecStory releases](https://github.com/specstoryai/getspecstory/releases) (API, 30 latest + tag list) | v2.17.0 (2026-11-06), v2.15.0 (2026-09-23, OpenCode), v2.4.0 (2026-07-20, redaction), assets, `specstory-cli/vX.Y.Z` module tags |
| [entireio/cli](https://github.com/entireio/cli) (default branch `main`) | GitHub repo metadata, releases, contributors, repo tree, CI, `.goreleaser.yaml`, `README.md` (current and snapshot at commit `72d85340`) |
| [Entire docs](https://docs.entire.com/) | [Quickstart](https://docs.entire.com/quickstart), [Agent integrations](https://docs.entire.com/agents/overview), [Copilot CLI](https://docs.entire.com/agents/copilot-cli), [OpenCode](https://docs.entire.com/agents/opencode), [Security & privacy](https://docs.entire.com/security), [Privacy and redaction](https://docs.entire.com/guides/configuration/privacy-and-redaction), [Capture checkpoints](https://docs.entire.com/guides/checkpoints/capture-checkpoints) |
| Entire source files (raw at `main`) | `api/checkpoint/{metadata.go,interfaces.go}`, `docs/security-and-privacy.md`, `docs/architecture/agent-guide.md`, `go.mod` |
| [betterleaks/betterleaks](https://github.com/betterleaks/betterleaks) | License, age, activity, version shared by both tools |
| Real Windows machine (this host, Windows 11, x86_64) | Manual download + checksum verification and execution of SpecStory CLI v2.17.0 and Entire CLI v0.14.1; a contained SpecStory `copilotide` `sync` against a temporary copy of real VS Code Copilot chat sessions (details in §9). Temporary files deleted afterwards |

Not checked: live agents in the IDE, a dev container, macOS/Linux runtime
behaviour, package-manager installers.

## 1. Harness coverage and format stability

| Harness | SpecStory CLI | Entire CLI | Format-stability observations |
| --- | --- | --- | --- |
| VS Code / GitHub Copilot | **Official** `copilotide` provider (plus `-insiders`, `-vscodium`, `-vscodium-insiders`); reads `Code/User/workspaceStorage/<id>/chatSessions/<session>.json` or `.jsonl` directly; no extension needed | Current [docs](https://docs.entire.com/agents/copilot-cli) say the `copilot-cli` project hooks also capture "Copilot in VS Code and the GitHub Copilot app". An earlier README snapshot (commit `72d85340`) said Entire supports Copilot CLI "but not Copilot in VS Code". **Mechanism ambiguous/unverified**; no dedicated VS Code session-file reader found in the docs checked | VS Code chat storage is a polymorphic `response` array plus incremental `.jsonl` envelopes (kind 0 snapshot, 1 replace, 2 append) documented in `COPILOTIDE-FORMAT.md`; format churn is real: [v2.16.1 release notes](https://github.com/specstoryai/getspecstory/releases/tag/v2.16.1) record Cursor 3.27.14 changing chat storage and a VS Code/Copilot multi-root workspace fix, and real Feb-2026 VS Code sessions still emit `copilot/auto` as the model (current code resolves auto mode from `response` when present) |
| OpenCode | **Official** `opencode` provider since v2.15.0 (2026-09-23); reads SQLite `session`/`session_message` tables read-only (`mode=ro` with busy timeout); supports OpenCode 2.0.14+ (docs) and verifies the 2.x schema | **Official** `opencode` integration via project TypeScript plugin `.opencode/plugins/entire.ts`; captures session/turn events and runs `opencode export` to materialize the transcript; docs state no subagent lifecycle and `entire import` cannot import existing OpenCode sessions | SpecStory scans existing sessions with no plugin; OpenCode 2.x changed the DB schema (`session_message` table) and SpecStory explicitly verifies 2.x. Entire needs the plugin installed before capture; mid-turn commits refresh the export |
| Claude Code | **Official** `claudecode` provider; reads JSONL under `~/.claude/projects/` | **Official** native hooks in `.claude/settings.json`; full transcript, tokens, subagents, resume, import | Both parse/normalize Claude Code JSONL; SpecStory extracts thinking, model, path hints |

Evidence: SpecStory provider table and format notes in the [CLI README](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/README.md), [`COPILOTIDE-FORMAT.md`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/copilotide/COPILOTIDE-FORMAT.md), [`OPENCODE-FORMAT.md`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/pkg/providers/opencode/OPENCODE-FORMAT.md), `pkg/providers/opencode/database.go`; Entire [Agent integrations](https://docs.entire.com/agents/overview), [Copilot CLI](https://docs.entire.com/agents/copilot-cli), [OpenCode](https://docs.entire.com/agents/opencode), `README.md` at `72d85340`.

Other coverage: SpecStory also covers Copilot CLI (v2.17.0), Codex, Cursor,
Gemini, Droid, Antigravity, DeepSeek, Muse, Pi, Qwen, Grok and Cursor Cloud
(API key). Entire also covers Antigravity, Codex, Cursor and Factory Droid.
No additional harness is required by v1; breadth matters only as a
maintenance signal.

**Working-direction check:** SpecStory covers both launch harnesses and
Claude Code, and is the only candidate that reads VS Code Copilot's own
session files. Evidence supports keeping SpecStory as the leading borrow
candidate.

## 2. What is captured vs the schema

SpecStory's internal normalised model (`pkg/spi/schema/types.go`,
[`SPI-SESSION-DATA-SCHEMA.md`](https://github.com/specstoryai/getspecstory/blob/dev/specstory-cli/docs/SPI-SESSION-DATA-SCHEMA.md)) is a Go struct:
`SessionData{schemaVersion, provider, sessionId, createdAt, updatedAt, slug,
workspaceRoot, exchanges[]}`; each `Exchange{exchangeId, startTime, endTime,
messages[]}`; each `Message{id, timestamp, role, model, content[], tool,
pathHints, usage, metadata}`; `ContentPart.type` is `text` or `thinking`.

| Schema need | SpecStory `SessionData` | Entire checkpoint metadata / transcript | Verdict |
| --- | --- | --- | --- |
| Redacted prompt text (core) | User `Message.content[].text` | `Prompts []string` (redacted at write) plus full transcript | Both have it; SpecStory keeps per-turn message ordering |
| Model name + version (core) | `Message.model` on agent messages; providers populate it (copilotide resolves `copilot/auto` from response when present; opencode uses the step's model ref; claudecode uses `message.model`) | `Metadata.Model` (one model per session/checkpoint) | SpecStory better granularity, but on the real Windows run (Feb-2026 VS Code Copilot sessions) the markdown emitted `copilot/auto` — **not** a human-readable model+version. Field check needed for newer sessions |
| Conversation grouping + ordering + timestamps (core) | `SessionID`; ordered `exchanges[]`; `createdAt`/`updatedAt`, exchange `startTime`/`endTime`, message `timestamp` | Grouping by session/checkpoint; `Metadata.CreatedAt` (checkpoint), timestamps live in the native transcript; `TurnID` correlates turns | SpecStory maps directly; Entire needs transcript parsing for per-prompt timestamps |
| Reasoning effort (optional) | No effort field found in `SessionData` or provider mappings checked | No effort field in `Metadata` | Absent in both; leave empty (optional field) |
| Reasoning tail (optional) | `content[].type == "thinking"`: copilotide extracts thinking from tool-call metadata; opencode emits reasoning parts as thinking (encrypted reasoning is an opaque blob with no text); claudecode preserves thinking blocks. Real Windows run: 5 "Thought Process" collapsible blocks across 4 exported sessions | Full transcript likely retains agent thinking, but only as raw native transcript; not normalised in metadata | SpecStory gives the tail cheaply where the model exposes it; partial by nature |
| Files changed (optional) | Not a single list; tool messages (`write`/edit invocations with inputs) and `pathHints` per message; real markdown showed `Edit: <file>` summaries and tool invocations | `Metadata.FilesTouched []string` (files modified during session/turn), subagent `Files` | Entire gives a direct list; SpecStory needs a mapper to aggregate write/edit tool inputs + `pathHints` (likely adequate, verify against harnesses) |
| Token/context metrics (optional) | `Message.usage` union (`inputTokens`, `outputTokens`, cache fields, `reasoningOutputTokens`, `thoughtTokens`, `thinkingTokens`, `toolTokens`); Schema doc table shows which providers populate which (claude, codex, gemini, droid). SpecStory README telemetry lists per-provider token types | `Summary.TokenUsage *types.TokenUsage` and subagent token usage; Copilot CLI docs note token totals arrive at session end | Both can carry usage; SpecStory's schema documents provider coverage; do not assume a field is present |
| Outcomes (optional) | No outcome field | Not found in metadata | Leave absent (optional) |
| Schema version | `schemaVersion: "1.0"` with JSON schema | `CLIVersion` + per-session metadata | We still stamp our own schema version per log entry |

Both tools capture more than our schema needs (full transcripts, tool calls,
subagent transcripts); our mapper should extract only the schema fields and
must not store full transcripts/tool output (extra redaction surface,
contrary to our schema).

**Format note:** the schema document's provider table lists only claude,
cursor, codex, gemini for the early `Usage` fields, so usage coverage must be
verified per harness at implementation time.

## 3. Redaction behaviour and composition

### SpecStory

- Default: redaction on (`[redaction] enabled = true`), `--no-redact-secrets`
  disables it. Detection is the `betterleaks` default ruleset (v1.10.1 in
  `go.mod`), applied in `pkg/session.ProcessSingleSession` to generated
  markdown before writing, and in cloud sync to raw/session-data payloads at
  send time. Placeholders are `[REDACTED:<rule-id>]` (real run:
  `[REDACTED:generic-credential-uri]`, 4 occurrences).
- Custom rules: no user-facing custom rule config or rule path found in the
  CLI config/README (only the `enabled` toggle); customisation means
  upstream betterleaks rules or our own layer.
- Gaps: pattern/ruleset detection only — no context-keyword tier, no
  entropy-only tier exposed, no image scan (the `SessionData` content model
  has no image/binary type; the real markdown export contained text/tool
  summaries only). Open issue
  [#364](https://github.com/specstoryai/getspecstory/issues/364) reports
  `generic-credential-uri` replacing every occurrence of a trivial password
  across a whole transcript (a precision/over-redaction issue, aligned with
  our recall-first stance). A third-party measurement on an external
  agent-skills page ([daviddwlee84/agent-skills](https://daviddwlee84.github.io/agent-skills/skills/agent-history-hygiene/),
  checked 2026-12-26) claimed 36/54 secret cases caught for SpecStory alone —
  secondary evidence, not independently reproduced here.
- Other privacy surface: analytics on by default (PostHog,
  `--no-usage-analytics`), OTLP telemetry optional with prompt text included
  by default when an endpoint is configured (`--no-telemetry-prompts`),
  cloud sync enabled only when logged in (`--no-cloud-sync`). A capture
  integration should run with cloud, analytics and telemetry off; in-process
  reuse should strip `pkg/analytics`.

### Entire

- Default on before writing to a git object: entropy scoring (>4.5),
  `betterleaks` (default) and/or `goredact`, provider token shapes,
  credentialed URIs, database connection strings, shell-stdin secret
  literals, bounded credential value detection; optional PII layer
  (`redaction.pii.*`, off by default); custom RE2 inline rules
  (`redaction.custom_redactions`) and YAML/JSON rule packs under
  `.entire/redactors/` with sample self-tests. Placeholders become bare
  `REDACTED` (labels are diagnostics only), not typed.
- Known gaps called out in Entire's own docs: pasted images are stored
  **unredacted** by default for Claude Code, Codex and Pi (base64 inline or
  under `assets/`), no OCR/vision pass; `redaction.drop_images` is opt-in and
  off by default; OpenCode/Copilot CLI/Droid image handling is
  agent-shape-dependent. Transcripts also capture tool output/MCP content.
- Positive: Entire blanks attached request text (system prompt, instruction
  files, memory notes) before storing.

### How either composes with our layer

Our rule is absolute: our redaction runs at capture time before anything is
stored, with typed placeholders, context keywords, entropy, and no raw
storage. Composition therefore is: **borrowed provider → in-memory raw
normalised data → our redaction + mapper → git notes**. Never write the
borrowed tool's raw debug/cloud artefacts.

- With SpecStory in-process this is clean: providers return `SessionData` in
  memory; we map and redact before writing. Do **not** rely on
  `--debug-raw`: `ProcessSingleSession` calls `WriteDebugSessionData` with
  raw `SessionData` before markdown redaction, and debug raw also dumps raw
  native records — that would put raw prompts on disk. If we ever use the
  CLI as a subprocess, use `--no-cloud-sync --no-usage-analytics`, pass
  `--output-dir` outside the repo (or ignore `.specstory/`), and still run
  our own redaction on top of SpecStory's already-redacted markdown; but
  markdown-only output is lossy for structured fields (§8).
- For the known-format tier we can depend on `betterleaks` directly (MIT,
  Go library, `v1.10.1`, created 2026-02-03, pushed 2026-12-24, ~3.7k
  stars), which is the same scanner both candidates use. Our own layer must
  still add typed placeholders (`[REDACTED:api-key]` vs SpecStory's
  rule-id placeholders and Entire's bare `REDACTED`), context-keyword
  redaction, entropy redaction and the image policy. A rule-id placeholder
  can be preserved or mapped to our type vocabulary (keep the original rule
  id for audit, e.g. as a typed label).
- Entire's redaction cannot be cleanly layered without keeping its storage:
  its hook writes checkpoints to its refs before any layer of ours runs, so
  using Entire means trusting/accepting its defaults (bare placeholders, raw
  images) unless we fork its pipeline.

## 4. Commit linkage vs git-notes transport

- **SpecStory:** no commit linkage and no git hook integration found in the
  CLI docs/README/tree. It exports redacted markdown to
  `.specstory/history/` and optionally indexes/searches/syncs to its cloud.
  This fits our transport exactly: our post-commit hook invokes our capture
  integration, then writes the trailer + note (`refs/notes/promptpacket`).
  No competing store, no competing trailer.
- **Entire:** own commit-link model: agent hooks collect session context,
  git hooks add an `Entire-Checkpoint` trailer when a commit is made, and
  checkpoints are stored in `refs/entire/checkpoints/<shard>/<id>` (default
  since CLI 0.10.0; legacy branch `entire/checkpoints/v1`), pushed alongside
  code; an interactive "link this commit?" prompt / `commit_linking` setting
  is part of its flow. It also bundles git-hook installation, agent-hook
  installation, cloud/Git-forge features and checkpoint upload. Adopting
  Entire for capture would either replace the 2026-12-25 git-notes
  transport decision (notes chosen over shadow/own refs) or require running
  two storage pipelines, and it conflicts with "one capture integration"
  ownership of hooks.

## 5. Licensing and bundling with a single static Go binary

| | SpecStory CLI / providers | Entire CLI | betterleaks |
| --- | --- | --- | --- |
| License | Apache-2.0 (`LICENSE.txt`; CLI open source). No NOTICE file found at repo root in the tree checked | MIT (`LICENSE`) | MIT |
| Language/build | Go 1.27.5; goreleaser builds all targets with `CGO_ENABLED=0`; thin pure-Go SQLite driver (`modernc.org/sqlite v1.64.0`) | Go 1.27.5; goreleaser `CGO_ENABLED=0`; heavier dependency tree (go-git v6 beta, auth-go, bubbletea, betterleaks) | Go library |
| Go-module consumption | Module `github.com/specstoryai/getspecstory/specstory-cli` has no `/v2` path suffix, so Go module versioning rejects v2 tags: `specstory-cli/v2.17.0` exists as a git tag but is not a valid semver module version for that path. Consuming v2.17.0 requires a commit pseudo-version, `replace` or vendoring (or an upstream module-path fix) | Module `github.com/entireio/cli`; `v0.14.1` tags valid for v0 | — |
| Size | `specstory.exe` 47.7 MB uncompressed (Windows zip ~18.2 MB) | `entire.exe` 58.0 MB uncompressed (+ `git-remote-entire.exe` 9.5 MB, Windows zip ~25 MB / 25,115,120 bytes) | small scanner library |
| Packaging options | (a) import/vendor provider packages + `pkg/spi/schema` in-process behind our interface; (b) sidecar subprocess or embedded+extracted executable; (c) require separate install | subprocess/library, but pulls checkpoint/hook/platform stack | direct Go dependency |

Feasibility assessment:

- **In-process import (preferred for SpecStory):** keeps one static binary,
  no extra install, no temp executable, no raw markdown side files, and
  preserves structured `SessionData`. Provider packages are under `pkg/`
  (not the toolchain `internal/` directory) and import
  `pkg/spi`, `pkg/spi/schema`, `pkg/analytics` (PostHog — must be neutralised
  or forked out), `pkg/log`, and, for OpenCode, `database/sql` +
  `modernc.org/sqlite` (pure Go, cross-compiles). Apache-2.0 is compatible
  with our MIT project if borrowed files keep Apache-2.0 notices/license
  text and we do not imply SpecStory endorsement (trademark clause;
  "SpecStory" is a registered trademark). Risk: `pkg/` has no documented
  external API compatibility promise (provider SPI is designed for
  contributing providers upstream, not as a versioned library API);
  upstream moves and breaks internals without notice, so pin a commit
  pseudo-version (or vendor a subset), and expect small refresh PRs.
- **Sidecar/embedded subprocess (fallback):** preserves upstream binary
  behaviour and keeps our binary small, but either requires a separate
  install (violates pinned single-distribution simplicity) or embeds and
  extracts a ~48 MB third-party executable at runtime (antivirus/temp
  behaviour unverified on Windows); the CLI's output is redacted markdown,
  so structured fields (model/timestamps/thinking/usage) are lost or need
  markdown parsing; raw debug output violates never-store-raw. Not
  preferred.
- **Entire:** MIT eases reuse, but the capture path is agent hooks + git
  hooks + checkpoint storage + platform features, not a standalone provider
  interface. Consuming it as a sidecar installs hooks and writes its own
  config/refs into every consuming repo, competing with our hook installer
  and version pin; its capture pipeline is not cleanly separable from
  checkpoint writing. Sidecar size and dependency tree are the largest of
  the options.

## 6. Maintenance health (GitHub API, 2026-12-26)

| | SpecStory (`specstoryai/getspecstory`) | Entire (`entireio/cli`) |
| --- | --- | --- |
| Stars / forks / open issues | 1,403 / 94 / 57 | 5,436 / 522 / 477 |
| Created | 2024-12-13 | 2026-01-02 |
| Release cadence | v2.17.0 on 2026-11-06; v2.x burst from 2026-06-29 (v2.0.0) to 2026-11-06 (20+ v2 tags); 96 tags total; last push to `dev` 2026-12-24 (active, no new release in the ~7 weeks to 2026-12-26) | v0.14.1 stable 2026-12-15; frequent stable releases in 2026-10..12 (v0.11.5..v0.14.1); 86 prerelease nightlies among the latest 100 releases; still pre-1.0 |
| Contributors (API entries, including anonymous) | 22; top: belucid 634, bago2k4 265, gregce 91, jakelevirne 65, tenpaiyomi 49, marton78 14 → company-led, some community | 78; top: Soph 3080, peyton-alt 2212, gtrrz-victor 1499, pfleidi 968, MuskanPaliwal 935 → company-led, large active team |
| CI on Windows | `test-windows` on `windows-latest` runs `go test`; release builds `GOOS=windows` cross-builds too | `test-windows` and `test-canary-windows` on `windows-latest` |
| Model | Commercial open-core: Apache-2.0 CLI, paid cloud/Pro features (`specstory login`, cloud sync, skills) — default analytics on | Commercial open-core: MIT CLI, entire.com Git forge/cloud/continuous-memory platform; CLI usable account-free |

Maintenance risk with either: harness formats change continuously (both
tools' release notes are mostly format/parser fixes), and both are
company-led with commercial products above the open CLI. Because we keep
our own schema mapping/redaction/transport behind one interface, swapping or
forking the provider layer stays a bounded change.

## 7. Hook-time `sync` reliability vs watch mode

SpecStory has three capture paths: `specstory run <agent>` wraps the agent,
`specstory watch` keeps a background file watcher (`fsnotify`), and
`specstory sync` scans existing native session files and writes markdown
for the project. `specstory sync` is idempotent (`skips write when content is
unchanged`) and stateless, which suits a post-commit hook: each commit reads
whatever the harness has persisted to disk and needs no daemon lifecycle.
`watch` is a long-running process; its own release notes record a case
(v2.17.0) where the last turn of a Muse session was missed until the next
`specstory sync`, and the copilotide format notes record that the watcher
fires no callbacks for pre-existing files at startup. Our hooks run per
commit inside arbitrary terminals/containers, so a daemon that must be
started separately is a worse default; call `sync`-equivalent capture at
hook time, with watch as an optional user convenience outside our flow.

Reliability limits of hook-time sync (both candidates): it only sees session
state flushed by the agent at hook time. VS Code Copilot writes `.jsonl`
incrementally (snapshot + replace/append), OpenCode uses SQLite with a
read-only busy-timeout connection, Claude Code writes JSONL — the commit
hook normally runs after the agent turn finished, so the persisted state
should contain the prompts that produced the commit; a commit made mid-turn
may miss the final turn until the next commit. Entire explicitly addresses
mid-turn commits (docs: OpenCode supports commits before a turn ends; Entire
refreshes the exported transcript), and Entire's captures depend on agent
hooks being installed and loaded (existing agent processes do not load hooks
added after start; GUI git clients need hook binary paths; Windows hook
shell quoting required per-host wrappers and had a Windows-specific droid
bug documented in `agent-guide.md`). Those are moving parts our own hook
does not need if we read session files at commit time.

**Not verified in a live IDE:** flush timing for a commit made while a turn
or response is still streaming, and whether a hook-time `sync` sees the
just-finished turn in all three harnesses. Needs a field check on a real
machine before implementation locks the contract.

## 8. Structured-field preservation vs markdown-only

- SpecStory's `sync`/`run`/`watch` CLI writes **markdown only** to
  `.specstory/history/`; `list --json`/`watch --json` emit metadata/summary
  JSON lines (watch records session updates), not the full `SessionData`.
  `--print` prints markdown. The only structured export found is the hidden
  `--debug-raw`, which writes raw native records plus `session-data.json`
  (unredacted, before redaction) into `.specstory/debug/` — a debug
  artefact that conflicts with never-store-raw.
  The normalised, timestamped, per-message-model/thinking `SessionData`
  exists as a Go struct in-process. **So borrowing the library gives
  structured fields; borrowing the binary as a black box gives markdown**
  (and markdown can be parsed for model/timestamp headings — observed real
  output has `**Agent (model timestamp)**`, `**User (timestamp)**`, tool
  sections and collapsible `Thought Process` — but that is fragile and
  loses usage/IDs/ordering metadata).
- Entire stores structured checkpoint JSON (metadata: model, agent,
  created_at, files_touched, token usage, prompts) plus the full transcript
  in its checkpoint refs; reading it ties us to Entire's checkpoint API and
  storage, and metadata still lacks effort/normalised per-prompt timestamps.
- Conclusion: structured-field preservation is the decisive argument for
  in-process SpecStory providers rather than a sidecar CLI; it also
  satisfies the 2026-12-25 "one integration + per-harness field mappers"
  shape (the mappers consume `SessionData`, not markdown).

## 9. Windows behaviour — verified vs unverified (real Windows 11 x86_64, 2026-12-26)

Verified by actually running downloaded release binaries on this machine
(temporary directories; cleaned up):

- **SpecStory CLI v2.17.0:** `SpecStoryCLI_Windows_x86_64.zip` downloaded
  from the v2.17.0 release, SHA-256 matched `SpecStoryCLI_2.17.0_checksums.txt`;
  extracted `specstory.exe` 47.7 MB; `specstory version` → `2.17.0
  (SpecStory)`; `specstory --no-usage-analytics check copilotide` detected
  VS Code workspace storage at `%APPDATA%\Code\User\workspaceStorage` and
  reported the IDE "installed and ready".
- **SpecStory `sync` end-to-end on Windows:** to avoid touching any real
  project, a copy of a local VS Code workspace's `chatSessions` directory
  (7 session files, one 858 KB) was placed under a temporary
  `--user-data-dir copilotide:<temp>` with a synthetic `workspace.json`
  pointing at a temp project; ran
  `specstory --no-usage-analytics sync copilotide --no-cloud-sync --silent
  --no-stats --user-data-dir copilotide:<temp> --output-dir <temp>` from
  that project. Exit code 0; 4 markdown files written (165,946 chars) from
  7 session files; every file had session comment metadata, a timestamped
  filename, 21 `User` headings, 176 `Agent` headings, 134 `<details>`
  collapsible blocks (tool uses, edits, 5 "Thought Process" blocks), and 4
  `[REDACTED:generic-credential-uri]` placeholders. Agent headings carried
  model `copilot/auto` (unresolved) for these Feb-2026 sessions.
  This verifies path resolution, VS Code workspace matching, parsing,
  redaction and markdown output on Windows for `copilotide`.
- **Entire CLI v0.14.1:** `entire_windows_amd64.zip` downloaded,
  SHA-256 matched `checksums.txt`; extracted `entire.exe` 58.0 MB,
  `git-remote-entire.exe` 9.5 MB, LICENSE, README. `entire version` →
  `Entire CLI 0.14.1`, Go 1.27.5, windows/amd64. `entire agent list` listed
  antigravity, claude-code, codex, copilot-cli, cursor, factoryai-droid,
  opencode, pi. In a temporary git repo, `entire enable -y --agent opencode
  --local` exited 0 and wrote `.entire/.gitignore`,
  `.entire/settings.local.json`, `.opencode/plugin/entire.ts` (singular
  `plugin` on disk vs docs' `plugins` path) and git hooks `commit-msg`,
  `post-commit`, `post-rewrite`, `pre-push`, `prepare-commit-msg`,
  `pre-rebase`. No agent run or checkpoint was created.

Not verified on a real machine (treat as claims only):

- SpecStory PowerShell installer `install.ps1` (docs say
  `irm https://specstory.com/install.ps1 | iex`, installs to
  `%LOCALAPPDATA%\SpecStory\bin`, supports x64/ARM64; manual ZIP path was
  tested instead). Windows ARM64 binary not tested.
- SpecStory `opencode` and `claudecode` providers live on Windows (real
  local OpenCode database exists at `%USERPROFILE%\.local\share\opencode\opencode.db`,
  but its transcripts were not copied/read for this evaluation; OpenCode
  2.x schema matching and `busy_timeout` behaviour under an active session
  unverified). VS Code Insiders/VSCodium variants unverified.
- Live VS Code Copilot chat while running `watch`, or commit-time `sync`
  during an in-progress response; exact turn-flush timing.
- Entire capturing any session on Windows (no agent hooks exercised, no
  checkpoint written); Entire's VS Code Copilot capture via `copilot-cli`
  hooks in a real VS Code workspace (current docs vs older README conflict
  above); Entire image-storage behaviour in practice (docs only).
- Dev-container topology below.

## 10. Dev-container topology (session files on Windows host, git/hooks in Linux container)

- SpecStory's `copilotide` provider resolves workspace storage as:
  `--user-data-dir` override → (WSL only) Windows-side
  `/mnt/c/Users/*/AppData/Roaming/<data-dir>` → OS default
  (`~/.config/<data-dir>` on Linux, `%APPDATA%\<data-dir>` on Windows).
  Workspace matching has four methods: canonical path equality; **folder
  basename equality for remote workspaces only (SSH, tunnel, dev-container
  URIs)**, because those paths live on another machine/inside a container;
  workspace-file folder lists; and `.code-workspace` membership. The
  copilotide format doc and README explicitly list dev containers, SSH and
  tunnels, and `--user-data-dir` is documented as useful for reading a
  Windows-side install from WSL.
- A Linux dev container does not have the Windows host `%APPDATA%` unless
  the user bind-mounts `…/Code/User` (or the parent `…/Code`) into the
  container; the WSL special case is not available there. The
  `--user-data-dir` override is the IDE user-data directory itself — the
  parent of `User`; the provider appends `User/workspaceStorage`. With the
  host `Code` directory mounted at `<mount>/Code`, passing
  `--user-data-dir copilotide:<mount>/Code` should let the Linux-side
  CLI find host `workspaceStorage` entries and match the container project
  (`/workspaces/<repo>`) by basename. Basename matching can collide if the
  host storage contains several same-named folders opened as remotes;
  behaviour with multiple matches unverified.
- Consequence for our hook-time capture: in a dev container, the post-commit
  hook runs inside the container and cannot read host VS Code Copilot
  session files unless the user mounts the VS Code user-data directory
  (configuration/README concern for `init`). Without the mount, VS Code
  Copilot capture yields no logs in that topology (our "missing log = a
  finding" path) — borrowing SpecStory does not remove the need to
  document/enable the mount. OpenCode (inside container) and Claude Code
  (inside container) write session data in the container home and are
  unaffected by the host/container boundary, subject to the same
  per-project path matching.
- Entire's hook model in the same topology: agent hooks installed in repo
  config run where the agent runs; for VS Code remote dev containers the
  hook command must resolve `entire` in that environment. Given Entire's
  own documented Windows/cmd.exe hook quoting problems and GUI-git hook path
  requirements, this is at least as fragile as mounting the session
  directory; unverified. No dev-container test was run.

## 11. Reasoning-field cost per harness

In the architecture, reasoning tail (capture default last 2,000 chars,
configurable, redacted like prompts and truncated at a word boundary; display
rendering truncates the stored tail further to per-view limits) is optional and
included only if cheap; reasoning effort is optional.

| Harness | With borrowed SpecStory providers | With Entire | Own parsing cost |
| --- | --- | --- | --- |
| VS Code Copilot | Thinking exposed as a `thinking` message extracted from tool-call metadata (`ExtractThinkingFromMetadata`); model resolved from auto-mode response where present; real run had 5 "Thought Process" blocks. Cost: take tail of the thinking part in the mapper; partial when a model emits no thinking text | Not normalised in metadata; would require parsing stored transcript/tool-call rounds | High: understand response array + result.metadata tool-call rounds schema (same logic SpecStory already maintains) |
| OpenCode | Reasoning parts become `thinking` content; encrypted reasoning has only an opaque blob and no text (no tail available for those); token usage includes a reasoning field. Cost: small mapper; partial by model | OpenCode plugin exports transcript via `opencode export`; not normalised reasoning/effort | Medium-high: 2.x SQLite schema, message part JSON, encrypted case |
| Claude Code | Thinking blocks preserved as `thinking` content; thinking duplicates signed blocks deduplicated per comments. Cost: small mapper | Full transcript via hooks; not normalised | Medium: JSONL records, thinking/signature blocks, sidechains |

Reasoning effort is not exposed by either tool for any harness in the
models checked; leave it absent. If the evaluation's "reasoning-field
implementation cost" means full reasoning capture: neither v1 schema nor
architecture wants full reasoning stored; only the tail. Borrowing
SpecStory makes the tail nearly free for the two launch harnesses; own
parsing would duplicate upstream work for partial benefit.

## 12. Recommendation and tradeoffs

**Recommendation: borrow SpecStory (in-process Go provider layer) as the
single capture integration for all three harnesses; keep our redaction and
git-notes transport; per-harness mappers convert `SessionData` to our
schema; do not use Entire; fall back to own parsing only for a harness/field
that fails the field check.**

Tradeoffs and conditions:

- (+) Covers both launch harnesses plus Claude Code with existing session
  files (no agent hooks/plugins required for reading), reads the VS Code
  Copilot formats directly on Windows (verified), structured fields
  preserved in-process, no competing transport, Apache-2.0/MIT compatible
  with a static Go binary, pure-Go stack, real Windows CI.
- (−) Depends on upstream internal `pkg/` shape and cadence: pin a
  release/commit, vendor a provider subset (strip analytics), expect parser
  refreshes as harness formats change; include Apache-2.0 attribution and
  avoid SpecStory branding.
- (−) Not all schema fields are uniformly populated: `copilot/auto` was
  observed unresolved on real Feb-2026 sessions; per-prompt files-changed
  needs aggregation from tools/path hints; usage coverage varies; effort is
  absent; thinking is partial for encrypted OpenCode. These are optional
  fields except model, which is core — field-check model resolution on
  freshly created sessions before freezing the contract.
- (−) Dev-container topology still needs a host VS Code user-data mount and
  `--user-data-dir`; document in `init`/README; absent mount falls to
  missing-log finding.
- Trigger to revisit per-harness: if `copilotide` model resolution or a
  core field stays missing on current VS Code Copilot sessions, add a
  narrow own resolver/parser for VS Code Copilot while keeping the
  interface; if SpecStory stalls or changes licence/unbundling becomes
  hostile, swap the provider implementation behind the same interface.

Alternatives considered:

- **Borrow Entire:** rejected — transport/hook conflict, agent hooks
  required, bare `REDACTED` placeholders, images unredacted by default,
  heavier binary/dependency/platform coupling, VS Code Copilot coverage
  contradictory/unverified.
- **Parse ourselves:** rejected for v1 — three native formats plus harness
  skew; only revisit per harness if borrowing fails core fields.
- **Sidecar SpecStory binary:** rejected as default — extra install or
  embedded executable, markdown-only structured loss, raw debug path
  conflicts with never-store-raw.

## 13. Open questions / items to settle before implementation

1. Decided (2026-12-26): [ADR 0002](adr/0002-capture-integration.md) is
   **Accepted** — in-process SpecStory borrow behind a capture interface that
   stays open to future capture tools; dependencies that make sense to
   integrate those tools are permitted.
2. Confirmed (2026-12-26): vendoring/importing
   `pkg/providers/{copilotide,opencode,claudecode}` + `pkg/spi/schema` under
   Apache-2.0 attribution is acceptable policy; refresh cadence is handled at
   implementation time.
3. Resolved (2026-12-28, issue #50): current/real VS Code Copilot sessions
   include `request.modelId` (`copilot/gpt-5-mini` or unresolved
   `copilot/auto`) and `autoModeResolution` response items when auto mode
   resolves; the mapper prefers the resolved model, keeps `copilot/auto`
   literal/unresolved when unresolved, and maps `promptTokens`/`outputTokens`
   from result metadata when present (usage was previously "none found").
4. Confirmed (2026-12-28, issue #50): the hook-time override is the local
   per-clone git config key `promptpacket.copilotideUserDataDir` (the
   documented `--user-data-dir` style path, optional `copilotide:` prefix);
   mount the host `Code`/user-data directory (parent of `User`) and set it in
   the container clone; missing visibility warns loudly as a missing log. See
   [configuration.md](configuration.md#harness-session-discovery-and-remote-ssh--dev-container-override).
5. Confirmed (2026-12-28): image policy recorded in the
   [ADR 0002 amendment](adr/0002-capture-integration.md#amendments) —
   SpecStory's `SessionData` has no image type (nothing to store); the mapper
   must reject/drop any binary field and record that images are not captured
   (never store raw image data).
6. Resolved (2026-12-28): after redaction-library evaluation did not meet the
   corpus bar, the hand-rolled deterministic engine was retained (see
   [ADR 0003](adr/0003-redaction-security-model-and-immutable-floor.md)).
   ADR 0002 still permits sensible dependency choices for future integration.

## 14. Decision status

Maintainer decision recorded 2026-12-26: [ADR 0002](adr/0002-capture-integration.md)
is **Accepted** (in-process SpecStory borrow behind an interface open to
future capture tools, dependencies permitted as sensible). Capture
implementation began in issue #50 (2026-12-28); see the implemented approach
and field-check results below.

## 15. Issue #50 implementation field check and dependency approach (2026-12-28)

**Dependency approach chosen: minimal adapted vendored subset of SpecStory CLI
tag `v2.17.0` (commit `7f45c94839e725957adc67bb4bd6f02fa9ebac0c`) in
`internal/capture/*.go`**, with the upstream Apache-2.0 license text and
attribution in `internal/capture/specstory/LICENSE` and
`internal/capture/specstory/NOTICE.md` (that directory holds only attribution
files; the adapted provider Go code lives in `internal/capture`). A direct
module dependency on
`github.com/specstoryai/getspecstory/specstory-cli` was rejected for this
slice because importing `pkg/providers/{opencode,copilotide}` compiles their
`provider.go` files, which import `pkg/analytics` (PostHog) and pull the
upstream CLI/watcher/exec/markdown/debug-raw surface plus telemetry/cloud
dependencies; the ADR/brief require analytics/cloud/telemetry not to be
compiled or called and debug/raw/markdown paths stripped. The vendored subset
copies/adapts only the provider/schema/storage-reading logic that is needed
(OpenCode SQLite schema/query/native message and content-part decoding; VS Code
Copilot JSON/JSONL envelope loader, workspaceStorage matching, response/model/
thinking/path extraction) with analytics, cloud, watcher/daemon, exec,
app-launch/mint, reconstruction, debug/raw export and markdown rendering
removed. Pure-Go SQLite (`modernc.org/sqlite v1.61.1`, the version pinned by
upstream v2.17.0's go.mod) is a normal checksummed Go module dependency; no
CGO and no network at runtime. Upgrade path: refresh the vendored files from a
new upstream tag/commit through a reviewed PR gated by the provider contract
tests and `internal/capture` fixtures, updating `NOTICE.md`; if upstream later
exposes a clean analytics-free provider package with a valid module version,
switching to a pinned module dependency is a contained change behind the same
`internal/capture` interface. Attribution/trademark: Apache-2.0 notices kept,
SpecStory name not used in user-facing branding or to imply endorsement.

**Live Windows field-check results (2026-12-28; value-free):**

- **OpenCode 2.4.3 SQLite schema:** `session_v2`/`session_message` match the
  borrowed schema, but current OpenCode stores assistant content parts
  (reasoning/text/tool) in a separate `session_part` table keyed by
  `message_id`/`ordinal` rather than inside `session_message.data.content`
  (checked DB had 479k+ part rows; upstream v2.17.0 does not read that table).
  The vendored subset was adapted to merge `session_part` parts per assistant
  message while still accepting legacy embedded `content`. Part tool inputs use
  `path`/`filePath`/`command`/`workdir` fields; `write`/`edit` provide
  `filesChanged` and read/grep/search paths provide targeting hints. Reasoning
  text is decoded where present; encrypted-only reasoning has empty text and is
  omitted. Session directory values are case/slash-normalized for Windows
  project matching; read-only SQLite uses a 1s busy timeout so a locked DB
  warns/fails inside the commit-path timeout instead of stalling. Child/subagent
  sessions (`parent_id` set; the live DB had 2083 of 2346 session rows) are
  classified orchestrator and excluded by default without reading their message
  history. Issue #51 / [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md)
  adds opt-in direct-child capture for matched OpenCode child sessions
  (`orchestratorPromptCapture` + strict `orchestratorCaptureRules` / local
  exact-session key); grandchildren are never selected and default behavior is
  unchanged.
- **OpenCode full reasoning size:** live sessions held ~1.35–1.43M characters
  of reasoning parts per long session (about 45k per prompt). Redacting full
  reasoning on the commit path exceeded the hook time budget, so a positive
  `reasoningTailLength` (capture default 2000) redacts a bounded raw suffix
  (`max(2*N+512, 1024)` runes) before taking the last N redacted runes at a
  word boundary; leading reasoning could never
  be stored and the retained suffix preserves redact-then-truncate. Never
  stores full/raw reasoning.
- **VS Code/Copilot `copilotide`:** live `workspaceStorage` had `.jsonl`
  incremental sessions (kind 0 snapshot + kind 1/2 updates); `copilotide`
  workspace matching with `file://` and `vscode-remote://` URIs works, and
  `request.modelId` plus `autoModeResolution` resolved models where present
  (old `copilot/auto` still kept literal/unresolved). `result.metadata` on some
  requests carries `promptTokens`/`outputTokens` (mapped to input/output usage);
  textEditGroup/tools carry paths for `filesChanged` and targeting;
  tool-call-round narration provides the cheap reasoning tail.
- **Decoded attachments/images:** user `files[]` attachment bodies are never
  decoded or stored; prompt attachments do not create entries; binary/NUL/
  invalid-UTF-8 prompt text is dropped; mapped entries proved free of raw
  synthetic secrets/prompts through pending, watermark, notes and hook logs.
- **Live Windows hook pass (controlled copies of real local session data in
  scratch repositories, no synthetic pending seed):**
  - OpenCode: one copied real local session row set (`session_v2`,
    `session_message`, `session_part`, directory remapped to the scratch repo)
    through the installed commit hook produced 1 redacted entry with typed
    placeholder `[REDACTED:...]`, core fields, human origin, resolved model;
    notice `extract` and `review-table` showed it, `doctor` exited 0 with the
    capture check `ok` (locations/watermark/details), `pending.json` was
    consumed, watermark written; a no-new-prompts commit left spool absent and
    watermark byte-identical with the missing-log warning; copying a second real
    local session row set into the same DB then produced exactly 1 new entry
    for that new conversation (no re-emission). No real prompt/secret text was
    echoed in hook stderr, watermark or review output beyond the redacted log.
  - VS Code/Copilot: a copied real local `workspaceStorage` directory (4
    session conversations with prompts across 7 `.jsonl` files, workspace
    metadata pointed at the scratch repo, session files unchanged and the
    scratch repo config widened `attachStaleWindowDays` because the local
    sessions predate the default 30-day window) through the installed hook
    produced 21 human-origin entries across 4 conversations: 17 resolved models
    and 3 unresolved literal `copilot/auto` entries; `extract`/`review-table`
    showed them (Model column), `doctor` exited 0 with capture status `ok`,
    workspaceStorage override details and a sane watermark; no real prompt
    text appeared in hook stderr/watermark beyond the redacted log (these real
    prompts contained no secret patterns so the note had no typed placeholder;
    synthetic secret fixtures prove typed redaction). Setting the override to
    a missing path made `capture --dry-run` warn loudly with the config key
    (missing log).
- **Remote/container:** discovery resolves default OS workspaceStorage and
  configured `promptpacket.copilotideUserDataDir` overrides; remote
  `vscode-remote://ssh-remote`/`tunnel`/`dev-container` folder URIs use direct
  path or basename matching and local/unmatched visibility without an override
  warns loudly as a missing log. A live Remote-SSH/dev-container run on a
  second host/container was not available on this Windows-only pass; fixture
  and E2E tests cover the topology.
- **Azure DevOps two-repo live workspace:** the two-sibling-repo multi-root
  targeting path is covered by a real-git E2E test with installed hooks; this
  Windows verification pass had no `az` CLI and no Azure DevOps PAT environment,
  so a live Azure DevOps workspace check on Windows remains for a separate
  verification pass on a machine with those credentials (no PAT/credentials
  used here).
- **Remaining unverified / follow-up:** live Claude Code real-transcript
  validation (the provider implementation and synthetic fixtures are in §16),
  live remote/container host, VS Code Insiders/VSCodium variants, and a real
  Azure DevOps workspace remain follow-up/unverified; full-reasoning bounded
  suffix is an implementation contract note for D4, including the documented
  residual for an unusually long secret straddling the raw-suffix cut (see
  [schema-proposal.md](schema-proposal.md) §8 and
  [configuration.md](configuration.md)).

## 16. Issue #62 Claude Code provider implementation (2026-12-29)

**Scope and posture:** the third built-in provider (`claudecode`, visible as
`Claude Code`) sits behind the existing `capture.Provider` interface
(`Name`/`Capture`/`Inspect`) in `internal/capture/claudecode.go`. It is a
narrow own JSONL reader/mapper (ADR 0002's standing per-harness fallback), not
vendored SpecStory code, because the Claude Code mapper only needs a subset of
the format and the upstream provider carries analytics/cloud/debug surfaces.
There is **no live real-world Claude Code transcript validation in this
change**: the maintainer does not use Claude Code day-to-day, so format
assumptions below are checked against public Claude Code JSONL format
descriptions and the open SpecStory `claudecode` provider code; a volunteer
Claude Code tester should run a live validation pass before treating the
assumptions as settled.

**Format assumptions (synthetic fixtures only; no real prompts in the repo):**

- Session transcripts live at
  `<config>/projects/<encoded-project>/<session-id>.jsonl`, where the default
  config directory is `~/.claude` (or `$CLAUDE_CONFIG_DIR`) and the encoded
  project folder replaces every character outside `[A-Za-z0-9-]` with `-`
  (Unix `/Users/me/app` -> `-Users-me-app`; Windows `C:\Users\Me\app` ->
  `C--Users-Me-app`). Sessions are direct `*.jsonl` children of a project
  directory; nested `projects/<project>/<session>/subagents/` and
  `tool-results/` are not session prompts and are not read; `*.orphaned-*`
  backup transcripts are skipped to avoid duplicate history.
- Each line is a JSON object with `type` (`user`, `assistant`, `system`,
  `summary`, and bookkeeping types), `uuid`/`parentUuid`, `sessionId`,
  `timestamp` (ISO 8601), `cwd`, `isSidechain`, `isMeta`, `isCompactSummary`,
  `isApiErrorMessage`, optional `origin.kind`/`turnOrigin` and `message`.
- Human prompts are `type:"user"` records with string content or text content
  blocks, classified against D10/D11: tool-result envelopes (`tool_result`
  blocks), sidechain/subagent records (`isSidechain`; orchestrator-classified
  and excluded), meta/injected records (`isMeta`), compaction summaries
  (`isCompactSummary` and the continuation marker), warmup sentinel phrases
  (exact `warmup`/`warmup:`/`warmup message`/`warmup prompt`/etc., not every
  text merely starting "Warmup" so near-miss human prompts are kept),
  slash-command/local-command scaffolding tags, task notifications, hook
  feedback, interrupt/peer markers, shell `!` commands (known `<bash-input>`/
  `<bash-stdout>`/`<bash-stderr>` tags or shell-looking `!` commands such as
  `!git …`/`!./script`/`!CMD=…`; near-miss `!important: …` human prompts are
  kept) and attachment/image-only records are excluded. Injected
  `<system-reminder>` blocks are stripped before classification. Non-human
  origin/turnOrigin user records excluded after a human prompt close the open
  turn (so following assistant model/usage/evidence cannot attach to the prior
  prompt); task/peer notifications stay in-turn. `promptOrigin: "human"` is
  emitted for captured prompts. Unknown record types and unknown content block
  types are ignored forward-compatibly; images/binary blocks are never decoded
  or stored.
- Assistant records provide per-message `message.model` (primary model is the
  first responding model; distinct models in a response populate
  `messageModels`), decoded `type:"thinking"` blocks for the optional
  reasoning tail (empty/signed-only/`redacted_thinking` opaque blocks are
  omitted; duplicate thinking text is deduped; redaction then truncation still
  happens in the shared mapper), and `message.usage`'s four token fields
  (`input_tokens`, `output_tokens`, `cache_creation_input_tokens`,
  `cache_read_input_tokens` -> normalized `inputTokens`/`outputTokens`/
  `cacheWriteTokens`/`cacheReadTokens`; repeated assistant records with the
  same `message.id` are not double counted). `message.content[].tool_use`
  inputs give path hints (read/search/shell) and changed paths (write/edit/
  notebook tools); relative paths resolve against the record `cwd`.
- Timestamps are parsed once per record as RFC 3339 into chronological
  `time.Time` values and emitted UTC (millisecond precision retained); ordering
  is a total order ranking parseable records before unparseable records, then
  chronological time for parseable records (mixed precision and non-Z offsets
  sort correctly), then file/append-line tiebreak for equal times and for
  unparseable records; a malformed/missing prompt timestamp is skipped with a
  value-free count warning.
- **Strict parse-change posture:** malformed JSONL lines, malformed record
  metadata/flag fields (JSON decode failures such as wrong-typed top-level
  fields), or malformed required structure on prompt-bearing/attributable
  `user`/`assistant` records (missing/non-object `message`, wrong-typed required
  fields, bad content block shape, wrong-typed thinking/text/tool_use name,
  invalid usage shape) produce a loud value-free warning naming `claudecode`,
  the safe identifier-charset session label (rune-truncated, else
  `(unnamed session)`) and a count, and skip that session's prompts rather than
  silently dropping them. Exclusion-flagged records
  (meta/sidechain/compact/API-error/non-human-origin/synthetic) skip strict
  message/content validation only (their message may be absent or malformed);
  malformed JSON lines or invalid record metadata/flag fields still fail loud.
  Unknown unrelated record/block types remain tolerated. Diagnostics never echo
  prompt text, tool output, secrets or arbitrary field values.
- **Read-only bounds and safety:** only direct `*.jsonl` files under the
  projects roots are read; each file is capped at 64 MiB and the scan at 2,000
  files (oversized/capped/scan-limit warnings value-free; no aggregate
  total-byte cap across the scan is applied — recorded residual, bounded per
  file and count); symlinks are not followed; Windows UNC/device paths are
  rejected before filesystem access.
  No network calls and no writes outside the shared capture pending
  spool/watermark.
- **Incremental capture:** provider-level file-identity state caches parsed
  file size/mtime/session id/relevance; recent per-conversation cursors hold
  file stamps plus the native prompt `uuid` set already emitted, so a resumed
  or rewritten transcript deduplicates already-captured prompts and an
  unchanged session file set skips parsing (`CachedSkip`); a zero-entry sync
  also persists changed file/cursor state (no pending write; ADR 0005
  2026-12-29 amendment) so an assistant/tool-only append does not re-parse the
  file until the next human prompt. File truncation,
  rotation or reset warns value-free and reprocesses safely at-least-once
  (transport triple dedupe absorbs duplicates). Stable `entryId` is the native
  record `uuid` (fallback `session#sequence`); sequence is the deterministic
  1-based human-prompt ordinal over records ordered by parsed chronological
  time (parseable records before unparseable, then file/append-line tiebreak);
  duplicate `uuid` records keep the earliest position.
- **Multi-repo attribution and branch:** file evidence from write/edit tool
  uses plus path/shell hints, record `cwd`, and direct/multi-root rules decide
  repository targeting as for Copilot; session-wide evidence is accumulated
  from all parsed attributable assistant tool paths (including already-captured
  prompts/orphan tool records) so incremental scans and full/backfill scans
  compute the same directness; prompts with no in-repo evidence in a
  multi-root/ancestor workspace are skipped, never leaked across sibling
  repos. The provider never stamps `branch`/`branchBasis`; attach-time reflog
  attribution applies downstream and ambiguous branch attribution remains
  explicit `unknown`.
- **Override:** local per-clone git config key
  `promptpacket.claudecodeUserDataDir` (multivalue, optional `claudecode:`
  prefix) names a Claude config directory (containing `projects/`) or a
  `projects` directory; `$CLAUDE_CONFIG_DIR` is honoured as the
  harness-native location when neither explicit locations nor the local
  override is configured. Missing/unreadable/empty/UNC overrides warn loudly
  as a missing log and name the key. The override is machine topology config,
  not a layered behavior setting.
- **Doctor:** `Inspect` reports the Claude Code projects location(s),
  override state, metadata-only visible/recent session counts, and watermark
  file-cursor ahead/missing/shrunk checks; it never prints prompt/session
  content and writes nothing. Doctor visible counts use session metadata
  (`cwd` inside or ancestor of the repo); an unrelated-cwd session visible
  only through in-repo tool evidence is a known residual (capture still
  attributes it on capture; doctor counts it only when its cwd is relevant).
- **Backfill:** works automatically through the existing provider full scan
  (`promptpacket backfill`); no Claude Code special-case is needed. Backfill
  caveats (timestamps are prompt record time, no trailers, reflog branch at
  backfill time, current rule layers) match the generic provider caveats in
  [backfill.md](backfill.md).

**Known unknowns / follow-ups (flag for a volunteer tester):** aggregate scan
budget is per-file (64 MiB) × count (2,000) with no total-byte cap; structural
session/file identifiers are stored unredacted in local cursor/state metadata
per the existing provider contract (no prompt text). Real Claude
Code versions may add/mutate record types, fields, block shapes, slash-command
tags or subagent storage; live field checks needed for session file naming
across Windows/macOS/Linux, real reasoning blocks (signature/duplicate shapes),
usage double-counting across assistant content-block records, sidechain
interleaving, and whether `isCompactSummary`/warmup/slash-command classifications
match current releases. Observed newer-format `type:"attachment"` records with
`attachment.type:"queued_command"` (prompts typed while the agent is working)
and slash-command `<command-message>` prompts are excluded/not captured in this
first implementation; a live field pass should decide whether they belong in
the human-prompt set. No real Claude Code transcript or live agent run was
used here; all tests use synthetic fixtures. A future `weekly`/release-time
field pass should replace these assumptions with observed values and refresh
this section; the ADR 0002 amendment records the durable source/read-bounds/
override/fail-loud posture.
