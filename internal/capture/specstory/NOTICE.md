# Third-party notice: SpecStory CLI provider subset

The files in `internal/capture` that implement the OpenCode SQLite session
reader and the VS Code/Copilot (`copilotide`) session loader/parser/workspace
matching are adapted from the open-source SpecStory CLI project:

- Upstream project: https://github.com/specstoryai/getspecstory
- Upstream tag: `specstory-cli/v2.17.0` (v2.17.0)
- Pinned upstream commit: `7f45c94839e725957adc67bb4bd6f02fa9ebac0c`
- Upstream license: Apache License 2.0 (see `LICENSE` in this directory)
- Upstream module path: `github.com/specstoryai/getspecstory/specstory-cli`

Upstream files used as the basis (read and adapted at the pinned commit):

- `specstory-cli/pkg/providers/opencode/database.go` — OpenCode DB path
  resolution, read-only SQLite opening/busy timeout, schema verification,
  session/message snapshot queries and record shapes.
- `specstory-cli/pkg/providers/opencode/agent_session.go` and
  `markdown_tools.go` — OpenCode native message/part record shapes, record-type
  classification (user/assistant/shell/synthetic/system/skill/compaction/idle/
  lifecycle), assistant content-part handling (text/reasoning/tool), model refs,
  token usage mapping and tool path-hint extraction.
- `specstory-cli/pkg/providers/copilotide/types.go` — VS Code Copilot
  chatSessions types.
- `specstory-cli/pkg/providers/copilotide/loader.go` — JSON and JSONL
  (kind 0/1/2) envelope parsing and key-path update helpers.
- `specstory-cli/pkg/providers/copilotide/parser.go` — auto-mode model
  resolution, tool-call round narration/thinking extraction and response shape
  parsing.
- `specstory-cli/pkg/providers/copilotide/agent_session.go` and `provider.go` —
  request/exchange/model/response ordering concepts (the vendored adaptation
  keeps our schema mapping direct instead of upstream markdown rendering).
- `specstory-cli/pkg/providers/vscode/workspace.go` and
  `specstory-cli/pkg/providers/copilotide/{workspace.go,path_utils.go}` — VS
  Code workspaceStorage matching concepts (direct canonical path, multi-root
  workspace files, remote-URI basename matching, user-data-dir override,
  chatSessions listing).
- `specstory-cli/pkg/spi/schema/types.go` — normalized model/usage type shapes
  and provider-info concepts (our mapping targets `internal/logschema`
  `promptreceipts-log/0.2`).
- `specstory-cli/pkg/spi/path_utils.go` and `fence.go` — URI/path decoding,
  filename helpers and shell/path hint utilities (only the small helpers our
  mappers need are reimplemented without `net/url`).

## Adaptations in this repository

The vendored subset is trimmed and adapted rather than a full provider import:

- Removed (not imported, compiled, vendored or called): analytics/telemetry/
  cloud code (`pkg/analytics`, PostHog, OTLP), CLI command/cobra/UI/glamour
  markdown rendering, watcher/daemon (`fsnotify` watchers), `opencode`/`code`
  process execution, VS Code app launch/mint/state-db writers, reconstruction/
  resume flows, debug/raw side-file writing (`--debug-raw`, `.specstory/debug`)
  and upstream markdown generation. No network call exists in capture.
- Rewritten imports to local packages (`internal/logschema`,
  `internal/redaction`) and `database/sql` with the pure-Go
  `modernc.org/sqlite` driver pinned at `v1.61.1` (the version used by upstream
  v2.17.0).
- Adapted the OpenCode reader to merge assistant content parts from the
  `session_part` table when present (live OpenCode 2.4.3 stores reasoning/text/
  tool parts there), while retaining the upstream `session_message.data.content`
  shape for older databases, and to map directly to the promptreceipts
  `promptreceipts-log/0.2` schema with our capture-time redaction.
- Replaced `net/url`-based URI decoding with a small local percent decoder so
  the commit-path internal import closure stays network-package free.
- Copilot `result.metadata.promptTokens`/`outputTokens` fields were added from
  the live field check; model display names and unresolved model handling are
  our mapper logic.

Upgrade path: refresh these adapted files from a newer upstream tag/commit in
a reviewed PR gated by the provider contract/fixture tests, updating the tag,
commit hash and file list in this notice. If upstream later exposes a clean
analytics-free provider package under a valid Go module version, it can replace
the vendored subset behind the same `internal/capture` interface.

The upstream project is not affiliated with promptreceipts and does not endorse
this product; the SpecStory name is used only for attribution.
