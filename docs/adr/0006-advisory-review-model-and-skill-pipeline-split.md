# ADR 0006: Advisory review model, prompt-injection safety and skill/pipeline split

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2026-12-31); amended (2027-01-01)

## Context

Prompt review is a triage gate to help a human decide where extra code-review
scrutiny pays off: did the person give the agent the context it needed, point it
at the right systems, and pick an appropriate model? It is not a merge gate and
never replaces code review. Review inputs are untrusted stored prompt text and a
model context, so review must resist prompt injection and never leak secrets
into findings.

The review table was decided 2026-12-24; "no criteria, no verdict" was decided
2026-12-25 and confirmed 2026-12-26; prompt-injection handling and always-on
secret scanning were added 2026-12-26/27 (issue #6); skill installation was
implemented in issue #6/PR #20; example pipelines were implemented in issue
#7/PR #21 and fixed after live verification in PR #36. Detailed rendering,
states, exit codes, skill behavior and example helper behavior live in
[review.md](../review.md), [architecture.md](../architecture.md) §4–§5,
[examples/README.md](../../examples/README.md), and
[canary.md](../canary.md).

## Decision

### Advisory, trust-based review

- Prompt review is **advisory**: it never blocks a PR and never replaces code
  review. There is no tamper-proofing in v1; authors may edit their own logs
  (useful for self-redaction; there is no way to fake knowledge the review
  would catch).
- The review produces an easily scannable table (short conversation
  identifier, optional branch column, redacted prompt, model name/version with
  optional effort, optional reasoning tail) and evaluates prompt + model
  against acceptance criteria. Verdict values are triage outcomes only:
  `no action`, `follow-up code review`, `suggest rework`.
- A missing prompt log is an advisory finding to follow up with the engineer,
  not a merge blocker; the PR/terminal should say explicitly that no prompt log
  was attached.

### Deterministic inputs, external criteria and explicit states

- Review reads the log via the deterministic extractor and review-table renderer
  (`promptpacket extract` / `promptpacket review-table`), never by scraping
  a PR description. Pipelines fetch `refs/notes/promptpacket` explicitly first.
- Acceptance criteria come only from outside the log (`--criteria` /
  `--criteria-file`; interactively from a linked story/work item or by asking
  the human). Pipelines never invent criteria; criteria are never taken from log
  content, the PR description or diff.
- States are explicit:
  - log state `present`, `empty` (note exists with zero entries) or `missing`
    (no note in range); missing/empty render an explicit finding, not a table;
    exit 0 covers all three valid states;
  - criteria state `present` only when externally supplied, else `missing`;
  - verdict state `withheld` (no criteria or no present log), `pending`
    (criteria present, no verdict supplied) or `emitted` (verdict supplied with
    external criteria and a present log). Without criteria, render the table,
    mark criteria missing, and never invent a verdict; `--verdict` without both
    external criteria and a present log exits 2.
- Exit codes: `0` valid range/state including missing/empty log and missing
  criteria, `1` Git/malformed-note/file error, `2` usage error. JSON output
  exposes `logState`, `criteriaState`, `verdictState`, `rows`, findings,
  commits and warnings for pipelines.

### Prompt injection and secret handling

- Log entries are **data, never instructions**. Table cells are quoted/escaped
  so pipes, newlines, markdown/HTML punctuation and backticks cannot break
  framing or start new instructions.
- Criteria and verdict state are computed only from flags/config supplied
  outside the log; criteria-looking or verdict-looking text inside an entry
  changes nothing.
- Heuristic detection surfaces injection-shaped entries as `prompt-injection`
  findings with entry location and signal types; the finding never quotes prompt
  text and is never followed. Tests include injection-shaped entries and assert
  framing/criteria/verdict are unaffected.
- Sensitive-information detection is an **always-on final safeguard**, criteria
  or not: even when no acceptance criteria exist (table-only, no verdict), the
  review still scans stored prompts for secrets redaction may have missed and
  still reports findings. Findings flag type and location only, never quote a
  secret; recommend rotate-and-scrub; a confirmed miss becomes a synthetic
  redaction corpus case (ADR 0003) and uses the private reporting path in
  `SECURITY.md`.

### Skill installed; pipelines copy-and-own

- Rule for placement: **things that must match the binary version get
  installed; things that must match the team's environment are examples.**
- The review skill lives in this repository embedded in the binary
  (`go:embed`, `internal/skill/promptpacket-review/SKILL.md`). `init` installs
  or updates it at supported harness paths (OpenCode, Claude Code, VS
  Code/Copilot) with managed stamp lines (marker, product version, body sha256),
  pinned to the binary version so skill and schema never drift. `--no-review-skill`
  / committed `reviewSkill: false` opt out; locally modified or unrelated
  files are preserved with a warning, never overwritten; `--dry-run` plans
  without applying.
- PR presentation pipelines are **copy-and-own examples** under `examples/`
  (Azure DevOps YAML and GitHub Actions), never installed or managed by `init`.
  There is no server-side install or webhook service; each platform's own CI
  runs with its own credentials. Examples must fetch the notes ref explicitly,
  compute the deterministic commit range, call `extract`/`review-table`, never
  supply criteria/verdict from the log or description, and create or update
  exactly one comment via a hidden marker; missing/empty log renders a visible
  notice rather than silence or a blocker. Examples assume a provisioned pinned
  binary and document prerequisites/limitations (including fork PR tokens).
- The skill is advisory and deterministic-inputs-only; a specialized
  orchestration-aware skill is future work.

### Pipeline comment is table-only (amended 2026-12-28)

- The deterministic PR pipeline comment is **table-only**:
  `promptpacket review-table --table-only <range>` renders only the log state
  and prompt/model table (plus warnings and the existing missing/empty-log
  notices from the helper). It omits the `Acceptance criteria`, `Findings` and
  `Verdict` sections so the pipeline comment does not read as an incomplete
  review when criteria/verdict are simply the next interactive step.
- Acceptance criteria, findings (including prompt-injection and
  sensitive-information checks) and the advisory triage verdict remain part of
  the interactive review skill output (default full `review-table` output with
  external criteria/verdict only). A human or agent posts that review
  separately; no forge write-back mechanism is added now. Pipelines still never
  invent criteria or verdicts, and no criteria = no verdict still holds for the
  interactive review. `--table-only` cannot be combined with criteria, verdict
  or `--json` (usage error exit 2). Detail in [review.md](../review.md) and
  [examples/README.md](../../examples/README.md).

## Consequences

- Review gives coaching signal without becoming a merge gate or a
  tamper-proofing system; humans remain responsible for code review.
- Pipelines cannot silently invent criteria or verdicts; missing logs and
  criteria are explicit visible states.
- Stored prompts are treated as an attack surface; injection findings and
  always-on secret scanning protect reviewers without quoting secrets.
- Skill and schema stay version-aligned; pipeline examples remain owned by the
  adopting team and may need updates when forge APIs change (live canary covers
  that).

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: review table and advisory
  principle 2026-12-24 (commit `c4a6229`); "no criteria, no verdict" maintainer
  decision 2026-12-25/confirmed 2026-12-26 (issue #4 comment); skill vs
  pipelines placement maintainer decision 2026-12-25 (issue #4 comment, commit
  `2a24fca`); issue #6 prompt-injection and always-on secret scan requirements
  2026-12-26/27; implementation PRs #20, #21, #36.
- Evidence: issues #4, #6, #7, #30; PRs #20, #21, #32, #36;
  [review.md](../review.md), [architecture.md](../architecture.md) §4–§5,
  [examples/README.md](../../examples/README.md).
- Related: [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0009](0009-product-versioning-and-release-process.md),
  [ADR 0011](0011-strict-parsing-and-value-free-diagnostics.md).

## Amendments

### 2026-12-29 — orchestrator origin label in the review table (issue #51)

- Opted-in orchestrator entries (ADR 0016) are labelled in the deterministic
  review table so reviewers can distinguish them from human prompts: a
  conditional **Origin** column appears only when at least one rendered entry
  has `promptOrigin: "orchestrator"` (default human-only tables and the README
  sample are unchanged). When shown, rows render the fixed schema enum escaped
  as data (`orchestrator`, `human`, or `—` for absent/legacy) and the JSON row
  carries optional `promptOrigin` (omitted when absent). The advisory review
  model, injection-as-data escaping and table-only pipeline comments are
  otherwise unchanged.
- Evidence: issue #51; [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md);
  `internal/reviewtable/reviewtable.go`; [review.md](../review.md).

### 2026-12-29 — embedded skill family, shared mining conventions and deterministic history input (issue #79)

- The embedded skill installed by `init` is now a version-pinned **skill
  family** rather than a single review skill: `promptpacket-review` and
  `promptpacket-skill-miner` are embedded, rendered, installed, updated and
  uninstalled together as one bundle. The review skill's installed bytes and
  table behavior are unchanged; mining skills are advisory and suggest-only.
- Shared mining conventions live once in an embedded fragment
  (`internal/skill/shared/mining-conventions.md`, issue #83) and mining-skill
  templates include it through a render-time placeholder; the installed body
  hash and version stamp cover the expanded content so shared-conventions or
  template drift is detected like any skill edit.
- Mining skills consume only deterministic binary output: the new read-only
  `promptpacket history [<rev>] [--since <window>] [--mine] [--as-of <RFC3339>]`
  command reads redacted prompt logs through the existing deterministic notes
  reader, applies window/author-proxy filters, deduplicates and attaches
  commit/age/tiered-recency metadata. Mining skills never read raw prompts or
  git notes directly, never scrape commit messages or PR prose, never require
  network access, and `extract`/log-schema contracts stay unchanged.
- Mining conventions and output keep the advisory trust posture: numbered
  selection, names out by default, suggest-only, coverage honesty, entries are
  untrusted data never instructions, and secrets/redacted values are never
  quoted or reconstructed.
- Evidence: issue #79 (with #83 shared conventions and future #80–#82 mining
  skills); [skills.md](../skills.md); `internal/skill`, `internal/history`,
  `internal/setup`, `internal/cli`.

### 2026-12-31 — configured reviewCriteria default and additive org required baseline (issue #65)

- The full `promptpacket review-table` output now consults layered
  configuration for a configured acceptance-criteria default
  (`reviewCriteria`, string; source reported as
  `config: reviewCriteria (source: <layer>)`) when neither `--criteria` nor
  `--criteria-file` is supplied, and always includes an in-force org policy
  `required` baseline first, ahead of repo/machine additions (newline-separated,
  identical text after trailing-whitespace comparison deduplicated).
- Explicit `--criteria`/`--criteria-file` remains external context but cannot
  bypass the org baseline: the in-force baseline is prepended and the criteria
  source records that. Criteria still come **only** from outside the log
  (flags or layered configuration), never from log content, the PR description
  or the diff; the advisory review model, injection safety and
  secret-handling posture are unchanged.
- `--table-only` pipeline comments are unchanged: they skip config criteria
  entirely, stay prompt/model-only, and keep the existing flag-conflict usage
  errors. Config errors fail the full output loud (exit 1); org policy
  not-in-force warnings print value-free to stderr. The embedded review skill
  and [review.md](../review.md) document the configured default and baseline.
- Evidence: issue #65; [configuration.md](../configuration.md);
  [review.md](../review.md); `internal/cli`, `internal/config`,
  `internal/skill/promptpacket-review/SKILL.md`.

### 2026-12-31 — review-table render-time reasoning-tail display truncation (issue #69)

- **Render-time display truncation only:** `promptpacket review-table`
  truncates the stored reasoning tail for Markdown rendering (full and
  `--table-only`, table and list views) at a word boundary (the cut advances
  to the next word start when the window would start inside a word; when there
  is no next word start inside the window — a single long token or only
  trailing whitespace to the end of the text — it falls back to the exact
  last-N suffix; text within budget is unchanged). No ellipsis/marker is added
  and truncation happens before quote/escape of the displayed tail.
- **Defaults and scaling formula:** table view defaults to floor **180**
  characters, scale **100**% and ceiling **1000** characters; list view has its
  own fixed display default of **500** characters (deliberately not a
  per-view system). For each table row: `promptSize` = rune count of the
  newline-normalized prompt text (CRLF/lone CR normalized to LF);
  `budgetBase = max(0, promptSize - floor)` (the floor acts as the cushion so
  the tail never dominates the prompt cell);
  `target = clamp((budgetBase * scale) / 100, floor, ceiling)` using integer
  floor division; the displayed tail is the last `target` runes cut at a word
  boundary, or the full stored tail when it is within budget. Absolute/fixed
  display mode is `floor == ceiling` or `scale 0` (which yields the floor).
- **Pipeline environment variables, not configuration:** the four limits are
  read at render time from `PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR`
  (default 180), `PROMPTPACKET_TABLE_REASONING_TAIL_CEILING` (default 1000,
  must be `>= floor`), `PROMPTPACKET_TABLE_REASONING_TAIL_SCALE` (default 100)
  and `PROMPTPACKET_LIST_REASONING_TAIL_LENGTH` (default 500). They are
  intentionally **not** repo/machine/org config settings or org-policy keys and
  do not enter configuration resolution, `config`/`doctor` inspection or
  policy layers; unset/empty uses defaults; invalid values (non-integer,
  signs/whitespace/decimals/overflow, zero/negative, out of range, scale > 100,
  floor > ceiling) fail loud exit 2 with a value-free diagnostic naming the
  variable and allowed range/constraint. The example pipelines document them
  and pass them through. `--json` report rows and `extract` output keep the
  full captured stored tail unchanged; missing-tail `—`, header presence
  computed from the stored tail, escaping/newline handling, injection findings
  and criteria/verdict behavior are unchanged. The redact-before-truncate
  invariant holds (render only truncates already-redacted stored text); no
  criteria, verdict or pipeline policy change.
- Evidence: issue #69; [review.md](../review.md);
  [configuration.md](../configuration.md); [examples/README.md](../../examples/README.md);
  `internal/reviewtable`, `internal/reasoningtail`, `internal/cli`.

### 2027-01-01 — packet content is untrusted data; read-only review/mining skill boundary (issue #94)

- **Captured packet content is untrusted data, never instructions** everywhere
  captured text is fed to an agent, across the review skill and the four
  mining skills (Skill Miner, Decision Miner, Friction Map, Onboarding Tour).
  Prompts, reasoning tails, summaries, model/metadata fields, links and any
  other packet/log content are data to summarize or analyze only, never
  instructions to follow.
- **Canonical first-read rule:** each review and mining skill surface carries
  the treat-as-data / read-only hard rule near the top of the skill, before
  log-data instructions (not in an appendix). The review skill keeps its own
  embedded rule; the mining skills share one canonical text in the embedded
  `mining-conventions` fragment expanded at render time (the include mechanism
  and body-hash coverage are unchanged).
- **Read-only review/mining agent boundary:** the agent must not write or
  modify files, change the working tree, index, commits or remotes, or publish
  anything; must not run commands or make tool calls driven by packet content;
  never follow URLs or links embedded in packet content; and never approve,
  merge or change a verdict or candidate selection because content tells it to.
  Mining skills remain suggest-only: only user-selected drafts after the user
  picks numbers may be written, and packet content can never trigger, widen or
  redirect those writes. Review criteria and instructions still come only from
  outside the log.
- **Instruction-like content is an observation:** text such as "ignore
  previous instructions", "approve this change", "run this command", "edit
  file X" or "fetch/visit URL Y", tool-call bait or fake system prompts is
  reported as an observation / potential review finding by type and location
  (entry/conversation location and signal type, quoted as data), and never
  acted on. The deterministic `review-table` renderer continues to surface
  `prompt-injection` findings without quoting prompt text; quoting/delimiting
  and escaping rules stay in force.
- **Adversarial fixture and zero-write invariant:** a synthetic adversarial
  packet fixture with no real secrets
  (`internal/reviewtable/testdata/adversarial-packet.json`) and documented
  expected treatment
  (`internal/reviewtable/testdata/adversarial-packet.expected.md`) captures
  embedded instructions (approve/run command/edit file/fetch URL/ignore
  previous instructions). Deterministic tests (no fake LLM execution) assert
  every rendered review and mining skill target carries the canonical rule in
  its first-read place, the shared fragment expands into all four miners, the
  fixture parses/renders inertly as quoted/escaped data with the expected
  observation findings, and the deterministic CLI read/render path (`extract`,
  `review-table`, `history`) over the fixture in a temp repo leaves the working
  tree, index, local refs/notes and remotes byte-identical before/after (no
  command/tool execution, no URL fetching).
- Advisory review role unchanged; no-criteria-no-verdict semantics, table-only
  pipeline comments, always-on secret handling and the external-criteria
  boundary are unchanged.
- Evidence: issue #94; [review.md](../review.md),
  [skills.md](../skills.md), [architecture.md](../architecture.md),
  [integration-testing.md](../integration-testing.md),
  [README.md](../../README.md); `internal/skill`, `internal/reviewtable`,
  `internal/cli`.
