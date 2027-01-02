# ADR 0003: Redaction security model and immutable built-in floor

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-31); amended (2027-01-01); amended (2027-01-02)

## Context

Prompts routinely contain passwords, API keys, connection strings and sensitive
usernames. Anything written into a repository should be treated as permanent:
git notes are mutable at the tip, but old versions persist in history and in
every clone, and anyone who can read the repository can read its prompt logs.
A redaction miss is therefore a credential leak into git history (issues #1,
#13, #30).

Issue #1 built a synthetic redaction corpus and evaluated the engine against
real secret-bearing shapes and near-misses. Issue #14 added custom rules for
team- and organization-specific patterns. Issue #28 established that no
configuration layer can disable or weaken built-in redaction. The detailed
mechanics live in [redaction-rules.md](../redaction-rules.md),
[architecture.md](../architecture.md) §2, [schema-proposal.md](../schema-proposal.md)
§4.1/D9, and [SECURITY.md](../../SECURITY.md).

## Options considered

- **Skip or defer redaction, or store raw prompts behind a quarantine** —
  rejected. A held/raw prompt is still a stored secret; over-redaction costs
  review detail, while under-redaction leaks a credential.
- **Rely on a third-party redaction library alone** — rejected. Redaction
  libraries evaluated against the corpus did not meet the bar, so the
  hand-rolled deterministic engine was retained.
- **Per-machine environment-pointer custom rules** — rejected as the
  load-bearing mechanism. A machine without the variable has weaker redaction
  and reviewers cannot see which rules were in force (see
  [redaction-rules.md](../redaction-rules.md)).
- **Executable plugins in rules files** — rejected for v1. Custom layers are
  declarative JSON regexps only; no code execution, no YAML.

## Decision

### Capture-time, deterministic, never store raw

- Redaction runs at capture time, before anything is written anywhere. Only the
  redacted prompt exists; raw prompt text is never persisted. If redaction
  cannot run at all, warn loudly and attach nothing — never store raw.
- The engine is deterministic with three tiers, all of which redact: known
  formats, context keywords (for example `PASSWORD=...`, "the password is…"),
  and entropy-only opaque strings.
- **Recall over precision.** Over-redacting SHAs, UUIDs or public certificates
  is acceptable loss; a false negative means credential rotation.
- **Aggressive, no quarantine.** There are no confidence thresholds and no held
  entries. A commit never blocks and push never blocks: the entry attaches,
  warnings are value-free, and if redaction fails nothing is attached.
- Placeholders are typed inline text `[REDACTED:<type>]` where a type is cheaply
  distinguishable; generic `[REDACTED:secret]` is accepted otherwise. No raw
  value, partial value or ciphertext is stored in or alongside a placeholder.
  Placeholders are atomic and idempotent, and the engine keeps a bounded
  fixpoint. Upstream rule ids are never copied as a second placeholder syntax.

### Test corpus and defense in depth

- The redaction corpus is synthetic-only: secret-bearing prompts in every shape
  people paste them (bare passwords, `.env` dumps, JSON config, curl headers,
  base64, tool output echoing environment variables) plus near-misses as
  acceptable-loss cases.
- Every redaction miss found in the wild becomes a permanent corpus case. The
  corpus catch-rate report runs in CI; the trusted threshold is the
  maintainer's decision and is not auto-invented.
- Defense in depth: capture-time redaction and the transport defensive pass at
  attach time are implemented; an always-on sensitive-information check in
  review is implemented (ADR 0006). Push-time scanning and server-side secret
  scanning remain future/backstop design intent, not implemented in v1 (the
  `pre-push` helper only pushes notes). Audit output records that something was
  redacted and its type — never the value. Findings and reviews never quote a
  secret: type and location only, with private reporting via `SECURITY.md` and
  rotate-and-scrub.
- Non-English redaction is an accepted limitation documented for users; custom
  layers are the supported mitigation.

### Immutable built-in floor and additive custom layers

- Built-in rules are compiled into the binary, always run, and cannot be
  disabled, bypassed, reordered or weakened by config, repo rules, org rules or
  policy. Overlaps always resolve in favour of built-ins, and custom matches
  never span or mangle an existing placeholder.
- Custom layers are **additive only**, applied after built-ins in this order:
  1. committed repo rules at the repository root, `.promptpacket-rules.json`;
  2. an org rules include declared by a committed pointer `orgRules` in
     `.promptpacket.json` (`source`, repo-relative `path`, full 40-hex
     `commit`, `sha256:<64 hex>`), fetched and verified by `init` into a
     per-clone common-git-dir cache;
  3. a local debugging-only `PROMPTPACKET_RULES_FILE` override.
- Rules files are strict declarative JSON (`promptpacket-rules/0.1`): unknown
  fields and duplicate keys are rejected, size/rule/pattern limits are bounded,
  patterns are Go RE2 and reject empty matches, validation probes reject
  match-everything rules (match-nothing is advisory), and
  `promptpacket rules test` validates a file.
- Org rules are pinned and content-addressed: full commit and exact-file sha256
  are verified on fetch and at runtime, credentials/userinfo/query/fragment and
  remote-helper forms are rejected in `source`, and the fetch uses the
  developer's existing git credentials with no shell and bounded timeouts.
- Fail loud, never silent: missing, stale, digest-mismatched or invalid org
  rules warn loudly (`ORG REDACTION RULES ARE NOT IN FORCE`) and valid lower
  layers still run; `init` stays warn-only on fetch failure and removes stale
  cache; hooks never fetch and never block. Rules files are themselves
  sensitive review artifacts, especially in public repositories.
- Image/binary fields are never captured or stored; see the ADR 0002 amendment
  and [capture-evaluation.md](../capture-evaluation.md).

## Consequences

- Redaction behavior is identical everywhere and security-critical version
  upgrades remain reviewed PRs in consuming repos (ADR 0001).
- Over-redaction is expected; prompts remain usable for review signal without
  ever storing raw values.
- Custom rules can only increase redaction; org-wide patterns belong in a
  private org repository rather than a public repo rules file.
- Redaction failures degrade to "no log attached" with loud value-free
  warnings, never to raw data storage.
- Capture implementation landed in issue #50 (see amendment below); its
  mappers produce only redacted fields and run this redaction layer before
  emitting entries.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating decisions dated 2026-12-24
  (redaction categories, typed placeholders, test bar), 2026-12-25 (aggressive
  all-tier redaction, no quarantine, recall over precision), 2026-12-26 (V1
  placeholder approval), 2026-12-27 (issue #1 / PR #16 redaction engine and
  corpus; issue #14 custom additive layers / PR #23; D9 typed placeholders only
  where cheap; issue #28 immutable security floor; #30 trust-signal docs), and
  issue #30 non-English limit. The hand-rolled engine was retained after
  redaction-library evaluation did not meet the corpus bar.
- Evidence: issues #1, #14, #28, #30; PRs #16, #23, #32, #37; detailed docs
  linked above.
- Related: [ADR 0002](0002-capture-integration.md) (redaction runs on captured
  session data; never trust the borrowed layer alone),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0011](0011-strict-parsing-and-value-free-diagnostics.md).

## Amendments

### 2026-12-28 — issue #50 capture-time redaction implementation

- The capture mapper in `internal/capture` runs this deterministic engine (plus
  additive repo/org/local rule layers loaded by the caller, never any borrowed
  redaction library or network) over raw prompt text, reasoning text and
  changed-file paths in memory before any pending-spool write. A redaction
  failure aborts the whole capture run fail-closed: tests prove no pending write,
  no watermark advance and no raw prompt/secret in errors (`redaction failure
  tests` in `internal/capture`). Raw prompt/reasoning/tool output is never
  written to disk or logs.
- For reasoning, a positive `reasoningTailLength` redacts a bounded raw suffix
  before truncating to the last N redacted runes (performance bound for
  megabyte-scale live reasoning); `0`/`-1` redacts the whole reasoning. The
  residual for an unusually long secret straddling the raw-suffix cut is
  explicitly documented in
  [ADR 0004](0004-prompt-log-schema-and-versioning.md) (2026-12-28 amendment),
  [configuration.md](../configuration.md#canonical-settings-table) and
  [schema-proposal.md](../schema-proposal.md) §8.
- Capture reads local session stores read-only (OpenCode SQLite `mode=ro`,
  verified DB-unmodified), bounds local reads and rejects Windows UNC/device
  paths before filesystem access; see [ADR 0002](0002-capture-integration.md)
  and [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  amendments. Evidence: issue #50; `internal/capture`; `docs/capture-evaluation.md`
  §15.

### 2026-12-28 — issue #61 org/repo-supplied corpus regression surface

- `promptpacket rules test --corpus <dir-or-file> [--json]` adds a
  regression-test surface for org- and repo-supplied synthetic corpus cases in
  the existing built-in corpus format (`corpus.Case`, strict decode/validation,
  synthetic marker and acceptable-loss rules). Each case file is bounded at
  4 MiB and directory inputs are non-recursive `*.json` sets with source-file
  plus case attribution in validation errors. It evaluates every case against
  the effective redaction stack: always-on built-in rules; inside a git work
  tree, committed repo rules, the pinned per-clone `orgRules` cache and the
  local debugging override; outside any work tree, built-in rules plus the
  local override (the override is loaded and validated independently of git
  discovery, not repo-scoped). The command reads caches only and never fetches
  the network; the existing single-file `rules test <rules-file>
  <samples-file>` mode stays isolated.
- Effective-stack requirement: a declared or configured custom layer that is
  not actually in force (invalid repo rules, missing/stale/digest-mismatched/
  invalid org-rules cache or malformed `orgRules` pointer/config, or
  invalid/unreadable local override) fails the corpus command loudly (non-zero,
  naming the `REPO`/`ORG`/`LOCAL REDACTION RULES ARE NOT IN FORCE` condition and
  reason) instead of silently testing a weaker built-in stack. If a git work
  tree is detected but repository discovery fails, the command likewise fails
  loud value-free rather than silently dropping repo/org layers.
- Gate semantics: any secret-bearing case that misses its declared
  `expectedPlaceholders` minima or leaves a `syntheticSecrets` literal surviving
  is a loud failure (non-zero exit) so CI can gate on it, reported by case
  id/category and placeholder types/counts only. Passing-only corpora exit 0.
  Near-miss `acceptableLoss` over-redaction is reported as acceptable loss and
  never fails the command, mirroring built-in corpus semantics. This gate is
  distinct from the maintainer-thresholded `cmd/redaction-corpus` visibility
  report.
- Constraints: cases remain synthetic-only (never commit a real secret, even a
  dead one; prompts carry a synthetic marker); org corpus cases reveal internal
  formats and belong in the same private place as org rules, while repo cases
  travel with the repo like repo rules. Human output, `--json`
  (`promptpacket-rules-test-corpus/0.1`) and errors/warnings are value-free:
  case ids, categories, placeholder types and counts, miss/survival counts and
  over-redaction observations only — never prompt text, secret values, rule
  patterns or untrusted field values. Malformed corpus input fails loud naming
  the source file and case. No new committed config or pointer setting is
  introduced: the corpus path is supplied locally with `--corpus` (a
  leading-dash path uses `--corpus=<path>`); corpus-mode usage errors, including
  a nonexistent `--corpus` path, exit 2 while single-file mode keeps its
  existing exit-1 mapping for unreadable rules/samples input.
- Evidence: issue #61; [redaction-rules.md](../redaction-rules.md);
  [org-redaction-corpus-example.json](../examples/org-redaction-corpus-example.json);
  `internal/redaction/corpus`, `internal/cli` e2e tests.

### 2026-12-31 — reasoning-tail capture default and word-boundary truncation note (issue #69)

- Status: accepted redaction decision unchanged; this is a dated note for the
  default/truncation detail in the earlier reasoning paragraph (2026-12-28
  amendment). For a positive `reasoningTailLength` (capture default now
  **2000** characters; the bounded raw reasoning suffix is still
  `max(2*N+512, 1024)` runes, 4512 at the default), capture still redacts the
  bounded raw suffix in memory before truncating to the last N redacted runes,
  with the same `redact-then-truncate` invariant and the same documented
  long-secret-straddling-cut residual. Truncation now moves the cut forward to
  the next word boundary so a retained tail never starts with half a word;
  render-time Markdown display truncation (table/list) operates only on already
  redacted stored text and is recorded in
  [ADR 0004](0004-prompt-log-schema-and-versioning.md) and
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md). No
  redaction-floor or never-store-raw rule changed. See
  [configuration.md](../configuration.md#canonical-settings-table).
- Evidence: issue #69; `internal/reasoningtail`, `internal/capture/mapper.go`,
  `internal/config/reasoning.go`.

### 2027-01-01 — issue #92 pre-push does not push notes

- The defense-in-depth parenthetical above ("the pre-push helper only pushes
  notes") is superseded: the pre-push hook makes no network call and no remote
  write, and notes publication is explicit only (`promptpacket publish --push`
  or `promptpacket backfill --push`). No push-time/server-side scanning is
  introduced and no redaction policy, capture-time redaction, transport
  defensive pass or immutable-floor rule changes.
- Evidence: issue #92; [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  2027-01-01 amendment; [transport.md](../transport.md).

### 2027-01-02 — issue #105 required repo/org redaction layer unavailable withholds evidence

- A configured required repository or organization redaction layer that cannot
  be loaded or verified is now a **withhold signal**, not a warn-and-continue
  fallback for prompt evidence. `rulelayers.Loaded.RequiredUnavailable` is set
  when committed `.promptpacket-rules.json` fails to parse/load, when the
  committed `.promptpacket.json` cannot be read/parsed or its `orgRules` pointer
  is malformed, or when the configured org rules cache is missing, stale,
  digest-mismatched or invalid. The shared predicate
  `config.Effective.PrivacyLayerUnavailable` combines that flag with a
  configured org policy that is not in force (ADR 0007 2027-01-02 amendment).
- When required layers are unavailable: commit hooks warn value-free and write
  no capture entry, trailer or note while retaining the pending spool (the Git
  commit still succeeds); explicit `promptpacket capture` and
  `promptpacket backfill` fail non-zero before writing evidence/watermark/notes;
  explicit notes publication refuses with no remote write (ADR 0005 2027-01-02
  amendment).
- **Optional local debugging rules remain advisory.** An invalid or unreadable
  `PROMPTPACKET_RULES_FILE` override still warns
  `LOCAL REDACTION RULES ARE NOT IN FORCE` and never withholds evidence, and
  match-nothing advisory rules never withhold either. The immutable built-in
  redaction floor, additive-only layering order, rule file format/validation,
  and `promptpacket rules test --corpus` effective-stack semantics are
  unchanged. No new network call, schema field or config/policy key is added.
- Evidence: issue #105; [redaction-rules.md](../redaction-rules.md);
  [configuration.md](../configuration.md); [transport.md](../transport.md);
  `internal/rulelayers`, `internal/config`, `internal/transport`,
  `internal/publish`, `internal/cli` tests.
