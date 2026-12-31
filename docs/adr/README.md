# Architecture decision records (ADRs)

PromptPacket records durable, expensive-to-reverse decisions in this
directory. Topic docs (`docs/architecture.md`, `docs/transport.md`,
`docs/configuration.md`, etc.) describe the detailed behavior and evidence;
each ADR records the accepted decision and links to those docs rather than
duplicating them.

## Index

| ADR | Status | Decision |
| --- | --- | --- |
| [0001](0001-single-binary-core-thin-ecosystem-wrappers.md) | Accepted (2026-12-24); amended (2026-12-25); amended (2026-12-29) | Single static Go binary core with thin pinned per-ecosystem wrappers; `init` wires wrapper/pin, hooks and config; npm and pip thin wrappers are single pure-runtime packages (no install scripts) with checksum-verified first-run GitHub Release download into a per-user cache, fail-closed version/checksum checks and pass-through exec; pip package uses Python stdlib only, stamped version/PEP 440 canonical prereleases and shares the cache layout with npm. |
| [0002](0002-capture-integration.md) | Accepted (2026-12-26); amended (2026-12-28); amended (2026-12-29) | Borrow SpecStory providers in-process behind one capture interface; per-harness fallback; image policy, dependency shape and #50 vendored-subset/field adaptation/override/Provider seam and read bounds; #62 own Claude Code JSONL provider source/read bounds, override, fail-loud posture and synthetic-fixture-only validation posture; #51 opt-in direct-child OpenCode orchestrator capture via shared matcher seam. |
| [0003](0003-redaction-security-model-and-immutable-floor.md) | Accepted (2026-12-28); amended (2026-12-28) | Capture-time deterministic redaction, never store raw, aggressive/no quarantine, corpus, immutable built-in floor and additive repo/org/local rule layers; #50 capture-time mapper fail-closed and bounded reasoning-suffix residual; org/repo-supplied corpus regression surface (`rules test --corpus` effective-stack gate, must-redact non-zero vs acceptable-loss, synthetic-only/value-free, configured layer-not-in-force fails loud). |
| [0004](0004-prompt-log-schema-and-versioning.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29) | Entry-level normalized prompt-log schema, D1–D13 decisions, independent per-entry `promptpacket-log/0.x` versioning and compatibility rules; #50 mapper field results, sparse sequence semantics, Copilot human origin and bounded reasoning suffix residual; Copilot CLI session-store `reasoningEffort` source (PR #66, ADR 0015); #62 Claude Code mapper with no schema/optional-field change; #51 orchestrator opt-in uses existing optional `promptOrigin`/`parentId` fields (no version bump). |
| [0005](0005-git-notes-transport-and-commit-path-contract.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29) | Git-notes transport (`refs/notes/promptpacket`), warn-only split hooks, spool, rewrite/squash behavior, pollution guards, branch attribution, commit-path timeout/no-network contract; #50 hook-time capture phase, watermark, durable pending merge and honest cooperative timeout/capture-fixture wiring; 2026-12-29 state-only provider cursor/identity persistence with no new entries (no pending write); #51 opt-in orchestrator include flag in both hook filters. |
| [0006](0006-advisory-review-model-and-skill-pipeline-split.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2026-12-31) | Advisory trust-based review, deterministic review table, external criteria only, prompt-injection safety, always-on secret scan, installed skill vs copy-and-own pipelines; pipeline comments are table-only; #51 conditional Origin column labels orchestrator entries as data; #79 embedded skill family (review + mining skills) version-pinned together, shared mining-conventions fragment expanded at render, suggest-only advisory mining skills reading redacted logs only through deterministic `promptpacket history` (never raw/notes directly); #65 configured `reviewCriteria` default and additive org `required` baseline are external context (never from log) used by full `review-table`, `--table-only` unaffected. |
| [0007](0007-layered-configuration-and-org-policy.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2026-12-31) | Canonical documented behavior settings, default→repo→machine→org-policy bounds/locks precedence, no env overrides, pinned `orgPolicy` fetch/cache and immutable redaction floor; #50 reasoning-tail capture wiring and local Copilot user-data override topology key; #51 `orchestratorPromptCapture` setting (default false, org-policy force-off) and strict committed `orchestratorCaptureRules` plus local per-clone exact-session mirror key; #79 existing `reviewSkill` boolean/flags govern the whole embedded skill bundle, no new config keys, policy lock semantics unchanged; #65 string/version setting kinds (`reviewCriteria` additive `required` baseline, `minPromptPacketVersion` `min` floor + binary version gate/dev fail-closed), `reasoningTailCapture` boolean wired to capture/backfill/hooks/spool stripping, keep-forever-aware `notesRetentionDays` floor/cap semantics, tighten-only composition invariant. |
| [0008](0008-privacy-visibility-and-network-boundary.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29) | Repo-reader visibility model, public/unknown-repository acknowledgment lock, pollution exclusions, authorship limitation, no telemetry and enumerated network boundary; #50 capture exclusion and no-analytics vendored subset; explicit `backfill --push` notes push added to the network call sites (ADR 0015); npm and pip thin wrapper first-run verified release-asset download (no prompt/repo/token data; wrapper never contacts npm registry/PyPI) added to the network call sites; #51 opt-in orchestrator capture privacy/default-exclusion boundary; #79 mining skills read only redacted prompt logs through deterministic `promptpacket history` (no network/new visibility), names-out default, `--mine` commit-author-proxy limitation, coverage honesty. |
| [0009](0009-product-versioning-and-release-process.md) | Accepted (2026-12-28); amended (2026-12-29); amended (2026-12-31) | One product semver for binary/wrappers/skill, `0.x` policy, tag-as-release strict guardrails, tag-minus-`v` distribution versions, GitHub Releases and checksummed assets; npm and pip wrapper publish automation on the release workflow/manual dispatch with publish-time version stamping, `NPM_TOKEN`/`PYPI_API_TOKEN` env-only boundary and optional OIDC trusted publishing (npm, PyPI environment `pypi`), existing-version parity guard, same-repo guard and never PR/fork; #79 embedded skill family (review + mining skills) shares the product version stamp and upgrades through init/PR; #65 `minPromptPacketVersion` floor gate (strict surfaces fail loud, hooks warn but exit 0, source-build `dev` fail-closed, pre-feature binary rejects unknown policy with loud not-in-force banner). |
| [0010](0010-notes-retention-keep-forever-default.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-31) | Keep notes forever by default; no v1 fetch-side/archive/prune cleanup; reserved `notesRetentionDays=0` and future sequencing/prune constraints; #64 amendment: explicit local `refs/notes/promptpacket` deletion only via `uninstall --delete-notes` (not retention/prune, dry-run plans only, keep-forever default unchanged, resurrection/other-clone/trailer caveats); #65 amendment: keep-forever-aware policy bounds fixed (`0` forever above any finite `max` cap, satisfies any `min` floor; explicit out-of-policy refused, default tightens only to a cap), no pruning behavior added. |
| [0011](0011-strict-parsing-and-value-free-diagnostics.md) | Accepted (2026-12-28) | Strict JSON/input validation everywhere, bounded hardened pointers, and value-free/sanitized errors, warnings, findings and diagnostics. |
| [0012](0012-testing-and-canary-strategy.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29) | Four-layer testing strategy; fixtures/ephemeral repos/stubbed forge API are the required PR gate; secret-gated live canary is nightly/manual only; token hygiene and cleanup; npm and pip thin-wrapper offline tests, dry-run packaging/staging checks added to the Ubuntu/Windows PR CI job (no secrets/live publish; publish credential boundary in ADR 0009). |
| [0013](0013-init-and-doctor-trust-boundaries.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29) | `init` idempotence/safety, hook preservation/chaining, warn-only fetch failures; `doctor` read-only default, narrow reversible `--fix`, exit codes and honest deferred checks; #50 capture checks live with generic provider inspection and honest healthy/fix wording; #64 clean `uninstall` reverses only init-installed artifacts (hook restoration, managed skill/config/wiring rules, notes preserved by default with explicit `--delete-notes` caveats, dry-run/idempotence/value-free report) and doctor conservative uninstalled clean-state detection; #79 init/uninstall/doctor clean-state inspect/remove/manage all embedded skill files (review + mining × harnesses), unmanaged/modified preserved, `--fix` never writes skills. |
| [0014](0014-promptpacket-product-identity-and-rename.md) | Accepted (2026-12-28) | PromptPacket / `promptpacket` no-dash identity across repo, module, CLI, config/env/notes/schema/trailers, skill, comment marker, canaries and release assets; clean break with no retired-name aliases; next release `v0.2.0`; avoid `PromptPack` alias/tagline. |
| [0015](0015-copilot-cli-session-store-and-backfill.md) | Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-30) | Second Copilot source reads the Copilot CLI session store (`~/.copilot/session-store.db`) read-only (`assistant_usage_events.reasoning_effort` populates optional `reasoningEffort`, ADR 0004 amendment) plus `session-state` events for redacted reasoning tails; `promptpacket backfill` reconstructs missing notes for existing commits (no history rewrite/trailers, defensive redaction and non-force note writes, caveats documented); explicit `--branch`/`--base` `<base-ref>..<branch>` targeting sugar with no PR-number/forge resolution, `--include-stale` bypass of only the `attachStaleWindowDays` cutoff with loud warning (existing notes never overwritten, watermark gate unchanged), clarification that `capture.FullScan` already ignores capture watermark cursors, and binary stays notes-only with PR comment updates pipeline-owned after `--push` + pipeline rerun (no new network call site). |
| [0016](0016-opt-in-orchestrator-prompt-capture.md) | Accepted (2026-12-29) | Opt-in direct-child orchestrator prompt capture, human-first default unchanged: layered `orchestratorPromptCapture` boolean default false (org policy can force/lock off), one committed strict matcher list `orchestratorCaptureRules` (source/sessionId/title glob/agent glob/matchAll) plus local per-clone exact-session `promptpacket.captureOrchestratorSession` key, structural OpenCode direct-children-only scope (no grandchildren), existing `promptOrigin: "orchestrator"` + `conversation.parentId` schema fields with no version bump, capture-time redaction unchanged, transport opt-in include in both hooks, and conditional review-table Origin column labeling. |

## When to write or update an ADR

Write a new ADR (next number `0017`) or amend an existing ADR **in the same PR**
when a change introduces or changes an expensive-to-reverse decision. Treat
this as an acceptance criterion of the issue/PR; do not leave the decision only
in an issue comment, PR description or scattered topic doc.

Trigger areas (non-exhaustive):

- distribution core or wrapper/pin strategy (ADR 0001);
- capture tool/interface or dependency shape (ADR 0002);
- redaction policy, rule layers, placeholder format, org/repo-supplied corpus regression surface or security floor (ADR 0003);
- log schema fields, ordering/identity semantics or schema version compatibility (ADR 0004);
- git-notes storage, hook mechanics, rewrite/squash, pollution/branch attribution or commit-path budget/timeout/network contract (ADR 0005);
- review advisory model, criteria/verdict semantics, skill installation or pipeline policy (ADR 0006), including the embedded skill family, shared mining conventions or the deterministic prompt-history mining command;
- configuration layers, settings defaults/semantics, org policy or security floor (ADR 0007);
- prompt visibility, public-repo lock, privacy exclusions, telemetry/network boundary (ADR 0008);
- product versioning, tag/release workflow, artifacts/checksums or distribution version mapping (ADR 0009);
- notes/local-log retention or history-rewrite policy (ADR 0010);
- strict parsing, value-free diagnostics or secret-handling posture (ADR 0011);
- testing layers, CI gates, live canary or credential policy (ADR 0012);
- `init` safety/hook chaining, clean `uninstall` reversal/notes-deletion opt-in or `doctor` diagnostic/repair/clean-state boundaries (ADR 0013);
- product/repository/package identity, canonical identifiers or retired-name compatibility/aliases (ADR 0014);
- Copilot CLI session-store capture, backfill/history-repair commands or explicit backfill notes pushes (ADR 0015);
- orchestrator/subagent prompt capture opt-in, direct-child scope, matcher rule language, settings/rules placement or orchestrator review-table origin labeling (ADR 0016).

If it is unclear whether a decision is expensive to reverse, flag it in the
issue/PR for the maintainer to decide; do not silently skip the ADR step.

## ADR format and rules

- One Markdown file per decision: `NNNN-kebab-case-title.md`.
- Keep a `Status:` line near the top (`Proposed`, `Accepted (YYYY-MM-DD)`,
  or append `; amended (YYYY-MM-DD)` / `; superseded (YYYY-MM-DD)` as
  applicable).
- Include context/problem, the decision (bulleted and specific), consequences
  and a decision record with dates, issue/PR references and links to the
  detailed topic docs.
- Link detailed docs; avoid copying whole tables or implementation mechanics
  into the ADR.
- Never rewrite an accepted ADR to silently change a past decision. Record a
  dated amendment in the same file or add a new superseding ADR and mark the old
  one accordingly.
- Update this index and cross-reference the ADR from the relevant topic doc when
  adding or amending one.
- ADR recording is a review check: a PR that changes accepted behavior,
  compatibility, security/privacy posture or an accepted limitation must add or
  amend an ADR or explain why no durable decision changed.
