# ADR 0010: Notes retention — keep forever by default

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-31); amended (2027-01-01)

## Context

Every commit adds a note to `refs/notes/promptpacket`. Issue #31 asked
whether old notes (for example >90 days) should be cleaned up to keep clones
fast, and constrained any cleanup to be opt-in only and never a silent history
rewrite. The maintainer also recognised prompt logs as employee data, so an
organization may eventually want a retention limit as a privacy feature.

Issue #30/#32 measured synthetic note growth (at measurement time capture was still a stub; hook-time capture landed in issue #50):
a typical 2 × 200-character-prompt commit stores ~949 B of note content
(range 947–951 B), about 0.80 KB notes-only packed; at 250 working days/year
that is ~10 MB packed notes-only per year at 50 commits/day and ~20 MB/year at
100 commits/day, with caveats that optional fields and rewritten/concatenated
history increase size. That is modest/moderate at plausible scales. Details and
analysis live in [transport.md](../transport.md)
([note size and growth](../transport.md#note-size-and-growth) and
[retention decision](../transport.md#retention-decision-and-future-options-2026-12-28)),
[architecture.md](../architecture.md) Decisions 2026-12-28, and
[configuration.md](../configuration.md).

## Options considered

Gentlest first:

1. **Fetch-side notes fetching:** shallow or single-purpose fetching so clones
   that never review old PRs never pay for old notes. Solves clone speed without
   destroying data.
2. **Archive:** move notes past a cut-off to a separate archive ref/repo,
   rewrite the main notes ref, data recoverable.
3. **Prune command:** explicit opt-in deletion with force-push coordination
   spelled out, dry-run first, configurable retention period, refusal if the
   local notes ref is behind/diverged.

## Decision

- **Ship no cleanup now; notes are kept forever by default.** No fetch-side
  notes fetching, archive or prune implementation ships in v1. Orphaned notes
  and rewritten history accumulate in `refs/notes/promptpacket` by design
  until real field data justifies a follow-up.
- Reserve `notesRetentionDays` in the canonical config table: default `0` =
  keep forever, range `0..36500` (positive values would mean days); the setting
  is validated, inspectable and policy-lockable only and performs **no**
  cleanup. `0` is the documented default.
- **Future sequencing if real capture field data later shows growth:** re-measure
  with real capture prompt sizes/counts and optional fields → fetch-side before
  deletion → archive → opt-in prune. Never a silent or automatic history
  rewrite; cleanup is opt-in only, and a team that never opts in keeps
  everything.
- Any future prune must be explicit/opt-in (never scheduled or automatic) with
  a dry-run default, configurable retention period, refusal when the local notes
  ref is behind or diverged, fixture proof that kept notes survive and deleted
  notes are gone from both tip and history, and an owner with force-push
  rights/credentials.
- Prune risk is recorded explicitly: deleting a note from the notes-ref tip
  does not shrink clones because notes-ref history retains old versions; real
  reclamation requires rewriting the notes ref as orphan history, force-pushing
  and server GC — a coordinated operation. A stale clone that pushes notes can
  resurrect deleted history (the `pre-push` helper makes stale pushes likelier).
  Replaying new notes onto a new tip rather than merging histories is the safe
  force-push flow if ever implemented.
- This retention decision applies to **notes**. The earlier ~30-day local log
  retention decision is separate and represented by the reserved
  `localLogRetentionDays` setting for a future local log store (reserved; no local log store shipped).

## Consequences

- Notes grow forever in v1 by default; growth is measured as modest/moderate
  at plausible scales and the measurement method is documented for re-checking
  after capture lands.
- No retention/prune deletion, history rewrite or force-push behavior ships in
  v1, so notes retention keeps everything by default and there is no
  automatic-cleanup accidental-resurrection risk. The only notes deletion
  surface is the explicit clean-uninstall opt-in (`promptpacket uninstall
  --delete-notes`, local `refs/notes/promptpacket` ref only; see the 2026-12-28
  amendment below), which is not retention/prune and carries the documented
  resurrection/other-clone caveats.
- `notesRetentionDays` being accepted by config is forward-compatible; users
  must understand it currently has no cleanup effect (documented in
  [configuration.md](../configuration.md)).
- If field data later warrants cleanup, the gentlest option (fetch-side) is
  tried before archive/prune, and any prune remains a deliberate coordinated
  operation.

## Decision record

- Status: **Accepted** (2026-12-28), maintainer decision after #30 measurement;
  constraints and stale-clone resurrection analysis in issue #31; recorded in
  PR #42 (`docs/transport.md`, `docs/architecture.md`, config table).
- Evidence: issues #30, #31; PRs #32, #42; [transport.md](../transport.md),
  [architecture.md](../architecture.md) Decisions 2026-12-28,
  [configuration.md](../configuration.md).
- Related: [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md).

## Amendments

### 2026-12-28 — issue #64 explicit local notes-ref deletion via `uninstall --delete-notes`

- Clean uninstall (`promptpacket uninstall`, issue #64/PR #70;
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md),
  [init-design.md §8](../init-design.md#8-uninstall-implemented-issue-64),
  [transport.md Removing init wiring](../transport.md#removing-init-wiring-promptpacket-uninstall))
  adds **one explicit opt-in deletion surface** outside retention:
  `--delete-notes` deletes only the **local** `refs/notes/promptpacket` ref
  (`git update-ref -d`, no network, no remote changes). `--dry-run` only plans
  it and performs no deletion. Default uninstall never deletes prompt notes or
  the notes ref.
- This is **not** retention/prune/cleanup: the keep-forever default, reserved
  `notesRetentionDays=0`, no fetch-side/archive/prune implementation, and the
  future prune sequencing/force-push requirements above are unchanged. There is
  still no scheduled/automatic notes cleanup and no history rewrite; retraction
  of the old "no deletion behavior ships" consequence is recorded above.
- The prune/resurrection caveats above apply equally to `--delete-notes`:
  other clones and remotes may retain notes; a fetch or another clone's
  `pre-push` push (or `backfill --push`) can resurrect deleted notes; deleting
  the tip ref does not shrink clones/reclaim notes-ref history (objects/history
  may remain until GC/server GC); existing commits remain without PromptPacket
  trailers; remote notes deletion is manual and out of scope. Delete-notes warns
  loudly with these caveats in plain output, warnings and JSON.
- Evidence: issue #64; PR #70; `internal/setup/uninstall.go`,
  `internal/setup/uninstall_test.go`, `internal/cli/uninstall_e2e_test.go`;
  [init-design.md](../init-design.md#8-uninstall-implemented-issue-64);
  [transport.md](../transport.md#removing-init-wiring-promptpacket-uninstall).

### 2026-12-31 — keep-forever-aware retention policy bounds (issue #65)

- The reserved `notesRetentionDays` setting still performs **no** pruning,
  archive or fetch-side cleanup; the keep-forever default `0` and the
  no-v1-cleanup decision above are unchanged. Its org policy bounds semantics
  are fixed for `0` = keep forever: `max` is a cap (must delete after no more
  than N days) and `min` is a floor (must keep at least N days); `0` sits
  **above any finite `max` cap** and **satisfies any `min` floor**.
- Explicit repo/machine `0` under a `max` bound fails loud naming the setting
  and org policy maximum (keep-forever exceeds the cap; never silently
  clamped); positive values below `min` or above `max` fail loud; in-bounds
  values keep their layer source plus constraint. Built-in default `0` under a
  `max` bound tightens to the cap (or locked value when `min==max`) with source
  `org-policy` and clamped/locked constraint; under a `min`-only floor the
  default `0` stays `default` with the bounds constraint (not clamped up to
  `min`). Out-of-policy explicit fallback uses the default then the same
  bounding. Worked examples (`max` 180 / `min` 30 / lock 30) live in
  [configuration.md](../configuration.md#retention-policy-bounds-notesretentiondays).
- Evidence: issue #65; [configuration.md](../configuration.md);
  [ADR 0007](0007-layered-configuration-and-org-policy.md) 2026-12-31 amendment;
  `internal/config`.

### 2027-01-01 — issue #92 stale-clone notes push is explicit only

- The resurrection-risk wording above referencing the `pre-push` push helper is
  superseded: the pre-push hook performs no remote writes, so a stale clone no
  longer publishes notes implicitly on branch push. A stale clone can still
  resurrect deleted notes only through an explicit `promptpacket publish --push`
  or `promptpacket backfill --push` (both non-force; never force or delete).
- The keep-forever default, no v1 cleanup, archive or prune implementation,
  reserved `notesRetentionDays=0`, future prune requirements and uninstall
  `--delete-notes` caveats are unchanged.
- Evidence: issue #92; [transport.md](../transport.md);
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md) 2027-01-01
  amendment.
