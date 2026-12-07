# Epoch 7's root missed its window; epoch 8 is at zero price as a bridge (December 1, 2026)

## What happened

Epoch 7's payout root was not committed within its root window, blocks 9,600,028 to 9,601,228, on
November 27 from 18:33 to 22:33 UTC. The epoch closed on time at block 9,600,031 and captured 175.65 α.
The network operator's server step that builds the epoch's ledger ran past its time limit twice, so no
root was sent before the window closed. The fault is the network operator's.

## What it means for providers

- **Epochs 5 and 6** are not affected. Their roots were committed and finalized at blocks 9,513,759
  (November 15) and 9,564,411 (November 22), and their balances can be claimed.
- **Epoch 7** is paid with epoch 8's root. Settlement v2's next root covers every epoch since the last
  finalized root, each allocated from its own usage (VERSION2-FINAL.md §5 and §6.4).
  - Epoch 8 ends at block 9,650,428, due on December 4 at 18:33:24 UTC, and its root window is the following
    1,200 blocks.
  - That root must build two epochs in one window. A fix for the step that missed epoch 7's window is under
    way, due before epoch 8's root window opens on December 4.
  - Claims open once the validator has approved the root and its 14,400-block challenge period has passed.
- **No captured funding is forfeited.** Settlement v2 balances never expire (WHITEPAPER.md, claim expiry:
  "v2: never"), and a missed epoch is paid in a later root.

## Epoch 8 at zero price, as a bridge

A priced epoch's deposit is sized from the previous epoch's usage statement, and a statement exists only for
a root committed in that epoch's own window. Epoch 7 has none, so epoch 8's deposit could not be priced, and
under the published rule (WHITEPAPER.md §7.1, Timing) the provider pool would have had no weight for all of
epoch 8.

The price sheet at https://ur.xyz/price.yml now carries a signed entry for epoch 8 with every rate zero: no
operator owes a deposit for epoch 8 or is audited for one.
- The validator reads the sheet at its next steering decision, and the new weights land at its next commit
  and reveal. So the provider pool has weight again about 1 to 2.5 hours after the entry goes live, for the
  rest of epoch 8. The pool's emission share before that went elsewhere and can't be recovered from the
  chain; the operator pays an amount equal to its estimate instead (below).
- A price is normally published at least one epoch before it takes effect. This entry is an exception,
  made because the gap was the operator's fault and not the providers'.

## The price returns from epoch 9

A second signed entry, from epoch 9, carries the same rates and cap as the entry from epoch 7: 0.010437 α per
GiB and 0.005218 α per active user of the epoch before, capped at 3,000 α per operator per epoch. The
operator's demand deposits resume from epoch 9. Epoch 9's deposit is priced from epoch 8's usage statement,
which needs epoch 8's root committed within its window. Until that deposit lands, the pool has no weight in
epoch 9, as in any priced epoch.

The operator's demand deposit for epoch 7, the first priced epoch, did not land, so the provider pool had no
weight for most of epoch 7. That is why epoch 7's funding is small.

The network operator is compensating providers for epochs 7 and 8 from its own funds, in alpha: an amount equal to the two demand deposits that were missed, 3,000 α for each epoch (the cap), and an amount equal to the provider pool's estimated emission share while it had no weight. For epoch 7 that is 1,292.29 α: epoch 6's capture, 1,467.95 α, less the 175.65 α epoch 7 captured. For epoch 8 it is epoch 6's capture per block, for each block from the start of epoch 8 until the weight returned. The deposit amounts and epoch 7's share are either added to epoch 8's funding and paid with epoch 8's root, shared by each provider's measured usage in epoch 8, or, if that can't be done in time, paid directly to each provider's payout wallet, shared by its measured usage in the epoch each part is for. Epoch 8's share is fixed once the block where the weight returned is known, and is paid directly or with a later payout. This notice will say how each part was paid once it is paid.

## Correction

Correction: the extender pool (WHITEPAPER.md §8.6) starts with epoch 9, not epoch 8 as earlier notices said. Capture the flag does not start with epoch 8 or 9: its first epoch will be announced once its pool is registered on chain.

## Checking it

```bash
go run ./cli/pricesheet verify --url=https://ur.xyz/price.yml --rpc=https://lite.chain.opentensor.ai
```

prints every signed entry, each verified under the pinned signer, and which entry applies now. Until
epoch 9 begins it reads "the entry from epoch 8 applies. The entry from epoch 9 is next."

## Update, December 2

- **The missed deposits and epoch 7's share are in the settlement v2 vault.** The network operator moved
  7,292.39 α of its own into the vault: 6,000 α on November 30, at blocks 9,622,438
  ([transfer](https://evm.taostats.io/tx/0xf8279936071a3f48acb24de42df24ad2790672415d0ccec292eaab5b34019e22))
  and 9,622,458
  ([escrow](https://evm.taostats.io/tx/0x99b0733970476fa96afc8963a0f427774c5842e6d6740fb2c6f28f82a13029ca)),
  and 1,292.39 α on December 2, at blocks 9,630,755
  ([transfer](https://evm.taostats.io/tx/0x5089862801e619f8e1ab038da426bb5549197fda1c2618eff70c9e4464d97786))
  and 9,630,768
  ([escrow](https://evm.taostats.io/tx/0xd27dabf5b33171d70928b014ab6b2d2ddfa9c32e315362de78591f952ddbade2)).
  That is 3,000 α for each of the two missed demand deposits, 1,292.29 α for epoch 7's share and 0.1 α for
  rounding.
- **A change through the 72-hour public timelock adds them to epoch 8's funding.** The governance Safe
  scheduled it on November 30 at block 9,622,426
  ([transaction](https://evm.taostats.io/tx/0x157850b0401f87d3e039fc1567f603ba14eaa4afb1e7d05950646580452aa513)),
  and it can be executed from **December 3, 21:13 UTC**, before epoch 8 closes. Epoch 8's root then pays
  them, shared by each provider's measured usage in epoch 8, and claims open once the validator has
  approved that root and its 14,400-block challenge period has passed. If the change is not executed in
  time, they are paid directly to each provider's payout wallet instead.
- **Epoch 8's share is not fixed yet.** It is fixed once the block where the pool's weight returned is
  known, and is paid directly or with a later payout.

This notice will say how each part was paid once it is paid.

## Update, December 3

The change was carried out at 22:07 UTC
([transaction 0xc11a55285a3c05dca683a06d34353f1bbc573dfb216d043e9a36234433f0c88c](https://evm.taostats.io/tx/0xc11a55285a3c05dca683a06d34353f1bbc573dfb216d043e9a36234433f0c88c)).
The two missed deposits, 3,000 α each, and epoch 7's share, 1,292.29 α, are now part of epoch 8's funding.
Epoch 8's root pays them by each provider's measured usage in epoch 8. Epoch 8's share is not fixed yet.
