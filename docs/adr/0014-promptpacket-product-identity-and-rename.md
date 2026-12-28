# ADR 0014: PromptPacket product identity and clean-break rename

Status: Accepted (2026-12-28)

## Context

The product's earlier working name was confusable with adjacent tools and
repositories that use similar naming mainly for AI
cost/token accounting, not commit-attached prompt provenance and review. The
product needed a distinct identity that still reads naturally as a packet of
redacted prompts attached to a commit and surfaced on the PR.

Public availability/name-conflict checks on 2026-12-28 found no exact
`PromptPacket` / `promptpacket` product or package collision across npm,
PyPI, crates.io, RubyGems, NuGet, Go module proxy/pkg.go.dev, Docker Hub,
GitHub repositories/users/orgs, VS Code Marketplace and Open VSX, and no
matching product/company mark surfaced in web search. Caveats recorded from
that check: `promptpacket.com` is registered, `promptpacket.xyz` is parked,
and `PromptPack` / `promptpack` is a crowded one-letter-adjacent namespace
that must not be used as an alias or tagline. The check is an availability
and web/registry check, not formal trademark clearance.

`v0.1.0` was published on 2026-12-28 before hook-time capture and before the
npm/pip wrappers (#44/#45); there is no published compatibility surface that
needs to keep the retired identifiers.

## Decision

- **Brand and canonical identifier:** brand prose is **PromptPacket**;
  canonical identifiers use **`promptpacket` with no dash** everywhere:
  repository `Spoonsk/promptpacket`, Go module
  `github.com/Spoonsk/promptpacket`, command directory and CLI/binary
  `promptpacket`, npm/PyPI packages `promptpacket`.
- **Active identifiers:** committed repo config `.promptpacket.json`, repo
  rules `.promptpacket-rules.json`, machine config/subdirectory
  `promptpacket`, per-clone cache directories `promptpacket`, local git
  config keys `promptpacket.*`, environment variables `PROMPTPACKET_*`,
  preserved-hook suffix `<hook>.pre-promptpacket`, git notes ref
  `refs/notes/promptpacket`, JSON/schema prefixes `promptpacket-*`, commit
  trailers `PromptPacket-*`, review skill directory/name
  `promptpacket-review` (installed at
  `.opencode|.claude|.github/skills/promptpacket-review/SKILL.md`),
  PR-comment marker `<!-- promptpacket-pr-comment -->`, canary repositories
  `Spoonsk/promptpacket-canary` and `Spoonsk/promptpacket-canary-org-rules`,
  and release assets `promptpacket_<tag>_<goos>_<goarch>[.exe]`.
- **Clean break, no aliases:** no dual-read or migration shims for the
  retired working name (config files, env vars, git config keys, notes refs,
  schema identifiers, trailers, comment marker, skill paths or hook
  suffixes). Existing clones/tooling are re-initialised with
  `promptpacket init`; the active tree and repository configuration must not
  contain the retired identifiers. Immutable Git history and the already
  published `v0.1.0` tag/release remain historical and are not rewritten;
  `v0.1.0` predates the rename and is incompatible with the PromptPacket
  identity.
- **Versioning:** under the `0.x` policy in ADR 0009 this identity/schema
  rename is a breaking change, so the next release bumps MINOR to `v0.2.0`;
  release/version/tag semantics otherwise stay governed by ADR 0009.
- **Name use:** do not alias the CLI or brand to `promptpack`, `PromptPack`,
  "prompt pack", `prompt-packer` or similar names; pair the PromptPacket
  wordmark with the descriptive tagline ("redacted AI prompt history for git
  commits" / "capture, redact, and review the prompts behind AI-assisted
  code") and avoid "PromptPacket v1.5"-style version phrasing that
  fuzzy-matches adjacent specs.

## Consequences

- Repository, module path, binary, config/env/notes/schema/trailer names,
  skill paths, workflows, examples, canary/testbed URLs and documentation
  share one unambiguous `PromptPacket` / `promptpacket` identity.
- Breaking renames are explicit: old config files/notes refs/schema strings
  are not silently read under the new binary; pre-rename test data and
  v0.1.0 verification records are historical only.
- A rename requires a new tagged release (`v0.2.0`) before install
  instructions can reference published post-rename assets; the first
  post-rename scheduled nightly canary firing also remains to be observed.
- External identity migration completed with issue #59: GitHub repository
  renamed to `Spoonsk/promptpacket`, canary repos renamed to
  `Spoonsk/promptpacket-canary` / `Spoonsk/promptpacket-canary-org-rules`,
  `PROMPTPACKET_CANARY_*` secrets/variables recreated, the Azure DevOps canary
  target repo/pipeline/branch policy/agent and provisioned binaries
  re-provisioned, and post-rename manual `workflow_dispatch` canary run
  `52352874120` passed both the GitHub and Azure DevOps legs. Pre-rename canary
  evidence is historical only.
- Adjacent `PromptPack` search adjacency remains a discoverability caveat,
  mitigated by always pairing the wordmark with the distinctive descriptor.

## Decision record

- Status: **Accepted** (2026-12-28), issue #59; implemented in PR #60, which
  updates code, tests, docs, ADRs, workflows, examples and canary
  configuration; external repo/canary/ADO re-provisioning was live-verified by
  manual `workflow_dispatch` run `52352874120` (GitHub + Azure DevOps). Name-check
  evidence recorded in issue #59 (2026-12-28).
- Evidence: issue #59; `docs/adr/README.md` index and cross-references;
  `README.md`, `docs/architecture.md`, `docs/configuration.md`,
  `docs/transport.md`, `docs/review.md`, `docs/canary.md`,
  `docs/release-process.md`; CI (vet/tests/gofmt/cross-compile) and manual
  old-identifier and Markdown-link checks.
- Related: [ADR 0001](0001-single-binary-core-thin-ecosystem-wrappers.md),
  [ADR 0004](0004-prompt-log-schema-and-versioning.md),
  [ADR 0005](0005-git-notes-transport-and-commit-path-contract.md),
  [ADR 0007](0007-layered-configuration-and-org-policy.md),
  [ADR 0008](0008-privacy-visibility-and-network-boundary.md),
  [ADR 0009](0009-product-versioning-and-release-process.md),
  [ADR 0012](0012-testing-and-canary-strategy.md),
  [ADR 0013](0013-init-and-doctor-trust-boundaries.md).
