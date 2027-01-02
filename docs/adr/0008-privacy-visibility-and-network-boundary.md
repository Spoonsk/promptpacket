# ADR 0008: Privacy, visibility, pollution exclusions and network boundary

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2027-01-01); amended (2027-01-01); amended (2027-01-02)

## Context

PromptPacket stores redacted prompt logs inside the repository (git notes),
so anyone who can read the repository can read its prompts. Redaction reduces
credential leakage but cannot eliminate it, and prompts are employee data as
well as review evidence. Some sessions also contain unrelated conversation,
other authors or orchestrated agent prompts. The tool must make visibility risk
deliberate, keep unwanted conversations out of commits where possible, bound
its network use, and never claim authorship it cannot prove.

Detailed mechanics live in [architecture.md](../architecture.md) Design
principles/Decisions, [init-design.md](../init-design.md) public-repository
lock, [transport.md](../transport.md) pollution filters and
[SECURITY.md](../../SECURITY.md). Decisions were recorded across 2026-12-24
(visibility accepted), #13/#22 (public-repo lock), #26/#34 (pollution vectors 2
and 5), #30/#32 (no-telemetry documentation) and #31 (retention as a privacy
consideration, ADR 0010).

## Decision

### Prompt visibility and the public-repository lock

- Anyone who can read the repository can read its prompt logs; prompts persist
  in repo history and clones. Adopters must be ready for that; redaction is
  critical and the accepted risk is stated in committed acknowledgment text.
- `init` performs a best-effort forge visibility check (GitHub/Azure DevOps)
  before applying planned actions. Only an explicit private answer maps to
  `private`; public, offline, timeout, missing token, 403/404, internal,
  conflicting, malformed or unrecognized-host outcomes are treated as
  `public`/`unknown` and **unknown is treated exactly like public**.
- A public or unknown-visibility repository requires an explicit typed
  acknowledgment matching the displayed repository name:
  `promptpacket init --accept-public-repo owner/repo` (no environment or
  alternate-flag bypass). The acknowledgment is committed in
  `.promptpacket.json` as `publicRepoAcknowledgment` (`acknowledged: true`,
  matched repository, fixed risk text) so clones and reviewers see it. Private
  repositories proceed without it. A malformed or mismatched acknowledgment
  fails `init`; a valid matching acknowledgment lets later `init` runs proceed.
- Visibility is checked only by `init`/`doctor`; `commit-msg`/`post-commit`
  hooks never call the network and remain warn-only (the `pre-push` helper only
  pushes the notes ref; see ADR 0005). A private→public visibility flip
  without re-running `init`
  is a known documented gap; doctor reports it read-only and never writes an
  acknowledgment.

### Pollution exclusions and authorship limitation

- All ten pollution vectors are classified in
  [architecture.md](../architecture.md) and guarded or documented in ADR 0005.
  The maintainer decisions for the two policy-sensitive vectors:
  - **Vector 2 — unrelated chat in the same workspace:** local per-clone
    exclusion via multivalue
    `git config --local --add promptpacket.excludeConversation <source>/<id>`.
    Matching pending entries are skipped and intentionally dropped, warned with
    count and source/id only (never prompt text), and the spool is consumed/
    drained. The setting is local and cannot be committed, so every clone must
    set it; attached prompts are published into repo history and readable by
    anyone with repo read access. Authors may edit their own notes (trust-based,
    not tamper-proof). Capture must also support opt-out/exclusion at capture
    time and surface the permanence notice.
  - **Vector 5 — other author / shared machine / pair session:** accepted and
    documented limitation. Harness session data exposes no authoritative human
    identity; committer/author authorship is **not claimed or verified** (agent
    commits, pair sessions and shared accounts can share a session). Logs
    record conversation `source`/`id` and optional `promptOrigin` only; no
    author identity is inferred. Future capture may add an optional author field
    only if a harness exposes it.
- Other vector decisions (stale window 30 days default, orchestrator exclusion
  by default, future-skew unknown branch, merge/auto-rewrite skips, spool
  isolation/dedupe and accepted residuals/capture obligations) are recorded in
  ADR 0005 and [architecture.md](../architecture.md).
- Custom rules files and committed config are review artifacts; rule patterns
  can reveal internal formats, and org-wide rules belong in private repos
  (ADR 0003). Findings and reviews never quote a secret/prompt value; suspected
  leaks use the private `SECURITY.md` path with type/location only and
  rotate-and-scrub.

### No telemetry and bounded network surface

- No analytics, crash reporting, phone-home or telemetry of any kind.
- The complete network call sites are: `init`'s best-effort forge visibility
  check; `doctor`'s read-only forge visibility check (same API, bounded
  timeout, no acknowledgment writes); `init`'s pinned org-rules and org-policy
  `git fetch`; the warn-only `pre-push` notes push; the explicit
  `promptpacket backfill --push` notes push (only when requested, never with
  `--dry-run`); and example pipelines/canary tooling only when run by users.
  Commit hooks, `backfill` without `--push`, redaction, extraction,
  review-table rendering and `doctor` local checks otherwise run locally with no
  network; commit-path no-network is audited (ADR 0005).
- The project is open source with no monetization.

## Consequences

- Public-repository use is a deliberate, committed, reviewable act rather than
  an accident; unknown visibility fails closed.
- Re-running `init` after a visibility change is required; automatic visibility
  monitoring is future work if needed.
- Local exclusions are per-clone and cannot protect another clone; the
  authorship limitation is explicit and logs do not overclaim identity.
- Network use is limited to enumerated, user-invoked or notes-push sites, and
  prompts/secrets are never sent to forges. (2027-01-01, issue #92: notes
  publication is explicit only; the pre-push hook performs no network writes and
  no remote ref mutation.)

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: visibility accepted
  2026-12-24 (commits `c4a6229`, `378e982`); public-repo lock issue #13 / PR
  #22; pollution/privacy decisions 2026-12-27 (issue #26, PR #34; architecture
  Decisions 2026-12-27); no-telemetry documentation issue #30 / PR #32;
  SECURITY.md 2026-12-26.
- Evidence: issues #4, #13, #26, #30; PRs #22, #32, #34;
  [init-design.md](../init-design.md), [transport.md](../transport.md),
  [architecture.md](../architecture.md), [SECURITY.md](../../SECURITY.md).
- Related: [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0010](0010-notes-retention-keep-forever-default.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md).

## Amendments

### 2026-12-28 — explicit backfill notes push (ADR 0015)

- `promptpacket backfill --push` adds one explicit, user-invoked network call
  site: a non-force `git push <remote> refs/notes/promptpacket:refs/notes/promptpacket`
  using existing git credentials. It never runs with `--dry-run` or without
  `--push`; `backfill` without `--push` stays local-only. No prompt data is
  sent beyond the git notes ref, and no new telemetry or background network
  path is introduced. This completes the network call-site enumeration in
  [architecture.md](../architecture.md) and [transport.md](../transport.md);
  see [ADR 0015](0015-copilot-cli-session-store-and-backfill.md).

### 2026-12-28 — issue #50 capture privacy and no-telemetry boundary

- Capture-time exclusion is implemented in the hook-time providers: non-human
  records (system/generated/synthetic/compaction/idle/lifecycle/shell) and
  OpenCode child/subagent sessions are excluded by default, attachments/images
  are never decoded/stored, and the local per-clone `excludeConversation` key
  remains the transport-side drop. The privacy notice that attached prompts are
  published into repo history remains in README/transport docs.
- The vendored SpecStory subset compiles no analytics/cloud/telemetry code
  (PostHog/OTLP/cloud packages are not imported, vendored or called); capture
  reads local session files/SQLite read-only and adds no network call site.
  Missing configured Remote-SSH/dev-container storage visibility warns loudly
  as a missing log; `doctor` capture diagnostics are local reads only and never
  print prompt/session content.
- Local reads are size-bounded and Windows UNC/device namespace paths are
  rejected before any filesystem access for session/workspace/evidence paths;
  OpenCode SQLite uses `mode=ro` and is verified not to modify the database.
  Evidence: issue #50; `internal/capture`; `internal/capture/specstory/NOTICE.md`;
  [capture-evaluation.md](../capture-evaluation.md) §15;
  [configuration.md](../configuration.md#security-floor-and-fixed-constants).

### 2026-12-29 — npm thin wrapper first-run binary download (issue #44)

- The npm thin wrapper adds one bounded, user-invoked network call site: on
  first use for a package version and target (or when the per-user cache entry
  is missing/corrupt) it downloads `SHA256SUMS` and the matching release binary
  from the GitHub Release of the matching tag over HTTPS (`github.com`
  redirecting to `objects.githubusercontent.com`), verifies the SHA-256
  checksum before caching or executing, and caches the verified binary per user
  outside the working tree (see the ADR 0001 amendment).
- Requests send no prompt, repository, credential or telemetry data; only the
  public release asset path is requested, which reveals the pinned version,
  platform and architecture to GitHub as the download host. Cache hits and
  offline-with-cache runs use the verified cache without network; offline
  without a valid cache fails closed. `npm/README.md` and the README network
  call-site table record this behavior.
- Evidence: issue #44; `npm/`; [release-process.md](../release-process.md);
  [ADR 0001](0001-single-binary-core-thin-ecosystem-wrappers.md) 2026-12-29
  amendment.

### 2026-12-29 — pip thin wrapper first-run binary download (issue #45)

- The pip thin wrapper adds the same bounded, user-invoked network call site as
  the npm wrapper: on first use for a package version and target (or when the
  per-user cache entry is missing/corrupt) it downloads `SHA256SUMS` and the
  matching release binary from the GitHub Release of the matching tag over
  HTTPS (`github.com` redirecting to `objects.githubusercontent.com`), verifies
  the SHA-256 checksum before caching or executing, and caches the verified
  binary per user outside the working tree (shared layout with npm; ADR 0001
  2026-12-29 pip amendment).
- Requests send no prompt, repository, credential or telemetry data; only the
  public release asset path is requested, which reveals the pinned version,
  platform and architecture to GitHub as the download host. `pip install`
  itself contacts PyPI (or the configured package index) to download the
  package; the wrapper never contacts PyPI. Cache hits and offline-with-cache
  runs use the verified cache without network; offline without a valid cache
  fails closed. `python/README.md` and the README network call-site table
  record this behaviour. The PyPI publish automation runs only in the release
  workflow and is not part of wrapper runtime networking.
- Evidence: issue #45; `python/`; [release-process.md](../release-process.md);
  [ADR 0001](0001-single-binary-core-thin-ecosystem-wrappers.md) 2026-12-29
  pip amendment; [ADR 0009](0009-product-versioning-and-release-process.md)
  2026-12-29 PyPI amendment.

### 2026-12-29 — issue #51 opt-in orchestrator prompt capture privacy boundary

- Default privacy posture is unchanged: orchestrator prompts are excluded at
  capture, excluded by the transport filter with the existing value-free
  count/source-id warning, and no raw prompt is ever stored. Opt-in direct-child
  capture (ADR 0016) is deliberate and reviewable: the repo layer commits
  `settings.orchestratorPromptCapture: true` (or machine layer enables locally)
  plus `orchestratorCaptureRules`; a pinned org policy can force/lock capture
  off (`forced:false`/`allowed:[false]`), and local per-clone exact-session rules
  (`promptpacket.captureOrchestratorSession`) are additive only when the
  effective setting is true.
- Opted-in orchestrator entries pass through the same capture-time redaction
  engine before any pending write, carry the existing `promptOrigin:
  "orchestrator"` + `conversation.parentId` fields and publish into repo history
  with the same repo-reader visibility warning as human prompts. Public-repo
  acknowledgment, excluded-conversation drop, stale window, pollution filters
  and the immutable redaction floor are unchanged; matcher metadata (session
  title, responding agent) is used in memory only and never stored. No new
  network call site or telemetry is introduced.
- Evidence: issue #51; [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md);
  [configuration.md](../configuration.md); [transport.md](../transport.md).

### 2026-12-29 — mining skills read only redacted logs via promptpacket history (issue #79)

- The embedded mining skill family reads prompt data only through the
  deterministic local `promptpacket history` command over already-redacted
  prompt logs (`refs/notes/promptpacket` via the existing deterministic notes
  reader). Mining skills never read raw prompts or git notes directly, never
  scrape commit messages or PR prose, and introduce no network call site,
  telemetry or new visibility.
- `--mine` filters commits by author email matching repo/global `git config
  user.email` as an explicit **commit-author proxy**, not prompt-authorship
  verification (pollution vector 5 limitation unchanged). Missing/empty
  `user.email` fails loud naming `user.email`; output never includes author
  names or emails, and names are out by default unless the user specifically
  asks.
- Mining output must state coverage honesty explicitly: prompts are redacted,
  squash merges can lose notes, capture is partial, counts are a floor not a
  total and absence proves nothing. Skill-invocation capture (#78) is not
  implemented, so invocation-usage data is unavailable and must never be
  inferred from absence; no schema field is invented for it.
- Evidence: issue #79; [skills.md](../skills.md);
  `internal/history/history.go`;
  [SKILL.md](../../internal/skill/promptpacket-skill-miner/SKILL.md).

### 2027-01-01 — issue #92 no implicit pre-push network writes; explicit publication boundary

- The pre-push hook performs NO network call and NO remote writes: it no longer
  pushes the notes ref, so the earlier statement that the pre-push helper only
  pushes the notes ref (and the enumeration of the "warn-only pre-push notes
  push" call site) is superseded. A normal branch push, `git push --dry-run` and
  a later-rejected branch push all leave every remote ref unchanged; pushing a
  branch can no longer upload prompt notes implicitly.
- Updated network call sites: `promptpacket publish` preview performs a
  read-only `git ls-remote <remote> refs/notes/promptpacket` query (no writes, no
  local ref/worktree/index mutation) and `promptpacket publish --push` performs
  the deliberate, user-initiated, non-force `git push --no-verify <remote>
  refs/notes/promptpacket:refs/notes/promptpacket`; explicit `promptpacket
  backfill --push` uses the same non-force push helper. Both write paths require
  an explicit flag, send no data beyond the git notes ref over existing git
  credentials, never force or delete remote refs, and fail non-zero with
  value-free diagnostics and recovery hints. No telemetry, background or
  implicit network path is introduced; commit hooks remain local/warn-only and
  the visibility/public-repo-lock posture is unchanged.
- Preview and `--push` never echo arbitrary git output or credential-bearing
  remote URLs; the remote argument is validated as a configured git remote name
  (unconfigured values are rejected value-free).
- Evidence: issue #92; [transport.md](../transport.md); `internal/publish/publish.go`,
  `internal/transport/hooks.go`, `internal/backfill/backfill.go`, `internal/cli`
  (`publish` command); [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  2027-01-01 amendment.

### 2027-01-01 — issue #93 explicit publication fetches/reconciles remote notes without force-push

- **Network call sites updated (no new site or telemetry):** explicit
  `promptpacket publish --push` and explicit `promptpacket backfill --push`
  share one safe publication path that performs bounded git network operations
  against the selected configured remote using existing git credentials:
  read-only `git ls-remote` of `refs/notes/promptpacket`; a fetch of
  `refs/notes/promptpacket` into a temporary internal ref
  (`refs/promptpacket/publish-remote-*`) with `--refmap=` (configured forced
  fetch refspecs are cleared so the fetch can never overwrite local
  `refs/notes/promptpacket`) and the temporary ref is removed afterwards; the
  same non-force push invocation (`git push --no-verify <remote>
  refs/notes/promptpacket:refs/notes/promptpacket`, never `--force`, `+` refspec,
  delete or lease bypass) with bounded retry (max 3 attempts) and a read-only
  `ls-remote` post-push verification. Only the git notes ref is sent; no
  prompt data goes anywhere else, no telemetry/background/implicit network path
  is added, and pre-push remains an offline no-op. Commit hooks remain
  local/warn-only.
- **Preview read-only network surface:** `promptpacket publish` preview
  performs the read-only `ls-remote`; when the remote notes head object is not
  already present locally it fetches remote notes objects into a temporary
  internal ref via the same `--refmap=` fetch and removes that ref before
  returning, never writing any persistent local ref, `FETCH_HEAD`, worktree or
  index change and never writing to the remote.
- **Local state boundary:** the publication status file
  `<common-git-dir>/promptpacket/publish-status.json` is per-clone, uncommitted,
  local-only, value-free (remote name, notes ref, OIDs, attempts, timestamps,
  status, value-free last error/recovery) and never stores prompt text, note
  bodies, secrets or remote URLs. Visibility/public-repo-lock posture and
  redaction rules are unchanged; value-free diagnostics continue to avoid
  echoing remote URLs or raw git output.
- Evidence: issue #93; `internal/publish` (`publish.go`, `reconcile.go`,
  `status.go`), `internal/backfill/backfill.go`, `internal/cli` (`publish`,
  `backfill`), [transport.md](../transport.md); [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  2027-01-01 issue #93 amendment.

### 2027-01-02 — issue #105 client-side withholding and publication refusal add no network call

- Required privacy layer unavailability (configured org policy not in force or
  required repo/org redaction layer unavailable; ADR 0003/0007 2027-01-02
  amendments) is diagnosed only from local committed config and per-clone
  cache/file reads plus existing local git lookups. The withhold decision in
  `commit-msg`/`post-commit`, the explicit `capture`/`backfill` refusals and the
  `publish --push` publication gate add **no new network call site** and no
  implicit remote write: the network call-site enumeration above is unchanged
  (org policy/rules refresh remains `init`-only, and explicit publication stays
  the only notes push path, now gated before any temp ref, fetch, reconcile or
  push).
- **Honest limitation (client-side gate):** this is a client-side guard. Raw
  `git push` of git notes, manual notes ref manipulation, or an older
  PromptPacket client can bypass it if the organization does not enforce the
  policy server-side; existing historical notes are not retroactively scrubbed.
  Server-side repository policy remains the enforcement boundary.
- Withholding/refusal diagnostics remain value-free: fixed reason categories and
  recovery guidance only; never prompt text, rule patterns, credentials, remote
  URLs or secret values (ADR 0011 2027-01-02 amendment).
- Evidence: issue #105; [configuration.md](../configuration.md);
  [transport.md](../transport.md); `internal/publish`, `internal/transport`,
  `internal/cli` tests.
