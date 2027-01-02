# `doctor` — diagnosing why no prompt log was attached

*Status: implemented (issue #29; capture checks implemented in issue #50;
uninstalled clean-state verification implemented in issue #64).
Doctor diagnoses every link in the existing chain: git hooks, per-clone
git-notes configuration, prompt capture (harness session locations, recent
sessions, watermark state, overrides and pending spool), redaction layers,
configuration, the last commit and the public-repository acknowledgment.
A cleanly uninstalled (or never-initialized) repository is reported honestly
as healthy/uninstalled rather than as broken; see
[Uninstalled clean state](#uninstalled-clean-state).
Related: [architecture.md](architecture.md), [transport.md](transport.md),
[configuration.md](configuration.md), [redaction-rules.md](redaction-rules.md),
[init-design.md](init-design.md). Recorded in
[ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md).*

A missing prompt log is a finding. When a commit or PR has no prompt log, the
engineer needs to know *why*: the installer, the hooks, the notes configuration,
missing harness session visibility, a stale/ahead capture watermark, the
pending spool or a rewrite skip. `promptpacket doctor` checks each link,
names the broken one in plain language, and names the fix.

## Usage

```bash
promptpacket doctor          # read-only plain-language diagnosis
promptpacket doctor --json   # machine-readable report for scripting
promptpacket doctor --fix    # apply safe, reversible repairs (each announced)
```

Read-only is the default: `doctor` writes no files, git config, hooks, notes,
org caches or public-repo acknowledgment. `--fix` applies **only** safe,
reversible repairs:

- reinstall or repair the managed `commit-msg`, `post-commit` and `pre-push`
  hook shims (existing user hooks are preserved as `<hook>.pre-promptpacket`
  and chained from the managed shim; the `pre-push` shim is an offline safe
  no-op with no remote writes);
- rewire per-clone git notes configuration (`remote.<remote>.fetch` canonical
  forced notes refspec, `notes.rewriteRef refs/notes/promptpacket`,
  `notes.rewriteMode concatenate`).

Each applied repair is announced and numbered; running `--fix` again is
idempotent and reports that no repairs were needed (or that none are
auto-fixable when issues remain). The repair steps never use the network and
never fetch org rules or org policy (the read-only visibility check described
below still runs during diagnosis); `--fix` never writes committed config,
org caches, embedded skill files, public-repo acknowledgment or visibility
state,
and never changes prompt data, the pending spool, notes or history. Repairs
outside that safe set are named in the fix text but not applied (for example
invalid committed configuration, org rules/policy cache refresh, an invalid
pending spool, a missing public-repo acknowledgment, or a missing note/trailer
on an existing commit).

## Exit codes

Exit codes are distinct for scripting, and CLI usage errors keep exit code 2:

| Code | Meaning | Examples |
| --- | --- | --- |
| `0` | **healthy** — no warnings and no broken checks | all links configured, last commit note/trailer consistent, capture locations/watermark/pending spool healthy; also a cleanly uninstalled / never-initialized repository (no managed hooks/notes wiring/config fields/skill; see [Uninstalled clean state](#uninstalled-clean-state)) |
| `1` | **degraded** — warning-only issues | org rules or org policy configured but not in force, local debug override invalid, stale-only pending spool, a stale/invalid/ahead capture watermark, a configured Remote-SSH/dev-container user-data override that is missing or matches no workspace (missing log), an unreadable/unsupported OpenCode database, no log attached with no broken configuration, no git remote, private repo acknowledgment mismatch |
| `2` | **usage error** | unknown flag or unexpected argument (unchanged CLI usage convention) |
| `3` | **broken** — a link prevents log attach or committed config is invalid | missing/foreign hooks, dead hook binary path, missing/conflicting notes refspec or rewrite config, invalid committed config/policy conflict, missing/mismatched public-repo acknowledgment on a public/unknown repo, invalid pending spool, malformed note, note/trailer mismatch, not inside a git work tree |

Statuses reported per check are `ok`, `warn`, `broken` and `deferred`
(`deferred` remains in the report schema for future checks; capture has no
deferred checks left). The overall `status` is `healthy`, `degraded` or
`broken`.

## Checks

Each check has a plain-language summary and fix, and lists value-free details.
The default output names the broken link and the fix rather than internal
handler or stage names.

| Check id | What it checks | Broken/degraded examples and named fixes |
| --- | --- | --- |
| `hooks` | `commit-msg`, `post-commit` and `pre-push` are managed shims, respect `core.hooksPath`; preserved pre-existing hooks are intact and chained; the binary path stamped in each shim exists, runs and reports a version. The pre-push shim is an offline safe no-op (no network, no remote writes; notes publication is explicit via `promptpacket publish --push`) kept for hook-chaining/legacy compatibility | missing hook, non-managed/foreign hook, sentinel-prefixed but non-structurally-managed hook (diagnosed as promptpacket-related/unrecognized, consistent with uninstall's warning), dead hook binary path, damaged chain loop, non-executable shim or preserved hook. Fix: reinstall managed hooks with `promptpacket doctor --fix` or `promptpacket init` (existing user hooks preserved and chained). In the uninstalled clean state, absent hooks or restored user hooks are reported `ok` with "not installed"/user-hook details, no fix and no auto-repair plan. |
| `git-notes-config` | per-clone notes wiring: remote fetch refspec `+refs/notes/promptpacket:refs/notes/promptpacket`, `notes.rewriteRef` includes `refs/notes/promptpacket`, `notes.rewriteMode` is `concatenate` | missing/conflicting/duplicated fetch refspec (the fresh-clone failure mode), missing rewriteRef, wrong rewriteMode, no remote. Fix: `promptpacket doctor --fix` rewires the local config safely (preserving other refspecs) or `promptpacket init`; adding a remote is manual. In the uninstalled clean state, absent notes wiring is reported `ok` with "not wired"/uninstalled details (including no-remote), no fix and no auto-repair plan. |
| `capture` | live hook-time capture diagnostics: normalized provider details for harness session locations (OpenCode SQLite path, VS Code `workspaceStorage` roots/overrides, the Copilot CLI session store `~/.copilot/session-store.db` with `promptpacket.copilotcliUserDataDir` overrides, and Claude Code `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR`) directories with `promptpacket.claudecodeUserDataDir` overrides and metadata-only visible/recent session counts), recent sessions visible (24h window), per-clone capture watermark state sane / stale / ahead / invalid, configured overrides, effective `attachStaleWindowDays` and pending spool validity/count without prompt content | invalid/unreadable spool or invalid entries (broken; fix or remove the spool, doctor --fix never changes prompt data); all pending entries older than the stale window (warning with the configured N-day value, staleness cutoff excluding everything); invalid/stale/ahead/missing-timestamp capture watermark (warning; fix names the watermark file reset/repair or new commit); empty/malformed or UNC/device `promptpacket.copilotideUserDataDir`, `promptpacket.copilotcliUserDataDir` or `promptpacket.claudecodeUserDataDir` overrides, unsupported/unreadable Copilot CLI session-store schema, or missing override/no matched workspace in Remote-SSH/dev-container (warning, missing log; real fix names the config key); Claude Code watermark cursor referencing a missing/shrunken session file (ahead reason); in-memory `OPENCODE_DB=:memory:` (warning with in-memory detail; real fix names OPENCODE_DB); unreadable/unsupported OpenCode database or missing configured `OPENCODE_DB` path (warning, missing log; fix names OpenCode 2.0.14+ / path). With no watermark yet and finite/absent/readable harness locations the check is `ok`; the healthy summary says no local harness session locations were found when all providers are absent rather than claiming locations are readable. |
| `redaction` | built-in rules active (synthetic self-check); committed repo rules valid or loud `REPO REDACTION RULES ARE NOT IN FORCE`; org rules cache in force or loud `ORG REDACTION RULES ARE NOT IN FORCE` with value-free reason; local `PROMPTPACKET_RULES_FILE` debug override noted | invalid repo rules (broken; fix or remove `.promptpacket-rules.json`, validate with `rules test`), malformed orgRules pointer or unreadable committed config (broken), org rules configured but cache missing/stale/digest-mismatched/invalid (degraded with the loud banner; `promptpacket init` fetches/pins, doctor --fix does not use the network), invalid local debug override (degraded). Advisory match-nothing rules warn. While a required repo/org layer is not in force, hooks withhold prompt capture/attachment (commit succeeds, pending spool retained) and explicit capture/backfill/publication refuse (issue #105); optional local debug rules stay advisory. |
| `configuration` | effective settings from #28 with value and source layer (`default`, `repo`, `machine`, `org-policy`), config paths presence, org policy configured/in-force state and reason, problems naming the setting/key, warnings | unknown keys, wrong types, out-of-range values, out-of-policy explicit overrides/policy conflicts (broken naming the setting and policy constraint; fix the config file - doctor --fix never edits config); org policy cache missing/stale/invalid (degraded with `ORG POLICY IS NOT IN FORCE`; `promptpacket init` fetches/pins). While configured policy is not in force, hooks withhold prompt capture/attachment (commit succeeds, pending spool retained) and explicit capture/backfill/publication refuse (issue #105); preview stays read-only. |
| `last-commit` | whether HEAD has a prompt log note, whether the `PromptPacket-*` trailer is present and its hash matches the note body, pending spool state; plain explanation of likely causes when no log is attached | note without trailer or trailer without note (broken; likely commit-msg/post-commit hook gap or rewrite/copy; fix hooks with `doctor --fix`/`init`), malformed note (broken), hash mismatch or empty note (warning), no note and no trailer with pending entries (broken), merge/cherry-pick/revert/rebase skip explained (warning, pending entries stay for next ordinary commit), no note/trailer with no pending entries and healthy hooks/config explained as no new visible human prompts / missing visibility (warning, points at the capture check and the Remote-SSH/dev-container override). In the uninstalled clean state, a HEAD with no note and no trailer (including unborn HEAD) is `ok` with an uninstalled/expected summary and no fix; existing consistent notes/trailers remain `ok`. Doctor never rewrites history or prints note content. |
| `visibility-acknowledgment` | best-effort visibility detection for the selected remote and comparison with committed `publicRepoAcknowledgment` | public/unknown visibility without a valid acknowledgment or with a mismatched repository name (broken; fix `promptpacket init --accept-public-repo <name>`); malformed acknowledgment (broken); detectable private repository with no acknowledgment (ok) or mismatch (warning). In the uninstalled clean state (no ack present), no public-repo acknowledgment is required and the check is `ok` with an uninstalled summary (including spent visibility query details); never writes an acknowledgment. |

### Uninstalled clean state

When a repository has been cleanly uninstalled with `promptpacket uninstall`
(or was never initialized), doctor detects that state conservatively and
reports it honestly instead of treating absent init pieces as broken or
nagging a reinstall. The detection is **all of** these signals absent:

- no structurally managed `commit-msg`/`post-commit`/`pre-push` hook shim and
  no preserved `<hook>.pre-promptpacket*` backup. Restored pre-existing user
  hooks or other foreign hooks do not count, but a hook that contains the
  managed sentinel prefix yet is not structurally recognized (for example a
  hand-edited shim or changed shebang) **is** treated as an installed-artifact
  signal (not clean) and diagnosed as promptpacket-related/unrecognized rather
  than as a clean user hook;
- no per-clone notes wiring: no fetch refspec equal to
  `+refs/notes/promptpacket:refs/notes/promptpacket` or otherwise naming
  `refs/notes/promptpacket` on any configured remote, no
  `notes.rewriteRef` value equal to `refs/notes/promptpacket`, and no single
  `notes.rewriteMode` value equal to the init-set `concatenate`;
- no init-managed committed config field (`reviewSkill` or
  `publicRepoAcknowledgment`). Unreadable, malformed or non-object
  `.promptpacket.json` does not qualify as clean (it stays diagnosed as invalid
  configuration); an absent file or a valid file with only preserved unrelated
  fields does qualify;
- no unmodified managed embedded skill file (`Managed && ValidHeader &&
  BodyMatches`) at any embedded skill × supported harness path (unmanaged files
  and locally modified managed skills preserved by uninstall do not count;
  see [skills.md](skills.md)). The clean-state check inspects every embedded
  skill and harness target.

Preserved prompt data and unrelated user configuration are **not** treated as
installed signals: `refs/notes/promptpacket` notes (preserved by default),
pending spool entries, the capture watermark, org/redaction caches and
preserved unrelated `.promptpacket.json` fields do not prevent the clean state.
Capture/redaction/configuration checks still run normally and report real
issues (for example an invalid preserved setting or stale pending spool) as
degraded/broken.

In the uninstalled clean state doctor reports:

- `hooks`: `ok`, summary "PromptPacket hooks are not installed (uninstalled or
  never initialized); no managed hook shims or preserved hook backups are
  present."; foreign/restored user hooks are noted as left untouched; no fix
  and no auto-repair plan.
- `git-notes-config`: `ok`, "Git notes configuration is not wired ..."; no fix
  and no auto-repair plan.
- `last-commit`: `ok` when HEAD has no note/trailer (expected while
  uninstalled), including unborn HEAD; existing consistent note/trailer state
  remains `ok`. Genuine note/trailer inconsistencies are still reported.
- `capture`: normal capture/location/watermark/spool inspection (healthy
  summary states capture is inactive while uninstalled; stale-spool warnings
  still degrade honestly).
- `visibility-acknowledgment`: `ok`, no public-repo acknowledgment is required
  while uninstalled (the descriptive visibility query details are still
  shown); malformed config still fails non-clean.
- `configuration`/`redaction`: unchanged. The healthy configuration summary
  notes the uninstalled state (no init-managed committed config fields);
  preserved unrelated config is still validated and real problems remain
  `broken`.

A clean uninstalled repo therefore doctors `healthy` (`exit 0`) when no other
check issues exist, with no `fix:` lines and no "Safe repairs are available"
notice. `promptpacket doctor --fix` is unchanged in scope: in the clean state
it generates no repairs and reports `Applied safe repairs: none were needed.`

This does not weaken diagnosis of installed-but-broken or partial setups: any
remaining managed hook, hook backup, notes-wiring entry, init-managed config
field or unmodified managed skill keeps the repository in the normal installed
checks, where missing hooks/refspecs/rewrite config are still `broken` with
repairs. For example, hooks deleted but notes wiring left, notes wiring deleted
but managed hooks left, or a `reviewSkill`-only config remain diagnosed broken.
Uninstall clean state tests and the existing broken/partial fixtures cover both
directions.

### Visibility detection

Visibility detection uses the same best-effort forge query as `init`
(GitHub and Azure DevOps remotes; optional read tokens `GITHUB_TOKEN`/
`GH_TOKEN` or `AZURE_DEVOPS_EXT_PAT`/`AZURE_DEVOPS_PAT` are sent only to the
forge API). The request is bounded by the effective
`visibilityCheckTimeoutSeconds` setting (built-in default 5s, layered/overridable
through repo/machine/org policy, see [configuration.md](configuration.md)).
Offline, timeout, missing token, non-2xx, ambiguous/internal answers and
unrecognized or local remotes map to `unknown`, which is treated exactly like
`public` for the acknowledgment check. The query never blocks or stalls doctor
and never sends prompt data. There is no environment variable bypass, and
doctor never writes a `publicRepoAcknowledgment`.

## Capture-dependent checks (live)

Capture integration is implemented (issue #50), so the five original
capture-dependent checks are live in the `capture` check instead of deferred:

- **harness session locations:** OpenCode session database path
  (`XDG_DATA_HOME`/`OPENCODE_DB`/default), VS Code Copilot
  `workspaceStorage` root(s), including any configured
  `promptpacket.copilotideUserDataDir` override, the Copilot CLI session store
  with `promptpacket.copilotcliUserDataDir`, and Claude Code
  `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR`; optionally
  `promptpacket.claudecodeUserDataDir`) directories;
- **recent sessions visible:** counts top-level OpenCode sessions for this
  repository, Copilot session files in matched workspaces, Copilot CLI store
  sessions, and Claude Code session files visible for this repository updated
  in the last 24 hours (counts only, no session content);
- **capture watermark state sane / not stuck / not ahead of reality:** reads
  `<common-git-dir>/promptpacket/capture-watermark.json` (invalid schema/JSON,
  future timestamp or missing/truncated session files, OpenCode cursor ahead of
  session data, Claude Code cursor file stamps ahead/missing/shrunken, stale
  last-sync older than the stale window);
- **staleness cutoff not excluding everything:** pending entries all older than
  the effective `attachStaleWindowDays` window warn with the configured N-day
  value, and the window is shown in details;
- **stale-watermark fixture:** covered by `internal/setup` doctor tests
  (`TestDoctorCaptureChecksWatermarkStatesOverridesAndLocations`) and capture
  provider tests.

Missing configured visibility (a configured override that is missing or
unreachable, an empty/malformed override, a Windows UNC/device override path,
or a Remote-SSH/dev-container environment with no visible storage and no
override) warns loudly as a missing log, never silently passing. Claude Code
inspection reads only project directory entries, file metadata and leading
header lines to extract `sessionId`/`cwd`; message content is never extracted
into retained inspection data or printed. Live Claude Code
transcript validation needs a volunteer tester (see
[capture-evaluation.md](capture-evaluation.md) §16). Details are
provider-generated value-free lines normalized into generic inspection results;
warnings carry real value-free fixes (never a bare `"."`) and the healthy
summary only claims locations are readable when at least one provider location
is actually present/readable. `doctor` remains read-only: it writes nothing and
never changes capture state; `--fix` still only reinstalls hooks and rewires
git-notes config.

## Value-free output

`doctor` never prints prompt content, entry content, secrets, org/rules
credentials or rules patterns. Details are sanitized and bounded; pending
spool entries and notes are only counted or validated with field-name-only
errors. Built-in redaction self-checks use a fixed synthetic probe that is
never echoed. Org rules/policy messages name only source, path, pinned commit
and a value-free reason category. Malformed config/pointer errors never echo
untrusted values or credentials.

## JSON report

`promptpacket doctor --json` prints one JSON object:

```json
{
  "schemaVersion": "promptpacket-doctor/0.1",
  "status": "healthy | degraded | broken",
  "exitCode": 0,
  "repoRoot": "/path/to/repo",
  "repositoryName": "owner/repo",
  "visibility": "public | private | unknown",
  "checks": [
    {
      "id": "hooks",
      "title": "Git hooks",
      "status": "ok | warn | broken | deferred",
      "summary": "plain-language summary",
      "fix": "plain-language fix (omitted when healthy)",
      "autoFixable": true,
      "details": ["value-free detail"]
    }
  ],
  "fixes": [
    { "step": 1, "checkId": "hooks", "description": "install commit-msg hook", "applied": true }
  ],
  "deferred": []
}
```

`checks` always appears in the order `hooks`, `git-notes-config`, `capture`,
`redaction`, `configuration`, `last-commit`, `visibility-acknowledgment`.
`fixes` is empty unless `--fix` applied repairs (or a repair failed with
`"applied": false` and a value-free `reason`). `deferred` is an empty list now
that the capture-dependent checks are live.

## Testing and fixtures

Tests use real temporary git repositories and `httptest` forge API servers only
(no live network, synthetic data only):

- unit/package tests (`internal/setup/doctor_test.go`): healthy repo; read-only
  zero-writes; missing/conflicting refspec; missing rewriteRef/wrong rewriteMode;
  dead hook path; pre-existing hook chain intact/damaged; foreign hook;
  invalid config setting; policy conflict naming setting/constraint; missing and
  stale org policy cache without fetch; org rules missing cache/stale cache/
  malformed pointer/valid cache in force; invalid repo rules; local debug override;
  invalid/unreadable and invalid-entry pending spool; valid spool counts;
  all-stale spool; last commit note/trailer consistent/hash mismatch/note-only/
  trailer-only/malformed note/no-log/merge skip; visibility/ack public/unknown/
  private/mismatch/malformed with injected visibility and `httptest` API
  (token header) and configured timeout bounding; no prompt/secret/sentinel
  leaks; live capture check states (stale/invalid/future/ahead watermark,
  configured override missing, harness location/recent-session details,
  Claude Code projects/override details and cursor-ahead/shrink/missing checks);
  clean uninstalled state after `promptpacket uninstall` (private/public/unknown
  visibility, preserved notes, no repairs/auto-fix, still diagnoses partial
  installed fixtures for missing hooks, missing notes wiring, managed
  config-only and sentinel-prefixed non-managed hook; `internal/setup/uninstall_test.go`);
- CLI end-to-end tests (`internal/cli/doctor_e2e_test.go`): healthy plain/JSON
  output and help/usage exit codes; read-only vs numbered/idempotent `--fix`
  repairs; broken fixtures (missing refspec, dead hook path, invalid config,
  invalid pending spool, missing public ack, org rules cache missing,
  no-new-prompts/no-log, note without trailer, trailer without note)
  diagnosed by name; sentinel prompt/secret leak checks; `--fix` never touches
  committed config, embedded skill files, public-repo acknowledgment or notes;
  uninstall clean-state and uninstall CLI round trip tests in
  `internal/cli/uninstall_e2e_test.go`.

## Related documentation

- [transport.md](transport.md) — git-notes transport, hooks, spool and trailers.
- [configuration.md](configuration.md) — effective settings, layers, org policy.
- [redaction-rules.md](redaction-rules.md) — built-in/repo/org/local rules layers.
- [init-design.md](init-design.md) — init wiring, hooks, notes, public-repo lock and clean uninstall.
- [skills.md](skills.md) - embedded skill family, shared mining conventions, `promptpacket history`, Skill Miner, Decision Miner, Friction Map and Onboarding Tour.
