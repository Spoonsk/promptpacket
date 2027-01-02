# Live forge canary

*Status: env-driven canary script, mock/local tests, workflow and docs are
implemented for issue #11 under the maintainer's **secret-gated now; secrets
later** decision. The earlier manual `workflow_dispatch` run (`52188878370`,
main `520c948`) passed both legs under the retired identifiers and is
historical evidence only. After the PromptPacket rename, repository secrets and
variables (`PROMPTPACKET_CANARY_*`), the canary target repos, the provisioned
target binaries and the Azure DevOps testbed pipeline/agent were
renamed/re-provisioned; post-rename manual `workflow_dispatch` run
`52352874120` (PR #60 head `bfe06ea`) passed both the GitHub and Azure DevOps
jobs, including the private org-rules fetch and redaction scenario. Four
scheduled nightly runs then failed after #66 because the canary target copies
of the example pipeline/helper and the pinned binaries had gone stale; issue
#96 refreshed the targets and added the target copy drift preflight and
failure tracking described below. Issue #101 adds the canonical
synthetic fixture tree (`canary/fixtures/`) and its target mirror
(`canary-fixtures/`), the extended live forge edge-case scenarios (present-log
`<br>`/`Origin` assertions, same-PR second-commit in-place update without a
duplicate comment, missing-log notice/`missing` state PR), multi-PR/branch
cleanup and the pinned target binary freshness preflight; the orchestrator
records the latest verified manual run link on issue #101 after refreshing the
targets (earlier run links on issue #96 and in the Actions run history). #102 adds the live CLI feature canary matrix (`canary/cli_matrix.py`, workflow
job `cli-feature-canary`): the built `dist/promptpacket` binary runs against the
synthetic fixture tree with throwaway local bare remotes (no network, no
secrets), with its summary flowing through the same failure-tracker contract;
the orchestrator records the latest verified manual run link on issue #102
after merge. The PR gate is layers 1–3; see
[integration-testing.md](integration-testing.md). Recorded in
[ADR 0012](adr/0012-testing-and-canary-strategy.md).*

## What the canary exercises

[`canary/canary.py`](../canary/canary.py) is Python 3 standard library only and
env-driven — no maintainer values are baked in. Both forges share one script:

- **GitHub** (`PROMPTPACKET_CANARY_FORGE=github`): against the dedicated
  public test repo `Spoonsk/promptpacket-canary` (synthetic fixtures only; its
  copy of the #7 GitHub Actions example pipeline, the `canary-fixtures/` mirror
  and `bin/promptpacket` live there). The canary clones the base branch, runs
  the target copy/fixture drift and pinned binary freshness preflights, creates
  throwaway `canary/github/<timestamp-rand>` branch(es) and PR(s), pushes
  branches and `refs/notes/promptpacket`, polls PR issue comments for the
  marker, asserts the PromptPacket review table/comments, then closes all PRs
  and deletes all branches/notes in cleanup.
- **Azure DevOps** (`PROMPTPACKET_CANARY_FORGE=azuredevops`): the same flow
  against a test organization/project/repo with the #7 Azure DevOps example
  pipeline configured. It posts PRs via the REST API, polls PR threads
  (following `continuationToken` pagination), asserts the comments and
  abandons all PRs during cleanup.
- **Live edge-case scenarios on both forges** (after the preflights):
  1. **Present-log PR** (upgraded basic scenario): a throwaway branch/PR with a
     synthetic commit and a note built from the canonical
     `canary/fixtures/notes/pr-present.json` entries (a human multi-line prompt
     and an orchestrator-origin entry; runtime-safe timestamps). The single
     marker comment must show `Log state: **present**`, the review-table
     header and both entries (`CANARY-FIXTURE-MULTILINE-HUMAN-LINE-1..3`,
     `CANARY-FIXTURE-ORCHESTRATOR`), repository-emitted `<br>` line breaks for
     the prompt newline (never a raw newline in a table cell) with a literal
     `<br>` input escaped as `&lt;br&gt;` data, and the conditional `Origin`
     column with `human` and `orchestrator` cells. An old pinned binary lacking
     `<br>`/Origin rendering fails the canary.
  2. **Same-PR second commit, no duplicate**: on the same branch/PR a second
     synthetic commit gets a note from `canary/fixtures/notes/second-commit.json`
     and is pushed. The same marker comment identity (GitHub comment `id`;
     ADO same thread/comment id) must be updated in place with both entries
     (`3 entries across 2 conversation(s)` and both fixture markers), exactly
     one marker comment, and no duplicate comment.
  3. **Missing-log PR**: a second throwaway branch/PR with a synthetic commit
     and **no** prompt note. Its single marker comment must show the explicit
     `**No prompt log attached**` notice and review-table
     `Log state: **missing**` state (matching the example upsert helper), with
     no present-fixture prompt markers and no duplicate marker comment.
- **Org-rules scenario** (when org-rules env is configured; runs after/alongside
  the basic scenarios, by default in the GitHub job and optionally in the Azure
  DevOps job): uses the private synthetic canary repo
  `Spoonsk/promptpacket-canary-org-rules` to exercise the authenticated org
  rules fetch, pin verification, cache and hook redaction end to end, plus a
  stale-pin loud-warning check. Existing org-rules assertions are preserved.

Every run uses synthetic marker data only ("Synthetic"/"fake" prompts, fake
models/sessions/tokens). Real prompts are never stored, and tokens/PATs are
never printed, logged, placed in git argv/URLs or written into repo config.

## CLI feature canary matrix (issue #102)

[`canary/cli_matrix.py`](../canary/cli_matrix.py) is a separate Python 3
standard-library matrix that runs the **built `dist/promptpacket` binary** on
the runner against the canonical synthetic fixtures in
[`canary/fixtures/`](../canary/fixtures/README.md). It is fully offline and
needs **no repository secrets or variables**: every repository, bare remote,
branch, note and fixture build lives inside one temporary directory created and
removed by the script. It never calls a forge API and never touches the canary
target repositories.

The matrix has five deterministic scenario groups, each with explicit pass/fail
assertions and value-free bounded diagnostics (no tokens, prompts, synthetic
secret marker values, paths or tracebacks in stdout/stderr/summary):

1. **Capture providers** — the fixture builder (`capture/build_capture_fixtures.py`)
   materialises runtime-timestamped OpenCode/Copilot CLI/Claude Code fixtures
   into temporary directories; OpenCode (`OPENCODE_DB`), Copilot CLI
   (`promptpacket.copilotcliUserDataDir`) and Claude Code
   (`promptpacket.claudecodeUserDataDir`) capture redacted pending-spool entries
   with the synthetic markers, typed placeholders and reasoning tails and no
   raw fake provider keys/tokens. Corrupt OpenCode database, malformed Copilot
   events (reasoning-tail omission warning) and malformed Claude Code JSONL
   fail safely / warn value-free with no raw/unredacted prompt, crash traceback
   or secret marker in output or spool.
2. **Orchestrator capture opt-in** — default-off excludes the synthetic
   direct-child OpenCode fixture prompt from the pending spool, and default hook
   attach drops a synthetic `promptOrigin: "orchestrator"` pending entry with a
   count plus `source/id` warning only (no prompt text, no orchestrator entry in
   the note). With `config/orchestrator-opt-in.promptpacket.json`, or with the
   local exact-session rule `git config --local --add
   promptpacket.captureOrchestratorSession opencode/ses_canary_orch_child`, the
   matching child prompt is captured redacted as `promptOrigin: "orchestrator"`
   with `conversation.parentId`, attaches via installed hooks alongside the
   human entry, and `review-table` renders the conditional `Origin` column with
   `human`/`orchestrator` (list and table views).
3. **Hooks and publication** — `init` installs the hooks and a normal synthetic
   commit attaches a redacted `refs/notes/promptpacket` note with the synthetic
   marker, placeholder and `PromptPacket-*` trailers (raw fake key absent).
   `git push --dry-run` and a rejected non-fast-forward push leave every remote
   ref (branch and notes) unchanged. `promptpacket publish` preview writes no
   remote refs and reports `dryRun`/not-`pushed` accurately with value-free
   output. `promptpacket publish --push` on two-author clones with divergent synthetic
   notes reconciles both authors' notes into a union on a local bare remote,
   advances the remote notes ref without rewriting history (old remote notes
   head remains an ancestor — never force-pushed), reports the diverged preview
   `pending` status and the synced/published status with bounded push attempts
   (1–3), and leaves branch refs untouched.
4. **Config / doctor / uninstall / rules** — `init` without
   `--no-review-skill` installs the embedded review skill and four mining skills
   (`promptpacket-review`, `promptpacket-skill-miner`,
   `promptpacket-decision-miner`, `promptpacket-friction-map`,
   `promptpacket-onboarding-tour`) at every supported harness path
   (`.opencode/skills/`, `.claude/skills/`, `.github/skills/`), preserving and
   chaining a pre-existing unrelated hook; a hooked synthetic commit gives a
   healthy `doctor`/`doctor --json` (exit 0) and redacted note; `config --json`
   reports the orchestrator opt-in fixture effective layer; a local fixture git
   repo/file supplies the documented `orgPolicy` pointer
   (`source`/`path`/`commit`/`sha256`) using `canary/fixtures/rules/org-policy.json`
   (`promptpacket-policy/0.1`, `orchestratorPromptCapture` forced false,
   `reasoningTailLength` min 180 max 2000): init caches and verifies the policy,
   config reports the lock/forced value and in-bound repo
   `reasoningTailLength` with its policy constraint, and explicit repo or
   machine out-of-policy values fail loud naming the setting only (value-free,
   never silent clamp); `uninstall --json` reverses managed hooks, notes wiring,
   all embedded skill files and init-managed config fields while restoring the
   unrelated hook byte-for-byte, preserving an unmanaged skill file, keeping
   `refs/notes/promptpacket` notes intact and leaving doctor healthy in the
   uninstalled clean state. Rules validation uses the documented `rules test`
   single-file mode (there is no separate `rules validate` subcommand): the
   valid `rules/repo-rules.json` + `rules/rules-samples.txt` pass with expected
   placeholder/rule counts and no sample echoes; an invalid rules file
   (empty-string-match pattern) exits non-zero naming the rule id/reason only;
   custom corpus mode passes `rules/corpus-pass.json` (exit 0) and fails
   `rules/corpus-fail.json` (exit 1) with value-free case/category diagnostics
   and no raw synthetic marker values.
5. **Review table / history / adversarial inertness** — canonical note fixtures
   render `review-table --view list` (bold labels, `**Origin:** human` /
   `**Origin:** orchestrator`, `**Prompt (redacted, quoted data):**`, `<br>`
   newline rendering, literal `<br>` escaped as `&lt;br&gt;`, `---` separators)
   and `--table-only` (conditional `Origin` column, `<br>` and escaped literal
   `<br>`). `notes/long-reasoning.json` exercises
   `PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR`,
   `PROMPTPACKET_TABLE_REASONING_TAIL_CEILING`,
   `PROMPTPACKET_TABLE_REASONING_TAIL_SCALE` and
   `PROMPTPACKET_LIST_REASONING_TAIL_LENGTH`: defaults truncate from the start
   marker and keep the end marker, floor/ceiling/scaling change the displayed
   budget, fixed modes (`floor == ceiling` or `scale 0`) match, list length is
   fixed, and invalid values fail loud exit 2 naming the variable/range without
   echoing the raw value. `promptpacket history` over the same repo/notes is
   byte-identical across repeated runs, shows the redacted placeholder and
   synthetic marker and never the raw fake key. The adversarial fixture
   (`adversarial/adversarial-packet.json`) renders/reads through
   `extract`/`review-table`/`history` as escaped/quoted inert data with
   `prompt-injection` findings and no emitted verdict; repeated runs are
   deterministic and the working tree, index, refs/notes/remotes and files
   (including a synthetic `docs/review.md`) are unchanged, with no
   `pwned-by-prompt.txt` created.

The workflow runs the matrix in the `cli-feature-canary` job (same-repo guard
`github.repository == 'Spoonsk/promptpacket'`, inherited read-only
`contents: read`, bounded job/step timeouts, `ubuntu-latest`, built
`dist/promptpacket` from the checkout, no `secrets.*`/`vars.*` in `if:`
expressions, triggers still `schedule`/`workflow_dispatch` only — never
`pull_request`/`pull_request_target`). The matrix is **not a required PR check**;
PR-gate layers 1–3 are unchanged. The job captures a sanitized bounded
single-line summary from `PROMPTPACKET_CANARY_SUMMARY_FILE` on **every** exit
path (PASS, SKIPPED, config error exit 2, FAIL/unexpected exit 1, simulated
failure) and exposes it as the job `summary` output; a manual dispatch with
`simulate_failure=true` fails the matrix too with the fixed value-free message
without touching target repos or credentials.

Cleanup runs in a `finally` block on success, assertion failure, timeout and
any exception: the single temporary work directory (with its temporary repos,
bare remotes, branches, notes and fixture builds) is removed even when a
scenario fails, and a cleanup failure turns a successful run into failure (exit
1). Nothing is written to the checkout or to any external repository.

### Local run and summary environment

Prerequisites: Python 3 (standard library only), `git`, and a built binary:

```bash
go build -trimpath -o dist/promptpacket ./cmd/promptpacket
PROMPTPACKET_BIN=dist/promptpacket python3 canary/cli_matrix.py
```

The matrix resolves `PROMPTPACKET_BIN` (default: `promptpacket` on PATH), uses
`python3`/the current interpreter and `git`, creates all local bare remotes and
scratch repositories inside a temporary directory, and needs no secrets or
network. Optional environment variables:

| Variable | Meaning |
| --- | --- |
| `PROMPTPACKET_BIN` | Built promptpacket binary (default `dist/promptpacket` in the workflow; PATH lookup locally). Missing binary is a config error (exit 2). |
| `PROMPTPACKET_CANARY_SUMMARY_FILE` | Optional path; the matrix writes one sanitized bounded single-line summary there on every exit path (same env as the live canary). |
| `PROMPTPACKET_CANARY_SIMULATE_FAILURE` | Truthy (`true`/`1`/`yes`/`on`, from the manual `simulate_failure` input) fails immediately with `canary: FAIL: simulated canary failure (manual dispatch input)` and the same summary, without touching credentials/targets. |
| `PROMPTPACKET_CLI_MATRIX_SKIP` | Optional local/verification clean skip: truthy prints `cli-feature-canary: SKIPPED: ...` and writes a skipped summary (exit 0). The workflow never sets it. |

Exit codes match the canary convention: `0` PASS or clean skip, `1` assertion/
tool failure, unexpected error or cleanup failure, `2` usage/config error
(missing binary). Limits: synthetic fixtures only (never real prompts/secrets);
local bare remotes only (no live forge/API exercise, PR comment pipeline, or
Azure DevOps leg — those stay in `canary/canary.py`); the matrix runs on Linux
`ubuntu-latest` in the workflow and also runs cross-platform locally. When a
file under `canary/fixtures/` changes (including its README), refresh both
canary targets' `canary-fixtures/` mirror before the next live canary run per
[Refreshing the canary target copies](#refreshing-the-canary-target-copies)
and record the verified run on issue #102.

## Exit codes and skip behaviour

| Code | Meaning | Output |
| --- | --- | --- |
| `0` | Pass, or cleanly skipped because forge/required env is absent | `canary: PASS: ...` or `CANARY SKIPPED: ...` |
| `1` | Assertion or tool/git/API failure (including timeout and cleanup failure) | `canary: FAIL: ...` (cleanup warnings on stderr) |
| `2` | Usage/config error: invalid forge, missing/malformed required value, credential-bearing URL, bad poll timeout/interval | `canary: error: ...` |
| `3` | Forge credential invalid/expired (Azure DevOps PAT or GitHub token) | `canary: CREDENTIAL ERROR: ...`, distinct loud message stating it is not a tool regression |

Skip-clean rules: if `PROMPTPACKET_CANARY_FORGE` is unset, prints
`CANARY SKIPPED: ...` and exits 0. If forge is `github` and
`PROMPTPACKET_CANARY_GITHUB_REPOSITORY` or `_TOKEN` is missing, or forge is
`azuredevops` and any of `_ORGANIZATION`, `_PROJECT`, `_REPOSITORY`, `_PAT` is
missing, likewise skip with exit 0; missing names are listed, never values.
An unrecognised forge value is a usage error (exit 2).

### PAT-expiry failure (distinct and loud)

Azure DevOps PATs expire (max ~1 year). Before any git/PR work the script makes
an authenticated preflight API call. HTTP `401`/`203` or an ADO sign-in/HTML
response (redirect to a login page) fails with exit code 3 and a message like:

```text
canary: CREDENTIAL ERROR: Azure DevOps PAT is expired or invalid (HTTP 401); this is a credential problem, not a tool regression. Rotate the PAT secret (PROMPTPACKET_CANARY_ADO_PAT) and re-run.
```

GitHub preflight HTTP `401`/`203` similarly fails loudly with exit code 3 and a
GitHub token invalid/expired message. This is never reported as a tool
regression.

## Environment variables

### Common

| Variable | Required | Default | Meaning |
| --- | --- | --- | --- |
| `PROMPTPACKET_BIN` | no | `promptpacket` | Built `promptpacket` binary (used by the org-rules scenario). The workflow builds `dist/promptpacket` and points here. |
| `PROMPTPACKET_CANARY_GO_BIN` | no | `go` | Optional Go binary used for the pinned target binary freshness preflight (`go version -m`). The workflow's `setup-go` step provides `go` on PATH; set this locally only when Go is not on PATH. |
| `PROMPTPACKET_CANARY_FORGE` | for live run | unset → skip | `github` or `azuredevops`. |
| `PROMPTPACKET_CANARY_POLL_TIMEOUT` | no | `300` | Seconds to wait for the PR comment marker. |
| `PROMPTPACKET_CANARY_POLL_INTERVAL` | no | `5` | Seconds between comment/thread polls. |
| `PROMPTPACKET_CANARY_SUMMARY_FILE` | no | unset (no summary file) | Path where `canary.py` (and the CLI feature matrix `cli_matrix.py`) writes one sanitized bounded single-line summary on every exit path (PASS, SKIPPED, config error exit 2, CREDENTIAL ERROR exit 3, FAIL/unexpected exit 1, simulated failure). The workflow captures it into the job `summary` output for the failure reporter. |
| `PROMPTPACKET_CANARY_SIMULATE_FAILURE` | no | unset/false | Passed from the manual `simulate_failure` dispatch input; when `true`/`1`/`yes`/`on`, `canary.py` and the CLI feature matrix `cli_matrix.py` fail immediately with the fixed value-free simulated-failure message and summary without touching target repos/credentials (verification only). |

### GitHub canary

| Variable | Required | Default | Meaning |
| --- | --- | --- | --- |
| `PROMPTPACKET_CANARY_GITHUB_REPOSITORY` | yes (live skip if missing) | — | Target canary repo `owner/repo`; workflow default `Spoonsk/promptpacket-canary`. |
| `PROMPTPACKET_CANARY_GITHUB_TOKEN` | yes (live skip if missing) | — | Token for the canary target repo and org-rules repo. **Not** the main repository's `GITHUB_TOKEN` (cannot cross repositories; token-created PRs do not trigger workflows). |
| `PROMPTPACKET_CANARY_GITHUB_API_URL` | no | `https://api.github.com` | API base URL (mock tests override). |
| `PROMPTPACKET_CANARY_GITHUB_GIT_URL` | no | `https://github.com/{repository}.git` | Git remote (mock/local bare repo tests override). |
| `PROMPTPACKET_CANARY_GITHUB_BASE_BRANCH` | no | `main` | PR base branch. |

### Azure DevOps canary

| Variable | Required | Default | Meaning |
| --- | --- | --- | --- |
| `PROMPTPACKET_CANARY_ADO_ORGANIZATION` | yes (live skip if missing) | — | Azure DevOps organization. |
| `PROMPTPACKET_CANARY_ADO_PROJECT` | yes (live skip if missing) | — | Test project. |
| `PROMPTPACKET_CANARY_ADO_REPOSITORY` | yes (live skip if missing) | — | Test repository. |
| `PROMPTPACKET_CANARY_ADO_PAT` | yes (live skip if missing) | — | Personal access token scoped to the test project only (see [PAT scopes](#pat-scopes)). |
| `PROMPTPACKET_CANARY_ADO_COLLECTION_URI` | no | `https://dev.azure.com/{organization}` | Collection URL. |
| `PROMPTPACKET_CANARY_ADO_GIT_URL` | no | `https://dev.azure.com/{org}/{project}/_git/{repository}` | Git remote (local bare repo tests override). |
| `PROMPTPACKET_CANARY_ADO_BASE_BRANCH` | no | `main` | PR target branch. |

### Org-rules canary scenario

| Variable | Required | Default | Meaning |
| --- | --- | --- | --- |
| `PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY` | for org scenario | unset → org scenario skipped, basic PR canary runs | Private rules repo `owner/repo`; workflow value `Spoonsk/promptpacket-canary-org-rules`. |
| `PROMPTPACKET_CANARY_ORG_RULES_TOKEN` | when live org repo uses HTTPS | falls back to `PROMPTPACKET_CANARY_GITHUB_TOKEN` | Read credential for the private rules repo. Workflow passes the same GitHub canary secret. |
| `PROMPTPACKET_CANARY_ORG_RULES_PATH` | no | `rules.json` | Repository-relative rules file path. |
| `PROMPTPACKET_CANARY_ORG_RULES_SOURCE` | local/test override | derived from repository as `https://github.com/{repository}.git` | Local bare/path or URL source override for local testing. Credential-bearing URLs/userinfo are rejected. |
| `PROMPTPACKET_CANARY_ORG_RULES_COMMIT` | only with source override | resolved from source `HEAD` | Full 40-character lowercase commit pin override (local tests). |
| `PROMPTPACKET_CANARY_ORG_RULES_SHA256` | only with source override | computed from file bytes at pin | `sha256:<64 lowercase hex>` digest override (local tests; must match bytes at the pinned commit). |

For live org rules the script clones/fetches the source with the token,
resolves `HEAD` commit and the rules file bytes, computes the sha256 digest,
and writes a committed pointer pinned to that exact commit/digest into the
throwaway branch's `.promptpacket.json` (preserving existing fields). The
source is validated to refuse embedded credentials/userinfo, query strings,
fragments and git remote-helper syntax before it can be written or printed.
When org-rules env is absent the script runs the basic PR-comment canary with a
direct synthetic note fixture and logs
`canary: org-rules sub-scenario SKIPPED: ...`.

## Canary synthetic fixtures and target mirror

The canonical **synthetic-only** fixture tree lives in this repository at
[`canary/fixtures/`](../canary/fixtures/README.md). Every fixture carries
synthetic markers only ("Synthetic"/"fake"/"CANARY-FIXTURE"/`CANARY-CAPTURE`/
`CANARYRULE_`, fake `sk-CORPUS...` markers, `example.invalid` URLs); never put
real prompts, credentials or personal data in them.

Both canary target repositories carry an exact LF-normalized mirror of the
whole tree under `canary-fixtures/` (same relative paths):

| Category | Canonical files (`canary/fixtures/...`) | Purpose / consumer |
| --- | --- | --- |
| Note entries | `notes/pr-present.json`, `notes/second-commit.json`, `notes/long-reasoning.json` | Live present-log PR (`<br>` + conditional `Origin` column), same-PR second-commit update, long-reasoning display-limit assertions (#102). |
| Orchestrator opt-in | `config/orchestrator-opt-in.promptpacket.json`, `config/orchestrator-local-session.txt` | `settings.orchestratorPromptCapture: true` + committed direct-child matcher and local exact-session config note (#102). |
| Capture providers | `capture/build_capture_fixtures.py`, `capture/opencode/*`, `capture/copilot-cli/*`, `capture/claudecode/*` | Synthetic OpenCode / Copilot CLI SQLite seeds and Claude Code JSONL transcripts with fake secret markers, malformed variants and runtime placeholders (`@REPO_ROOT@`, `@NOW_ISO@`, `@NOW_MS@`) rewritten by the builder (#102 CLI feature matrix). |
| Rules / corpus / policy | `rules/repo-rules.json`, `rules/rules-samples.txt`, `rules/corpus-pass.json`, `rules/corpus-fail.json`, `rules/org-policy.json` | Valid `promptpacket-rules/0.1` low-entropy rule + samples, custom corpus pass/fail gate fixtures, valid `promptpacket-policy/0.1` bounds (orchestrator opt-in forced off, reasoning-tail bound) (#102). Org-only rules stay in `Spoonsk/promptpacket-canary-org-rules` (`rules.json`). |
| Adversarial | `adversarial/adversarial-packet.json` | Exact mirrored copy of the synthetic adversarial packet fixture kept inert as data (#102). |

See [`canary/fixtures/README.md`](../canary/fixtures/README.md) for per-file
details, the `build_capture_fixtures.py` usage and the refresh mirror rule.
The tree-level drift preflight below rejects a missing or stale
`canary-fixtures/` file before any target branch/PR/note mutation. Issue #102
refreshed the fixture README's consumer/usage notes (the synthetic fixture data
files themselves are unchanged); because every file under `canary/fixtures/` is
mirrored, refresh both targets' `canary-fixtures/` mirror together with the next
live run as described under
[Refreshing the canary target copies](#refreshing-the-canary-target-copies).

## Target copy drift preflight (stale canary targets)

Before any target branch push, notes mutation or PR creation, `canary/canary.py`
clones the target base branch and compares the target repository's copies of
the example pipeline/helper against the upstream `examples/` files in this
checkout, **and** compares every file under this checkout's `canary/fixtures/`
against the target repository's `canary-fixtures/` mirror (the repository root
is resolved from the script path; the workflow checks out the whole
repository). Comparison is exact after normalizing line endings to LF (`\r\n`
-> `\n`), except for the documented target-copy adaptations and the recorded
upstream commit on the header line `# Upstream source: promptpacket examples/
...` (any recorded value is accepted by the copy comparison; the pinned binary
freshness preflight below requires a 40-hex commit).

| Forge target | Target file | Upstream example | Documented adaptation |
| --- | --- | --- | --- |
| GitHub `Spoonsk/promptpacket-canary` | `.github/workflows/promptpacket-pr-comment.yml` | `examples/github-actions/promptpacket-pr-comment.yml` | Header line recorded commit; env line `PROMPTPACKET_BIN: promptpacket` -> `PROMPTPACKET_BIN: bin/promptpacket` |
| GitHub `Spoonsk/promptpacket-canary` | `.github/promptpacket/upsert-pr-comment.py` | `examples/github-actions/upsert-pr-comment.py` | Exact copy (LF-normalized) |
| Azure DevOps `gastjosephj/Testing/basic-bio-page` main branch | `azure-pipelines/promptpacket-pr-comment.yml` | `examples/azure-devops/promptpacket-pr-comment.yml` | Header line recorded commit; `pool:` / `vmImage: ubuntu-latest` -> `pool: Default`; final helper invocation `python3 "${PROMPTPACKET_COMMENT_SCRIPT:-$BUILD_SOURCESDIRECTORY/azure-pipelines/upsert-pr-comment.py}" \` -> two-line Windows-agent fallback `if command -v python >/dev/null 2>&1; then python_bin=python; else python_bin=python3; fi` followed by `"$python_bin" "${PROMPTPACKET_COMMENT_SCRIPT:-$BUILD_SOURCESDIRECTORY/azure-pipelines/upsert-pr-comment.py}" \` |
| Azure DevOps `gastjosephj/Testing/basic-bio-page` main branch | `azure-pipelines/upsert-pr-comment.py` | `examples/azure-devops/upsert-pr-comment.py` | Exact copy (LF-normalized) |
| Both forges (fixture mirror) | `canary-fixtures/<relative path>` (every file under `canary/fixtures/`) | `canary/fixtures/<relative path>` | Exact copy (LF-normalized), no adaptation |

If any expected target file or `canary-fixtures/` mirror file is missing or
differs beyond those adaptations (for example an old target workflow without
`--table-only`, a stale helper or a changed comment, or a missing/stale
`canary-fixtures/notes/pr-present.json`), `canary.py` fails with exit code 1
before creating any throwaway branch/PR or mutating notes, and emits a clear
message naming the target. For an example copy:

```text
canary: FAIL: STALE CANARY TARGET: <forge> canary target repository <target> has out-of-date example copies: <relative path> (upstream example: examples/...) is missing or differs from the adapted upstream example. Refresh the canary target copies (and pinned binaries) per docs/canary.md (Refreshing the canary target copies section) and re-run.
```

For a fixture mirror file:

```text
canary: FAIL: STALE CANARY TARGET: <forge> canary target repository <target> has out-of-date canary fixtures: canary-fixtures/<relative path> (canary fixture: canary/fixtures/<relative path>) is missing or differs from the upstream canary fixture. Refresh the canary target copies and the canary-fixtures/ mirror (and pinned binaries) per docs/canary.md (Refreshing the canary target copies section) and re-run.
```

Cleanup still removes the temporary directory; no PR, branch or note is
created.

## Pinned target binary freshness preflight

Pinned target binary staleness is now detected before any branch/PR/note
mutation using Go build metadata (`go version -m <target binary>`), which works
cross-platform on the GitHub Linux binary and the Azure DevOps Windows `.exe`.
The preflight requires:

- the pinned module/package path to be `github.com/Spoonsk/promptpacket`
  (the target binary must be a PromptPacket build);
- the pinned binary (`bin/promptpacket` on the GitHub target,
  `bin/promptpacket.exe` on the Azure DevOps target) to embed
  `vcs.revision` equal to the 40-hex upstream commit recorded on the copied
  pipeline header line (`# Upstream source: promptpacket examples/ ...: <40-hex
  commit>`; the header line wording may vary as long as it carries that full
  40-hex commit), and `vcs.modified=false` (built from a clean checkout);
- the target's `setup-go` step provides the `go` toolchain on the runner
  (local runs need Go on PATH or `PROMPTPACKET_CANARY_GO_BIN`).

A revision mismatch (stale pinned binary), a dirty build (`vcs.modified=true`),
a missing binary, missing/unparseable Go build metadata, a build from another
module or a header line without a 40-hex recorded commit fails loudly as
`STALE CANARY TARGET` naming the forge, target repository, pinned binary path,
recorded upstream commit, the copied pipeline path and the `docs/canary.md`
refresh pointer; the temporary directory is removed and no PR, branch or note
is created. Refresh the pinned binaries together with the recorded 40-hex
commit header and target copies. Behaviour assertions (`<br>`/Origin/table
rendering, missing-log notice) also catch stale CLI behaviour even when the
metadata looks current.

A canary target binary with no or unreadable build metadata reports the
specific reason (missing binary, `go version -m` failure, missing Go module
metadata, missing VCS revision, unexpected module path) rather than a generic
copy-drift failure.

### Refreshing the canary target copies

When the drift/fixture/freshness preflight fails or `examples/` or
`canary/fixtures/` changes, refresh the target repositories together with their
pinned binaries:

1. **GitHub target (`Spoonsk/promptpacket-canary`)**:
   - copy `examples/github-actions/promptpacket-pr-comment.yml` to
     `.github/workflows/promptpacket-pr-comment.yml`, adapting only the header
     line (record the full 40-hex upstream commit, not a tag or placeholder)
     and `PROMPTPACKET_BIN` to `bin/promptpacket`;
   - copy `examples/github-actions/upsert-pr-comment.py` to
     `.github/promptpacket/upsert-pr-comment.py` (exact copy);
   - copy every file under `canary/fixtures/` unchanged (LF-normalized, same
     relative paths) to `canary-fixtures/` (for example
     `canary-fixtures/notes/pr-present.json`, `canary-fixtures/README.md`);
   - from a **clean checkout** of the recorded upstream commit, build and
     replace the pinned Linux binary (Go build VCS metadata must embed
     `vcs.revision=<recorded commit>` and `vcs.modified=false`):
     ```bash
     CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/promptpacket ./cmd/promptpacket
     ```
2. **Azure DevOps target (`gastjosephj/Testing/basic-bio-page`, `main`
   branch)**:
   - copy `examples/azure-devops/promptpacket-pr-comment.yml` to
     `azure-pipelines/promptpacket-pr-comment.yml`, adapting only the header
     line (full 40-hex upstream commit), `pool: Default` (self-hosted Windows
     agent) and the two-line Python fallback invocation;
   - copy `examples/azure-devops/upsert-pr-comment.py` to
     `azure-pipelines/upsert-pr-comment.py` (exact copy);
   - copy every file under `canary/fixtures/` unchanged (LF-normalized, same
     relative paths) to `canary-fixtures/`;
   - from a **clean checkout** of the recorded upstream commit, build and
     replace the pinned Windows binary:
     ```bash
     CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/promptpacket.exe ./cmd/promptpacket
     ```
3. Update the recorded upstream commit in each target file header (record the
   full 40-hex commit the pinned binary was built from; tags/placeholders are
   not accepted by the freshness preflight) and any target README note.
4. Verify the Azure DevOps pipeline definition variables:
   `PROMPTPACKET_BIN=bin/promptpacket.exe`, and `PROMPTPACKET_VIEW` unset or
   `table` (the canary asserts the table view, so `list` would fail the
   assertion); keep the automatic Build validation branch policy.
5. Commit and push the refreshed target copies, the `canary-fixtures/` mirror
   and binaries on the target base branches.
6. Run the **Canary** workflow manually (`workflow_dispatch`) or wait for the
   scheduled nightly run and confirm all three canary jobs pass
   (`github-canary` + `azure-devops-canary` drift/fixture/freshness preflights,
   present-log `<br>`/Origin scenario, same-PR second commit update,
   missing-log PR and org-rules scenario; plus `cli-feature-canary` built-binary
   CLI feature matrix); the next fully green run (all three jobs) also comments
   on and closes any open failure tracker issue.

The pinned binaries must be refreshed together with the copies and recorded
commit headers: the freshness preflight compares `vcs.revision`/`vcs.modified`
against the recorded 40-hex header, and the present-log `<br>`/`Origin` and
missing-log behaviour assertions also catch CLI/behaviour drift if an old
binary is left behind.

## PAT scopes and credentials

### Azure DevOps PAT

- Scope: **Code read/write** (push branch, push/update notes ref, delete
  throwaway branch) and **pull-request threads read/write** (create/abandon PR,
  read PR threads) on the **test project only**. Use a dedicated PAT, not a
  personal full-scope token. No GitHub credential can authenticate to Azure
  DevOps headlessly (GitHub sign-in there is interactive only; `GITHUB_TOKEN`
  is scoped to a GitHub repo), so a PAT secret is the mechanism; Entra
  managed-identity federation is a possible later upgrade, not v1.
- API authentication uses Basic `:PAT` (`Authorization: Basic base64(:PAT)`);
  git HTTP auth uses the PAT through an environment-only credential helper.
- Expiry: Azure DevOps PATs expire (max ~1 year). The preflight call turns
  `401`/`203`/HTML sign-in responses into the loud exit-code-3 failure above.
  Rotate the secret and re-run; never treat that failure as a PromptPacket
  regression.

### GitHub token

- Create a dedicated fine-grained PAT (or GitHub App installation token)
  limited to the canary targets, stored as the repository secret
  `PROMPTPACKET_CANARY_GITHUB_TOKEN`:
  - `Spoonsk/promptpacket-canary`: **Contents: read/write** (clone, push
    branch, push notes ref, delete branch), **Pull requests: read/write**
    (open/close PR, read issue comments), **Actions/Workflows: read** (inspect
    canary pipeline runs/status).
  - `Spoonsk/promptpacket-canary-org-rules` (private): **Contents: read**
    (authenticated org rules fetch).
  - `Spoonsk/promptpacket` itself: no write scope needed.
- **Not the main repository `GITHUB_TOKEN`.** The built-in `GITHUB_TOKEN`
  cannot cross repositories and PRs opened with it do not trigger other
  workflows (GitHub anti-recursion), so the target repo's #7 pipeline would
  never run and the comment could not be asserted. A token-created PR with a
  dedicated PAT/App token does trigger the canary repo workflow.
- Preflight `GET /repos/{owner}/{repo}` turns HTTP `401`/`203` into the loud
  exit-code-3 credential failure.

### Secret-safe git authentication

The script never embeds tokens in argv, URLs or committed/local repo config.
For HTTPS git operations it installs a credential helper via environment-only
git config (`GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n`) that
invokes `canary.py git-credential`; the helper reads a JSON credential table
from a child-only environment variable and answers Git's credential protocol on
stdout. Existing credential helpers are reset for that child process, and
`GIT_TERMINAL_PROMPT=0` prevents interactive hangs. All printed errors and
subprocess excerpts are passed through a scrubber that replaces configured
tokens (and their Basic encodings) with `[REDACTED]`.

## Secrets and variables table (repository configuration)

These are **not** added by this change; the workflow skips cleanly until the
maintainer adds them under Settings → Secrets and variables → Actions for
`Spoonsk/promptpacket`:

| Kind | Name | Used by | Purpose |
| --- | --- | --- | --- |
| Secret | `PROMPTPACKET_CANARY_GITHUB_TOKEN` | `github-canary`, `azure-devops-canary` (org rules token) | GitHub canary target + private org-rules read token (see scopes above). |
| Secret | `PROMPTPACKET_CANARY_ADO_PAT` | `azure-devops-canary` | Azure DevOps PAT scoped to Code read/write + PR threads on the test project only. |
| Variable | `PROMPTPACKET_CANARY_ADO_ORGANIZATION` | `azure-devops-canary` | Azure DevOps test organization. |
| Variable | `PROMPTPACKET_CANARY_ADO_PROJECT` | `azure-devops-canary` | Azure DevOps test project. |
| Variable | `PROMPTPACKET_CANARY_ADO_REPOSITORY` | `azure-devops-canary` | Azure DevOps test repository. |

The GitHub canary job also hardcodes the synthetic target repo defaults
(`PROMPTPACKET_CANARY_GITHUB_REPOSITORY=Spoonsk/promptpacket-canary`,
`PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY=Spoonsk/promptpacket-canary-org-rules`,
`_PATH=rules.json`) as workflow env defaults; secrets/variables are referenced
only in `env:`, never in `if:` expressions. The failure reporter job uses only
the workflow's built-in `GITHUB_TOKEN` (`${{ github.token }}`) with job-scoped
`issues: write` permission; it needs no extra repository secrets or variables.

## Workflow gating and non-required status

[`.github/workflows/canary.yml`](../.github/workflows/canary.yml):

- triggers: `schedule` (nightly UTC) + `workflow_dispatch` **only** — no pull
  request event trigger, no `pull_request_target`; no secrets/vars in `if:`
  expressions;
- same-repo guard on each job: `github.repository == 'Spoonsk/promptpacket'`
  (the three canary jobs use `if: github.repository == 'Spoonsk/promptpacket'`;
  the reporter uses `if: always() && github.repository == 'Spoonsk/promptpacket'`);
- main-repository permissions read-only: top-level `permissions: contents: read`;
  the three canary jobs (`github-canary`, `azure-devops-canary`,
  `cli-feature-canary`) keep only that read permission (no `issues: write` and
  no repository secrets needed), and only the reporter job adds job-scoped
  `issues: write` alongside `contents: read`;
- `concurrency` serialises canary runs; job/step timeouts bound runs;
- builds `dist/promptpacket` in each canary job; `github-canary` and
  `azure-devops-canary` run `python3 canary/canary.py`, and `cli-feature-canary`
  runs `python3 canary/cli_matrix.py` (no secrets/variables, offline synthetic
  fixtures, local bare remotes only); the reporter job runs
  `python3 canary/report_canary_failure.py` after all three canary jobs
  (`needs: [github-canary, azure-devops-canary, cli-feature-canary]`,
  `always()`);
- manual `workflow_dispatch` adds a boolean `simulate_failure` input (default
  `false`, documented below) for live verification of the failure path;
- is **not a required PR check**; fork PRs never receive these secrets. Layers
  1–3 (`go test ./...` etc.) are the required gate on every PR including forks.

Current live status: repository secrets/variables are configured under
`PROMPTPACKET_CANARY_*`; manual `workflow_dispatch` run `52352874120` passed both
the GitHub and Azure DevOps legs after the rename. Four scheduled nightly runs
failed after #66 because the target copies of the example pipeline/helper and
the pinned binaries had gone stale; issue #96 refreshed the targets and added
the target drift preflight and failure tracking above/below; issue #101 adds
the canonical fixtures/target mirror preflights, extended live edge-case
scenarios and pinned binary freshness preflight, and the orchestrator records
the latest verified manual run link on issue #101 after refreshing the targets
(earlier run link on issue #96); issue #102 adds the offline CLI feature canary
matrix job `cli-feature-canary` and its tracker integration (live verification
run link recorded on issue #102 after merge; the `canary/fixtures/README.md`
consumer note refresh requires refreshing the targets' `canary-fixtures/` mirror
before that run). The Azure DevOps test
project has an automatic Build validation branch policy (`promptpacket PR
comment (advisory)`) pointing at the test repo's adapted #7 pipeline copy
(`azure-pipelines/promptpacket-pr-comment.yml`, pipeline
`promptpacket-pr-comment-canary`, variable `PROMPTPACKET_BIN` ->
`bin/promptpacket.exe`, self-hosted agent `promptpacket-canary-local`).

## Canary failure tracking (automated tracker issue)

A reporter job, `canary-failure-reporter`, runs after all three canary jobs
(`needs: [github-canary, azure-devops-canary, cli-feature-canary]`,
`if: always() && github.repository == 'Spoonsk/promptpacket'`) and runs
`canary/report_canary_failure.py` (Python 3 standard library only). It is the
only job with job-scoped `issues: write` permission (alongside `contents: read`);
the canary jobs and top-level workflow permissions stay read-only
(`contents: read`), and secrets/variables are only referenced in `env:` lines,
never in `if:` expressions. The reporter authenticates with the workflow's
built-in `GITHUB_TOKEN` (`${{ github.token }}`) against `GITHUB_API_URL`.

- The tracker is a single issue titled `Live canary failing (automated tracker)`
  identified by the hidden body marker
  `<!-- promptpacket-canary-failure-tracker -->`. The reporter lists repository
  issues (`state=all`, paginated, skipping pull requests) and never creates a
  duplicate tracker.
- If any canary job result is `failure`, the reporter creates the tracker
  issue, or updates the existing tracker body and reopens it if it was closed.
  The body names the failing forge/job(s) (including the `cli-feature-canary`
  CLI feature matrix) and their result(s), includes the value-free bounded
  per-job summary (scanning `GITHUB_CANARY_*`, `AZURE_DEVOPS_CANARY_*` and
  `GITHUB_CLI_FEATURE_CANARY_*`; never raw logs, tokens or secrets), links the
  failing workflow run, and gives recovery instructions:
  - inspect the failed run log;
  - if the summary reports `STALE CANARY TARGET`, refresh the target copies per
    the refresh procedure above;
  - if it reports `CREDENTIAL ERROR` (exit code 3), rotate the relevant
    `PROMPTPACKET_CANARY_*` secret/variable;
  - if `cli-feature-canary` failed, inspect the value-free scenario line in the
    run log (no credentials/target repositories are involved; local bare
    remotes live in the runner temp directory and are removed);
  - re-run the **Canary** workflow manually or wait for the schedule;
  - the next fully green run comments on and closes the issue.
  The body links `docs/canary.md`.
- If all three canary jobs are `success`, the reporter comments on an open
  tracker issue with the green run link and closes it (`state: closed`,
  `state_reason: completed`); with no tracker issue or an already closed
  tracker it does nothing. A successful run never leaves a stale open tracker.
- If results are `skipped`/`cancelled` (neither failure nor all three success),
  it is a no-op and never opens a false failure issue.

Each canary job captures a value-free single-line summary written by
`PROMPTPACKET_CANARY_SUMMARY_FILE` on every exit path (PASS, SKIPPED, config
error exit 2, CREDENTIAL ERROR exit 3, FAIL/unexpected exit 1, simulated
failure), strips newlines and exposes it as the job output `summary` (preserving
the original step exit code, so a failed canary job stays failed; if an earlier
build step fails the summary may be empty). The summary is secret-scrubbed and
bounded (400 characters). The reporter scrubs the token again, collapses
newlines and bounds the summary it posts.

### Manual failure-path verification (`workflow_dispatch` `simulate_failure`)

The `Canary` workflow adds a `workflow_dispatch` boolean input
`simulate_failure` (default `false`). When dispatched with
`simulate_failure=true`, each canary job (including `cli-feature-canary`) fails
immediately with the fixed value-free message and summary
`canary: FAIL: simulated canary failure (manual dispatch input)` (through
`PROMPTPACKET_CANARY_SIMULATE_FAILURE`), without touching target repositories,
credentials or the CLI matrix fixtures; the reporter then creates/updates the
tracker issue. A following normal `Canary` dispatch (or scheduled run) with all
three jobs passing comments the green run link on the tracker and closes it.
This input is for verification of the failure path only; scheduled runs use the
default `false`.

## Org-rules canary repo

- Private repository: `Spoonsk/promptpacket-canary-org-rules` (synthetic
  rules only; holds `rules.json` + README; no Actions needed).
- Pinned contents (main commit):
  `16c22e99063f7c95adfe3b08f84950c6a0c70f5f`, `rules.json` size 182 bytes,
  sha256 `e4f47aae914183a22cf8bd84dd82f4c8b7afef573c7f70d0069a588038697e28`.
  Rule: `canary-org-only-token`, pattern `ORGONLY_[A-Za-z0-9]{12,}`, type
  `token`.
- Success scenario on the throwaway branch:
  1. write `.promptpacket.json` preserving existing fields with the pinned
     `orgRules` pointer;
  2. run built `promptpacket init --no-review-skill --accept-public-repo <display>`
     in the clone with safe git auth for the private rules fetch; assert exit
     0, no `NOT IN FORCE` warning, cache files installed and matching digest;
  3. write a synthetic pending entry whose prompt contains the documented
     `ORGONLY_FAKE1234567890` marker and a low-entropy org-only marker
     `ORGONLY_FAKEAAAAAAAA`; commit via the installed hooks;
  4. assert the note under `refs/notes/promptpacket` contains
     `[REDACTED:token]`, contains no raw org markers, and the PR comment shows
     the redacted token placeholder (`[REDACTED:token]`, rendered in escaped
     markdown table cells as `\[REDACTED:token\]`; the assertion accepts the
     raw placeholder or its escaped rendered form) and no raw marker.

  **Why two synthetic markers?** Built-in entropy rules run first and always
  win overlaps: they redact the high-entropy `ORGONLY_FAKE1234567890` as
  `[REDACTED:secret]`. The low-entropy `ORGONLY_FAKEAAAAAAAA` is left untouched
  by built-ins and is only caught by the org rule, producing
  `[REDACTED:token]` — so the assertion proves the org-only layer was actually
  in force rather than passing because of built-ins. Both raw markers must be
  absent from the note and PR comment.
- Failure/loud-warning scenario (no PR): a separate temp clone gets a stale
  pin (all-zero commit) and runs `init` with the same org rules source. `init`
  must stay warn-only exit 0 but print the loud
  `ORG REDACTION RULES ARE NOT IN FORCE` warning, and no org cache files may
  be installed.

## How to run locally against your own org/repo

Requirements: Python 3 (standard library), `git`, and a built binary (for the
org-rules scenario):

```bash
go build -o dist/promptpacket ./cmd/promptpacket
```

Use a **dedicated test repo** with synthetic fixtures only and a throwaway
token/PAT. Never echo a token into shell history/logs or commit it; supply it
through a secret/env source. Point the script at your own values:

```bash
# GitHub example (bash)
export PROMPTPACKET_BIN="$PWD/dist/promptpacket"
export PROMPTPACKET_CANARY_FORGE=github
export PROMPTPACKET_CANARY_GITHUB_REPOSITORY="<owner>/<your-canary-repo>"
export PROMPTPACKET_CANARY_GITHUB_TOKEN="$YOUR_CANARY_TOKEN"   # from a secret manager/env; never commit/echo
# optional org rules repo (omit to run the basic note fixture and log skipped org-rules sub-scenario):
export PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY="<owner>/<your-private-rules-repo>"
export PROMPTPACKET_CANARY_ORG_RULES_PATH="rules.json"
python3 canary/canary.py
```

```bash
# Azure DevOps example (bash)
export PROMPTPACKET_BIN="$PWD/dist/promptpacket"
export PROMPTPACKET_CANARY_FORGE=azuredevops
export PROMPTPACKET_CANARY_ADO_ORGANIZATION="<your-org>"
export PROMPTPACKET_CANARY_ADO_PROJECT="<your-project>"
export PROMPTPACKET_CANARY_ADO_REPOSITORY="<your-test-repo>"
export PROMPTPACKET_CANARY_ADO_PAT="$YOUR_TEST_PROJECT_PAT"  # from a secret manager/env; never commit/echo
python3 canary/canary.py
```

The target repo must already contain the copied #7 example pipeline (and for
GitHub, the pinned `bin/promptpacket` the example expects; for ADO, a
pipeline with an automatic Build validation branch policy on the target
branch), because the canary asserts the comment that pipeline posts. Local
tests override `PROMPTPACKET_CANARY_GITHUB_GIT_URL` /
`PROMPTPACKET_CANARY_ADO_GIT_URL` and API URLs to use local bare repos and
mock HTTP servers; a developer debugging locally can also override those URLs
and the org-rules source/commit/sha256 envs.

## Cleanup (always attempted)

Cleanup runs in a `finally` block on success, assertion failure, timeout,
credential error after PR creation and any exception; cleanup failures are
reported as `canary: cleanup warning: ...` and turn a successful run into
failure (exit 1). One canary run can create multiple throwaway
branches/PRs/commits (present-log PR + second commit, missing-log PR and the
org-rules PR); cleanup tracks all of them and always attempts:

1. Close every created PR (GitHub `PATCH
   /repos/{repo}/pulls/{n}` state `closed`) or abandon every created PR (Azure
   DevOps `PATCH .../pullRequests/{id}` status `abandoned`).
2. Fetch `refs/notes/promptpacket` from the target remote first, remove only
   the canary commits' notes with `git notes --ref=refs/notes/promptpacket
   remove`, then push the updated notes ref if other notes remain; if no notes
   remain, delete the remote notes ref. Unrelated notes are preserved.
3. Delete every throwaway remote branch (`refs/heads/canary/...`).
4. Remove the temporary work directory (including org-rules resolution/bad-pin
   clones).

If cleanup cannot complete (for example a credentials failure during cleanup),
the warnings are value-free and the original failure exit code is preserved;
otherwise the run fails if any cleanup step failed.

## Prerequisites and limitations

- **GitHub target repo:** public synthetic canary repo
  `Spoonsk/promptpacket-canary` with the copied #7 GitHub Actions example
  workflow, the `canary-fixtures/` mirror and `bin/promptpacket`. Public keeps
  Actions minutes free; keep interaction limits on. The token must be a
  dedicated cross-repo PAT/App token, not `GITHUB_TOKEN`. Token-created PRs must
  be able to trigger the target workflow (anti-recursion does not apply to
  PAT/App tokens).
- **Azure DevOps target:** test org/project/repo with the copied #7 example
  pipeline, `azure-pipelines/` copies, `canary-fixtures/` mirror and pinned
  `bin/promptpacket.exe`. Because Azure Repos Git does not support YAML `pr:`
  triggers, configure an **automatic Build validation branch policy** on the
  target base branch pointing at the example pipeline so PR creation queues the
  pipeline and populates `System.PullRequest.*` variables. Grant the project
  **Build Service** identity permission to contribute to pull requests
  (otherwise the comment upsert returns 403). PAT scoped to Code read/write + PR
  threads on the test project only. The project also needs a Microsoft-hosted
  parallel job (billing or free grant) or a self-hosted agent; if it has no
  hosted parallelism, adapt `pool` in your copy to a self-hosted pool and
  provision a binary for that agent's OS. Authorize the pipeline for the
  agent-pool queue when using a non-default queue.
- **Go toolchain:** the pinned binary freshness preflight runs
  `go version -m` against the target binary. The `Canary` workflow's
  `setup-go` step provides Go; local runs need `go` on PATH or
  `PROMPTPACKET_CANARY_GO_BIN` set.
- **Private org-rules repo:** `Spoonsk/promptpacket-canary-org-rules` exists
  (renamed/re-provisioned under PromptPacket identifiers) with the synthetic
  rules fixture; the live workflow secret needs read access to it. Auth over
  HTTPS relies on the credential helper; SSH sources would
  rely on the runner's SSH agent/keys (documented but not the default).
- **CLI feature matrix prerequisites:** Python 3 standard library only (no
  third-party packages/network), `git`, and the built `dist/promptpacket`
  binary (`PROMPTPACKET_BIN`). The workflow job runs `ubuntu-latest` with
  `actions/checkout@v7` + `actions/setup-go@v7` + `go build`; no repository
  secret or variable is referenced. Local runs create local bare remotes inside
  a temporary directory only; see
  [CLI feature canary matrix](#cli-feature-canary-matrix-issue-102).
- **Synthetic fixtures only:** fixture prompt/model/session/tokens are
  synthetic markers; never put real secrets or real prompts in the canary
  target repos or the `canary-fixtures/` mirror.
- **Base branch:** defaults to `main`; override with the `_BASE_BRANCH` envs if
  your test repo differs.
- **Live status:** repository secrets/variables are configured under
  `PROMPTPACKET_CANARY_*` and post-rename manual `workflow_dispatch` run
  `52352874120` passed both forge legs; after four scheduled nightly runs
  failed following #66 on stale target copies, issue #96 refreshed the canary
  targets and added the drift preflight and failure tracking. Issue #101 adds
  the canonical `canary/fixtures/` tree and target `canary-fixtures/` mirror
  preflight, the present-log `<br>`/Origin, same-PR second-commit and
  missing-log live scenarios, multi-PR/branch cleanup and the pinned binary
  freshness preflight; the orchestrator records the latest verified manual run
  link on issue #101 after refreshing the targets and verifying the live run
  (earlier run links on issue #96). Issue #102 adds the offline CLI feature
  canary matrix job `cli-feature-canary` and its tracker integration (the
  orchestrator records the latest verified manual run link on issue #102 after
  refreshing the targets; earlier run links on issue #101/#96). The canary
  tests in `canary/` cover skip, bad forge, GitHub/ADO mock success and failure
  cleanup, PAT-expiry exit code 3, org-rules success redaction by the org-only
  rule and bad-pin loud warning, target copy and `canary-fixtures/` mirror
  drift preflight (stale/missing files and allowed CRLF/header variations),
  pinned binary freshness preflight (matching metadata, revision mismatch, dirty
  `vcs.modified=true`, missing build metadata, module mismatch, missing
  binary, unreadable non-Go binary), the present-log `<br>`/Origin assertions
  (old comment without `<br>`/Origin fails), same-PR second-commit in-place
  update/no duplicate comment (duplicate marker or changed comment id fails),
  missing-log notice/`missing` state assertions (wrong notice/state body
  fails), multi-PR/branch cleanup after mid-scenario failure, canonical
  fixture validation/rendering (`canary/fixtures_test.go`), the CLI feature
  matrix against the built binary (capture providers, orchestrator opt-in,
  hooks/publication, config/doctor/uninstall/rules, review-table display limits,
  deterministic history, adversarial inertness), matrix summary file and
  simulated/config-error/unexpected/skip exit paths, matrix cleanup on failure,
  token/prompt non-leak, summary file exit paths, simulated failure, the failure
  reporter mock HTTP tests (create/update/reopen/green close/no-op/pagination/PR
  skip/sanitize/auth failure, three canary jobs including matrix failure), and
  workflow structure/PyYAML and Python syntax without network access.
