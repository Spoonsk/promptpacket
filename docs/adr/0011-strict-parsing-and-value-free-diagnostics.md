# ADR 0011: Strict parsing and value-free diagnostics

Status: Accepted (2026-12-28); amended (2027-01-02)

## Context

PromptPacket handles redaction rules, organization policy pointers,
configuration, git notes, prompts and secrets. Inputs such as committed config,
org rules/policy files, cache metadata and pointers are security-relevant:
silently ignored typos can disable a rule or leave a policy unapplied, and
error/warning messages that echo raw input can become a leak channel for
prompts, secrets, credentials, rule patterns or untrusted field values.

Strict decoding and value-free output are implemented across the codebase —
`internal/strictjson`, `internal/config`, `internal/rulelayers`, `internal/redaction`,
`internal/transport`, `internal/setup` (doctor/init), `canary` — and documented
throughout [configuration.md](../configuration.md),
[redaction-rules.md](../redaction-rules.md), [transport.md](../transport.md),
[doctor.md](../doctor.md), [canary.md](../canary.md) and
[architecture.md](../architecture.md).

## Decision

### Strict input parsing and bounded validation

- Committed `.promptpacket.json`, rules files, org policy files, org
  rules/policy pointers and cache metadata are parsed with strict JSON:
  duplicate object keys at any nesting level (including case-fold-equal
  variants such as `pattern` + `Pattern`) rejected, unknown fields rejected,
  non-object roots rejected, trailing data rejected, and depth/size limits
  enforced.
- Rules files (`promptpacket-rules/0.1`) additionally enforce bounded file
  size (1 MiB), rule count (≤512), id/pattern length limits, Go RE2 pattern
  validity, non-empty-match requirement, controlled placeholder type vocabulary,
  and deterministic benign validation probes (match-everything rejected;
  match-nothing advisory). Policy files (`promptpacket-policy/0.1`) are ≤1 MiB,
  require a `settings` object and validate setting names/types/ranges/bounds.
- Pointer validation is strict: required non-empty strings (source/path/full
  40-hex commit/sha256), hardened source rules (no embedded credentials/userinfo,
  no query/fragment, no remote-helper specs, no leading dash), repo-relative
  forward-slash path rules; invalid committed config fails `init` loudly.
- Invalid/malformed/unreadable security inputs never silently fall back to an
  unsafe value. `init` fails loudly (exit 1) on committed repo config, repo
  rules and `orgRules`/`orgPolicy` pointer issues. `config` fails loudly
  (exit 1) on invalid settings/keys, policy conflicts and malformed committed
  `orgPolicy` pointer (it does not validate repo rules or `orgRules`). Commit
  hooks (`commit-msg`/`post-commit`) instead warn loudly naming the setting/key
  and use safe built-in defaults (bounded by in-force org policy), while commits
  stay warn-only; redaction-layer problems (invalid repo rules, missing/stale/
  invalid org-rules cache) warn `REPO REDACTION RULES ARE NOT IN FORCE` /
  `ORG REDACTION RULES ARE NOT IN FORCE` in hooks and `doctor`. A missing/stale/
  invalid org-policy cache warns `ORG POLICY IS NOT IN FORCE`; policy is not
  applied, `config` still prints the effective config with policy not in force
  (exit 0), and `init` fetches/verifies on a normal run (warn-only on fetch
  failure). `config` does not check the org-rules cache.
- Unrelated unknown top-level fields in committed `.promptpacket.json` are
  preserved for additive forward compatibility; known-section unknown keys are
  validation errors. Schema validation (ADR 0004) validates core entry fields,
  timestamps, enums and branch shape strictly.

### Value-free, sanitized diagnostics

- Every user-facing warning, error, banner, status label, check detail and JSON
  finding is **value-free**: never echo prompt text, prompt/session content,
  secrets, credentials, rule patterns, untrusted field values, raw decoder
  output, raw git stderr or raw OS/path error lines. Messages name the setting,
  field, rule id, source, path, commit or a fixed reason category only; safe,
  expected paths are allowed where documented.
- Redaction audit/summary output is counts/types only, never values. Pending
  spool and note validation errors are field-name-only. Doctor output never
  prints prompt content, notes content, rule patterns or secrets; the built-in
  redaction self-check uses a fixed synthetic probe that is never echoed.
- Findings and reviews flag secrets by type and location only and never quote a
  secret; rotate-and-scrub and private reporting via `SECURITY.md` apply.
  Canary output scrubs credential values and tokens are never placed in argv,
  URLs, config or printed logs.
- Fail-loud is balanced with never-store-raw/never-block: a warning may say
  that something failed and which setting/file/reason failed, but not reveal
  the sensitive value that caused it.
- Network is not used as a diagnostic shortcut; call sites are enumerated in
  ADR 0008, commit-path no-network is audited in ADR 0005, and CI/error text
  contains no live secrets.

## Consequences

- Typos/malformed security inputs are caught rather than silently ignored;
  `init`/`config` fail loud, while configuration failures in commit hooks
  degrade to documented safe defaults with loud warnings and never block a
  commit.
- Diagnostics remain safe to paste into issues/PRs/logs; consumers and scripts
  rely on stable reason categories, setting keys, check ids and exit/status
  codes rather than raw message strings.
- Adding a new config/rule/policy field requires updating strict parsers,
  validation, docs and drift/validation tests together; unknown fields cannot
  be silently accepted in security-relevant files.
- Error messages are intentionally less detailed about offending raw values;
  debugging uses field/setting names, reason categories, `rules test` and
  `doctor` output.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating implementation choices across
  #14 (strict rules/pointers, value-free rule errors, PR #23), #26 (value-free
  pollution warnings, PR #34), #27 (no-network proof, PR #35), #28 (config
  validation, PR #37), #29 (doctor value-free output, PR #41), #11 (canary
  scrubber/token hygiene, PR #24) and #6/#20 (review findings type/location).
- Evidence: `internal/strictjson`, `internal/config`, `internal/rulelayers`,
  `internal/redaction`, `internal/transport`, `internal/setup/doctor.go`,
  `canary/`; docs links above; issues #14, #26, #28, #29, #30.
- Related: [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md).

## Amendments

### 2027-01-02 — issue #105 value-free withholding and refusal diagnostics

- Evidence withholding and explicit capture/backfill/publication refusal
  messages (ADR 0003/0005/0007/0008 2027-01-02 amendments) stay within this
  value-free rule: they name fixed reason categories and recovery guidance
  (`restore connectivity and re-pull policy/rules with promptpacket init`,
  inspect `config`/`doctor`, retry/backfill) only. They never echo prompt text,
  note bodies, rule patterns, credentials, secret values, configured criteria
  text or arbitrary untrusted config values; publication refusal outputs do not
  echo policy source URLs/tokens or remote URLs. Existing loud banners
  (`ORG POLICY IS NOT IN FORCE`, `ORG/REPO/LOCAL REDACTION RULES ARE NOT IN
  FORCE`) keep their documented source/path/commit/reason-category wording.
- Evidence: issue #105; `internal/transport`, `internal/cli`, `internal/publish`
  tests; [configuration.md](../configuration.md); [transport.md](../transport.md).
