# Configuration — documented defaults and overrides

*Status: implemented for issue #28 (configuration). This is the canonical
configuration document: the settings table below is generated from the
single source of definitions in `internal/config` and a drift test keeps this
document and the code defaults identical. Related: [architecture.md](architecture.md),
[transport.md](transport.md), [redaction-rules.md](redaction-rules.md) and
[init-design.md](init-design.md). Recorded in
[ADR 0007](adr/0007-layered-configuration-and-org-policy.md).*

Behavior settings control how PromptPacket behaves under some conditions —
time windows, hard timeouts, truncation length, retention and similar policy
choices. Every one has a documented default, is overridable by the individual
on their machine and by an organization through policy, and is inspectable with
`promptpacket config` (value + source layer). Nothing is changed by an
undocumented constant, and **no configuration layer can disable or weaken
built-in redaction**.

## Layers and precedence

Settings resolve in this order:

| Order | Layer | Where | Source label | Notes |
| --- | --- | --- | --- | --- |
| 0 | Built-in default | compiled into the binary (`internal/config`) | `default` | Single source of defaults; immutable redaction floor sits below every layer. |
| 1 | Committed repo config | `.promptpacket.json` `settings` object at repository root (`reviewSkill` remains the existing top-level field) | `repo` | Committed and visible in pull-request review; identical for everyone using the repo. |
| 2 | Per-machine user config | `<UserConfigDir>/promptpacket/config.json` (`%AppData%\promptpacket\config.json` on Windows; `$XDG_CONFIG_HOME/promptpacket/config.json` or `~/.config/promptpacket/config.json` on Linux; `~/Library/Application Support/promptpacket/config.json` on macOS) | `machine` | Local, inspectable flat JSON file; not committed. |
| 3 | Org policy (applied last) | pinned `orgPolicy` pointer in `.promptpacket.json`, fetched/verified by `init` into a per-clone cache | `org-policy` (for policy-enforced default clamps/locks); explicit values keep their layer label plus a policy constraint | Sets bounds/locks (`min`/`max`, `allowed`/`forced`) and is applied last. |

Rules:

- A later explicit layer wins the base value (`default` < `repo` < `machine`),
  then the org policy is applied last as bounds/locks.
- **Explicit repo/machine values outside org policy bounds/locks fail loud
  naming the setting and the policy constraint — they are never silently
  clamped.** A repo value is validated even if a machine value shadows it, and
  vice versa, so an out-of-policy committed value can never hide.
- **Built-in defaults are enforced by policy**: when no explicit value exists
  and the built-in default falls outside an in-force policy bound/lock, the
  effective value becomes the policy-bounded/locked value with source
  `org-policy` (for example a policy `{"min":7,"max":7}` changes the default
  `attachStaleWindowDays` 30 to 7, source `org-policy`). An org policy may
  therefore force a value different from the built-in default without the
  explicit-override refusal.
- An explicit value that satisfies policy keeps its `repo`/`machine` source and
  shows the policy constraint (`within org policy bounds ...`, `locked to ...`).
- **No environment variable overrides behavior settings.** There is no hidden
  environment override layer. Neither repo nor machine config accepts unknown
  settings; a typo that does nothing is a loud validation error, not ignored
  (the failure mode env-var pointers suffer from). PromptPacket-defined
  render-time **display** environment variables exist for `promptpacket
  review-table` Markdown reasoning-tail truncation
  (`PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR`, `_CEILING`, `_SCALE`,
  `PROMPTPACKET_LIST_REASONING_TAIL_LENGTH`); they are pipeline display knobs,
  not behavior settings, and never enter config resolve, `config`/`doctor`
  inspection or org policy (see
  [review.md](review.md#reasoning-tail-display-truncation-pipeline-environment-variables)).
  Operational/debug environment reads documented elsewhere (for example the
  local `PROMPTPACKET_RULES_FILE` debug rule override and `PROMPTPACKET_VIEW`
  in the copy-and-own example pipelines) are likewise not behavior-setting
  overrides. `PROMPTPACKET_PRE_PUSH_ACTIVE` is retired and ignored (the
  pre-push hook performs no remote writes).
- **Security floor:** built-in redaction is immutable and sits below every
  layer. No repo, machine or org-policy setting can disable or weaken it;
  attempts are refused loudly naming the setting/key (see
  [Security floor and fixed constants](#security-floor-and-fixed-constants)).
- **Validation:** unknown keys, wrong types, bad values and out-of-range
  numbers fail loud at init/config time with the setting/key named, never
  silently ignored. At hook time the same problems warn loudly naming the
  setting and the affected setting falls back to its built-in default (bounded
  by an in-force org policy), never to the rejected value; the commit still
  succeeds (warn-only, commit never blocks).
- Org policy unavailable, stale, digest-mismatched or invalid warns loudly
  `ORG POLICY IS NOT IN FORCE` (value-free reason category) and policy is not
  applied; the effective config shows policy not in force. A malformed
  committed `orgPolicy` pointer fails `init` loudly; at hook/config runtime it
  warns loudly and is not in force.
- **Configured-but-unavailable privacy layers withhold evidence (issue #105).**
  When a committed `orgPolicy` pointer is configured but not in force (missing
  cache, invalid metadata, stale pin, digest mismatch, invalid cached policy or
  malformed pointer) or a required committed repo/org redaction layer cannot be
  loaded/verified, PromptPacket must not write unpolicied evidence: commit hooks
  warn value-free and write no capture entry, trailer or note while the Git
  commit still succeeds and the pending spool is retained; explicit
  `promptpacket capture` and `promptpacket backfill` fail non-zero before
  writing spool/watermark/notes/remote; explicit publication
  (`publish --push`, including `backfill --push`) refuses with failed status and
  recovery without any remote write or local notes reconciliation; `publish`
  preview stays read-only. Optional local `PROMPTPACKET_RULES_FILE` debugging
  rules stay advisory (warning only). Restore connectivity, re-pull policy/rules
  (`promptpacket init`), then use explicit `promptpacket backfill` for commits
  missed while withheld. `init` stays warn-only on fetch failure.

Source labels shown by `promptpacket config`: `default`, `repo`, `machine`,
`org-policy`, plus policy constraint text (`within org policy bounds (min X,
max Y)`, `clamped to org policy minimum/maximum X`, `locked to X by org
policy`, `locked/forced to true|false by org policy`, `org policy required
baseline prepended` / `required org policy criteria baseline`, `within/at org
policy minimum version vX`, `clamped to org policy minimum version vX`).
String/version settings show their values as strings (plain output quotes them
so multi-line criteria text cannot break the line-oriented output); JSON reports
`type` `string` or `version` with a string `value`.

## Canonical settings table

<!-- promptpacket-settings-table:start -->
| Setting | Type | Default | Built-in range | Layer(s) | Effect | Tradeoff |
| --- | --- | --- | --- | --- | --- | --- |
| `attachStaleWindowDays` | integer (days) | 30 | 1..3650 | default, repo, machine, org-policy | Pending entries older than N days are skipped and dropped from attach in both commit hooks (count-only warning). | Smaller values drop older prompts and spool rows sooner; larger values keep delayed or suspended work eligible but retain older pending prompts longer. |
| `hookTimeoutSeconds` | integer (seconds) | 5 | 1..300 | default, repo, machine, org-policy | Hard internal timeout for each commit-msg and post-commit hook run; on timeout the hook warns value-free, stops promptly and exits 0 (the commit succeeds). | Smaller bounds stall less but may skip trailer/note attach on slow machines; larger tolerates slow machines while stalling a commit longer. |
| `reasoningTailLength` | integer (characters) | 2000 | -1..10000 (0 or -1 = whole) | default, repo, machine, org-policy | Capture length of the optional reasoning tail: positive keeps the last N characters of the redacted reasoning text stored in the note (redact-then-truncate at a word boundary; capture bounds the raw reasoning suffix it redacts to keep the commit path fast); 0 or -1 keeps the whole redacted reasoning text untruncated. Rendering truncates the stored tail to display limits at render time; table/list display limits are pipeline environment variables read by review-table, not configuration settings. | The default 2000 stores a longer redacted tail for review and mining while rendering shows only a per-view display slice; shorter tails reduce stored text, review tokens and redaction surface; whole text widens both. |
| `orgRulesFetchTimeoutSeconds` | integer (seconds) | 30 | 1..600 | default, repo, machine, org-policy | Timeout for init's pinned git fetch of the orgRules and orgPolicy sources (local git executable, bounded wait; no network on the commit path). | Shorter fails faster on slow or offline networks; longer tolerates slow networks while delaying init. |
| `visibilityCheckTimeoutSeconds` | integer (seconds) | 5 | 1..300 | default, repo, machine, org-policy | HTTP timeout for init's (and doctor's) best-effort forge visibility check; timeout or error maps to unknown visibility (treated as public). | Shorter fails closed to unknown/public faster; longer waits for slow forge APIs. |
| `localLogRetentionDays` | integer (days) | 30 | 1..3650 | default, repo, machine, org-policy | Local log retention target (~30-day architecture retention decision). No local log store exists yet; capture writes only the redacted per-worktree pending spool and the per-clone uncommitted watermark, so this setting stays reserved, validated and inspectable until a local log store lands. | Shorter local retention limits local exposure; longer keeps local debugging data. |
| `notesRetentionDays` | integer (days) | 0 | 0..36500 (0 = keep forever) | default, repo, machine, org-policy | Reserved retention cut-off for prompt notes; no pruning is implemented in v1; 0 keeps notes forever; positive values are validated/inspectable only until an opt-in prune/archive feature ships. Org policy bounds are keep-forever-aware: 0 is above any finite max cap (delete after no more than N days) and satisfies any min floor (keep at least N days). | Keeping notes forever preserves long-tail coaching/audit history; a positive cut-off would bound notes growth and support privacy-driven retention once an opt-in feature ships, but cleanup carries history-rewrite and stale-clone resurrection risk when it is ever run. |
| `reviewSkill` | boolean | true | true or false | default, repo (top-level reviewSkill), machine (settings), org-policy | Whether init installs or updates the embedded version-stamped skill family (promptpacket-review and the mining skills promptpacket-skill-miner, promptpacket-decision-miner, promptpacket-friction-map and promptpacket-onboarding-tour); the existing reviewSkill boolean/flags govern the whole bundle; init --review-skill and --no-review-skill update the committed repo layer. | Disabling keeps embedded skill files out of the repository; enabling keeps reviewers and mining skills matched to the pinned binary version. |
| `orchestratorPromptCapture` | boolean | false | true or false | default, repo, machine, org-policy | Master opt-in for capturing direct-child orchestrator/subagent prompts. Default false keeps the human-first default (orchestrator prompts stay excluded with count warnings). When true, committed orchestratorCaptureRules (and local per-clone promptpacket.captureOrchestratorSession exact-session rules) select which direct-child sessions are captured as promptOrigin orchestrator; with no rules nothing is captured. Org policy can force/lock it off ({forced:false}/allowed:[false]); built-in redaction and visibility locks are unaffected. | Enabling includes orchestrator-authored prompts in repo history (same visibility and capture-time redaction as human prompts) and can add volume; keeping false preserves human-only logs by default. |
| `reviewCriteria` | string | empty | non-empty string up to 64 KiB (default empty = no configured default) | default, repo, machine, org-policy | Configured default acceptance criteria for the full `promptpacket review-table` output (never --table-only) when no --criteria/--criteria-file is supplied. Org policy can require an additive baseline ({required: ...}) that is always included ahead of repo/machine additions and can never be removed; criteria still come only from external flags/config, never from the prompt log. | A shared default keeps reviews on one bar without copy-pasting; criteria text is free-form and cannot be semantically scored, so org policy can enforce that the baseline is present but not its meaning. |
| `reasoningTailCapture` | boolean | true | true or false | default, repo, machine, org-policy | Whether capture records the optional redacted reasoning tail (length from reasoningTailLength). When false, capture/backfill omit reasoningTail entirely (no reasoning redaction/truncation) and both commit hooks strip any pre-existing spooled reasoningTail before attach/trailer hashing so an org-policy force-off cannot be bypassed. | True keeps the optional reasoning hint for review while widening stored text, review tokens and redaction surface; forcing false reduces privacy exposure and note size but removes that review signal. |
| `minPromptPacketVersion` | version | empty | strict release tag vMAJOR.MINOR.PATCH[-PRERELEASE] (default empty = no minimum) | default, repo, machine, org-policy | Minimum PromptPacket binary version required for this repository. Org policy can set a floor ({min: vX.Y.Z[-pre]}); explicit repo/machine values below the floor fail loud (never clamped), and when effective minPromptPacketVersion is non-empty an older binary, a source build reporting dev, or an unparseable version gets a hard config problem (config/init/capture/backfill/doctor fail loud; hooks warn loudly but still exit 0). Pre-feature binaries reject the unknown policy setting and print ORG POLICY IS NOT IN FORCE. | A floor stops an old binary with weaker redaction from quietly running against policy; source builds report dev and are fail-closed under an explicit minimum, so release builds must be stamped with -ldflags and upgraded deliberately. |
<!-- promptpacket-settings-table:end -->

Notes on settings with deferred or partial wiring:

- **`attachStaleWindowDays`** is wired end to end: commit-msg and post-commit
  load the effective value from local config/policy cache (no network) and
  filter/skip pending entries older than the window; the count-only warning
  prints the configured N-day value. Overridable at repo, machine and org
  policy layers, including policy clamping/locking of the default and loud
  refusal of out-of-policy explicit overrides. `backfill` honours the same
  cutoff by default; `backfill --include-stale` bypasses only the cutoff for
  that one backfill run with a loud value-free warning naming the effective
  N-day value. `--include-stale` is an explicit manual repair override for that
  one backfill run and bypasses the effective `attachStaleWindowDays` cutoff
  even when config layers or an org policy clamp or lock the setting; it is not
  a config override, and normal capture/hooks still enforce the effective
  policy (see [backfill.md](backfill.md)).
- **`hookTimeoutSeconds`** is wired end to end: the hard internal timeout for
  `commit-msg` and `post-commit` comes from the effective setting (built-in
  default 5s); the timeout warning prints the configured value. A timeout
  still warns once, stops promptly and exits 0. One bootstrap
  `git rev-parse --git-common-dir` lookup runs before the effective config is
  known (to locate the per-clone org policy cache); it is bounded by the
  built-in default/test seam timeout, after which the wrapper deducts elapsed
  time and enforces the configured timeout on the remaining hook budget and
  phases. `promptpacket doctor` also bounds its hook-binary version probe
  with the effective value ([doctor.md](doctor.md)). See the hook-timeout
  detail in [transport.md](transport.md#hard-internal-commit-path-timeout).
- **`reasoningTailLength`** semantics: the built-in capture default is
  **2000** characters (storing a longer redacted tail; rendering decides how
  much to display). A positive value keeps the last N characters of the
  redacted reasoning text at capture time (`redact-then-truncate`, D4),
  moving the cut forward to the next word boundary when the last-N-rune window
  would start inside a word (falling back to the exact last-N suffix when there
  is no next word start inside the window — a single long token or only
  trailing whitespace to the end of the text); `0` or `-1` keeps the whole
  reasoning text untruncated; the range stays `-1..10000`, and values below
  `-1` or above `10000` or non-integers are rejected. Absolute/fixed capture
  length remains available by setting a fixed positive value (for example
  `180`); no extra capture mode key exists. It is wired into capture: the
  `commit-msg` hook passes the effective value to the capture mapper, which
  redacts in memory and then keeps the last N runes of the redacted reasoning
  text at a word boundary. Because live sessions can contain megabytes of full
  reasoning, a positive tail length bounds the raw reasoning suffix it redacts
  (`max(2*N+512, 1024)` runes; 4512 runes at the default 2000) to keep the
  commit-path timeout budget; leading reasoning before that suffix could never
  be stored after truncation, and the retained suffix is still redacted before
  truncation (see [capture-evaluation.md](capture-evaluation.md) and
  schema-proposal D4 notes). **Documented residual:** a single secret that
  straddles the raw-suffix cut is redacted only by its suffix portion, and a
  prefix-anchored pattern could miss it if that portion also survives into the
  stored tail; the cut-to-tail margin is at least `N+512` runes for large `N`
  (or `1024-N` for small `N`), so this requires an unusually long secret, and
  the entropy tier still covers high-entropy suffixes. Prompt text is never
  suffix-cut; `0` or `-1` redacts the whole reasoning text with no cut. See
  [schema-proposal.md](schema-proposal.md) §8 and
  [ADR 0004](adr/0004-prompt-log-schema-and-versioning.md).
  **Display truncation** happens at render time in `review-table` Markdown
  only: the stored tail is itself truncated to the last N runes at a word
  boundary for the table view (floor 180 / scale 100% / ceiling 1000 defaults)
  and list view (default 500), and the `--json` report plus `extract` retain
  the full stored tail. Those display limits are pipeline environment variables
  passed to `review-table`, not configuration settings or org-policy keys (see
  [review.md](review.md#reasoning-tail-display-truncation-pipeline-environment-variables)
  and [ADR 0006](adr/0006-advisory-review-model-and-skill-pipeline-split.md)).
- **`orgRulesFetchTimeoutSeconds`** is wired into `init`'s pinned `orgRules`
  and `orgPolicy` `git fetch` (local git executable; timeout from the effective
  value known before the policy fetch, repo/machine override applied). It does
  not apply to hooks: hooks never fetch.
- **`visibilityCheckTimeoutSeconds`** is wired into `init`'s visibility HTTP
  query and context deadline (cached org-policy bounds included when a valid
  cache is present) and into `promptpacket doctor`'s read-only visibility
  check ([doctor.md](doctor.md)).
- **`localLogRetentionDays`** reflects the architecture decision (~30 days
  local logs need not live longer). No local log store exists yet; the setting
  is reserved, validated, overridable and inspectable for a local log store
  when it lands. Capture in this slice writes only the redacted per-worktree
  pending spool and the per-clone uncommitted capture watermark, both governed
  by local git-dir cleanup, not by a local prompt log store.
- **`notesRetentionDays`** is reserved for prompt-notes retention and defaults
  to **0 = keep notes forever**; positive values up to 36500 are a future
  opt-in cut-off. **No pruning, archive or fetch-side implementation ships in
  v1 and positive values do nothing today**: they are validated, overridable
  (repo/machine/org-policy bounds/locks) and inspectable only. Org policy
  bounds are **keep-forever-aware** (see the worked examples in
  [Retention policy bounds](#retention-policy-bounds-notesretentiondays)):
  `max` is a cap (delete after no more than N days) and `min` is a floor (keep
  at least N days); `0` (keep forever) sits above any finite cap and satisfies
  any floor. An explicit repo/machine `0` under a `max` cap fails loud (looser
  than the cap, never clamped); the built-in default `0` under a `max` cap
  tightens to the cap with source `org-policy`, while under a min-only floor it
  stays `default` within the floor (not clamped upward to `min`). Clean
  uninstall's separate explicit `uninstall --delete-notes` local ref deletion
  is not a retention setting/feature (ADR 0010 amendment). The
  document-and-stop / keep-forever decision, the options and the future
  sequencing are recorded in
  [architecture.md](architecture.md#decisions-2026-12-28) and
  [transport.md](transport.md#retention-decision-and-future-options-2026-12-28)
  (measurement in [transport.md](transport.md#note-size-and-growth)).
- **`reviewSkill`** is the existing committed repo config boolean (top-level
  `"reviewSkill"`; default `true`; `init --no-review-skill` records `false`,
  `init --review-skill` records `true`). It governs the whole embedded skill
  bundle (`promptpacket-review` and the mining skills
  `promptpacket-skill-miner`, `promptpacket-decision-miner`,
  `promptpacket-friction-map` and `promptpacket-onboarding-tour`) with no new
  config keys; see
  [skills.md](skills.md). The machine layer sets it under
  `settings.reviewSkill`; org policy can force/lock it via `allowed`/`forced`.
  `init` resolves the desired committed value, refuses flags outside an
  in-force policy naming `reviewSkill`, and only installs/updates the embedded
  skill family when the effective value is true. In repo config `reviewSkill`
  must stay at the top-level field (putting it under `settings` is a loud
  validation error).
- **`orchestratorPromptCapture`** is the master opt-in for direct-child
  orchestrator/subagent prompt capture (ADR 0016; default **false**). Default
  false preserves the human-first behavior (OpenCode child sessions not read;
  orchestrator entries excluded by transport with the existing warning). When
  true **and** at least one matcher rule is configured (committed
  `orchestratorCaptureRules` and/or local per-clone
  `promptpacket.captureOrchestratorSession` values), matching OpenCode
  direct-child prompts are captured as `promptOrigin: "orchestrator"` with the
  existing `conversation.parentId` link; with true and no rules nothing is
  captured. Org policy can force/lock it off (`{"forced":false}`/`{"allowed":
  [false]}`); explicit repo/machine `true` against that policy fails loud at
  init/config and hooks fall back to the safe default false. This is the single
  matcher-list opt-in, not separate feature flags; built-in redaction and
  visibility locks are never weakened.
- **`reviewCriteria`** is the configured default acceptance criteria for the
  **full** `promptpacket review-table` output (layers default, repo, machine,
  org-policy). It applies only when neither `--criteria` nor `--criteria-file`
  is supplied, and is reported with source `config: reviewCriteria (source:
  <layer>)`. Values are strict JSON strings (non-empty, no NUL, at most 64 KiB);
  errors are value-free naming the setting only and never echo criteria text.
  Org policy can set an additive `{"required":"<baseline>"}` baseline
  (`reviewCriteria` is a string kind; see
  [String and version policy rules](#string-and-version-policy-rules)): the
  baseline is always included first, then a newline, then any repo/machine
  additions (identical text after trailing-whitespace comparison is
  deduplicated). With no explicit lower-layer value the effective criteria are
  the baseline with source `org-policy`; explicit additions keep their
  `repo`/`machine` source and carry a policy constraint. Explicit
  `--criteria`/`--criteria-file` replaces the configured default but still has
  an in-force org required baseline prepended, so the baseline can never be
  bypassed. **Adversarial note:** criteria text cannot be semantically scored;
  the enforced invariant is that the org baseline text is present first.
  `--table-only` skips config criteria entirely and keeps its existing
  prompt/model-only behavior and flag conflicts. Criteria still come only from
  external flags/config, never from the prompt log
  ([review.md](review.md), [ADR 0006](adr/0006-advisory-review-model-and-skill-pipeline-split.md)).
- **`reasoningTailCapture`** is a boolean (default **true**) that controls
  whether the optional redacted reasoning tail is stored at all. `reasoningTailLength`
  still controls the tail length when capture is on. When the effective setting
  is false, capture/backfill skip reasoning redaction/truncation and omit
  `reasoningTail` (the optional schema field is simply absent — no schema
  change), and both commit hooks (`commit-msg` and `post-commit`) strip any
  pre-existing `reasoningTail` from pending spool entries during filtering,
  before attach/trailer hashing, so a tail spooled under an earlier config
  cannot bypass an in-force org policy force-off (`{"forced":false}` /
  `{"allowed":[false]}`). Explicit repo/machine `true` against a force-off
  fails loud naming `reasoningTailCapture`; hooks fall back to false.
- **`minPromptPacketVersion`** is a version-kind setting (strict release tag
  `vMAJOR.MINOR.PATCH[-PRERELEASE]`, built-in default empty = no minimum;
  layers default, repo, machine, org-policy). Org policy sets a floor
  `{"min":"vX.Y.Z[-pre]"}`; explicit repo/machine values below the floor fail
  loud naming the setting and the org policy minimum version (never clamped),
  and the empty default clamps to the floor with source `org-policy` (explicit
  equal/higher keeps its layer source plus a constraint). When the effective
  minimum is non-empty, `config.Load` compares the running binary version
  (`version.Version`, overridable by `LoadOptions.BinaryVersion` in tests) and
  appends a hard configuration problem naming `minPromptPacketVersion`, the
  binary version and the required minimum if the binary is older, unparseable,
  or a source build reporting `dev` (**fail-closed dev limitation:** source
  builds never satisfy an explicit minimum; release binaries must be stamped
  with `-ldflags "-X
  github.com/Spoonsk/promptpacket/internal/version.Version=<tag>"`). The
  problem flows through the existing strict surfaces — `config`, `init`,
  `capture`, `backfill`, and `review-table` fail loud (exit 1) and `doctor`'s
  configuration check reports broken — while `commit-msg`/`post-commit` hooks
  include it in their warnings and still exit 0 so commits never block. An
  older pre-feature binary does not know the new policy setting or rule kind:
  it rejects the policy file and prints the loud
  `ORG POLICY IS NOT IN FORCE` banner rather than silently applying policy
  ([ADR 0009](adr/0009-product-versioning-and-release-process.md),
  [ADR 0007](adr/0007-layered-configuration-and-org-policy.md)).

## Orchestrator prompt capture opt-in (ADRs 0016)

Capture defaults to human prompts only. A team can opt in to capturing the
prompts an orchestrator sends directly to its subagents (OpenCode direct child
sessions only — grandchildren are never captured) by committing the
`orchestratorPromptCapture` setting **and** a matcher list; a local per-clone
key mirrors the `promptpacket.excludeConversation` `<source>/<id>` shape (with
stricter safe source/session-id validation) for surgical one-run selection.

```json
{
  "settings": {
    "orchestratorPromptCapture": true
  },
  "orchestratorCaptureRules": [
    { "source": "opencode", "sessionId": "ses_one_run_only" },
    { "source": "opencode", "title": "nightly-orchestrator-*" },
    { "source": "opencode", "agent": "build" },
    { "matchAll": true }
  ]
}
```

- **Setting:** `orchestratorPromptCapture` (boolean, default `false`) resolves
  through default → repo (`settings`) → machine (`settings`) → org-policy. Org
  policy can force/lock it off; repo/machine values outside an in-force policy
  are refused loud and hooks fall back to the default safe `false`. The setting
  alone (or rules alone) captures nothing.
- **Matcher list (`orchestratorCaptureRules`, committed top-level):** an array
  of at most 64 rule objects; each rule must set at least one selector, and all
  fields a rule sets must match (logical AND):
  - `source` — exact source harness id (`opencode`, `copilot`, `claudecode`;
    safe identifier up to 64 chars). A `source`-only rule selects all direct
    children of that harness; with other fields it scopes them.
  - `sessionId` — exact child session id (safe token up to 256 chars).
  - `title` — glob on the child session title; only `*` (any rune sequence,
    including empty) and `?` (one rune) are special and matching is
    case-sensitive. An absent/empty title never matches.
  - `agent` — glob on the responding agent name (OpenCode first non-empty
    assistant `agent`; same glob syntax/case). An absent/empty agent never
    matches.
  - `matchAll` — strict `true` selects every direct child; may only be
    combined with `source`. `false`, wrong types or combining it with
    `sessionId`/`title`/`agent` are rejected.
- **Local per-clone mirror:**

  ```bash
  git config --local --add promptpacket.captureOrchestratorSession opencode/ses_one_run_only
  ```

  Multivalue, never committed; each `<source>/<id>` value adds an exact
  session-id rule for this clone only (same value shape as
  `promptpacket.excludeConversation`, with stricter safe source/session-id
  validation). Malformed/empty values warn loudly naming
  the key only (never echoed) and are ignored; read errors fail open to no local
  rules with a value-free warning. Local rules are inert unless the effective
  `orchestratorPromptCapture` is true and org policy has not forced it off; the
  key is read only when that effective setting is true, so the default inactive
  path performs no extra local config read and emits no malformed-key warning.
  The machine config root accepts only `settings` (no rule list).
- **Strict parsing and diagnostics:** duplicate JSON object keys at any nesting
  level, unknown fields, wrong types, empty rules and invalid values fail loud
  naming `orchestratorCaptureRules` plus the rule index and field only (never
  echoing session ids, titles, agent names or globs). Commit-path hooks warn
  loudly and ignore invalid committed rules; when the setting is true a valid
  local `promptpacket.captureOrchestratorSession` rule can still activate
  capture, otherwise capture stays disabled. `init` and `config` exit 1.
- **Schema, redaction and visibility:** opted-in entries use the existing
  optional `promptOrigin: "orchestrator"` and `conversation.parentId` fields (no
  schema version bump; `conversation.id` stays the child session id); title and
  agent are used in memory only and never stored. Capture-time redaction runs
  exactly as for human prompts before any pending write; never-store-raw, the
  immutable redaction floor, public-repo acknowledgment, local conversation
  exclusions and the stale window are unchanged. Transport includes opted-in
  orchestrator entries in both hooks when the effective matcher is active and
  keeps the existing default exclusion/count warning otherwise; the review table
  shows a conditional Origin column labelling `orchestrator` vs `human` rows.
  Child-session watermarks are per-session: once a child session matches and
  advances, an earlier prompt in that same session that did not match the
  current rule (mixed-agent turns) cannot be re-captured by a later rule.
  Only records with structural child linkage (a child session parent id or
  explicit record parent id) can be opted in; folded subagent records in a
  top-level session stay excluded even with match-all/source rules.
  See [ADR 0016](adr/0016-opt-in-orchestrator-prompt-capture.md),
  [transport.md](transport.md#orchestrator-default-exclusion-vector-8) and
  [review.md](review.md#review-table).

## Harness session discovery and Remote-SSH / dev-container override

Capture reads persisted harness session data at hook time; those session
locations are machine topology, not behavior settings (they are not in the
canonical settings table and do not use environment overrides):

- **OpenCode (`opencode`):** reads the 2.x SQLite database read-only
  (`session_v2`/`session_message`, plus `session_part` when present) at
  `$XDG_DATA_HOME/opencode/opencode.db`, falling back to
  `~/.local/share/opencode/opencode.db` on every OS. OpenCode's own
  `OPENCODE_DB` environment variable (absolute path, relative name, or
  `:memory:`) is honored exactly as OpenCode itself resolves it. The watermark
  and capture never read the `account`/`credential` tables and make no network
  calls.
- **VS Code / GitHub Copilot (`copilotide`):** reads
  `Code/User/workspaceStorage/<id>/chatSessions/*.json|.jsonl` on the host where
  git and the hooks run; the OS default location is
  `%APPDATA%/Code/User/workspaceStorage` on Windows,
  `~/.config/Code/User/workspaceStorage` on Linux and
  `~/Library/Application Support/Code/User/workspaceStorage` on macOS.
- **Copilot CLI / newer VS Code agent-host sessions (`copilot`):** reads the
  Copilot CLI SQLite session store at `~/.copilot/session-store.db`
  (`sessions`, `turns`, `session_files`, `assistant_usage_events`) read-only,
  mapping turns as `copilot` conversations with file evidence, model and
  reasoning effort. When present, the sibling
  `~/.copilot/session-state/<session-id>/events.jsonl` is also read (read-only,
  bounded) for decoded `assistant.message.reasoningText`, grouped by user turn
  and passed through the same redact-then-truncate path for the optional
  `reasoningTail`; `turns.assistant_response` is never used as reasoning and
  opaque/encrypted reasoning is omitted. This is the storage used by VS Code
  1.151 Copilot agent-host sessions. A missing store is not an error (not every
  machine has Copilot CLI sessions); a missing events file just leaves the
  optional tail absent. For Remote-SSH/dev-container mounts or tests, set the
  local per-clone git config key
  `git config --local --add promptpacket.copilotcliUserDataDir <dir>` where
  `<dir>` is the directory containing `session-store.db` (and optionally
  `session-state/`; optional `copilotcli:` prefix). Like
  `copilotideUserDataDir`, this is machine topology config, not a behavior
  setting. Missing/unreadable configured overrides warn loudly as a missing
  log. Historical gaps can be repaired with
  [`promptpacket backfill`](backfill.md).
- **Claude Code (`claudecode`):** reads Claude Code JSONL session transcripts
  directly under the Claude config directory's `projects/` directory
  (`projects/<encoded-project>/<session-id>.jsonl`). The default config
  directory is `~/.claude` (so `~/.claude/projects`), or `$CLAUDE_CONFIG_DIR`
  when that harness-native environment variable is set (matching Claude Code
  itself). Only direct `*.jsonl` children of project directories are read:
  nested `projects/<project>/<session>/subagents/` and `tool-results/` are not
  session prompts, `*.orphaned-*` backup transcripts are skipped, symlinks are
  not followed, each session file is capped at 64 MiB and the scan at 2,000
  files. Human-typed user prompts are captured; tool results, assistant
  records, sidechain/subagent prompts, meta/compaction/warmup-sentinel/
  slash-command and shell-looking `!` records are excluded (near-miss human
  prompts such as "Warmup the cache…" or "!important: …" are kept). Malformed
  JSONL/prompt-bearing transcript structure fails loud value-free (safe
  session label/count only); exclusion-flagged records skip strict
  message/content validation only, while malformed JSON or invalid record
  metadata/flag fields still fail loud. For Remote-SSH/dev-container mounts or tests,
  set the local per-clone git config key
  `git config --local --add promptpacket.claudecodeUserDataDir <dir>` where
  `<dir>` is the Claude config directory containing `projects/` (or a
  `projects` directory; optional `claudecode:` prefix). A missing default
  `~/.claude/projects` is not an error (not every machine uses Claude Code);
  missing/unreadable/empty/UNC configured overrides warn loudly as a missing
  log. Historical gaps can be repaired with [`promptpacket backfill`](backfill.md).
  **Validation note:** the provider is implemented with synthetic fixtures
  only; real-world Claude Code transcript validation needs a volunteer tester
  (see [capture-evaluation.md](capture-evaluation.md) §16).
- **Remote-SSH / dev containers:** when git/hooks run on a remote host or in a
  container, mount the host VS Code user-data directory (the directory whose
  child is `User`, e.g. `<mount>/Code`) and configure the local per-clone git
  config key (multivalue, never committed):

  ```bash
  git config --local --add promptpacket.copilotideUserDataDir copilotide:/mnt/host/Code
  ```

  For Claude Code in the same topology, mount the host `~/.claude` directory and
  set `git config --local --add promptpacket.claudecodeUserDataDir <mount>/.claude`
  (or its `projects` directory).

  The `copilotide:` prefix matching SpecStory's `--user-data-dir` convention is
  optional; a value ending in `workspaceStorage` is also accepted. The hook and
  `promptpacket doctor` resolve `<override>/User/workspaceStorage` and match
  workspace entries by direct path or remote-URI folder basename. A configured
  override that is missing/unreadable, or a remote/container environment where
  no storage is visible and no override is configured, produces a loud
  missing-log warning (capture never silently passes). The same applies to the
  Claude Code override: values may optionally use a `claudecode:` prefix and may
  name the Claude config directory or its `projects` directory. Windows
  UNC/device paths (leading `\\`/`//`, including `\\?\`) are rejected for session,
  workspace and evidence paths before any filesystem access; only local paths
  are accepted. Copilot session-file reads and Claude Code JSONL session reads
  are size-bounded (see fixed constants below)
  so a malformed/oversized file cannot unbounded the commit path. `promptpacket init`
  itself does not write this key; set it per clone inside the container/remote
  checkout.

## Repo and machine config examples

Committed repository config (`.promptpacket.json`; unrelated fields such as
`version`, `ecosystem`, `harnesses`, `publicRepoAcknowledgment`, `orgRules` and
custom forward-compatible fields are preserved):

```json
{
  "reviewSkill": true,
  "settings": {
    "attachStaleWindowDays": 14,
    "hookTimeoutSeconds": 8
  },
  "orgPolicy": {
    "source": "https://github.com/acme/promptpacket-policy.git",
    "path": "policy.json",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
}
```

Per-machine user config (`<UserConfigDir>/promptpacket/config.json`; root
allows only `settings`):

```json
{
  "settings": {
    "attachStaleWindowDays": 7,
    "reasoningTailLength": 0
  }
}
```

Machine values are per-machine and invisible in review — the repo layer and
org policy remain the visible, shared mechanisms; machine config is for local
overrides on top of committed settings. Unknown keys, wrong types, bad values
or out-of-range numbers anywhere in either file fail loud naming the
setting/key.

## Org policy (`orgPolicy` pointer and policy file)

The committed `.promptpacket.json` may carry a top-level optional pointer
modeled on `orgRules`:

```json
{
  "orgPolicy": {
    "source": "https://github.com/acme/promptpacket-policy.git",
    "path": "policy.json",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
}
```

All four fields are required non-empty strings: `source` (http/https/ssh/git/
file URL or local path, or SSH SCP-like `git@host:path`; credentials/userinfo,
query strings/fragments, remote-helper specs and leading `-` rejected),
`path` (clean repository-relative forward-slash file path), `commit` (full
40-character lowercase hex git commit SHA) and `sha256` (`sha256:<64 lowercase
hex>` of the exact policy file bytes). Malformed committed pointer shape/type/
credentials fails `init` loudly naming `orgPolicy` (value-free error; never
echoes credentials or untrusted markers).

The policy file itself is strict JSON (at most 1 MiB, no duplicate object keys
at any level, no unknown keys/settings):

```json
{
  "schemaVersion": "promptpacket-policy/0.1",
  "settings": {
    "attachStaleWindowDays": { "min": 7, "max": 30 },
    "hookTimeoutSeconds": { "min": 1, "max": 10 },
    "reviewSkill": { "forced": false },
    "reasoningTailCapture": { "forced": false },
    "reviewCriteria": { "required": "Every change keeps tests and secret handling intact." },
    "minPromptPacketVersion": { "min": "v0.2.0" }
  }
}
```

- `schemaVersion` is optional; when present it must be
  `promptpacket-policy/0.1`. `settings` is required and must be an object (an
  empty object is a valid no-op policy).
- **Integer settings** use an object with allowed keys `min` and/or `max`
  (integers within the setting's built-in range, `min` must not exceed `max`).
  `min == max` locks the value. There must be at least one of `min`/`max`.
  Examples: `{"min":7,"max":30}` bounds; `{"min":7,"max":7}` locks to 7;
  `{"max":14}` sets an upper bound only. Generic integer settings keep
  arithmetic min/max semantics; `notesRetentionDays` is the one keep-forever
  exception (see the worked examples below).
- **Boolean settings** use either `allowed` (a non-empty array of unique
  booleans: one value locks/forces it, `[true,false]` is unrestricted) or
  `forced` (a boolean). **`{"forced": false}` and `{"allowed": [false]}` are
  equivalent**; specifying both is rejected as ambiguous, as is neither.
  Examples: `{"allowed":[true]}` forces `true`; `{"forced":false}` forces
  `false` (for example `reasoningTailCapture` or `orchestratorPromptCapture`).
- **String settings** (`reviewCriteria`) use `{"required":"<non-empty
  baseline>"}`: a non-empty string up to 64 KiB (same validation as explicit
  string values; wrong type, empty/whitespace-only, NUL or oversize rejected
  value-free naming the setting and allowed key `required`). The baseline is
  additive tighten-only: it is always included first and repo/machine additions
  can never remove it.
- **Version settings** (`minPromptPacketVersion`) use `{"min":"vX.Y.Z[-pre]"}`
  where `min` is a strict release tag accepted by `internal/version` (empty or
  invalid tags and unknown policy keys including `max` are rejected value-free
  naming the setting and allowed key `min`). It is a floor: explicit
  repo/machine values below it fail loud naming the setting and the org policy
  minimum version, never clamped; the built-in empty default clamps to `min`
  with source `org-policy`.
- Unknown setting/key names, unknown policy keys, wrong types, out-of-range
  bounds and attempts to set redaction-floor keys are rejected loudly; the
  policy is not in force (`ORG POLICY IS NOT IN FORCE` with a value-free reason
  category such as `policy file failed validation` / `cached org policy file is
  not valid`). Errors never echo credential values, criteria text or policy
  content.
- Out-of-policy explicit repo/machine values fail loud naming the setting and
  the policy constraint (for example
  `.promptpacket.json: setting "attachStaleWindowDays": value 3 is below the
  org policy minimum 7 (explicit out-of-policy overrides are refused, never
  clamped)`): `init` and `config` fail (exit 1/error); hooks warn loudly naming
  the setting and use the built-in default (bounded by an in-force policy)
  without blocking the commit.

### Retention policy bounds (`notesRetentionDays`)

`notesRetentionDays` is the one keep-forever-aware integer setting: `max` is a
**cap** (delete after no more than N days) and `min` is a **floor** (keep at
least N days); `0` means keep forever, which sits above any finite cap and
satisfies any floor. Explicit repo/machine values outside the bounds fail loud
naming the setting and the policy constraint and are never silently clamped
(hooks fall back to the built-in default and bound it by the same policy):

- **Org cap 180** (`{"max":180}`): repo `90` is tighter and allowed (source
  `repo`, constraint `within org policy maximum 180`); repo `200` or `300` is
  refused (`above the org policy maximum 180`); repo/machine `0` (keep forever)
  is refused loudly (`value 0 (keep forever) is above the org policy maximum
  180 (keep-forever exceeds the org policy maximum cap; ... refused, never
  clamped)`). With no explicit value, the built-in default `0` tightens to the
  cap `180` with source `org-policy` (`clamped to org policy maximum 180`); an
  out-of-policy explicit fallback uses the default and bounds identically.
- **Org floor 30** (`{"min":30}`): repo `7` is refused (`below the org policy
  minimum 30`); repo `90` and explicit `0` (forever keeps at least 30 days)
  are allowed with source `repo` and constraint `within org policy minimum 30`.
  With no explicit value, default `0` satisfies the floor and stays `default`
  with the bounds constraint (it is **not** clamped up to `min`).
- **Lock 30** (`{"min":30,"max":30}`): the default `0` locks to `30` with
  source `org-policy` and constraint `locked to 30 by org policy`; explicit `30`
  is allowed with source `repo` and the same locked constraint; explicit `0`
  or any other value is refused loudly.

### String and version policy rules

- **`reviewCriteria` string rule:** `{"required":"<baseline text>"}`. The
  baseline is additive tighten-only: it is always included first, then a
  newline, then any explicit repo/machine additions (identical text after
  trimming trailing whitespace for comparison is deduplicated; content is
  preserved). With no explicit lower-layer value the effective value is the
  baseline with source `org-policy`; with explicit additions the source stays
  `repo`/`machine` and `policyConstraint` states the org baseline was prepended.
  An explicit `--criteria`/`--criteria-file` in the full `review-table` also
  gets the in-force baseline prepended. String values cannot be semantically
  scored; the enforced invariant is that the baseline text is present.
- **`minPromptPacketVersion` version rule:** `{"min":"vX.Y.Z[-pre]"}`. Explicit
  repo/machine values below the floor fail loud naming the setting and the org
  policy minimum version, never clamped; equal/higher values keep their layer
  source with a policy constraint; the built-in empty default clamps to `min`
  with source `org-policy`. Policy bounds appear in `promptpacket config --json`
  as `policyBounds.required` and `policyBounds.minVersion` respectively. When
  the effective minimum is non-empty the running binary version is gated as
  described under [`minPromptPacketVersion`](#notes-on-settings-with-deferred-or-partial-wiring).

### Fetch, pin and cache behavior

`init` fetches/verifies the pinned policy file with the local `git` executable
and the developer's existing git credentials/SSH/CI `GIT_ASKPASS` (never
embedded in config; `GIT_TERMINAL_PROMPT=0`; bounded by
`orgRulesFetchTimeoutSeconds`; pinned commit must be reachable from a fetched
branch/tag; exact blob bytes at `<commit>:<path>`; sha256 verified; policy
parsed/validated before caching). Only on success does it write atomically
(mode `0o600`, not committed/tracked) under the repository's **common git dir**
so linked worktrees share the cache:

- `<git-common-dir>/promptpacket/org-policy.json`
- `<git-common-dir>/promptpacket/org-policy.meta.json` (meta storing
  `source`, `path`, `commit`, `sha256`)

Other per-clone uncommitted local state under the common git dir is not
configuration and is never committed: `<git-common-dir>/promptpacket/publish-status.json`
(value-free explicit notes publication bookkeeping from `promptpacket publish
--push` / `backfill --push`: per configured remote name/notes ref/status
synced|pending|failed/object ids/attempts/timestamps/value-free last
error/recovery; atomic best-effort write; never prompt text, note bodies,
secrets or remote URLs; documented in [transport.md](transport.md)). No config
setting or environment variable controls the status state path.

If an already-valid cache matches the committed pointer, `init` needs no
fetch (idempotent rerun). `--dry-run` plans the fetch/cache action without
fetching or writing (and cannot validate overrides against an unfetched new
policy; a valid existing cache is still read). On fetch/verify/validation/cache
write failure `init` stays warn-only, removes any stale cache, and prints the
loud `ORG POLICY IS NOT IN FORCE` banner with a value-free reason category
(including a fixed `could not write org policy cache (filesystem error; ...)`
category; raw OS/path error text and credentials are never printed). The policy
source may be the same private org repository as `orgRules` at a different
`path`.

Hooks and the `config` command never fetch: they read the per-clone cache
only, verify meta matches the committed pointer and the sha256 digest, parse
the policy, and warn loudly `ORG POLICY IS NOT IN FORCE` every invocation when
the cache is missing, stale, digest-mismatched or invalid. If the committed
`.promptpacket.json` itself cannot be read or parsed as JSON, that config
problem is reported loudly and value-free instead (`config`/`init` fail naming
`.promptpacket.json`; hooks warn and withhold evidence, with unrelated settings
using safe defaults); policy is not applied in that case. A malformed committed
`orgPolicy` pointer emits the `ORG POLICY IS NOT IN FORCE` pointer banner above
(init fails loud; hooks warn value-free). Configured policy or required
repo/org redaction layers not in force withhold prompt evidence instead of
writing under a skipped policy: hooks warn and write no capture entry, trailer
or note (pending spool retained; commit succeeds), explicit
`capture`/`backfill` fail non-zero before writing, and `publish --push` refuses
with failed status/recovery and no remote write or local notes reconciliation;
`publish` preview remains read-only. Restore connectivity and re-pull
policy/rules with `promptpacket init`, then use explicit `promptpacket backfill`
for missed commits. No network call happens on the commit path (the
source-level AST audit and GIT_TRACE runtime proof cover the closure, including
the new policy cache reader).

## `promptpacket config` — effective-config inspection

```bash
promptpacket config          # plain-language value + source + policy constraint
promptpacket config --json   # machine-readable report
```

Shows every documented setting's effective value and source layer (`default`,
`repo`, `machine`, `org-policy`) plus policy constraint/lock status (including
the opt-in `orchestratorPromptCapture` setting, the string `reviewCriteria`
default / additive org baseline and the version `minPromptPacketVersion`
floor), org policy
configured/in-force state and reason when not in force, the repo and machine
config paths (present/not present), the org policy cache and metadata paths
whenever an `orgPolicy` pointer is configured (plain output lists both paths in
the in-force and not-in-force states; JSON always includes `cachePath` and
`metaPath` when configured), and the immutable built-in redaction floor note.
It never prints prompt text, secrets
or org credentials. Invalid settings/keys/policy conflicts fail loud naming the
setting/key (exit 1); an unavailable/stale/invalid org policy warns loudly
`ORG POLICY IS NOT IN FORCE` on stderr and still prints the effective config
with policy not in force (exit 0). Unknown flags/arguments exit 2; outside a
git work tree exits 1. `init` and hooks use the same effective-config loader
(shared with diagnostics such as `promptpacket doctor`; see
[doctor.md](doctor.md)).

JSON shape (`promptpacket-config/0.1`): `schemaVersion`,
`repoConfigPath`, `repoConfigPresent`, `machineConfigPath`,
`machineConfigPresent`, `settings` (array of `{key, type, value, source,
policyConstraint?, policyLocked?, policyBounds?}`; `type` is `int`, `bool`,
`string` or `version`; `policyBounds` carries `min`/`max`/`allowed`/`locked`
plus `required` for a string baseline and `minVersion` for a version floor),
`orgPolicy` (`configured`, `inForce`, `reason?`, `pointer?`, `cachePath?`,
`metaPath?`), `redactionFloor` (`immutable: true`, `note`).

## Configuration surfaces that are not behavior settings

| Surface | Value | Effect |
| --- | --- | --- |
| `.promptpacket-rules.json` | committed declarative redaction rules file | Additive repo redaction rules; built-ins still run and win overlaps. Validated strictly by `init`; invalid warns loudly in hooks. See [redaction-rules.md](redaction-rules.md). |
| `orgRules` pointer | `{source,path,commit,sha256}` in `.promptpacket.json` | Additive org redaction rules fetched/verified by `init` into the common git dir cache; not a behavior setting, can only add rules. See [redaction-rules.md](redaction-rules.md). |
| `orgPolicy` pointer | `{source,path,commit,sha256}` in `.promptpacket.json` | Behavior setting bounds/locks fetched/verified by `init` into the common git dir cache (above). |
| `orchestratorCaptureRules` | committed top-level array in `.promptpacket.json` | Opt-in matcher rules for direct-child orchestrator capture (ADR 0016: `source`, `sessionId`, `title`/`agent` globs or `matchAll`, strict JSON/value-free errors; inert unless `settings.orchestratorPromptCapture` is true). Not a behavior setting. See [Orchestrator prompt capture opt-in](#orchestrator-prompt-capture-opt-in-adrs-0016). |
| `publicRepoAcknowledgment` | committed object in `.promptpacket.json` | Typed acknowledgment for public/unknown-visibility repos; required by `init`'s public-repository lock; not a behavior setting. See [init-design.md](init-design.md). |
| `reviewSkill` | committed top-level boolean in `.promptpacket.json` | The repo-layer value of the `reviewSkill` behavior setting (above). |
| `git config --local promptpacket.excludeConversation <source>/<id>` | local per-clone multivalue git config | Transport privacy exclusion: skips/drops matching pending conversations; local only, not committable, every clone must set it. Malformed values warn naming the key and are ignored. See [transport.md](transport.md#local-per-clone-conversation-exclusion-vector-2). |
| `PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR` / `PROMPTPACKET_TABLE_REASONING_TAIL_CEILING` / `PROMPTPACKET_TABLE_REASONING_TAIL_SCALE` / `PROMPTPACKET_LIST_REASONING_TAIL_LENGTH` | render-time pipeline environment variables read by `promptpacket review-table` | Optional Markdown reasoning-tail display limits (defaults 180 / 1000 / 100% / 500; strict parsing fails loud exit 2 naming the variable and range). They are not behavior settings, not repo/machine config and not org-policy keys; `--json` reports and `extract` keep the full stored tail. See [review.md](review.md#reasoning-tail-display-truncation-pipeline-environment-variables). |
| `git config --local promptpacket.captureOrchestratorSession <source>/<id>` | local per-clone multivalue git config | Local exact-session opt-in matcher rule for direct-child orchestrator capture (ADR 0016), mirroring `excludeConversation`'s `<source>/<id>` shape; local only, not committable, additive to committed `orchestratorCaptureRules` and inert unless `orchestratorPromptCapture` resolves true. Malformed/empty values warn loudly naming the key only and are ignored. |
| `PROMPTPACKET_RULES_FILE` env | local file path | Local debugging-only additive redaction rules layer; per-machine/invisible, never load-bearing, cannot disable built-ins/repo/org rules; invalid path warns loudly. Not a behavior setting and not an override layer for settings. |
| `git config --local promptpacket.copilotcliUserDataDir <dir>` | local per-clone path(s) | Optional location of the Copilot CLI session store directory containing `session-store.db` and its sibling `session-state/` events (optional `copilotcli:` prefix) for Remote-SSH/dev-container mounts or tests; local only, not committable. Missing configured path warns loudly as a missing log. |
| `git config --local promptpacket.copilotideUserDataDir <dir>` | local per-clone path(s) | Optional VS Code user-data directory (parent of `User`, or a `workspaceStorage` path) for the legacy `workspaceStorage/chatSessions` Copilot source; optional `copilotide:` prefix; local only, not committable. |
| `git config --local promptpacket.claudecodeUserDataDir <dir>` | local per-clone path(s) | Optional Claude Code config directory (containing `projects/`) or `projects` directory for `~/.claude/projects` JSONL capture; optional `claudecode:` prefix; local only, not committable. Missing/unreadable/empty/UNC values warn loudly as a missing log. |
| `PROMPTPACKET_PRE_PUSH_ACTIVE` env | retired (ignored) | Former recursion guard for the old implicit pre-push notes push. The pre-push hook now performs no network call and no remote writes, so this variable has no effect and is harmless if set; not a behavior setting. Notes publication is explicit via `promptpacket publish --push` (preview by default) or `backfill --push`. |
| `GITHUB_TOKEN` / `GH_TOKEN`, `AZURE_DEVOPS_EXT_PAT` / `AZURE_DEVOPS_PAT` | optional env tokens | Optional read tokens for `init`'s visibility check only; never sent prompt data and never embedded in config. |

## Validation and error behavior

| Situation | `init` / `config` / strict loader | Commit-path hooks (`commit-msg` / `post-commit`) |
| --- | --- | --- |
| Unknown setting key or unknown policy key/setting | Fail loud naming the key/setting, before applying changes; exit 1 | Warn loudly naming the key/setting; affected setting falls back to built-in default (policy-bounded); commit succeeds |
| Wrong type / non-integer / non-string / bad boolean / invalid version tag / empty or NUL or oversized string | Fail loud naming the setting; exit 1 | Warn loudly naming the setting; affected setting falls back to default; commit succeeds |
| Out-of-range number (outside built-in range) | Fail loud naming the setting and allowed range; exit 1 | Warn loudly naming the setting; falls back to default; commit succeeds |
| Explicit repo/machine value outside org policy bounds/lock (including `notesRetentionDays` keep-forever `0` above a `max` cap, or a `minPromptPacketVersion` below the version floor) | Fail loud naming the setting and policy constraint; never clamped; exit 1 | Warn loudly naming the setting and policy constraint; value refused, falls back to built-in default bounded by the in-force policy; commit succeeds |
| Built-in default outside policy bounds/lock (no explicit value, including `notesRetentionDays` default `0` under a `max` cap tightening to the cap and empty `minPromptPacketVersion` clamping to `min`) | Policy enforces bounds/lock; effective value from `org-policy` (source `org-policy`); not an error | Same; source `org-policy`; commit succeeds |
| Running binary older than effective `minPromptPacketVersion` (or source build reporting `dev`, or unparseable binary version) | Hard configuration problem naming setting, binary version and required minimum; `config`/`init`/`capture`/`backfill` fail exit 1, `review-table` full output fails exit 1, `doctor` configuration check reports broken | Warn loudly (HookWarnings) naming setting, binary version and required minimum; commit still succeeds (warn-only, exit 0) |
| Redaction-floor setting attempt (any layer) | Fail loud: built-in redaction is immutable; exit 1 | Warn loudly: built-in redaction is immutable; built-in redaction still runs; commit succeeds |
| Malformed committed `orgPolicy` pointer | `init` fails loud; `config` error naming `orgPolicy`; `capture`/`backfill` fail loud; exit 1 | Warn loudly `ORG POLICY IS NOT IN FORCE` (malformed pointer); policy not in force; hook evidence withheld (no capture entry, trailer or note; pending spool retained); commit succeeds |
| Org policy cache missing / stale / digest mismatch / invalid policy | Warn loudly `ORG POLICY IS NOT IN FORCE` (value-free reason category); config output shows not in force; `init` fetches/verifies (warn-only on failure); `capture`/`backfill` fail exit 1; `publish --push` refuses failed status/recovery with no remote write; preview read-only | Warn loudly `ORG POLICY IS NOT IN FORCE` every hook run; policy not in force; hook evidence withheld (no capture entry, trailer or note; pending spool retained); no fetch; commit succeeds |
| Unknown top-level `.promptpacket.json` field | Preserved for forward compatibility (documented pin fields/custom fields); a documented setting misplaced at top level fails loud naming the setting | Preserved; misplaced setting warns loudly naming it; commit succeeds |
| Duplicate JSON object keys / malformed JSON | Fail loud (value-free decoder error); exit 1 | Warn loudly; config unusable → unrelated settings use safe defaults, and hooks withhold prompt evidence (no capture entry/trailer/note; pending spool retained; commit succeeds) while the committed config is unreadable/malformed |
| Invalid `orchestratorCaptureRules` (unknown field, empty rule, wrong type, invalid `matchAll`, duplicate key, bounds) | Fail loud naming `orchestratorCaptureRules`, rule index and field only (value-free); exit 1 | Warn loudly value-free; invalid committed rules ignored (a valid local `promptpacket.captureOrchestratorSession` rule can still activate capture when the setting is true; otherwise disabled), safe fallback; commit succeeds |
| Org policy file > 1 MiB, bounds outside built-in range, `min > max`, both `allowed` and `forced`, empty `allowed`, invalid string/version policy rule (wrong type/empty/NUL/oversize `required`; invalid or empty `min` version, unknown `max`) | Policy rejected (`ORG POLICY IS NOT IN FORCE` with value-free reason); init warn-only on fetch; `config`/hooks show not in force; `capture`/`backfill` fail exit 1; `publish --push` refuses with no remote write | Warn loudly `ORG POLICY IS NOT IN FORCE`; hook evidence withheld (pending spool retained); commit succeeds |

Safe fallback for hooks is per affected setting: the rejected explicit value is
never used, the built-in default applies (and is bounded/forced by an in-force
org policy when present), warnings are value-free naming the setting/key/policy
constraint (never prompt text, secrets, model text or raw untrusted values), and
the commit always succeeds. `commit-msg` and `post-commit` load the same
effective config from local files and the shared per-clone cache so the
trailer hash still matches the note body when settings conflict (both fall back
identically).

## Security floor and fixed constants

**Built-in redaction is an immutable floor.** No configuration layer — built-in
default, repo `.promptpacket.json` settings, machine config, org policy, or
the local `PROMPTPACKET_RULES_FILE` debug override — can disable, bypass,
reorder, lower or weaken built-in redaction. Custom rules (repo/org/local) are
additive only; built-in matches always run and win overlaps; entropy/context/
known-format rules have no configuration switches. Attempts to configure
redaction-floor keys (for example `redaction`, `builtInRedaction`,
`disableBuiltInRedaction`, any key containing `redact`) are refused loudly at
every layer naming the setting/key (`built-in redaction is an immutable
security floor; no configuration layer can disable or weaken it`). Tests prove
refusal loudly across repo config, machine config and org policy while built-in
redaction remains active on the same commit path.

Fixed non-configurable constants (not behavior settings) audited from the code:

| Constant / area | Value | Location | Reason / status |
| --- | --- | --- | --- |
| Built-in redaction rules/patterns and tier priorities | fixed rule set in `internal/redaction` (`known.go`, `context.go`, `entropy.go`) | `internal/redaction` | Security invariant: custom rules are additive only and built-ins always run/win overlaps; no pattern/threshold/keyword table is configurable. |
| Opaque token regex length / minimum opaque length | `{16,}` / `opaqueMinLen = 16` | `internal/redaction/entropy.go` | Security invariant: entropy tier floor; recall-over-precision corpus calibrated. Never configurable. |
| Entropy thresholds | `opaqueMinEntropyWithDigit = 3.5`, `opaqueMinEntropyNoDigit = 4.2` | `internal/redaction/entropy.go` | Security invariant: over-redaction preferred; lowering weakens redaction. Never configurable. |
| Minimum distinct characters | `opaqueMinDistinctChars = 8` | `internal/redaction/entropy.go` | Security invariant: entropy tier gate. Never configurable. |
| Redaction fixpoint passes | `maxRedactionPasses = 8` | `internal/redaction/redact.go` | Security invariant/idempotence bound; cannot reduce convergence. Never configurable. |
| Custom rules file limit | `MaxRulesFileBytes = 1 MiB` | `internal/redaction/rules.go` | Structural bound on committed/org/cache input parsing; not behavior tuning. |
| Custom rule count / id / pattern limits | `MaxCustomRules = 512`, `MaxRuleIDLength = 128`, `MaxRulePatternLength = 4096` | `internal/redaction/rules.go` | Structural validation bounds; additive rules never weaken built-ins. |
| Rule validation probes | fixed synthetic probe set (5 strings) | `internal/redaction/rules.go` | Deterministic match-everything rejection / match-nothing advisory; no configurable probes. |
| Strict JSON nesting depth | `maxDepth = 128` | `internal/strictjson/strictjson.go` | Bounded parser recursion safety for config/rules/meta documents; structural, not behavior tuning. |
| Org policy file size cap | `MaxPolicyFileBytes = 1 MiB`; string/version setting and `required` baseline cap `MaxStringSettingBytes = 64 KiB` | `internal/config/defs.go` | Structural input bounds matching the rules file cap; policy content is declarative settings only. |
| Review-table short conversation identifier truncation | `maxRunes = 12` | `internal/reviewtable/reviewtable.go` | Fixed review-table presentation contract (short conversation id column), not a behavior/time setting; full ids remain in the note. |
| Reflog timestamp resolution | 1 second (Git reflog format) | `internal/transport/branch.go` | Inherent Git reflog one-second timestamp granularity; attribution is conservative and resolves same-second ambiguity to explicit `unknown` (no configurable clock). |
| Warning token/list bounds | `maxTokenRunes = 128`, `maxListed = 10` | `internal/transport/filters.go` | Value-free warning output bound; formatting safety, not behavior. |
| Capture reasoning raw suffix bound (positive tail) | `max(2*reasoningTailLength+512, 1024)` runes (4512 at the default 2000) | `internal/capture/mapper.go` | Bounds commit-path redaction work on megabyte-scale full reasoning; stored `reasoningTail` remains redacted-then-truncated at a word boundary and never stores raw reasoning. Residual: a very long secret straddling the raw-suffix cut could evade a prefix-anchored rule in the retained tail (margin ≥ `N+512` runes for large `N`); see the `reasoningTailLength` note above. |
| Orchestrator matcher bounds | `MaxRules = 64`, `MaxPatternLen = 256`, `MaxSourceLen = 64`, `MaxSessionIDLen = 256` | `internal/orchestrator/matcher.go` | Structural bounds on committed/local matcher rules and value-free parsing; globs only `*`/`?`, case-sensitive; not behavior tuning (ADR 0016). |
| Capture local read bounds | Copilot session file 32 MiB; Copilot CLI `session-state` events file 64 MiB; Claude Code session JSONL file 64 MiB and 2,000-file scan cap (doctor header metadata 256 KiB); `workspace.json` 1 MiB; `.code-workspace` 4 MiB; pending spool 32 MiB; watermark 16 MiB; SQLite busy timeout 1s | `internal/capture/copilot_format.go`, `internal/capture/copilot_events.go`, `internal/capture/claudecode.go`, `internal/capture/copilot_workspace.go`, `internal/capture/pending.go`, `internal/capture/watermark.go`, `internal/capture/opencode.go` | Bounds commit-path local reads/SQLite waits; oversized files are skipped with value-free warnings where applicable (oversized/absent Copilot CLI events omit only the optional reasoning tail). Not behavior tuning. |
| Capture path locality and symlink rejection | Windows UNC/device namespace paths rejected (`\\...`, `//...`, `\\?\...`, `\\.\...`); Claude Code symlinked project/session entries are skipped | `internal/capture/provider_util.go`, `internal/capture/path.go`, `internal/capture/claudecode.go` | Prevents filesystem access to network shares/devices on the commit path and symlink escapes outside a projects root; local drive paths only. |
| Capture pending/watermark durability | temp file + fsync + atomic rename | `internal/capture/watermark.go`, `internal/capture/capture.go` | Durability ordering: when new entries are written the pending spool write completes before the per-clone watermark advances; a zero-entry sync persists only changed provider cursor/identity state with no pending write (ADR 0005 2026-12-29 amendment), and unchanged state leaves the watermark byte-identical. |
| Git child pipe wait guards | `commandWaitDelay = 250ms`, `orgFetchWaitDelay = 2s` | `internal/gitutil/git.go`, `internal/rulelayers/org.go` | Bounded `WaitDelay` after a cancelled/killed git child so inherited pipes cannot hang; cleanup safety after the configurable hook/fetch timeout fires. |
| Org fetch pin syntax / integrity | full 40-char lowercase commit SHA, `sha256:<64 hex>`, strict pointer fields | `internal/rulelayers/org.go` | Pin integrity and credential-free config; fixed security format. |
| Visibility API response limit | 1 MiB (`io.LimitReader`) | `internal/setup/visibility.go` | Bounded HTTP response memory; timeout is the configurable `visibilityCheckTimeoutSeconds` setting. |
| Notes retention | keep notes forever by default; no pruning shipped; separate explicit local ref deletion only via `uninstall --delete-notes` (not retention/prune) | `docs/transport.md` (note size and growth / retention decision), `docs/architecture.md` (retention decision), ADR 0010 amendment | `notesRetentionDays` is a reserved documented setting (default 0 = keep forever, range 0..36500); no automatic or opt-in retention cleanup, archive or fetch-side implementation ships in v1, so no fixed retention constant applies (see [Retention decision and future options](transport.md#retention-decision-and-future-options-2026-12-28)). Clean uninstall's `--delete-notes` is an explicit local `refs/notes/promptpacket` ref deletion opt-in with resurrection/other-clone caveats, not a retention feature. |

All time-bound or behavior-changing numbers found in the audit are now
documented settings with defaults in the table above: stale attach window
(`attachStaleWindowDays`, was the 30-day constant in
`internal/transport/filters.go`), commit-path hook timeout (`hookTimeoutSeconds`,
was `DefaultHookTimeout` 5s), reasoning tail (`reasoningTailLength`, was ~180, capture default now 2000),
org fetch timeout (`orgRulesFetchTimeoutSeconds`, was 30s in
`internal/rulelayers/org.go`), visibility check timeout
(`visibilityCheckTimeoutSeconds`, was 5s in `internal/setup/visibility.go`),
local log retention (`localLogRetentionDays`, ~30d architecture decision),
notes retention (`notesRetentionDays`, reserved, default 0 keep-forever) and
`reviewSkill` (existing repo config default true). Transport pollution guard
constants beyond the stale window (orchestrator default exclusion, future-skew
warning, dedupe order) are fixed documented behavior from #26, not time-bound
metrics; capture carries the fixed documented reasoning-suffix/rehydration
bounds in the fixed-constants table above, not hidden tunable constants.
