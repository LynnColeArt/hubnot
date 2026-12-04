# Native consumer CLI v1

The native consumer contract is optional. Discover actual supported capabilities
before selecting machine output:

```sh
hn version --json
hn --version --json
hn capabilities --json
```

These equivalent static commands work outside a repository without identity,
Git, authority selection, contribution locks, extension registration or optional
module bootstrap. `hn version` and `hn --version` retain their original text
bytes. JSON discovery accepts only `--json` (or `--json=true`) and no positional
arguments. Unknown flags return `native.invalid_input`, exit 1.

Success has exactly the envelope `{ok:true,data:...,error:null}`; failure has
`{ok:false,data:null,error:...}` and exit 1. Successful discovery data contains
`schema: "hn.consumer/1"`, the binary's `version`, and a `capabilities` object.
A capability is supported only when present; consumers must not infer support
from the binary version or from this document's future additions.

Current capability entries:

| ID | Version | Meaning |
|---|---|---|
| `native.discovery` | 1 | The three static commands above. |
| `native.proposal-read` | 1 | Optional JSON proposal show/status. |
| `native.proposal-publication` | 1 | Keyed proposal publication and exact operation lookup. |
| `native.log-read` | 1 | Optional JSON raw signed log. |
| `native.event-read` | 1 | Ordinary verified full-ID/prefix event show/resolve. |
| `native.review-receipt` | 1 | Optional JSON exact created review receipt. |
| `native.decision-receipt` | 1 | Optional JSON exact created decision receipt with stored policy/evidence. |
| `contribution.existing-json` | 1 | The pre-existing contribution output described below; it does not use the consumer envelope. |

The unkeyed consumer commands use the existing closed native code inventory in
[extensions.md](extensions.md#closed-errors-and-immutable-recovery).
The error object has exactly `origin`, `code`, `message`, `recovery`, `operation`.
Messages are sanitized UTF-8 and at most 4096 bytes. This contract's unkeyed
commands return `operation:null` and `recovery:"do_not_retry"`: inspect the
outcome before making a new explicit user intent. JSON receipts add no operation
key, lost-acknowledgement recovery or automatic mutation retry promise. A failed
command also emits a generic CLI diagnostic on stderr; parse stdout for the
machine envelope.

## Existing contribution output audit

`contribution_commands.go` has nine `--json` flag registration sites. They are
compatibility flags, since their successful data output already uses
`contributionPrint` regardless of the flag. They do **not** select `hn.consumer/1`
or the `{ok,data,error}` envelope. Errors keep their existing CLI behavior.

| Registration site | Commands/aliases | Existing output |
|---|---|---|
| authority set | `contribution authority set` | Selected authority object. |
| unselected restore | `contribution restore` without selected authority | Native intake object. |
| receive/restore | `contribution receive`, `contribution restore` | Native intake object. |
| retained | `contribution retained show`, `contribution retained register` | Snapshot/registration object. |
| intake | `contribution intake` | Receiver-local attempt, ledger and descriptor. |
| inspect | `contribution inspect` | Existing view or selected record/raw payload. |
| archive | `contribution archive` | Existing archive descriptor. |
| prepare | `contribution prepare` | Existing submission/artifact descriptor. |
| raw inspect | `contribution inspect --raw` | Exact immutable native/contribution payload and signature. |

Several registration sites serve aliases or subcommands; nine sites does not
mean nine distinct CLI command names. Other contribution commands may also emit
JSON through their existing handlers. This is a consistency/discovery audit,
not an envelope transition: no contribution default output bytes, signatures,
accepted-history selection or authority change here.

## Exact proposal reads

Capability `native.proposal-read` version 1 supports:

```sh
hn proposal show PROPOSAL --json
hn proposal status FULL_PROPOSAL --json
```

Options follow the proposal argument. `show` retains its existing read-only prefix
lookup; `status` still requires a full proposal event ID. Neither command treats a
review event ID as a proposal. JSON show evaluates the candidate like status and
therefore requires code, policy and pipeline dependencies that its original text
view may not require. Existing text handlers and output are unchanged.

Both JSON reads return the same `hn.consumer/1` data projection:

| Field | Meaning |
|---|---|
| `id`, `kind`, `actor`, `actor_name`, `title`, `body`, `base`, `head`, `policy` | Full candidate event, author fingerprint, Git revisions and base-policy digest; display names are labels. |
| `current_reviews` | Object keyed by full actor fingerprint. Each row has full event `id`, `actor`, `actor_name`, `sequence`, `verdict`, `subject` and `policy_eligible` / `protected_policy_eligible` flags. |
| `readiness` | Existing native evidence readiness, independent of lineage and current change requests. |
| `requirements` | Code availability/match; ordinary reviewer pool/eligible actors, required/actual approval count and deficit; pipelines with required passes, deficit, trusted runners/requesters and full passed/failed event references; optional protected-check paths/changed paths, count, eligible actors and evidence. `satisfied` and `missing` name the readiness requirements. |
| `evidence` | Exact full event IDs in the current native evaluation. This is current status, not the immutable evidence stored in an older decision. |
| `lineage` | Full root/predecessor/successor/sibling/ancestor/descendant/member/merge identities and merged/superseded/closed/conflict facts. |
| `disagreements` | Observed approvals/change requests, qualified change requests and whether differing current verdicts coexist. |
| `decisions` | Full current qualified accept/reject/merge event IDs, required accepts, deficit and native accepted/rejected/merged observations. |
| `status` | Existing native status, including superseded and lineage closed. |
| `observed_preconditions` | Selected-history evidence/lineage/decision preconditions described below. |

Current reviews use the existing latest actor-local sequence for **exactly** the
candidate. A late review of a predecessor remains attached to that predecessor;
no successor inherits it. The visible operative history selection preserves
contribution admission and visibility boundaries. Observed untrusted reviews
remain attributable in this selected history; qualification flags distinguish
them from policy-counting evidence. `policy_eligible` describes the actor/author
rule, not whether its verdict is an approval. Protected-check eligibility always
excludes the candidate author and uses its own designated reviewer pool.

Reviewer pools and thresholds are policy facts, **not Fleet assignments**.
Consumers join their own assigned-reviewer list with `current_reviews` to compute
pending assigned reviewers. A threshold deficit does not name an absent assigned
reviewer or introduce unanimity. Arrays/objects are empty `[]`/`{}` rather than
null; `requirements.protected_checks` is null when not enabled.

`observed_preconditions.scope` is `selected_history_evidence_and_lineage_only`.
Its `lineage_terminal` excludes superseded, closed and conflicting lineages.
`acceptance.met` combines this with readiness and not-already-merged;
`merge.met` also requires accepted and not rejected. These are scoped observed
preconditions, **not permission to write or a merge-success guarantee**. A
proposal read does not bind a merge target branch; keyless reads neither identify the active
signer nor probe target policy, fresh remote state or local target advancement.
Writers recheck their existing actor, target, trust and concurrency guards.
A superseded proposal can thus have `readiness:true` and
`observed_preconditions.acceptance.met:false` without contradiction. An accepted
proposal can later lose readiness after a newer review. Change requests are
reported independently and do not silently change native acceptance policy.

## Keyed proposal publication

Discover `native.proposal-publication` version 1 before calling either command.

```sh
hn proposal publish --base FULL --base-ref refs/heads/BRANCH --head FULL \
  --actor ACTOR --operation KEY --title TITLE --body BODY --json
hn proposal operation --actor ACTOR --operation KEY --json
```

Use lowercase full Git object IDs and the unprefixed 64-hex fingerprint of the
active identity. Operation keys contain 1 to 128 printable non-whitespace ASCII
characters. Keep one key for the confirmed proposal. Its signed intent binds
the repository's actor history, base ref, exact base and head, title, and body.
Changing any of these inputs for an existing key returns `operation_conflict`.
Ordinary `proposal open` retains its existing command and event shape.

On a new publication Hubnot checks the candidate and contribution policy. One
Git ref transaction verifies the base branch and advances the actor and
proposal code refs together. A stale base or actor mismatch leaves signed
history unchanged. A replay reads the original signed intent before checking
the current base branch, so branch movement after success does not break
recovery. If the code ref is absent, the same publish operation can restore it
from the signed head. A conflicting ref requires inspection.

Both commands emit `{ok,data,error}` as JSON. A receipt includes `id`, `base`,
`base_ref`, `head`, `actor`, `operation`, `title`, `body`, `code_ready`,
`ready` and `replayed`. Here `ready` means the exact code is available and the
opening is visible under contribution policy. Proposal review readiness is
reported separately by `proposal status`. Lookup is read-only and returns a
receipt even when the code ref is absent. Lookup requires the expected active
identity, including when recovering an opening still awaiting admission.

A failure exits 1 and includes a controlled `error.code` and `error.message`.
When the signed identity is known, `data` can carry the exact receipt alongside
the failure. `not_found` means lookup found no signed opening in the verified
history. `stale_base`, `actor_mismatch`, `operation_conflict`, `denied` and
`invalid_input` identify refusals. For `concurrent_update`,
`recovery_required` or `admission_pending`, inspect the same operation before
deciding how to proceed. A missing response does not establish absence.

## Full signed log and ordinary event resolution

Capability `native.log-read` version 1 adds `hn log --json`. It returns
`schema:"hn.consumer/1"`, `history_scope:"raw_signed_history"` and `events:[]`.
Each row includes full `id`, full storage `commit`, exact signed `event` object
and raw unpadded Base64 `signature`. This is the existing **raw signed history**
boundary: it includes unadmitted/hidden native facts, as the original text log's
explicit raw banner states under selected contribution authority. It does not
claim those facts are admitted, visible or policy-qualifying. Non-JSON log bytes
are unchanged. Empty history returns `events:[]`.

Capability `native.event-read` version 1 supports:

```sh
hn event resolve PREFIX [--json]
hn event show FULL_EVENT [--json]
```

Both accept a full event ID or 12–64 lowercase hexadecimal characters, with
optional `sha256:` prefix. Resolution invokes the existing native event resolver;
it never chooses among ambiguous matches. `ambiguous_id` and `not_found` are
separate native error codes. `resolve` without JSON prints the full event ID and
newline; `show` without JSON prints the full ID, kind, actor and signed payload.
With JSON, either returns the same complete row as log plus
`schema:"hn.consumer/1"` and `history_scope:"visible_operative_history"`.

Event reads verify native selected history and preserve existing shallow and
pending-history refusal boundaries. Ordinary event selection applies existing
contribution admission/visibility. Reviews, decisions, merges and run requests
require their proposal candidate to remain selected; run results and withdrawals
require their request, and hence its candidate, to remain selected. This prevents
hidden or unadmitted candidate evidence bodies from leaking through event reads.
A visible successor is not hidden merely because its predecessor is hidden:
a revision's `subject` is immutable lineage, not a new authorization-parent rule.
The separate raw log retains all verified native facts explicitly.

These reads append no signed facts, load no signer and migrate no legacy private
identity. Prefix lookup grants no mutation authority. Proposal status still takes
a proposal ID; use event read/resolve separately for review/result evidence IDs.
Every existing mutation still requires full IDs, and artifact's documented
no-prefix rule is unchanged. No artifact command or signed wire bytes change.

## Exact review and decision receipts

Capabilities `native.review-receipt` and `native.decision-receipt` version 1 add:

```sh
hn review FULL_PROPOSAL --approve --json
hn review FULL_PROPOSAL --request-changes --body TEXT --json
hn decide FULL_PROPOSAL --accept --json
hn decide FULL_PROPOSAL --reject --body TEXT --json
```

Receipt data contains `schema:"hn.consumer/1"`, full created `id`, `kind`,
`subject`, full signing `actor`, `actor_name`, actor-local `sequence`, `verdict`,
`policy` and `evidence`. Values come directly from the exact event returned by
successful native append. A decision's `policy` is its stored full policy digest
and `evidence` its stored full event-ID list; neither is recomputed from later
status. Review receipts have empty `policy`/`evidence`; rejection decisions have
an empty evidence list, matching their signed event. Empty evidence is `[]`.

To round-trip acceptance evidence, read `proposal status FULL_PROPOSAL --json`
using the proposal ID and compare its current `evidence` references with the
receipt. Read or resolve each review/result ID using `event show`/`event resolve`.
A later review can change current status evidence; the older signed decision and
its stored policy/evidence remain unchanged and readable as that event.

These options change output only. Existing writer validation order, authority,
signing, mutation full-ID requirements and text output/unknown-flag usage remain
unchanged. Registered grammar selects machine mode: the last valid JSON boolean
wins; `--body --json` supplies literal body text, and text after `--` is not an
output option. Malformed JSON booleans refuse; they must never be dropped into a
successful text mutation. Static version selection also stops at positional text
and honors the last valid JSON boolean, preserving its original text behavior.

Early refusals (invalid full IDs/options, hidden candidates, superseded
acceptance) preserve the tested private and signed state, including legacy-only
identity state. Later writer refusals retain existing behavior: deciding a
not-ready candidate can load/migrate the legacy signer before refusing, while
appending no signed event or advancing refs. This receipt addition does not
reorder guards or promise every refusal has zero private effect. Reads still load
no signer and migrate no identity.

No operation key or idempotency is added. `error.operation` remains null;
`do_not_retry` is guidance to inspect before a fresh explicit intent. A missing
acknowledgement is not proof the writer did nothing, and these receipts provide
no automatic retry/lost-ack recovery or fabricated operation identity.

## Validation and compatibility coverage

The explicit native integration tier selects all eleven consumer regression
roots, including the bounded resolver ambiguity fixture and the full public
journey in actual default and `nogithub,noforge` child binaries. Existing eight
integration roots remain selected; fast portability stays at its existing 21
roots. The integration action validates the consumer test-name inventory and
rejects overlap with fast selection, preventing silent omissions after renames.
The package's eight-minute race-test cap and 600-second native pipeline step are
unchanged. Consumer fixtures execute only tiny native actions and finite local
history; no large hosted corpus or cryptographic collision search is required.

This verifies reviewed source builds and native protocol behavior. It does not
certify published release assets, macOS signing, exhaustive stress/soak limits or
operation-key recovery for these unkeyed writers.

## Guarded maintainer rejection

Before invoking `hn proposal maintain FULL_PROPOSAL --action reject --actor
FULL_ACTOR --reason TEXT --json`, a client must discover
`native.proposal-maintenance` with `version: 1` and `reject: true` through
`hn capabilities --json`. A version-1 response without the marker does not
permit guarded rejection. Unknown versions must also be refused; do not fall
back to `hn decide --reject`.

The selected identity must equal the confirmed actor and be a maintainer under
this exact revision's signed base policy. A nonempty reason (up to 4096 bytes)
is required. Rejection requires no approval or CI evidence. An identical retry
returns the same signed decision receipt; a changed reason after rejection or
a fresh rejection of a superseded revision is refused without signing a new
decision. Decision subject, policy and actor remain full immutable identities.
The proposal JSON `decisions.rejections` array attributes each reason to its
signed decision and actor. Discovery-version enforcement belongs to the calling
client; Hubnot does not accept a capability-response input from a client.
