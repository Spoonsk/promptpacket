# Ray P1 patch kit — reference only

Raw files from an independent reviewer's follow-up kit (2027-01-01), kept on
this `reference/ray-p1-kit` branch as a basis for our own implementation of
issue #105. **Do not merge this branch and do not apply the patch wholesale.**

- Reviewed upstream: main `7e47ee2`; reviewer local commit `d0f6369`.
- `promptpacket-p1-review.patch` — complete mail-format patch. It bundles
  several changes; only the org-policy-unavailable parts are wanted for #105
  (`internal/rulelayers/load.go` `RequiredUnavailable`,
  `internal/transport/hooks.go` `privacyUnavailable` withholding,
  `internal/publish/publish.go` publication gate).
- Explicitly **not** wanted: reasoning-tail default off
  (`internal/config/defs.go` — default stays on), and the
  partial-coverage/missing-evidence changes.
- `governance_followup.py` + `*-governance.log` — synthetic reproduction:
  org policy configured, cache missing. Baseline/release: note still written
  and published. Patched: commit succeeds, note withheld, spool retained,
  explicit publication refused.
- Omitted from the original 16-file ZIP: transport/capture scripts and logs
  (concurrent-publishing and reasoning-capture evidence, not relevant to
  #105; one script also contained a synthetic fake-secret fixture).
  Original ZIP SHA-256:
  `c691266937fbfed060192ad67354acf2b8aae7c3c5658ebbcd1a55f813f31720`.
