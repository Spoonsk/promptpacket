# ADR 0016: Opt-in direct-child orchestrator/top-level agent prompt capture

Status: Accepted (2026-12-29)

## Context

PromptPacket is human-first: ADR 0004 D10 and ADR 0008 decide that top-level
human prompts are captured by default and orchestrator/subagent prompts stay
excluded. At capture time OpenCode child sessions (`session_v2.parent_id` set)
are classified `promptOrigin: "orchestrator"` and not read; the OpenCode
provider only queries top-level sessions (`parent_id IS NULL`). The transport
pollution filter (ADR 0005, vector 8) excludes any pending entry labelled
`promptOrigin: "orchestrator"` with a value-free count and source/id warning.

The maintainer decision on issue #51 (comment 2026-12-29T04:52:32Z, recorded
here because durable decisions do not live only in issue comments) settles the
opt-in design for reviewing an orchestrator's prompts to its subagents without
changing the default. Human-first review remains the default; teams that want
orchestrator prompts reviewed in their repo must opt in explicitly, and an
organization must be able to force capture off.

## Decision

### Default, setting and precedence

- **Default unchanged (human-first):** `orchestratorPromptCapture` is a
  documented boolean behavior setting with built-in default **false**. When
  false, OpenCode child sessions are not read/captured, orchestrator entries are
  excluded by transport with the existing count/source-id warning, and no
  matcher rules apply. Default behavior for normal users is identical to
  before issue #51.
- **Layered behavior setting:** `orchestratorPromptCapture` resolves through the
  existing default → committed repo `.promptpacket.json` `settings` → machine
  config → org-policy bounds/locks precedence (ADR 0007). Org policy can lock or
  force it off (`{"forced":false}` / `{"allowed":[false]}`); an explicit
  repo/machine `true` against a forced-false policy fails loud naming the setting
  and policy constraint (init/config exit 1; hooks warn and fall back to the safe
  built-in default **false** without blocking the commit). Wrong types/unknown
  settings fail loud under the existing strict parser and value-free diagnostics
  (ADR 0011). No environment override exists.
- **One opt-in matcher list:** capture requires both the effective setting to be
  `true` and **at least one matcher rule** (configured committed or locally).
  With `true` and no rules nothing is captured; rules configured while the
  setting is false are parsed/validated but inert. A match-all rule is the
  explicit repo-wide opt-in. This is one list with structural match fields, not
  three separate feature flags.

### Structural identification and direct-children scope

- **Structural, never content-guessing:** a subagent/child session is one with
  a parent link (`session_v2.parent_id`). A prompt from a direct child session
  is classified `promptOrigin: "orchestrator"`. No prompt text is inspected to
  guess authorship.
- **Direct children only:** the OpenCode reader selects top-level sessions
  (`parent_id IS NULL`) and, only when the effective matcher is active, direct
  child sessions whose `parent_id` is a top-level session id. Grandchildren
  (`parent_id` pointing at a child) are never selected, read or captured, even
  by match-all/title/agent rules. There is no hierarchy walk or depth setting.
  The shared capture guard additionally requires structural child linkage (a
  session parent id or explicit per-record parent id) before an orchestrator
  record can be opted in, so a future provider that folds subagent messages
  into a top-level conversation cannot be opted in by match-all/source rules.
- **Provider scope:** OpenCode is the built-in provider with a structural parent
  link and cheap child title/agent metadata, so issue #51 implements opt-in
  direct-child capture for OpenCode only. Claude Code sidechain/subagent records
  and other providers remain excluded; the shared `capture` matcher seam allows
  a future provider with structural child sessions to participate without
  changing the configuration shape.

### Matcher rule fields, globs and match-all

- **Committed repo placement:** `.promptpacket.json` accepts a top-level
  `orchestratorCaptureRules` array (the team can commit "we review orchestrator
  prompts here"). Unrelated top-level fields remain preserved.
- **Rule shape (strict JSON):** each rule is an object with optional selector
  fields; all fields a rule sets must match (logical AND); at least one selector
  must be set:
  - `source` — exact source harness id (`opencode`, `copilot`, `claudecode`;
    safe identifier, at most 64 characters). A `source`-only rule selects every
    direct child from that harness; combined with other fields it scopes them.
  - `sessionId` — exact native child session id (safe token, at most 256
    characters).
  - `title` — glob on the child session title. Only `*` (any rune sequence,
    including empty) and `?` (one rune) are special; all other runes are
    literal. Matching is case-sensitive. An absent/empty title never matches a
    title rule.
  - `agent` — glob on the responding agent name (first non-empty assistant
    `agent` for the prompt in OpenCode; same glob syntax/case). An absent/empty
    agent never matches an agent rule.
  - `matchAll` — strict boolean `true` selects every direct child; it may only
    be combined with `source` (restricting match-all to a harness). `false`,
    wrong types and combining it with `sessionId`/`title`/`agent` are rejected.
- **Strict parsing and bounds:** duplicate object keys at any nesting level,
  unknown fields, wrong types, empty rules and invalid values are rejected with
  value-free errors naming only the config field and rule index/field name
  (never echoed session ids, titles, agent names or globs). Fixed structural
  bounds: `MaxRules = 64`, pattern length `256`, source id `64`, session id
  `256`. These are structural constants, not behavior you tune. On the commit
  path invalid committed rules are warned and ignored; because the local
  per-clone exact-session key is additive, a valid local rule can still activate
  capture while the effective setting is true (otherwise capture stays
  disabled); `init` and `config` fail loud instead.
- **Local per-clone mirror of `excludeConversation`:** the local git config key
  `promptpacket.captureOrchestratorSession` (multivalue, never committed) uses
  the same `<source>/<id>` value shape as `promptpacket.excludeConversation`
  but validates source and session ids more strictly (safe source identifier
  letters/digits/`_`/`-` up to 64 chars; session id token without
  whitespace/control characters), and adds exact-session-id matcher rules for
  that clone (surgical one-run selection). The key is read only while the
  effective setting is true (the default inactive path performs no extra local
  config read and emits no malformed-key warning). Malformed/empty values warn
  loudly naming the key only (never echoed) and are ignored; read errors fail
  open to no local rules with a value-free warning and never block a commit.
  Local rules are additive to committed rules and remain inert while the
  effective setting is false or org policy forces it off. Machine config
  accepts only the layered boolean setting (no top-level rule list).
- **Matched metadata stays in memory:** child session title and responding agent
  name are used only for matching; they are not stored in the schema. Because
  title/agent are not persisted on entries, the transport filter cannot
  re-evaluate those fields (see below).

### Schema, privacy and redaction implications

- **No schema version bump:** writer schema stays `promptpacket-log/0.2` and the
  closed v1 optional-field list is unchanged. Opted-in child prompts use the
  existing optional `promptOrigin: "orchestrator"` value and existing optional
  conversation parent linkage `conversation.parentId` (parent top-level session
  id); `conversation.id` is the child session id, so the child stays its own
  linked conversation (D10: linked, not merged). Existing readers already accept
  these fields and old logs keep parsing unchanged.
- **Redaction unchanged and at capture time:** opted-in orchestrator prompts
  pass through the same capture-time deterministic redaction engine as human
  prompts before any pending write; raw prompts/reasoning/tool output are never
  stored, and the built-in redaction floor and every privacy/visibility lock
  (public-repo acknowledgment, excluded conversations, stale window) are
  unchanged. Enabling capture only widens which already-redacted prompts may be
  written into repo history; the privacy warning that repo readers can read
  attached prompts applies equally.
- **Transport include-vs-exclude:** the default filter still drops
  `promptOrigin: "orchestrator"` entries with the existing warning whenever the
  effective matcher is inactive (setting false, org policy force-off, or no
  rules). When the effective matcher is active, both `commit-msg` and
  `post-commit` pass the same include flag so orchestrator entries survive the
  filter and trailer hash still matches the note body; no orchestrator warning
  is emitted for attached entries. Capture is the matching enforcement point
  (only matched direct-child entries are emitted); transport trusts the opt-in
  decision and does not re-match title/agent. Documented residual: a manually
  seeded or stale orchestrator entry already in the pending spool attaches when
  the effective opt-in is active, even if its session id would not match a
  committed rule; keep the opt-in scoped or org-policy forced off when that
  matters.
- **Watermark/incremental capture:** selected child sessions advance their own
  per-conversation watermark/cursor like other captured sessions; unmatched
  children are not watermarked so a later rule can still capture them. Child
  session watermarks are per-session: once a child session matches and advances,
  an earlier prompt in that same session that did not match the current rule
  (for example a mixed-agent turn where a later prompt used a matching agent)
  cannot be re-captured by a later rule; it stays excluded. When the
  matcher is active the OpenCode provider re-reads session metadata even if the
  database file is unchanged (bypassing the database-identity `CachedSkip`) so a
  changed session-id/title/agent rule can select an existing child session;
  unchanged message histories are still skipped by per-session signatures and
  obviously unmatched children are skipped without reading messages. When the
  matcher is inactive the existing unchanged-database skip is unchanged.

### Review-table labeling

- Orchestrator entries are visibly labelled in the review table so reviewers
  can distinguish them from human prompts: a conditional **Origin** column is
  shown only when at least one rendered entry has `promptOrigin` `"orchestrator"`
  (default human-only tables and the README sample are unchanged). When shown,
  each row renders its fixed schema enum label escaped as data:
  `orchestrator`, `human`, or `—` for absent origin (legacy/unknown). Column
  order is Conversation (short), Branch (when shown), Origin (when shown),
  Prompt (redacted, quoted data), Model, Reasoning tail (when shown). The JSON
  report row carries optional `promptOrigin` (omitted when absent, never null).

### Topic docs and configuration

Detailed configuration examples and tables live in
[configuration.md](../configuration.md); capture/transport/filter behavior in
[transport.md](../transport.md); schema notes in
[schema-proposal.md](../schema-proposal.md); review-table rendering in
[review.md](../review.md); capture e2e/benchmark notes in
[capture-evaluation.md](../capture-evaluation.md). This ADR records the durable
decision; those docs carry the mechanics.

## Consequences

- Default capture and attach behavior, warnings, schema version and README
  sample output are unchanged; teams opt in deliberately by committing the
  setting and at least one matcher rule, and organizations can force capture off
  through the existing pinned org policy.
- Direct-child orchestrator prompts can be reviewed with existing schema fields
  and redaction guarantees; grandchild/deeper levels stay out of scope unless a
  future ADR extends scope explicitly.
- A changed local exact-session rule can target an existing child session (the
  active matcher rescans session metadata without reading unmatched child
  history); active opt-in does slightly more session-metadata work per commit
  than the default cached skip, and per-session signatures keep message reads
  incremental.
- Documented limitations: OpenCode is the only built-in provider in this slice;
  title/agent metadata is not persisted and therefore cannot be re-checked by
  the transport filter; manual/stale orchestrator spool entries attach whenever
  the effective opt-in is active; a session whose assistant agent is empty never
  matches an agent rule.

## Decision record

- Status: **Accepted** (2026-12-29). Issue #51; maintainer design decision in
  issue #51 comment 2026-12-29T04:52:32Z ("opt-in orchestrator/top-level agent
  prompt capture", human-first default, structural direct-child identification,
  one matcher list, repo placement with org-policy force-off, local-only exact
  session mirror, review-table labeling).
- Evidence: issue #51; `internal/orchestrator` (rule parser/matcher/local
  loader); `internal/config` (`orchestratorPromptCapture`,
  `orchestratorCaptureRules`); `internal/capture/opencode.go` (direct child
  sessions only), `types.go`, `capture.go`, `mapper.go`; `internal/transport`
  (`filters.go`, `hooks.go`); `internal/reviewtable/reviewtable.go`;
  [configuration.md](../configuration.md),
  [transport.md](../transport.md), [schema-proposal.md](../schema-proposal.md),
  [review.md](../review.md), [capture-evaluation.md](../capture-evaluation.md).
- Related: [ADR 0002](0002-capture-integration.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0011](0011-strict-parsing-and-value-free-diagnostics.md).
