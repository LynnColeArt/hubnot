# Repair-only merge confirmation

`native.proposal-merge-repair` version 1 advertises an optional exact commit
binding on native proposal maintenance:

```
hn proposal maintain PROPOSAL --action merge --actor ACTOR --branch BRANCH --commit BASE --repair-commit MERGED --json
```

This command may append the missing signed merge event for the existing `MERGED`
commit, or return its existing receipt. It cannot perform a new code merge: the
normal code-advance guard always refuses when `--repair-commit` is present.

Native repair still revalidates the proposal lineage, current approval and
acceptance evidence, policy, maintainer identity, review threads, target branch
and original first parent. The exact discovered merge must equal `MERGED`.
An existing signed receipt must also name that commit. Changed confirmations
refuse without advancing Git history or manufacturing a successful receipt.

`proposal maintain PROPOSAL --action inspect --branch BRANCH --json` includes a
`repair` boolean indicating current governance eligibility and existing proposal
containment without a signed merge event. Consumers must independently identify
and bind the intended code merge; containment alone does not identify it.

This guard supports crash recovery by an orchestrator holding the original
integration lock. It does not confer permission to clear uncertain state or
replay other mutations. The ordinary maintenance merge command remains compatible.
