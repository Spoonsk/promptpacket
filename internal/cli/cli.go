// Package cli implements the promptpacket command-line interface.
//
// init (git-notes wiring, hooks, public-repo lock, reviewSkill config and the
// embedded skill family), uninstall (safe reversal of init-installed hooks,
// notes wiring, embedded skill files and managed config fields; notes
// preserved by default), config (effective settings/source layers), doctor
// (read-only diagnostics with safe reversible --fix repairs), capture (manual
// hook-time OpenCode/Copilot/Claude Code session capture into the redacted
// pending spool), redact (apply the redaction engine to prompt text), history
// (deterministic redacted-log mining input), publish (preview-by-default,
// explicit non-force notes-ref publication), extract, review-table, rules and
// the internal hook entry point are implemented.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Spoonsk/promptpacket/internal/backfill"
	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/extract"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/history"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
	"github.com/Spoonsk/promptpacket/internal/publish"
	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/redaction/corpus"
	"github.com/Spoonsk/promptpacket/internal/reviewtable"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/setup"
	"github.com/Spoonsk/promptpacket/internal/transport"
	"github.com/Spoonsk/promptpacket/internal/version"
)

const binaryName = "promptpacket"

// command describes one CLI subcommand and where its behaviour is documented.
type command struct {
	name        string
	summary     string
	docs        string
	implemented bool
	help        string
}

var commands = []command{
	{
		name:        "init",
		summary:     "Wire git hooks, git-notes config, public-repo lock, reviewSkill config and install the embedded skills",
		docs:        "docs/init-design.md",
		implemented: true,
		help: `promptpacket init — wire per-clone git hooks/git-notes config, check public-repo lock, validate redaction layers/org rules and install the embedded skill family

Usage:
  promptpacket init [--dry-run] [--remote <name>] [--accept-public-repo <name>] [--no-review-skill | --review-skill]

Wires per-clone git config (notes fetch refspec, notes.rewriteRef,
notes.rewriteMode=concatenate) and installs warn-only commit-msg, post-commit
and pre-push hook shims, preserving existing user hooks. The pre-push shim
performs no implicit remote writes (normal, --dry-run and rejected pushes
leave every remote ref unchanged); publish notes explicitly with
promptpacket publish --push. Writes/updates
.promptpacket.json reviewSkill and installs the embedded promptpacket skill
family (promptpacket-review, promptpacket-skill-miner,
promptpacket-decision-miner, promptpacket-friction-map and
promptpacket-onboarding-tour) for OpenCode, Claude Code and
VS Code/Copilot stamped with the binary's version. The
existing reviewSkill boolean governs the whole embedded skill bundle.
Idempotent and safe to re-run.

Custom redaction layers (docs/redaction-rules.md): validates committed repo
rules in .promptpacket-rules.json strictly before applying changes (an
invalid file fails init with exit 1; match-nothing rules print a warning),
validates the optional orgRules include (source, path, pinned full commit SHA,
sha256 digest; credentials/userinfo and query/fragment tokens are rejected in
source) in .promptpacket.json, and fetches/pins the org rules file via
the local git executable and existing git credentials into the per-clone
common git dir cache (promptpacket/org-rules.json + org-rules.meta.json; not
committed). Org fetch/verify/validation failures print a loud
"ORG REDACTION RULES ARE NOT IN FORCE" warning and init stays warn-only; they
never silently weaken redaction. --dry-run plans the org fetch/cache action and
validates local rules without fetching or writing the cache. Built-in rules
always run and cannot be disabled by any config. Repo rules are visible in
review and travel with clones; rules files can reveal internal formats, so
keep org rules in a private repository and treat patterns as sensitive.
A local PROMPTPACKET_RULES_FILE env override is applied additively for local
debugging only (never the load-bearing mechanism; never disables built-ins).

Public-repository lock: before applying any changes init best-effort checks the
selected remote's visibility (GitHub and Azure DevOps API when possible; short
timeout, optional GITHUB_TOKEN/GH_TOKEN or AZURE_DEVOPS_EXT_PAT/AZURE_DEVOPS_PAT).
On a public repository, or when visibility cannot be determined (treated as
public), init requires explicit typed acknowledgment (--accept-public-repo <name>
or --accept-public-repo=<name>) matching the displayed repository name (GitHub
owner/repo, Azure DevOps project/repo, or the repository directory basename when
no supported remote is present). A private repository proceeds without it. The
acknowledgment is recorded in committed .promptpacket.json; re-running init
re-checks visibility so a private -> public flip is gated. Known gap: without
re-running init there is no background or periodic visibility detection yet.

Risk: This is a public repository (or its visibility could not be determined): anyone who can read this repository can read the redacted prompts stored in its git notes. Redaction reduces the risk of leaking secrets, but it does not eliminate it.

Status: partial implementation — hooks, git-notes wiring, public-repo lock,
reviewSkill config, review-skill installation and custom redaction layer
validation/org-rules caching are implemented; wrapper/version pin installation
and the --ecosystem override are not implemented yet (see docs/init-design.md).

Flags:
  --dry-run                        Print planned git config changes, writes and hook installs without applying them
  --remote <name>                  Remote whose notes fetch refspec is wired (default: current branch remote, else origin)
  --accept-public-repo <name>      Explicit typed acknowledgment for a public/unknown-visibility repository; must match the displayed repository name
  --no-review-skill                Do not install/update the embedded skill family (review + mining skills); records reviewSkill=false in .promptpacket.json
  --review-skill                   Re-enable and install the embedded skill family, overriding an existing opt-out
  -h, --help                       Show this help

Behavior settings (docs/configuration.md): .promptpacket.json may carry a
settings object; per-machine user config lives at
<UserConfigDir>/promptpacket/config.json and an optional pinned orgPolicy
{source, path, commit, sha256} is fetched/verified by init into the per-clone
common git dir cache (promptpacket/org-policy.json + org-policy.meta.json;
not committed). Layers: defaults -> repo settings -> machine config -> org
policy bounds/locks. Out-of-policy explicit values fail init loud naming the
setting; unknown keys/bad types/out-of-range values fail loud naming the
setting. New string/version kinds: reviewCriteria accepts an additive org
policy {"required": ...} baseline, and minPromptPacketVersion accepts an org
policy {"min": vX.Y.Z[-pre]} floor whose binary version gate fails this command
loud when the running binary is older, unparseable or a source build (dev).
reasoningTailCapture is a boolean (default true). Built-in redaction is
immutable and cannot be disabled or weakened. Unavailable/stale/invalid org
policy warns loudly ORG POLICY IS NOT IN FORCE and init stays warn-only. Use
"promptpacket config" to inspect effective values and source layers.

Review skill and embedded skill family: docs/skills.md, docs/review.md
Redaction layers and rules files: docs/redaction-rules.md
Configuration: docs/configuration.md
Transport details: docs/transport.md`,
	},
	{
		name:        "uninstall",
		summary:     "Reverse init-installed hooks, notes wiring, embedded skills and managed config fields (notes preserved by default)",
		docs:        "docs/init-design.md",
		implemented: true,
		help: `promptpacket uninstall — safely reverse what promptpacket init installed

Usage:
  promptpacket uninstall [--dry-run] [--json] [--delete-notes]

Removes only init-installed artifacts, idempotently and safely on partial or
already-clean repositories, and reports exactly what it did (or would do in
--dry-run):
  - Hooks: removes only structurally recognized managed commit-msg, post-commit
    and pre-push shims; restores preserved pre-existing hooks
    (<hook>.pre-promptpacket, or .pre-promptpacket.* backups) when the hook slot
    is free, preserving file mode; leaves foreign/user hooks and conflicting
    extra backups untouched with warnings. Respects core.hooksPath and linked
    worktrees.
  - Embedded skills: removes only unmodified promptpacket-managed skill files
    installed by init for every embedded skill (promptpacket-review,
    promptpacket-skill-miner, promptpacket-decision-miner,
    promptpacket-friction-map and promptpacket-onboarding-tour) and supported
    harness (and their now-empty skill
    directories); locally modified or unmanaged files are preserved with
    warnings naming the relative path.
  - Committed .promptpacket.json: removes init-managed fields reviewSkill and
    publicRepoAcknowledgment; unrelated fields (orgRules, orgPolicy, settings,
    version, ecosystem, harnesses, custom fields) are preserved. Malformed
    config or malformed managed fields are left untouched with a warning. If
    removing managed fields leaves no keys, the file is removed.
  - Per-clone notes wiring: removes the canonical init-added fetch refspec
    (+refs/notes/promptpacket:refs/notes/promptpacket) from configured remotes
    (preserving other refspecs), exact refs/notes/promptpacket entries from
    notes.rewriteRef (preserving other values), and notes.rewriteMode only when
    it is exactly the init-set concatenate value. Other git config is untouched.

Notes safety: uninstall NEVER deletes prompt notes or the refs/notes/promptpacket
ref by default. Pass --delete-notes explicitly to delete only the local
refs/notes/promptpacket ref (local ref deletion only, no network; --dry-run only
plans it and performs no deletion). Caveats: other clones and remotes may retain
notes; a fetch or a stale clone's explicit promptpacket publish --push (or
backfill --push) may resurrect deleted notes;
existing commit messages remain without PromptPacket trailers; remote notes
deletion is manual and out of scope.

--dry-run plans every removal without applying it. --json prints a value-free
report (schemaVersion "promptpacket-uninstall/0.1", dryRun, ok, exitCode,
error (value-free, omitted on success), repoRoot, hooksDir, actions, warnings,
notesRef, notesRefExists, notesRefDeleted, notesRefPreserved,
deleteNotesRequested). If an action fails after some removals were applied,
the report still lists the applied actions so far (plain and JSON), prints a
value-free error and exits 1; re-running is idempotent. Warning and error
output never prints prompt content, secrets, credentials, raw config values or
raw git/OS command output.

Exit codes: 0 success (including already clean and dry-run), 1 failure,
2 usage error.

After a clean uninstall, "promptpacket doctor" reports the uninstalled clean
state honestly (exit 0 healthy when no other issues exist) without suggesting
reinstall as broken; it still diagnoses partial/broken installed setups.

Details: docs/init-design.md (uninstall section), docs/skills.md, docs/doctor.md, docs/transport.md`,
	},
	{
		name:        "config",
		summary:     "Show effective behavior settings with their source layer, org policy state and config paths",
		docs:        "docs/configuration.md",
		implemented: true,
		help: `promptpacket config — show effective configuration values and their source layers

Usage:
  promptpacket config [--json]

Prints every documented behavior setting with its effective value and source
layer (default, repo, machine, org-policy), plus org policy bounds/lock/allowed
status (including string reviewCriteria required baseline and version
minPromptPacketVersion floor), org policy cache in-force state, repo/machine
config paths, and the immutable built-in redaction floor note. String and
version values are strings; JSON type is int/bool/string/version and
policyBounds carries required/minVersion. Never prints prompt text, secrets or
org credentials.

Precedence (later layers constrain/influence the result):
  built-in default (immutable redaction floor)
    -> committed repo config .promptpacket.json settings (visible in review)
    -> per-machine user config <UserConfigDir>/promptpacket/config.json
    -> org policy bounds/locks from the pinned orgPolicy cache (applied last)
Out-of-policy explicit repo/machine values fail loud naming the setting (never
silently clamped; retained notesRetentionDays treats 0 keep-forever above a
max cap and within a min floor; minPromptPacketVersion lower than the org
minimum fails loud). Unknown keys, wrong types, bad values and out-of-range
numbers fail loud naming the setting/key; invalid string/version values are
reported value-free. No environment variable overrides behavior settings. An
older/unparseable/dev binary below an effective minPromptPacketVersion is a
hard configuration error here. Org policy unavailable/stale/invalid warns
loudly ORG POLICY IS NOT IN FORCE and shows policy not in force; hooks warn
and use the documented safe fallback without blocking commits.

Built-in redaction (thresholds, passes and rules) is always on and immutable:
no configuration layer can disable or weaken it.

Exit codes: 0 valid effective config (including org policy not in force with a
loud warning), 1 config/repository error, 2 usage errors.

Configuration details and org policy JSON format: docs/configuration.md`,
	},
	{
		name:        "doctor",
		summary:     "Diagnose why a prompt log was not attached (read-only; --fix for safe reversible repairs)",
		docs:        "docs/doctor.md",
		implemented: true,
		help: `promptpacket doctor — diagnose why no prompt log was attached

Usage:
  promptpacket doctor [--json] [--fix]

Read-only by default: checks each link in the chain from prompts to a commit
note and names the broken link and the fix in plain language. --json prints a
structured report (schemaVersion "promptpacket-doctor/0.1", status, exitCode,
repoRoot, repositoryName, visibility, checks, fixes, deferred). Never prints
prompt content, entry content, secrets, credentials or org/rules patterns.

Checks (each has a status and a plain-language fix):
  - Git hooks: commit-msg, post-commit and pre-push installed as managed shims,
    existing user hooks preserved/chained, core.hooksPath respected, and the
    binary path stamped in each shim exists and runs (version reported). The
    pre-push shim is an offline safe no-op (no network, no remote writes;
    notes publication is explicit via promptpacket publish --push).
  - Git notes configuration: notes fetch refspec on the selected remote
    (+refs/notes/promptpacket:refs/notes/promptpacket), notes.rewriteRef
    includes refs/notes/promptpacket, notes.rewriteMode concatenate.
  - Prompt capture: active hook-time capture (OpenCode 2.x SQLite read-only,
    VS Code/Copilot copilotide workspaceStorage and the Copilot CLI session
    store ~/.copilot/session-store.db, and Claude Code ~/.claude/projects JSONL
    transcripts): reports harness session
    locations, recent sessions visible, the per-clone capture watermark state
    (sane / stale / ahead of reality / invalid), configured Remote-SSH or
    dev-container user-data overrides, pending spool validity/count without
    prompt content, and whether the effective attachStaleWindowDays cutoff
    would exclude every pending entry.
  - Redaction layers: built-in rules active (synthetic self-check), committed
    repo rules valid or invalid (loud REPO REDACTION RULES ARE NOT IN FORCE),
    org rules cache in force or loud ORG REDACTION RULES ARE NOT IN FORCE, and
    the local PROMPTPACKET_RULES_FILE debug override noted.
  - Configuration: effective settings with source layers (default/repo/machine/
    org-policy), org policy in force or not, invalid values/unknown keys/
    policy conflicts named (see docs/configuration.md).
  - Last commit: whether HEAD has a prompt log note attached, whether the
    PromptPacket trailer is present and its hash matches, and the pending
    spool state; explains likely causes when no log is attached (hooks,
    config, no new visible harness prompts, merge/cherry-pick/rebase skip).
  - Repository visibility and public-repo acknowledgment: best-effort
    visibility query (bounded by visibilityCheckTimeoutSeconds; optional
    GITHUB_TOKEN/GH_TOKEN or AZURE_DEVOPS_EXT_PAT/AZURE_DEVOPS_PAT; offline or
    unknown is treated as public), compared with the committed
    publicRepoAcknowledgment. Read-only: never writes an acknowledgment.

--fix applies only safe, reversible repairs, each announced and numbered:
reinstall/repair managed hooks (preserving existing user hooks as
<hook>.pre-promptpacket and chaining them) and rewire per-clone git notes
configuration (fetch refspec, notes.rewriteRef, notes.rewriteMode). The repair
steps never use the network and never fetch org rules or org policy (the
read-only visibility check described above still runs during diagnosis).
--fix never writes committed config, org caches, embedded skill files,
public-repo acknowledgment or visibility state, and never changes prompt data,
spool, notes or history. Unsupported fixes are named but not applied (the
output says no auto-fixable repairs remain).

Exit codes:
  0  healthy  (no warnings and no broken checks)
  1  degraded (warning-only issues, for example org rules/policy not in force,
               a stale-only pending spool, a stale/invalid/invalid overridden
               capture watermark, missing configured harness visibility, or no
               log attached with no broken configuration)
  2  usage error (unknown flag or unexpected argument)
  3  broken   (a link that prevents prompt logs attaching, invalid committed
               configuration/acknowledgment, or not inside a git work tree)

Capture-dependent checks are live: harness session locations, recent sessions
visible, capture watermark state (sane, not stuck, not ahead of reality),
configured Remote-SSH/dev-container user-data overrides, the staleness cutoff,
and a stale-watermark fixture are covered by the capture check and doctor
tests. Missing configured visibility warns loudly as a missing log.

Details: docs/doctor.md`,
	},
	{
		name:        "capture",
		summary:     "Capture local OpenCode/Copilot/Claude Code session prompts into the redacted pending spool",
		docs:        "docs/architecture.md",
		implemented: true,
		help: `promptpacket capture — capture harness session prompts into the redacted prompt log

Usage:
  promptpacket capture [--dry-run] [--json]

Runs one hook-time capture sync for the current repository: reads persisted
local OpenCode (2.x SQLite, read-only), VS Code/Copilot (legacy
workspaceStorage chatSessions plus the Copilot CLI session store
~/.copilot/session-store.db) and Claude Code (~/.claude/projects JSONL
session transcripts, read-only) session data, attributes human prompts to this
repository from affected-file evidence in multi-repo workspaces, redacts
prompt and reasoning text with the built-in + repo/org/local redaction layers
before anything is stored, maps entries to promptpacket-log/0.2, and durably
merges new redacted entries into the per-worktree pending spool
(.git/promptpacket/pending.json). The per-clone capture watermark under
<common-git-dir>/promptpacket/capture-watermark.json advances only after the
pending write is durable, so only newly appended session data is read next time.
Ordinary commits run this automatically inside the installed commit-msg hook;
post-commit attaches the pending entries as the git note and trailer.

No daemon/watch, no network calls, no raw prompt/reasoning/tool-output files,
and no analytics or cloud paths are involved. Provider warnings are value-free
(paths/counts only). Effective settings are honoured: when reasoningTailCapture
is false the optional reasoningTail is omitted entirely (no reasoning
redaction/truncation); an older/unparseable/dev binary below an effective
minPromptPacketVersion fails this command loud. --dry-run performs the
read/map/redaction work without writing the pending spool or watermark. --json
prints a value-free summary.

Exit codes: 0 valid run (including zero new prompts), 1 repository/config/
capture error, 2 usage errors.

Details: docs/architecture.md, docs/transport.md, docs/configuration.md`,
	},
	{
		name:        "backfill",
		summary:     "Repair missing prompt logs by attaching redacted git notes to existing commits from local harness sessions",
		docs:        "docs/backfill.md",
		implemented: true,
		help: `promptpacket backfill — reconstruct missing prompt-log notes for existing commits

Usage:
  promptpacket backfill [--range <range>] [--include-stale] [--dry-run] [--json] [--push] [--remote <name>]
  promptpacket backfill --branch <branch> --base <base-ref> [--include-stale] [--dry-run] [--json] [--push] [--remote <name>]

Reads available local harness session data through the same capture providers
and redaction layers as normal capture, including the Copilot CLI session store
used by newer VS Code Copilot agent-host sessions and Claude Code JSONL
transcripts under ~/.claude/projects, then attaches redacted
promptpacket-log/0.2 git notes to commits in the requested range whose notes
are missing. Use it to repair commits made while hooks were not active or a
session storage format was not yet readable.

--range defaults to HEAD (one commit). Use a range such as main..HEAD to cover a
branch. --branch <branch> with an explicit --base <base-ref> resolves
<base-ref>..<branch> with the same range semantics; --base is required with
--branch (no default base branch is inferred) and cannot be combined with
--range. There is no PR-number or forge lookup and no --pr flag; pass the ref
names yourself. Existing notes are never overwritten; commits that already
have a note are counted and left unchanged. Prompt observations are matched to
the next ordinary commit after their timestamp (merge commits are skipped like
live transport). Backfill attaches notes only; existing commit messages are not
rewritten, so PromptPacket-* trailers are absent on backfilled commits.

--include-stale bypasses only the attachStaleWindowDays entry cutoff for this
run (default: stale entries are skipped) and warns loudly; the JSON report
records includeStale. It works with either targeting form, for example
'promptpacket backfill --range main..HEAD --include-stale'. It is an explicit
manual repair override for that one run: it bypasses the effective cutoff even
when config layers or an org policy clamp or lock attachStaleWindowDays; it is
not a config override, and normal capture/hooks still enforce the effective
policy. Existing notes are never overwritten and the watermark-advance gate is
unchanged. Backfill already performs a full scan that ignores capture-watermark
cursors, so entries behind the capture watermark are eligible whenever local
session data still exists; there is no separate watermark override flag.

--dry-run reads, redacts and plans without writing notes, the watermark or
pushing. --push publishes notes through the shared safe publication path
after writing notes (the same path as promptpacket publish --push): it fetches
the remote notes ref into a temporary internal ref, reconciles both authors'
notes without dropping either (same-commit payloads preserved), pushes
refs/notes/promptpacket non-force with bounded retry after collisions and never
force-pushes or deletes, verifies the push, and reports a visible publication
status (synced/pending/failed) plus recovery path. The default remote is
origin. This is an explicit user-initiated publication (the pre-push hook never
pushes notes implicitly; promptpacket publish --push is the stand-alone path
for existing notes). The binary never posts forge comments, so rerun your
copy-and-own PR pipeline (or its upsert helper) to update the PR comment.
--json prints a value-free report (no prompt text) including additive ok,
exitCode, error (on failed push), publicationStatus, pushAttempts,
mergedFromRemoteNoteCount, reconciled and recovery fields; a failed --push
still prints the JSON report with failed status and exits 1. Effective settings
are honoured: when reasoningTailCapture is false the optional reasoningTail
is omitted entirely; an older/unparseable/dev binary below an effective
minPromptPacketVersion fails this command loud.

Hard limits: local harness session data must still exist on this machine;
entries older than the effective attachStaleWindowDays window are skipped unless
--include-stale is passed; existing notes are never overwritten; commit-message
trailers cannot be added without rewriting history; PR comment updates remain
pipeline-owned.

Exit codes: 0 success (including nothing to do), 1 repository/git/backfill
error including a failed --push publication/reconciliation with value-free
failed status and recovery path, 2 usage errors.

Details: docs/backfill.md`,
	},
	{
		name:        "publish",
		summary:     "Preview or explicitly publish refs/notes/promptpacket to a configured remote (preview by default; --push applies)",
		docs:        "docs/transport.md",
		implemented: true,
		help: `promptpacket publish — preview and explicitly publish the prompt notes ref

Usage:
  promptpacket publish [--remote <name>] [--dry-run] [--json]
  promptpacket publish --push [--remote <name>] [--json]

Publishes local refs/notes/promptpacket to the same ref on the selected
configured git remote (default origin). Preview is the default and --dry-run
is an explicit synonym: preview reads the remote notes ref with a read-only
git ls-remote, reports what would be published, and NEVER writes to the
remote, mutates the local refs/notes/promptpacket ref or changes the
worktree/index. The installed pre-push hook performs no implicit remote writes:
normal, --dry-run and later-rejected branch pushes leave every remote ref
unchanged (including refs/notes/promptpacket). This command and explicit
promptpacket backfill --push are the only notes publication paths.

--push performs the explicit publication with a NON-FORCE git push of
refs/notes/promptpacket:refs/notes/promptpacket (never --force, never a +
refspec, never delete). Before pushing it fetches the remote notes ref into a
temporary internal ref (never over local refs/notes/promptpacket) and reconciles
local and remote notes: every local-only note and every remote-only note is
kept, and when both authors annotated the same commit both note payloads are
preserved in a valid container stream readable by extract/history/review-table.
Local refs/notes/promptpacket is updated to the reconciled commit (no local note
lost; remote-only notes are now present locally too). A colliding or failed
push is retried after refetching and re-merging, bounded to 3 attempts; the
notes ref is never force-pushed or deleted. On ultimate failure the command
exits non-zero with a value-free error, retains local reconciled notes, leaves
the remote at its last valid state and prints the failed status plus a recovery
path (rerun promptpacket publish --push --remote <name>, default origin; or
rerun preview after fixing a preview inspection error). When no notes exist or
local and remote already match, --push is a safe success no-op; a remote-only or diverged
history reconciles (fetch + merge; remote-ahead integrates remote notes into
local without a remote write, a diverged/conflicting history pushes the merged
notes commit non-force). --dry-run cannot be combined with --push.

Preview is read-only: it makes no remote writes, no local refs/notes/promptpacket
mutation and no worktree/index change. It reports accurately what --push would
do: pending local-only notes to publish, remote notes that will be merged from
remote, conflicts preserved from both authors, and whether local and remote are
already synced (remote-ahead/diverged previews never claim local is a superset).
When the remote notes head is not already present locally, preview fetches only
its objects into the local object database without writing any ref or FETCH_HEAD
so merge counts are accurate. Pending/merge previews are deterministic and
bounded: target commit SHAs with note size (bytes) and parsed entry count, listed
up to 20 notes/commits per list with remainder counts. Entry-count parsing reads
at most 64 KiB per note blob; larger notes report bytes with
entriesTruncated=true. Networked git commands use internal timeouts (ls-remote
30s, fetch/push 2m).

Statuses: no-notes | no-local-notes | synced | pending | published |
remote-ahead | diverged | failed. Publication status (publicationStatus):
synced | pending | failed. A published/synced status is recorded only after the
push is confirmed against the remote notes ref (post-push ls-remote compare and
local-head check); a dropped/unverified note never reports synced/success. The
value-free publication state is stored per clone at
<common-git-dir>/promptpacket/publish-status.json (never committed, no prompt
text or secrets).

--json prints one value-free JSON object (schemaVersion
"promptpacket-publish/0.1"): schemaVersion, ok, exitCode, error (value-free,
omitted on success), remote, notesRef, dryRun, status, publicationStatus,
synced, recovery?, lastFailure? {error, attempts, at, recovery}, localRefPresent,
remoteRefPresent, localOid?, remoteOid? (state before any push), pending,
pendingCommitCount, pendingCommits (bounded), pendingCommitsRemainder,
pendingNoteCount, pendingNotes (bounded; entries carry action added|updated,
commit, shortCommit, bytes, entries and optional entriesTruncated),
pendingNotesRemainder, reconcile, mergeFromRemoteNoteCount, mergeFromRemoteNotes
(bounded), mergeFromRemoteNotesRemainder, pushed, pushAttempts?, mergedFromRemote?,
reconciled?, pushedOid?. It never includes prompt text, note bodies, secrets,
remote URLs or raw git output.

--remote must be a configured git remote name (no whitespace or leading dash;
URLs are not accepted and never echoed).

Exit codes: 0 success (preview, published/synced or safe no-op), 1
repository/remote or git failure (unconfigured remote, ls-remote/fetch failure,
non-force push/reconciliation failed or bounded retries exhausted, failed
post-push verification, not a git work tree), 2 usage error (unknown flag,
unexpected argument, missing/invalid --remote, --push combined with --dry-run).

Details: docs/transport.md (explicit publication and offline pre-push hook),
docs/backfill.md`,
	},
	{
		name:        "redact",
		summary:     "Apply the capture-time redaction engine to prompt text from stdin",
		docs:        "docs/architecture.md",
		implemented: true,
		help: `promptpacket redact — apply capture-time redaction rules to prompt text

Usage:
  promptpacket redact [--json] < prompt.txt

Reads prompt text from stdin and writes only the redacted text to stdout using
the always-on built-in redaction engine plus additive committed repo/org-cache/
local debugging rule layers when run inside a git repository (org rules come
from the per-clone cache only; no network fetch). Never stores raw input.
--json prints a value-free structured report including the redacted text and
placeholder type counts (never the raw input or secret values).

Exit codes: 0 valid input redacted, 1 redaction failure (nothing written), 2
usage errors.

Details: docs/architecture.md, docs/redaction-rules.md`,
	},
	{
		name:        "extract",
		summary:     "Extract prompt-log entries for a commit range",
		docs:        "docs/architecture.md",
		implemented: true,
		help: `promptpacket extract — extract prompt-log entries for a commit range

Usage:
  promptpacket extract <range>

<range> is either a Git range containing ".." (resolved with
git rev-list --reverse) or a single commit-ish such as HEAD. Output is
deterministic JSON with fields: range, state ("present" | "empty" | "missing"),
commits, commitsWithoutNotes, notesFound, warnings and entries.

"missing" means no commit in the range has a refs/notes/promptpacket note;
"empty" means a note exists but carries an empty entries array. Entries are
flattened, deduplicated on (conversation.source, conversation.id, entryId),
grouped/ordered by conversation and sequence. Log schema versions
promptpacket-log/0.1 and promptpacket-log/0.2 are accepted without
warning; unknown/newer versions render recognised fields with a warning.

Exit codes: 0 for a valid range (including missing/empty log), 1 for a Git or
malformed-note error, 2 for usage errors.

Transport details: docs/transport.md`,
	},
	{
		name:        "history",
		summary:     "Build the deterministic redacted prompt-log mining input for a revision's history",
		docs:        "docs/skills.md",
		implemented: true,
		help: `promptpacket history — deterministic redacted prompt-log mining input for a revision's history

Usage:
  promptpacket history [<rev>] [--since <window>] [--mine] [--as-of <RFC3339>]

<rev> is any commit-ish or branch (default HEAD). Reachable commits are walked
oldest to newest (git rev-list --reverse <rev>). Prompt logs are read only from
refs/notes/promptpacket notes through the deterministic reader; no raw prompt is
read, no network is used, and extract/review-table output and the log schema
are unchanged.

--since accepts all (default), Nd (calendar days), Nmo (calendar months via
AddDate(0,-N,0)), Ny (calendar years), an absolute YYYY-MM-DD (UTC midnight) or
an RFC3339 timestamp. Relative windows are computed against --as-of (default
now, RFC3339; pass --as-of for reproducible runs). With a cutoff, considered
commits are those whose commit date (UTC) is >= the cutoff, and entries are
kept when their prompt timestamp (falling back to the commit date with a
warning when missing/unparseable) is >= the cutoff.

--mine filters considered commits to those whose author email matches the
current repo/global git config user.email (case-insensitive); it is a
commit-author proxy, not prompt-authorship verification (ADR 0008). Output
never includes author names or emails. Missing/empty user.email fails exit 1.

Output is deterministic JSON (2-space indent, no HTML escaping) with fields:
rev, branch (git rev-parse --abbrev-ref <rev>; "detached HEAD" for a detached
HEAD), since (resolved RFC3339 cutoff or "all"), asOf (RFC3339), state
(present | empty | missing over the considered range after the window filter),
commitsConsidered, commitsWithoutNotes (full SHAs), notesFound, warnings,
entries. Entries are ordered by oldest-to-newest commit and deduplicated on
(conversation.source, conversation.id, entryId) keeping the first occurrence.
Each entry carries the exact log entry (redacted prompt and metadata) plus
commit, commitShort (7 chars), commitDate (RFC3339 UTC), ageDays (non-negative
floor of asOf minus entry timestamp; future clamps to 0 with a warning) and
recencyWeight.

recencyWeight uses bucketed tiered recency: 0-30 days weight 1, 31-60 days weight 0.5,
61-90 days weight 0.25, halving every further 30 days (bucketed, not continuous).
Warnings go to stderr; JSON goes to stdout.

Exit codes: 0 valid states including missing/empty logs, 1 git/note/
malformed-note/config error, 2 usage error (invalid flag/window/as-of/rev).

Details: docs/skills.md`,
	},
	{
		name:        "review-table",
		summary:     "Render the prompt/model review table and review states for a commit range",
		docs:        "docs/review.md",
		implemented: true,
		help: `promptpacket review-table — render the prompt/model review table for a commit range

Usage:
  promptpacket review-table <range> [--view table|list] [--table-only] [--criteria <text> | --criteria-file <path>] [--verdict <value>] [--json]

<range> is either a Git range containing ".." or a single commit-ish such as
HEAD. Notes are read through the deterministic extractor (never by scraping a
PR description); the command renders the prompt/model section with short
conversation identifiers, safely quoted redacted prompts, model display labels
(unresolved marker and optional effort in parentheses), an optional Branch
field when at least one entry carries a known branch or explicit unknown
attribution, an optional Origin field when any orchestrator entry is present,
and an optional reasoning tail.

--view selects the prompt/model section layout: "table" (the default, one
markdown table row per entry) or "list" (label/value blocks per entry
separated by a horizontal rule, suited to narrow screens). Any other value is
a usage error. --view only changes markdown output; --json report fields are
unchanged.

--table-only renders only the log state and prompt/model section (in the
selected view, plus warnings), with no acceptance criteria, findings or verdict
sections. PR pipeline comments use this mode so the deterministic comment stays
prompt/model-only; the interactive review adds criteria, findings and verdict
separately. --table-only cannot be combined with --criteria, --criteria-file,
--verdict or --json.

In the default full output, states are explicit:
  Log state: present | empty | missing (missing log is an advisory finding)
  Acceptance criteria: present (from --criteria/--criteria-file or the layered
    reviewCriteria setting) | missing; an in-force org policy required baseline
    is always prepended ahead of repo/machine additions and explicit flags so
    it cannot be bypassed. Invalid config or an out-of-policy value fails loud
    (exit 1); org policy not-in-force warnings print to stderr value-free.
  Verdict: withheld without external criteria or a present log; pending with
  criteria; or emitted with --verdict (no action | follow-up code review |
  suggest rework). The command never invents criteria and never reads criteria
  from the prompt log; --verdict is rejected without external criteria and a
  present log. --table-only skips config criteria entirely and refuses
  --criteria/--criteria-file/--verdict/--json as before.

Table/list text quote/escape entry text as data; entries that appear to
instruct the reviewer are surfaced as findings, never followed. Advisory only:
prompt review never blocks a PR and never replaces code review.

Reasoning-tail display truncation (Markdown only; --json keeps the full stored
tail) uses pipeline environment variables picked up at render time — they are
not repo, machine or org configuration settings:
  PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR    default 180 (integer 1..10000)
  PROMPTPACKET_TABLE_REASONING_TAIL_CEILING  default 1000 (integer 1..10000,
    must be >= floor)
  PROMPTPACKET_TABLE_REASONING_TAIL_SCALE    default 100 (integer 0..100
    percent; 0 or floor == ceiling is absolute fixed display mode)
  PROMPTPACKET_LIST_REASONING_TAIL_LENGTH    default 500 (integer 1..10000)
The table display length for a row is clamp(((max(0, prompt_runes - floor)) *
scale) / 100, floor, ceiling) with integer floor division, where prompt_runes
is the rune count of the newline-normalized prompt text; the displayed tail is
the last target runes cut at a word boundary. List view uses the list length
with the same word-boundary rule. Unset or empty variables use defaults;
invalid values fail loud (exit 2) naming the variable and constraint without
echoing the raw value.

Exit codes: 0 for valid states (including missing/empty log and missing
criteria), 1 for a Git/malformed-note/file error, 2 for usage errors or a
verdict without externally supplied criteria and a present log.

Review details: docs/review.md`,
	},
	{
		name:        "rules",
		summary:     "Validate and test custom redaction rules files and regression-test synthetic corpus cases",
		docs:        "docs/redaction-rules.md",
		implemented: true,
		help: `promptpacket rules — validate, test and regression-test custom redaction rules

Usage:
  promptpacket rules test <rules-file> <samples-file> [--json]
  promptpacket rules test --corpus <dir-or-file> [--json]

Custom redaction layers are additive on top of the always-on built-in rules
(docs/redaction-rules.md). A rules file is strict JSON with schemaVersion
"promptpacket-rules/0.1" and a rules array of {id, pattern, type} objects
(JSON only, declarative regexps, no code execution). Rule ids are diagnostic
only and never rendered into placeholders.

Single-file mode: "rules test <rules-file> <samples-file>" parses and validates
the supplied rules file, then applies the built-in rules plus only that file
(repo/org layers and the local PROMPTPACKET_RULES_FILE override are not
auto-loaded) to each sample prompt. The samples file is one prompt per line
(CR stripped, blank lines skipped). Output is value-free: per-sample placeholder
type counts and per-rule matched ids/counts, plus flags for rules that matched
every sample or no sample. Raw sample prompt text is never echoed.

Corpus regression mode: "rules test --corpus <dir-or-file>" loads synthetic
corpus case file(s) in the built-in corpus format (one JSON file or every
direct *.json file in a directory, non-recursive; strict decoding,
duplicate/unknown/rejected fields, trailing data and validation errors fail
loud naming the file and case). Every case runs against the effective redaction
stack: always-on built-in rules; inside a git work tree, committed
.promptpacket-rules.json, the pinned orgRules cache, and a valid local
PROMPTPACKET_RULES_FILE override (caches read only; no network fetch). If a git
work tree is detected but repository discovery fails, the command fails loud
value-free instead of silently testing built-ins; outside any work tree,
built-in rules plus the valid local PROMPTPACKET_RULES_FILE override (not
repo-scoped) run; an invalid/unreadable local override fails loud everywhere.
Use --corpus=<path> for a path starting with '-'; the space-separated form
treats a leading-dash token as a missing path (exit 2).

The corpus exits non-zero on any secret-bearing must-redact miss (case id,
category, placeholder types/counts and synthetic-value survival counts only).
Near-miss acceptable-loss over-redaction is reported but is not a failure; a
passing corpus exits 0. A configured layer that is not in force (invalid repo
rules, missing/stale/digest-mismatched/invalid org rules cache when orgRules is
declared, or an invalid/unreadable local override) fails loud non-zero naming
the layer-not-in-force condition (REPO REDACTION RULES ARE NOT IN FORCE,
ORG REDACTION RULES ARE NOT IN FORCE, or LOCAL REDACTION RULES ARE NOT IN
FORCE) instead of testing a weaker stack. Corpus
mode output is value-free in human, JSON and error form: case ids, categories,
placeholder types and counts only — never prompt text, secret values, rule
patterns or untrusted field values. Cases are synthetic-only; never commit a
real secret, even a dead one.

Validation rejects unknown fields, duplicate JSON object keys at any nesting
level, wrong/missing schemaVersion, missing/null rules array,
malformed/duplicate rule ids, invalid or empty-string-match/zero-width regexps
(for example .*, a*, \b, \B, ^, $), unknown placeholder types, over-limit
files/rules and patterns that match every fixed validation probe
(match-everything error). Patterns that match no probe are accepted with a
match-nothing advisory warning.

Exit codes: 0 valid rules and samples evaluated (single-file mode, including
match-nothing advisory flags), or corpus evaluated with no secret-bearing
misses; 1 invalid rules file, unreadable/empty sample input, malformed or
unreadable corpus, redaction engine error, any secret-bearing corpus miss, or a
configured redaction layer not in force (or work tree detected with failed git
discovery); 2 usage errors (missing/invalid flags or arguments, --corpus
without a path, --corpus path that does not exist, or --corpus combined with
positional arguments). Single-file mode keeps its existing mapping (missing
rules or samples input is exit 1); in corpus mode a missing or nonexistent
--corpus path is a usage error (exit 2) while an inaccessible/malformed corpus
is exit 1.

Rules file format, layering and corpus regression cases: docs/redaction-rules.md`,
	},
	{
		name:        "hook",
		summary:     "Internal git hook entry point used by installed hook shims",
		docs:        "docs/transport.md",
		implemented: true,
		help: `promptpacket hook — internal git hook entry point used by hook shims

Usage:
  promptpacket hook commit-msg <message-file>
  promptpacket hook post-commit
  promptpacket hook pre-push <remote> [remote-url]

Installed hook shims call these during git commit and git push. They are
warn-only: warnings go to stderr and the commands always exit 0 so commits and
pushes are never blocked. Commit hooks (commit-msg and post-commit) run under
a hard internal commit-path timeout from the effective hookTimeoutSeconds
setting (built-in default 5s): a slow hook warns once, stops work promptly and
exits 0 (the commit succeeds without a new trailer/note) rather than stalling
the commit. Commit hooks make no network calls; org rules and org policy come
from per-clone caches (init fetches/verifies them). The pre-push hook makes no
network call and performs no implicit remote writes (normal, --dry-run and
later-rejected branch pushes leave every remote ref unchanged); it remains a
safe no-op for installed (including legacy) shims. Publish notes explicitly
with promptpacket publish --push (preview by default) or
promptpacket backfill --push. Invalid settings or
out-of-policy explicit overrides warn loudly naming the setting and use the
documented safe fallback without blocking the commit. Normal use is through
promptpacket init, not by invoking this directly.

Configuration: docs/configuration.md
Transport details: docs/transport.md`,
	},
}

// Run executes the CLI with the arguments that follow the binary name and
// returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "-h", "--help":
		printUsage(stdout)
		return 0
	case "help":
		if len(args) == 1 {
			printUsage(stdout)
			return 0
		}
		if len(args) > 2 {
			fmt.Fprintf(stderr, "%s: help accepts at most one command name\n", binaryName)
			return 2
		}
		cmd, ok := lookup(args[1])
		if !ok {
			fmt.Fprintf(stderr, "%s: unknown command %q\n\n", binaryName, args[1])
			printUsage(stderr)
			return 2
		}
		printCommandHelp(stdout, cmd)
		return 0
	case "-v", "--version", "version":
		if err := version.ValidateProductVersion(version.Version); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", binaryName, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s %s\n", binaryName, version.Version)
		return 0
	}

	cmd, ok := lookup(args[0])
	if !ok {
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, "%s: unknown flag %q\n\n", binaryName, args[0])
		} else {
			fmt.Fprintf(stderr, "%s: unknown command %q\n\n", binaryName, args[0])
		}
		printUsage(stderr)
		return 2
	}
	if cmd.implemented {
		switch cmd.name {
		case "init":
			return runInit(args[1:], stdout, stderr)
		case "uninstall":
			return runUninstall(args[1:], stdout, stderr)
		case "config":
			return runConfig(args[1:], stdout, stderr)
		case "doctor":
			return runDoctor(args[1:], stdout, stderr)
		case "capture":
			return runCapture(args[1:], stdout, stderr)
		case "backfill":
			return runBackfill(args[1:], stdout, stderr)
		case "publish":
			return runPublish(args[1:], stdout, stderr)
		case "redact":
			return runRedact(args[1:], stdout, stderr)
		case "extract":
			return runExtract(args[1:], stdout, stderr)
		case "history":
			return runHistory(args[1:], stdout, stderr)
		case "review-table":
			return runReviewTable(args[1:], stdout, stderr)
		case "rules":
			return runRules(args[1:], stdout, stderr)
		case "hook":
			return runHook(args[1:], stdout, stderr)
		}
	}
	return runStub(cmd, args[1:], stdout, stderr)
}

func lookup(name string) (command, bool) {
	for _, cmd := range commands {
		if cmd.name == name {
			return cmd, true
		}
	}
	return command{}, false
}

// runStub handles a stubbed subcommand. It accepts -h/--help and otherwise
// reports that the command is not implemented yet, exiting cleanly.
func runStub(cmd command, args []string, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			printCommandHelp(stdout, cmd)
			return 0
		}
	}
	if len(args) > 0 {
		fmt.Fprintf(stderr, "%s %s: unexpected argument %q (this subcommand is not implemented yet)\n", binaryName, cmd.name, args[0])
		fmt.Fprintf(stderr, "Run %q for planned usage.\n", binaryName+" "+cmd.name+" --help")
		return 2
	}

	fmt.Fprintf(stdout, "%s %s: not implemented yet\n\n", binaryName, cmd.name)
	fmt.Fprintf(stdout, "%s\n", cmd.summary)
	if cmd.docs != "" {
		fmt.Fprintf(stdout, "Planned design: %s\n", cmd.docs)
	}
	return 0
}

func runInit(args []string, stdout, stderr io.Writer) int {
	var opts setup.Options
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("init")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--dry-run":
			opts.DryRun = true
		case arg == "--no-review-skill":
			opts.NoReviewSkill = true
		case arg == "--review-skill":
			opts.ReviewSkill = true
		case arg == "--ecosystem" || strings.HasPrefix(arg, "--ecosystem="):
			fmt.Fprintf(stderr, "%s init: flag %q is not implemented yet (this build wires git-notes config, hooks, reviewSkill config and the embedded skills; wrapper/ecosystem pin installation is not implemented yet)\n", binaryName, arg)
			return 2
		case arg == "--remote":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s init: --remote requires a remote name\n", binaryName)
				return 2
			}
			i++
			opts.Remote = args[i]
		case strings.HasPrefix(arg, "--remote="):
			opts.Remote = strings.TrimPrefix(arg, "--remote=")
			if opts.Remote == "" {
				fmt.Fprintf(stderr, "%s init: --remote requires a remote name\n", binaryName)
				return 2
			}
		case arg == "--accept-public-repo":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s init: --accept-public-repo requires the displayed repository name (for example owner/repo)\n", binaryName)
				return 2
			}
			i++
			opts.AcceptPublicRepo = args[i]
			if strings.TrimSpace(opts.AcceptPublicRepo) == "" {
				fmt.Fprintf(stderr, "%s init: --accept-public-repo requires a non-empty displayed repository name\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "--accept-public-repo="):
			opts.AcceptPublicRepo = strings.TrimPrefix(arg, "--accept-public-repo=")
			if strings.TrimSpace(opts.AcceptPublicRepo) == "" {
				fmt.Fprintf(stderr, "%s init: --accept-public-repo requires a non-empty displayed repository name\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s init: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s init: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	if opts.NoReviewSkill && opts.ReviewSkill {
		fmt.Fprintf(stderr, "%s init: --no-review-skill and --review-skill cannot be combined\n", binaryName)
		return 2
	}

	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s init: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := setup.Init(repo, opts)
	if err != nil {
		var gateErr *setup.PublicRepoGateError
		if errors.As(err, &gateErr) {
			fmt.Fprintf(stderr, "%s init: %v\n", binaryName, gateErr)
			return 2
		}
		fmt.Fprintf(stderr, "%s init: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	if opts.DryRun {
		fmt.Fprintf(stdout, "%s init (dry run): repository %s\n", binaryName, res.RepoRoot)
		if len(res.Actions) == 0 {
			fmt.Fprintf(stdout, "No changes needed; repository already configured.\n")
		} else {
			for _, a := range res.Actions {
				fmt.Fprintf(stdout, "[dry-run] %s\n", a)
			}
		}
	} else {
		fmt.Fprintf(stdout, "%s init: repository %s\n", binaryName, res.RepoRoot)
		if len(res.Actions) == 0 {
			fmt.Fprintf(stdout, "Already configured; no changes made.\n")
		} else {
			for _, a := range res.Actions {
				fmt.Fprintf(stdout, " - %s\n", a)
			}
		}
	}
	if res.Remote != "" {
		fmt.Fprintf(stdout, "Notes wiring: remote %s fetch refspec, notes.rewriteRef=refs/notes/promptpacket, notes.rewriteMode=concatenate\n", res.Remote)
	} else {
		fmt.Fprintf(stdout, "Notes wiring: no remote found (fetch refspec skipped); notes.rewriteRef and rewriteMode configured\n")
	}
	fmt.Fprintf(stdout, "Hooks: commit-msg, post-commit, pre-push (warn-only; existing hooks preserved and chained; pre-push performs no remote writes — publish notes explicitly with `promptpacket publish --push`)\n")
	if res.ReviewSkillEnabled {
		fmt.Fprintf(stdout, "PromptPacket skills: enabled (version %s) — target paths: %s\n", res.ReviewSkillVersion, strings.Join(res.ReviewSkillPaths, ", "))
	} else {
		fmt.Fprintf(stdout, "PromptPacket skills: opted out (.promptpacket.json reviewSkill=false); existing skill files left untouched\n")
	}
	if res.RepoRulesPresent {
		fmt.Fprintf(stdout, "Redaction rules: committed %s valid (%d rule(s))\n", rulelayers.RepoRulesFile, res.RepoRulesCount)
	} else {
		fmt.Fprintf(stdout, "Redaction rules: no committed %s (built-in rules always run; repo layer optional)\n", rulelayers.RepoRulesFile)
	}
	if res.OrgRulesConfigured {
		if res.OrgRulesInForce {
			fmt.Fprintf(stdout, "Org rules: in force (pinned orgRules cache present under git-common-dir promptpacket/%s)\n", rulelayers.OrgRulesCacheRulesName)
		} else if opts.DryRun {
			fmt.Fprintf(stdout, "Org rules: configured; cache fetch/pin planned (not in force until init writes the cache)\n")
		} else {
			fmt.Fprintf(stdout, "Org rules: configured but NOT IN FORCE (see warning above; run promptpacket init after fixing)\n")
		}
	} else {
		fmt.Fprintf(stdout, "Org rules: not configured (.promptpacket.json has no orgRules include)\n")
	}
	if res.OrgPolicyConfigured {
		if res.OrgPolicyInForce {
			fmt.Fprintf(stdout, "Org policy: in force (pinned orgPolicy cache present under git-common-dir promptpacket/%s)\n", rulelayers.OrgPolicyCachePolicyName)
		} else if opts.DryRun {
			fmt.Fprintf(stdout, "Org policy: configured; cache fetch/pin planned (not in force until init writes the cache)\n")
		} else {
			fmt.Fprintf(stdout, "Org policy: configured but NOT IN FORCE (see warning above; run promptpacket init after fixing)\n")
		}
	} else {
		fmt.Fprintf(stdout, "Org policy: not configured (.promptpacket.json has no orgPolicy include)\n")
	}
	visibilityLabel := string(res.Visibility)
	if res.Visibility == setup.VisibilityUnknown {
		visibilityLabel = "unknown (treated as public)"
	}
	if res.Visibility == setup.VisibilityPrivate {
		fmt.Fprintf(stdout, "Public-repo lock: visibility %s for %q — private repository; no acknowledgment required\n", visibilityLabel, res.RepositoryName)
	} else {
		fmt.Fprintf(stdout, "Public-repo lock: visibility %s for %q — public-repo acknowledgment accepted\n", visibilityLabel, res.RepositoryName)
	}
	fmt.Fprintf(stdout, "Not implemented by this build of init (planned in docs/init-design.md):\n")
	fmt.Fprintf(stdout, " - wrapper / version pin installation (npm dev dependency, pip pin, config pin + binary cache)\n")
	fmt.Fprintf(stdout, " - --ecosystem override and ecosystem detection for wrapper pins\n")
	fmt.Fprintf(stdout, "Repository config .promptpacket.json currently records reviewSkill and preserves other fields; version/ecosystem/harnesses pin fields arrive with wrapper/pin installation.\n")
	fmt.Fprintf(stdout, "Per-clone notes config and hooks are not committed; re-run init in every clone.\n")
	return 0
}

const uninstallSchemaVersion = "promptpacket-uninstall/0.1"

type uninstallReport struct {
	SchemaVersion        string   `json:"schemaVersion"`
	DryRun               bool     `json:"dryRun"`
	OK                   bool     `json:"ok"`
	ExitCode             int      `json:"exitCode"`
	Error                string   `json:"error,omitempty"`
	RepoRoot             string   `json:"repoRoot"`
	HooksDir             string   `json:"hooksDir"`
	Actions              []string `json:"actions"`
	Warnings             []string `json:"warnings"`
	NotesRef             string   `json:"notesRef"`
	NotesRefExists       bool     `json:"notesRefExists"`
	NotesRefDeleted      bool     `json:"notesRefDeleted"`
	NotesRefPreserved    bool     `json:"notesRefPreserved"`
	DeleteNotesRequested bool     `json:"deleteNotesRequested"`
}

func printUninstallPlain(w io.Writer, res setup.UninstallResult, failed bool) {
	if res.DryRun {
		fmt.Fprintf(w, "%s uninstall (dry run): repository %s\n", binaryName, res.RepoRoot)
	} else {
		fmt.Fprintf(w, "%s uninstall: repository %s\n", binaryName, res.RepoRoot)
	}
	if len(res.Actions) == 0 {
		switch {
		case failed && res.DryRun:
			fmt.Fprintf(w, "No planned actions were reported before the failure.\n")
		case failed:
			fmt.Fprintf(w, "No actions were applied before the failure.\n")
		case res.DryRun:
			fmt.Fprintf(w, "No changes needed; repository already clean.\n")
		default:
			fmt.Fprintf(w, "Already clean; no changes made.\n")
		}
	} else {
		for _, a := range res.Actions {
			if res.DryRun {
				fmt.Fprintf(w, "[dry-run] %s\n", a)
			} else {
				fmt.Fprintf(w, " - %s\n", a)
			}
		}
	}
	switch {
	case res.NotesRefDeleted:
		fmt.Fprintf(w, "Notes ref %s: deleted locally (other clones/remotes may retain notes; commits remain without PromptPacket trailers).\n", res.NotesRef)
	case res.DeleteNotesRequested && res.DryRun && res.NotesRefExists:
		fmt.Fprintf(w, "Notes ref %s: planned for local deletion only (dry run; no deletion performed; no network).\n", res.NotesRef)
	case res.DeleteNotesRequested && res.DryRun:
		fmt.Fprintf(w, "Notes ref %s: not present; nothing would be deleted (dry run; no network).\n", res.NotesRef)
	case res.DeleteNotesRequested && !res.NotesRefExists:
		fmt.Fprintf(w, "Notes ref %s: not present; nothing to delete.\n", res.NotesRef)
	case res.DeleteNotesRequested:
		fmt.Fprintf(w, "Notes ref %s: preserved (nothing deleted).\n", res.NotesRef)
	default:
		fmt.Fprintf(w, "Notes ref %s: preserved (not deleted by default; pass --delete-notes to delete only the local ref; other clones and remotes may retain notes).\n", res.NotesRef)
	}
}

func runUninstall(args []string, stdout, stderr io.Writer) int {
	dryRun := false
	jsonOutput := false
	deleteNotes := false
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("uninstall")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--dry-run":
			dryRun = true
		case arg == "--json":
			jsonOutput = true
		case arg == "--delete-notes":
			deleteNotes = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s uninstall: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s uninstall: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s uninstall: not a git work tree\n", binaryName)
		return 1
	}
	res, uninstErr := setup.Uninstall(repo, setup.UninstallOptions{DryRun: dryRun, DeleteNotes: deleteNotes})
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	exitCode := 0
	errMessage := ""
	if uninstErr != nil {
		exitCode = 1
		errMessage = uninstErr.Error()
	}
	if jsonOutput {
		rep := uninstallReport{
			SchemaVersion:        uninstallSchemaVersion,
			DryRun:               res.DryRun,
			OK:                   uninstErr == nil,
			ExitCode:             exitCode,
			Error:                errMessage,
			RepoRoot:             res.RepoRoot,
			HooksDir:             res.HooksDir,
			Actions:              res.Actions,
			Warnings:             res.Warnings,
			NotesRef:             res.NotesRef,
			NotesRefExists:       res.NotesRefExists,
			NotesRefDeleted:      res.NotesRefDeleted,
			NotesRefPreserved:    res.NotesRefPreserved,
			DeleteNotesRequested: res.DeleteNotesRequested,
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "%s uninstall: failed to write output\n", binaryName)
			return 1
		}
		if uninstErr != nil {
			fmt.Fprintf(stderr, "%s uninstall: %s\n", binaryName, errMessage)
		}
		return exitCode
	}
	printUninstallPlain(stdout, res, uninstErr != nil)
	if uninstErr != nil {
		fmt.Fprintf(stderr, "%s uninstall: %s\n", binaryName, errMessage)
		return 1
	}
	return 0
}

const configSchemaVersion = "promptpacket-config/0.1"

const redactionFloorNote = "Built-in redaction (known-format, context-keyword and entropy rules, thresholds and passes) is always on and immutable; no configuration layer can disable or weaken it, and custom rules are additive only."

type configSettingReport struct {
	Key              string               `json:"key"`
	Type             string               `json:"type"`
	Value            any                  `json:"value"`
	Source           string               `json:"source"`
	PolicyConstraint string               `json:"policyConstraint,omitempty"`
	PolicyLocked     bool                 `json:"policyLocked,omitempty"`
	PolicyBounds     *config.PolicyBounds `json:"policyBounds,omitempty"`
}

type configReport struct {
	SchemaVersion        string                `json:"schemaVersion"`
	RepoConfigPath       string                `json:"repoConfigPath"`
	RepoConfigPresent    bool                  `json:"repoConfigPresent"`
	MachineConfigPath    string                `json:"machineConfigPath"`
	MachineConfigPresent bool                  `json:"machineConfigPresent"`
	Settings             []configSettingReport `json:"settings"`
	OrgPolicy            config.PolicyStatus   `json:"orgPolicy"`
	RedactionFloor       struct {
		Immutable bool   `json:"immutable"`
		Note      string `json:"note"`
	} `json:"redactionFloor"`
}

func runConfig(args []string, stdout, stderr io.Writer) int {
	jsonOutput := false
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("config")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--json":
			jsonOutput = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s config: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s config: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s config: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	eff := config.Load(config.LoadOptions{RepoRoot: repo.Root, CommonGitDir: repo.CommonGitDir()})
	if err := eff.HardError(); err != nil {
		fmt.Fprintf(stderr, "%s config: %v\n", binaryName, err)
		return 1
	}
	for _, w := range eff.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	report := configReport{
		SchemaVersion:        configSchemaVersion,
		RepoConfigPath:       eff.RepoPath,
		RepoConfigPresent:    eff.RepoExists,
		MachineConfigPath:    eff.MachinePath,
		MachineConfigPresent: eff.MachineExists,
		OrgPolicy:            eff.Policy,
	}
	report.RedactionFloor.Immutable = true
	report.RedactionFloor.Note = redactionFloorNote
	for _, sv := range eff.Settings {
		report.Settings = append(report.Settings, configSettingReport{
			Key:              sv.Key,
			Type:             string(sv.Kind),
			Value:            sv.Value(),
			Source:           sv.Source,
			PolicyConstraint: sv.PolicyConstraint,
			PolicyLocked:     sv.PolicyLocked,
			PolicyBounds:     sv.PolicyBounds,
		})
	}
	if jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "%s config: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "%s config: effective configuration (precedence: default -> repo -> machine -> org-policy bounds/locks)\n", binaryName)
	fmt.Fprintf(stdout, "Config paths:\n")
	fmt.Fprintf(stdout, "  repo config:    %s (%s)\n", eff.RepoPath, presenceLabel(eff.RepoExists))
	fmt.Fprintf(stdout, "  machine config: %s (%s)\n", eff.MachinePath, presenceLabel(eff.MachineExists))
	fmt.Fprintf(stdout, "Settings:\n")
	for _, sv := range eff.Settings {
		line := fmt.Sprintf("  %s = %s (source: %s", sv.Key, sv.DisplayValue(), sv.Source)
		if sv.PolicyConstraint != "" {
			line += "; org policy: " + sv.PolicyConstraint
		}
		line += ")"
		fmt.Fprintln(stdout, line)
	}
	switch {
	case !eff.Policy.Configured:
		fmt.Fprintf(stdout, "Org policy: not configured (.promptpacket.json has no orgPolicy pointer)\n")
	case eff.Policy.InForce:
		paths := policyCachePathsText(eff.Policy)
		p := eff.Policy.Pointer
		if p != nil {
			fmt.Fprintf(stdout, "Org policy: in force (source %s path %s commit %s%s)\n", p.Source, p.Path, p.Commit, paths)
		} else {
			fmt.Fprintf(stdout, "Org policy: in force%s\n", paths)
		}
	default:
		fmt.Fprintf(stdout, "Org policy: configured but NOT IN FORCE (%s%s)\n", eff.Policy.Reason, policyCachePathsText(eff.Policy))
	}
	fmt.Fprintf(stdout, "Redaction floor: %s\n", redactionFloorNote)
	return 0
}

func policyCachePathsText(status config.PolicyStatus) string {
	orUnavailable := func(path string) string {
		if strings.TrimSpace(path) == "" {
			return "(unavailable)"
		}
		return path
	}
	return fmt.Sprintf("; cache %s; meta %s", orUnavailable(status.CachePath), orUnavailable(status.MetaPath))
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	jsonOutput := false
	fix := false
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("doctor")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--json":
			jsonOutput = true
		case arg == "--fix":
			fix = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s doctor: unknown flag %q\n", binaryName, arg)
			return setup.DoctorExitUsage
		default:
			fmt.Fprintf(stderr, "%s doctor: unexpected argument %q\n", binaryName, arg)
			return setup.DoctorExitUsage
		}
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s doctor: not a git work tree: %v\n", binaryName, err)
		return setup.DoctorExitBroken
	}
	report := setup.Doctor(repo, setup.DoctorOptions{Fix: fix})
	if jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "%s doctor: failed to write output: %v\n", binaryName, err)
			return setup.DoctorExitBroken
		}
		return report.ExitCode
	}
	printDoctorReport(stdout, report, fix)
	return report.ExitCode
}

func printDoctorReport(w io.Writer, report setup.DoctorReport, fix bool) {
	fmt.Fprintf(w, "%s doctor: repository %s\n", binaryName, report.RepoRoot)
	if report.RepositoryName != "" {
		vis := report.Visibility
		if report.Visibility == string(setup.VisibilityUnknown) {
			vis = "unknown (treated as public)"
		}
		fmt.Fprintf(w, "Repository: %s (visibility: %s)\n", report.RepositoryName, vis)
	}
	broken, warn, deferred, ok := 0, 0, 0, 0
	for _, c := range report.Checks {
		switch c.Status {
		case setup.DoctorStatusBroken:
			broken++
		case setup.DoctorStatusWarn:
			warn++
		case setup.DoctorStatusDeferred:
			deferred++
		default:
			ok++
		}
	}
	fmt.Fprintf(w, "\nOverall: %s (%d broken, %d degraded, %d deferred, %d ok)\n\n", strings.ToUpper(report.Status), broken, warn, deferred, ok)
	autoFixable := 0
	for _, c := range report.Checks {
		fmt.Fprintf(w, "[%s] %s: %s\n", c.Status, c.Title, c.Summary)
		for _, d := range c.Details {
			fmt.Fprintf(w, "    - %s\n", d)
		}
		if c.Fix != "" {
			fmt.Fprintf(w, "    fix: %s\n", c.Fix)
		}
		if c.AutoFixable {
			autoFixable++
		}
		fmt.Fprintln(w)
	}
	if fix {
		if len(report.Fixes) == 0 {
			if report.Status == setup.DoctorOverallHealthy {
				fmt.Fprintf(w, "Applied safe repairs: none were needed.\n")
			} else {
				fmt.Fprintf(w, "Applied safe repairs: none; the remaining issues are not auto-fixable (see the fix lines above).\n")
			}
		} else {
			fmt.Fprintf(w, "Applied safe repairs:\n")
			for _, f := range report.Fixes {
				state := "applied"
				if !f.Applied {
					state = "failed"
				}
				fmt.Fprintf(w, "  %d. [%s] %s\n", f.Step, state, f.Description)
				if f.Reason != "" {
					fmt.Fprintf(w, "     reason: %s\n", f.Reason)
				}
			}
		}
		fmt.Fprintln(w)
	} else if autoFixable > 0 {
		fmt.Fprintf(w, "Safe repairs are available for %d check(s); run \"%s doctor --fix\" to apply them (safe, reversible, announced; no network, config, skill or acknowledgment writes).\n\n", autoFixable, binaryName)
	}
	if len(report.Deferred) > 0 {
		fmt.Fprintf(w, "Deferred checks:\n")
		for _, d := range report.Deferred {
			fmt.Fprintf(w, "  - %s\n", d)
		}
	}
}

func presenceLabel(present bool) string {
	if present {
		return "present"
	}
	return "not present"
}

// captureReport is the value-free JSON shape of `promptpacket capture --json`.
type captureReport struct {
	SchemaVersion    string                 `json:"schemaVersion"`
	DryRun           bool                   `json:"dryRun"`
	CapturedEntries  int                    `json:"capturedEntries"`
	PendingEntries   int                    `json:"pendingEntries"`
	PendingWritten   bool                   `json:"pendingWritten"`
	WatermarkUpdated bool                   `json:"watermarkUpdated"`
	ExcludedCount    int                    `json:"excludedCount"`
	Warnings         []string               `json:"warnings,omitempty"`
	Providers        []capture.ProviderInfo `json:"providers,omitempty"`
}

// orchestratorMatcherForCLI builds the effective direct-child orchestrator
// matcher (ADR 0016) for manual command paths from the effective
// orchestratorPromptCapture setting, committed repo orchestratorCaptureRules
// and the local per-clone exact-session key, printing value-free local-rule
// warnings on stderr.
func orchestratorMatcherForCLI(repo gitutil.Repo, eff config.Effective, stderr io.Writer) orchestrator.Matcher {
	enabled := eff.Bool(config.SettingOrchestratorPromptCapture)
	if !enabled {
		// Default inactive path: do not read the local exact-session key (no
		// extra git config child, no malformed-key warning) when the effective
		// setting is false.
		return orchestrator.NewMatcher(false, nil)
	}
	local := orchestrator.LoadLocalRulesContext(context.Background(), repo)
	for _, w := range orchestrator.LocalRuleWarnings(local) {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	return orchestrator.NewMatcher(enabled, orchestrator.CombineRules(eff.OrchestratorRules, local.Rules))
}

// effectiveBoolSetting returns the effective boolean for key, falling back to
// its built-in default when the resolved map has no entry for it (pure seam
// tests). Used for reasoningTailCapture (built-in default true).
func effectiveBoolSetting(eff config.Effective, key string) bool {
	if _, ok := eff.ByKey[key]; ok {
		return eff.Bool(key)
	}
	return config.DefaultBool(key)
}

func runCapture(args []string, stdout, stderr io.Writer) int {
	dryRun := false
	jsonOutput := false
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("capture")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--dry-run":
			dryRun = true
		case arg == "--json":
			jsonOutput = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s capture: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s capture: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s capture: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	eff := config.Load(config.LoadOptions{RepoRoot: repo.Root, CommonGitDir: repo.CommonGitDir()})
	if err := eff.HardError(); err != nil {
		fmt.Fprintf(stderr, "%s capture: %v\n", binaryName, err)
		return 1
	}
	for _, w := range eff.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	loadedRules := rulelayers.LoadForRepo(repo)
	for _, w := range loadedRules.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	if eff.PrivacyLayerUnavailable(loadedRules) {
		fmt.Fprintf(stderr, "%s capture: configured repository/org privacy layer is not in force; no prompt log written and capture watermark not advanced; restore connectivity and re-pull policy/rules with promptpacket init, then re-run capture (after restoration, promptpacket backfill can attach missed commits)\n", binaryName)
		return 1
	}
	reasoningLen := config.DefaultInt(config.SettingReasoningTailLength)
	if _, ok := eff.ByKey[config.SettingReasoningTailLength]; ok {
		reasoningLen = eff.Int(config.SettingReasoningTailLength)
	}
	omitReasoningTail := !effectiveBoolSetting(eff, config.SettingReasoningTailCapture)
	matcher := orchestratorMatcherForCLI(repo, eff, stderr)
	res, err := capture.Sync(context.Background(), capture.Options{
		Repo:                repo,
		CommonGitDir:        repo.CommonGitDir(),
		PendingPath:         transport.PendingPath(repo),
		RuleSets:            loadedRules.RuleSets,
		ReasoningTailLength: reasoningLen,
		OmitReasoningTail:   omitReasoningTail,
		OrchestratorMatcher: matcher,
		DryRun:              dryRun,
	})
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: capture: %s\n", binaryName, w)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s capture: %v\n", binaryName, err)
		return 1
	}
	if jsonOutput {
		rep := captureReport{
			SchemaVersion:    "promptpacket-capture/0.1",
			DryRun:           dryRun,
			CapturedEntries:  res.CapturedEntries,
			PendingEntries:   res.PendingEntries,
			PendingWritten:   res.PendingWritten,
			WatermarkUpdated: res.WatermarkUpdated,
			ExcludedCount:    res.ExcludedCount,
			Warnings:         res.Warnings,
			Providers:        res.Providers,
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "%s capture: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}
	switch {
	case dryRun:
		fmt.Fprintf(stdout, "%s capture (dry run): %d new redacted entr(y/ies) would be captured; excluded/skipped %d record(s); no pending spool or watermark written\n", binaryName, res.CapturedEntries, res.ExcludedCount)
	case res.CapturedEntries > 0 || res.PendingWritten:
		fmt.Fprintf(stdout, "%s capture: captured %d new redacted entr(y/ies) into pending spool (%d pending total); watermark updated: %t\n", binaryName, res.CapturedEntries, res.PendingEntries, res.WatermarkUpdated)
	default:
		fmt.Fprintf(stdout, "%s capture: no new human prompts to capture (pending spool left untouched)\n", binaryName)
	}
	return 0
}

type backfillReport struct {
	SchemaVersion string `json:"schemaVersion"`
	OK            bool   `json:"ok"`
	ExitCode      int    `json:"exitCode"`
	Error         string `json:"error,omitempty"`
	backfill.Result
}

func runBackfill(args []string, stdout, stderr io.Writer) int {
	rangeSpec := ""
	rangeSet := false
	branch := ""
	branchSet := false
	base := ""
	baseSet := false
	includeStale := false
	dryRun := false
	jsonOutput := false
	push := false
	remote := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("backfill")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--dry-run":
			dryRun = true
		case arg == "--json":
			jsonOutput = true
		case arg == "--push":
			push = true
		case arg == "--include-stale":
			includeStale = true
		case arg == "--range":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(stderr, "%s backfill: --range requires a value\n", binaryName)
				return 2
			}
			i++
			rangeSpec = args[i]
			rangeSet = true
		case strings.HasPrefix(arg, "--range="):
			rangeSpec = strings.TrimPrefix(arg, "--range=")
			rangeSet = true
		case arg == "--branch":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(stderr, "%s backfill: --branch requires a value\n", binaryName)
				return 2
			}
			i++
			branch = args[i]
			branchSet = true
		case strings.HasPrefix(arg, "--branch="):
			branch = strings.TrimPrefix(arg, "--branch=")
			branchSet = true
		case arg == "--base":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(stderr, "%s backfill: --base requires a value\n", binaryName)
				return 2
			}
			i++
			base = args[i]
			baseSet = true
		case strings.HasPrefix(arg, "--base="):
			base = strings.TrimPrefix(arg, "--base=")
			baseSet = true
		case arg == "--remote":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(stderr, "%s backfill: --remote requires a value\n", binaryName)
				return 2
			}
			i++
			remote = args[i]
		case strings.HasPrefix(arg, "--remote="):
			remote = strings.TrimPrefix(arg, "--remote=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s backfill: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s backfill: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	if rangeSet {
		trimmedRange := strings.TrimSpace(rangeSpec)
		if trimmedRange == "" || strings.HasPrefix(trimmedRange, "-") {
			fmt.Fprintf(stderr, "%s backfill: --range must be a non-empty git range or commit\n", binaryName)
			return 2
		}
	}
	if branchSet {
		if err := backfill.ValidateTargetRef(branch, "--branch"); err != nil {
			fmt.Fprintf(stderr, "%s backfill: %v\n", binaryName, err)
			return 2
		}
	}
	if baseSet {
		if err := backfill.ValidateTargetRef(base, "--base"); err != nil {
			fmt.Fprintf(stderr, "%s backfill: %v\n", binaryName, err)
			return 2
		}
	}
	rangeArg := ""
	if rangeSet {
		rangeArg = rangeSpec
	}
	branchArg := ""
	if branchSet {
		branchArg = branch
	}
	baseArg := ""
	if baseSet {
		baseArg = base
	}
	if _, err := backfill.ResolveTargetRange(rangeArg, branchArg, baseArg); err != nil {
		fmt.Fprintf(stderr, "%s backfill: %v\n", binaryName, err)
		return 2
	}
	if remote != "" && !push {
		fmt.Fprintf(stderr, "%s backfill: --remote requires --push\n", binaryName)
		return 2
	}
	if strings.HasPrefix(strings.TrimSpace(remote), "-") || strings.ContainsAny(strings.TrimSpace(remote), " \t\r\n") {
		fmt.Fprintf(stderr, "%s backfill: invalid --remote value\n", binaryName)
		return 2
	}
	if dryRun && push {
		fmt.Fprintf(stderr, "%s backfill: --push cannot be combined with --dry-run\n", binaryName)
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s backfill: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	eff := config.Load(config.LoadOptions{RepoRoot: repo.Root, CommonGitDir: repo.CommonGitDir()})
	if err := eff.HardError(); err != nil {
		fmt.Fprintf(stderr, "%s backfill: %v\n", binaryName, err)
		return 1
	}
	for _, w := range eff.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	loadedRules := rulelayers.LoadForRepo(repo)
	for _, w := range loadedRules.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	if eff.PrivacyLayerUnavailable(loadedRules) {
		fmt.Fprintf(stderr, "%s backfill: %s\n", binaryName, backfill.PrivacyLayerUnavailableError)
		return 1
	}
	reasoningLen := config.DefaultInt(config.SettingReasoningTailLength)
	if _, ok := eff.ByKey[config.SettingReasoningTailLength]; ok {
		reasoningLen = eff.Int(config.SettingReasoningTailLength)
	}
	omitReasoningTail := !effectiveBoolSetting(eff, config.SettingReasoningTailCapture)
	staleDays := config.DefaultInt(config.SettingAttachStaleWindowDays)
	if _, ok := eff.ByKey[config.SettingAttachStaleWindowDays]; ok {
		staleDays = eff.Int(config.SettingAttachStaleWindowDays)
	}
	matcher := orchestratorMatcherForCLI(repo, eff, stderr)
	res, err := backfill.Run(context.Background(), backfill.Options{
		Repo:                repo,
		CommonGitDir:        repo.CommonGitDir(),
		Range:               rangeSpec,
		Branch:              branch,
		Base:                base,
		RuleSets:            loadedRules.RuleSets,
		ReasoningTailLength: reasoningLen,
		OmitReasoningTail:   omitReasoningTail,
		StaleWindowDays:     staleDays,
		IncludeStale:        includeStale,
		OrchestratorMatcher: matcher,
		DryRun:              dryRun,
		Push:                push,
		Remote:              remote,
	})
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: backfill: %s\n", binaryName, w)
	}
	if err != nil {
		if jsonOutput {
			rep := backfillReport{SchemaVersion: "promptpacket-backfill/0.1", OK: false, ExitCode: 1, Error: err.Error(), Result: res}
			enc := json.NewEncoder(stdout)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			if werr := enc.Encode(rep); werr != nil {
				fmt.Fprintf(stderr, "%s backfill: failed to write output: %v\n", binaryName, werr)
			}
		} else if push {
			printBackfillPublicationFailure(stdout, res)
		}
		fmt.Fprintf(stderr, "%s backfill: %v\n", binaryName, err)
		return 1
	}
	if jsonOutput {
		rep := backfillReport{SchemaVersion: "promptpacket-backfill/0.1", OK: true, ExitCode: 0, Result: res}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "%s backfill: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}
	verb := "attached"
	if dryRun {
		verb = "would attach"
	}
	switch {
	case res.EntriesAttached > 0:
		fmt.Fprintf(stdout, "%s backfill%s: %s %d redacted entr(y/ies) across %d commit(s) in %s; skipped %d entr(y/ies); capture-excluded %d record(s); commits already logged: %d\n",
			binaryName, map[bool]string{true: " (dry run)", false: ""}[dryRun], verb, res.EntriesAttached, res.CommitsAttached, res.Range, res.EntriesSkipped, res.ExcludedCount, res.CommitsAlreadyLogged)
		for _, a := range res.Attachments {
			fmt.Fprintf(stdout, "  %s  %d entr(y/ies)\n", a.ShortCommit, a.Entries)
		}
	default:
		fmt.Fprintf(stdout, "%s backfill%s: no redacted prompts to attach in %s (skipped %d entr(y/ies); capture-excluded %d record(s); commits already logged: %d)\n",
			binaryName, map[bool]string{true: " (dry run)", false: ""}[dryRun], res.Range, res.EntriesSkipped, res.ExcludedCount, res.CommitsAlreadyLogged)
	}
	if res.IncludeStale {
		fmt.Fprintf(stdout, "%s backfill: --include-stale bypassed the attachStaleWindowDays cutoff for this run; stale entries were eligible (existing notes never overwritten; watermark-advance gate unchanged)\n", binaryName)
	}
	if push && res.PublicationStatus != "" {
		fmt.Fprintf(stdout, "%s backfill: publication status: %s", binaryName, res.PublicationStatus)
		if res.PushRemote != "" {
			fmt.Fprintf(stdout, " (remote %s", res.PushRemote)
			if res.PushAttempts > 0 {
				fmt.Fprintf(stdout, ", push attempts: %d", res.PushAttempts)
			}
			fmt.Fprintf(stdout, ")")
		}
		fmt.Fprintf(stdout, "\n")
		if res.MergedFromRemoteNoteCount > 0 {
			fmt.Fprintf(stdout, "%s backfill: reconciled %d remote note(s) into local notes (both authors' notes preserved, no note dropped)\n", binaryName, res.MergedFromRemoteNoteCount)
		}
		if res.Recovery != "" {
			fmt.Fprintf(stdout, "%s backfill: recovery: %s\n", binaryName, res.Recovery)
		}
	}
	if res.Pushed {
		fmt.Fprintf(stdout, "%s backfill: pushed %s to %s\n", binaryName, logschema.NoteRef, res.PushRemote)
	}
	return 0
}

func printBackfillPublicationFailure(w io.Writer, res backfill.Result) {
	fmt.Fprintf(w, "%s backfill: publication status: failed", binaryName)
	if res.PushRemote != "" {
		fmt.Fprintf(w, " (remote %s", res.PushRemote)
		if res.PushAttempts > 0 {
			fmt.Fprintf(w, ", push attempts: %d", res.PushAttempts)
		}
		fmt.Fprintf(w, ")")
	}
	fmt.Fprintf(w, "\n")
	if res.Recovery != "" {
		fmt.Fprintf(w, "%s backfill: recovery: %s\n", binaryName, res.Recovery)
	}
}

type publishReport struct {
	SchemaVersion string `json:"schemaVersion"`
	OK            bool   `json:"ok"`
	ExitCode      int    `json:"exitCode"`
	Error         string `json:"error,omitempty"`
	publish.Result
}

func runPublish(args []string, stdout, stderr io.Writer) int {
	push := false
	dryRun := false
	jsonOutput := false
	remote := "origin"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("publish")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--push":
			push = true
		case arg == "--dry-run":
			dryRun = true
		case arg == "--json":
			jsonOutput = true
		case arg == "--remote":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(stderr, "%s publish: --remote requires a configured git remote name\n", binaryName)
				return 2
			}
			i++
			remote = args[i]
		case strings.HasPrefix(arg, "--remote="):
			remote = strings.TrimPrefix(arg, "--remote=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s publish: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s publish: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	if push && dryRun {
		fmt.Fprintf(stderr, "%s publish: --push cannot be combined with --dry-run\n", binaryName)
		return 2
	}
	if err := publish.ValidateRemoteName(remote); err != nil {
		fmt.Fprintf(stderr, "%s publish: invalid --remote value: %v\n", binaryName, err)
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s publish: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := publish.Run(context.Background(), publish.Options{Repo: repo, Remote: remote, Push: push})
	if err != nil {
		if res.Status == "" {
			res.Status = "failed"
		}
		if jsonOutput {
			rep := publishReport{SchemaVersion: publish.SchemaVersion, OK: false, ExitCode: 1, Error: err.Error(), Result: res}
			enc := json.NewEncoder(stdout)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			if werr := enc.Encode(rep); werr != nil {
				fmt.Fprintf(stderr, "%s publish: failed to write output: %v\n", binaryName, werr)
			}
		} else if res.Remote != "" {
			printPublishPlain(stdout, res)
		}
		fmt.Fprintf(stderr, "%s publish: %v\n", binaryName, err)
		return 1
	}
	if jsonOutput {
		rep := publishReport{SchemaVersion: publish.SchemaVersion, OK: true, ExitCode: 0, Result: res}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if werr := enc.Encode(rep); werr != nil {
			fmt.Fprintf(stderr, "%s publish: failed to write output: %v\n", binaryName, werr)
			return 1
		}
		return 0
	}
	printPublishPlain(stdout, res)
	return 0
}

func printPublishPlain(w io.Writer, res publish.Result) {
	mode := "preview"
	switch {
	case res.Pushed:
		mode = "published"
	case !res.DryRun:
		mode = "push"
	}
	fmt.Fprintf(w, "%s publish (%s): remote %s, %s\n", binaryName, mode, res.Remote, res.NotesRef)
	switch res.Status {
	case "no-notes":
		fmt.Fprintf(w, "Status: no-notes — neither the local nor the remote %s ref exists; nothing to publish.\n", res.NotesRef)
	case "no-local-notes":
		fmt.Fprintf(w, "Status: no-local-notes — remote %s has %d note(s) not in this clone; `promptpacket publish --push` fetches and reconciles them into local notes (non-force; never forced or deleted).\n", res.NotesRef, res.MergeFromRemoteNoteCount)
	case "synced":
		fmt.Fprintf(w, "Status: synced — local %s matches the remote notes content; nothing left to publish or reconcile.\n", res.NotesRef)
	case "pending":
		fmt.Fprintf(w, "Status: pending — %d note commit(s) and %d note(s) are ready to publish to remote %s (non-force).\n", res.PendingCommitCount, res.PendingNoteCount, res.Remote)
		printPublishNoteList(w, res.PendingNotes)
		if res.PendingNotesRemainder > 0 {
			fmt.Fprintf(w, "  ... and %d more note(s) not shown (bounded preview)\n", res.PendingNotesRemainder)
		}
		if res.DryRun {
			fmt.Fprintf(w, "Preview only: no remote writes and no local ref changes. Run `promptpacket publish --push` to publish explicitly (non-force; never force-push or delete; reconciles both authors' notes with bounded retry).\n")
		}
	case "remote-ahead":
		fmt.Fprintf(w, "Status: remote-ahead — remote %s has %d note(s) not in this clone; `promptpacket publish --push` fetches and reconciles them into local notes without a remote write (non-force; never forced or deleted).\n", res.NotesRef, res.MergeFromRemoteNoteCount)
	case "diverged":
		fmt.Fprintf(w, "Status: diverged — local and remote %s histories differ; `promptpacket publish --push` fetches the remote notes, merges both authors' notes without dropping either, and pushes the reconciled commit non-force (never forced or deleted).\n", res.NotesRef)
	case "published":
		fmt.Fprintf(w, "Status: published — pushed reconciled %s to remote %s (non-force; never forced or deleted, %d push attempt(s)).\n", res.NotesRef, res.Remote, res.PushAttempts)
	case "failed":
		if res.DryRun {
			fmt.Fprintf(w, "Status: failed — preview inspection failed before any publication; no remote writes and no local notes ref/worktree changes were made. Fix the remote/credential error and rerun `promptpacket publish --remote %s` (preview).\n", res.Remote)
		} else {
			recovery := res.Recovery
			if recovery == "" {
				recovery = publish.RecoveryCommand(res.Remote)
			}
			switch {
			case res.Withheld:
				fmt.Fprintf(w, "Status: failed — publication withheld before any remote write or local notes reconciliation (configured repository/org privacy layer or configuration is not in force; remote and local notes refs were left unchanged). Recovery: %s\n", recovery)
			case res.LastFailure != nil:
				fmt.Fprintf(w, "Status: failed — publication to remote %s did not complete under the bounded non-force retries; local notes were retained and the push was never forced or deleted (the remote stays at its last valid state unless a post-push verification or local-head-advance failure left it unverified). Recovery: %s\n", res.Remote, recovery)
			default:
				fmt.Fprintf(w, "Status: failed — publication did not complete before any remote write or local notes reconciliation (local notes were retained and the remote was left unchanged). Recovery: %s\n", recovery)
			}
		}
	default:
		fmt.Fprintf(w, "Status: %s\n", res.Status)
	}
	if res.Status != "remote-ahead" && res.Status != "diverged" && res.Status != "failed" && res.MergeFromRemoteNoteCount > 0 {
		fmt.Fprintf(w, "Remote notes merged into local: %d", res.MergeFromRemoteNoteCount)
		if res.MergedFromRemote || !res.DryRun {
			fmt.Fprintf(w, " (reconciled; both authors' notes preserved)")
		}
		fmt.Fprintf(w, "\n")
		if len(res.MergeFromRemoteNotes) > 0 {
			printPublishNoteList(w, res.MergeFromRemoteNotes)
		}
		if res.MergeFromRemoteNotesRemainder > 0 {
			fmt.Fprintf(w, "  ... and %d more note(s) not shown (bounded preview)\n", res.MergeFromRemoteNotesRemainder)
		}
	}
	if res.MergedFromRemote && res.Status == "synced" {
		fmt.Fprintf(w, "Reconciled remote notes into local %s (no remote write needed; both authors' notes preserved).\n", res.NotesRef)
	}
	fmt.Fprintf(w, "Publication status: %s\n", res.PublicationStatus)
	if res.PublicationStatus == "failed" {
		if res.LastFailure != nil {
			fmt.Fprintf(w, "Last failure: %s", res.LastFailure.Error)
			if res.LastFailure.Attempts > 0 {
				fmt.Fprintf(w, " (attempts: %d", res.LastFailure.Attempts)
				if res.LastFailure.At != "" {
					fmt.Fprintf(w, ", at: %s", res.LastFailure.At)
				}
				fmt.Fprintf(w, ")")
			}
			fmt.Fprintf(w, "\n")
		}
		if res.Recovery != "" {
			fmt.Fprintf(w, "Recovery: %s\n", res.Recovery)
		}
	}
}

func printPublishNoteList(w io.Writer, notes []publish.NotePreview) {
	for _, n := range notes {
		if n.EntriesTruncated {
			fmt.Fprintf(w, "  %s  %s  %d bytes  entries truncated (large note)\n", n.Action, n.ShortCommit, n.Bytes)
			continue
		}
		fmt.Fprintf(w, "  %s  %s  %d bytes  %d entr(y/ies)\n", n.Action, n.ShortCommit, n.Bytes, n.Entries)
	}
}

type redactReport struct {
	SchemaVersion string         `json:"schemaVersion"`
	Redacted      string         `json:"redacted"`
	Placeholders  map[string]int `json:"placeholders"`
	Total         int            `json:"totalPlaceholders"`
	Summary       string         `json:"summary,omitempty"`
}

func runRedact(args []string, stdout, stderr io.Writer) int {
	jsonOutput := false
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("redact")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--json":
			jsonOutput = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s redact: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s redact: unexpected argument %q (prompt text is read from stdin)\n", binaryName, arg)
			return 2
		}
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintf(stderr, "%s redact: could not read prompt text from stdin\n", binaryName)
		return 1
	}
	var sets []*redaction.RuleSet
	if repo, derr := gitutil.Discover(""); derr == nil {
		loaded := rulelayers.LoadForRepo(repo)
		for _, w := range loaded.Warnings {
			fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
		}
		sets = loaded.RuleSets
	}
	input := string(data)
	var res redaction.Result
	if len(sets) == 0 {
		res, err = redaction.Redact(input)
	} else {
		res, err = redaction.RedactWithRules(input, sets...)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s redact: redaction failed; nothing was written\n", binaryName)
		return 1
	}
	if jsonOutput {
		placeholders := map[string]int{}
		for typ, n := range res.Counts {
			placeholders[string(typ)] = n
		}
		rep := redactReport{
			SchemaVersion: "promptpacket-redact/0.1",
			Redacted:      res.Text,
			Placeholders:  placeholders,
			Total:         res.Total(),
			Summary:       res.Summary(),
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "%s redact: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}
	if _, err := io.WriteString(stdout, res.Text); err != nil {
		fmt.Fprintf(stderr, "%s redact: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return 0
}

func runExtract(args []string, stdout, stderr io.Writer) int {
	spec := ""
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("extract")
			printCommandHelp(stdout, cmd)
			return 0
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s extract: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			if spec != "" {
				fmt.Fprintf(stderr, "%s extract: unexpected argument %q\n", binaryName, arg)
				return 2
			}
			spec = arg
		}
	}
	if spec == "" {
		fmt.Fprintf(stderr, "%s extract: missing commit range\nRun %q for usage.\n", binaryName, binaryName+" extract --help")
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s extract: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := extract.ForRange(repo, spec)
	if err != nil {
		fmt.Fprintf(stderr, "%s extract: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(stderr, "%s extract: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return 0
}

func runHistory(args []string, stdout, stderr io.Writer) int {
	var (
		spec    string
		specSet bool
		since   string
		asOf    string
		mine    bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("history")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--mine":
			mine = true
		case arg == "--since":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s history: --since requires a window value (all, Nd, Nmo, Ny, YYYY-MM-DD or RFC3339)\n", binaryName)
				return 2
			}
			i++
			since = args[i]
			if strings.TrimSpace(since) == "" {
				fmt.Fprintf(stderr, "%s history: --since requires a window value (all, Nd, Nmo, Ny, YYYY-MM-DD or RFC3339)\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "--since="):
			since = strings.TrimPrefix(arg, "--since=")
			if strings.TrimSpace(since) == "" {
				fmt.Fprintf(stderr, "%s history: --since requires a window value (all, Nd, Nmo, Ny, YYYY-MM-DD or RFC3339)\n", binaryName)
				return 2
			}
		case arg == "--as-of":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s history: --as-of requires an RFC3339 timestamp\n", binaryName)
				return 2
			}
			i++
			asOf = args[i]
			if strings.TrimSpace(asOf) == "" {
				fmt.Fprintf(stderr, "%s history: --as-of requires an RFC3339 timestamp\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "--as-of="):
			asOf = strings.TrimPrefix(arg, "--as-of=")
			if strings.TrimSpace(asOf) == "" {
				fmt.Fprintf(stderr, "%s history: --as-of requires an RFC3339 timestamp\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s history: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			if specSet {
				fmt.Fprintf(stderr, "%s history: unexpected argument %q\n", binaryName, arg)
				return 2
			}
			spec = arg
			specSet = true
		}
	}
	if specSet && strings.TrimSpace(spec) == "" {
		fmt.Fprintf(stderr, "%s history: revision must not be empty\n", binaryName)
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s history: not a git work tree\n", binaryName)
		return 1
	}
	res, err := history.Run(repo, history.Options{
		Rev:   spec,
		Since: since,
		Mine:  mine,
		AsOf:  asOf,
	})
	if err != nil {
		if history.IsUsageError(err) {
			fmt.Fprintf(stderr, "%s history: %v\n", binaryName, err)
			return 2
		}
		fmt.Fprintf(stderr, "%s history: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(stderr, "%s history: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return 0
}

func runReviewTable(args []string, stdout, stderr io.Writer) int {
	var (
		spec          string
		criteria      string
		criteriaFile  string
		verdictRaw    string
		verdictGiven  bool
		criteriaGiven bool
		viewRaw       string
		viewGiven     bool
		jsonOutput    bool
		tableOnly     bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("review-table")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--json":
			jsonOutput = true
		case arg == "--table-only":
			tableOnly = true
		case arg == "--view":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --view requires a value (allowed: table, list)\n", binaryName)
				return 2
			}
			i++
			viewRaw = args[i]
			viewGiven = true
		case strings.HasPrefix(arg, "--view="):
			viewRaw = strings.TrimPrefix(arg, "--view=")
			viewGiven = true
		case arg == "--criteria":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --criteria requires text\n", binaryName)
				return 2
			}
			i++
			criteria = args[i]
			criteriaGiven = true
		case strings.HasPrefix(arg, "--criteria="):
			criteria = strings.TrimPrefix(arg, "--criteria=")
			criteriaGiven = true
		case arg == "--criteria-file":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --criteria-file requires a path\n", binaryName)
				return 2
			}
			i++
			criteriaFile = args[i]
			if criteriaFile == "" {
				fmt.Fprintf(stderr, "%s review-table: --criteria-file requires a path\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "--criteria-file="):
			criteriaFile = strings.TrimPrefix(arg, "--criteria-file=")
			if criteriaFile == "" {
				fmt.Fprintf(stderr, "%s review-table: --criteria-file requires a path\n", binaryName)
				return 2
			}
		case arg == "--verdict":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --verdict requires a value (no action | follow-up code review | suggest rework)\n", binaryName)
				return 2
			}
			i++
			verdictRaw = args[i]
			verdictGiven = true
		case strings.HasPrefix(arg, "--verdict="):
			verdictRaw = strings.TrimPrefix(arg, "--verdict=")
			verdictGiven = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s review-table: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			if spec != "" {
				fmt.Fprintf(stderr, "%s review-table: unexpected argument %q\n", binaryName, arg)
				return 2
			}
			spec = arg
		}
	}
	if spec == "" {
		fmt.Fprintf(stderr, "%s review-table: missing commit range\nRun %q for usage.\n", binaryName, binaryName+" review-table --help")
		return 2
	}
	view := reviewtable.ViewTable
	if viewGiven {
		switch viewRaw {
		case reviewtable.ViewTable, reviewtable.ViewList:
			view = viewRaw
		default:
			fmt.Fprintf(stderr, "%s review-table: invalid --view %q (allowed: table, list)\n", binaryName, viewRaw)
			return 2
		}
	}
	display, derr := parseDisplaySettingsEnv(os.Getenv)
	if derr != nil {
		fmt.Fprintf(stderr, "%s review-table: %v\n", binaryName, derr)
		return 2
	}
	if tableOnly && (criteriaGiven || criteriaFile != "" || verdictGiven || jsonOutput) {
		fmt.Fprintf(stderr, "%s review-table: --table-only cannot be combined with --criteria, --criteria-file, --verdict or --json\n", binaryName)
		return 2
	}
	if criteriaGiven && criteriaFile != "" {
		fmt.Fprintf(stderr, "%s review-table: use either --criteria or --criteria-file, not both\n", binaryName)
		return 2
	}
	if criteriaGiven && strings.TrimSpace(criteria) == "" {
		fmt.Fprintf(stderr, "%s review-table: --criteria requires non-empty criteria text\n", binaryName)
		return 2
	}
	verdict := ""
	if verdictRaw != "" {
		canonical, ok := reviewtable.NormalizeVerdict(verdictRaw)
		if !ok {
			fmt.Fprintf(stderr, "%s review-table: invalid verdict %q (allowed: no action, follow-up code review, suggest rework)\n", binaryName, verdictRaw)
			return 2
		}
		verdict = canonical
	}
	criteriaSource := ""
	if criteriaGiven {
		criteriaSource = "command-line --criteria"
	}
	if criteriaFile != "" {
		data, err := os.ReadFile(criteriaFile)
		if err != nil {
			fmt.Fprintf(stderr, "%s review-table: reading criteria file: %v\n", binaryName, err)
			return 1
		}
		criteria = string(data)
		criteriaSource = "file: " + criteriaFile
	}

	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s review-table: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	if !tableOnly {
		// The full review output consults layered config for a configured
		// default reviewCriteria and for an in-force org policy required
		// baseline. --table-only deliberately skips config entirely so the
		// pipeline comment stays prompt/model-only.
		eff := config.Load(config.LoadOptions{RepoRoot: repo.Root, CommonGitDir: repo.CommonGitDir()})
		if err := eff.HardError(); err != nil {
			fmt.Fprintf(stderr, "%s review-table: %v\n", binaryName, err)
			return 1
		}
		for _, w := range eff.Warnings {
			fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
		}
		criteriaSetting, _ := eff.ByKey[config.SettingReviewCriteria]
		if criteriaSource == "" {
			if effectiveCriteria := eff.String(config.SettingReviewCriteria); effectiveCriteria != "" {
				criteria = effectiveCriteria
				criteriaSource = fmt.Sprintf("config: reviewCriteria (source: %s)", criteriaSetting.Source)
			}
		} else if baseline, ok := eff.OrgPolicyRequiredString(config.SettingReviewCriteria); ok {
			// Explicit --criteria/--criteria-file cannot bypass an in-force org
			// required baseline: the baseline is prepended ahead of the supplied
			// text just as it is for configured additions.
			criteria = baseline + "\n" + criteria
			criteriaSource += " (org policy required baseline prepended)"
		}
	}
	if verdict != "" && strings.TrimSpace(criteria) == "" {
		fmt.Fprintf(stderr, "%s review-table: a verdict requires externally supplied acceptance criteria; criteria are never taken from the prompt log\n", binaryName)
		return 2
	}

	res, err := extract.ForRange(repo, spec)
	if err != nil {
		fmt.Fprintf(stderr, "%s review-table: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	rendered, err := reviewtable.Render(reviewtable.Input{
		Range:          spec,
		Extract:        res,
		Criteria:       criteria,
		CriteriaSource: criteriaSource,
		Verdict:        verdict,
		View:           view,
		TableOnly:      tableOnly,
		Display:        &display,
	})
	if err != nil {
		fmt.Fprintf(stderr, "%s review-table: %v\n", binaryName, err)
		return 2
	}
	if jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rendered.Report); err != nil {
			fmt.Fprintf(stderr, "%s review-table: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}
	if _, err := io.WriteString(stdout, rendered.Markdown); err != nil {
		fmt.Fprintf(stderr, "%s review-table: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return 0
}

func runRules(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		cmd, _ := lookup("rules")
		printCommandHelp(stdout, cmd)
		return 0
	}
	switch args[0] {
	case "-h", "--help":
		cmd, _ := lookup("rules")
		printCommandHelp(stdout, cmd)
		return 0
	case "test":
		return runRulesTest(args[1:], stdout, stderr)
	default:
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, "%s rules: unknown flag %q\n", binaryName, args[0])
		} else {
			fmt.Fprintf(stderr, "%s rules: unknown subcommand %q\n", binaryName, args[0])
		}
		return 2
	}
}

type rulesTestSample struct {
	Sample            int            `json:"sample"`
	Placeholders      map[string]int `json:"placeholders"`
	TotalPlaceholders int            `json:"totalPlaceholders"`
	RuleMatches       map[string]int `json:"ruleMatches"`
}

type rulesTestReport struct {
	SchemaVersion        string            `json:"schemaVersion"`
	Rules                int               `json:"rules"`
	Samples              int               `json:"samples"`
	Results              []rulesTestSample `json:"results"`
	MatchEverythingRules []string          `json:"matchEverythingRules"`
	MatchNothingRules    []string          `json:"matchNothingRules"`
	ValidationWarnings   []string          `json:"validationWarnings,omitempty"`
}

func runRulesTest(args []string, stdout, stderr io.Writer) int {
	var positional []string
	jsonOutput := false
	corpusMode := false
	corpusPath := ""
	usageHint := func() {
		fmt.Fprintf(stderr, "Run %q for usage.\n", binaryName+" rules --help")
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("rules")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--json":
			jsonOutput = true
		case arg == "--corpus":
			if corpusMode {
				fmt.Fprintf(stderr, "%s rules test: --corpus may be specified only once\n", binaryName)
				return 2
			}
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" || strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(stderr, "%s rules test: --corpus requires a <dir-or-file> path\n", binaryName)
				usageHint()
				return 2
			}
			corpusPath = args[i+1]
			i++
			corpusMode = true
		case strings.HasPrefix(arg, "--corpus="):
			if corpusMode {
				fmt.Fprintf(stderr, "%s rules test: --corpus may be specified only once\n", binaryName)
				return 2
			}
			corpusPath = strings.TrimPrefix(arg, "--corpus=")
			if strings.TrimSpace(corpusPath) == "" {
				fmt.Fprintf(stderr, "%s rules test: --corpus requires a <dir-or-file> path\n", binaryName)
				usageHint()
				return 2
			}
			corpusMode = true
		case arg == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s rules test: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			positional = append(positional, arg)
		}
	}
	if corpusMode {
		return runRulesTestCorpus(corpusPath, jsonOutput, positional, stdout, stderr)
	}
	if len(positional) < 2 {
		fmt.Fprintf(stderr, "%s rules test: requires <rules-file> and <samples-file>\nRun %q for usage.\n", binaryName, binaryName+" rules --help")
		return 2
	}
	if len(positional) > 2 {
		fmt.Fprintf(stderr, "%s rules test: unexpected argument %q\n", binaryName, positional[2])
		return 2
	}
	rulesPath, samplesPath := positional[0], positional[1]

	set, err := redaction.LoadRulesFile(rulesPath)
	if err != nil {
		fmt.Fprintf(stderr, "%s rules test: rules file is invalid: %v\n", binaryName, err)
		return 1
	}
	data, err := os.ReadFile(samplesPath)
	if err != nil {
		fmt.Fprintf(stderr, "%s rules test: samples file could not be read (missing or inaccessible)\n", binaryName)
		return 1
	}
	samples := parseRuleSamples(data)
	if len(samples) == 0 {
		fmt.Fprintf(stderr, "%s rules test: samples file contains no sample prompts (one prompt per line, blank lines skipped)\n", binaryName)
		return 1
	}

	ruleIDs := set.RuleIDs()
	matchedInSamples := make(map[string]int, len(ruleIDs))
	results := make([]rulesTestSample, 0, len(samples))
	for i, sample := range samples {
		res, rerr := redaction.RedactWithRules(sample, set)
		if rerr != nil {
			fmt.Fprintf(stderr, "%s rules test: redaction failed on sample %d\n", binaryName, i+1)
			return 1
		}
		placeholders := make(map[string]int, len(res.Counts))
		for typ, n := range res.Counts {
			placeholders[string(typ)] = n
		}
		ruleMatches := make(map[string]int)
		counts := set.MatchCounts(sample)
		for _, id := range ruleIDs {
			if n := counts[id]; n > 0 {
				ruleMatches[id] = n
				matchedInSamples[id]++
			}
		}
		results = append(results, rulesTestSample{
			Sample:            i + 1,
			Placeholders:      placeholders,
			TotalPlaceholders: res.Total(),
			RuleMatches:       ruleMatches,
		})
	}
	matchEverything := make([]string, 0)
	matchNothing := make([]string, 0)
	for _, id := range ruleIDs {
		if matchedInSamples[id] == len(samples) {
			matchEverything = append(matchEverything, id)
		}
		if matchedInSamples[id] == 0 {
			matchNothing = append(matchNothing, id)
		}
	}
	report := rulesTestReport{
		SchemaVersion:        "promptpacket-rules-test/0.1",
		Rules:                set.RuleCount(),
		Samples:              len(samples),
		Results:              results,
		MatchEverythingRules: matchEverything,
		MatchNothingRules:    matchNothing,
		ValidationWarnings:   set.Warnings,
	}

	if jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "%s rules test: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "%s rules test: %d rule(s), %d sample(s)\n", binaryName, report.Rules, report.Samples)
	for _, r := range results {
		if r.TotalPlaceholders == 0 {
			fmt.Fprintf(stdout, "sample %d: 0 placeholder(s)\n", r.Sample)
		} else {
			keys := make([]string, 0, len(r.Placeholders))
			for k := range r.Placeholders {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+"="+fmt.Sprintf("%d", r.Placeholders[k]))
			}
			fmt.Fprintf(stdout, "sample %d: %d placeholder(s) (%s)\n", r.Sample, r.TotalPlaceholders, strings.Join(parts, ", "))
		}
		if len(r.RuleMatches) == 0 {
			fmt.Fprintf(stdout, "  rules matched: none\n")
			continue
		}
		keys := make([]string, 0, len(r.RuleMatches))
		for k := range r.RuleMatches {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(stdout, "  rule %s: matches=%d\n", k, r.RuleMatches[k])
		}
	}
	writeRuleIDList := func(label string, ids []string) {
		if len(ids) == 0 {
			fmt.Fprintf(stdout, "%s rules: none\n", label)
			return
		}
		fmt.Fprintf(stdout, "%s rules: %s\n", label, strings.Join(ids, ", "))
	}
	writeRuleIDList("match-everything", matchEverything)
	writeRuleIDList("match-nothing", matchNothing)
	if len(set.Warnings) > 0 {
		fmt.Fprintf(stdout, "validation warnings:\n")
		for _, w := range set.Warnings {
			fmt.Fprintf(stdout, "  - %s\n", w)
		}
	}
	return 0
}

type rulesTestCorpusCategory struct {
	Category string `json:"category"`
	Total    int    `json:"total"`
	Caught   int    `json:"caught"`
}

type rulesTestCorpusNearCategory struct {
	Category     string `json:"category"`
	Total        int    `json:"total"`
	OverRedacted int    `json:"overRedacted"`
}

type rulesTestCorpusMiss struct {
	CaseID                   string         `json:"caseId"`
	Category                 string         `json:"category"`
	Expected                 map[string]int `json:"expected"`
	Actual                   map[string]int `json:"actual"`
	Missing                  map[string]int `json:"missing"`
	Extra                    map[string]int `json:"extra"`
	SurvivedSyntheticSecrets int            `json:"survivedSyntheticSecrets"`
}

type rulesTestCorpusNearDetail struct {
	CaseID       string         `json:"caseId"`
	Category     string         `json:"category"`
	OverRedacted bool           `json:"overRedacted"`
	Placeholders map[string]int `json:"placeholders"`
}

type rulesTestCorpusReport struct {
	SchemaVersion      string                        `json:"schemaVersion"`
	Passed             bool                          `json:"passed"`
	SecretCases        int                           `json:"secretCases"`
	NearMissCases      int                           `json:"nearMissCases"`
	Categories         []rulesTestCorpusCategory     `json:"categories"`
	NearMissCategories []rulesTestCorpusNearCategory `json:"nearMissCategories"`
	Misses             []rulesTestCorpusMiss         `json:"misses"`
	NearMissDetails    []rulesTestCorpusNearDetail   `json:"nearMissDetails"`
	Warnings           []string                      `json:"warnings,omitempty"`
}

func isRedactionLayerNotInForceWarning(warning string) bool {
	return strings.HasPrefix(warning, "REPO REDACTION RULES ARE NOT IN FORCE:") ||
		strings.HasPrefix(warning, "ORG REDACTION RULES ARE NOT IN FORCE:") ||
		strings.HasPrefix(warning, "LOCAL REDACTION RULES ARE NOT IN FORCE:")
}

// insideRepoWorkTree reports whether the current directory is inside a git
// work tree (or explicitly pointed at a repository via GIT_DIR/GIT_WORK_TREE)
// without depending on the git executable. It walks parent directories for a
// .git directory or file (the marker used by normal clones and linked
// worktrees) so a failed git discovery inside a repository cannot be mistaken
// for "not a repository" and silently drop repo/org layers.
func insideRepoWorkTree() bool {
	if strings.TrimSpace(os.Getenv("GIT_DIR")) != "" || strings.TrimSpace(os.Getenv("GIT_WORK_TREE")) != "" {
		return true
	}
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	return insideRepoWorkTreeAt(cwd)
}

func insideRepoWorkTreeAt(dir string) bool {
	dir = filepath.Clean(dir)
	for {
		if hasGitWorkTreeMarker(dir) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// hasGitWorkTreeMarker reports whether dir carries a real .git work tree
// marker: a .git directory containing at least one standard git-dir entry
// (HEAD/config/objects/refs/...), or a .git file holding a gitdir: pointer
// (linked worktree/submodule). It ignores an unrelated empty/odd directory
// named .git while staying conservative (treating an unreadable .git dir as a
// marker) so a failed discovery inside a real repository still fails loud.
func hasGitWorkTreeMarker(dir string) bool {
	marker := filepath.Join(dir, ".git")
	info, err := os.Stat(marker)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		data, err := os.ReadFile(marker)
		if err != nil {
			return false
		}
		return strings.HasPrefix(strings.TrimSpace(string(data)), "gitdir:")
	}
	entries, err := os.ReadDir(marker)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		switch strings.ToUpper(entry.Name()) {
		case "HEAD", "CONFIG", "OBJECTS", "REFS", "HOOKS", "INDEX", "PACKED-REFS", "LOGS", "COMMONDIR":
			return true
		}
	}
	return false
}

func rulesCorpusCountsText(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+fmt.Sprintf("%d", counts[k]))
	}
	return strings.Join(parts, ", ")
}

func rulesCorpusPercent(part, total int) string {
	if total == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", float64(part)/float64(total)*100)
}

func runRulesTestCorpus(corpusPath string, jsonOutput bool, positional []string, stdout, stderr io.Writer) int {
	if len(positional) > 0 {
		fmt.Fprintf(stderr, "%s rules test: --corpus cannot be combined with positional arguments\n", binaryName)
		return 2
	}
	if _, err := os.Stat(corpusPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// A path that does not exist is a usage error (missing corpus path).
			fmt.Fprintf(stderr, "%s rules test: corpus path does not exist\n", binaryName)
			return 2
		}
		fmt.Fprintf(stderr, "%s rules test: corpus path could not be read (inaccessible)\n", binaryName)
		return 1
	}

	// Effective stack: built-in rules always run. Inside a git work tree,
	// rulelayers.LoadForRepo adds committed repo rules, the pinned org cache
	// (cache only, never a network fetch) and the local debug override. If a
	// work tree is detected but git discovery fails, fail loud rather than
	// silently testing built-ins without the repo/org layers. Outside any work
	// tree, built-ins plus the valid local debug override run (the override is
	// not repo-scoped).
	var ruleSets []*redaction.RuleSet
	var layerWarnings []string
	repo, discoverErr := gitutil.Discover("")
	if discoverErr != nil {
		if insideRepoWorkTree() {
			fmt.Fprintf(stderr, "%s rules test: corpus regression test cannot run: a git work tree was detected but repository discovery failed, so committed repo rules and org rules cannot be verified in force (ensure git is available and the repository is accessible)\n", binaryName)
			return 1
		}
		if envSet, envWarnings := rulelayers.LoadLocalOverride(); envSet != nil || len(envWarnings) > 0 {
			if envSet != nil {
				ruleSets = append(ruleSets, envSet)
			}
			layerWarnings = append(layerWarnings, envWarnings...)
		}
	} else {
		loaded := rulelayers.LoadForRepo(repo)
		ruleSets = loaded.RuleSets
		layerWarnings = loaded.Warnings
	}

	// A configured layer that is not in force must never silently weaken the
	// stack this regression gate claims to test.
	notInForce := make([]string, 0)
	for _, w := range layerWarnings {
		if isRedactionLayerNotInForceWarning(w) {
			notInForce = append(notInForce, w)
		}
	}
	if len(notInForce) > 0 {
		fmt.Fprintf(stderr, "%s rules test: corpus regression test cannot run because a required redaction layer is not in force:\n", binaryName)
		for _, w := range notInForce {
			fmt.Fprintf(stderr, "  - %s\n", w)
		}
		return 1
	}

	cases, err := corpus.LoadPath(corpusPath)
	if err != nil {
		fmt.Fprintf(stderr, "%s rules test: corpus could not be loaded: %v\n", binaryName, err)
		return 1
	}
	redact := func(in string) (redaction.Result, error) {
		if len(ruleSets) == 0 {
			return redaction.Redact(in)
		}
		return redaction.RedactWithRules(in, ruleSets...)
	}
	report, err := corpus.Evaluate(cases, redact)
	if err != nil {
		fmt.Fprintf(stderr, "%s rules test: %v\n", binaryName, err)
		return 1
	}

	rep := rulesTestCorpusReport{
		SchemaVersion:      "promptpacket-rules-test-corpus/0.1",
		Passed:             len(report.Misses) == 0,
		SecretCases:        report.SecretCases,
		NearMissCases:      report.NearMissCases,
		Categories:         make([]rulesTestCorpusCategory, 0, len(report.Categories)),
		NearMissCategories: make([]rulesTestCorpusNearCategory, 0, len(report.NearMissCategories)),
		Misses:             make([]rulesTestCorpusMiss, 0, len(report.Misses)),
		NearMissDetails:    make([]rulesTestCorpusNearDetail, 0, len(report.NearMissDetails)),
		Warnings:           layerWarnings,
	}
	for _, c := range report.Categories {
		rep.Categories = append(rep.Categories, rulesTestCorpusCategory{Category: c.Category, Total: c.Total, Caught: c.Caught})
	}
	for _, c := range report.NearMissCategories {
		rep.NearMissCategories = append(rep.NearMissCategories, rulesTestCorpusNearCategory{Category: c.Category, Total: c.Total, OverRedacted: c.OverRedacted})
	}
	for _, m := range report.Misses {
		rep.Misses = append(rep.Misses, rulesTestCorpusMiss{
			CaseID:                   m.CaseID,
			Category:                 m.Category,
			Expected:                 m.Expected,
			Actual:                   m.Actual,
			Missing:                  m.Missing,
			Extra:                    m.Extra,
			SurvivedSyntheticSecrets: m.SurvivedSyntheticSecrets,
		})
	}
	for _, d := range report.NearMissDetails {
		rep.NearMissDetails = append(rep.NearMissDetails, rulesTestCorpusNearDetail{
			CaseID:       d.CaseID,
			Category:     d.Category,
			OverRedacted: d.OverRedacted,
			Placeholders: d.Types,
		})
	}

	exitCode := 0
	if !rep.Passed {
		exitCode = 1
	}

	if jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "%s rules test: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return exitCode
	}

	if err := writeRulesTestCorpusText(stdout, rep); err != nil {
		fmt.Fprintf(stderr, "%s rules test: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return exitCode
}

func writeRulesTestCorpusText(w io.Writer, rep rulesTestCorpusReport) error {
	var b strings.Builder
	result := "PASS"
	if !rep.Passed {
		result = "FAIL"
	}
	fmt.Fprintln(&b, "promptpacket rules test (corpus regression)")
	fmt.Fprintln(&b, "")
	fmt.Fprintf(&b, "Result: %s — %d secret-bearing case(s) in %d categories, %d near-miss case(s), %d must-redact miss(es)\n",
		result, rep.SecretCases, len(rep.Categories), rep.NearMissCases, len(rep.Misses))
	fmt.Fprintln(&b, "")

	catWidth := len("CATEGORY")
	for _, c := range rep.Categories {
		if len(c.Category) > catWidth {
			catWidth = len(c.Category)
		}
	}
	for _, c := range rep.NearMissCategories {
		if len(c.Category) > catWidth {
			catWidth = len(c.Category)
		}
	}

	fmt.Fprintln(&b, "Secret-bearing categories:")
	fmt.Fprintf(&b, "  %-*s  %8s  %6s  %10s\n", catWidth, "CATEGORY", "CAUGHT", "CASES", "CATCH RATE")
	caughtTotal, secretTotal := 0, 0
	for _, c := range rep.Categories {
		fmt.Fprintf(&b, "  %-*s  %8d  %6d  %10s\n", catWidth, c.Category, c.Caught, c.Total, rulesCorpusPercent(c.Caught, c.Total))
		caughtTotal += c.Caught
		secretTotal += c.Total
	}
	fmt.Fprintf(&b, "  %-*s  %8d  %6d  %10s\n", catWidth, "TOTAL", caughtTotal, secretTotal, rulesCorpusPercent(caughtTotal, secretTotal))
	fmt.Fprintln(&b, "")

	fmt.Fprintln(&b, "Near-miss acceptable-loss cases (over-redaction is reported, not a failure):")
	fmt.Fprintf(&b, "  %-*s  %14s  %6s  %9s\n", catWidth, "CATEGORY", "OVER-REDACTED", "CASES", "OVER-RATE")
	overTotal, nmTotal := 0, 0
	for _, c := range rep.NearMissCategories {
		fmt.Fprintf(&b, "  %-*s  %14d  %6d  %9s\n", catWidth, c.Category, c.OverRedacted, c.Total, rulesCorpusPercent(c.OverRedacted, c.Total))
		overTotal += c.OverRedacted
		nmTotal += c.Total
	}
	fmt.Fprintf(&b, "  %-*s  %14d  %6d  %9s\n", catWidth, "TOTAL", overTotal, nmTotal, rulesCorpusPercent(overTotal, nmTotal))
	fmt.Fprintln(&b, "")

	fmt.Fprintf(&b, "Misses (must-redact failures): %d\n", len(rep.Misses))
	if len(rep.Misses) == 0 {
		fmt.Fprintln(&b, "  (none)")
	}
	for _, m := range rep.Misses {
		fmt.Fprintf(&b, "  [MISS] %s [%s] expected {%s}; actual {%s}; missing {%s}; extra {%s}; survived synthetic values=%d\n",
			m.CaseID, m.Category, rulesCorpusCountsText(m.Expected), rulesCorpusCountsText(m.Actual),
			rulesCorpusCountsText(m.Missing), rulesCorpusCountsText(m.Extra), m.SurvivedSyntheticSecrets)
	}
	fmt.Fprintln(&b, "")

	fmt.Fprintln(&b, "Near-miss detail:")
	if len(rep.NearMissDetails) == 0 {
		fmt.Fprintln(&b, "  (none)")
	}
	for _, d := range rep.NearMissDetails {
		if d.OverRedacted {
			fmt.Fprintf(&b, "  [OVER] %s [%s] over-redacted (%s) — acceptable loss\n", d.CaseID, d.Category, rulesCorpusCountsText(d.Placeholders))
		} else {
			fmt.Fprintf(&b, "  [OK]   %s [%s] untouched\n", d.CaseID, d.Category)
		}
	}

	if len(rep.Warnings) > 0 {
		fmt.Fprintln(&b, "")
		fmt.Fprintln(&b, "Layer warnings:")
		for _, warning := range rep.Warnings {
			fmt.Fprintf(&b, "  - %s\n", warning)
		}
	}

	fmt.Fprintln(&b, "")
	fmt.Fprintln(&b, "Notes:")
	fmt.Fprintln(&b, "  - This report lists case ids, categories and placeholder types/counts only; it never prints prompt text, secret values or rule patterns.")
	fmt.Fprintln(&b, "  - Any secret-bearing must-redact miss exits non-zero so CI can gate on this corpus.")
	fmt.Fprintln(&b, "  - Near-miss over-redaction is acceptable loss and never fails the command.")

	_, err := io.WriteString(w, b.String())
	return err
}

func parseRuleSamples(data []byte) []string {
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	samples := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		samples = append(samples, line)
	}
	return samples
}

func runHook(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		cmd, _ := lookup("hook")
		printCommandHelp(stdout, cmd)
		return 0
	}
	if args[0] == "-h" || args[0] == "--help" {
		cmd, _ := lookup("hook")
		printCommandHelp(stdout, cmd)
		return 0
	}
	hookName := args[0]
	switch hookName {
	case "commit-msg", "post-commit", "pre-push":
	default:
		fmt.Fprintf(stderr, "%s hook: unknown hook %q\n", binaryName, hookName)
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s: warning: hook could not locate a git repository; commit/push continues\n", binaryName)
		return 0
	}
	hookErr := func() error {
		switch hookName {
		case "commit-msg":
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				fmt.Fprintf(stderr, "%s: warning: commit-msg hook was called without a message file; commit continues without promptpacket trailers\n", binaryName)
				return nil
			}
			return transport.HookCommitMsg(repo, args[1], stderr)
		case "post-commit":
			return transport.HookPostCommit(repo, stderr)
		case "pre-push":
			remote := ""
			if len(args) >= 2 {
				remote = args[1]
			}
			return transport.HookPrePush(repo, remote, stderr)
		}
		return nil
	}()
	if hookErr != nil {
		fmt.Fprintf(stderr, "%s: warning: %s hook failed; commit/push continues: %v\n", binaryName, hookName, hookErr)
	}
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "%s — capture, redact, and review the prompts behind AI-assisted code.\n\n", binaryName)
	fmt.Fprintf(w, "Usage:\n  %s <command> [flags]\n  %s help [command]\n\n", binaryName, binaryName)
	fmt.Fprintf(w, "Commands:\n")
	for _, cmd := range commands {
		fmt.Fprintf(w, "  %-13s %s\n", cmd.name, cmd.summary)
	}
	fmt.Fprintf(w, "\nFlags:\n")
	fmt.Fprintf(w, "  -h, --help     Show this help\n")
	fmt.Fprintf(w, "  -v, --version  Print the version\n")
	fmt.Fprintf(w, "\ninit (git-notes wiring, hooks, public-repo lock, reviewSkill config, embedded review and mining skills, redaction layers, org policy pinning), uninstall (safe reversal of init-installed hooks, notes config, embedded skills and managed config fields; notes preserved by default), config (effective settings and source layers), doctor (read-only diagnostics with safe reversible --fix repairs), capture (hook-time OpenCode/Copilot/Claude Code capture into the redacted pending spool), publish (preview or explicit non-force notes-ref publication), redact (capture-time redaction engine on stdin), rules (rules-file validation/test), history (deterministic redacted-log mining input), extract, review-table and hook are implemented. Wrapper/version-pin installation (init --ecosystem) remains planned per docs/init-design.md.\n")
}

func printCommandHelp(w io.Writer, cmd command) {
	if cmd.implemented && cmd.help != "" {
		fmt.Fprintln(w, cmd.help)
		return
	}
	fmt.Fprintf(w, "%s %s — %s\n\n", binaryName, cmd.name, cmd.summary)
	fmt.Fprintf(w, "Usage:\n  %s %s\n\n", binaryName, cmd.name)
	fmt.Fprintf(w, "Status: not implemented yet\n")
	if cmd.docs != "" {
		fmt.Fprintf(w, "Planned design: %s\n", cmd.docs)
	}
}
