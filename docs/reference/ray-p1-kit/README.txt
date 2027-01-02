PromptPacket independent follow-up | January 1, 2027 (Pacific)
Upstream reviewed: Spoonsk/promptpacket, v0.2.2 (Linux amd64, verified against
release SHA256SUMS), main 7e47ee2c3e32dd92aefd59ec63eb68e1792c1bcf.
Local reviewed patch: d0f6369f40a11370bc2df135a3226597c175525b
Branch: review/p1-coverage-governance
The included mail-format patch provides the complete local commit. Nothing was
pushed to the real GitHub repository. A fresh local clone successfully applied
the patch and its resulting Git tree matched the tested commit exactly.

Apply from a clean checkout at the reviewed upstream commit:
  git fetch origin main
  git switch -c review/p1-coverage-governance 7e47ee2c3e32dd92aefd59ec63eb68e1792c1bcf
  git am /absolute/path/to/promptpacket-p1-review.patch
  go test -count=1 ./...
Review the changes and check for upstream updates before pushing that branch or
opening a pull request. Do not push directly to main.

Independent tests, all synthetic local bare remotes:
  python3 followup_transport.py /absolute/path/to/promptpacket
  python3 governance_followup.py /absolute/path/to/promptpacket
  python3 capture_review.py /absolute/path/to/promptpacket

The transport reproduction measures branch / notes behavior separately and
expects both explicit concurrent publications to leave both notes present.
Mixed-range no-action should return exit 2 on the patched binary; no action
with incomplete coverage requires --acknowledge-partial-coverage and stays
qualified. Governance tests print actual default, attachment, spool and remote
outcomes before/after. Test logs are provided for source, release and patch.

Limits: no live employer data, actual prompt disclosure, hosted credentials,
or live forge write. Existing historical notes are not retroactively scrubbed.
Raw Git notes pushes and outdated clients bypass a client-side policy gate.
No causal claim regarding engineering-review effectiveness.
