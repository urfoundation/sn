# Notice: capture the flag starts with epoch 13

December 31, 2026. All times are UTC estimates from block numbers at 12 seconds per block, as on the mainnet timeline,
and can move by a few minutes. Finalized chain state governs.

Capture the flag starts with SN25 settlement epoch 13, which starts at block 9,852,028, about January 1, 2027 at 22:26.
It replaces the dates of the [notice of November 11](2026-11-11-capture-the-flag.md), whose start the
[notice of December 1](2026-12-01-epoch-7-root-and-epoch-8-zero-price.md) postponed. Two things changed since that
notice: the draw mixes in a secret of the operator's own, and each award is capped at 5 α.

## What is in place

- **The pool is registered.** The governance Safe's operation through the 72-hour public timelock upgraded the
  settlement v2 contract and registered the network operator's capture the flag pool, pool 4,294,967,297, from
  epoch 13, at block 9,843,735 (`0xd2982ab6f04d5718a42372443187accd98530b6b21e8a52c7af0fc9301068011`). It holds SN25 UID 189.
- **The carry contract is created,** at `0x39cE74B2DD7f7140020949bf306d59D2B0f20c69` (`0xa6f52be052b8ea48013d2b09f85bc3c013614a798cfeb25958c05f89b9449260`). It is immutable and
  has no owner. Each root pays the epoch's pots to it, and anyone can trigger it to move them straight back onto the
  capture the flag pool, so the pots wait in the pool for winners.
- **The amendment entry is signed.** The subnet owner signed the settlement amendment entry, version 3, that starts
  capture the flag with epoch 13, and it is published at https://ur.xyz/amendments.yml:

  ```
  UR settlement amendment v3: chain 964, sn 25, no 1, from epoch 13, capture the flag, ctf pool 4294967297, carry 0x39cE74B2DD7f7140020949bf306d59D2B0f20c69, shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census mixed with operator secret committed in census, award cap 5 alpha
  ```

## What capture the flag is

Each network operator runs a capture the flag pool beside its provider pool. The provider pool pays for usage, which
gathers where users are. Capture the flag pays for being present in a country: a national firewall works country by
country, and providers and extenders inside a country are the way around it.

- **Ten slots in every country.** Each of the 249 ISO 3166-1 countries has ten slots each epoch (one week): five
  for providers and five for extenders. Every slot is worth the same amount, the pool's new funding for the epoch
  divided by 2,490.
- **Who enters.** A provider or extender enters its country's draw for an epoch when it was online, passing its
  network operator's checks and in that country for at least half of the epoch; it is active at the end of the
  epoch, still in that country; it has a payout wallet and is not bound to a top-level miner's fleet; and it is not
  on one of the operator's own networks. A miner can enter as a provider and as an extender, and can win both.
- **One entry per subnet.** Miners in the same /29 IPv4 or /48 IPv6 block share one entry.
- **A slot with no winner carries forward** into its country's pot for that role. Each winner takes its own slot
  and a fifth of that pot, up to the cap below, and the rest keeps carrying.

## The draw

1. When the epoch ends, the operator lists the entries its own data shows were eligible, and commits that list's
   hash on chain. The list names a 32-byte secret of the operator's own by its hash, so the secret is fixed on chain
   with the list.
2. A drand quicknet round published at least 60 seconds after that commitment, mixed with the secret, seeds the
   draw. It picks up to five winners per country and role. With five entries or fewer, each wins a slot; with more,
   each entry's chance is 5 in the number of entries.
3. The secret is published with the root that pays the epoch. Anyone can check it against the committed list and
   recompute the draw and its amounts; the validator does before it approves the root, and so does
   `snclaim v2 check`.

Someone who could predict drand's rounds still cannot choose the winners without the secret, and the operator cannot
choose them either, because it fixed its list and its secret before the round existed. The one case this does not
cover is an operator that could also predict drand's rounds. A committed list cannot be replaced, so a draw cannot be
redone; withholding the secret only delays the roots that cover the epoch.

**The award cap.** An award, one win in one country and role, is at most 5 α: its slot first, then its share of the
pot. A client that wins as provider and as extender has two awards. What the cap holds back stays in the pot and
carries, as an unfilled slot does. Every rao is still allocated.

## What this changes in the payout

From epoch 13, the providers' share of SN25 emission is split three ways, as the entry above states. The split does
not change the providers' share itself, which is 10% of the miners' allocation. A separate change is planned for the
first half of January: UR's validator would then weight 15% for the providers, and the Network Capacity Reserve's
part would fall from 90% to 85%. Each validator sets its own weights. Providers would be paid the full 15% only once
the other validators weight it too; while some still weight 10%, it would be less.

| Channel | Until epoch 12 ends | From epoch 13 |
| --- | ---: | ---: |
| Provider pools | 7/10 | 4/10 |
| Capture the flag | none | 1/10 |
| Top-level miners | 3/10 | 5/10 |

As parts of SN25's miner emission, with all validators weighting them:

| Channel | Until epoch 12 ends | From epoch 13, at 10% | At the planned 15% |
| --- | ---: | ---: | ---: |
| Provider pools | 7% | 4% | 6% |
| Capture the flag | none | 1% | 1.5% |
| Top-level miners | 3% | 5% | 7.5% |
| Network Capacity Reserve | 90% | 90% | 85% |

So from epoch 13 the provider pools' part becomes smaller, and the top-level miners' part larger. For the same share
of the usage, a provider in the pool gets about 43% less alpha from epoch 13 than through epoch 12 (4/10 instead of
7/10 of the providers' share). With a providers' share of 15%, it would be about 14% less (6% instead of 7% of the
miner emission). Both hold as long as the emission stays the same and top-level miners are weighted. While no
top-level miner is weighted, the provider pools also get the top-level miners' share: the whole providers' share
through epoch 12, and 9/10 of it from epoch 13.

At epoch 4's scale, the providers' share was 1,195.84 α. With all validators weighting it, capture the flag then
gets about 119.58 α an epoch, and a slot is worth about 0.048 α; a country with no eligible miners adds about 0.48 α
to its two pots each epoch. For a whole epoch at 15%, that would be about 179.38 α, 0.072 α and 0.72 α. These are
the pools' funding at epoch 4's scale, not a forecast. Rewards are paid in alpha, the token of SN25, whose value
changes and can fall. What a miner receives depends on its uptime, on how many others are eligible in its country
and on the network's emission, and miners pay their own costs, such as power and data.

Validators do not measure or probe capture the flag miners. Each validator chooses whether to weight the capture the
flag pool, and the pool is paid while validators holding more than half of the stake do. It gets its full share only
while the other validators weight it too. UR's validator weights it from epoch 13.

## Same wallet, same claims

Winners are paid to the payout wallet the provider pool already uses for them. There is nothing new to sign or
register. A winner's capture the flag account is claimed beside its pool account, in the same claim flow, and like a
pool account it never expires. URnetwork does not touch and is not responsible for any user funds.

## When

| Step | Block | About |
| --- | --- | --- |
| Epoch 12 | 9,801,628 to 9,852,027 | December 25, 18:40 to January 1, 22:26 |
| Epoch 13 starts; presence counts from here | 9,852,028 | January 1, 22:26 |
| Epoch 13 ends | 9,902,428 | January 8, 22:26 |
| Its list committed by, at the latest; the draw follows | 9,909,628 | January 9, 22:26 |
| Its root committed by, at the latest, with the provider pool's | 9,916,828 | January 10, 22:26 |
| Its claims open, after the validator's approval and the 14,400-block challenge period | | January 10 to 12 |

Since epoch 12, a root can be committed up to 14,400 blocks after its epoch's end, and the operator's list up to half
of that, 7,200 blocks. The 14,400-block challenge period starts when the root is committed, so the day claims open
depends on that day.

If the operator's draw is not ready when epoch 13 ends, it commits no list for epoch 13. No winners are drawn for it,
every slot carries forward into its country's pot, and the first winners are drawn in epoch 14.

## What you need to do

**Miners:** nothing. Keep your miner online in its country. Eligible providers and extenders are entered with the
payout wallet they already use.

**Validators** (updated January 1, 2027): run an sn build that contains commit e23a5e77, from sn main or a later
release. It admits Bittensor's runtime 608, which Finney has run since block 9,844,527 (December 31, 21:26). It reads
the version 3 entry. It weights the capture the flag pool unless your configuration sets `ctf: off`. For the planned
15%, you will need a newer release, which the mainnet timeline will name, and your own treasury approval signed for
15%. Earlier builds don't admit 608 and set no weights on it: neither commit 3eb0575b, which this notice named before,
nor the release v2026.12.22-1131888770.

Every country's slots and pots are at [ur.xyz/ctf](https://ur.xyz/ctf), which counts down to the start. The milestones
are on the [mainnet timeline](https://ur.xyz/mainnet#capture-the-flag-starts). The design is
[CAPTURETHEFLAG.md](../../CAPTURETHEFLAG.md), and the draw and the cap are
[CAPTURETHEFLAG-DRAW-MIX.md](../../CAPTURETHEFLAG-DRAW-MIX.md).
