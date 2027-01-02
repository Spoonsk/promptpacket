# ADR 0012: Testing and live canary strategy

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2027-01-01); amended (2027-01-02); amended (2027-01-02)

## Context

PromptPacket depends on real git behavior across versions and platforms, real
forge APIs (GitHub Actions/Azure DevOps) for PR-comment pipelines, redaction
behavior that must not regress, and external credentials for a live canary. CI
must be fast, deterministic and safe for fork PRs without secrets, while still
catching forge/API drift and credential expiry.

Issue #11 defined a four-layer testing strategy and an env-driven, secret-gated
live canary. Detailed layer definitions, golden fixtures, canary variables,
credential scopes, cleanup and current live status live in
[integration-testing.md](../integration-testing.md),
[canary.md](../canary.md), `.github/workflows/ci.yml` and
`.github/workflows/canary.yml`.

## Decision

### Four layers; layers 1–3 are the required PR gate

1. **Fixture prompts + golden outputs** — synthetic capture fixture entries
   (fake sessions/passwords/connection strings/provider keys marked synthetic)
   through schema validation, redaction, canonical note-container encoding and
   git-notes attachment, compared byte-for-byte with checked-in goldens for the
   note container, trailers and value-free redaction summary; a legacy
   `promptpacket-log/0.1` fixture pins old-log compatibility. Golden updates
   are manual and reviewed (`PROMPTPACKET_UPDATE_GOLDEN=1`), never automatic in
   CI. The synthetic redaction corpus (secret-bearing prompts plus near-misses)
   runs on every PR and the catch-rate report runs in CI; the trusted threshold
   is the maintainer's call, not auto-enforced; every wild miss becomes a
   permanent corpus case.
2. **Ephemeral git repos** — real local temp git repos with real `git` and the
   built binary, isolated git config, no network: init wiring/hooks/dry-run/
   idempotence, commit attach/spool, amend/rebase/squash, fresh-clone notes
   fetch, merge squash, extractor states, branch attribution cases/legacy 0.1,
   commit-path benchmark fixture/latency reporting, hard timeout safety, and
   no-network proof/AST audit.
3. **Stubbed forge API** — local `httptest` servers for GitHub and Azure DevOps
   comment helpers assert exact payload/upsert, marker matching, pagination,
   missing/empty-log notices, token non-leak, real-log rendering into comment
   payload, and example YAML/helper structural/syntax checks. No recorded
   fixtures and no live forge calls; recorded responses are avoided because
   local stubs are deterministic and layer 4 catches real forge drift.

Layers 1–3 run in `go test ./...` on Linux and Windows on **every PR, including
forks**, with no secrets. The PR gate `.github/workflows/ci.yml` runs `go build
./...`, `go vet ./...`, `go test ./...`, the commit-path latency benchmark
reporting step (no tight wall-clock failure threshold), the redaction corpus
report, `gofmt -l .` on Linux and cross-compilation. Local PR-gate commands are
documented in [integration-testing.md](../integration-testing.md).

### Layer 4 — live canary is secret-gated and not a PR check

- One env-driven Python 3 standard-library canary script
  (`canary/canary.py`) runs nightly `schedule` and manual `workflow_dispatch`
  only, never as a required PR check. Reasons: fork PRs cannot receive secrets;
  creating real PRs/branches can spam external test orgs and burn Azure
  pipelining minutes; an external service as a required check makes forge
  flakiness merge-blocking for unrelated changes.
- The workflow uses a same-repo guard, read-only main-repository permissions
  (`contents: read`), a single-run concurrency group and step timeouts.
  `pull_request_target` with secrets against untrusted fork code is never used.
- Targets: dedicated public GitHub canary repo (`Spoonsk/promptpacket-canary`,
  synthetic fixtures only; its copy of the #7 GitHub example pipeline and pinned
  binary live there), an Azure DevOps test project with the #7 ADO example
  pipeline, and a private synthetic org-rules canary repo exercising the
  authenticated org fetch/pin/cache/hook redaction path plus a stale-pin loud
  warning. Canary clones/PRs/branches use throwaway branches and always clean
  up during a `finally` block: close/abandon PR, remove only canary commit notes
  then push/delete the notes ref preserving unrelated notes, delete the
  throwaway branch, remove temp dirs; cleanup failure turns success into exit 1.
- Secrets and token hygiene: the GitHub target credential is a dedicated
  cross-repo canary token/PAT, never the main repo's `GITHUB_TOKEN`; Azure
  DevOps PAT is scoped to the test project only and expires periodically. Tokens
  are never in argv, URLs, config or printed output; output is scrubbed; secrets
  are referenced via env only, never in `if:` expressions. Missing required env
  skips cleanly with exit 0 (`CANARY SKIPPED`); invalid forge/config exits 2;
  expired/invalid credentials exit 3 with a loud distinct message stating it is
  a credential problem, not a tool regression; assertion/tool/API/cleanup
  failures exit 1. The canary's local mock/local-bare-repo tests run in the
  normal PR gate and never touch the network.
- Every canary fixture is synthetic marker data ("Synthetic"/"fake" prompts,
  models, sessions, tokens); real prompts are never stored.

### Current verification scope

The live canary workflow is implemented and secret-gated. The pre-rename manual
`workflow_dispatch` run (`52188878370`) passed both legs under the retired
identifiers and is historical evidence only. After the PromptPacket
identity/rename, the canary target repos, provisioned binaries, repository
secrets/variables (`PROMPTPACKET_CANARY_*`) and Azure DevOps testbed
pipeline/agent were re-provisioned; post-rename manual `workflow_dispatch` run
`52352874120` (PR #60 head `bfe06ea`) passed both the GitHub and Azure DevOps legs
including the private org-rules fetch/redaction scenario. The first scheduled
nightly firing on the renamed repo was not yet observed at that decision point
(subsequent scheduled runs failed on stale canary target copies; see the
2027-01-01 amendment below and [canary.md](../canary.md)). Layers 1–3 are green
in PR CI. Known deferred items (capture watermark fixture/stale-watermark
fixture) remain tracked on #27/#29.

## Consequences

- Every PR and fork gets deterministic, offline checks across Linux and Windows;
  no contributor needs credentials to run the required gate.
- Live forge drift, auth and pipeline changes are caught by an optional schedule/
  manual canary without making unrelated PRs merge-blocking, and cleanup keeps
  external test repos tidy.
- A real regression in redaction, schema encoding, hooks, notes or pipeline
  payloads fails layer 1–3 before merge; layer 4 failures are clearly
  distinguished from credential-expiry (exit 3) and skip cleanly when
  unconfigured.
- Canary secrets are maintainer-managed and environment-driven; no maintainer
  personal values are baked into the script or repo.

## Decision record

- Status: **Accepted** (2026-12-28), consolidating: testing strategy and canary
  decision in issue #11 (2026-12-26, secret-gated now/secrets later maintainer
  decision, public canary repo switch 2026-12-27); implementation PR #24;
  pipeline fix/live status PR #36; redaction corpus/report in issue #1 / PR #16;
  golden fixture suite in PR #24; legacy-0.1 golden compat fixture in issue #25 /
  PR #33; ephemeral-git/commit-path/no-network tests in issues #26/#27 / PRs
  #34/#35.
- Amendment (2026-12-28): PromptPacket identity/rename (ADR 0014, issue #59,
  PR #60). The pre-rename manual run `52188878370` is historical; post-rename
  manual `workflow_dispatch` run `52352874120` passed both forge legs after
  target repos, provisioned binaries, `PROMPTPACKET_CANARY_*` secrets/variables
  and the Azure DevOps testbed pipeline/agent were re-provisioned; the first
  scheduled nightly firing on the renamed repo remains to be observed. See
  [canary.md](../canary.md).
- Evidence: issues #1, #11, #25, #26, #27, #44, #45, #96; PRs #16, #24, #33,
  #34, #35, #36; [integration-testing.md](../integration-testing.md),
  [canary.md](../canary.md), `.github/workflows/ci.yml`,
  `.github/workflows/canary.yml`, `canary/`.
- Related: [ADR 0003](0003-redaction-security-model-and-immutable-floor.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0011](0011-strict-parsing-and-value-free-diagnostics.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md),
  [ADR 0014](0014-promptpacket-product-identity-and-rename.md).

## Amendments

### 2026-12-29 — npm thin wrapper tests and dry-run packaging in PR CI (issue #44)

- `.github/workflows/ci.yml` adds an `npm-wrapper` job on Ubuntu and Windows
  running the npm thin-wrapper Node test suite (`node --test` in `npm/`),
  `npm pack --dry-run` and
  `node npm/scripts/publish.mjs --tag v0.2.0 --check-only` (staging/pack
  verification with no registry call). Tests are offline and use synthetic
  fake binaries/checksums plus injected fetch/spawn seams; no real tokens or
  secrets are referenced in PR CI and no live npm publish runs on PRs, forks or
  CI pushes.
- The npm publish path itself runs only in the release workflow
  (`publish-npm` job, tag push/manual dispatch, same-repo guard); its
  credential boundary (`NPM_TOKEN` env-only/redacted, optional OIDC trusted
  publishing, clean skip without credentials) is recorded in the ADR 0009
  2026-12-29 amendment. Layer 4 live canary credential policy is unchanged.
- Evidence: issue #44; `npm/`; `.github/workflows/ci.yml`; `.github/workflows/release.yml`;
  [integration-testing.md](../integration-testing.md);
  [release-process.md](../release-process.md#npm-publish-automation-issue-44).

### 2026-12-29 — pip thin wrapper tests and dry-run packaging in PR CI (issue #45)

- `.github/workflows/ci.yml` adds a `pypi-wrapper` job on Ubuntu and Windows
  running the pip thin-wrapper stdlib `unittest` suite in `python/`
  (`python -m unittest discover -s tests`), installing `build`/`twine`, and
  running `python scripts/publish.py --tag v0.2.0 --check-only` (stage, build
  sdist/wheel, verify contents and `twine check`, no PyPI call or credentials).
  Tests are offline and use synthetic fake binaries/checksums and injected
  HTTP/process seams; the synthetic fake Go binary e2e forwarding tests skip if
  the Go toolchain is absent. No real tokens/secrets are referenced in PR CI
  and no live PyPI publish runs on PRs, forks or CI pushes.
- The PyPI publish path itself runs only in the release workflow (`publish-pypi`
  job, tag push/manual dispatch, same-repo guard, environment `pypi`); its
  credential boundary (`PYPI_API_TOKEN` env-only/redacted, OIDC trusted
  publishing preferred, clean skip without credentials, existing-version guard)
  is recorded in the ADR 0009 2026-12-29 PyPI amendment. Layer 4 live canary
  credential policy is unchanged.
- Evidence: issue #45; `python/`; `.github/workflows/ci.yml`;
  `.github/workflows/release.yml`; [integration-testing.md](../integration-testing.md);
  [release-process.md](../release-process.md#pypi-publish-automation-issue-45).

### 2027-01-01 — canary target drift preflight/refresh and failure tracking (issue #96)

- **Target copy drift preflight and refresh policy:** before any target branch
  push, notes mutation or PR creation, the live canary compares the cloned
  target repository's copies of the example pipeline/helper against this
  repository's `examples/` files (LF-normalized exact match, allowing only the
  documented target-copy adaptations and any recorded upstream commit on the
  `# Upstream source: promptpacket examples/ ...` header line: GitHub
  `PROMPTPACKET_BIN: bin/promptpacket`; Azure DevOps `pool: Default` and the
  two-line Windows-agent Python fallback invocation). Missing or stale copies
  fail loudly (`STALE CANARY TARGET` naming the forge, target repository,
  relative target path, upstream example path and the `docs/canary.md` refresh
  section (`Refreshing the canary target copies`)) before any throwaway branch/PR/notes mutation; cleanup still removes
  temp state. Pinned binaries are refreshed together with the target copies;
  pinned binary staleness is not content-compared by the preflight because the
  canary assertion itself catches CLI/behaviour drift. Refresh procedure, target
  repos (`Spoonsk/promptpacket-canary`, `gastjosephj/Testing/basic-bio-page`
  `main` branch `azure-pipelines/`), build commands and ADO pipeline variable
  checks (`PROMPTPACKET_BIN=bin/promptpacket.exe`, `PROMPTPACKET_VIEW` unset or
  `table`) are documented in [canary.md](../canary.md).
- **Failure surfacing policy:** a third reporter job
  (`canary-failure-reporter`) runs after both canary jobs
  (`needs: [github-canary, azure-devops-canary]`), same-repo guarded
  (`always() && github.repository == 'Spoonsk/promptpacket'`), with job-scoped
  `contents: read` + `issues: write` permissions only (the canary jobs and
  top-level permissions stay `contents: read`; no secrets/vars in `if:`
  expressions). It maintains a single automated tracker issue titled
  `Live canary failing (automated tracker)` with hidden marker
  `<!-- promptpacket-canary-failure-tracker -->`: a failing canary run creates
  or updates/reopens it with value-free per-job summaries, failing run link and
  value-free diagnostics/recovery steps; a fully green run comments the green
  run link and closes it (`state: closed`, `state_reason: completed`); skipped/
  cancelled runs are a no-op; no duplicate trackers. Each canary job writes a
  sanitized bounded single-line summary via `PROMPTPACKET_CANARY_SUMMARY_FILE`
  on every exit path and exposes it as a job output. A manual
  `workflow_dispatch` boolean `simulate_failure` input (default false;
  verification only) fails each canary job immediately with a fixed value-free
  message/summary without touching target repos/credentials to exercise the
  failure path. The canary remains nightly/manual and **not a required PR
  check**; the PR gate layers 1–3 are unchanged. The workflow still never runs
  from `pull_request`/`pull_request_target`.
- Evidence: issue #96; `canary/canary.py`, `canary/report_canary_failure.py`,
  `canary/canary_test.go`, `.github/workflows/canary.yml`, `docs/canary.md`,
  [integration-testing.md](../integration-testing.md).

### 2027-01-02 — canary synthetic fixtures, live forge edge cases and pinned binary freshness (issue #101)

- **Canonical synthetic fixture tree and target mirror:** the public
  repository owns a synthetic-only fixture tree under `canary/fixtures/`
  (documented in `canary/fixtures/README.md`): note-container fixtures
  (`notes/pr-present.json` with a multi-line human prompt plus a
  `promptOrigin: "orchestrator"` direct-child entry and `parentId`,
  `notes/second-commit.json`, `notes/long-reasoning.json`), an orchestrator
  opt-in repo config/rules fixture and local exact-session note
  (`config/`), capture-provider seeds/templates for OpenCode, Copilot CLI and
  Claude Code with a runtime placeholder builder and malformed variants
  (`capture/`), valid custom rules/samples/corpus pass-fail/org-policy fixtures
  (`rules/`), and an exact mirrored copy of the adversarial packet fixture
  (`adversarial/`). Every fixture is synthetic marker data only; never real
  prompts, credentials or personal values. Both canary target repositories
  must carry an exact LF-normalized mirror of every file under
  `canary/fixtures/` at the same relative paths under `canary-fixtures/`.
  The target copy drift preflight now also requires every `canary-fixtures/`
  mirror file to be present and LF-normalized exact, failing loudly
  (`STALE CANARY TARGET` naming forge, target repository, relative target path
  `canary-fixtures/...`, upstream path `canary/fixtures/...` and the
  `docs/canary.md` refresh pointer) before any branch/PR/notes mutation;
  refresh copies the fixture tree unchanged alongside the example copies and
  pinned binaries. The same fixture conventions are the input for the
  follow-up #102 CLI feature matrix.
- **Extended live forge edge-case coverage (GitHub and Azure DevOps):** each
  live run now exercises, per forge, (1) a present-log PR built from
  `notes/pr-present.json` (runtime-safe timestamps) asserting the single
  marker comment shows `Log state: **present**`, both synthetic entry markers,
  repository-emitted `<br>` line breaks for prompt newlines with a literal
  `<br>` input escaped as `&lt;br&gt;` data, and the conditional `Origin`
  column with `human`/`orchestrator` cells (an old pinned binary lacking
  `<br>`/Origin support fails); (2) a same-PR second commit from
  `notes/second-commit.json` whose updated comment must reuse the same comment
  identity in place (GitHub comment `id`; ADO same thread/comment id) showing
  both entries with no duplicate marker comment; (3) a second throwaway
  branch/PR with a commit and no prompt note, asserting exactly one marker
  comment with the explicit `**No prompt log attached**` notice and
  `Log state: **missing**` state and no present-fixture markers; and (4) the
  existing org-rules scenario, preserved and run after/alongside the basic
  scenarios. State and cleanup support multiple throwaway branches/PRs/commits
  in one run: cleanup closes/abandons every created PR, removes only canary
  commits' notes (preserving unrelated notes), deletes every throwaway branch
  and removes temp dirs, including on mid-scenario failure. Mock GitHub/ADO
  APIs simulate the multi-step comment workflow (creation, in-place update on
  the same id, polling ordering) and tests cover old comments lacking
  `<br>`/Origin, wrong missing-log notice/state bodies, duplicate/changed
  comment ids on second commit, multi-PR/branch/note cleanup on failure and
  token non-leak.
- **Pinned target binary freshness preflight:** before any branch/PR/notes
  mutation, the canary inspects Go build metadata (`go version -m` on the
  pinned target binary; `bin/promptpacket` on GitHub, `bin/promptpacket.exe`
  on Azure DevOps) and requires the module/package path
  `github.com/Spoonsk/promptpacket`, embedded `vcs.revision` equal to the
  40-hex upstream commit recorded on the copied example pipeline header line
  `# Upstream source: promptpacket examples/ ...: <40-hex commit>`, and
  `vcs.modified=false`. Stale revision, dirty build (`vcs.modified=true`),
  missing binary, missing/unparseable build metadata or module mismatch fail
  loudly as `STALE CANARY TARGET` naming forge, target repository, pinned
  binary path, recorded commit, copied pipeline path and the `docs/canary.md`
  refresh pointer; cleanup removes temp state only and no PR/branch/note is
  created. The Go toolchain is a runner/local prerequisite (`setup-go`
  provides it in the workflow; `PROMPTPACKET_CANARY_GO_BIN` optional local
  override). Refresh records full 40-hex upstream commits and rebuilds pinned
  binaries from a clean checkout at that commit; behaviour assertions
  (`<br>`/Origin/missing-log) also catch stale CLI behaviour. No
  secret-handling, credential-scope or network-boundary change; the canary
  remains nightly/manual and not a required PR check, and PR-gate layers 1–3
  are unchanged.
- Evidence: issue #101; `canary/fixtures/` (README), `canary/canary.py`,
  `canary/canary_test.go`, `canary/fixtures_test.go`,
  `canary/canary_edge_test.go`, `docs/canary.md`,
  [integration-testing.md](../integration-testing.md).
- Related: [ADR 0006](0006-advisory-review-model-and-skill-pipeline-split.md)
  (conditional `Origin` column, table-only comments),
  [ADR 0016](0016-opt-in-orchestrator-prompt-capture.md) (orchestrator capture
  opt-in fixtures).

### 2027-01-02 — CLI feature canary matrix (issue #102)

- **Canary layer/workflow scope:** the live canary workflow adds a
  `cli-feature-canary` job that runs `canary/cli_matrix.py` (Python 3 standard
  library only) against the built `dist/promptpacket` binary on the runner and
  the canonical synthetic fixture tree under `canary/fixtures/` (plus the
  fixture builder into temporary directories). It covers capture providers
  (OpenCode, Copilot CLI, Claude Code) and malformed-fixture safe failure,
  orchestrator capture opt-in (default exclusion warning, committed rules,
  local exact-session rule, `Origin` rendering, org-policy force-off refusal),
  installed hooks/notes attach, `git push --dry-run` and rejected pushes leaving
  every remote ref unchanged, `promptpacket publish` preview no-writes and
  two-author `publish --push` reconcile union/non-force/bounded-retry/status,
  embedded review + mining skill installation, healthy `doctor`/`config`,
  org-policy bounds/locks precedence, clean `uninstall` (restoring unrelated
  hooks and preserving notes), rules-file validation/`rules test`/corpus
  pass-fail exits, review-table list/table `<br>`/`Origin`/reasoning-tail
  display limits, deterministic redacted `history`, and the adversarial fixture
  staying inert data through `extract`/`review-table`/`history` with zero
  writes.
- **Workflow/job/summary/tracker integration:** the new job has the same-repo
  guard, inherits top-level read-only permissions (`contents: read`), bounded
  timeouts, uses only the built binary and synthetic fixtures (no repository
  secrets or variables are needed), and is still `schedule`/`workflow_dispatch`
  only (never `pull_request`/`pull_request_target`; no secrets/vars in `if:`
  expressions). It writes a sanitized bounded single-line summary on every exit
  path (PASS/SKIPPED/config error/FAIL/unexpected/simulated failure) via
  `PROMPTPACKET_CANARY_SUMMARY_FILE` and exposes it as the job `summary` output;
  the manual `simulate_failure` verification input fails this job too with the
  same fixed value-free message without touching credentials/targets. The
  `canary-failure-reporter` job now `needs` all three canary jobs, consumes the
  third result/summary pair, opens/updates the single tracker issue for a
  matrix failure with value-free summary/run link, comments on and closes it
  when all three jobs succeed, and stays a no-op for skipped/cancelled runs
  with no duplicate trackers. Existing summary sanitization/non-leak and
  single-tracker contracts are unchanged.
- **Offline, cleanup and diagnostics:** the matrix performs no network calls
  and no external forge mutation; local bare remotes, repositories, branches,
  notes and temporary work directories are created only inside one temporary
  directory and removed in a `finally` block on success, assertion failure,
  timeout or exception; a cleanup failure makes the run fail. Emitted
  diagnostics/summaries are value-free and bounded (never tokens, prompts,
  synthetic secret marker values, paths or tracebacks); every fixture remains
  synthetic marker data only (`canary/fixtures/README.md`), and no timestamp
  time-bomb is introduced (capture fixtures are built at runtime).
- **Boundary unchanged:** no credential, token-hygiene, privacy or network
  boundary changes; the outer OAuth/forge-token model is untouched and the
  matrix needs no secrets. The canary remains nightly/manual and **not a
  required PR check**; PR-gate layers 1–3 are unchanged. Live verification of
  the matrix (manual `Canary` workflow run link) is recorded on issue #102
  after merge; any change to files under `canary/fixtures/` requires refreshing
  both canary targets' `canary-fixtures/` mirror before the live run.
- Evidence: issue #102; `canary/cli_matrix.py`, `canary/cli_matrix_test.go`,
  `canary/canary_test.go`, `canary/report_canary_failure.py`,
  `.github/workflows/canary.yml`, `docs/canary.md`,
  `canary/fixtures/README.md`,
  [integration-testing.md](../integration-testing.md).
- Related: [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md)
  (explicit `publish` preview/reconcile/non-force contract),
  [ADR 0011](0011-strict-parsing-and-value-free-diagnostics.md) (value-free
  diagnostics), [ADR 0013](0013-init-and-doctor-trust-boundaries.md)
  (init/doctor/uninstall boundaries).
