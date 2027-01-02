# Custom redaction layers — built-in + repo rules + org include

*Recorded in [ADR 0003](adr/0003-redaction-security-model-and-immutable-floor.md).*

PromptPacket always runs its built-in redaction rules. Custom rules are an
**additive only** layer on top: they are declarative regexps that can redact
*more* text, and nothing in a custom rules file can disable, bypass, reorder or
weaken built-in redaction. Custom matches are only extra candidates — built-in
matches always run and win any overlap, placeholders stay atomic and
idempotent, and custom rule ids are diagnostic only (never rendered into
placeholders and never stored in log entries).

There are three custom layers, applied in order after the built-ins:

| Layer | Source | Purpose |
| --- | --- | --- |
| 0. Built-in rules | compiled into the binary (`internal/redaction`) | always on, immutable |
| 1. Repo rules | committed `.promptpacket-rules.json` at the repository root | travels with clones, visible in PR review, identical for everyone |
| 2. Org rules | declarative rules file in a private org repository, included by a committed pointer `orgRules` in `.promptpacket.json`; fetched/pinned by `init` into a per-clone cache | one place for the org to update; every repo visibly declares the pin |
| 3. Local debug override | env `PROMPTPACKET_RULES_FILE` pointing at an extra rules file | **local debugging only**; per-machine and invisible, never the load-bearing mechanism |

Every layer uses the same JSON rules-file format. No layer can disable
built-ins, repo rules or org rules; the local env override only adds more rules.
The same immutable floor applies to behavior configuration settings and org
policy bounds/locks: no setting can disable or weaken built-in redaction ([configuration.md](configuration.md)).

## Rules file format (`promptpacket-rules/0.1`)

JSON only (no YAML, no executable plugins, no code execution — declarative
regexps only):

```json
{
  "schemaVersion": "promptpacket-rules/0.1",
  "rules": [
    { "id": "acme-internal-token", "pattern": "ACME_[A-Za-z0-9]{16,}", "type": "token" }
  ]
}
```

- Strict decoding: unknown fields are rejected (catches typos in security
  rules), duplicate JSON object keys at any nesting level are rejected
  (including case-fold-equal variants such as `pattern` + `Pattern`, which Go's
  decoder would otherwise match case-insensitively last-wins), the root must be
  a JSON object, `schemaVersion` must be `promptpacket-rules/0.1`, and `rules`
  must be a present JSON array (an empty array is valid as a no-op; missing or
  `null` is rejected).
- Limits: file at most 1 MiB, at most 512 rules, rule `id` 1–128 characters
  matching `[A-Za-z0-9][A-Za-z0-9_.-]*` and unique within the file, `pattern`
  at most 4096 characters and a valid Go RE2 `regexp`.
- `id` is audit/diagnostic only. It is never rendered into a placeholder, never
  stored in log entries, and appears only in validation/advisory diagnostics
  and `rules test` output.
- `pattern` is a Go RE2 regexp (`regexp.Compile`). Invalid syntax and patterns
  that can match the empty string (`.*`, `a*`, pure zero-width assertions such
  as `\b`, `\B`, `^`, `$`) are rejected because a zero-length match cannot
  redact anything.
- `type` must be in the controlled placeholder vocabulary
  (`redaction.KnownTypes()` / `IsKnownType`), including the generic `secret`.
  Unknown or custom type labels are rejected; the placeholder emitted is still
  `[REDACTED:<type>]`.
- Validation probes: every rules file is checked against a fixed set of
  deterministic, benign synthetic probe strings. A rule whose pattern matches
  **every** probe is a **match-everything error** and the file is rejected. A
  rule matching **no** probe is a **match-nothing advisory warning** (the file
  still loads; verify intent with `promptpacket rules test`).
- Validation/error/warning messages are value-free: they name a rule id and a
  reason category, never the rule pattern text, untrusted `type`/field values,
  raw decoder output or raw OS/path error lines; paths are preserved only where
  safe and expected.

Custom matches never span into or mangle an existing `[REDACTED:<type>]`
placeholder: placeholder tokens are treated as atomic and any custom match
overlapping one is dropped. The engine keeps its bounded fixpoint, so
`RedactWithRules(RedactWithRules(x)) == RedactWithRules(x)` and a second pass
inserts zero placeholders. If redaction cannot run at all, it returns a generic
error without raw input (the caller warns loudly and attaches nothing —
never stores raw).

## Repo layer — `.promptpacket-rules.json`

A committed rules file at the fixed repository root path
`.promptpacket-rules.json` is the repo layer. It travels with clones, is
visible in PR review, and is identical for everyone using the repo. `init`
validates it strictly **before applying any changes**:

- an invalid file (malformed JSON, unknown fields, bad ids, invalid/empty-match
  patterns, unknown types, match-everything rules) fails `init` with exit code
  1;
- a valid file with match-nothing rules prints an advisory warning;
- `--dry-run` validates local repo rules without writing anything.

At runtime (hooks), an invalid repo rules file warns loudly
(`REPO REDACTION RULES ARE NOT IN FORCE: ...`) on every hook invocation and is
never silently treated as in force. Because this is a configured required
layer, the hooks withhold hook-time capture/attachment (no trailer/note, pending
spool retained, commit succeeds, value-free withholding warning), and explicit
`promptpacket capture`/`backfill` fail non-zero before writing, and explicit
`promptpacket publish --push` refuses with no remote write (issue #105). Built-in
rules (and any other valid layers) still run for read-only redaction; commits
are never blocked.

**Sensitivity caution:** a rules file can itself be sensitive — a pattern can
reveal the internal format it matches (prefix, length, character class). In a
public repository, committing repo rules reveals those formats to everyone who
can read the repo. Keep org-wide patterns in the private org repository and
treat both repo and org rules files as sensitive review artifacts.

## Org layer — `orgRules` include in `.promptpacket.json`

The committed `.promptpacket.json` may carry a top-level optional pointer:

```json
{
  "orgRules": {
    "source": "https://github.com/acme/promptpacket-rules.git",
    "path": "rules.json",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "sha256": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
}
```

All four fields are required non-empty strings:

- `source` — the org rules repository location. Allowed forms are `http`,
  `https`, `ssh`, `git` and `file` URLs (with a host for network schemes), an
  SSH SCP-like `git@host:path` source, or a local path. **Credentials must
  never be embedded in `source`:** `https://user:pass@...` and token-only
  userinfo (`https://token@...`, `ssh://token@...`, `token@host:path`) are
  rejected so secrets cannot be committed in config. Query strings and
  fragments are rejected outright too (no `?token=...` or `#...` source), and
  git remote-helper specifications (`ext::...`) and leading-dash values are
  rejected.
- `path` — repository-relative forward-slash path to the rules file. Absolute
  paths, backslashes, `:`, empty/`.`/`..` segments and directory paths are
  rejected.
- `commit` — the pinned version: a full 40-character lowercase hex git commit
  SHA. Bumps are immutable pin changes adopted through reviewed PRs.
- `sha256` — `sha256:<64 lowercase hex>` of the exact rules file bytes; verified
  on fetch and again against the cache at runtime.

A malformed `orgRules` pointer (shape/type/format/unknown field/duplicate JSON
object key including case-fold-equal variants/embedded credential/userinfo or
query/fragment in `source`) fails `init` like other committed-config validation.
Committed and runtime `.promptpacket.json` config parsing uses the same
strict duplicate-key validation.

### Credentials for fetching

`init` fetches via the local `git` executable using the credentials the
developer already has configured for git — the existing git credential helper,
SSH agent/keys, or CI `GIT_ASKPASS` / a narrowly-scoped token supplied through
the credential helper or environment for the rules repository. Do not put a
token or password in `source`, query parameters/fragments or anywhere in
committed config. Fetch invocations use an argument slice (no shell),
`GIT_TERMINAL_PROMPT=0` to avoid interactive HTTPS prompts, and a bounded ~30
second timeout; a bounded wait timer (`WaitDelay`) also prevents a killed git
child process holding stdout/stderr pipes (for example a remote helper) from
hanging the init run.

SSH fetches must be non-interactive: use an SSH agent/key (or configure
`BatchMode=yes` for the host, for example via ssh config or
`GIT_SSH_COMMAND="ssh -o BatchMode=yes"`) so SSH cannot prompt for a passphrase
or host-key confirmation; `GIT_TERMINAL_PROMPT=0` covers HTTPS terminal prompts
but does not make `ssh` itself batch mode. If SSH cannot authenticate
non-interactively, the fetch fails and the loud warning below reports that org
rules are not in force.

### Fetch, pin and cache behavior

Normal `init`:

1. Validates the pointer.
2. Fetches `source` into a temporary repository (removed afterwards) and
   requires the pinned `commit` to exist in the fetched branches/tags.
3. Reads the exact blob bytes at `<commit>:<path>` and verifies the `sha256`
   digest.
4. Validates the rules file with the same strict schema/pattern/type checks.
5. Only if all succeed, atomically writes the cache into the repository's
   **common git dir** (shared by linked worktrees, not committed and not
   tracked):

   - `<git-common-dir>/promptpacket/org-rules.json` (rules bytes, 0o600)
   - `<git-common-dir>/promptpacket/org-rules.meta.json` (meta JSON storing
     `source`, `path`, `commit`, `sha256`; strict duplicate-key/unknown-field
     validation)

If an already-valid cache matches the pointer, `init` needs no fetch (idempotent
rerun). `--dry-run` does not fetch or write the cache; it plans the org
fetch/cache action and validates local repo rules.

### Fail loud, never silent

Org fetch/verify/validation failures are **loud warnings** and `init` remains
warn-only (exit 0) so setup is not blocked, mirroring warn-only hooks:

```
ORG REDACTION RULES ARE NOT IN FORCE: org rules source "..." path "rules.json" commit <sha>: <reason category>
```

Failure modes covered: network/auth/fetch error, pinned commit missing, rules
path missing, sha256 digest mismatch/stale pin, invalid rules file and cache
write/filesystem failures (reported as a fixed
`could not write org rules cache (filesystem error; ...)` reason category, never
raw OS/path error text). On failure
no cache is installed; any stale cache is removed. Warnings name only source,
path, commit and a reason category — never credentials, query/fragment tokens,
raw git stderr, rule pattern text, untrusted field values or raw OS/path error
lines. Source is validated to have no embedded userinfo/query/fragment before
it can appear in a banner or init action.

At runtime (every hook/redaction invocation), if `.promptpacket.json` has
`orgRules` but the cache/meta is missing, stale (meta does not match the
committed pointer), digest-mismatched or invalid, the loader refuses the cache
and prints the same unmistakable `ORG REDACTION RULES ARE NOT IN FORCE` warning
every invocation. Because this is a configured required layer, hook-time
capture/attachment is withheld (no trailer/note; pending spool retained; the
Git commit succeeds), explicit `promptpacket capture` and `promptpacket backfill`
refuse non-zero before writing, and explicit publication (`publish --push`,
including `backfill --push`) refuses with failed status and recovery without a
remote write (issue #105). Read-only redaction/reporting still uses built-in +
repo (+ valid local debug) rules. Restore connectivity and re-pull the policy/
rules with `promptpacket init`, then use explicit `promptpacket backfill` for
missed commits. It never silently treats redaction as complete. Commits are
still not blocked. Optional local debugging rules remain advisory and never
withhold.

## Local debugging override — `PROMPTPACKET_RULES_FILE`

An environment variable `PROMPTPACKET_RULES_FILE` may point at one extra
rules file applied additively after repo and org rules. It is documented as
**local debugging only**:

- per-machine and invisible — a machine without the variable set has weaker
  redaction than one with it, and reviewers cannot see which rules were in
  force;
- it is never the load-bearing mechanism for team/org rules (use repo or org
  layers);
- it only adds rules: it cannot disable built-ins, repo rules or org rules;
- if the path is unreadable/invalid, it warns loudly
  (`LOCAL REDACTION RULES ARE NOT IN FORCE: PROMPTPACKET_RULES_FILE ...`) and
  does not silently skip the layer.

## Transport integration

The git hooks (`commit-msg` and `post-commit`) load repo rules, the org cache
and the valid local env override for the transport defensive redaction pass
over pending entries, so commits with synthetic prompt entries get custom rules
applied alongside built-ins. `commit-msg` and `post-commit` use the same layered
rules so the trailer hash matches the attached note. Rules-layer warnings are
printed loudly on stderr from the hook; they are warn-only and never block a
commit. A missing/invalid configured required repo or org layer withholds
hook-time capture/attachment (pending spool retained; commit succeeds) while
optional local debugging rules remain advisory warnings only (issue #105). If
redaction itself fails, existing behavior holds: warn loudly and attach nothing
(never store raw).

## Testing a rules file — `promptpacket rules test`

Validate a rules file and exercise it against synthetic sample prompts before
rollout:

```bash
promptpacket rules test rules.json samples.txt
promptpacket rules test rules.json samples.txt --json
```

- `<rules-file>` is parsed and validated with the same strict checks.
- `<samples-file>` has one prompt per line (CR stripped, blank lines skipped).
- Applies **built-in rules plus only the supplied rules file** — it does not
  auto-load the repo rules file, the org cache or `PROMPTPACKET_RULES_FILE`.
- Output is **value-free**: per sample, placeholder type counts and per-rule
  matched rule ids/counts (never sample prompt text and never pattern text);
  flags which rules matched every sample (`match-everything`) or no sample
  (`match-nothing`); `--json` emits a structured report with the same fields
  and validation warnings.
- Deterministic output for tests/pipelines.
- Exit codes:

  | code | meaning |
  | --- | --- |
  | 0 | valid rules and samples evaluated (including match-nothing / sample flags) |
  | 1 | invalid rules file or unreadable/empty sample input |
  | 2 | usage errors (missing arguments, unknown flags/subcommand) |

Organizations should run `rules test` against representative synthetic samples
(never real secrets) before pinning a new org rules file or merging repo rules.

## Regression-testing org/repo corpus cases — `promptpacket rules test --corpus`

An organization or repository can keep its own synthetic corpus cases in the
built-in corpus format (see
[`internal/redaction/corpus/README.md`](../internal/redaction/corpus/README.md))
and run them as a pass/fail CI gate against the effective redaction stack:

```bash
promptpacket rules test --corpus .promptpacket-corpus/            # every *.json file in a directory
promptpacket rules test --corpus .promptpacket-corpus/acme.json   # one case file
promptpacket rules test --corpus .promptpacket-corpus/ --json     # value-free JSON report
```

- **Case format and input bounds:** same `{"cases":[...]}` structure, strict
  decoding and validation as the built-in corpus: required `id`/`category`/
  `description`/`prompt`, synthetic marker word in `prompt`,
  `expectedPlaceholders` minimum counts and optional `syntheticSecrets` for
  secret-bearing cases, and `acceptableLoss: true` under a `near-misses/`
  category for acceptable-loss cases. Duplicate JSON object keys (including
  case-fold variants), unknown fields, trailing data, non-object roots,
  duplicate ids, bad slugs, unknown placeholder types and other validation
  problems fail loud naming the source file and case (for directory inputs the
  offending file and case id/number are named) — never silently skipping a
  case. Each case file is bounded at 4 MiB (`MaxCaseFileBytes`). Directory mode
  reads every direct `*.json` entry in sorted order, is non-recursive (nested
  subdirectories and non-`.json` entries are ignored), rejects a `.json` entry
  that resolves to a directory (including a symlink to a directory) and reads
  a `.json` symlink that resolves to a regular file.
- **Effective stack:** each case runs against the redaction stack loaded for
  the current repository inside its git work tree: always-on built-in rules,
  committed repo rules (`.promptpacket-rules.json`), the pinned per-clone
  `orgRules` cache, and a valid local `PROMPTPACKET_RULES_FILE` override. Org
  rules are read from the cache only; the command never fetches the network
  (refresh stays in `promptpacket init`, exactly like hooks). If a git work
  tree is detected (`.git` marker or `GIT_DIR`/`GIT_WORK_TREE`) but repository
  discovery fails (for example git is unavailable or ownership is refused),
  the command fails loud value-free rather than silently dropping repo/org
  layers. Outside any git work tree, built-in rules plus the valid local debug
  override (which is loaded and validated independently of git discovery) run;
  an invalid/unreadable local override fails loud everywhere. Single-file
  `promptpacket rules test <rules-file> <samples-file>` remains an isolated
  mode that does not auto-load repo, org or local layers. Use
  `--corpus=<path>` for a path beginning with `-`; the space-separated form
  treats a leading-dash token as a missing path (usage exit `2`).
- **Layer-in-force gate:** if a configured layer is not actually in force —
  invalid committed repo rules, a missing/stale/digest-mismatched/invalid
  `orgRules` cache (or malformed pointer/config) when `.promptpacket.json`
  declares `orgRules`, or an invalid/unreadable `PROMPTPACKET_RULES_FILE` — the
  command fails loud with a non-zero exit naming the layer-not-in-force
  condition (`REPO`/`ORG`/`LOCAL REDACTION RULES ARE NOT IN FORCE`) instead of
  silently testing a weaker stack. Valid layers with match-nothing advisory
  warnings still run and the advisories are listed in the report.
- **Pass/fail semantics:** any secret-bearing case that misses its declared
  placeholder minimums or leaves a synthetic literal surviving is a loud
  failure (exit `1`) and is reported by case id, category, expected/actual/
  missing/extra placeholder types and counts, and survived synthetic-value
  count. A corpus with no such misses exits `0`. Near-miss `acceptableLoss`
  over-redaction is reported as an acceptable-loss observation and never fails
  the command. (Unlike the built-in `cmd/redaction-corpus` visibility report,
  which never fails on a miss, this surface is a CI gate.)
- **Value-free output:** human output, `--json` output and errors/warnings are
  value-free — case ids, categories, placeholder types/counts, miss/survival
  counts and over-redaction observations only. Prompt text, secret or synthetic
  values, rule patterns and untrusted field values are never printed. `--json`
  emits schema `promptpacket-rules-test-corpus/0.1` with `passed`,
  `secretCases`, `nearMissCases`, `categories`, `nearMissCategories`, `misses`,
  `nearMissDetails` and optional `warnings`.
- **Exit codes:**

  | code | meaning |
  | --- | --- |
  | 0 | corpus valid and evaluated with no secret-bearing misses (near-miss over-redaction allowed) |
  | 1 | any secret-bearing miss, malformed/unreadable corpus (malformed JSON, unknown/duplicate fields, trailing data, invalid case), redaction engine error, a configured redaction layer not in force, or a detected git work tree whose repository discovery failed |
  | 2 | usage errors: missing/invalid flags or arguments, `--corpus` without a path, a `--corpus` path that does not exist, or `--corpus` combined with positional arguments |

  **Exit-code asymmetry (intentional):** single-file `rules test <rules-file>
  <samples-file>` keeps its existing mapping (missing/unreadable rules or
  samples input is exit `1`). Corpus mode treats a missing `--corpus` path or
  a path that does not exist as a usage error (exit `2`), while an
  inaccessible/malformed corpus is exit `1`.

**Synthetic-only and private-place sensitivity:** the corpus is synthetic-only
by the same absolute rule as the built-in corpus — never commit a real secret,
even a dead or expired one, and never paste real session or environment text.
Keep org corpus cases in the same private place as the org rules they test
(a private org repository), because cases and expected placeholder types reveal
internal token formats; repo-level cases travel with the repository like repo
rules. If you hit a real miss in the wild, reproduce it with a synthetic value
of the same shape (see [`SECURITY.md`](../SECURITY.md)).

An example synthetic corpus file lives at
[`docs/examples/org-redaction-corpus-example.json`](examples/org-redaction-corpus-example.json).
Its first case (`org/acme-token/example-case`) illustrates a rule shape that
only passes when a matching org or repo rule is actually loaded; the other
cases cover a built-in api-key shape and a near-miss acceptable-loss case.

## `init` status and help

`promptpacket init` reports the redaction-layer state in its status output:
whether a committed repo rules file is present/valid (rule count) and whether
org rules are configured and in force (or cache fetch planned / not in force).
`init --help` and the error/warning output document the repo rules file, the
`orgRules` include, the org cache location and the local env override. Built-in
rules always run and cannot be disabled by any config.
