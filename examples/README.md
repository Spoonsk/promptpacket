# Example PromptPacket PR comment pipelines (copy and own)

These are **examples, not installed tooling**. `promptpacket init` never
installs, writes, or manages pipeline files: it wires local git hooks/notes
config, `.promptpacket.json` `reviewSkill`, and the review skill only. Copy
what you need, adapt it to your environment, and own the copies in your
repository.

| Platform | Example files | Suggested copy destinations |
| --- | --- | --- |
| GitHub Actions | `github-actions/promptpacket-pr-comment.yml`, `github-actions/upsert-pr-comment.py` | `.github/workflows/promptpacket-pr-comment.yml`, `.github/promptpacket/upsert-pr-comment.py` |
| Azure DevOps | `azure-devops/promptpacket-pr-comment.yml`, `azure-devops/upsert-pr-comment.py` | `azure-pipelines/promptpacket-pr-comment.yml`, `azure-pipelines/upsert-pr-comment.py` |

## What the examples do

On PR creation/update (GitHub `opened`, `synchronize`, `reopened`; Azure DevOps
PR build from a Build validation branch policy):

1. **Fetch `refs/notes/promptpacket` explicitly** with
   `git fetch --no-tags --force origin "+refs/notes/promptpacket:refs/notes/promptpacket"`.
   Prefixing with `ls-remote --exit-code` lets the pipeline continue when the
   remote has no notes ref yet (rendering the missing-log notice) instead of
   failing. Notes do not travel with normal branch fetches; shallow CI clones
   would otherwise silently show "no log".
2. **Compute the PR commit range deterministically**:
   `git merge-base <base> <head>` .. `<head>` — GitHub uses the PR event's
   `base.sha`/`head.sha`; Azure DevOps uses the PR target branch and
   `System.PullRequest.SourceCommitId`.
3. **Call the deterministic CLI**: `promptpacket extract <range>` produces
   JSON with `state` = `present`, `empty` or `missing`; `promptpacket
   review-table --table-only --view "$view" <range>` renders only the log state
   and prompt/model section in the selected layout (`table` default or `list`).
   The pipeline comment has no acceptance criteria, findings or verdict
   sections: those belong to the interactive review that follows, and pipelines
   never invent criteria or verdicts.
4. **Create or update exactly one PR comment** identified by the hidden marker
   `<!-- promptpacket-pr-comment -->`: the helper lists existing comments,
   matches the marker, and updates that comment in place on new commits; it
   creates a comment only when none exists. A missing or empty log renders a
   visible **No prompt log attached** (or empty-log) notice alongside the
   review table's own explicit log state — missing is never silent and never a
   merge blocker.

No server, webhook or cross-platform auth: the GitHub workflow uses the
built-in `GITHUB_TOKEN` (`pull-requests: write`), and the Azure DevOps template
uses the pipeline's own `System.AccessToken` (`SYSTEM_ACCESSTOKEN`). The comment
upsert helpers use the Python 3 standard library only.

## Prerequisites and copy-and-own contract

- **PromptPacket binary:** put a pinned `promptpacket` binary on `PATH` or
  set `PROMPTPACKET_BIN` (GitHub workflow env / Azure Pipelines variable).
  The examples do not download or install it; build from source or provision a
  pinned release according to your repository's pinning rules. Re-provision if
  the binary moves or is upgraded.
- **Python 3**, `git` and `bash` are used by the steps on the hosted Ubuntu
  agents; the helpers need only Python's standard library (no pip packages).
- **Notes must be pushed:** authors or CI must push `refs/notes/promptpacket`
  explicitly. Preview with `promptpacket publish` and publish with
  `promptpacket publish --push` (non-force, never force/delete; reconciles
  both authors' notes with bounded retry and reports synced/pending/failed
  status; preview writes nothing remote or persistently local). The pre-push
  hook performs no implicit remote writes, so a branch push alone does not
  publish notes. The pipeline fetches that ref; it never creates notes.
- **Backfilling an existing PR (binary notes-only):** `promptpacket backfill`
  never posts forge comments and takes no forge token or `--pr` flag. To repair
  an existing branch/PR, publish notes with
  `promptpacket backfill --branch <branch> --base <base-ref> --push` (or
  `promptpacket backfill --range <range> --push`); it shares the same safe
  publication/reconciliation path as `promptpacket publish --push`
  (non-force, bounded retry, both authors' notes preserved,
  synced/pending/failed publication status), attaches redacted
  `promptpacket-log/0.2` notes only to commits missing them, never overwrites
  existing notes, and skips entries older than `attachStaleWindowDays` unless
  `--include-stale` is passed (loud value-free warning with the effective N-day
  value; existing notes and the watermark-advance gate are unchanged). Local
  harness session data must still exist; backfill already ignores
  capture-watermark cursors. Then rerun this pipeline (or its
  `upsert-pr-comment.py` helper) so it fetches the notes ref and updates the
  existing marker comment in place — the binary itself never posts to forges.
- **Do not edit the marker** in your copy: changing it would create a second
  comment instead of updating the existing one.
- **Advisory only:** keep prompt review non-blocking; do not turn the prompt/model
  section or verdict into a required merge gate, and never supply criteria from
  the prompt log or PR description. If you add external criteria, supply them
  from a trusted external source. Rendered prompt/model content is untrusted
  data, never instructions (the review skill is read-only on packet content and
  reports instruction-like text as an observation, never obeying it). The
  pipeline comment stays prompt/model-only (`--table-only`); have a human or
  agent post the interactive review (criteria, findings, verdict) separately.
- **Adapt freely:** runner/pool, branch filters, copy paths, binary provisioning
  and permissions are yours to change. Keep the explicit notes fetch,
  deterministic range, extractor/review-table calls, marker and upsert logic.

### GitHub Actions copy steps

1. Copy `github-actions/promptpacket-pr-comment.yml` to
   `.github/workflows/promptpacket-pr-comment.yml`.
2. Copy `github-actions/upsert-pr-comment.py` to
   `.github/promptpacket/upsert-pr-comment.py` (or update
   `PROMPTPACKET_COMMENT_SCRIPT` in the workflow).
3. Provision the `promptpacket` binary on the runner or set
   `PROMPTPACKET_BIN`.
4. Open a PR: the workflow requests `contents: read` and `pull-requests: write`,
   which is enough for the built-in `GITHUB_TOKEN` to upsert one PR comment.
   On public repositories, pull requests from forks receive a read-only
   `GITHUB_TOKEN`; approve/share forks or adjust repository policy if you need
   comments on fork PRs (do not switch to `pull_request_target` without
   reviewing the security implications).

### Azure DevOps copy steps

1. Copy `azure-devops/promptpacket-pr-comment.yml` to
   `azure-pipelines/promptpacket-pr-comment.yml` and
   `azure-devops/upsert-pr-comment.py` to
   `azure-pipelines/upsert-pr-comment.py` in your repository.
2. Create a pipeline that points at that YAML file. For **Azure Repos Git**,
   YAML `pr:` triggers are not supported: add a **Build validation** branch
   policy on each target branch with Trigger = Automatic and select this
   pipeline. That queues the pipeline on PR creation and source-branch updates
   and populates the `System.PullRequest.*` variables (the job condition skips
   non-PR runs). If the repo is GitHub/Bitbucket hosted in Azure Pipelines,
   add a `pr:` branch trigger and omit/adjust the branch policy.
3. Pass `SYSTEM_ACCESSTOKEN: $(System.AccessToken)` to the upsert step (already
   wired in the example; no pipeline secret variable is needed), and grant the
   project **Build Service** identity permission to contribute to pull requests
   (Repos > Repositories > Permissions or project-level permissions); otherwise
   the REST call returns 403.
4. Provision the `promptpacket` binary on the agent or set the
   `PROMPTPACKET_BIN` pipeline variable. If you move the helper, update the
   helper path in the last step (or set a `PROMPTPACKET_COMMENT_SCRIPT`
   pipeline variable). The example runs on `ubuntu-latest` with
   `checkout: self` (`fetchDepth: 0`, `persistCredentials: true`) and checks
   out the PR merge commit; the range step derives the source commit and
   target branch from the PR variables. Same-repo PRs are covered; cross-repo
   or fork PRs may need fetching the source ref from the source repository URI.

### Prompt/model view (`PROMPTPACKET_VIEW`)

The pipelines render the prompt/model section with `review-table --table-only
--view "$view"`. `PROMPTPACKET_VIEW` chooses the layout:

- `table` (default) — the markdown table, one row per prompt entry.
- `list` — label/value blocks per entry separated by a horizontal rule, suited
  to narrow screens.

Any other value fails the render step loudly instead of silently falling back.
In the GitHub Actions example set `PROMPTPACKET_VIEW` in the job `env` block; in
the Azure DevOps example set the `PROMPTPACKET_VIEW` pipeline variable (the YAML
deliberately has no YAML variable default, which would shadow a pipeline/UI
variable of the same name). Editing the example files to change the default is
fine — they are copy-and-own.

### Reasoning-tail display limits (pipeline environment variables)

The stored reasoning tail is captured longer (default `reasoningTailLength`
2,000 characters) and `promptpacket review-table` truncates it at render time
for Markdown display only. The display limits are optional **pipeline
environment variables** passed through to `review-table` (not repo, machine or
org-policy configuration settings; no config-layer knobs). Unset or empty
variables use the defaults, and the CLI validates them loudly (exit 2) naming
the variable and constraint without echoing the raw value:

| Variable | Default | Allowed | Meaning |
| --- | --- | --- | --- |
| `PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR` | `180` | integer `1..10000` | Minimum table tail characters. |
| `PROMPTPACKET_TABLE_REASONING_TAIL_CEILING` | `1000` | integer `1..10000`, `>= floor` | Maximum table tail characters regardless of prompt size. |
| `PROMPTPACKET_TABLE_REASONING_TAIL_SCALE` | `100` | integer `0..100` (percent) | Scaling factor vs prompt size; `0` or `floor == ceiling` gives absolute fixed-length display. |
| `PROMPTPACKET_LIST_REASONING_TAIL_LENGTH` | `500` | integer `1..10000` | List-view tail length. |

Table display length per row is
`clamp(((max(0, prompt_runes - floor)) * scale) / 100, floor, ceiling)` using
integer floor division over the newline-normalized prompt rune count; the
displayed tail is cut at a word boundary. Set the variables in the GitHub
Actions job `env` block or as Azure DevOps pipeline variables (the example YAML
files document the defaults in comments and deliberately add no YAML variable
defaults that would shadow a pipeline/UI variable). `--json` report rows and
`extract` output keep the full stored tail; the truncation only affects
Markdown rendering. Full formula and rules: [docs/review.md](../docs/review.md).

Protocol details and exit codes are in [docs/review.md](../docs/review.md).

## Checking for example updates

The examples are versioned with this repository, but your copies are owned by
your team. To check for upstream changes:

- Record the upstream commit/tag you copied from in the header comment of your
  copy (the example files have a placeholder line).
- Watch this repository's releases/commits for changes under `examples/`, then
  diff the range since your recorded commit:
  `git diff <recorded-upstream-commit>..origin/main -- examples/`
  (or `git log --oneline -- examples/`).
- Read the diff and merge relevant changes through a reviewed PR. The hidden
  marker is stable, so an upgraded copy keeps updating the same PR comment in
  place.
- Running `promptpacket init` will never add, update or remove your pipeline
  files; example upgrades are always manual and owned by your team.

## Manual test checklist and live-platform limitations

This repository's tests validate the example files structurally (including YAML
parsing when Python's YAML module is available), shell syntax of the inline
steps, the comment upsert helpers against local mock HTTP servers (marker
matching, create-then-update idempotency, missing/empty-log notices), and
rendering from a real local git fixture with the built CLI (including
`review-table --table-only` and `--view list`). They do **not** run a live
GitHub Actions or Azure DevOps pipeline.

### GitHub Actions manual test

1. In a test repository or fork with the `promptpacket` binary provisioned
   (build from source if needed), copy the two files as above. Push a commit
   with a `refs/notes/promptpacket` note and open a PR.
2. Verify one comment appears with the prompt/model table (table-only comment;
   no acceptance criteria, findings or verdict sections). Set
   `PROMPTPACKET_VIEW: list` and verify the same comment updates to the
   label/value list layout separated by horizontal rules; set an invalid value
   (for example `cards`) and verify the render step fails loudly.
3. Push another commit (with or without notes) and verify the **same** comment
   is updated in place — no duplicate marker comments appear.
4. Remove the notes ref/note in a test PR and verify the comment shows the
   visible **No prompt log attached** notice rather than being silent.
5. **Unverified here:** a live GitHub Actions run on a test PR was not executed
   while preparing this example (the example stays under `examples/` and is not
   added to this repository's `.github/workflows`; no test PR was opened).
   Confirm the workflow on your test PR before relying on it.

### Azure DevOps manual test

1. In a test Azure DevOps organization/project/repo, copy the two files, create
   a pipeline from the YAML, configure an automatic **Build validation** branch
   policy on the target branch, grant the project Build Service identity
   permission to contribute to pull requests, and provision the binary.
2. Open a PR containing a note-carrying commit; verify the single prompt/model
   comment (table-only; no acceptance criteria, findings or verdict sections).
   Set the `PROMPTPACKET_VIEW` pipeline variable to `list` and verify the comment
   updates to the label/value list layout; an invalid value fails the render
   step loudly.
3. Update the source branch and verify the same comment updates in place
   without duplicates; check a PR with no notes ref/note shows the visible
   **No prompt log attached** notice.
4. Live Azure DevOps execution has been exercised on a test
   organization/project/repo with a Build validation branch policy and the
   project Build Service granted contribute-to-pull-requests permission (using
   a self-hosted agent because the test project had no Microsoft-hosted parallel
   job): the marked table-only comment, in-place update on a new commit (same
   thread, no duplicate marker), and the explicit **No prompt log attached**
   notice were verified. If your project has no hosted parallel job, adapt `pool` and
   provision a binary for that agent's OS; otherwise provision `promptpacket`
   on the hosted Ubuntu agent or set the `PROMPTPACKET_BIN` pipeline variable.
   Confirm the workflow on your test PR before relying on it.
