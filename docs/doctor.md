# `doctor` — diagnosing why no prompt log was attached

*Status: implemented (issue #29). Doctor diagnoses every link in the existing
chain: git hooks, per-clone git-notes configuration, redaction layers,
configuration, the last commit and the public-repository acknowledgment.
Capture is still a stub, so the capture-dependent checks are reported honestly
as deferred (see [Capture-dependent checks](#capture-dependent-checks-deferred)).
Related: [architecture.md](architecture.md), [transport.md](transport.md),
[configuration.md](configuration.md), [redaction-rules.md](redaction-rules.md),
[init-design.md](init-design.md). Recorded in
[ADR 0013](adr/0013-init-and-doctor-trust-boundaries.md).*

A missing prompt log is a finding. When a commit or PR has no prompt log, the
engineer needs to know *why*: the installer, the hooks, the notes configuration,
the capture stub or a rewrite skip. `promptreceipts doctor` checks each link,
names the broken one in plain language, and names the fix.

## Usage

```bash
promptreceipts doctor          # read-only plain-language diagnosis
promptreceipts doctor --json   # machine-readable report for scripting
promptreceipts doctor --fix    # apply safe, reversible repairs (each announced)
```

Read-only is the default: `doctor` writes no files, git config, hooks, notes,
org caches or public-repo acknowledgment. `--fix` applies **only** safe,
reversible repairs:

- reinstall or repair the managed `commit-msg`, `post-commit` and `pre-push`
  hook shims (existing user hooks are preserved as `<hook>.pre-promptreceipts`
  and chained from the managed shim);
- rewire per-clone git notes configuration (`remote.<remote>.fetch` canonical
  forced notes refspec, `notes.rewriteRef refs/notes/promptreceipts`,
  `notes.rewriteMode concatenate`).

Each applied repair is announced and numbered; running `--fix` again is
idempotent and reports that no repairs were needed (or that none are
auto-fixable when issues remain). The repair steps never use the network and
never fetch org rules or org policy (the read-only visibility check described
below still runs during diagnosis); `--fix` never writes committed config,
org caches, review skill files, public-repo acknowledgment or visibility state,
and never changes prompt data, the pending spool, notes or history. Repairs
outside that safe set are named in the fix text but not applied (for example
invalid committed configuration, org rules/policy cache refresh, an invalid
pending spool, a missing public-repo acknowledgment, or a missing note/trailer
on an existing commit).

## Exit codes

Exit codes are distinct for scripting, and CLI usage errors keep exit code 2:

| Code | Meaning | Examples |
| --- | --- | --- |
| `0` | **healthy** — no warnings and no broken checks | all links configured, last commit note/trailer consistent; deferred capture checks do not degrade the result |
| `1` | **degraded** — warning-only issues | org rules or org policy configured but not in force, local debug override invalid, stale-only pending spool, no log attached with no broken configuration (for example capture not installed yet), no git remote, private repo acknowledgment mismatch |
| `2` | **usage error** | unknown flag or unexpected argument (unchanged CLI usage convention) |
| `3` | **broken** — a link prevents log attach or committed config is invalid | missing/foreign hooks, dead hook binary path, missing/conflicting notes refspec or rewrite config, invalid committed config/policy conflict, missing/mismatched public-repo acknowledgment on a public/unknown repo, invalid pending spool, malformed note, note/trailer mismatch, not inside a git work tree |

Statuses reported per check are `ok`, `warn`, `broken` and `deferred`;
`deferred` means the check cannot run yet because the capture integration is
not implemented, and it does not change the exit code. The overall `status` is
`healthy`, `degraded` or `broken`.

## Checks

Each check has a plain-language summary and fix, and lists value-free details.
The default output names the broken link and the fix rather than internal
handler or stage names.

| Check id | What it checks | Broken/degraded examples and named fixes |
| --- | --- | --- |
| `hooks` | `commit-msg`, `post-commit` and `pre-push` are managed shims, respect `core.hooksPath`; preserved pre-existing hooks are intact and chained; the binary path stamped in each shim exists, runs and reports a version | missing hook, non-managed/foreign hook, dead hook binary path, damaged chain loop, non-executable shim or preserved hook. Fix: reinstall managed hooks with `promptreceipts doctor --fix` or `promptreceipts init` (existing user hooks preserved and chained). |
| `git-notes-config` | per-clone notes wiring: remote fetch refspec `+refs/notes/promptreceipts:refs/notes/promptreceipts`, `notes.rewriteRef` includes `refs/notes/promptreceipts`, `notes.rewriteMode` is `concatenate` | missing/conflicting/duplicated fetch refspec (the fresh-clone failure mode), missing rewriteRef, wrong rewriteMode, no remote. Fix: `promptreceipts doctor --fix` rewires the local config safely (preserving other refspecs) or `promptreceipts init`; adding a remote is manual. |
| `capture` | reports honestly that the capture integration is **not implemented yet**; shows the effective `attachStaleWindowDays` setting and source; inspects the pending spool for validity and count without prompt content | invalid/unreadable spool or invalid entries (broken; fix or remove the spool, doctor --fix never changes prompt data); all pending entries older than the stale window (warning with the configured N-day value). No watermark or session checks are invented. |
| `redaction` | built-in rules active (synthetic self-check); committed repo rules valid or loud `REPO REDACTION RULES ARE NOT IN FORCE`; org rules cache in force or loud `ORG REDACTION RULES ARE NOT IN FORCE` with value-free reason; local `PROMPTRECEIPTS_RULES_FILE` debug override noted | invalid repo rules (broken; fix or remove `.promptreceipts-rules.json`, validate with `rules test`), malformed orgRules pointer or unreadable committed config (broken), org rules configured but cache missing/stale/digest-mismatched/invalid (degraded with the loud banner; `promptreceipts init` fetches/pins, doctor --fix does not use the network), invalid local debug override (degraded). Advisory match-nothing rules warn. |
| `configuration` | effective settings from #28 with value and source layer (`default`, `repo`, `machine`, `org-policy`), config paths presence, org policy configured/in-force state and reason, problems naming the setting/key, warnings | unknown keys, wrong types, out-of-range values, out-of-policy explicit overrides/policy conflicts (broken naming the setting and policy constraint; fix the config file — doctor --fix never edits config); org policy cache missing/stale/invalid (degraded with `ORG POLICY IS NOT IN FORCE`; `promptreceipts init` fetches/pins). |
| `last-commit` | whether HEAD has a prompt log note, whether the `Promptreceipts-*` trailer is present and its hash matches the note body, pending spool state; plain explanation of likely causes when no log is attached | note without trailer or trailer without note (broken; likely commit-msg/post-commit hook gap or rewrite/copy; fix hooks with `doctor --fix`/`init`), malformed note (broken), hash mismatch or empty note (warning), no note and no trailer with pending entries (broken), merge/cherry-pick/revert/rebase skip explained (warning, pending entries stay for next ordinary commit), no note/trailer with no pending entries and healthy hooks/config explained as the capture stub (warning). Doctor never rewrites history or prints note content. |
| `visibility-acknowledgment` | best-effort visibility detection for the selected remote and comparison with committed `publicRepoAcknowledgment` | public/unknown visibility without a valid acknowledgment or with a mismatched repository name (broken; fix `promptreceipts init --accept-public-repo <name>`); malformed acknowledgment (broken); detectable private repository with no acknowledgment (ok) or mismatch (warning). Read-only: never writes an acknowledgment. |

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

## Capture-dependent checks (deferred)

Capture is still a stub: there is no capture integration, no harness session
scanning, and no watermark store. `doctor` reports that honestly (never
claiming capture works) and lists these checks as deferred:

- harness session locations;
- recent sessions visible;
- capture watermark state sane (not stuck, not ahead of reality);
- the staleness cutoff not excluding everything (the effective
  `attachStaleWindowDays` setting is shown);
- the stale-watermark fixture.

These remain open capture-dependent items; they are not guessed or faked.

## Value-free output

`doctor` never prints prompt content, entry content, secrets, org/rules
credentials or rules patterns. Details are sanitized and bounded; pending
spool entries and notes are only counted or validated with field-name-only
errors. Built-in redaction self-checks use a fixed synthetic probe that is
never echoed. Org rules/policy messages name only source, path, pinned commit
and a value-free reason category. Malformed config/pointer errors never echo
untrusted values or credentials.

## JSON report

`promptreceipts doctor --json` prints one JSON object:

```json
{
  "schemaVersion": "promptreceipts-doctor/0.1",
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
  "deferred": ["harness session locations (deferred: ...)"]
}
```

`checks` always appears in the order `hooks`, `git-notes-config`, `capture`,
`redaction`, `configuration`, `last-commit`, `visibility-acknowledgment`.
`fixes` is empty unless `--fix` applied repairs (or a repair failed with
`"applied": false` and a value-free `reason`). `deferred` lists the
capture-dependent checks above.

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
  leaks;
- CLI end-to-end tests (`internal/cli/doctor_e2e_test.go`): healthy plain/JSON
  output and help/usage exit codes; read-only vs numbered/idempotent `--fix`
  repairs; broken fixtures (missing refspec, dead hook path, invalid config,
  invalid pending spool, missing public ack, org rules cache missing,
  capture-not-installed/no-log, note without trailer, trailer without note)
  diagnosed by name; sentinel prompt/secret leak checks; `--fix` never touches
  committed config, review skill files, public-repo acknowledgment or notes.

## Related documentation

- [transport.md](transport.md) — git-notes transport, hooks, spool and trailers.
- [configuration.md](configuration.md) — effective settings, layers, org policy.
- [redaction-rules.md](redaction-rules.md) — built-in/repo/org/local rules layers.
- [init-design.md](init-design.md) — init wiring, hooks, notes and public-repo lock.
