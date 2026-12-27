# promptreceipts

**Capture, redact, and review the prompts behind AI-assisted code.**

Code review shows *what* changed. It doesn't show what the human asked the
agent to do, what context they gave it, or whether they picked an appropriate
model. promptreceipts keeps the receipts:

1. **Capture** every prompt a human types into a coding agent (VS Code /
   GitHub Copilot, OpenCode, Claude Code planned), grouped by conversation,
   with the model name and version.
2. **Redact before anything is stored.** Passwords, API keys, connection
   strings, and other secrets are replaced with typed placeholders like
   `[REDACTED:api-key]` at capture time. The raw prompt is never written
   anywhere — the signal (they knew where the database lives, they set the
   agent up to test locally) survives; the secret does not.
3. **Attach the log to the commits it produced** via a post-commit hook:
   identifiers in a commit trailer, the full redacted transcript in git
   notes. The log travels with the code, and the commit
   message stays clean.
4. **Surface it on the pull request** with example pipelines for Azure
   DevOps and GitHub — an easily reviewable prompt/model table. Presentation
   is optional; the review tooling reads the log straight from git.
5. **Review prompt + model first**, against the acceptance criteria for the
   work. The verdict is advisory triage — no action, follow-up code review,
   or suggest rework. Prompt review never blocks a PR and never replaces
   code review.

## Status

Design stage, plus a Go CLI skeleton. The architecture is settled enough to
build a v1 proof of concept; there is no installable package or release yet,
and the CLI subcommands are stubs that report their planned purpose and exit
without doing work. See [docs/architecture.md](docs/architecture.md) for the
full design: capture, the redaction policy and its test corpus, git-notes
transport, PR presentation, and the review step. For the planned setup flow
see [docs/init-design.md](docs/init-design.md); for versioning and releases
see [docs/release-process.md](docs/release-process.md).

## Building from source

Go 1.27 or later; no Node or Python runtime is needed to build the binary.

```bash
# Linux/macOS
go build -o promptreceipts ./cmd/promptreceipts
./promptreceipts --help
./promptreceipts --version

# Windows PowerShell
go build -o promptreceipts.exe ./cmd/promptreceipts
.\promptreceipts.exe --help

go test ./...
```

The binary is a skeleton: every subcommand (`init`, `capture`, `redact`,
`extract`, `review-table`) prints its planned purpose and exits without doing
work. CI builds, vets and tests on Linux and Windows and cross-compiles
static `CGO_ENABLED=0` binaries for linux/darwin/windows on amd64/arm64; see
[docs/release-process.md](docs/release-process.md).

## Redaction engine and test corpus

Redaction is deterministic capture-time logic in `internal/redaction`: known
secret formats, context keywords and entropy-only opaque strings are replaced
with typed placeholders such as `[REDACTED:api-key]` or
`[REDACTED:connection-string]` (generic `[REDACTED:secret]` where the shape is
indistinguishable). The synthetic test corpus that measures per-category catch
rates and acceptable-loss near-misses lives in `internal/redaction/corpus`;
see [internal/redaction/corpus/README.md](internal/redaction/corpus/README.md)
for the case format, placeholder vocabulary and how to add synthetic cases.
Run the report locally with:

```bash
go run ./cmd/redaction-corpus
```

CI runs the same report on Linux and Windows for visibility; it does not
enforce a catch-rate threshold (the maintainer sets the trusted bar once the
corpus exists).

## Planned installation

promptreceipts will ship as a **single static binary** (Go) with thin
per-ecosystem wrappers **pinned per repo** (npm dev dependency, pip package,
or config pin), so every developer and CI pipeline runs the exact same
redaction rules, upgraded through reviewed pull requests:

```bash
npx promptreceipts init   # adds the dev dependency, wires hooks, writes config
```

`init` is not implemented yet. [docs/init-design.md](docs/init-design.md)
describes what it will install: the wrapper/pin per ecosystem, git hooks
(warn-only, never failing a commit), git-notes refspec and `notes.rewriteRef`
wiring, committed repository config, and the version-pinned review skill with
opt-out.

### Manual setup (what `init` will automate)

The per-clone git settings are not committable, so every clone (developer or
CI) applies them; `init` will own them once implemented. These commands work
today — hooks, wrapper installation, repository config and the review skill
land with their own issues:

```bash
# Fetch and push the prompts notes ref explicitly (notes do not travel by default).
git config --add remote.origin.fetch "+refs/notes/promptreceipts:refs/notes/promptreceipts"

# Follow rewritten commits (amend/rebase) so notes stay attached.
git config notes.rewriteRef refs/notes/promptreceipts
git config notes.rewriteMode concatenate

# Push the notes ref explicitly (`init`'s pre-push helper will do this alongside normal pushes).
git push origin refs/notes/promptreceipts:refs/notes/promptreceipts
```

What `init` will automate that has no runnable manual equivalent yet:

- **Wrapper / pin:** Node repos add an exact `promptreceipts` dev dependency
  (`npm install --save-dev --save-exact promptreceipts@<version>`); Python
  repos pin `promptreceipts==<version>` in their dependency manifest; other
  repos record the version in `.promptreceipts.json` and fetch the verified
  binary.
- **Repository config:** committed `.promptreceipts.json` (pinned `version`,
  `ecosystem`, enabled `harnesses`, `reviewSkill`).
- **Hooks:** per-clone `post-commit` (warn-only; never fails a commit) and
  `pre-push` (notes push helper, warn-only) shims.
- **Review skill:** installed into the harness at the pinned version; opt out
  with `--no-review-skill` / `"reviewSkill": false`.

## Principles

- **Security beats detail.** Only the redacted prompt exists. Losing some
  prompt detail is fine; leaking a credential into a repo is not.
- **Deterministic where possible.** Capture, redaction, transport, and
  extraction are scripts and hooks, not agent judgment.
- **Advisory and trust-based.** Authors can edit their own log (useful for
  self-redaction). A missing log is a finding, not a merge blocker.
- **Human work first.** Built for reviewing human prompts; agent-orchestrated
  workflows reuse the same machinery.
- **Open source, no monetization.** MIT, build-well-then-maintain.

## License

[MIT](LICENSE)
