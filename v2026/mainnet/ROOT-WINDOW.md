# The root commit window

An epoch `e`'s v2 close and root commit are accepted in `[end(e), end(e) + W]`, where `W` is
`policyAt(e).rootCommitWindowBlocks` on the v1 coordinator (`STSettlement2._requireRootWindow`). The signed
policy (`deploy/mainnet/policy-v1.yml`) sets `W` to 1,200 blocks, about four hours. On 2026-12-14 the owner
decided to widen it to **14,400 blocks, two days**, so that a close that fails has time to be fixed. The
normal case does not change: the operator still closes and commits minutes after the boundary. Only a failing
close gets more time.

## How it changes

The policy document cannot change: its hash is in the consent domain. The window changes the way the
production cadence and the deposit caps did, by a coordinator policy version under the **same hash**, scheduled
by the governance Safe with `schedulePolicy` from a later epoch. The Safe owns the coordinator directly, so the
version is in place as soon as the Safe's transaction lands; only STSettlement2 is behind the 72-hour timelock.
Versions are append-only and the coordinator keeps at most 64. A version cannot be withdrawn once sent: a later
version can restore 1,200 blocks from a later epoch.

The coordinator accepts `closeGrace <= W <= finalizeOffset`, so 14,400 is the largest window the current
finalize offset allows. At that bound a root committed at the window's last block still clears vault2's
14,400-block challenge window long before the next epoch ends (`registerOperatorPool`'s `CadenceTooShort`
rule: 14,400 + 14,400 of 50,400 blocks).

## Who reads it

Everything that applies the window already reads it from the chain, per epoch:

- STSettlement2's close and commit, and the capture the flag census in its first half, `[end, end + W/2]`
  (`STSettlement2Ctf`).
- The validators' deposit audit: a missing source statement is `artifact_pending` until `end(e) + W`, then
  `artifact_unavailable` (`validator/release_deposit_usage_v2.go`).
- The operator server's epoch step, census, step report and alerts (server `stLedgerV2Window`).

What matched the window exactly was the validators' cadence check, in live steering and in decision replay. From
`validator/release_cadence.go`, a production version's window may be anything from the signed policy's 1,200
blocks to its finalize offset; the epoch length, finalize offset and close grace still match exactly, and so
does epoch 0's initial cadence. **A validator without that rule stops steering at the first epoch of a widened
version** ("coordinator policy fields do not match the canonical local policy").

## Order

1. Every validator runs a release with the window rule and the cap safe harbor that covers a statement still
   pending: with 14,400 blocks a missing statement is pending for up to two days, and pending gives no weight
   unless the safe harbor applies.
2. The operator's monitor accepts the same rule (server `monitor/signal_subnet_chain.go`); an older build
   pages `policy-windows` from the moment the version is scheduled.
3. The owner reviews and sends the Safe's call, at least an hour before the effective epoch begins:

   ```bash
   sn-mainnet owner-call-coordinator review --rpc "$RPC" --coordinator 0xC18925925E2B7bb9059b7d696b8c92762AE86406 \
     --safe 0x56F4Dad575576CC0B679FEf52899630f9F605418 --protocol-policy deploy/mainnet/policy-v1.yml \
     --function schedulePolicy --effective-epoch E --root-commit-window-blocks 14400
   ```

   Review copies the last scheduled version and changes only its effective epoch and window; it refuses a
   version the coordinator or the validators would refuse, or an epoch that starts within the hour, and
   preflights the call from the Safe and the owner's `execTransaction` at one head. Run it again right before
   sending: the transaction carries the Safe's nonce.

   Each call spends one of the coordinator's 64 versions, so raise the campaign deposit cap in the same call
   when it is due: `--campaign-deposit-cap-rao N` replaces it too (owner decision of 2026-12-15: once for
   about two years, 104 epoch-cap deposits beyond what is reserved). Review then also refuses a cap the
   validators would stop on (below the larger of the signed policy's campaign cap and the epoch cap,
   `validator/release_deposit_price.go`), one that leaves less than one epoch-cap deposit beyond
   `campaignReserved()`, or one equal to the last version's, and prints `campaign_reserved` and the
   epoch-cap deposits the new cap admits. Validators accept a raise at any epoch; the window rule above is
   what needs the new release.
4. Readback: the same command with `readback` instead of `review` and without `--safe`, with the same
   `--campaign-deposit-cap-rao` when the call raised it.

The first window the version widens is epoch `E`'s own, which closes at `end(E)`, a week after `E` begins.

## Effects

- A root committed late is approved until `end(e+1)` and finalizes no earlier than 14,400 blocks after its
  commit, at most `end(e) + 28,800`; vault2's commit spacing (14,400) holds against the next epoch's root.
- The next epoch's deposit is sized from the statement once the root is committed, so it can be up to two days
  later; it must still land by the end of its epoch.
- A close sent late captures the pool's emission up to the close: emission moves from the next epoch to the
  closed one, and the total is the same.
- Providers are paid later only when a commit is late.
- A validator scans the source epoch's window for its `DistributionCommitted` event in 1,000-block chunks: up to
  15 reads a pass instead of 2.
