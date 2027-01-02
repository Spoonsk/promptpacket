# ADR 0012: Testing and live canary strategy

Status: Accepted (2026-12-28); amended (2026-12-28); amended (2026-12-29); amended (2027-01-01)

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
