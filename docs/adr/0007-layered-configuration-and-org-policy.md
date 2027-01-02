# ADR 0007: Layered configuration and pinned org policy

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2026-12-31); amended (2027-01-01); amended (2027-01-02)

## Context

Behavior settings (time windows, hard timeouts, truncation length, retention,
visibility timeout, review skill installation) must have a documented default,
be overridable by the individual on their machine and by an organization
through policy, and remain visible to reviewers without forking the tool.
Ad-hoc undocumented constants and per-machine environment overrides cause the
same hidden-weakness failure mode as per-machine redaction rules (ADR 0003).

The canonical settings table, precedence, policy schema and examples live in
[configuration.md](../configuration.md); the single source of definitions is
`internal/config` with a drift test tying code defaults to the doc table. The
maintainer principle was recorded in issue #28; the concrete precedence order,
no-env-override rule and org-policy bounds/locks were implemented and recorded
in PR #37.

## Decision

### Canonical documented defaults and precedence

- Any behavior setting that is time-bound or otherwise conditionally changes
  behavior is documented with its default in one canonical settings table,
  overridable by repo/machine/org policy, and inspectable with
  `promptpacket config [--json]`, which shows the effective value, its source
  layer and any policy constraint.
- Settings resolve in this order:
  1. **built-in default** compiled into the binary (immutable redaction floor
     sits below every layer);
  2. **committed repo config** in `.promptpacket.json` `settings` (visible in
     PR review, identical for everyone using the repo);
  3. **per-machine user config** at the OS user config path
     (`config.json`), local and not committed;
  4. **org policy applied last** as bounds/locks (`min`/`max`, `allowed`,
     `forced`).
- A later explicit layer wins the base value; org policy then applies bounds or
  locks. An org policy may enforce/clamp the built-in default when no explicit
  value exists (source becomes `org-policy`). An explicit repo/machine value
  that satisfies policy keeps its layer label and shows the policy constraint.
- **Explicit out-of-policy values fail loud** naming the setting and policy
  constraint — never silently clamped. A repo value is validated even if a
  machine value shadows it and vice versa, so an out-of-policy committed value
  can never hide.
- **No environment variable overrides behavior settings.** Unknown keys, wrong
  types, bad values and out-of-range numbers fail loud at init/config time;
  unknown settings are validation errors, not ignored typos. At hook time the
  same problems warn loudly naming the setting, the affected setting falls back
  to its built-in default (bounded by in-force policy), and the commit still
  succeeds (warn-only).
- Canonical settings currently include `attachStaleWindowDays` (default 30,
  range 1..3650), `hookTimeoutSeconds` (default 5, range 1..300),
  `reasoningTailLength` (default 180, -1..10000, capture wiring deferred;
  amended 2026-12-31: default 2000 and capture wired, see the 2026-12-31
  amendments below),
  `orgRulesFetchTimeoutSeconds` (default 30, range 1..600),
  `visibilityCheckTimeoutSeconds` (default 5, range 1..300),
  `localLogRetentionDays` (default 30, reserved until a local log store exists),
  `notesRetentionDays` (default 0 = keep forever, range 0..36500, reserved and
  inspectable only in v1; ADR 0010) and `reviewSkill` (default true; top-level
  repo field, also layered for machine/org-policy). Deferred/partial wiring is
  documented honestly in [configuration.md](../configuration.md).
- **Immutable security floor:** no repo, machine or org-policy setting can
  disable, weaken or reorder built-in redaction. Attempts to configure
  redaction-floor keys are refused loudly; custom redaction layers are additive
  only (ADR 0003).

### Pinned org policy

- Committed `.promptpacket.json` may carry an optional `orgPolicy` pointer:
  `source`, repo-relative `path`, full 40-character lowercase hex `commit`, and
  `sha256:<64 lowercase hex>` of the exact policy file bytes. Pointer hardening
  rejects embedded credentials/userinfo, query strings/fragments, remote-helper
  specs, leading dashes, absolute/backslash/`:` paths, unknown fields and
  duplicate JSON keys (including case-fold-equal variants).
- The policy file is strict JSON (at most 1 MiB, no duplicate keys/unknown
  keys, schema version `promptpacket-policy/0.1`, required `settings`
  object); limitations are expressed per setting as bounds/locks and cannot
  touch the redaction floor.
- `init` fetches/verifies the pointer using the local `git` executable and the
  developer's existing credentials (no shell, `GIT_TERMINAL_PROMPT=0`, bounded
  timeout from `orgRulesFetchTimeoutSeconds` or effective config), verifies the
  pinned commit, exact file sha256 and policy validation, and atomically writes
  `<git-common-dir>/promptpacket/org-policy.json` plus metadata (`0o600`) into
  the per-clone common git dir (shared by linked worktrees, not committed).
  `--dry-run` plans the fetch/cache without fetching or writing. An already
  valid matching cache makes rerun a no-op.
- Hooks and `config` read only the per-clone cache; they never fetch. Missing,
  stale, digest-mismatched or invalid cache/policy warns loudly
  `ORG POLICY IS NOT IN FORCE` with a value-free reason category and policy is
  not applied. `init` stays warn-only (exit 0) on fetch failure; a malformed
  committed pointer fails `init` loudly; the same shared cache/pointer pattern
  serves org rules in ADR 0003.

## Consequences

- Effective configuration is auditable: every value has a source layer and
  policy constraints are visible; reviewers see committed repo values.
- Organizations can bound or lock behavior across repos through a pinned,
  reviewable pointer without a server or environment secrets.
- Invalid or out-of-policy config fails loudly rather than silently degrading;
  hooks still never block commits and fall back to safe defaults with warnings.
- Reserved settings (`reasoningTailLength` capture wiring, `localLogRetentionDays`,
  `notesRetentionDays`) are validated and visible but perform no unimplemented
  behavior until their features land.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: maintainer principle in
  issue #28 (2026-12-27); precedence order, no-env rule and org-policy
  implementation in PR #37 (2026-12-28); reserved `notesRetentionDays` from issue
  #31 / PR #42; and the security-floor/general additive policy established with
  #14/#23 and #28.
- Evidence: issue #28, PR #37; `internal/config`;
  [configuration.md](../configuration.md);
  [architecture.md](../architecture.md) §2–§3.
- Related: [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0010](0010-notes-retention-keep-forever-default.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md).

## Amendments

### 2026-12-28 — issue #50 capture wiring and machine-topology override

- `reasoningTailLength` is now wired end to end into hook-time capture
  (redact-then-truncate with a bounded raw reasoning suffix for positive
  lengths); `localLogRetentionDays` remains reserved because no local log store
  ships (capture writes only the redacted pending spool and per-clone watermark).
- The local per-clone git config key `promptpacket.copilotideUserDataDir`
  (multivalue, never committed) overrides VS Code Copilot user-data discovery
  for Remote-SSH/dev-container mounts. It is machine topology configuration like
  `promptpacket.excludeConversation`, not a documented behavior setting: no
  env override layer, no org-policy bounds. Missing configured overrides warn
  loudly as a missing log.
- Evidence: issue #50; [configuration.md](../configuration.md); `internal/config`,
  `internal/capture`.

### 2026-12-29 — issue #51 orchestrator prompt capture opt-in setting and matcher list

- **New behavior setting `orchestratorPromptCapture`** (boolean, built-in
  default **false**, layers default/repo/machine/org-policy) joins the canonical
  settings table: the master opt-in for direct-child orchestrator prompt
  capture (ADR 0016). Org policy can force/lock it off
  (`{"forced":false}`/`{"allowed":[false]}`); explicit repo/machine `true`
  against that policy fails loud and hooks fall back to the safe default false.
  The setting alone captures nothing without at least one matcher rule.
- **Committed matcher list placement:** `.promptpacket.json` accepts the strict
  top-level `orchestratorCaptureRules` array (committed team opt-in; unknown
  fields/duplicate keys/wrong types/empty rules rejected value-free; machine
  config accepts only the boolean setting under `settings`). Local per-clone
  exact-session rules use `git config --local --add
  promptpacket.captureOrchestratorSession <source>/<id>`, mirroring the
  `promptpacket.excludeConversation` `<source>/<id>` value shape (with stricter
  safe source/session-id validation) where local-only makes sense; malformed
  values warn value-free naming the key and are ignored, and the key is read
  only while the effective setting is true. No env override; no
  redaction/visibility lock is weakened.
- Evidence: issue #51; [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md);
  `internal/config/defs.go`, `parse.go`, `resolve.go`; `internal/orchestrator`;
  [configuration.md](../configuration.md#canonical-settings-table).

### 2026-12-29 — existing reviewSkill boolean governs the embedded skill bundle (issue #79)

- The embedded skill family (`promptpacket-review` and
  `promptpacket-skill-miner`, plus future mining skills) is installed, updated
  and opted out by the existing `reviewSkill` boolean and the `init
  --no-review-skill` / `--review-skill` flags. No new configuration keys or
  settings are added for the skill family.
- Mining choices such as all prompts vs just mine and the six-month window are
  asked at run time and are explicitly never stored as configuration settings
  or keys (shared conventions, issue #83).
- Machine-layer `settings.reviewSkill` placement and org-policy
  bounds/locks/forced values keep their existing semantics and constrain the
  whole bundle; explicit flags outside an in-force policy still fail loud
  naming `reviewSkill`, and hook/config behavior remains warn-only.
- Evidence: issue #79; [skills.md](../skills.md);
  [configuration.md](../configuration.md); `internal/config/defs.go`,
  `internal/setup`.

### 2026-12-31 — org-level policy settings beyond redaction rules: string/version kinds, reasoning-tail capture and keep-forever retention bounds (issue #65)

- **New setting kinds and tighten-only org policy rules:** the canonical settings
  table gains string and version kinds (alongside int and bool) with documented
  single-source definitions and drift-tested table. `reviewCriteria` is a string
  setting (default empty = no configured default; layers default, repo, machine,
  org-policy): explicit values are strict non-empty strings (rejected
  value-free if non-string/empty-or-whitespace-only/NUL/oversized > 64 KiB).
  Its org policy rule is `{"required":"<baseline>"}` (non-empty string bounded
  the same 64 KiB; unknown policy keys rejected value-free naming the setting),
  and composition is **additive tighten-only**: the org baseline is always
  included first, then a newline, then any repo/machine additions (identical
  text after trailing-whitespace comparison deduplicated); with no explicit
  lower-layer value the effective value is the baseline with source
  `org-policy`, with explicit additions the source stays `repo`/`machine` plus a
  constraint stating the baseline was prepended. String settings cannot be
  loosened by lower layers; the enforced invariant is baseline presence (text
  cannot be semantically scored; documented adversarial note).
  `minPromptPacketVersion` is a version setting (default empty = no minimum;
  strict release tag `vMAJOR.MINOR.PATCH[-PRERELEASE]` validated by
  `internal/version`, rejected value-free if non-string/invalid/empty explicit):
  its org policy rule is `{"min":"vX.Y.Z[-pre]"}` (unknown policy keys including
  `max` rejected value-free with allowed `min`). Explicit repo/machine values
  below the floor fail loud naming the setting and org policy minimum version
  (never clamped); equal/higher values keep their layer source plus constraint;
  the built-in empty default clamps to `min` with source `org-policy`. Effective
  inspection (`promptpacket config` plain + JSON) shows type/value/source and
  `policyBounds.required` / `policyBounds.minVersion`; JSON `type` is
  `string`/`version` with string value.
- **`reasoningTailCapture` boolean setting** (default **true**; layers default,
  repo, machine, org-policy) uses the existing bool policy model
  (`allowed`/`forced`); org policy can force/lock false and explicit
  repo/machine true against a force-off fails loud via that model/hook fallback.
  When false, capture skips reasoning redaction/truncation and omits
  `reasoningTail` (optional schema field simply omitted, no schema change);
  `commit-msg` hook, `promptpacket capture`, `promptpacket backfill` pass the
  effective setting (`OmitReasoningTail`), and both commit hooks strip any
  pre-existing spooled `reasoningTail` during filtering before
  attach/trailer-hash consistency so an in-force force-off cannot be bypassed.
- **`notesRetentionDays` keep-forever-aware floor/cap ordering:** the setting
  stays reserved/no pruning, but its policy bounds now treat `0` = keep forever
  as **above any finite `max` cap** (cap = must delete after no more than N
  days) and **satisfying any `min` floor** (floor = must keep at least N days).
  Explicit repo/machine `0` under a `max` bound fails loud naming the setting
  and org policy maximum (keep-forever exceeds cap; never clamped); positive
  values below `min` / above `max` fail loud; in-bounds values keep their layer
  source plus constraint. Built-in default `0` under a `max` bound tightens to
  the cap (or locked value when `min==max`) with source `org-policy` and
  clamped/locked constraint; under a `min`-only floor default `0` stays
  `default` with the bounds constraint (not clamped up to `min`). Out-of-policy
  explicit fallback uses the default then the same policy bounding. Generic int
  settings keep their existing arithmetic semantics.
- **Minimum PromptPacket version gate:** in `config.Load` (test seam
  `LoadOptions.BinaryVersion`, default `version.Version`) when effective
  `minPromptPacketVersion` is non-empty the running binary is compared with the
  minimum; an older binary, an unparseable version, or `version.Version ==
  "dev"` (source build, fail-closed limitation; releases stamp the tag via
  `-ldflags`) appends a hard config Problem naming the setting, binary version
  and required minimum. Consequences: strict surfaces (`config`, `init`,
  `capture`, `backfill`, full `review-table`, and `doctor`'s configuration
  check report broken) fail loud; hooks include it in HookWarnings warning
  loudly while still exiting 0 (warn-only commit contract). A pre-feature
  binary rejects the unknown policy setting/rule kind and prints the loud
  `ORG POLICY IS NOT IN FORCE` banner rather than silently applying policy.
  `review-table` full output now loads effective config (config criteria
  default and org baseline); `--table-only` skips config criteria entirely.
- **Tighten-only composition invariant:** org policy applies last as bounds,
  locks, additive baselines or floors; explicit repo/machine values outside
  bounds fail loud (never silently clamped) even when shadowed by another
  layer, and the built-in default is bounded/enforced by policy. No pruning
  behavior is added by `notesRetentionDays`; no env override layer is added.
- Evidence: issue #65; [configuration.md](../configuration.md);
  [review.md](../review.md); `internal/config`, `internal/capture`,
  `internal/transport`, `internal/backfill`, `internal/cli`, `internal/setup`.

### 2026-12-31 — reasoningTailLength capture default 2000; display limits are pipeline env vars (issue #69)

- **`reasoningTailLength` default changes 180 -> 2000:** it remains the
  absolute capture-length setting with the existing `-1..10000` range (`0`/`-1`
  = whole redacted reasoning text) and existing layered config and org-policy
  bounds semantics (an org policy `max` cap can clamp the default lower and
  refuses out-of-policy explicit overrides; explicit repo/machine fixed values
  such as 180 remain available). No new capture config key or mode key is
  added. Capture truncation cuts at a word boundary (see ADR 0004 2026-12-31
  amendment).
- **Display settings explicitly out of the config/privacy/org-policy layer
  model:** review-table Markdown reasoning-tail display limits (table floor/
  scale/ceiling and list length) are pipeline environment variables read at
  render time, intentionally NOT repo/machine/org-policy configuration settings
  and not a new environment-override layer for behavior settings (the no-env-
  override rule for behavior settings is unchanged). They are not accepted in
  `.promptpacket.json` settings, machine config or org policy documents and
  never appear in `config`/`doctor`; see
  [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md) and
  [review.md](../review.md).
- Evidence: issue #69; [configuration.md](../configuration.md#canonical-settings-table);
  `internal/config/defs.go`, `internal/config/reasoning.go`, `internal/cli`,
  `internal/reviewtable`.

### 2027-01-01 — issue #92 retired pre-push recursion-guard environment variable

- `PROMPTPACKET_PRE_PUSH_ACTIVE` is retired: the pre-push hook performs no
  implicit remote writes, so the variable has no effect and is harmless/ignored
  if set. It is removed from the documented configuration surfaces in
  [configuration.md](../configuration.md) (recorded there as retired/ignored).
  It was never a behavior setting; no behavior-setting/config-layer or
  org-policy semantics change.
- Evidence: issue #92; [configuration.md](../configuration.md);
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md) 2027-01-01
  amendment.

### 2027-01-02 — issue #105 configured org policy not in force withholds unpolicied evidence

- **Configured-but-unavailable policy must not write unpolicied evidence.** A
  committed `orgPolicy` pointer that is configured but not in force (cache
  missing/deleted, invalid metadata, stale pin, digest mismatch, invalid cached
  policy, malformed pointer or unreadable committed config) now withholds
  PromptPacket evidence instead of falling back to writing under a silently
  skipped policy. The shared predicate
  `config.Effective.PrivacyLayerUnavailable(loaded)` is true when
  `loaded.RequiredUnavailable` (required repo/org redaction layer unavailable;
  ADR 0003 2027-01-02 amendment) or `Policy.Configured && !Policy.InForce`.
  Optional local `PROMPTPACKET_RULES_FILE` rules stay advisory and never gate.
- **Surface behavior:** commit hooks succeed (never blocking `git commit`), warn
  clearly/value-free (`prompt log withheld: ... pending spool retained; restore
  connectivity and re-pull policy/rules with promptpacket init, then use
  promptpacket backfill for missed commits`), and write no capture entry,
  trailer or note; explicit `promptpacket capture` and `promptpacket backfill`
  refuse non-zero before writing spool/watermark/notes/remote; explicit
  publication (`publish --push`, including `backfill --push`) refuses with
  failed status and recovery guidance and no remote write or local notes
  reconciliation; `publish` preview remains read-only and unaffected
  (ADR 0005 2027-01-02 amendment).
- **Unchanged:** `init` fetch/cache stays warn-only on fetch failure and
  malformed committed pointer still fails `init` loudly; `config`/`doctor`
  read-only reporting of not-in-force stays unchanged; no new config setting,
  policy key, CLI flag or schema bump is added; no network call is added to
  hook/capture/backfill/publish gate paths; hooks still read caches only. The
  `reasoningTailCapture` default remains **true** and `reasoningTailLength`
  default remains **2000** (#69 unchanged). Recovery is restoring/re-pulling
  the policy and repo/org rules (for example `promptpacket init`) and then using
  explicit `promptpacket backfill` for commits missed while withheld.
- Evidence: issue #105; [configuration.md](../configuration.md);
  [transport.md](../transport.md); `internal/config`, `internal/rulelayers`,
  `internal/transport`, `internal/publish`, `internal/cli` tests;
  [ADR 0003](0003-redaction-security-model-and-immutable-floor.md) 2027-01-02
  amendment.
