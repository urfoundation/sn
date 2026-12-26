# The cap safe harbor (settlement amendment version 5)

A design note. Owner decision 2026-12-14: build it; it ships with the next validator release, and the owner signs its
line once every reader runs it. The owner signed the line on 2026-12-24, from epoch 12, block 9,801,628. It is in
force from that epoch, served at <https://ur.xyz/amendments.yml>. The code is `amendment/cap_safe_harbor.go`,
`validator/cap_safe_harbor.go` and `validator/release_cap_safe_harbor_v2.go`; the operator server's side is its
deposit sizing.

## 1. The problem

A priced deposit for epoch `e` is priced from epoch `e − 1`'s usage statement (`usage_lag_epochs: 1`,
[WHITEPAPER.md](../WHITEPAPER.md) §7.1), and a statement exists only once `e − 1`'s settlement v2 root is committed in
its root window. Until then validators judge the audit `artifact_pending`, and after the window `artifact_unavailable`
(`unavailable_action: zero_pool_weight_after_root_window`). Both give the pool no weight, whatever is deposited:

- **A missed root costs a second epoch.** When `e − 1`'s root misses its window, the pool has no weight for all of
  `e`. It happened twice: epoch 7's root missed, so epoch 8 had none until a signed zero-price bridge; epoch 9's
  missed, so epoch 10 had none for about 75 hours until another bridge. Each bridge took an owner signature on the
  Ledger, an sn commit and a site build and roll.
- **Every priced epoch starts without weight** until the root is committed and its statement published. A wider
  root window makes that gap as long as the window when a close runs late.

The payout itself catches up: the next root committed covers every epoch since the last finalized one
([VERSION2-FINAL.md](../VERSION2-FINAL.md) §6.4). Only the pricing has no catch-up.

## 2. The rule

From its first epoch `E`, for the operator its line names, while the signed entry is in force for the decision epoch
`e ≥ E`, a deposit of **exactly the epoch cap in force** (the signed price entry's cap for `e`) is judged so:

1. **While `e − 1`'s root is not committed in its window, inside the window or after it,** the deposit is compliant:
   status `cap_safe_harbor`, disposition `pool_weight_eligible`. The pool's weight comes from the **last verified
   usage**: the usage statement of the latest epoch `u` with `e − 1 − 8 ≤ u < e − 1`, from the pool's first v2 epoch
   on, whose root was committed in `u`'s own root window. The validator reads and verifies that statement exactly as it
   reads a source epoch's: the latest `DistributionCommitted` for `u` in `[end(u), end(u) + policyAt(u).rootCommitWindowBlocks]`,
   the header's chunks for `u`, the rows' count and sum, the signer and identity, and equivocation.
2. **Once `e − 1`'s root is committed,** `e − 1`'s statement is read as always. When it verifies, the deposit stays
   compliant whatever that usage owes: `compliant` as always when it owes the cap, and `cap_safe_harbor` weighted by
   that statement's usage when it owes less. A deposit made at the cap while the root was not committed so never turns
   into a mismatch when the statement arrives.

Any other amount is judged exactly as without the amendment. A zero price audits nothing, so the safe harbor never
applies to a zero-price epoch, and a cap of zero never makes a deposit of nothing compliant (`capSafeHarborApplies`; a
signed price entry's cap is never zero anyway).

**Why it cannot be gamed.** The operator pays the most any usage could owe in the epoch, the cap, which UR has paid in
every priced epoch so far (its usage prices above the 3,000 α cap). So a late or missed root never makes weight
cheaper. The weight is what verified usage earns, priced at the conviction-zero tier and truncated at the cap as
always (`impliedDemand`), so the cap buys no weight beyond verified usage, and overpaying still buys none.

## 3. The amendment line

Version 5, kind 4 (`amendment.KindCapSafeHarbor`; kind 3 is the egress hash scheme of version 4). Its line states no
term beyond its deployment, operator and first epoch; the lookback of 8 epochs is part of the version:

```text
UR settlement amendment v5: chain 964, sn 25, no 1, from epoch <E>, cap safe harbor, deposit exactly the epoch cap, compliant while the source root is not committed or once its statement verifies, pool weight from last verified usage within 8 epochs
```

`from epoch E` is the first **decision** epoch whose deposit it judges: the deposit for `E` prices `E − 1`. It is
signed with the price sheet's pinned key, like every amendment
([SETTLEMENT-AMENDMENTS.md](SETTLEMENT-AMENDMENTS.md)), before `E` starts. Only a signed entry puts it in force:
`amendment.ParseFallback` refuses a configured line of it, because the operator's server and every validator must
switch at the same epoch, and only the signed file is the same for all of them. A later version 5 entry for the same
operator replaces it from its own first epoch; nothing turns it off once signed.

## 4. How validators weigh a pool without the source statement

Live steering (`gatherDepositUsageAudit`) reads, at the decision's pinned block, whether `e − 1`'s root is committed in
its window. For a cap deposit under the entry with no such commit, `readCapSafeHarborSourceV2` looks back from `e − 2`,
reading each epoch's boundaries, root window and `DistributionCommitted` events at the same pinned block, and stops at
the first epoch with a commit, at the pool's first v2 epoch, or after 8 epochs. That epoch's statement is read through
the same capture as a source statement, under the decision's own observation slot for `e − 1`, so one audit retains one
observation, and the verified rows of each epoch stay in the process's memo.

The audit records:

| Field | Value |
| --- | --- |
| `status` | `cap_safe_harbor` |
| `source_epoch` | `e − 1`, as the policy lag says |
| `usage_source_epoch` | `u`, the epoch whose statement weighs the pool (omitted when it is 0) |
| `cap_safe_harbor`, `cap_safe_harbor_signature` | the signed entry applied, its line and signature |
| `required_deposit_rao`, `observed_deposit_rao` | the cap |
| `usage_bytes`, `users`, the rates | `u`'s statement, at the decision epoch's tier |
| commit and boundary fields | `u`'s commit and boundaries |
| `artifact_deadline_block` | `e − 1`'s window end, as for any v2 source epoch |

Every other audit keeps its bytes: the new fields are omitted unless the safe harbor changed the audit.

- **Replay** judges by the decision's own entry, which must authenticate under the pinned signer and be in force for
  the operator at `e`, as it judges by the decision's own price entry. It reads the same chain facts at the same block,
  looking for `u` only for operators whose audit carries the entry, and replays the retained observation.
- **The pure measurement verifier** (`verifyCapSafeHarborAuditShape`) authenticates the entry, requires a cap deposit
  under a priced cap, a `usage_source_epoch` no later than the source epoch and within the lookback, and checks the
  statement evidence and tier as it checks a compliant audit's.
- **The production row** (owner recycle) checks the evidence against `u`'s commit, or against `e − 1`'s own once it
  is committed.

The weight is a pool score like any other: the CTF pool takes its operator's pool score
([CAPTURETHEFLAG.md](../CAPTURETHEFLAG.md) §2.2), so it follows.

## 5. Edge cases

- **The cap is zero, or the price is zero:** the safe harbor does not apply. A zero price is `zero_price` as always.
- **Short or over the cap:** judged as without the amendment: `artifact_pending` or `artifact_unavailable` while the
  root is not committed, a mismatch against the statement once it is.
- **The root is committed late in its window:** before the commit the cap deposit is weighted by `u`; after it, by
  `e − 1`'s own statement once that verifies. The pool keeps its weight from the boundary on.
- **The root is committed but its statement cannot be read yet** (published minutes after the commit, or the
  operator's API failing): `artifact_pending` until the window closes and `artifact_unavailable` after, as always.
  The safe harbor covers the root, not the statement step: covering it would need two statement reads in one audit.
  In normal operation the statement follows the commit within minutes.
- **The statement is invalid or equivocates:** zero weight, as always. So does `u`'s.
- **Consecutive misses:** each epoch's deposit is judged on its own. With `e − 1` and `e − 2` both missed, the last
  verified usage is `e − 3`'s, and so on back 8 epochs. The next root committed pays every missed epoch, and from then
  on its statement weighs the pool again.
- **No verified usage within 8 epochs, or none since the pool's first v2 epoch:** nothing gives the pool a weight, so
  the audit is `artifact_pending` inside the window and `artifact_unavailable` after it, with the entry and no
  statement read.
- **`u`'s statement does not verify now** (its objects or statement are gone from the operator's API): that failure,
  with no weight, as for a source epoch.
- **A deposit landed in stages:** the audit judges the deposit so far this epoch, so the pool has weight once it
  reaches exactly the cap.
- **Several operators:** each operator's entry is its own; the line names the operator.

## 6. The operator's deposit

While the entry is in force for `e` and `e − 1`'s root is not committed in its window, inside the window or after it,
the server sizes `e`'s deposit at exactly the cap and sends it at once, instead of waiting for the statement or, after
a missed window, stopping as blocked. Once the statement is recorded it sizes as always. A root committed whose
statement can never come stays blocked: the safe harbor does not cover it.

## 7. What does not change

- No contract changes, and no new policy hash: the policy document's `unavailable_action` stays as signed, and the
  amendment changes how it applies from `E`.
- The ledger audit of the later cumulative root, and so every provider's payout, is unchanged.
- The deposit still counts toward the epoch it lands in, and still buys the operator's conviction.

## 8. Order of rollout

A reader built without version 5 refuses a file that lists a version 5 line, so every reader runs a build that reads
it before the owner signs:

1. The validator release from sn main with this change, and every third-party validator that reads amendments.yml.
2. The operator server built against this sn (its source lock bumped): api and taskworker.
3. `snclaim` and the miner release from sn main (the release program's sn-github channel).
4. The site's amendments gate (web `scripts/amendments-gate.mjs`) reads version 5, so ur.xyz can publish the file.
5. The owner signs during epoch `E − 1`, the entry is merged and served before `E` starts, and `verify --url` shows it.

`E` is the first epoch that has not started when the last of these is done. The version 4 egress hash scheme line
follows the same order, so the two can be signed together. A wider root window
(`rootCommitWindowBlocks` up to the finalize offset) needs this rule live first: with a two-day window, a late root
would otherwise leave the pool without weight for up to two days.

## 9. Once it is in force: one standing price, nothing per epoch

- **The price.** One priced entry stays in force from `E` on with no expiry
  ([DEPOSIT-PRICES.md](DEPOSIT-PRICES.md), "What to expect"). The cap is the price while usage owes more than it, as in
  every priced epoch so far.
- **Retired from `E`:**
  - holding a priced entry back until the previous root commits;
  - zero-price bridge entries after a missed root, including any signed ahead as insurance for an epoch at or after
    `E`;
  - the rule never to publish epoch `e + 1`'s price before epoch `e`'s root.
- **What still takes a signature:** a price change, or a later version 5 line.
- **What it does not cover:** a zero price, a root committed whose statement never comes (§5), and nine or more
  epochs in a row with no verified usage.
- **The proof** is `validator/epoch_close_autonomy_test.go`. One validator decides twelve consecutive epochs under one
  signed entry, one signed line and one configuration, unchanged throughout. The run holds a late root, a missed root,
  two misses in a row, a zero-demand epoch and an epoch over the cap. A variant replaces the zero-demand epoch with a
  zero-capture one: it has usage but no root, because nothing was funded.
  - Every audit is compliant. In decisions 4, 6, 9, 11 and 12, the safe harbor's own audit keeps the weight.
  - Without the line, those five lose it.
  - With the cap deposited at every boundary but no line, the same audits are refused, so the deposit alone buys
    nothing.
