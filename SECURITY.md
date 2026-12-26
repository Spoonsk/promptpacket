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
it.
