# December 3, 2026 release audit

## Issues

GitHub inventory found 14 open issues. Native inventory found no proposals and
two historical trust-root bootstrap issue records; those are retained without
signing or changing authority during this audit.

| Issue | Disposition for the new candidate |
| --- | --- |
| #49 interrupted migration | Linux kernel-lock recovery added. Abrupt process exit after real signed native/code refs were promoted is tested, followed by exact resume and idempotent retry. Divergent refs and authenticated progress tampering are refused. Legacy ambiguous locks remain a conservative operator case. |
| #46 partial publication | All-or-nothing push updates remove separate dependency pushes. Git files-backend concurrent readers can still see intermediate states, so consistent advertisement remains a server/backend limitation. Public sync refuses missing signed code, explains possible in-progress publication, and recovers with the same saved selection. Do not close this as a universal atomic-reader guarantee. |
| #50 guarded rejection | Existing rejection implementation included with signed CLI regression coverage and native Windows exercise. |
| #52/#53 factory review/rework | Review findings checked. Producer capability marker and guarded rejection paths are covered; unknown/older capability-version refusal belongs to the calling client, which must never infer a legacy `decide` fallback. The consumer contract now states this boundary explicitly. |
| #48 Windows track | Real compile failures resolved; ZIP packaging and native ACL/lock/process/CLI tests added. Exact package and hosted run evidence remain distinct from development-byte observations. |
| #43 beta.4 Mac packages | Existing draft and its 14 assets stay frozen. Results for those bytes do not qualify the new candidate. |
| #47 Mac framework / #24 signing | Pink Menace remains the owner's separate macOS evaluation track. No signing, notarization or Mac runtime result is inferred here. |
| #45 proposal withdrawal | Deferred protocol feature; guarded maintainer rejection is not author withdrawal. No unsigned terminal state is invented. |
| #44 agent context hygiene | Deferred output-design work. Current full-ID machine contracts remain intact; no private key material is added to public output. |
| #37 simultaneous runner starts | Deferred optional coordination. Existing observed-result suppression does not promise execution exclusivity. |
| #21 memory operation recovery | Deferred versioned write-identity feature. Lost acknowledgements still do not authorize blind retries. |
| #20 standing acceptance proposal | Remaining server/standing-acceptance architecture remains a roadmap decision. No new acceptance semantics are adopted by packaging. |

## Pull requests

One open GitHub PR was found: #51, a draft at `4a89b63f`, based on
`f71d1e66`. Its source change was already in the local integration branch. The
independent review asked for rejection and capability coverage; both were
examined before consolidation. Do not treat the old draft's original timeout as
a complete source pass, or an added test as a new independent review verdict.

## Worktrees

The primary repository registered 48 checkouts: the primary checkout, one clean
managed checkout already contained in main, and 46 nested historical worktrees.
Thirty-nine original heads were ancestors of main. Remaining heads included
coordination-only history and historical lane variants; their branch refs were
retained rather than blindly replaying stale code over newer fixes.

Before retiring the 46 nested checkouts, their complete working files were
archived, dirty coordination state was committed on its existing branches, and
all refs were bundled. The operator archive includes the original path/head/
branch/status inventory and a removal manifest. Working-tree archives exclude
Git pointer files; restore using the retained branch/commit and then the archived
working files. The other managed checkout and the separate clean
`hubnot-runner-efficiency-work` clone were not used for this work.

## Source, security and qualification

Baseline `a9e7c22f` passed six complete Linux race shards with Go 1.26.11:
1,050 discovered root tests/examples/fuzz seeds, all other packages, vet, standard
and native-only builds. There were 1,044 passing roots and six explicit skips:
external donor preparation/verification, paired performance capture, OS trace
detectors, the helper-only closure peer, and the opt-in larger beta scale case.
Those skips are not relabeled as passes. The full source run includes unchanged
capacity, transport/deadline and real ten-minute expiry corpora. The separate
larger scale case requires its explicit workload flags.

An initial run inherited IDE `GIT_CONFIG_*` overrides and correctly hit the
product's unsafe-environment refusal. It was stopped and retained as incomplete
evidence. Qualification subsequently removed those overrides in the launcher;
product refusal checks were preserved. A Go 1.26.4 source scan reported 19
standard-library symbol findings. The Go 1.26.11 rescan reported none. The patched
compiler was installed separately, with its official archive checksum verified.

The Windows port is a later source change and must receive its own final source
and exact-package checks. Development Windows VM observations are recorded in
[the platform matrix](platform-qualification.md#windows-amd64-candidate-track-december-2026).
Final artifact provenance and qualification records must bind the frozen source,
compiler and executable/archive digests; the baseline or development VM pass
alone is not a release certificate.

## Packaging and macOS handoff

Preserve the published beta.3 and unpublished beta.4 assets. Use a new version
and new output directories for this candidate. Include both variants for each
selected target, the exact committed source, provenance and checksums. Keep
packaging, platform runtime evidence, publication, signing and notarization
separate. Give Pink Menace the new Apple Silicon archives and their matching
source/compiler/manifest identities; do not reuse a beta.4 runtime receipt.
