# Security policy

promptreceipts stores redacted AI prompts in your repository. Redaction is
load-bearing: a secret format it misses could end up committed. This project
must never become a new source of credential leakage, so misses are treated
as security reports, not ordinary bugs.

## Reporting a redaction miss

If you find a secret format that redaction fails to catch — a password, API
key, connection string, token, or similar that survives into a stored log
entry:

- **Report it privately**, through GitHub's private vulnerability reporting
  for this repository (Security tab → "Report a vulnerability").
- **Never open a public issue** describing the bypass. A public description
  of exactly what redaction misses is a how-to for leaking secrets into
  repositories that use this tool.
- **Never include a real secret** in your report. A synthetic example with
  the same shape — same prefix, length, and character set, fake value — is
  enough to reproduce and fix the miss.
- If a real secret of yours was committed, rotate it first. Removing it from
  the repository afterward does not un-leak it; assume anything pushed was
  seen.

Every confirmed miss becomes a synthetic case in the redaction test corpus,
so the same shape cannot regress silently.

## Other security reports

Any other vulnerability in this project — in the binary, hooks, wrappers, or
example pipelines — should also be reported through private vulnerability
reporting rather than a public issue.

## Scope note

promptreceipts is pre-1.0. Anyone who can read a repository using it can read
the redacted prompts stored there. Treat public-repository use as a
deliberate, informed decision: redaction reduces risk, it does not eliminate
it. Custom redaction rules files (`.promptreceipts-rules.json`, org rules,
local overrides) can themselves be sensitive because a pattern reveals the
internal format it matches: keep org rules in a private repository and treat
committed repo rules as sensitive review artifacts. See
[redaction-rules.md](docs/redaction-rules.md),
[ADR 0003](docs/adr/0003-redaction-security-model-and-immutable-floor.md) and
[ADR 0008](docs/adr/0008-privacy-visibility-and-network-boundary.md).

## Non-English prompts (known limitation)

The built-in redaction engine has three tiers: known secret formats, context
keywords, and entropy-only opaque tokens. Known-format and entropy redaction
do not depend on English words (they match shapes such as connection-string
URIs, provider API keys, JWTs, private keys, IP addresses and long high-entropy
ASCII token runs), but the context-keyword tier is English-centric: its
sensitive labels, connectors and key names are English words and conventions
(`password`, `passphrase`, `api key` / `api_key`, `token`, `secret`,
`username`, `hostname`, "the ... is", `PASSWORD=`, "log in as", and similar).

Treat built-in redaction as weaker for prompts written in other languages.
Other languages rely primarily on the known-format and entropy tiers; a
low-entropy secret in non-English prose with no recognized format and no
English-style key/value context may not be redacted. Custom rules
(`.promptreceipts-rules.json`, org rules, or the local
`PROMPTRECEIPTS_RULES_FILE` debug override; see
[redaction-rules.md](docs/redaction-rules.md)) are the mitigation for
language-specific secret phrasing — add regex rules for those patterns and
verify them with `promptreceipts rules test` against synthetic samples before
relying on the tool for those prompts.

## Public-repository lock

Because a missed secret committed to a public repository can be scraped
quickly, `init` performs a best-effort visibility check before applying any
change and treats unknown visibility the same as public:

- On a public or unknown-visibility repository, `init` refuses to proceed
  until an explicit typed acknowledgment matching the displayed repository name
  is supplied (`promptreceipts init --accept-public-repo <name>`). A missing,
  empty or mismatching value fails loudly before any file or git-config change.
- Accepting records `publicRepoAcknowledgment` (including the plain-language
  risk statement) in committed `.promptreceipts.json`. A detectable private
  repository proceeds without the acknowledgment and does not record it.
- Detection supports GitHub and Azure DevOps remotes with a short-timeout API
  query and optional standard tokens; offline, timeout, missing-token,
  non-2xx and ambiguous results are all treated as unknown/public. There is no
  environment variable bypass.
- Re-running `init` re-checks visibility, so a private → public flip is gated
  on the next run. Known gap: without re-running `init` there is no background
  or periodic visibility detection yet (CI/pre-push checks are possible future
  work).
