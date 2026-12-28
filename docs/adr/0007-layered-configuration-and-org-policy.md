# ADR 0007: Layered configuration and pinned org policy

Status: Accepted (2026-12-28); amended (2026-12-28)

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
  `promptreceipts config [--json]`, which shows the effective value, its source
  layer and any policy constraint.
- Settings resolve in this order:
  1. **built-in default** compiled into the binary (immutable redaction floor
     sits below every layer);
  2. **committed repo config** in `.promptreceipts.json` `settings` (visible in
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
  `reasoningTailLength` (default 180, -1..10000, capture wiring deferred),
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

- Committed `.promptreceipts.json` may carry an optional `orgPolicy` pointer:
  `source`, repo-relative `path`, full 40-character lowercase hex `commit`, and
  `sha256:<64 lowercase hex>` of the exact policy file bytes. Pointer hardening
  rejects embedded credentials/userinfo, query strings/fragments, remote-helper
  specs, leading dashes, absolute/backslash/`:` paths, unknown fields and
  duplicate JSON keys (including case-fold-equal variants).
- The policy file is strict JSON (at most 1 MiB, no duplicate keys/unknown
  keys, schema version `promptreceipts-policy/0.1`, required `settings`
  object); limitations are expressed per setting as bounds/locks and cannot
  touch the redaction floor.
- `init` fetches/verifies the pointer using the local `git` executable and the
  developer's existing credentials (no shell, `GIT_TERMINAL_PROMPT=0`, bounded
  timeout from `orgRulesFetchTimeoutSeconds` or effective config), verifies the
  pinned commit, exact file sha256 and policy validation, and atomically writes
  `<git-common-dir>/promptreceipts/org-policy.json` plus metadata (`0o600`) into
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
- The local per-clone git config key `promptreceipts.copilotideUserDataDir`
  (multivalue, never committed) overrides VS Code Copilot user-data discovery
  for Remote-SSH/dev-container mounts. It is machine topology configuration like
  `promptreceipts.excludeConversation`, not a documented behavior setting: no
  env override layer, no org-policy bounds. Missing configured overrides warn
  loudly as a missing log.
- Evidence: issue #50; [configuration.md](../configuration.md); `internal/config`,
  `internal/capture`.
