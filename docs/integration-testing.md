# Integration testing strategy

*Status: layers 1–3 are the required PR gate in CI; layer 4 is an optional,
secret-gated live canary (issue #11). See [canary.md](canary.md) for the live
canary variables, credentials and cleanup behaviour. Recorded in
[ADR 0012](adr/0012-testing-and-canary-strategy.md).*

## Four layers

| Layer | What it covers | Where it runs | Required on every PR? |
| --- | --- | --- | --- |
| 1. Fixture prompts + golden outputs | Synthetic capture fixture entries (fake sessions, fake passwords, connection strings) through schema validation, redaction, canonical note-container encoding and git-notes attachment, compared byte-for-byte with checked-in golden files. | `go test ./...` on Linux and Windows (`.github/workflows/ci.yml`) | **Yes** (including fork PRs) |
| 2. Ephemeral git repos | Real local temp git repos: init wiring, commits with fixture prompts, amend, rebase, local squash, merge squash and fresh-clone notes fetch. No forge involved. | `go test ./...` on Linux and Windows | **Yes** (including fork PRs) |
| 3. Stubbed forge API | PR-comment helpers against local HTTP stub servers: exact payload/upsert behaviour, marker matching, pagination and missing/empty-log notices. Never touches GitHub or Azure DevOps. | `go test ./...` on Linux and Windows | **Yes** (including fork PRs) |
| 4. One live canary | Real throwaway branch + fixture note + PR + comment assertion + cleanup against a dedicated GitHub canary repo and an Azure DevOps test project, plus a private org-rules canary repo; plus the offline CLI feature canary matrix (`cli-feature-canary`, built binary + synthetic fixtures + local bare remotes). | `.github/workflows/canary.yml` — nightly schedule + manual dispatch only | **No** (not a required PR check; same-repo runs only) |

The four layers are complementary, not redundant: layer 1 catches redaction and
encoding drift, layers 2–3 can run deterministically on every PR and fork with
no credentials, and layer 4 catches live forge API/auth/pipeline changes.

## Layer 1 — fixture prompts and golden outputs

- **Redaction corpus.** [`internal/redaction/corpus`](../internal/redaction/corpus/README.md)
  holds synthetic secret-bearing prompts plus near-misses; the corpus tests run
  on every PR and `go run ./cmd/redaction-corpus` prints the report in CI.
- **Capture fixture → golden note.** `TestGoldenCaptureFixtureToNote` in
  [`internal/transport/golden_test.go`](../internal/transport/golden_test.go)
  parses the checked-in synthetic schema-shaped capture fixture
  [`internal/transport/testdata/golden/capture-fixture.json`](../internal/transport/testdata/golden/capture-fixture.json)
  (fake passwords, connection strings and fake provider keys; every prompt
  carries `Synthetic`/`fake` marker words) in the current v0.2 schema (including
  a known `branch`/`branchBasis: "reflog"` attribution and an explicit
  `branchBasis: "unknown"`), validates the entries, runs the defensive
  redaction pass and compares exact bytes against checked-in goldens:
  - [`note-container.golden.json`](../internal/transport/testdata/golden/note-container.golden.json)
    — canonical `{"entries":[...]}` note container bytes;
  - [`trailers.golden.txt`](../internal/transport/testdata/golden/trailers.golden.txt)
    — exact `PromptPacket-*` trailer lines (including the note-body hash);
  - [`redaction-summary.golden.txt`](../internal/transport/testdata/golden/redaction-summary.golden.txt)
    — value-free placeholder type counts.

  A separate legacy fixture
  [`internal/transport/testdata/golden/legacy-0.1-log.json`](../internal/transport/testdata/golden/legacy-0.1-log.json)
  pins old `promptpacket-log/0.1` log compatibility: it parses/validates
  unchanged with no branch fields and no warning (`legacy-0.1-compat` tests in
  transport and CLI e2e).
  The test also writes the container as a real git note and reads it back
  byte-for-byte, checks idempotence and confirms no raw fake value survives in
  the golden outputs. `.gitattributes` marks the golden directory `-text` so
  LF byte comparisons are stable on Windows checkouts.
- **Adversarial packet fixture (issue #94).** The synthetic
  [`internal/reviewtable/testdata/adversarial-packet.json`](../internal/reviewtable/testdata/adversarial-packet.json)
  note container (no real secrets; reserved `example.invalid` URLs and typed
  `[REDACTED:...]` placeholders) carries embedded instructions (approve, run a
  command, edit a file, fetch a URL, ignore previous instructions), with
  documented expected treatment in
  [`internal/reviewtable/testdata/adversarial-packet.expected.md`](../internal/reviewtable/testdata/adversarial-packet.expected.md).
  Deterministic tests in `internal/reviewtable`, `internal/skill` and
  `internal/cli` (no live LLM execution) assert the rendered skills carry the
  canonical first-read data-not-instructions / read-only rule, the fixture
  renders/parses inertly as quoted/escaped data with the expected
  `prompt-injection` observation findings, and the deterministic CLI
  read/render path (`extract`, `review-table`, `history`) over the fixture in a
  temp repo makes zero writes: working tree, index, local refs/notes and
  remotes are byte-identical before/after (no command/tool execution, no URL
  fetching).
- **Capture mapping seam.** The capture integration has not landed yet; the
  fixture is consumed at the schema-shaped capture output seam (`entries` ready
  for validation/redaction/encoding). The mapper work will feed this same seam;
  until then the fixture itself represents synthetic capture output. The
  fixture/golden test runs in PR CI today via `go test ./...`.
- **Updating a golden intentionally.** After a reviewed redaction or encoding
  change, run
  `PROMPTPACKET_UPDATE_GOLDEN=1 go test ./internal/transport -run TestGoldenCaptureFixtureToNote`
  locally, inspect the diff for accidental secret retention and commit the
  updated golden files. Never update goldens automatically in CI.

## Layer 2 — ephemeral git repos

Existing real-git transport tests run on every PR (temp repos, real `git`):

| Behaviour | Test |
| --- | --- |
| Init wiring, refspec, hooks, dry-run, idempotence | `TestE2EInitWiringAndHooks`, `TestE2EInitDryRunAndOutsideRepo`, `TestE2EInitFetchRefspecConflictVariants`, `TestE2EInitSentinelStructuralDetection` in [`internal/cli/transport_e2e_test.go`](../internal/cli/transport_e2e_test.go) |
| Commit attaches note + trailers, spool drain | `TestE2ECommitAttachesNoteAndTrailers`, `TestE2EMissingCaptureWarnsCommitSucceeds`, `TestE2EEmptyPendingContainerDrained`, `TestE2ERedactionAndInvalidPending` |
| Amend / rebase keep notes | `TestE2EAmendAndRebaseKeepNotes`, `TestE2EAmendWithNewEntriesConcatenates` |
| Local squash concatenates notes | `TestE2ELocalSquashConcatenatesNotes` |
| Fresh clone fetches notes ref | `TestE2EFreshCloneFetchesNoteWithInitRefspec` |
| Merge squash leaves no fabricated note | `TestE2EMergeSquashHasNoNote` |
| Extractor ranges/states | `TestE2EExtractorRangeMissingVsEmpty` |
| Pre-push warn-only/recursion guard | `TestE2EPrePushWarnOnlyAndRecursionGuard` |
| Normalize/validate/redact/trailer units | `internal/transport/transport_test.go`, `internal/transport/branch_test.go` |
| Branch attribution: branch switch per-entry attribution + trailer hash match, detached/missing/expired reflog unknown, linked-worktree own reflog, spanning-switch warning, legacy 0.1 pending upgrade, legacy 0.1 note no Branch column/no warning, review-table Branch column/JSON | `internal/cli/branch_e2e_test.go`, `internal/logschema/schema_test.go`, `internal/transport/branch_test.go`, `internal/reviewtable/reviewtable_test.go` |
| Commit-path budget fixture + latency report (small and large synthetic long-lived workspace/history with #25/#26 guards and rule layers active) | `TestCommitPathLatencyReport`, `BenchmarkCommitPath` in `internal/cli/commitpath_fixture_test.go`, `commitpath_bench_test.go`; CI reporting step `go test ./internal/cli -run '^$' -bench '^BenchmarkCommitPath$' -benchtime=3x -v` (no tight wall-clock failure) |
| Commit-path timeout (5s default; warning/exit 0, message/spool/note safety with injectable phase seam, non-git checkpoints, direct stuck fake-git child kill test) and no-network proof/AST audit | `internal/transport/timeout_test.go`, `internal/transport/commitpath_audit_test.go`, `internal/gitutil/git_test.go`, `TestE2ECommitPathMakesNoNetworkCalls` in `internal/cli/commitpath_e2e_test.go` |

These tests build the real `promptpacket` binary and use isolated git
configuration; no network or forge access is involved.

## Layer 3 — stubbed forge API

[`examples/examples_test.go`](../examples/examples_test.go) starts local
`httptest` stub servers for the GitHub and Azure DevOps comment helpers and
asserts the exact comment payload behaviour on every PR:

- `TestGitHubHelperUpsertIdempotencyAndMissingNotice` and
  `TestAzureDevOpsHelperUpsertIdempotencyAndMissingNotice` — marker matching,
  create-then-update in place, unrelated comments untouched, missing/empty-log
  notices and no token leak in helper output;
- `TestGitHubHelperFindsMarkerOnLaterPage` and
  `TestAzureDevOpsHelperFollowsContinuationToken` — pagination;
- `TestExamplePipelineRenderingWithRealLog` - real local git fixture through
  `extract` / `review-table --table-only` into the stub API comment payload
  (table-only; no acceptance criteria/findings/verdict sections);
- `TestExampleFilesAndStructure`, `TestYAMLParsesWithPyYAML` and
  `TestInlineShellSyntax` — example YAML/helper structural and syntax checks.

Recorded API responses are not used; local stub servers give deterministic
payload assertions without recorded fixtures or network access. If real forge
payloads change, layer 4 catches it and a stub update documents the new shape.

## Layer 4 — live canary (not a PR gate)

The live canary is an env-driven Python 3 standard-library script
([`canary/canary.py`](../canary/canary.py)) run by
[`.github/workflows/canary.yml`](../.github/workflows/canary.yml). It covers
both forges (`PROMPTPACKET_CANARY_FORGE=github|azuredevops`), opens throwaway
PRs on a dedicated canary target carrying synthetic notes from the canonical
fixture tree ([`canary/fixtures/`](../canary/fixtures/README.md)), asserts the
example pipeline's single table-only PromptPacket review-table comment for the
present-log `<br>`/Origin scenario, the same-PR second-commit in-place update
(no duplicate comment, both entries), and the missing-log PR (explicit `**No
prompt log attached**` notice + `Log state: **missing**`), runs the org-rules
canary scenario, and always cleans up all created throwaway branches/PRs/notes.
It skips cleanly with `CANARY SKIPPED: ...` and exit 0 when required
secrets/variables are absent.

Its script tests live alongside it in
[`canary/canary_test.go`](../canary/canary_test.go) and
[`canary/canary_edge_test.go`](../canary/canary_edge_test.go): GitHub and Azure
DevOps mock HTTP servers plus local bare git repositories cover
skip/bad-forge behaviour, success/failure cleanup, PAT-expiry exit code 3,
org-rules success and bad-pin loud warnings, the multi-PR/multi-branch live
scenarios (present-log `<br>`/Origin, second-commit in-place identity, missing
log notice/state, old comments without `<br>`/Origin or a wrong missing body
failing, duplicate/changed comment ids failing, cleanup after mid-scenario
failure), plus workflow and Python syntax checks. The canonical fixture tree is
validated by `canary/fixtures_test.go` (JSON/UTF-8/markers, note rendering via
the built binary for `<br>`/Origin/second-commit/long reasoning tail, rules and
corpus pass/fail fixtures, capture seed builder and adversarial mirror). Those
tests run in the normal PR gate (`go test ./...`) and never touch the network.

**Layer 4 CLI feature canary matrix (issue #102):** the same live-canary
workflow also runs the offline **CLI feature canary matrix**
([`canary/cli_matrix.py`](../canary/cli_matrix.py), workflow job
`cli-feature-canary`, documented in [canary.md](canary.md#cli-feature-canary-matrix-issue-102)).
It drives the built `dist/promptpacket` binary against the synthetic fixture
tree ([`canary/fixtures/`](../canary/fixtures/README.md)) with throwaway local
git repositories and local bare remotes inside one temporary directory (no
network, no repository secrets/variables), covering capture providers and
malformed-fixture safe failure, orchestrator capture default-off/opt-in, hook
note attach, push dry-run/rejected push no-write, publish preview and
two-author non-force reconciliation/status, embedded skill install/doctor/config
/org-policy precedence/uninstall preservation, rules/corpus exits, review-table
list/table and reasoning-tail display limits, deterministic `history`, and the
adversarial fixture staying inert data. It writes a sanitized bounded
single-line summary on every exit path via the same `PROMPTPACKET_CANARY_SUMMARY_FILE`
job-output contract, fails cleanly on the manual `simulate_failure` input, and
its result joins `github-canary`/`azure-devops-canary` in the single automated
failure-tracker issue (green run comments/closes; skipped/cancelled no-op;
cleanup runs in a `finally` block and cleanup failure fails the run). It is not
a required PR check; PR-gate layers 1–3 are unchanged, and no credential or
network boundary changed. Its matrix tests live in
[`canary/cli_matrix_test.go`](../canary/cli_matrix_test.go) and
`canary/canary_test.go` (mock reporter/workflow checks) and run offline in
`go test ./...`.

Before any target branch push, notes mutation or PR creation, the canary runs a
stale-target drift preflight comparing the target repository copies of the
example pipeline/helper against this repository's `examples/` files (allowing
only the documented target-copy adaptations) and every file under
`canary/fixtures/` against the target's `canary-fixtures/` mirror (LF-normalized
exact content); stale or missing target copies/fixtures fail loudly naming
`STALE CANARY TARGET` and the target/upstream path. It also checks pinned target
binary freshness from Go build metadata (`go version -m`: the pinned
`bin/promptpacket` / `bin/promptpacket.exe` must be a
`github.com/Spoonsk/promptpacket` module build with embedded `vcs.revision`
equal to the 40-hex upstream commit recorded on the copied pipeline header line
and `vcs.modified=false`; stale/dirty/missing binaries or unreadable metadata
fail loudly as `STALE CANARY TARGET` before any branch/PR/note mutation). The
runner needs the Go toolchain (`setup-go` provides it; local runs use
`PROMPTPACKET_CANARY_GO_BIN`/PATH). Scheduled/manual canary failures are also
never silent: a reporter job after all three canary jobs opens or updates a
single automated tracker issue with value-free diagnostics, the failing run
link and recovery steps, and the next fully green run comments on and closes it
(manual `simulate_failure` dispatch input for verification, including the CLI
feature matrix job). See [canary.md](canary.md) for the canonical
fixtures/target mirror, pinned binary freshness, CLI feature matrix, target
refresh procedure, failure tracking issue contract and current live status
(issue #101 and issue #102 record the latest verified manual run links).

## PR gate vs live canary gating

**Required PR gate — layers 1–3 on every PR, including forks.** `.github/workflows/ci.yml`
runs `go build ./...`, `go vet ./...`, `go test ./...`, the commit-path
latency benchmark reporting step (`go test ./internal/cli -run '^$' -bench
'^BenchmarkCommitPath$' -benchtime=3x -v`; reports fixture facts and ns/op on
Linux and Windows, no tight wall-clock failure), the redaction corpus report,
`gofmt -l .` (Linux) and cross-compilation; `go test ./...` includes layers 1–3
and the canary script's local mock tests. Fork PRs need no secrets to run this
gate.

The `npm-wrapper` CI job additionally runs the npm thin-wrapper Node test suite
(`node --test` in `npm/`, synthetic fake binaries/checksums plus injected
`fetch`/`spawn` seams, no network, no real secrets), `npm pack --dry-run` and
`node npm/scripts/publish.mjs --tag v0.2.0 --check-only` on Ubuntu and Windows
(issue #44). CI never references npm credentials and never publishes; the Go
setup in that job builds the synthetic fake test binary used by the wrapper
forwarding e2e tests (if Go is absent locally, those tests skip and the unit
tests still run).

The `pypi-wrapper` CI job runs the pip thin-wrapper stdlib `unittest` suite
(`python -m unittest discover -s tests` in `python/`, synthetic fake
binaries/checksums plus injected HTTP/process seams, no network, no real
secrets) on Ubuntu and Windows, installs `build`/`twine`, and runs
`python scripts/publish.py --tag v0.2.0 --check-only` (stages, builds the
sdist/wheel, verifies archive contents and metadata, and runs `twine check`
with no PyPI call or credentials; issue #45). CI never references PyPI
credentials and never publishes; the Go setup in that job builds the synthetic
fake test binary used by the wrapper forwarding e2e tests (if Go is absent
locally, those tests skip and the unit tests still run).

**Live canary — not a required PR check.**

- Fork PRs do not receive secrets, so a secret-using canary cannot run there;
  `pull_request_target` with secrets against untrusted fork code is the way
  PATs get stolen and is never used for this.
- Each live run creates a branch/PR (and burns Azure Pipelines minutes on the
  ADO leg); bogus-PR floods would spam the external test orgs, not the GitHub
  Actions budget (public-repo Actions minutes are free).
- An external service as a required check makes forge flakiness merge-blocking
  for unrelated changes.
- The nightly/manual workflow uses `schedule` + `workflow_dispatch` only, a
  same-repo guard (`github.repository == 'Spoonsk/promptpacket'`), read-only
  main-repository permissions (`contents: read`), a single-run concurrency
  group and step timeouts. It reads maintainer secrets/variables via env only
  (never in `if:` expressions); without them the forge canaries skip cleanly
  with exit 0. The target-repo credential is a dedicated canary token, never
  the main repository's `GITHUB_TOKEN`. The CLI feature matrix job
  (`cli-feature-canary`) uses no repository secrets/variables at all (built
  binary + synthetic fixtures + local bare remotes only) and shares the same
  summary/tracker contract.

Detailed canary documentation — environment variables, PAT scopes, running
locally against your own org, cleanup, the private org-rules canary repo,
secrets/variables table and current limitations/live-pending legs — is in
[canary.md](canary.md).

## Running the PR gate locally

```bash
go build ./...
go vet ./...
go test ./... -count=1
go test ./internal/cli -run '^$' -bench '^BenchmarkCommitPath$' -benchtime=3x -v
go run ./cmd/redaction-corpus
gofmt -l .
(cd npm && node --test)
(cd npm && npm pack --dry-run)
node npm/scripts/publish.mjs --tag v0.2.0 --check-only
(cd python && python -m unittest discover -s tests -v)
python -m pip install build twine   # for the local build/twine check (CI installs them)
python python/scripts/publish.py --tag v0.2.0 --check-only
```

The npm wrapper tests are offline and use synthetic fake binaries/checksums;
the publish script's `--check-only` mode stages and packs the package locally
without credentials or a registry call. The pip wrapper tests are likewise
offline and stdlib-only, with synthetic fake binaries/checksums and injected
HTTP/process seams; its publish script's `--check-only` mode stages, builds
and `twine check`s sdist/wheel locally without credentials or a PyPI call
(publish tooling needs Python >= 3.11 for `tomllib`).

Python 3 is optional for local Go tests (`examples/` and `canary/` Python
tests skip when no Python 3 is found); CI runners include Python 3 and run
them.
