# Notice: epochs 7 to 9, their demand deposits, funding and claims

December 5, 2026. All times are UTC. Every figure is read on chain (Bittensor EVM, chain 964) and rounded to the
hundredth of an alpha, so the parts of a total may differ from it by 0.01 α. This notice follows the
[notice of December 1](2026-12-01-epoch-7-root-and-epoch-8-zero-price.md) on epoch 7's missed root and epoch 8's
zero price.

## Epoch 8 is closed and funded

Epoch 8 ended at block 9,650,428, on December 4 at 18:35, and its funding, 750.65 α, was in the settlement v2 vault
by 18:41.

Epoch 8's pool also holds the 15,406.57 α assigned to it by the change the governance Safe scheduled through the
72-hour public timelock on November 30 and that was carried out on December 3 at 22:07, at block 9,644,288
([transaction](https://evm.taostats.io/tx/0xc11a55285a3c05dca683a06d34353f1bbc573dfb216d043e9a36234433f0c88c)):

| Part | α |
| --- | ---: |
| The demand deposits for epochs 7 and 8, 3,000 α each, which the network operator made from its own funds on November 30 | 6,000.00 |
| Epoch 7's lost pool share | 1,292.29 |
| Epoch 3's recovered funding (the [notice of October 31](2026-10-31-epoch-3-payout-recovery.md)) | 4,132.72 |
| Epoch 1's carried funding | 3,482.26 |
| The rest of the vault's surplus | 499.31 |
| **Assigned to epoch 8's pool** | **15,406.57** |

The network operator bought the alpha for the deposits with USDC on Solana and staked it on Bittensor, then moved it
into the vault in two transfers, each taken into the vault's escrow:

- Epoch 7's deposit: [swap](https://explorer.solana.com/tx/4marez2LADu532FQ3b5D74crB5YS7DUPcgW98adrF6GA33tGu8pzzmZqJcxN34DC4FDzZoxGiV7yUWBNHVkZx6Df) on Solana and [stake](https://evm.taostats.io/tx/0x1a006a16b16c027a80e63b4ffda70ead4fcfaa407ad511fe62619f59c0c4e1ca) at block 9,621,670.
- Epoch 8's deposit: [swap](https://explorer.solana.com/tx/2AAukK94AySrWk1VEKmcJAHFWbTkdnq9Z6f6GDbiSSTSAsPSLKvq6vyi4feduJUkgDzn9M2rBoVTovqEVszX2eCo) on Solana and [stake](https://evm.taostats.io/tx/0xf8127748008e9b3d2f0c648c91760c413a1921c0aad3f37f6b0cb14bc1dbb500) at block 9,622,349.
- Both deposits, 6,000 α, on November 30: [transfer](https://evm.taostats.io/tx/0xf8279936071a3f48acb24de42df24ad2790672415d0ccec292eaab5b34019e22)
  at block 9,622,438 and [escrow](https://evm.taostats.io/tx/0x99b0733970476fa96afc8963a0f427774c5842e6d6740fb2c6f28f82a13029ca)
  at block 9,622,458.
- Epoch 7's lost share, 1,292.39 α with 0.1 α for rounding, on December 2: [swap](https://explorer.solana.com/tx/5bXhkUYDNdgJQ7G8NstPGHSxhGnHaW3TDDGSVb9dFGytvwrefe2mxQCr9YLuxsvn2hVJxWZCqFnzdWMDqnLkMRtr) on Solana,
  [stake](https://evm.taostats.io/tx/0x18c667f306d79dbce4784c365fe1b2634fcff4689051105cfdea0a8f377dfe41) at block 9,630,745,
  [transfer](https://evm.taostats.io/tx/0x5089862801e619f8e1ab038da426bb5549197fda1c2618eff70c9e4464d97786) at block
  9,630,755 and [escrow](https://evm.taostats.io/tx/0xd27dabf5b33171d70928b014ab6b2d2ddfa9c32e315362de78591f952ddbade2)
  at block 9,630,768.

## Epoch 8's root pays epochs 7 and 8

Epoch 8's root was committed within its window, which ran to block 9,651,628, on December 4 at 18:39, at block
9,650,447 ([transaction](https://evm.taostats.io/tx/0x7e4bb5fb8f8b2cefd3458af3f97ed753841caf530e62a21915342778ea867380)).
Epoch 7's own root missed its window, so the root is cumulative: it pays epochs 7 and 8 together, 16,332.88 α in all.

- Epoch 7's own funding, 175.65 α, goes by epoch 7's usage, and epoch 3's recovered funding by epoch 3's.
- The rest, epoch 8's own funding and the rest of the assignment above, goes by each provider's measured usage in
  epoch 8.
- **Claims for epochs 7 and 8 open when the root finalizes** after its 14,400-block challenge period: from block
  9,664,847, about December 6 at 18:39.

Settlement v2 balances never expire.

## Claims so far

Claims are open for the epochs through epoch 6: 4,290.79 α finalized, of which 4,253.20 α has been claimed and
37.58 α can still be claimed.

## Epoch 9 is under way

Epoch 9 began at block 9,650,428, on December 4 at 18:35, at the published epoch 9 price
(https://ur.xyz/price.yml), and closes at block 9,700,828, about December 11 at 18:35.

The network operator's demand deposit for epoch 9 landed at 18:43, at block 9,650,468
([transaction](https://evm.taostats.io/tx/0xbf6e953dd450387b761ef95f24a58a243be04c7f39e2f8c7ff64db54c39fffdf)):
3,000 α, the cap, since epoch 8's usage priced it at 7,526.55 α. The operator bought it with 1,767.35 USDC, for
3,018.97 α.

## Each epoch

| Epoch | Demand deposit | Funding | Status |
| --- | --- | --- | --- |
| 7 | 3,000 α, November 30, from the operator's own funds, in epoch 8's pool ([swap](https://explorer.solana.com/tx/4marez2LADu532FQ3b5D74crB5YS7DUPcgW98adrF6GA33tGu8pzzmZqJcxN34DC4FDzZoxGiV7yUWBNHVkZx6Df), [stake](https://evm.taostats.io/tx/0x1a006a16b16c027a80e63b4ffda70ead4fcfaa407ad511fe62619f59c0c4e1ca), [transfer](https://evm.taostats.io/tx/0xf8279936071a3f48acb24de42df24ad2790672415d0ccec292eaab5b34019e22), [escrow](https://evm.taostats.io/tx/0x99b0733970476fa96afc8963a0f427774c5842e6d6740fb2c6f28f82a13029ca)) | 175.65 α, captured at its close on November 27 ([transaction](https://evm.taostats.io/tx/0xd05d720c28e16f8425ee951cef825ae9a82846feb38897ff992545c9479e9424)) | Paid with epoch 8's root, committed on December 4 ([transaction](https://evm.taostats.io/tx/0x7e4bb5fb8f8b2cefd3458af3f97ed753841caf530e62a21915342778ea867380)). Claims open about December 6, 18:39 |
| 8 | 3,000 α, November 30, from the operator's own funds, in epoch 8's pool ([swap](https://explorer.solana.com/tx/2AAukK94AySrWk1VEKmcJAHFWbTkdnq9Z6f6GDbiSSTSAsPSLKvq6vyi4feduJUkgDzn9M2rBoVTovqEVszX2eCo), [stake](https://evm.taostats.io/tx/0xf8127748008e9b3d2f0c648c91760c413a1921c0aad3f37f6b0cb14bc1dbb500), and the same transfer and escrow) | 750.65 α, captured at its close on December 4, beside the 15,406.57 α assigned on December 3 ([transaction](https://evm.taostats.io/tx/0xc11a55285a3c05dca683a06d34353f1bbc573dfb216d043e9a36234433f0c88c)) | Root committed on December 4 (the same transaction). Claims open about December 6, 18:39 |
| 9 | 3,000 α, December 4, the cap: epoch 8's usage priced it at 7,526.55 α ([transaction](https://evm.taostats.io/tx/0xbf6e953dd450387b761ef95f24a58a243be04c7f39e2f8c7ff64db54c39fffdf)) | Captured when it closes | Under way; closes about December 11, 18:35 |
