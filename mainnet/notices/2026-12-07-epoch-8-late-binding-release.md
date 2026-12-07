# Notice: the epoch 8 late-binding window, its validator release and the pool share

December 7, 2026. All times are UTC. Blocks and their times are read on chain (Bittensor EVM, chain 964). This notice
follows the [notice of November 27](2026-11-27-epoch-8-late-binding.md) on Top 200 bindings that land by November 29
counting for epoch 8, and it replaces that notice's "Provider pool" item.

## The validator release went live at block 9,617,575

The SN25 validator release that carries the window went live at block 9,617,575, on November 30 at 05:02, the first
block at or after the moment it started. It was later than we planned, and the delay was on our side. The validator
scores the work it measures once its release is live, so a device bound in the window counted toward its fleet's head
score only from that block.

## A device bound in the window kept its pool share until then

The notice of November 27 said that a device bound in the window would leave the provider pool for all of epoch 8.
With the release late, such a device would then have earned in neither tier until block 9,617,575. So instead:

- **Before block 9,617,575,** a device bound in the window kept its epoch 8 provider pool share: the traffic of its
  contracts that closed before that block's time, 05:02:48.
- **From block 9,617,575 on,** its fleet's head score counts its work, and that work earns no pool share.

Every other device and every other epoch is unchanged.

## Epoch 8's payout applies it

Epoch 8's payout was built and checked with this rule. Its root, committed on December 4 at 18:39, at block 9,650,447
([transaction](https://evm.taostats.io/tx/0x7e4bb5fb8f8b2cefd3458af3f97ed753841caf530e62a21915342778ea867380)), was
approved by the validator at 18:44, at block 9,650,471
([transaction](https://evm.taostats.io/tx/0x6ca55de803c4427f03fd75abf9bd7f9fb9bb1c1063d7d97db40d1cf5a185fa6d)), and
finalized on December 6 at 18:40, at block 9,664,853
([transaction](https://evm.taostats.io/tx/0x25bb1efd3a34620b4f28a422c5edcd9eecf1dcfab2fb3fa337b527f2f933f769)).
Claims for epochs 7 and 8 are open, and settlement v2 balances never expire.

There is nothing you need to do.
