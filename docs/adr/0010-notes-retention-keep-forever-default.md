# ADR 0010: Notes retention — keep forever by default

Status: Accepted (2026-12-28)

## Context

Every commit adds a note to `refs/notes/promptreceipts`. Issue #31 asked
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
  and rewritten history accumulate in `refs/notes/promptreceipts` by design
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
- No deletion, history rewrite or force-push behavior ships, so there is no
  accidental-resurrection risk today.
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
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md).
