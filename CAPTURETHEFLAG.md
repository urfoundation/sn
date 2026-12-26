# Capture the flag (CTF)

**A per‑country coverage auction beside the provider pool.**

Design, 2026‑11‑11, updated 2026‑11‑12 to describe the implementation as built. From the CTF start epoch
`E_c` (epoch 8, the owner's decision; §11.2) it amends the steering split of `WHITEPAPER.md` §8.5 and adds a
second settlement v2 pool per network operator (`VERSION2-FINAL.md`). The owner's decisions of 2026‑11‑11
and 2026‑11‑12 are folded in (§12.1). Every other question the design raised is resolved in §12.2, each with
its reason, and none is open (§12.4): the last one, third parties blocking the carry contract for good, the
owner settled by adopting the carry's residual (§12.1, item 18). Where the code departs from this design's
first draft, the text follows the code and gives the reason, and §12.2 records the departures that change a
resolution. The owner accepted them on 2026‑11‑12 (§12.1, item 20). The parts are merged (§11.1); what
remains is the deployment (§11.2).

Updated 2026‑12‑09: under the version 3 amendment entry that starts it, the draw mixes the operator's draw
secret, committed with the census, into drand's round, and each award is capped at 5 α
(`CAPTURETHEFLAG-DRAW-MIX.md`; the owner's decisions of 2026‑12‑09, §12.1, items 31 to 36).

## Summary

- **A new pool per network operator, with its own UID.** Each NO gets a second vault2 pool, the **CTF pool**.
  It settles exactly like the provider pool: cumulative per‑coldkey accounts, a sum‑tree root, auditor
  approval, the 14,400‑block challenge window, and permissionless claims that never expire.
- **The providers' share splits three ways.** Of the providers' share `μ` (1/10 of the miner allocation on
  SN25), the provider pools take **0.4**, the CTF pools **0.1** and the top‑level miners **0.5**. While no
  top‑level miner is weighted, the head's 0.5 goes to the provider pools only. The CTF pools therefore always
  get 0.1.
- **Ten slots per country.** Each of the 249 ISO 3166‑1 countries has 5 provider slots and 5 extender
  slots. Each slot is worth the same amount: the CTF pool's fresh funding for the epoch divided by 2,490.
- **The operator nominates, a public draw picks.** At the end of each epoch the NO lists the providers and
  extenders that its own data shows online, passing its checks and in one country for at least half of the
  epoch. It commits that census on chain, and with it a draw secret of its own. A drand round published
  after the commitment, mixed with that secret, then seeds a draw of up to 5 winners per country and role,
  so the draw does not rest on drand alone. An award is at most 5 α; a client that wins as provider and as
  extender has two awards.
- **One ticket per subnet.** Candidates are grouped by the /29 IPv4 or /48 IPv6 unit of §8.4 and §8.6, which
  the census publishes as a label under a key of its own. A unit is one ticket, and its members are equivalent.
- **Unfilled slots carry forward.** A slot with no winner adds its amount to its country's pot for that role.
  Each winner takes its own slot and a fifth of that pot, and the rest keeps carrying. A miner who reaches a
  country nobody has reached therefore takes a fifth of its pot each epoch. It has to stay about five epochs
  to capture most of the pot, and every newcomer there takes a fifth too.
- **The carry goes round through a contract.** vault2 allocates every captured α at every root, so a pot
  cannot wait inside the pool. Each root pays the pots to the account of an immutable, ownerless **carry
  contract**. Anyone can trigger it to claim that account and move the α straight back onto the CTF pool
  hotkey, where the next close captures it again. It keeps a small residual of its own on vault2's escrow
  hotkey and opts out of third‑party staking‑hotkey growth, so no third party can block that claim for good
  (§4.6).
- **Validators do not probe it.** A validator's only CTF decision is whether to weight the CTF pools. That
  weight follows the provider pools' weight. The auditor approves each CTF root after recomputing the draw
  and its arithmetic.
- **Same registration, same claim flow.** Winners are paid to the payout coldkey that the provider pool
  already selects. Apps claim the CTF account next to the pool account.
- **Inspectable.** The census, the draw, the awards and the pots are public objects. `sn/api/operator.yml`
  documents the routes, and the ur.xyz `/ctf` pages are built from them.

## 1. Why

The provider pool pays for usage (§8.2). The head pays for routable breadth (§8.4). From epoch 8 the
extender pool spreads platform traffic evenly over prefix units (§8.6). None of them pays for being present
in a country. Usage concentrates where users are, and breadth and units reward many address blocks wherever
they sit. Censorship resistance, though, is decided country by country. §8.6.6 notes that a national firewall
can cut the platform's whole surface, and that providers and extenders inside that country are the way around
it.

On 2026‑11‑10 the network had providers in 109 countries: 74 with at least five and 35 with one to four
(ur.xyz dashboard history). 168 countries appeared over the previous 80 days, and about 210 extenders were
active. CTF pays a fixed bounty per country and role. So the first miner to reach a thin country earns far
more than one more miner in a dense one.

## 2. The emission split

### 2.1 Shares and cede rules

```
providers' share μ                 1/10 of the native miner allocation on SN25 (unchanged; treasury policy)
  provider pools     s_pool = 4/10   across NOs by ŵ_n = implied_usage_n × Q_n (§8.1)
  CTF pools          s_ctf  = 1/10   across NOs by the same ŵ_n (§2.2)
  top-level miners   s_head = 5/10   by EMA(score) (§8.4)
```

The cede rules apply in this order:

1. **CTF is fixed.** When the CTF channel is non‑empty, it gets exactly `s_ctf · μ`.
2. **Pool and head share the rest in the ratio 4 : 5.** "The rest" is `(1 − s_ctf) · μ`, or all of `μ` when
   the CTF channel is empty. When either channel is empty it cedes to the other, as `cede_to_nonempty` does
   today. So with no head fleet, the pools take `9/10 · μ`.
3. **When the CTF channel is empty.** It is empty when the validator does not support CTF (§2.3), when no NO
   has a CTF pool registered for the epoch with a UID, or when no NO's pool has weight. Its share then joins
   rule 2. From `E_c` rule 2's 4 : 5 replaces θ even then.
4. **With no provider weight at all** the SN25 row is reserve‑only, as today (§8.5).

In December 2026 fleets are weighted. So from `E_c` the SN25 row is pool 4/100, CTF 1/100, head 5/100, which
the weighted fleets share, and the two `ur‑reserve` recipients 9/20 each, about u16 [5825, 1456, 7282, 65535,
65535]. Before `E_c` it is pool 7/100, head 3/100 and the recipients 9/20 each, about [10194, 4369, 65535,
65535]. The other cases from `E_c`:

- With a fleet and the CTF channel empty, pool and head share 1/10 as 4 : 5, about [6473, 8091, 65535, 65535].
- Without a weighted fleet the row is pool 9/100, CTF 1/100 and the recipients 9/20 each, about [13107, 1456,
  65535, 65535].
- With the CTF channel empty and no fleet it is pool 1/10 and the recipients 9/20 each, about [14563, 65535,
  65535], the same as before `E_c` without a fleet.

Every entry stays under the 32768 cap, so the cap leaves each row unchanged. The treasury policy (μ = 1/10, cap
32768) is unchanged.

**Magnitudes at epoch 4's scale.** In epoch 4 the providers' share funded the pool with 1,195.84 α, all of
`μ`, since no fleet was weighted then. At that scale CTF gets about 119.58 α per epoch, with or without a
weighted fleet. With one, the pool gets about 478.34 α and the head about 597.92 α. Without one, the pool gets
about 1,076.26 α. A slot is worth about 0.048 α. A country with no miners grows its two pots by about 0.48 α
per epoch, roughly 25 α a year.

**θ.** From `E_c` the three shares replace §8.5's θ (3/10 in policy v1). The nominal head share rises from
3/10 to 5/10 and the nominal pool share falls from 7/10 to 4/10. While a fleet is weighted, these are the
shares that pool and head get. Without one, the head's share goes to the pool. The change also makes §8.5's
hard constraint easier to meet: the lowest‑paid top miner should earn at least as much as the highest‑paid
pool provider.

### 2.2 Across operators

```
ctf[n]  =  s_ctf · μ · ŵ_n          ŵ_n = pool_v[n] / Σ_m pool_v[m], the validator's own pool weights (§8.1, §10)
```

A NO's CTF pool takes the same fraction of the CTF channel that its provider pool takes of the pool channel.
No CTF‑specific measurement is needed:

- A validator that masks NO `n` (self‑mask) masks both of its UIDs.
- A pool that the deposit audit zero‑weights zeroes its CTF pool too.
- With one operator, the whole channel goes to UR's CTF pool.

### 2.3 Validators: support it or not, never probe it

- **No probing.** No validator measures, samples or probes a CTF miner. CTF has no quality term and no REACH
  message.
- **One decision.** Each validator decides whether to weight the CTF pools. The release has a setting
  (`ctf: support | off`), and its sample configuration sets `support`. An absent setting is `support`, so a
  validator that upgrades supports CTF unless it sets `off`, and the owner's signed configuration needs no
  change. A validator set to `off` treats the CTF channel as empty (rule 3) and audits no CTF pool. The
  setting, like any configured amendment line (`amendment_fallback`, §2.4), is part of each decision's
  configuration, so replay reaches the same row.
- **Yuma decides what is paid.** Each CTF UID's incentive is the κ‑stake‑weighted median of the validators'
  weights for it. A CTF pool is paid only while validators holding more than half of the active stake
  support it.
  - Validators that support CTF while consensus does not have their CTF weight clipped.
  - Validators that do not support it while consensus does are clipped where they overweight the pool or
    head.
  - Either way the gap is about 1/100 of the row, so the vtrust cost is small.
  - The owner's validator holds the stake majority today, so CTF is paid.
- **Resolving the UID.** vault2's own `pools(ctf(n))` record, read at the finalized head, decides NO `n`'s CTF
  pool. `STSettlement2.ctfSettlementAt(n, epoch)` at the decision block must name exactly that pool (vault,
  hotkey and first epoch), or the pass stops, as for the provider pool (§10). A CTF pool that is not
  registered, whose first epoch is later, or whose hotkey holds no UID (pruned) leaves the channel empty for
  that NO.
- **The entry decides when.** The validator reads the signed amendment entry (§2.4) from
  `https://ur.xyz/amendments.yml` at most every five minutes and keeps the last file it verified. From the
  entry's `E_c` the three shares replace θ, and it reads the CTF contracts only while the entry is in force
  and it supports CTF. Until it has verified the file once, it steers by θ, as with no price sheet, and its
  CTF audit decides nothing.
- **The audit is separate.** vault2 finalizes a CTF root only with auditor approval, and at launch the auditor
  key is the validator's. That audit recomputes the draw and the arithmetic from public objects and chain
  state (§8), with each drawn epoch's pulse from a drand relay (`--drand_url`, by default
  `https://api.drand.sh`) and the draw secret the root publishes. It is the same kind of check the validator
  runs on the extender census, not a measurement.

### 2.4 How the split is fixed: a signed amendment entry

The split does **not** move by a successor protocol policy. The server resolves each epoch's payout consents
in a domain that includes that epoch's policy hash. It also refuses an epoch whose policy hash differs from
its configuration (`server/controller/provider_wallet_epoch.go`), and the contracts and configs bind the
same hash. A successor policy would leave every existing payout consent outside the new epochs' domain.

So `E_c`, the shares and the CTF parameters are fixed by a signed amendment entry, published beside the price
sheet with its pinned key. This is the mechanism §8.6.7 introduced for `E_x`, and its readers in the server,
the validator and `snclaim` are extended to read it. Capture the flag starts under version 3, for example:

```
UR settlement amendment v3: chain 964, sn 25, no 1, from epoch 12, capture the flag, ctf pool 4294967297, carry 0x<carry contract>, shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census mixed with operator secret committed in census, award cap 5 alpha
```

The owner signs it before `E_c` starts, because the signing tool refuses an entry for an epoch that has
already started. Version 2, the line first designed, draws by drand alone with no award cap. It was never
signed, and the signing tool no longer signs it (§12.1, item 34); readers still read it:

```
UR settlement amendment v2: chain 964, sn 25, no 1, from epoch 8, capture the flag, ctf pool 4294967297, carry 0x<carry contract>, shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census
```

The entry is a line of `amendments.yml`, beside `price.yml`, published at `https://ur.xyz/amendments.yml` and
signed over its text with the price sheet's pinned key (§8 names the key and the format). The `amendment` package reads it, and `cli/amendment`
signs it (`mainnet/SETTLEMENT-AMENDMENTS.md`). Only the chain, sn, operator, first epoch, carry and, in
version 3, the award cap vary: the carry must be in EIP‑55 checksum form, the ctf pool must be `2^32 + no`,
and the cap is whole α or `no award cap`.

- **Who reads it.** The server's CTF driver, the validator and `snclaim v2 check` read the file and verify it
  against the pinned key. ur.xyz publishes sn's file byte for byte (web `scripts/sync-amendments.mjs`, with a
  gate in the site's build).
- **Configured lines.** A configured line (st.yml's `ctf.amendment_lines`, the validator's
  `amendment_fallback`) stands in only for a kind with no signed entry in force. It never stands in for a file
  that cannot be read. `snclaim` trusts signed entries only.
- **Until ur.xyz serves the file,** a reader with the pinned key finds the terms unknown. The server's live
  steps wait, the validator steers by θ (§2.3), and `snclaim v2 check` cannot audit a CTF root.

## 3. The CTF pool

### 3.1 On chain

**Pool id.** NO `n`'s CTF pool is the vault2 pool `ctf(n) = 2^32 + n`, so UR's is **4,294,967,297**.

- The id sits above every v1 operator id and below 2^53, so JavaScript clients keep it exact.
- vault2 needs only `noId < 2^64`.
- vault2 itself does not change.

**`STSettlement2Ctf`.** The owner‑upgradeable `STSettlement2` gains an upgrade, built on the implementation
then live (phase C's when its upgrade has run). Its storage is appended after that implementation's slots and
pinned in `evm/layout/`: slots 0 to 50 stay phase C's, and the census mapping is slot 51
(`evm/layout/STSettlement2Ctf.json`). It restates phase A's `registerOperatorPool` and `commitDistribution`
rather than inheriting them, since they are not virtual and phase C's creation code is fixed by its CREATE2
address.

*Update, 2026‑12‑21.* Since 2026‑12‑19 the proxy runs the operator top‑up implementation, `STSettlement2TopUp`
(phase C plus `topUp` and `topUpTarget`), and `STSettlement2Ctf` would drop `topUp`. The upgrade therefore ships as
`STSettlement2CtfTopUp` (`evm/src/STSettlement2CtfTopUp.sol`): `STSettlement2Ctf` inherited unchanged, plus `topUp`
and `topUpTarget` as the top‑up implementation has them, except that both refuse a CTF pool's id
(`NoIdOutOfRange`). It declares no storage, so its layout is `STSettlement2Ctf`'s: the live slots 0 to 50 and the
census at slot 51 (`evm/layout/STSettlement2CtfTopUp.json`). Where this document names `STSettlement2Ctf` as the
upgrade's implementation, read `STSettlement2CtfTopUp`; `sn/CTF-SUMMARY.md` has the change, its tests and the
upgrade's steps.

| Function | Caller | Behaviour |
| --- | --- | --- |
| `registerCtfPool(n, maxBurn, firstEpoch)` | O, payable | Requires v1 operator `n` active, `n < 2^32`, `n`'s v2 pool registered and `firstEpoch > currentEpoch()`, and applies the same cadence check as `registerOperatorPool`. Derives the pool hotkey (below), refusing a zero parent hash (`BlockHashUnavailable`), calls `vault.registerPool(ctf(n), hotkey, …)`, refunds the burn surplus to its caller, the timelock on mainnet, and returns the UID. |
| `registerOperatorPool(n, …)` | O, payable | Unchanged, except that it now refuses `n ≥ 2^32` (`NoIdOutOfRange`), so no provider pool can take a CTF id. |
| `commitDistribution(e, poolId, …)` | R | For a CTF pool id the root signer is `operatorAt(poolId − 2^32, e).rootSigner`. Everything else is unchanged. |
| `commitCtfCensus(e, n, censusHash)` | R, not paused | The root signer of `operatorAt(n, e)`, at a block in `[end(e), end(e) + rootCommitWindowBlocks/2]` (on mainnet 600 blocks, and 7,200 from epoch 12; else `InvalidWindow`). Requires `n`'s CTF pool registered with `e ≥ firstEpoch` and a nonzero hash (`InvalidCensusHash`). Write‑once per `(n, e)` (`CensusAlreadyCommitted`). Records the hash and block, and emits `CtfCensusCommitted(n, e, censusHash, block)`. While the v1 coordinator is paused it reverts `SettlementPaused`, as pause stops settlement, and the window does not wait: a pause across it means no census for `e`, so no draw (§4.7). |
| `ctfCensus(n, e)` | view | `(censusHash, block)`, zero when none was committed. |
| `ctfSettlementAt(n, epoch)` | view | `(vault, hotkey, firstEpoch)` when `n`'s CTF pool is registered and `epoch ≥ firstEpoch`, otherwise zeros. |
| `ctfPoolId(n)` | pure | `2^32 + n`; it refuses `n ≥ 2^32` (`NoIdOutOfRange`). |
| `closeOperatorEpoch`, `approveDistribution`, `finalizeDistribution` | as today | They already take vault2 pool ids, so they serve the CTF pool unchanged. |

**Governance.** The upgrade and the registration go through the `TimelockController` (72 h) as one
operation: `upgradeToAndCall`, with `registerCtfPool` as its call and the burn ceiling `maxBurn`,
`maxBurn × 10^9` wei, as its value (`mainnet/BOOTSTRAP-CONTRACTS.md`, "Capture the flag upgrade"). As two
operations they would take 144 h, because review refuses to schedule a call that would revert at the head, and
`registerCtfPool` does not exist until the upgrade has run.

- **Funding.** Anyone first sends the timelock at least the value. It pays the call's value from its own
  balance, so the execute transaction carries no value and any key sends it.
- **The refund stays in the timelock.** vault2's refund of the burn surplus returns to the timelock, the
  caller, and moving it out takes another 72‑hour operation. `maxBurn`'s headroom over the live burn is sized
  with that in mind.
- **Review.** `sn-mainnet upgrade-settlement2 review` builds and preflights the schedule and the execute from
  the CTF artifact. It neither signs nor sends. It refuses, among other things, a proxy not on phase C, a CTF
  pool already held, a first epoch that has started, a timelock holding less than the value, and a schedule
  that would be ready only after the first epoch's estimated start at 12 s a block.

**The pool hotkey is derived at execution,** as
`keccak256(abi.encode(proxy, ctf(n), block.number, blockhash(block.number − 1)))`:

- A hotkey named in the scheduled call would be public for the timelock's 72 h. Whoever registered it on SN25
  first would own it, and vault2's registration would then fail, costing another 72 h.
- A derived hotkey is known once its parent block is sealed, about 12 s before the executing block. A failed
  execution changes nothing and leaves the operation ready, so it can run again in a later block, under
  another hotkey.
- **Those seconds are a window.** Anyone who sees the execute transaction pending can take the hotkey first
  inside the executing block: for a fee through the neuron precompile's `tryAssociateHotkey(bytes32)`, or for a
  burn through a registration on any subnet. vault2's registration then fails and the execute reverts. A
  griefer could repeat this block after block until the first epoch starts, which would move the start. The
  execution plan accounts for it (§11.2): the operation is ready days early, the execute is retried with a
  bounded gas limit, and a fallback operation for the next epoch is scheduled beside it.
- Without the parent's hash the hotkey would be known for every block in advance, so `registerCtfPool`
  refuses a zero `blockhash(block.number − 1)` (`BlockHashUnavailable`), and rehearsal R-9 qualifies
  `BLOCKHASH` on the runtime.
- Nothing signs with a pool hotkey. vault2, its coldkey, makes every call for it: the registration, the
  captures and any re‑registration.

**UID.** Registration burns one UID. The pool is registered one to two days before `E_c`, as the v2 pool
was, so that it earns weight before its immunity ends. §14's budget gains one UID per NO. Anyone can
re‑register a pruned CTF pool hotkey with `registerPoolUid`.

**Why not a second v1 operator?** Registering the CTF pool as v1 operator 2 would need no upgrade. But it
would cost two UID burns (a v1 pool UID and the v2 one), a deposit hotkey and two signers for something that
is not an operator. Its consents would also belong to another NO's domain (§3.2), and the census commitment
would still need a home.

### 3.2 Same registration

A winner is paid to the coldkey that the provider rows' wallet selection gives its client. That is the
client's own consent, else its network's, else a hotkey delegation (§8.2, E4), from the signed provider roster
when one is configured. A client outside that roster, such as one that only runs an extender, then has no
wallet, as in the provider rows. Payout consents name the NO (`ClientKeyHistoryDomain.NoID`), not a vault2
pool. So one consent covers both of NO `n`'s pools, and no miner signs anything new. The same coldkey then
holds one account in each pool and makes one claim per pool, or one batched claim for both (§10).

### 3.3 Settlement

The CTF pool follows the v2 lifecycle (`VERSION2-FINAL.md` §5):

- **Close.** Anyone may close it within the root window (14,400 blocks of the epoch's end from epoch 12, 1,200
  before), and the server does so with the
  provider pool.
- **Commit.** The NO's root signer commits the root.
- **Approve.** The auditors approve it before the next epoch ends.
- **Finalize.** Anyone finalizes it once the 14,400‑block window has passed with no open demand.
- **Challenges and demands** protect every account exactly as in the provider pool.
- **Claims** are cumulative and permissionless. They always pay the leaf's coldkey and never expire.

## 4. Slots, the draw and the carry

### 4.1 Countries and slots

- **The country list.** `L` is the 249 codes of `server/model/iso_country_names.go`, every ISO 3166‑1
  alpha‑2 code (owner decision). Codes are lowercase, as the server stores them, and the site shows them
  uppercase.
  - Kosovo (XK) is not an ISO 3166‑1 code, so it is not in `L`.
  - The seven territories without a permanent population (AQ, BV, GS, HM, IO, TF, UM) are in `L`. Their
    pots grow every epoch and will probably never be paid (§7).
- **Slots.** `S = 10 · |L| = 2,490`. A slot is `(country, role, rank)`, where role is provider or extender and
  rank runs 1–5.
- **Slot order.** Slots are ordered by country code, then provider before extender, then rank. This order
  decides who gets the remainder rao (§4.5).

### 4.2 Eligibility: the operator's nomination

The NO nominates from its own data. It is operator‑attested, like the provider population and the extender
census (§8.6.4). Eligibility needs the miner online, passing the operator's checks and in one country for at
least half of the epoch, and active at its end (owner decision).

**Presence.** The server samples every provider and extender of NO `n` each quarter hour, 672 times an
epoch. A sample records whether the miner is present (P1 or X1, below) and its country.

- **When.** Sample `i` of an epoch of `T` blocks that starts at block `s` covers the blocks
  `[s + ⌈iT/672⌉, s + ⌈(i+1)T/672⌉)`, 75 blocks on mainnet. It is taken in the second half of that span,
  timed from the finalized head plus the time since, so a stall in finality does not stop sampling.
- **Providers** come from the score export's Online set (`ClientScore.Online`), which the export publishes
  for the sampler and which counts only while it is at most 20 minutes old.
- **Extenders** come from their records: active and unrevoked, with an address whose challenge passed
  within the sample's own quarter hour. The extender challenge (every 5 minutes, six failures in a row
  deactivate an address) keeps only current state, so the sampler is its first history.
- **The threshold** is half of the epoch's samples that are not excused, rounded up:
  `⌈(672 − excused) / 2⌉`. The operator excuses the samples of a platform‑wide outage it declares
  (`bringyourctl st ctf-outage`, at most a day each), and samples that cover no block are excused too. The
  excused samples are listed with the census.
- **A missed sample is not excused by itself,** since a sampler started late would then lower the bar. The
  server alerts during the epoch (`ctf_presence_gap`), so the operator can declare an outage before the
  census.
- **Members.** Every miner that the epoch's samples found in a role is a member of that role's census, and
  every rule below is evaluated for it. A member that passes them all is a candidate. One that fails any is
  counted under the lowest‑numbered reason it fails (§4.3).

**Providers.** A provider client `x` of NO `n` is a candidate in country `c` for epoch `k` when:

- **(P1) Online and passing at `end(k)`.** At the census it is an active, top‑level, connected provider
  with a Public provide key and a valid location (`network_client_location_reliability.valid`). It also
  passes the operator's provider eligibility: it is in the score export's Online set (`ClientScore.Online`),
  at most 20 minutes old, which applies the reliability minimums, risk, quarantine, zero‑carry and probe rules
  of `decideProviderEgress`.
- **(P2) Present in `c` for half the epoch.** At least half of the epoch's non‑excused samples found it as P1
  requires, with `c` as its published country.
- **(P3) Its country is `c` at `end(k)`.** That is its published country: the derived location from
  co‑signed pings, else the operator's egress probe, else GeoLite2.
- **(P4) Distinct (E3).** One candidate per IPv4 address or IPv6 /64 per role, using the keyed address
  hashes of the verify index: the lowest client id among the members that pass every other rule.
- **(P5) Payable (E4).** It has a payout coldkey under the wallet selection (§3.2), and no active fleet
  binding at either boundary. A head client earns in one tier only.
- **(P6) Independent (E5).** It is not on one of `n`'s own networks: the operator's durable fleet
  (extender.yml's `directory.durable_network_ids`), the networks that host canary extenders, or any network
  `n` declares it controls (ctf.yml's `census.own_network_ids`). The directory tier is no part of the
  test: a volunteer's extender that the operator signs into the gated tier (`connect/EXTENDER.md` R1,
  owner 2026‑12‑12) is independent.
- **Its unit** is the egress prefix that the verify head model pins for it in epoch `k`: its IPv4 /29 first,
  else its IPv6 /48 (`server/model/verify_head_model.go`), as §8.4 keys it; the census publishes it as a label
  (§7, Privacy). The sampler pins it in the verify window `e<k>` where nothing has yet, as the SN Top board
  does. A provider the model never pins, such as one that shares its IPv4 address, takes the /29 of its live
  IPv4 address, else the /48 of its IPv6 address, unpinned, so P4 still keeps the lowest client id behind the
  address.

**Extenders.** An extender record `x` of NO `n` is a candidate in country `c` for epoch `k` when:

- **(X1) Active at `end(k)`.** E1 of §8.6.2 holds: the record, signed by `n`'s root key, is active and
  unrevoked, and at least one of its addresses is active. A provider client with several records is judged
  by its active record with the lowest extender id, else by its lowest record.
- **(X2) Present in `c` for half the epoch.** At least half of the non‑excused samples found it active with
  an address whose challenge passed within the sample's quarter hour, and with `c` as its country.
- **(X3) Its country is `c` at `end(k)`, and it did not move.** That is the record's country: the derived
  location's when it has one, else the activation's GeoLite2 country. The record's activations in epoch `k`
  were all in one country, and, for a record without a derived location, in `c`.
  - A derived location comes from co‑signed pings, not GeoLite2, so it is not compared with the activations.
    An extender activates at least daily, so a change of country between its activations is the move this
    rule catches.
  - The first draft required every activation in `c`. Since activations carry GeoLite2's country, that would
    have excluded every extender whose derived country GeoLite2 places elsewhere.
- **(X4–X6)** E3, E4 and E5 of §8.6.2: distinct by provider client and address, payable with no fleet
  binding, and independent: not on `n`'s own networks (P6), and not published only on its own canary
  channel. A volunteer's extender in the gated tier competes as an open one does; only the durable fleet
  is `n`'s own.
- **Its unit** is the /29 of its active IPv4 address, else the /48 of its active IPv6 address, as §8.6.2 has
  it; the census publishes it as a label (§7, Privacy).

**Units are tickets.** All candidates in one unit are equivalent: the unit holds one ticket per role, whatever
its size. A unit enters one country's draw for each role, the country of the lowest client id among its
candidates left in the draw (fleet‑bound ones are dropped first, §4.4); the other members follow it there.
The census keeps each candidate's own country (§4.3), and the draw, not the census, places the unit. So
members of one unit may list different countries, and the auditor can check the rule from the census (`ctf`
package). A client is a candidate in at most one country per role. It may be a candidate in both roles and
win both: every miner can be both a provider and an extender (§8.6 decision 9).

### 4.3 The census and its commitment

As soon as epoch `k`'s end boundary is final (its payout authority answers), the server builds epoch `k`'s
**census**, reading the end boundary's state as it then stands, as it does for the users count. It builds it
only within 50 minutes of the end. Past that the boundary's state can no longer be read, so the server builds
none and alerts (`ctf_census_build`), and every slot of `k` carries (§4.7). The 50 minutes leave the driver
more than half of the commitment window. The census is one row per candidate, with the candidate's own country
at `end(k)`, sorted by role, country, unit and client id:

```
census row (52 bytes):  role (1: 1 provider, 2 extender) ‖ country (2, ASCII) ‖ unit (32) ‖ unit family (1: 4 or 6) ‖ client_id (16)
census header (JSON):   {"schema":"urnetwork-ctf-census-v1","no_id":N,"pool_id":P,"epoch":K,"countries":"sha256:…",
                         "rows":["sha256:…",…],"candidates":C,"excused_samples":[…],"excluded":"sha256:…"}
version 3 (JSON):       {"schema":"urnetwork-ctf-census-v2", …the v1 fields…, "excluded":"sha256:…","secret":"sha256:…"}
```

- **Integers** in every row of this document are unsigned and big‑endian.
- **Rows** are in chunks of 131,072 rows. Every chunk but the last is full, and none is empty: a census without
  candidates has `"rows":[]`.
- **`countries`** names the country list object: the 249 codes of `L` in ascending order, lowercase, two ASCII
  bytes each, joined with nothing between them, `adae…zw`, 498 bytes. Its reference is
  `sha256:1dc01d610882808f4f3c56e8025d6fdac9d2b1cb8ca12c0458f4a367d2a17986`.
- **`excused_samples`** lists the numbers of the excused samples, each from 0 to 671, ascending, none twice.
- **`secret`**, under a version 3 entry, names the operator's 32-byte draw secret for the epoch, which the
  server derives from st.yml's `ctf.draw_secret_key` and nobody else can compute. The census objects published
  before the commitment do not include the secret; the root that covers `k` publishes it (§4.4).
- **`excluded`** names an object of counts by country at `end(k)` (`zz` for none), role and reason. Each member
  the census left out is counted once, under the lowest‑numbered reason that excludes it: 1 revoked or
  inactive, 2 not online at the end, 3 not Public, 4 no valid location (a member with no unit counts here),
  5 own network, 6 head‑bound, 7 no wallet, 8 duplicate address, 9 country changed, 10 too little presence.
  Reasons 9 and 10 are therefore the near misses (§9.1). It holds counts only, in 8‑byte rows:
  `country (2, ASCII) ‖ role (1) ‖ reason (1) ‖ count (4)`.
- **No coldkeys and no addresses** are in the census.
- **The commitment.** Within half the root window of `end(k)` (600 blocks, and 7,200 from epoch 12)
  the root signer commits `censusHash = sha256(census header)` with `commitCtfCensus(k, n, censusHash)` at some block `B_k`. The commitment is write‑once, so the
  candidates, and under version 3 the draw secret, are fixed on chain before any randomness for the draw
  exists. The server's driver commits it as
  soon as the census is published. It alerts once a quarter of the window has passed (`ctf_census_late`), and
  when the window passes with none (`ctf_census_missed`: no draw for `k`, §4.7).
- **Canonical, or no draw.** A committed census that is not canonical gives no draw for `k`, exactly as an
  uncommitted one does (§4.7, §8 check 1). The server publishes every census object to the ledger object
  store before it commits the hash, publishing them again just before the commitment, and keeps them: a
  committed census whose objects are lost can never be verified, and the roots that cover its epoch stall.

**What canonical means.** A census is canonical exactly when all of this holds:

- **Header.** It is canonical JSON (`VERSION2-FINAL.md` §6.5) with the keys above, in that order, no other key
  and no `null`, at most 256 KiB. The schema is the one its epoch's entry draws: `urnetwork-ctf-census-v2`, with
  `secret`, under version 3, else `urnetwork-ctf-census-v1`, without it. `no_id` and `epoch` are those the census
  was committed for, `no_id` is below 2^32, and `pool_id` is `2^32 + no_id`. `countries` is the reference above,
  `candidates` is the number of rows, and `excused_samples` is as above.
- **Chunks.** They are whole rows, and full or last, as above.
- **Each row.** The role is 1 or 2, the country is in `L`, the family is 4 or 6, and neither the unit nor the
  client id is all zero.
- **Order.** The rows ascend strictly by role, country, unit and client id, each compared as bytes.
- **One client.** It is in at most one row per role, whatever the country or unit. It may be in both roles.
- **One unit.** All its rows, of both roles, have the same family. They may list different countries (§4.2).
- **Exclusions.** The rows are whole. The country is in `L` or `zz`, the role is 1 or 2, the reason is 1 to 10
  and the count is at least 1. The rows ascend strictly by country, role and reason, so there are at most 5,000.
- **Secret.** Under version 3 it is exactly 32 bytes.

One violation is enough: `k` then has no draw, everything carries, and the root that covers `k` stays valid. A
root that draws from such a census is refused.

**Missing is something else.** An object that cannot be had, or whose bytes do not match its reference, says
nothing about the census: `k` can be neither drawn nor treated as undrawn until the object is there. This holds
even when an object at hand already breaks a rule, and `candidates` is compared only once every chunk is there.

- **Two cases do not have to wait,** because the rest cannot change the result: a header that is not canonical, and
  an object that matches its reference but is longer than a canonical one can be.
- **The secret** is needed only once everything else is canonical.
- **Two objects are never missing.** The country list's bytes are given above, so only the reference to it is
  checked. And the object without any bytes, `sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`,
  needs no copy: it is the exclusions of a census that left nobody out.

### 4.4 The draw

```
ρ_k        = the first drand quicknet round whose time is ≥ ts(B_k) + 60 s     time(r) = 1692803367 + 3·(r − 1)
rand_k     = that round's randomness: sha256 of its BLS signature, verified against quicknet's public key
σ_k        = keccak256("urnetwork/ctf-draw/v1" ‖ chain_id:u64 ‖ netuid:u16 ‖ pool_id:u64 ‖ k:u64 ‖ censusHash ‖ rand_k)
             under version 3: keccak256("urnetwork/ctf-draw/v2" ‖ … ‖ censusHash ‖ rand_k ‖ secret_k), secret_k the
             census's draw secret, which the root publishes
ticket(u)  = keccak256(σ_k ‖ role:u8 ‖ country:2 ‖ unit:32)                     one per unit, per role and country
winners    = the min(5, |U_{c,r}|) units with the smallest tickets, ranked 1… by ticket ascending
member     = in each winning unit, the candidate with the smallest keccak256(σ_k ‖ role:u8 ‖ unit:32 ‖ client_id:16)
```

- **The bytes of the seed and the tickets.** The text in quotes is its ASCII bytes, with no length and no end
  mark. `u8`, `u16` and `u64` are unsigned integers of 1, 2 and 8 bytes, big‑endian. On mainnet `chain_id` is 964
  and `netuid` is 25. Hashes, the randomness, the secret, units and client ids are their raw bytes, and a country is
  its two lowercase ASCII bytes. In a ticket it is the country whose draw the unit enters (§4.2). Tickets compare
  as bytes. Equal tickets would go to the lower unit, and equal member hashes to the lower client id.
- **The round.** `ts(B_k)` is the EVM timestamp of the commitment's block, in seconds. The round's chain is drand
  quicknet, scheme `bls-unchained-g1-rfc9380`:

  ```
  chain hash   52db9ba70e0cc0f6eaf7803dd07447a1f5477735fd3f661792ba94600c84e971
  group hash   f477d5c89f21a17c863a7f937c6a6d15859414d2be09cd448d4279af331c5d3e
  public key   83cf0f2896adee7eb8b5f01fcad3912212c437e0073e911fb90022d3e760183c8c4b450b6a0a6c3ac6a5776a2d1064510d1fec758c921cc22b0e17e63aaf4bcb5ed66304de9cf809bd274ca73bab4af5a6e9c76a4bc09e76eae8991ef5ece45a
               (96 bytes: a compressed point of BLS12‑381's G2)
  signature    48 bytes: a compressed point of G1
  message      sha256(round:u64), hashed to G1 with the tag BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_
  ```

  - **The chain hash follows from the other values:** it is `sha256(3:u32 ‖ 1692803367:u64 ‖ public key ‖ group hash
    ‖ "quicknet")`, with the period in seconds, the time of round 1 and the chain's name.
  - **Where a round is served:** `https://api.drand.sh/<chain hash>/public/<round>`, as JSON with `round`, `signature`
    and `randomness`, the last two in lowercase hex without `0x`. Without the chain hash in the path, drand answers
    for another chain. The answer counts only when it names the round asked for and its signature verifies.
    `https://api.drand.sh/<chain hash>/info` serves the key.
- **Fleet‑bound candidates are left out first.** Before the draw, every candidate with an active fleet
  binding at either boundary (P5, X5) is left out, from the chain's bindings, which the builder, the
  validator and `snclaim` read alike: the v1 coordinator's `FleetBound` events, then `bindingAt` at the
  epoch's two boundaries. `U_{c,r}` is the units left in country `c` and role `r`. So no root is refused
  because its census lists a bound candidate: the draw never picks one (§8 check 3). Refusing roots for it
  instead would leave the epoch unbuildable, since a committed census cannot be rebuilt. The census already
  excludes head‑bound clients (reason 6), so the filter drops only a binding that appeared between the
  census and the build, or a census that broke P5.
- **The randomness source.** The server's driver reads the pulse from drand's HTTP relays (st.yml's
  `ctf.drand_urls`, four by default), and the validator and `snclaim` from one relay each (`--drand_url`, by
  default `https://api.drand.sh`). A pulse verifies against quicknet's key whatever its source, so no relay
  is trusted. Reading it from the chain's Drand pallet is a later option. `sn/crv4` carries quicknet's
  constants.
- **What the draw guarantees.** Taking the smallest tickets draws a uniformly random set of up to five
  units, and the member hash picks a uniform member within each.
- **Nobody can steer it.** The operator fixed the candidates at `B_k`, at least a minute before `ρ_k`
  existed. Block producers cannot bias drand. A second commitment is refused.
- **It does not rest on drand alone (version 3).** The seed also takes the operator's draw secret, which the
  census commits before the round exists and the root reveals. Without the secret nobody can predict or steer
  the draw, even someone who could compute drand's rounds early; and the operator, which holds the secret,
  committed it before the round existed. A later block hash of a proof‑of‑work chain would also cover an
  operator that could compute drand's rounds; the owner chose to add it before a second network operator is
  admitted (§12.1, item 33). `CAPTURETHEFLAG-DRAW-MIX.md` gives the reasoning.
- **Withholding gains nothing.** An operator that withholds its commitment gets no draw, and everything
  carries forward (§4.7).

### 4.5 Amounts

A root's walk starts owing `X = O_p`, the pots and pending awards after the root it builds on (0 for the
pool's first root). Then, for each covered epoch `k` of the root, in order:

```
f_k      = fundedThrough[k] − fundedThrough[k−1]                     the CTF pool's funding, read from vault2
raw_k    = recycledFor[k] + returns rolled from uncaptured epochs     a deferred epoch (f_k = 0) rolls its raw to the next (§4.6)
R_k      = min(raw_k, X)                                              returned; stake beyond what is owed is a donation, fresh
M_k      = R_k + 8 ≥ X                                                matured: the carry is back, within two cycles' rounding
credit_k = X if M_k;  R_k + 8 if 0 < R_k;  else 0                     then X ← X − credit_k: a return writes off up to 8 rao
F_k      = f_k − credit_k, or 0 if credit_k > f_k                     the fresh amount; a shortfall credit_k − f_k comes from the
                                                                      pots, the largest first (ties to pot order), then pending awards
a_{k,s}  = floor(F_k / S) + (1 if s < F_k mod S, else 0)              slot s's amount in slot order; Σ_s a_{k,s} = F_k

for each country c and role r, with pot P = P_{c,r} and W = min(5, |U_{c,r}|) winners:
  q        = floor(P / 5)                                              a fifth of the pot
  winner of rank i ≤ W   gets  a_{k,(c,r,i)}  now, and  q  (plus 1 rao if W = 5 and i ≤ P mod 5)
                                now if M_k, else as a pending award to its coldkey
  P_{c,r} ← P − W·q − (W = 5 ? P mod 5 : 0) + Σ_{i=W+1..5} a_{k,(c,r,i)}     what is not won carries
pending awards           all paid in the first matured epoch, with or without a draw: in full, unless a shortfall
                         finds every pot empty
O_k      = Σ pots + Σ pending awards                                  what the CTF pool owes after k
```

- **`X` within a root.** `O_p` starts the root's first covered epoch. Each later epoch starts with what the one
  before it left, `X − credit_k`. The pots and pending awards that the root itself makes are not in it: that alpha
  has not left the pool yet.
- **`raw_k` is the complete amount.** `recycledFor[k]`, as the carry contract returns it, is only `k`'s own part.
  An epoch with `f_k = 0` captures nothing: its `raw_k` is 0, and what the contract recorded for it, with all that
  rolled into it, joins the next covered epoch that has funding. A root whose last epoch would have to roll a
  return on is refused.
- **A shortfall** is taken before the slots and shares of `k` are computed. The largest pot gives until it is
  empty, then the next largest. Of two equal pots, the earlier in pot order gives first: pot order is by country
  code, then provider before extender. Once every pot is empty the pending awards give, in the order of their rows
  (§5), each until it is empty. A pending award that reaches 0 is gone and has no row.
- **A pending award** exists only for a pot share above 0.
- **A fifth of the pot per winner** (owner decision). Each winner takes its own slot and a fifth of the pot
  carried into its country and role. Five winners empty the pot. Fewer leave the rest to carry, with the
  epoch's unfilled slots added.
  - A lone miner in an unclaimed country takes a fifth of what is left each epoch. It captures most of a pot
    only by staying: about 67% of it in five epochs, and 89% in ten.
  - Every newcomer who becomes eligible there takes its own fifth, so a pot never goes all at once to
    whoever arrives first.
  - A lone winner that stays settles where the pot holds twenty slot amounts, and it then takes five slot
    amounts per epoch.
- **The award cap (version 3).** An award is one win in one country and role: its slot amount and its pot share.
  It is at most the entry's cap, 5 α (§12.1, item 32): the slot amount first, then the pot share up to what is
  left. What the cap holds back of either stays in that pot and carries, as an unfilled slot does, so every rao is
  still allocated.
  - A client that wins as provider and as extender has two awards, each with its own cap.
  - A pending pot share counts toward the award it was won with, not toward one of the epoch that pays it. So one
    payout can be more than 5 α.
  - Version 2 has no cap.
- **Fresh amounts only.** Slot amounts come from fresh funding only. Returned carry pays obligations, never
  new slots.
- **Exactness.** All amounts are exact integers in rao. Rounding goes to the lowest slot positions and the
  best ranks, by the rule a contract already uses for its byte shares (`evenContractPayoutShare`).
- **The carry account.** At the end of the root's walk the carry account receives everything the walk did
  not pay. That is the pots and pending awards, less what the carry contract still owes back. So the root's
  total equals `fundedThrough[e]` and vault2's invariant holds (§4.6).
- **Where the walk departs from this design's first draft, and why.** The owner accepted these departures on
  2026‑11‑12 (§12.1, item 20). The `ctf` package implements the walk above (`ctf/doc.go`, "Amounts"). The
  first draft had `M_k = R_k ≥ X_k − 4 and f_k ≥ X_k` and `F_k = f_k − (M_k ? X_k : R_k)`, with `X_k` the
  carry account's cumulative less everything returned and written off. Where that broke, the package takes
  the closest correct rule:
  - **What is owed starts at the root built on's pots and pending awards.** That equals the first draft's
    `X_k`, and it needs no extra state.
  - **A shortfall comes from the largest pot.** The first draft's `M_k` also needed `f_k ≥ X_k`, and its
    `F_k` could be negative. With no fresh funding (validators not supporting CTF, §4.7), a single rao lost
    to rounding then left every later epoch unmatured, so pending awards never paid, and a capture a rao
    short of the return made `F_k` negative. A shortfall the funding cannot cover is now taken from the pots,
    the largest first: at most a few rao. Only once every pot is empty does it come from the pending awards,
    which are then paid that much short.
  - **The tolerance is 8 rao, two cycles' rounding, not 4.** With one cycle's rounding (§4.6) what rounding
    left owed could not clear: a partial return leaves the rounding of several cycles owed, a late root's
    return and the next one's can come back in one epoch, and whatever stays owed at a root's end is owed
    again by the next. At the bound of 4 rao a cycle it never shrank, and pending awards piled up for good. With
    8, and a partial return writing off as much, the rounding left owed shrinks by at least 4 rao with every
    single return and never grows with two.
  - A write‑off that comes back later counts as fresh. In every case the deltas sum to the funding.

### 4.6 The carry contract

vault2 requires each root's total to equal the pool's funding through its epoch (`commitPending`: `total ==
fundedThrough[e]`), so every captured rao sits in some account at every root. A pot that waits for a winner
therefore has to leave the CTF pool and come back. The **carry contract** does that with no custodian (owner
decision):

```
STCtfCarry                       immutable, ownerless, one per CTF pool; reads escrowHotkey, selfColdkey and the
                                 pool hotkey from vault2, which never changes them
constructor(vault2, poolId)      payable: created with at least seedMinimum() rao of TAO
    addStake(escrowHotkey, all its TAO);  residual = the gain                    // its own stake, never returned
    setColdkeyAutoStakeHotkey(netuid, poolHotkey)                                // pins the pool hotkey on its list
    setRejectStakingHotkeyGrowth(true);  setRejectLockedAlpha(true)              // no third party lengthens its list
recycle(rootIndex, account, proof)   anyone
    kept = min(residual, this coldkey's movable stake on the escrow hotkey)     // follows a residual the runtime lowered
    if an account is given: require account.coldkey == this contract's coldkey;
                            if vault2.claimed(poolId, account.index) < account.cumulative:   // not after anyone's claim
                                require kept > 0                                 // ResidualMissing: seed() first
                                vault2.claim(poolId, rootIndex, account, proof) // pays this coldkey on vault2's escrow hotkey
    amount = this coldkey's movable stake on the escrow hotkey − kept           // all above the residual, claimed by anyone
    moveStake(escrowHotkey → poolHotkey, amount)                                 // its own position
    transferStake(to vault2's coldkey, on poolHotkey, all of it)                 // vault2's position on the pool hotkey grows
    g = the growth of vault2's position, measured as vault2 measures its moves
    e = vault2.lastFundedEpoch(poolId) + 1;  recycledFor[e] += g;  emit Recycled(e, g)
seed()                               anyone, payable
    addStake(escrowHotkey, all its TAO, at least seedMinimum());  residual = kept + the gain
seedMinimum() = max(0.1 TAO, 10 × the runtime's nominator minimum)
no owner, no upgrade, no entry point but recycle and seed; beyond its residual it holds stake on the escrow and
pool hotkeys only until the next recycle
```

vault2's claims are anyone's and always pay the leaf's coldkey, so a third party's claim of the carry account
leaves stake on the carry's coldkey until the next recycle moves it. Third parties can send the carry's coldkey
stake only on hotkeys already on its list (below): the escrow hotkey and the pool hotkey, whose stake goes round
with the carry, and whatever a fill left before the creation, whose stake stays where it is.

**Why it keeps a residual** (owner decision, 2026‑11‑12: §12.1, item 18). vault2's claim pays the carry by a
transfer from another coldkey, and runtime 486 lets such a transfer add a hotkey to the destination's
staking‑hotkey list only while that list holds fewer than 128 entries (`TooManyStakingHotkeys`). A move of a
whole position leaves no dust, so a carry that returned everything would drop the escrow hotkey from its list
at every recycle. Anyone could then fill the list with about 128 small transfers, before the first claim,
since the address is known in advance, or between claims, and vault2's claim would be refused for good: slot
amounts would still pay, but the pots and pending awards would never return. The contract closes that:

- **The residual keeps the escrow hotkey on the list.** A transfer to a hotkey already on the list passes
  whatever the list's length, so vault2's claim always lands.
- **The pool hotkey stays on the list too.** The constructor makes the CTF pool hotkey the carry coldkey's
  auto‑stake destination on the subnet (`setColdkeyAutoStakeHotkey`), which keeps that hotkey on its list
  with no stake, for good: pruning never clears a destination, and a coldkey swap never overwrites one. So
  the carry's own move lands on a listed hotkey too, which passes whatever the list's length. That matters
  because the opt‑out below does not count hotkeys a coldkey *owns*: a coldkey swap into the carry can give it
  registered hotkeys, and the runtime adds their emission to its list with no cap. Past 256 entries a carry
  without the pin could no longer move onto the pool hotkey. A destination must hold a UID, which the pool
  hotkey does once the operation of §3.1 has registered it; the escrow hotkey does not, which is why it keeps
  a residual instead. Emission of any hotkey the carry is given on SN25 lands on the pool hotkey and goes
  round as a donation.
- **The opt‑out keeps the list short.** With `setRejectStakingHotkeyGrowth` set, the runtime refuses every
  other third‑party transfer that would add a hotkey, and every coldkey swap into the carry's coldkey that
  would bring a staking hotkey, so the list, and the gas of the carry's moves, stay small. It does not touch
  the carry's own operations. `setRejectLockedAlpha` keeps refusing conviction‑locked alpha, as every account
  does by default.
- **The carry stakes the seed itself.** Its constructor stakes the TAO it is created with by its own
  `addStake`, which only the 256 cap limits, so a fill of the list before creation, at most 128 entries,
  cannot stop it. A seed transferred by a third party could be refused like the claim, and seeding from the
  carry account's own stake would need a first claim that the fill can already block.
- **The residual is outside money.** It is never returned to the pool and never enters vault2,
  `recycledFor` or the ledger, so what the ledger counts as owed (§4.5) is unchanged. A residual the runtime
  lowers, by rounding or by root's sweep below, is followed down and never refilled from the pool's stake.
- **Only root's sweep can clear it.** The runtime clears a position on a hotkey its coldkey does not own when
  it is worth less than the nominator minimum, and only on its owner's own unstake or when root raises that
  minimum, which sweeps every account: it unstakes the position to the coldkey's TAO, or deletes it if that
  unstake fails. So a seed stakes at least `seedMinimum()`: ten times the runtime's nominator minimum, and at
  least 0.1 TAO. The creation seeds 1 TAO (§11.2). The sweep values the residual's alpha at the subnet's spot
  price, so that tenfold margin, fixed in TAO at the seed, shrinks as SN25's alpha price falls; `ctf-carry
  review` reports the residual's worth. If a sweep clears the residual anyway, `recycle` reverts
  `ResidualMissing` and the account stays claimable; anyone restores the residual with `seed()`, which stakes
  the TAO the sweep returned and any sent with it. A sweep that also caught carry not yet recycled would turn
  it into residual at that seed, and the ledger would then count it as never returned, so the server's driver
  recycles as soon as each root is final, which also moves on whatever someone else's claim left there.
- **Pruning changes nothing.** Moves and `addStake` need only the hotkey's owner, which pruning keeps, and the
  auto‑stake destination outlives a pruned UID. The escrow hotkey earns nothing and is pruned already; only
  vault2, which has no call for it, could register it again, so it could not be pinned like the pool hotkey.

- **Every epoch the carry cycles.** The root allocates the carry account its delta, the root finalizes about
  two days after the epoch ends, and the server's CTF driver calls `recycle`, signed by the root key that
  sends the pool's commits. The next close then captures the returned stake with the epoch's emission, and the
  ledger tells them apart by `recycledFor` (`R_k`, §4.5). Gas is one claim and two stake moves an epoch, paid
  by the root key.
- **Deferred epochs.** A recycle recorded for an epoch that is later deferred (a missed close) is captured
  by the next close, so the ledger rolls its `R` forward to that epoch.
- **Donations are fresh funding.** Stake anyone sends the carry on the escrow hotkey, or vault2 on the CTF pool
  hotkey, is counted as fresh funding: `R_k` never exceeds what is owed.
- **Rounding.** Each stake move may lose a rao to the runtime's rounding (§7.3 of `VERSION2-FINAL.md`), at
  most four per cycle: the claim, the two moves and the next capture. The residual adds none: the carry
  moves everything above it, so the claim's rao fragments go round with the carry. The ledger tolerates two
  cycles' rounding, 8 rao: a matured epoch writes off what is still owed, and a partial return writes off up
  to 8 rao, against the fresh amount (§4.5).
- **What it trusts.** It relies only on vault2 and the runtime, and it changes nothing in vault2, which pays
  the leaf's coldkey whoever calls.
- **Creating it.** Anyone creates it after the operation of §3.1, through the deterministic deployment proxy,
  with the seed as the call's value and a fresh random salt that nobody sees before the creation transaction.
  - First, a guardian coldkey that never swaps the hotkeys it holds makes the carry's coldkey a hotkey account
    (`try_associate_hotkey`). That reveals the coldkey, not the address. Every coldkey swap into it, and every
    reservation of it (below), is then refused (`NewColdKeyIsHotkey`), before and after the creation: no swap
    can fill its list to 256 so that the seed's `addStake` is refused, bring it locked alpha, or give it
    hotkeys. Whoever holds the hotkey account can release it, by a hotkey swap, in the same batch as a coldkey
    swap's announcement into it, and the association succeeds without effect when someone else holds it. So
    the guardian sends it through `MevShield.submit_encrypted`, which nobody sees pending, and review requires
    the guardian to hold it; if someone else took it, the carry is created under another salt.
  - The proxy's mapped account must hold TAO above its existential deposit. The EVM checks the proxy's
    spendable balance, which the runtime reports less that deposit, before CREATE2 passes the value on
    (`OutOfFund`), so a proxy holding only the forwarded seed cannot create the carry. Anyone sends it 501 rao
    or more once.
  - It is created while the pool hotkey holds its UID, within the registration's immunity window, since the
    auto‑stake destination needs one. A failed creation reveals the salt, so a retry takes a fresh one.
  - `sn-mainnet ctf-carry review` (`mainnet/BOOTSTRAP-CONTRACTS.md`, "Capture the flag carry") pins the
    artifact, derives the CREATE2 address, requires each of these, vault2's coldkey among the guardian's
    hotkey accounts too, and preflights the creation; once the carry exists it checks the code, the residual,
    the auto‑stake destination, the opt‑outs and both hotkey accounts. The amendment entry names the address
    after the creation.
  - A fill of the list before the creation is at most 128 entries. Anyone who sees the guardian's association
    knows the coldkey and can send it stake from then on, and anyone who sees the creation can in its block.
    The creation goes through, and the entries only add gas to the carry's moves, about 8,750 an entry on
    runtime 478 and later, so review reports them and does not refuse them.
- **Coldkey‑swap reservations, and the hotkey accounts that refuse them.** For 0.1 TAO anyone can announce a
  coldkey swap that names a coldkey as its destination. While the reservation lasts, up to six days and
  renewable for another 0.1 TAO, the runtime refuses every transfer into that coldkey from another one: for
  the carry's coldkey, vault2's claim; for vault2's, the carry's return. Only the reserved account can release
  it, and on runtime 486 no precompile lets a contract do that. But the runtime refuses to reserve, or swap
  into, a coldkey that is a hotkey account. So the guardian makes vault2's coldkey a hotkey account now,
  before anyone reserves it and well before the operation of §3.1, and the carry's before its creation
  (§11.2). Without them a reservation would delay the carry, taking nothing: the account stays claimable,
  the epochs are not matured, and pot shares wait as pending awards (§4.7). With vault2's, no coldkey swap
  can fill vault2's own list either (below).
- **vault2's own list can stall a recycle.** The carry's transfer adds the CTF pool hotkey to vault2's list
  whenever vault2 holds nothing there, as after a capture with no collateral lock. With third parties holding
  vault2's list at 128, `recycle` reverts `TooManyStakingHotkeys` until an emission credit re‑adds the entry,
  about one tempo after a capture while the CTF UID earns. vault2's permissionless `absorbStake` frees an entry
  only for a position on SN25 worth at least the transfer floor, 100,000 rao of TAO; entries on other subnets,
  or below the floor, stay. So while the CTF UID earns nothing, third parties can hold the return back with
  such entries, and the pots and pending awards wait. The server's driver retries, and absorbs what it can,
  up to eight foreign entries an attempt.
  - **A coldkey swap into vault2 could make that permanent, and stop pool registrations.** vault2 opts out of
    nothing, so a swap could merge into its coldkey up to 256 entries that `absorbStake` cannot free, for a
    few hundred minimum stakes and 0.1 TAO with five days' notice. A new pool hotkey needs vault2's list
    below 256, so every later pool registration, the CTF pool's of §3.1 included, would be refused for good.
    vault2's coldkey as a hotkey account refuses such a swap, which is why the guardian makes it one now,
    encrypted as above, and checks with `getHotkeyOwner` that it holds it. It has to come first: while an
    announcement reserves vault2's coldkey the runtime refuses to make it a hotkey account too
    (`ColdkeySwapDestinationReserved`), and that swap could then go through; and anyone else who held it
    could release it with such a swap. vault2's coldkey cannot change, so that would be for good.
- **What the driver does when a recycle fails.** A refused precompile call returns no data, so the driver reads
  the state first: the residual, the carry's position on the escrow hotkey, `seedMinimum()`, its TAO and
  vault2's `claimed` of the carry account. No residual (`residual()` or the position is 0, or `recycle`
  reverts `ResidualMissing`) means a `seed()`, which the driver does not send, since it costs TAO: it alerts
  (`ctf_carry_residual`) with the TAO a seed needs, and while the carry account is still to claim it waits,
  retrying hourly. vault2's list at 128 without the pool hotkey means waiting a tempo, or `absorbStake` of a
  foreign SN25 entry worth the floor. With no claim due, a surplus above the residual worth less than the
  runtime's transfer floor waits for the next root's claim, which moves it along. A reservation, if a coldkey
  were not a hotkey account, means waiting. Every case leaves the carry account claimable. The driver
  recycles as soon as a root is final, so a claim of the carry account by anyone else waits on the escrow
  hotkey only until then.
- **Qualifying it.** It needs the same runtime qualification as vault2's moves. Rehearsal R-9
  (`rehearsal/r9_ctf_test.go`; `scripts/runtime-rehearsal/README.md`, "Capture the flag (R-9)") covers, on the
  live runtime, a creation that stakes its seed from the constructor and sets the opt‑outs over a list
  third parties filled first, a claim to the contract coldkey, a `moveStake` and a `transferStake` from it, and
  the capture of the returned position (gas, rounding, the staking‑hotkey lists), all with vault2's and the
  carry's coldkeys made hotkey accounts by a guardian first. It then tries the griefing again: third‑party
  transfers, and coldkey swaps and reservations naming either coldkey, are refused, the claim still pays,
  root's sweep of the residual is answered by `seed()`, and vault2's list held full by `absorbStake`. It
  passed on 2026‑11‑12 on spec version 490, the runtime mainnet runs, with vault2's coldkey the guardian's
  hotkey account throughout. It ran on a local chain of upstream's v490 build, with the harness admitting 490
  for the rehearsal only, and no contract changed; two of its own griefing checks were corrected: root's sweep
  now values the residual at the spot price, and the full‑list case transfers from a coldkey that holds stake
  there. The README records the node, the corrections and the gas. It passed again on 2026‑12‑21 on spec
  version 600, which mainnet runs since 2026‑12‑18, on a local chain of upstream's v600 build. Runtime 600
  swaps coldkeys at once and takes no swap announcements, so no reservation can be made; the immediate swap
  into either coldkey is refused alike (`NewColdKeyIsHotkey`). A runtime upgrade before anyone creates
  the carry contract or the Safe schedules the operation of §3.1 means running it again. E-8
  (`mainnet/settlement_v2_e2e_ctf_test.go`) runs the same creation and the residual's cycle, root's sweep and
  `seed()` included, on the e2e chain's fakes of the runtime, with `ctf-carry review` before and after.

### 4.7 Missed steps

| What is missed | What happens |
| --- | --- |
| No census committed in its window, `[end(k), end(k)+7,200]` from epoch 12 and `[end(k), end(k)+600]` before: none built within 50 minutes of the end, a commitment that missed the window, or the v1 coordinator paused across it | No draw for `k`: no winners, and all of `F_k` joins the pots slot by slot. Pending awards are still paid if `k` matured. |
| A canonical census (the committed census is not canonical) | No draw for `k`, exactly as with none committed. The commitment is write‑once, so refusing the root instead would leave `k`, and every root after it, unbuildable (§8 check 1). |
| The root for `k` (late, refused, deleted or replaced) | The next root covers `k` with its committed census and draw, which are fixed inputs, as provider rows are. The carry never left the pool, so nothing is lost. |
| The close for `k` (deferred) | `f_k = 0`, and the epoch's emission and returned carry fund the next captured epoch (§6.4 of `VERSION2-FINAL.md`). `k`'s draw still runs, with zero slot amounts and, unmatured, its pot shares as pending awards. |
| The carry's return (late root, the driver down, vault2's list held full, or a residual root's sweep cleared until `seed()`) | `k` is not matured. Winners get their slot amounts now and their pot shares as pending awards. |
| Validator support (no fresh funding) | `F_k = 0`, and draws continue. A rounding shortfall comes from the largest pot (§4.5). Pots and pending awards pay whenever the carry is back. |
| The CTF UID (pruned) | No emission until someone re‑registers it with `registerPoolUid`. |

## 5. The ledger

The CTF pool's ledger keeps v2's accounts, sum tree, claim proofs, path checks, objects and canonical‑JSON
rules (`VERSION2-FINAL.md` §6). Only the per‑epoch inputs differ:

```
header:   {"schema":"urnetwork-ctf-ledger-v1","no_id":N,"pool_id":P,"epoch":E,"countries":"sha256:…",
           "carry_coldkey":"0x…","epochs":[{"epoch":K,"census":"sha256:…"|null,"round":R,"awards":"sha256:…",
           "pots":"sha256:…","pending":"sha256:…"},…],"accounts":["sha256:…",…]}
award row (117 bytes):    role (1) ‖ country (2) ‖ rank (1) ‖ unit (32) ‖ client_id (16) ‖ coldkey (32) ‖ slot_rao (16) ‖
                          pot_rao (16) ‖ deferred (1)          ≤ 2,490 rows, by role, country, rank
pot row (40 bytes):       country (2) ‖ role (1) ‖ units (4) ‖ winners (1) ‖ pot_in (16) ‖ pot_out (16)   always 498 rows
pending row (60 bytes):   award epoch (8) ‖ role (1) ‖ country (2) ‖ rank (1) ‖ coldkey (32) ‖ amount (16)
account row (48 bytes):   coldkey (32) ‖ cumulative (16), as v2
```

- **Header fields.** `census` is the committed census header's reference, or null when none was committed.
  `round` is `ρ_k` for an epoch with a draw, else 0. `countries` names the list object
  (§4.3).
- **Award rows** are sorted by role first, then country and rank. `slot_rao` and `pot_rao` are the amounts won,
  after the cap. `deferred` is 1 exactly when `k` is not matured and `pot_rao` is above 0: the share is then a
  pending award. Else it is 0.
- **Pot rows** are in pot order: by country code, then provider before extender. `pot_in` is the pot carried in,
  less any shortfall taken from it (§4.5). `units` and `winners` are 0 without a draw.
- **Pending rows** are the pending awards outstanding after the epoch, sorted by award epoch, role, country and
  rank. Every amount is above 0.
- **An empty list** of award or pending rows is the object without any bytes.
- **Accounts.** A coldkey's delta is the sum of its slot amounts, pot shares and paid pending awards across
  the covered epochs. The carry contract's coldkey (`carry_coldkey`) receives the walk's remainder (§4.5).
  New accounts are appended in ascending coldkey order. Positions, coldkeys and cumulatives never change,
  except to grow.
- **Commit.** `ledgerHash = sha256(header)`. The commit is `(root, total = fundedThrough[e], leafCount,
  ledgerHash)`, as for every v2 pool.
- **Fixed inputs.** An epoch's draw and awards are fixed by the first committed root that covers it. The
  server writes an epoch's result at each build, but it binds only once a committed root carries it: a result
  that only an uncommitted build wrote is rebuilt and replaced, since CTF awards depend on the root they are
  built on. Rebuilding a fixed epoch takes the operator's explicit act, which the validator accepts only for
  an epoch whose component it refused (§6.4 of `VERSION2-FINAL.md`). No command exists for it yet: the
  operator removes the epoch's result by hand (`model.RemoveCtfEpochResult`), and until then that epoch's
  roots stall with `ctf_build` alerts. Its census is fixed by its write‑once commitment and is never rebuilt.
- **Bounds.** A root covers at most 96 epochs, and its header stays under 256 KiB. A census of 100,000
  candidates is about 5 MB.

## 6. Worked example

**The epoch.** Take one epoch at epoch 4's scale with no head fleet. The CTF pool's fresh amount is
`F_k = 119,583,893,572` rao (119.58 α), and `S = 2,490`, so `a = floor(F_k / S) = 48,025,660` rao. The
remainder of 172 rao goes one each to the first 172 slots: every slot of AD through BA (17 countries) and
BB's provider ranks 1 and 2. None of the rows below is among them. The carry from the epoch before has come
back, so the epoch is matured.

| Country, role | Units | Winners | Pot in (rao) | Each winner gets (rao) | Pot out (rao) |
|---|---:|---:|---:|---|---:|
| DE, provider | 1,840 | 5 | 0 | 48,025,660 | 0 |
| DE, extender | 3 | 3 | 96,051,320 | 67,235,924 | 134,471,848 |
| IS, provider | 2 | 2 | 144,076,980 | 76,841,056 | 230,523,168 |
| IS, extender | 0 | 0 | 960,513,200 | — | 1,200,641,500 |
| TM, provider | 1 | 1 | 12,006,415,000 | 2,449,308,660 (2.45 α) | 9,797,234,640 |
| KP, provider | 0 | 0 | 12,006,415,000 | — | 12,246,543,300 |

**Reading the rows.**

- **DE extenders.** The three units all win, and their tickets rank them. Each winner gets `a` plus a fifth
  of the 2‑slot pot that DE's extenders left the epoch before. The other two fifths carry, with the two empty
  slots.
- **TM.** Its first eligible provider unit takes its own slot plus a fifth of the 250 slot‑amounts that 50
  epochs of empty slots built: 2.45 α. The other four fifths carry, with its four empty slots.
  - If it stays alone, it takes a fifth of what is left each epoch: 8.63 α over five epochs and 12.26 α over
    ten.
  - Any other provider that becomes eligible in TM takes its own fifth from then on.
- **KP.** KP has no candidate, so both its pots grow by `5a` a role, 0.24 α each.

**If the carry were late.** Suppose the previous root finalized after `k`'s close. Then `R_k = 0`, `k` is not
matured, and `F_k = f_k`. TM's winner would get `48,025,660` rao now and a pending award of `2,401,283,000`
rao, paid in full in the first matured epoch. The pots move exactly as in the table.

**The root.** Every slot amount and pot share paid goes to its winner's coldkey. Everything else (every pot
out and any pending award) goes to the carry contract's account. That account's delta is the epoch's
funding less what was paid, so the root's total is `fundedThrough[k]`.

**An epoch to recompute.** The API's document, `api/operator.yml`, has a small invented epoch under version 3 as the
second example of `GET /sn/ctf/epoch/{epoch}`. Its pulse is drand's real round 1000. `api/ctf-example.json` holds the
inputs: the census objects with the secret, the census block's timestamp, the winners of the epoch before and the
coldkeys. A program that follows §4.3 to §5 gets the example's hashes, seed, winners and amounts. The epoch has:

- a unit with two clients, and one whose two clients list different countries;
- a client in both roles, and two clients that are paid to one coldkey;
- excused samples and exclusions, among them one without a country;
- a carry that came back 3 rao short, so the epoch is still matured (§4.5).

The example does not reach everything. No award in it comes near the award cap, which `api/ctf-example.json` names as
`award_cap_rao`. The epoch's funding covers the 3 rao, so nothing is taken from a pot (the shortfall of §4.5). No award
is pending, and no client is bound to a fleet.

**At today's coverage** about 560 of the 2,490 slots could fill: about 440 provider slots in the 109 provider
countries and about 120 extender slots. So roughly three quarters of each epoch's fresh amount carries. At
epoch 4's scale that is about 90 α an epoch, on the order of 4,500 α within a year, cycling through the carry
contract.

## 7. Incentives and attacks

**Location spoofing is the main pressure.** A pot rewards whoever appears to be in its country. An address
block that GeoLite2 places in a thin country can be bought or claimed (geofeeds, misplaced cloud ranges).

- **What blunts it.** The server's location precedence ranks the derived location from co‑signed pings
  first, then the operator's egress probe, then GeoLite2. A valid location needs one location and one
  address hash per family. And the owner's presence rule needs half an epoch in the country.
- **Big captures are alerted.** The server alerts on every pot share at or above a size (`ctf_pot_capture`,
  5 α by default, st.yml's `ctf.pot_capture_alert_rao`).
- **Later options, by signed entry:**
  - require a derived location that agrees, for countries whose pot exceeds a threshold;
  - publish the location source of each winning unit.

**Units turn Sybils into coverage.** Packing hosts into one /29 or /48 buys one ticket. Spreading across
blocks buys more, as in the extender pool (§8.6.3).

- In a dense country a slot is worth about 0.048 α, and a ticket's chance is about 5 in the number of units.
- In a thin country, a fleet holding five units takes all five slots. That is five blocks of real presence
  there, which is what CTF pays for.
- ASN units (§8.6.3, S2) remain a later option for both pools.

**Boundary gaming is closed** by the presence rule (owner decision). A host started near `end(k)` has none of
the 336 samples it needs.

**The fifth rule slows a pot grab.** A winner takes a fifth of its country's pot per epoch, so draining a big
pot takes many epochs of continued eligibility: five epochs alone take about two thirds of it. A spoofed or
short‑lived capture therefore pays little before the operator can see it. Honest miners who join in the
meantime take their own fifths.

**The operator attests the census.** It could list undeclared hosts of its own in empty countries and take
their pots, or drop competitors. Several things bound this:

- E5 excludes the networks it declares.
- The on‑chain commitment before drand rules out targeted picks. To favour anyone, the operator must exclude
  everyone else in that country and role, and that shows up in the published counts and exclusion reasons.
- A miner can see its own status and reason (`GET /sn/ctf/client`, §9.1).
- As §8.6.3 and §12.3 already say for the extender census and the deposit audit, this needs review before
  any other operator is admitted.

While one organisation is owner, operator and validator, publication guards against bugs and compromised
keys, not against the owner.

**Validators** pay CTF only by majority (§2.3). The cost of disagreeing with consensus is about 1/100 of a
row.

**Pots that never pay.** By owner decision all 249 codes have slots, so the pots of the seven territories
without a permanent population, and of countries with no realistic presence, grow without bound. They stay
visible on the grid. They cost only the carry cycle's gas, and every rao of them stays in the CTF pool's
accounts. A later signed entry could cap pots or release such pots to the countries that have winners.

**Privacy.** The census publishes a country and a unit label for every candidate's client id. Award rows
add the winners' coldkeys. No address is ever published. Each census labels its units, in both roles, with a
key the operator draws at random for that census and never stores: one unit has one label within the census,
so the draw and its awards, which carry the census's labels, are unchanged, but a label joins no other census
and no verify evidence (owner decision, 2026‑12‑12: "Fresh key per build").

- An extender's client id can now be tied to a country. That gives no route to its address, which the
  directory design keeps rationed (§8.6.4).
- A winner's coldkey is tied to its country in public. Miners who mind can consent a separate coldkey.

**Sanctions.** No country is excluded (owner decision). CTF payouts are screened as every payout is today, by
the SDN address list. The grid shows every flag.

**No double pay.** Head‑bound clients are excluded (P5). The CTF pool is separate from the provider pool's
usage rows and from the extender pool's share rows (§8.6). A miner can earn from all three: usage, its unit's
share of `Z'`, and a CTF slot.

## 8. Verification and evidence

**The auditor's CTF audit.** It runs for every covered epoch `k`, alongside the provider pool's ledger audit,
and approves nothing that does not reproduce exactly:

1. **Census.** If `ctfCensus(n, k)` is set, the header's census reference is it, and the census objects are
   available with the bytes their references name. Objects served with other bytes are missing, never a
   reason to cancel a draw. A committed census that is not canonical gives no draw, as an uncommitted one
   does: the commitment is write‑once, so refusing the root would leave the epoch, and every root after it,
   unbuildable. §4.3 lists everything that makes a census canonical, its schema and its draw secret included.
   If `ctfCensus(n, k)` is not set, the epoch has no draw.
2. **Seed.** `ρ_k` follows from the timestamp of `B_k`. The pulse verifies against quicknet's key. Under
   version 3 the draw secret the root publishes matches the census's reference; a secret that is missing,
   or served with other bytes, is a missing object, never a reason to cancel the draw. `σ_k` follows.
3. **Draw.** Leave out every candidate with a fleet binding at either boundary (`bindingAt`), from the same
   chain bindings the builder reads, then recompute the winning units, ranks and members. They must equal the
   award rows. A bound candidate is left out before the draw rather than refusing a root with a bound
   winner: a committed census cannot be rebuilt (§4.4).
4. **Amounts.** Take `f_k` from vault2 and `recycledFor[k]` from the carry contract. Walk §4.5 from the
   previous root's pot and pending rows: `R_k`, `M_k`, `F_k`, any shortfall, the slot amounts, the pots, the
   pending awards and the payments, each award within the epoch's award cap. The pot and pending rows of both
   roots must be published.
5. **Accounts.** Check the deltas, positions, coldkeys and the carry account, then rebuild the root, its
   total `fundedThrough[e]` and its leaf count.

**Attested and not checkable**, as for the extender census: presence, the checks behind P1 and X1, the
countries, units and address dedupe, the wallets, and the declared networks. A failed component is refused
and rebuilt only on the operator's explicit act, by hand today (§5).

**What anyone can check.** `snclaim v2 check --no_id 4294967297` runs the same audit from the published
objects, and UR's watcher runs it beside the provider pool's (the example units
`mainnet/settlement-v2-ctf-watcher.example.service` and `.timer`, hourly at :30).

- **The same inputs.** It reads the signed entry (`--amendments_url`), each drawn epoch's pulse
  (`--drand_url`) and, under version 3, the draw secret from the published objects, as the validator does,
  and takes each epoch's draw and award cap from that epoch's own entry. It fails closed: an input it cannot
  read or verify never approves.
- **A refusal fails the run.** Unlike the provider pool's check, a refusal with nothing to challenge or
  demand exits 1, since a wrong draw or wrong amounts fault no account. The failed run is the watcher's
  alert.
- **The same bindings.** It reads the fleet bindings where the validator reads them, the v1 coordinator's
  `FleetBound` events and `bindingAt` at each drawn epoch's boundaries, so a census that lists a fleet‑bound
  client draws alike for both: the client is left out, and the check names it.
- **An archive RPC.** Those reads are of past blocks' state, made once the audit draws an epoch, so the check
  needs an archive RPC, as the validator does. On a node without one it says so and does not approve. It
  still challenges a provable fault or demands an unverifiable root from the published objects, then fails.

**Where a checker finds each value.** Everything here is public. The contracts are on SN25's EVM, chain id 964, and
each address is the one to call:

| Contract | Address | Calls |
| --- | --- | --- |
| `STSettlement2` | `0xB5e3e23CD1A733410d769b0C95e1c4CA25e821b0` | `ctfCensus(uint256 noId, uint256 epoch)` returns `(bytes32 censusHash, uint64 blockNumber)`, both 0 when none was committed, and `ctfSettlementAt(uint256 noId, uint256 epoch)` returns `(address vault, bytes32 hotkey, uint64 firstEpoch)`: the first root starts at `firstEpoch`. For an epoch before the pool's first one all three are 0, so ask with the root's own epoch. `noId` is the operator, 1 for UR. Both calls revert until the contract has the capture the flag upgrade. `vault()` and `v1Coordinator()` return the next two addresses |
| vault2 | `0xE4865eb1bEbdf5C6A10c9d37f3CCdD59Aee8f20c` | `fundedThrough(uint256 noId, uint256 epoch)` and `rootCount(uint256 noId)`. `roots(uint256 noId, uint256 rootIndex)` returns a finalized root, `(bytes32 root, uint256 total, uint64 leafCount, uint64 epoch, bytes32 ledgerHash)`, with `rootIndex` from 0 to `rootCount` − 1; any other index reverts. `pending(uint256 noId)` returns the pending one, `(uint64 seq, bytes32 root, uint256 total, uint64 leafCount, uint64 epoch, bytes32 ledgerHash, uint64 committedBlock, uint64 openDemands)`, all 0 when there is none. Here the argument named `noId` is the pool id, 4,294,967,297 for UR's CTF pool |
| v1 coordinator | `0xC18925925E2B7bb9059b7d696b8c92762AE86406` | `epochStartBlock(uint256 epoch)`, `epochEndBlock(uint256 epoch)`, `bindingAt(bytes16 clientId, uint256 epoch)`, whose first value says whether the client is bound, and the event `FleetBound` |
| carry contract | in the signed version 3 line, after `carry` | `recycledFor(uint256 epoch)`, and `vault()`, `poolId()` and `coldkey()`, which must be vault2, the CTF pool and the header's `carry_coldkey` |

- **At which block.** Funding, roots, the census commitment and `recycledFor` are read at one finalized block, the
  same for all. `ts(B_k)` is the timestamp of the block that `ctfCensus` names.
- **The boundaries.** `start(k)` is `epochStartBlock(k)`, and `end(k)` is `epochEndBlock(k)`: the first block of
  epoch `k + 1`, not the last one of `k`. The API's `end_block` is the last block of `k`, so it is one lower.
- **Fleet bindings.** Ask `bindingAt(clientId, k)` twice, in the state of block `start(k)` and in the state of block
  `end(k)`. A client bound at either one is left out. Bound means that the binding is valid in `k`, was not
  cleaned up by then, and that its hotkey still holds the same UID in that block's state.
  - The event only shows whom to ask, instead of every candidate: `FleetBound(bytes16 indexed clientId, bytes32
    indexed fleetId, bytes32 indexed hotkey, uint16 uid, uint64 generation, uint64 validFromEpoch, uint64
    validToEpoch)`, from block 9,240,028 on. It matters when `k` is from `validFromEpoch` to `validToEpoch`.
- **The RPC.** The two binding reads need a node that keeps old state, such as `https://archive.chain.opentensor.ai`.
  It is public, needs no key, and serves the events too, for at most 1,000 blocks a request (`toBlock` − `fromBlock`
  at most 999). It refuses a longer range as a method that is not allowed.
- **The signed entry.** `https://ur.xyz/amendments.yml` lists each `line` with its `signature`:

  ```yaml
  sn: 25
  signed_amendments:
    - line: "UR settlement amendment v…"
      signature: "0x…"
  ```

  An entry has exactly these two fields, each in double quotes and on one line. Other fields beside `sn` and
  `signed_amendments` have no meaning here. The signature is `0x` and 130 lowercase hex digits, 65 bytes
  `r ‖ s ‖ v`, with `v` 27 or 28 and `s` in the lower half of the curve order. The signature is EIP‑191's personal
  message over exactly the line's text: `keccak256("\x19Ethereum Signed Message:\n" ‖ the text's length in bytes, in
  decimal ‖ the text)`. It must recover to `0x16C372dbBb24cd8473345ab13971E40814C8658F`, the key that also signs
  `price.yml`. Every entry of the file has to pass, and to name this chain and subnet: one that does not makes the
  whole file invalid.

  Every line, of any version, starts with exactly these words, with a number in place of each `<…>`. Nothing else
  stands before or between them:

  ```text
  UR settlement amendment v<version>: chain <chain id>, sn <subnet>, no <operator>, from epoch <first epoch>,
  ```

  All five are whole numbers in decimal, without sign or leading zeros. After the last comma and a space come the
  version's own terms, separated by a comma and a space too. A line that starts in any other way makes the whole file
  invalid. The extender pool's line, version 1, reads:

  ```text
  UR settlement amendment v1: chain 964, sn 25, no 1, from epoch 9, intra-platform and intra-network extenders, units egress prefix, free and paid, zeta 1, half by unit half by relay bytes
  ```

  So it is operator 1's, and its first epoch is 9. Two separate rules hold for these numbers, and a file that breaks
  either one is invalid:

  1. **Order,** over the whole file, across all versions and operators: no entry's first epoch is smaller than that of
     the entry before it. Equal first epochs are allowed here.
  2. **No shared first epoch,** only within one kind of entry for one operator: two such entries never have the same
     first epoch. Versions 2 and 3 are one kind, and every other version is a kind of its own.

  For epoch `k` and an operator, the entry of versions 2 and 3 with the latest first epoch that is not after `k`
  applies.
- **The objects.** `GET /sn/ledger/object?hash=sha256:…` serves each one, at the operator's `api_url` in
  `https://ur.xyz/operators.yml`, where UR, operator 1, is `bringyour.com`:

  ```yaml
  schema: urnetwork-operators-v1
  operators:
    - domain: bringyour.com
      api_url: https://api.bringyour.com
      connect_url: wss://connect.bringyour.com
  ```

  The list names operators by domain and not by number. To find the address of operator `n`, ask every listed `api_url`
  for the header, by the `ledgerHash` that the chain holds for `n`'s pool. Any address that serves bytes with this hash
  will do, whatever its domain. If it lacks another object, ask the others too: each object is checked against its own
  hash. Status 404 means that an address does not have the object now. Any other answer without the right bytes, or no
  answer, means only that it cannot serve the object now. Neither is final: an object that none of them serves is
  missing (§4.3) until one of them does.

  The list is signed in two comment lines at its end (`docs/OPERATOR-DISCOVERY.md`, section 2). A checker of the
  objects does not depend on that: each object is checked against its hash, so a wrong address can only leave one
  missing. The chain gives the first reference, the `ledgerHash` of `roots` or `pending`: it is the header, which
  names the others.

The CTF statement (§9.1) publishes the per‑country counts and amounts, so concentration and jumps between
epochs show.

## 9. External inspection

### 9.1 The API: `sn/api/operator.yml`

`sn/api/operator.yml` is the OpenAPI 3.1 document of the operator's public SN routes: the `/sn/ctf` routes
and the ledger account route. Every network operator serves them for its own pools, at its own `api_url` in
the operator list (`ur.xyz/operators.yml`), so each answer is one operator's: its CTF pool, its census and its
draws. The ur.xyz page reads every listed operator's and adds them up (§9.2). The other `/sn` routes may move into it later. The server serves it at
`GET /sn/openapi.yml`, from its embed in sn's `api` package, and every other route links to it
(`Link: </sn/openapi.yml>; rel="service-desc"`). The server's `api/spec_conformance_test.go` holds every route
and field to it, as it holds the `/competition` routes to `sn/api/competition.yml`. The ledger route is in
`connect/api/bringyour.yml` too, with the same fields.

**The document is the contract.** Where this section and the document differ, the document governs. In
brief:

- **Amounts** are an alpha string with nine decimals and integer rao (`design/ctf/SEO.md` §5.3). The ledger
  route keeps its decimal strings of rao.
- **Country rows** nest their roles (`providers`, `extenders`), with the page's `sentence_name`.
- **The draw figures** (slots won, units, near misses, entries and the chance to win) are null without a draw
  last epoch, so the API never claims a default win it has no basis for.
- **`pending_draw`** reports an ended epoch's census and round until its root is committed.
- **Errors** are problem details (`application/problem+json`) with a `code`.

| Route | Access | Returns |
| --- | --- | --- |
| `GET /sn/ctf` | public; `Cache-Control: public, max-age=60` | The current state. `pool`: `no_id`, `pool_id`, `vault`, `carry_contract`, `carry_coldkey`, `first_epoch`, `countries_version`. `current_epoch`: `epoch`, `start_block`, `end_block` and `draw_at`, its end at 12 s a block. `last_epoch`: the latest epoch with a committed CTF root, whether it was `drawn`, its `root` (`status` pending or finalized, `seq`, `root_index`, `ledger_hash`, blocks), its `amounts` (`funding`, `returned`, `owed`, `matured`, `fresh`, `slot`, `awarded`, `paid`, `pending_paid`, `pending_in`, `pending`, `carried_in`, `carried`) and its `slots` (`total`, `won`, `open`). `pending_draw`, `totals` (`countries`, `flags_held`, `not_fully_captured`), `definitions` and `links`. And one row per country of `L`: `code`, `name`, `sentence_name`, `inhabited`, `flag_held`, `open_epochs`, `near_misses`, `available`, `awarded`, and per role `slots`, `units`, `near_misses`, `pot`, `awarded`, `win_estimate`, `entries` and `chance_to_win`. `pot` is last epoch's pot out. `available` is both pots plus ten slots at the last slot amount, and `win_estimate` a slot plus a fifth of the pot, at most the next draw's award cap (version 3, CAPTURETHEFLAG-DRAW-MIX.md): estimates of what the next draw holds. `open_epochs` counts the epochs since the country last had a winner in either role. `near_misses` counts the miners the census left out only for presence or a change of country (§4.3). |
| `GET /sn/ctf/here` | public; `Cache-Control: private, no-store` | `{"country": "is"}`: the caller's country from GeoLite2 on the request's address, or null, as for a code outside the 249. Nothing is stored or logged. It lets the page open on the visitor's own country. |
| `GET /sn/ctf/country/{cc}` | public; `public, max-age=60` | The country's row of `GET /sn/ctf` with the same context, and its history from the pool's first epoch, newest first: per role the units, the slots won, the pot in and out, what was awarded, the median award and the share of entries that won. A code outside the 249 is 404 `unknown_country`. |
| `GET /sn/ctf/top` | public; `public, max-age=60` | The countries where a role was not fully captured at last epoch's draw, largest pot first (`role=provider\|extender\|any`, `limit` 1 to 249, 10 by default). The seven territories without a permanent population are left out unless `include_uninhabited=true`. Empty without a draw last epoch. |
| `GET /sn/ctf/epoch/{epoch}` | public; `public, max-age=31536000, immutable` once finalized, `max-age=60` while pending | One epoch, once a committed root covers it. The census (`hash`, `block`, `candidates`, units, excused samples, exclusion counts), the draw (`round`, `signature`, `randomness`, `seed`), the amounts, the slots and the root. Every country's units, slots, near misses, pots in and out and awards. The awards (role, country, rank, unit hash and family, client id, coldkey, `slot`, `pot_share`, `pending`) and the pending awards. `objects` names the header, countries, census, awards, pots and pending objects, served by `GET /sn/ledger/object`. Before the pool's first epoch, or until a committed root covers it, 404 `unknown_epoch`. |
| `GET /sn/ctf/client` | Bearer token: a client JWT for its own client, or the network's JWT or API key for every client the network has had; a valid credential of either kind is never answered 401; `private, no-cache` | For a client JWT, its status in its recent epochs (`limit` 1 to 52, 8 by default): per role, candidate or not and the first rule that excluded it, its country and unit family, its presence against the half‑epoch rule, and whether it won, with its rank, slot, pot share, whether that share is pending, and the coldkey paid. A network credential gets no epochs. Both get `wins`: every win of the answer's clients not claimed yet, whatever its epoch, and every win of the recent epochs, newest first, each with its client, amounts, root status and `claimed`. A network's wins are the awards recorded for it (`ctf_award.network_id`, from the census member, else the client's network, when the award is written), so they stay its own after a client is removed and the reaper deletes its rows. A win is claimed once the root that pays it is finalized and vault2's `claimed` for its coldkey's CTF account reaches the account's cumulative in that root. Every coldkey is read, the newest wins' first; vault2's `claimed` is read at one finalized block per answer, in batches of 50 eth_calls, and each value is kept for 25 s, under the 30 s between the apps' reads after a claim. When vault2's `claimed` cannot be read again in the five seconds the answer gives it, the answer uses the last value the server read for the account, however old: `claimed` only grows, so it can only show a claimed win as not claimed a little longer. `claimed` is null when the account's state cannot be read and the server has no earlier value, or when the account's cumulative in the paying root is below the win's amount, which that root pays whole; a claim state that cannot be read never fails the answer. |
| `GET /sn/ledger/account` | public; `Cache-Control: no-store` | Unchanged fields. Each entry gains `kind` (`pool` or `ctf`) and `label` ("Pool 1", "Capture the flag"), and the answer gains `unavailable_pools`. With `partial=true`, a pool whose ledger cannot be read is left out and named there, rather than failing the whole answer with a 502. Without it, a CTF pool that cannot be read is left out, unnamed, and the other pools are answered as before; a fault in any other pool is still a 502 (§10). |
| `GET /sn/openapi.yml` | public; `public, max-age=3600` | The document, as YAML, byte for byte as the serving release was built with it. |

**What the build settled.**

- **`kind` is `pool` or `ctf`,** not `provider`, since from `E_x` the operator's pool pays extenders too.
- **`unavailable_pools` comes with `partial=true`.** Without it, as every app that predates the field asks,
  a CTF pool that cannot be read is left out and the other pools are answered exactly as before the CTF pool
  existed: such an app keeps the operator's pool's balance, and its CTF balance is missing until that pool
  reads again (owner decision, 2026‑11‑12). A fault in any other pool is still a 502 for it, so it never
  takes a partial list of those pools for a whole one.
- **The exclusion counts** of an epoch's `census.excluded` are the census's own: each miner once, under the
  `ctf` package's lowest‑numbered reason (§4.3). `/sn/ctf/client`'s `reason` is the first rule failed in the
  route's own order: `not_in_role`, `offline_at_end`, `not_public`, `no_location`, `inactive`, `presence`,
  `country_changed`, `duplicate_address`, `no_wallet`, `head_bound`, `own_network`. Near misses agree in both.
- **Countries in `/sn/ctf/client`.** A candidate's `country` is its unit's draw country, which can differ from
  its own. `presence.present` counts the samples in its own country at the epoch's end.
- **Off until turned on.** Every `/sn/ctf` route but `/sn/ctf/here` answers 503 `unavailable` until ctf.yml
  enables its `api` block and st.yml's `ctf` block runs the driver with a carry address. While capture the
  flag is off, the ledger route and the claim relay read no CTF pool at all (§10).

**Headers.** Every route sends exactly one `Access-Control-Allow-Origin` header, as the site's status feeds
require: `*`, or the request's own origin for the operator's own sites, which the load balancer answers for
(vault `services.yml`'s `cors_origins`). The cacheable CTF answers carry a strong `ETag` (304 on
`If-None-Match`) and `Last-Modified`, which is `as_of`: their data changes only when an epoch starts, a
census or root is committed, or a root is finalized. `/sn/ctf/client` also changes, with its `ETag` but not
its `as_of`, when one of its wins is claimed, within 25 s of the claim's finalized block while vault2 can be read.

**"Last epoch" and "this epoch".** "Paid last epoch" is the latest epoch with a committed CTF root: its
winners per country and role. Its root may still be pending, and the status says so. "Carried into this
epoch" is that epoch's pot out per country and role.

### 9.2 The ur.xyz `/ctf` page

The page is a new English‑only page, `ur.xyz/ctf`, with a page per country at `ur.xyz/ctf/<cc>`.

- **Its name.** Its H1 is "Capture the flag". Its title leads with plain words, "Earn crypto by sharing your
  internet in 249 countries | UR", because in search "capture the flag" means hacking contests.
- **How it is built.** It follows `/mainnet`: Astro renders the React page to static HTML from each epoch's
  data (below), and islands add the interaction and the visitor's country. Every figure is then in the HTML
  that search engines and AI crawlers read.
- **Where the design is.** `design/ctf/design.html` is the page's design: the hub and a country page. It
  replaced the canvas "ur.xyz CTF page" on 2026‑11‑11. `design/ctf/SEO.md` has the search, compliance and
  agent findings, and the owner's decisions on them (its §8).
- **Every operator, combined** (owner decision, 2026‑11‑12; §12.1, item 29). Capture the flag is part of the
  SN25 protocol, not one operator's program: every network operator runs its CTF pool `ctf(n)` beside its
  provider pool, with ten slots in every country and its own draw among its own miners (§3, §4). So the
  page combines every operator of the operator list, `https://ur.xyz/operators.yml`
  (`docs/OPERATOR-DISCOVERY.md`), and says so, with a link to the list; its fine print points to this
  document and the subnet's code for the rules.
  - **Summed:** per country and role, the slots, the slots won, the pots, the awards, the flags held and the
    entries (the units of the draws). A country has five slots of each role at each operator, so with `N`
    operators the page counts `5N` (and `249 · N` flags).
  - **Protocol‑wide:** the epoch, its timing and the pre‑launch state.
  - **Per operator:** the chance to win, since a miner enters its own operator's draw: each operator's exact
    odds, `5/entries` of its own units plus the newcomer. With one operator the page shows them as before;
    with several, a compact list names each operator by its domain ("38% at bringyour.com · 83% at
    example.org"), and so do an open slot's take and a draw that did not happen. The slot amount differs by
    operator, so the live bar shows the smallest to the largest.
  - The copy names an operator only where a per‑operator fact is the point: a draw's odds, an open slot,
    where to claim.
- **Which country pages are indexed** (owner decision, 2026‑11‑12; `design/ctf/SEO.md` §2.1). A country page
  whose own text reads like another country page's but for the name, and that has no local note, is
  `noindex, nofollow` and left out of the sitemap. It is still built, linked from the hub and served.
  - The build decides afresh from each epoch's data (`ctf/indexing.js`), and the site's SEO gate checks the
    decision.
  - Before launch that is 109 of the 249 pages: the 75 inhabited countries the network's dashboard never
    counted, the seven territories without a permanent population, and 27 countries it counted alike.
  - A local note, written and dated by people (`react/src/data/ctf-local-notes.js`, empty so far), makes such
    a page indexable.

Under the title, a mission statement reads "Providers and extenders in every country". From the top down:

- **Live bar.** The epoch and the time to its draw, the slot amount, the α carried into this epoch, and
  what the last draw paid and to how many winners. Three counts are also filters:
  - **Flags held:** countries whose ten slots at an operator were all won last epoch, five providers and five
    extenders, counted at each operator (out of `249 · N`).
  - **Not fully captured**, with one row for providers and one for extenders: countries where at least one of
    the role's five slots went unclaimed last epoch. These are the easy wins: a new miner in that role who
    meets the presence rule wins by default.
  - Tapping Flags held, or one of those rows, shows only its countries, directly under the bar. The other sections and cells animate out
    and the matching cells move up. Tapping it again, or "Show all", reverses it.
  - A not-fully-captured view sorts its countries by their provider and extender pots together, largest
    first.
- **Your country.** A card for the visitor's country, from `GET /sn/ctf/here`, with a picker to change it.
  - It shows the flag on a pole, waving while any slot is open, and what is up for grabs there this epoch.
  - For each role it shows how many of the 5 slots were won last epoch. Then it shows either the pot with
    "not fully captured, a newcomer wins by default", or the units in the draw with the chance to win.
  - The call to action is **Start mining**, with **Run an extender** beside it and the eligibility rule
    beneath: online, in the country, for half the epoch.
  - **Start mining** (and **Run a provider**) opens the miner guide, `/docs/miner` in the page's language;
    **Run an extender** its chapter on extenders. The miner guide names URnetwork's apps as an easy
    alternative for mining from a phone or computer, with a link to ur.io (owner decision, 2026‑11‑12).
- **Easy wins.** Eight countries drawn at random from those with a big pot this epoch, weighted by pot size.
  - The draw repeats on each visit, or with Shuffle.
  - Each country drawn has an open slot, so a newcomer wins by default.
  - A card is marked "So close" where miners were present last epoch but fell short of the presence rule
    (`near_misses > 0`).
  - The seven territories without a permanent population are left out of this draw, though they stay in the
    grid.
- **The grid.** 249 cells, one per code in `L`. Each cell shows:
  - the flag as its icon and the country's name;
  - the provider pot and the extender pot, which are separate pots: each in its role's row, and their sum as
    the cell's headline;
  - one row per role with five pips for last epoch's winners, then an **Open** chip where the role is not
    fully captured, or the chance to win where all five slots were won;
  - the number won and the amount paid last epoch.
- **Next steps.** Hovering, focusing or tapping a "So close" ribbon or an "Open" chip opens a card. It names
  the role, what a newcomer takes this epoch and a button to start. For example: "Run an extender in Laos for
  half an epoch and you win by default: about 1.30 α this epoch, then a fifth of what is left each epoch you
  stay".
- **Chance to win.**
  - It is shown only for a role whose five slots were all won, at an operator.
  - Its entries are last epoch's eligible units in that role at that operator plus the visitor.
  - It is that operator's draw's exact odds (§4.4): 100% at five entries or fewer, else 5/entries. That is
    83% at six entries, 50% at ten and 5% at a hundred. With several operators, a cell shows the best of
    them and its tip lists each operator's.
- **Large pots are highlighted, in two tiers above a threshold** of twenty slot amounts, 0.96 α at epoch 4's
  scale (`BIG_POT_SLOTS`). The mockup's fixed 5 α would show no big pot for about ten epochs while the pots
  are new:
  - **"So close"** cells (a near miss) glow in the site's pink, wave their flags, carry a pixel‑type ribbon,
    and sort first.
  - **"Big pot"** cells show the amount in pink with a "big pot" tag.
  - Motion stops under `prefers-reduced-motion`.
- **Sorting and filters.** The sorts are A–Z (the default), biggest pot, or easiest wins. The filters are all,
  big pots or held, and there is a search box, as /dashboard's country table has. Wherever countries sort by
  pot, it is the provider and extender pots together, and pots within 0.1 α of each other fall back to A–Z.
- **How it works**, in three steps. The fine print says the amounts are estimates and that every draw is
  verifiable (§8).
- **Data.** The pages are built from every listed operator's `GET <api_url>/sn/ctf`, not read live:
  - `scripts/ctf-import.mjs` reads the operator list, then each operator's answer once each epoch's CTF roots
    are committed, checking every figure against operator.yml's arithmetic. It keeps each operator's
    snapshot, with its operator number and domain (`react/src/data/ctf-operators/<domain>.json`), and
    writes their aggregate, which the pages are built from (`react/src/data/ctf-epoch.json`; with one
    operator, that operator's figures). The site is then rebuilt and deployed.
  - An operator whose answer cannot be read, fails the checks (an epoch's draw still pending after a drawn
    one among them), or is not at the others' epoch is left out of the figures, and the aggregate records
    the reason; the page names it. When no operator can be read, the import writes nothing, and the pages
    keep the last snapshot, never zeros or a default.
  - Between a draw and the rebuild the pages show the previous epoch, labelled with its epoch, and past the
    draw time the live bar says the draw is under way.
  - Before the first root the snapshot is the pre‑launch state, and once epoch 8 has ended, the pages say its
    draw is under way.
  - Only the visitor's country (`GET /sn/ctf/here`) is read live.
- **Flags.** flag‑icons 7.6.0 (MIT): one 4×3 SVG per country under the site's own path, because the
  network‑privacy gate refuses third‑party hosts, loaded lazily in the grid. Names come from the API, so the
  site keeps no second country list.
- **Wiring.** The SPA router and `App.jsx`, `astro/src/pages/ctf.astro` and `ctf/[cc].astro`, the nav's
  Network menu and the footer, nginx's language redirect, robots.txt, `llms.txt`, SITEMAP.md, and the route
  lists of the site's gates (visual parity, network privacy, responsive shell, static affordances).
- **Number style.** "12.97 α", as /reserve formats amounts.
- **Sizes.** It is one responsive page, which the mockup draws at three widths. Nothing scrolls sideways.
  - **Desktop** is as described above.
  - **Tablet (601–1099 px):**
    - the stats wrap into a grid;
    - Easy wins flows in two columns;
    - the grid has five columns, with winners shown as a count ("2/5") instead of pips;
    - tap to expand replaces hover, because touch screens have none. Tapping any Easy wins card or grid card
      opens it to full width with what hover shows on desktop: each role's pot, chance or next step, and a
      button to start.
  - **Mobile (600 px and below):** as tablet, but Easy wins shows compact cards two across, and the grid
    shows compact tiles three across with the flag, the name, the pots and a P/E status.

## 10. Claims and apps

The claim path needs no new contract call: a CTF account is claimed from vault2 like any pool's. The clients
already looped over every entry of `GET /sn/ledger/account`, which is keyed by `no_id`. What a second pool
needed was on the server and in the presentation:

- **Server endpoint.** The server records the CTF pool's accounts too (`no_id` 2^32 + n, from the driver's
  records) and serves both pools, each read on its own, with `kind`, `label` and `unavailable_pools` (§9.1).
  The route and the claim relay read the CTF pool only while capture the flag is on: st.yml's `ctf` block
  runs it (`mode: shadow` or `live`) and ctf.yml enables its `api` block. With either off they read no CTF
  pool, so no fault of one reaches a client, and its balances are neither shown nor claimed by the relay
  until it is on again. A change of ctf.yml takes effect within a minute.
- **Claim relay** (`server/controller/sn_claim_relay.go`). It covered one pool and keyed its candidates by
  coldkey.
  - Its units are now (coldkey, pool), and the relay route answers one row per (coldkey, pool) with `kind`
    and `label`.
  - A coldkey's "Claim now" claims all of its pools' accounts, and the 30‑day limit stays per coldkey.
  - When one of a coldkey's accounts is due, the relay claims every other account of that coldkey above the
    transfer floor in the same `STClaimBatcher` batch. A CTF account is often far below the 1.9 α automatic
    threshold, and each added claim costs about 150,000 gas (R-7 measured 147,740 a claim in a batch).
  - A pass that cannot read one pool claims the other, and names the unreadable pool in `unavailable_pools`
    and in its gauge (`pools_unavailable`).
  - It never claims the carry contract's own account.
- **SDK** (sdk `089b7c3a`, then `7387af51`).
  - `SnLedgerAccount` gains `Kind` and `Label`. An entry without `kind`, from an older server, is a pool
    unless its `no_id` is 2^32 or more.
  - It asks the ledger route and the relay with `partial=true`, and a pool in `unavailable_pools` shows as
    unavailable, never zero, without hiding the others. The device's claim reports it as
    `Failed(noId, 0, "ledger_unavailable: …")`, never "nothing to claim".
  - **The device's claim.** With two or more claimable accounts it sends one `STClaimBatcher.claimMany`
    transaction to the batcher already deployed on mainnet, `0x14174e7c…c41a`, after checking its code
    against the release's. Each item is capped at 2.6M gas or its estimate, whichever is higher, and a batch
    of two is signed at about 3.5M gas, against 2.6M for one claim sent alone. So a batch needs a larger gas
    balance, in one transaction instead of two. Without a batcher (testnet) it claims the accounts alone, the
    largest first. A gas key that cannot pay for the batch of every account sends the batch of the most
    accounts it can pay for, the largest first, when that is two or more, and claims the others alone, the
    largest first; of two accounts, it claims the largest alone first. One the gas key then cannot pay for
    fails `needs_gas` with nothing sent, so it stays claimable: a gas key that can pay for no claim at all
    sends nothing, and every account fails `needs_gas`. An account a batch did not attempt is then claimed
    alone.
  - **External wallets** (ur.io's injected wallet, and any external signer of the bindings).
    `SnLedgerClaimTransactionsForPayer` checks the paying wallet's balance at the chain's price, read high on
    purpose. A wallet that can pay for every claim gets them all, two or more as one batch transaction.
    Otherwise it gets the claims of the most accounts it can pay for, the largest first, as one batch when it
    can be, and the others stay claimable: of two accounts, the largest account's claim alone (owner
    decision, 2026‑11‑12). A wallet that cannot pay even for the largest account's claim alone gets no
    transaction (sdk `447ed899`): every account is still claimable with `needs_gas`, and `MaxCostWei` is what
    that claim alone can cost, the least the wallet must hold. ur.io then sends nothing and does not ask the
    wallet onto the chain, every account reads Claimable with "Add TAO for gas", and Claim stays for the next
    try; it reads an older SDK's answer, which still named the largest account's claim, the same way. So, as
    the device's gas key sends nothing it cannot pay for, the payer form gives a wallet no claim it cannot pay
    for at that price. `SnLedgerClaimOutcomesOf` reads what each mined transaction did for each account.
  - **The relay's status** is one row per (coldkey, pool), and its top level is the primary coldkey's
    accounts together, so one action claims every pool.
  - **The won‑slot line.** `SnCtfClient` asks `GET /sn/ctf/client` with the device's network credential, as
    ur.io does, else with its client token. It goes over the api's plain transport, so no answer of the route
    can sign anyone out. An older server's 401 to the network credential falls back to the client token, or
    reads as no wins without one. `UnclaimedWins` holds every win not claimed yet, newest first, each with the
    client that won it.
- **Apps** (Android, Apple, Windows, Linux, ur.io).
  - Each pool's account is its own row. A CTF account is labelled "Capture the flag", and the pool's account
    beside one "Provider pool", from seven new `sn_ctf_*` and `sn_ledger_*` strings in the shared
    localization store, in all 28 locales. Without a CTF account the rows read as before ("Pool N").
  - A pool in `unavailable_pools` is its own row, "Unavailable right now", never a zero, and hides no other.
  - One action claims both pools. The device's button reads "Claim both" while exactly the pool's account and
    the CTF account can both move. "Claim now" keeps its label: the relay claims every pool of the coldkey.
  - **Below the claim minimum.** Any pool account under the relay's transfer floor, alone or beside others,
    reads "Below the claim minimum" in every app, on every server (owner decision, 2026‑11‑12). The claim
    leaves it out, so no app offers a claim the chain refuses, and the SDK's `AmountTooLow` refusal reads the
    same, never as a failure. With no floor known, the SDK's preflight decides, as before.
  - **Still claimable.** An account the paying key or wallet could not pay for, with nothing sent, stays
    claimable, never failed, with "Add TAO for gas" under it in every app.
  - Apple, Windows, Linux and ur.io drew only the relay's top‑level status, so they gained per‑pool rows, as
    Android already had, and Claim now's sheet has per‑pool rows, as Android's has.
  - **The won‑slot lines.** Every app, ur.io included, shows one line for each slot won and not claimed yet,
    newest first: "You won one of the Iceland provider slots", or the extender line, with the country named in
    the app's language. They cover every unclaimed win, not only the latest draw's, and every client of the
    network, since the SDK asks with the network credential (owner decisions, 2026‑11‑12). A win whose claim
    state is unknown, or a failed read, draws no line, and the lines are read again after a claim.
- **Old apps keep working.** The SDK parses entries with `encoding/json`, which ignores the new fields. A CTF
  entry carries exactly the existing ones, so old apps show it as "Pool 4294967297" and claim it like any
  pool. The new labels only have to ship before the first CTF claims, about two days after `E_c` ends.
  - Old apps never send `partial=true`. While the CTF pool cannot be read, the ledger route and the claim
    relay answer them with the operator's pool exactly as before, never a 502 or an error that would hide that
    pool's balance too. The CTF account is left out until its pool reads again (owner decision, 2026‑11‑12).
  - The relay's pass keeps claiming the operator's pool meanwhile, whether its ledger read or a claim's proof
    finds the CTF pool unreadable, so the operator's pool's rows read as they did. So does the relay's own
    `state`: such a pass says `ledger_unavailable` and names the CTF pool, which a client that sends
    `partial=true` reads, and an old app reads `running`, as before that pool existed. A pass that cannot read
    the operator's pool, or stops on it, reads `ledger_unavailable` to every client.
  - Claim now names no partial answer, so it does the same for every app: a tap of a coldkey whose only
    account is in an unreadable CTF pool reads `nothing_pending`. A tap of a coldkey that also has an account
    in the operator's pool is taken, and it stays open until the CTF pool reads, so that its CTF account is
    claimed then too.
  - Only a fault in another pool, the operator's pool above all, keeps a 502, or the relay's error, for old
    apps.
- **Miner daemon and `snclaim`.** Both already treat each `(vault, noId, index)` as its own unit, so they
  claim CTF accounts unchanged. The daemon's 1.9 α threshold is per account: unlike the relay, it does not
  sweep a small CTF account along with a due one, so that account waits for the threshold or a demand.
  `snclaim v2 check` runs the CTF audit (§8). The daemon does not send `partial=true`, so while the CTF pool
  cannot be read the ledger route leaves it out for the daemon too, which keeps its CTF units until the pool
  reads again. `snclaim v2 status` and `claim` send `partial=true`, so a pool the route cannot read is named,
  never taken as holding nothing: `status` shows it as unavailable beside the other pools' accounts, and
  `claim` names it and fails on it when it picks no account from the other pools, or with `--all` once it
  has claimed them.

## 11. What was built, and the rollout

### 11.1 Components

Every part landed between 2026‑11‑11 and 2026‑11‑13, each merged to its repository's main:

| Part | What landed | Merge on main |
|---|---|---|
| sn: `ctf` package | The 249 countries and the slot order, the census, award, pot and pending codecs, the seed, tickets and members, the walk of §4.5, header v1, and `Build`, `ReadPrevious` and `Verify` with fixed inputs. Mutation tests and a 100,000‑candidate fixture. `ledger` exports the shared account rules. | sn `12900e11` |
| sn: contracts | `STSettlement2Ctf` and its layout pin, `STCtfCarry`, the `stabi` bindings, forge suites CS, CT and CC, rehearsal R-9, and `upgrade-settlement2 review` for the folded call | sn `7d057c86` |
| sn: amendment entry | The `amendment` package (the v1 and v2 lines, EIP‑191 signatures, the reader and its `Source`), `cli/amendment`, `amendments.yml` and `mainnet/SETTLEMENT-AMENDMENTS.md` | sn `930db878` |
| sn: operator API | `sn/api/operator.yml`, its embed `api.OperatorYml` and its test | sn `c19415a7` |
| sn: `snclaim` | `v2 check` for a CTF pool, and the CTF watcher's example units | sn `be684a94` |
| sn: validator | The three‑way split and its cede rules, the treasury row and its replay, CTF pool resolution, `ctf: support \| off`, the entry reader, and the CTF audit and approval (`--drand_url`) | sn `57cef96a` |
| sn: docs | `WHITEPAPER.md` §8.5, a new §8.7 and §14's UID, `VERSION2-FINAL.md` §19, the README | sn `5ce9431a` |
| sn: end to end | E-8 (`mainnet/settlement_v2_e2e_ctf_test.go`), the whole cycle on the e2e chain; `snclaim` reads the head bindings the validator reads; `validator.SettlementV2CtfAuditInput` | sn `b7a2be8a` |
| sn: follow‑ups | operator.yml's exclusion order and presence country; the CTF pool read only while capture the flag is on | sn `946efa02` |
| the notice | `mainnet/notices/2026-11-11-capture-the-flag.md`; the /mainnet notices, milestones and litepaper; both corrected for the derived hotkey's window | sn `737ccf08`, `bbab1d45`; web `ae9f35a4`, `98126d6a` |
| server: presence and census | The ctf migration (16 tables), the quarter‑hour sampler, the boundary census, `bringyourctl st ctf-outage`, metrics and alerts | server `aced6f197` |
| server: CTF driver | Close, census commitment, the wait for `ρ_k`, the draw, build, commit and finalize, then `recycle`; shadow mode; alerts and metrics | server `1cffcafa5` |
| server: API and relay | The `/sn/ctf` routes and `GET /sn/openapi.yml`, the ledger route's `kind`, `label`, `partial` and `unavailable_pools`, the multi‑pool relay, and connect's `bringyour.yml` and route check | server `6660109f9`, connect `e46ac349` |
| server: database tests | The CTF work's database tests against the applied migration, and the relay with CTF off answering old clients as before | server `fa5ff8365` |
| server: follow‑ups | With CTF off, no CTF pool is read; the `pools_unavailable` gauge | server `84999e767`, pushed as `1933335ae` |
| SDK | `Kind` and `Label`, `partial=true` reads with unavailable pools, the batched claim, the relay's per‑pool rows, `SnCtfClient`, and the gomobile, wasm and cgo bindings | sdk `089b7c3a` |
| apps | Per‑pool rows, unavailable pools, the claim minimum, Claim both, and the won‑slot line | android `547dad493`, apple `953e3932`, windows `af147705`, linux `b036df4`, ur.io (mmm) `7ef59d8ec` |
| the client route | `GET /sn/ctf/client` for a client or a network credential, with every win and whether it is claimed | sn `95bbbe57`, server `eb9ee7a25` |
| the client route's fixes | Claim states read within five seconds at one finalized block, in batches, each kept 25 s, so they never fail the answer; a network's wins by `ctf_award.network_id` (migration 963), so they outlive the reaper; a win the paying root holds less than is null, never claimed; every coldkey read | sn `d99545cc`, server `3bd154311` |
| SDK, second pass | Every unclaimed win, read with the network credential and never a reason to sign out; the largest account alone when the payer cannot pay for the batch | sdk `7387af51` |
| apps, second pass | A line for every unclaimed win, the claim minimum on any account, a `needs_gas` account still claimable, and ur.io's largest‑first claim for browser wallets | android `ab694efff`, apple `b4d0b854`, windows `28d6d088`, linux `e53ef2d`, ur.io (mmm) `4f4524b8e` |
| the guardian and R-9 | `mainnet/guardian_associate.py`: the guardian's association through the MEV shield, signed once on a Ledger; the rehearsal harness admits runtime 490, and R-9's corrected griefing checks, which passed on 490 | sn `fbb9072f`, `c6abfc9b`, `f707f657`, `87673a5f` |
| the carry's residual | The residual, `seed()`, the pinned pool hotkey and the opt‑outs in `STCtfCarry`, `sn-mainnet ctf-carry review`, R-9's griefing cases, forge CC-1 to CC-21, E-8 on the new carry; the driver's recycle around the residual | sn `5e936a0b`; server `acf2e14da`, pushed as `cf1b8dcd8` |
| old clients | Without `partial=true`, a CTF pool that cannot be read is left out and the other pools answer as before; the relay keeps claiming the operator's pool | sn `c287c43b`, server `5ea1a1a47` |
| strings | Seven keys in 28 locales | localizations `366ea17` |
| web: amendments | `https://ur.xyz/amendments.yml`, its sync and its gate | web `01651c92` |
| web: the pages | `/ctf` and the 249 `/ctf/<cc>`, the flags, the snapshot import and the SEO gates (`design/ctf/SEO.md` §6) | web `da04ba3c` |
| web: noindex | Country pages that read alike but for the name are `noindex` until they have data of their own or a local note; `design/ctf/SEO.md` records the owner's decisions | web `8085515e`, sn `23e8a078` |
| SDK, third pass | A failed network read falls back to the client token; the most accounts a payer can afford, largest first, and none sent when it can afford none; which bearer a 401 answered; `SnLedgerClaimOutcomesFor` reads a batch item under the floor as `AmountTooLow`; one turn per gas key from the nonce read to the broadcast | sdk `1b6c42eb`, `447ed899`, `ae3e494b` |
| apps, third pass | Wins read again 30, 60 and 120 s after a claim; a failed read keeps the last good lines; a network answer beats a client answer; a claim in flight belongs to the session, not a screen; the figure fixed from the press to Done; one claim at a time; one Apple session for every window | android `9aa998840`, `44bc634ba`, `1820ea290`, `129e022ea`; apple `4254667d`, `6c8daad4`, `c8627d16`; windows `0c6c3ebf`, `c234c1fa`; linux `faf9a9c`, `2286c27`, `5c3450d`; ur.io (mmm) `db41aa84b`, `fe6e60d07` |
| follow‑ups, second pass | The ledger route's record‑before‑count races; `claimed` kept from the last read when a fresh one fails; `snclaim` reads with `partial=true`; connect's spec and the SDK's comments; the docs' §8.7, §19.5 and §19.7 rows | sn `708795ba`, `e1d74972`; server `10c1e4d48`; sdk `2420817c`; connect `fc949b78`; ur.io (mmm) `e677222e5` |
| web: the note and countdown | The note that capture the flag starts with epoch 8, with a countdown, on the hub and the 249 country pages; the flags wave out of step as in the design | web `12a6cbfe`, `de80c2d8`; sn `bdfcec46`, `24d80e90` |
| web: every operator | `/ctf` combines every operator in `operators.yml` (§9.2); "Start mining" opens the miner docs | web `9c556a43`, sn `fffc4598` |
| web: wording and /mainnet | The draw as a random selection in every language, never drawing lots; the /mainnet notices collapsed, epoch 8 and capture the flag on its timeline | web `53d2c034`, `9463f2cb`, `4b6842d5` |
| apps, fourth pass | The claim reads in the order they started: an answer from before a claim's Done never replaces the read after it; Claim of a kind waits for a read that started after that kind's last Done, and nothing starts a claim from an older read; a sheet left open across its own claim's end offers no Claim from the rows it opened with | android `826deb13e`, apple `5ce25e9f`, windows `46cb24f2`, linux `dd0be47` |
| web: Gamma and the loop gate | /mainnet's Gamma milestone links ur.io's page on paying with Gamma; the redirect‑loops gate still fails a loop at once, runs a case that only ran out of time again, alone, and runs fewer cases at a time under load | web `8dbb3a97` |
| a second random source and the award cap (2026‑12‑09) | Census v2 commits the operator's draw secret, the seed mixes it with drand's round, `Build` and `Verify` take each epoch's rules from its entry, and the walk caps each award; amendment version 3, which the signing tool signs in place of version 2; the validator and `snclaim` read each epoch's rules; the server derives each secret from st.yml's `ctf.draw_secret_key`, commits it with the census, and reveals it with the root (`CAPTURETHEFLAG-DRAW-MIX.md`) | sn `cf0812ca`; server `77fc2677e` |

vault2, the provider pool's ledger and the extender pool did not change. Some of it has run only in tests:

- **On a runtime,** R-9 ran on local chains of runtimes 490 and 600 and passed (§4.6), and E-8 runs the whole cycle
  on the e2e chain, whose runtime is a set of Go fakes.
- **The ctf migrations** (the tables, and `ctf_award.network_id`) have run only on disposable local
  databases, where the database tests that cover them passed.
- **The apps** ran the unit tests that cover the change. The Android app was built with gradle at android
  `130ed4526` against an SDK library from sdk `dce4ab69`: it compiles, Hilt's graph validates, and the wallet
  tests pass. Apple's ran on an iOS simulator and macOS. The Windows app was not built here. No release was made.
- **Deployed:** the site, ur.xyz, from web `fdf20a4d` on 2026‑11‑13. On mainnet, the guardian's association of
  vault2's coldkey (§3.1), finalized at block 9,492,297. Every server part stays off until ctf.yml and st.yml turn
  it on; the server, the apps, ur.io and the validator release ship with the owner's next release.

### 11.2 Deployment plan: `E_c = 8`

The owner set `E_c = 8` on 2026‑11‑11. It is also the extender pool's first epoch, `E_x` (§8.6.7), so
extenders compete from the first CTF epoch. CTF's extender conditions use E1 and E3–E5 of the extender
census, whose shadow runs in epochs 6 and 7 exercise them.

*Update, 2026‑12‑09.* Capture the flag did not start with epoch 8; its first epoch is announced once its pool
is registered. Where this plan says the entry v2, read the entry v3, with `award cap 5 alpha` (§2.4; §12.1,
items 31 to 36). Before it is signed:

- the server, validator and `snclaim` releases that read version 3 are out, since a reader that predates it
  cannot read a file that holds one;
- st.yml's `ctf.draw_secret_key` is in the vault and the taskworker has restarted onto it, since the driver
  refuses a version 3 entry without it;
- the site's amendments gate (web `scripts/amendments-gate.mjs`) reads version 3, so ur.xyz can publish the
  file.

The launch notice and the `/ctf` pages then say that the draw mixes the operator's draw secret with drand's
round and that each award is capped (§12.1, item 36).

*The dates,* at the measured 12.0 s per block. The site's projection (ur.xyz `/mainnet`) puts each boundary a
few minutes earlier, epoch 8's start at about 2026‑11‑27 18:25Z, so the deadlines below take the earlier
time:

| Epoch | Blocks | Ends about | Root committed by |
|---|---|---|---|
| 6 | 9,499,228–9,549,627 | 2026‑11‑20 18:28Z | block 9,550,828, about 22:28Z |
| 7 | 9,549,628–9,600,027 | 2026‑11‑27 18:29Z | block 9,601,228, about 22:29Z |
| 8 | 9,600,028–9,650,427 | 2026‑12‑04 18:30Z | block 9,651,628, about 22:30Z |
| 9 | 9,650,428–9,700,827 | 2026‑12‑11 18:30Z | block 9,702,028, about 22:30Z |

- Epoch 8's earning window opens at about 2026‑11‑27 18:29Z.
- Its census is committed by block 9,651,028, about 12‑04 20:30Z. Its root is committed with the provider
  root, by about 22:30Z.
- The first CTF claims open once the auditor has approved that root and its 14,400‑block window has passed,
  about 12‑07. The approval's deadline is `end(9)`, about 12‑11 18:30Z.

*On chain and on the subnet.* No subnet hyperparameter changes, and the treasury policy (μ = 1/10, cap 32768)
stays as it is. The changes are the owner's:

1. **One timelock operation** upgrades `STSettlement2` to `STSettlement2Ctf` and registers UR's CTF pool:
   `upgradeToAndCall` with `registerCtfPool(1, maxBurn, 8)` as its call (§3.1).
   - Anyone first funds the timelock with at least the value, `maxBurn × 10^9` wei. The Safe schedules the
     operation, and anyone executes it once it is ready, 72 h later, sending no value.
   - It has to execute before epoch 8 starts, since `registerCtfPool` requires `firstEpoch > currentEpoch()`.
   - Its `maxBurn` leaves headroom over the live burn, because vault2 refunds the surplus and a burn above it
     would revert the operation. The surplus stays in the timelock: moving it out takes another 72‑hour
     operation.
   - **The execution plan,** since anyone can take the derived hotkey inside the executing block (§3.1):
     - the operation is ready days before epoch 8: the Safe schedules it by about 11‑22;
     - the execute is sent right after a block seals, with a gas limit that bounds a refused attempt's cost,
       and retried in the next block;
     - a fallback operation with first epoch 9, under another salt, is scheduled beside it, and the Safe
       cancels it once the first executes (`mainnet/BOOTSTRAP-CONTRACTS.md`, "Capture the flag upgrade").
2. **The CTF UID.** The registration pays SN25's burn and takes one of the 256 UIDs. With no owner trim, a full
   metagraph loses its lowest‑ranked UID that is not immune. The live `immunity_period` has to outlast the
   time from the registration to the first revealed CTF weight, a little over two days.
3. **The carry contract** is created through the deterministic deployment proxy after the operation, since it
   reads the pool hotkey from vault2, with 1 TAO as its seed, which it stakes on vault2's escrow hotkey as its
   residual (§4.6). Its address depends on the carry's exact build and the salt: `CREATE2(0x4e59b448…956c, salt,
   keccak256(creation code ‖ abi.encode(vault2, 4294967297)))`. In order:
   1. R-9 has passed on the runtime mainnet runs: spec version 600 today (2026‑12‑21), or whichever runs by then (§4.6).
   2. vault2's coldkey is the guardian's hotkey account already (step 0 below). The guardian makes the carry's
      coldkey, which review prints, its hotkey account too, with `mainnet/guardian_associate.py` and so through
      `MevShield.submit_encrypted`, and `getHotkeyOwner` names it. That reveals the coldkey, not the address.
      If someone else took it, the carry is created under another salt.
   3. Anyone funds the proxy's mapped account above its existential deposit, with 501 rao or more, by a native
      transfer. Without it the creation's value cannot pass through the proxy (`OutOfFund`).
   4. `sn-mainnet ctf-carry review --seed-rao 1000000000 --guardian <guardian> --from <creator>` passes: it pins
      the artifact, derives the address and the coldkey, checks the coldkey owns no hotkeys and holds no lock,
      reports any stake third parties sent it, checks both hotkey accounts, the pool hotkey's UID, the funded
      proxy and the seed, and preflights the creation
      (`mainnet/BOOTSTRAP-CONTRACTS.md`, "Capture the flag carry").
   5. The creation goes out within the CTF UID's immunity window, since the auto‑stake destination needs the UID,
      under a fresh random salt kept private until then, with the value review prints: the seed and the
      existential deposit. A failed creation reveals the salt, so a retry takes a fresh salt and a fresh review.
   6. `ctf-carry review` passes on the created carry: its code, the residual, the auto‑stake destination, both
      opt‑outs and both hotkey accounts.
   7. The amendment entry names the address after the creation (item 4).
4. **The amendment entry v2,** "from epoch 8", is signed and published during epoch 7. `E_x`'s entry v1 is due
   by the same time (§8.6.7).
5. **UR's validator** weights the CTF UID from epoch 8's first tempo.
   - It holds the stake majority, so it alone makes CTF paid (§2.3).
   - Its row becomes about pool 9/100, CTF 1/100 and the two `ur‑reserve` recipients 9/20 each (§2.1).
   - Commit‑reveal delays the new row, so the first tempos of epoch 8 still pay the old one, as they did at
     `E_s`.
6. **Partner validators need nothing for epoch 8.** Until a release of theirs supports CTF, Yuma clips their
   weights by about 1/100 of the row. `weights_version_key` is not bumped, since support is each validator's
   choice.
7. **The notice** on the mainnet timeline, with `E_x`'s. From epoch 8 the provider pool gets 9/10 of the
   providers' share instead of all of it: about 1,076.26 α instead of 1,195.84 α at epoch 4's scale. It gets
   4/10 once fleets are weighted.

No key changes: the census commitment and the CTF roots use NO 1's root signer, and the auditor set stays as
it is. One new key holds hotkey accounts only: the **guardian** coldkey, which makes vault2's coldkey, and the
carry's, hotkey accounts and never swaps them (§4.6). It is a substrate coldkey of its own, apart from the v1
coordinator's pause guardian, and it holds nothing else.

*What remains, and by when.* Every part is merged (§11.1). What remains is deployment, in this order:

0. **Now: the guardian's hotkey account on vault2's coldkey** (the owner's go‑ahead, 2026‑11‑12). The
   guardian makes vault2's coldkey a hotkey account through `MevShield.submit_encrypted`, then checks with
   `getHotkeyOwner` that it holds it: `mainnet/guardian_associate.py associate`, a dry run unless `--send`,
   which has the Ledger sign once and sends the encrypted carriers itself. It has to come before anyone
   reserves that coldkey, swaps into it or takes it: a coldkey swap into vault2 needs five days' notice and
   could stop every later pool registration, the operation's included, for good (§4.6). The account was still
   free at block 9,489,181.
1. **Before `end(6)`, about 11‑20 18:28Z: presence.** Apply the ctf migrations (the tables, then
   `ctf_award.network_id`), deploy the server parts that use them, and set ctf.yml's `presence.enabled: true`,
   so that epoch 7 is a full shadow epoch. The sampler has to be running when epoch 8 starts in any case.
2. **First: R-9 on mainnet's runtime.** It has to pass on the runtime mainnet runs, 600 today, before the Safe
   schedules the operation and before anyone creates the carry (§4.6). It passed on 490 on 2026‑11‑12 and on
   600 on 2026‑12‑21, with vault2's coldkey the guardian's hotkey account throughout. It runs again if the runtime is upgraded before
   the schedule or the creation.
3. **By about 11‑22 18:25Z: the operation is scheduled.** Anyone creates the `STSettlement2Ctf`
   implementation through the deterministic deployment proxy and funds the timelock with the value, and
   `upgrade-settlement2 review` builds the schedule and the execute. The Safe schedules the operation, with
   the fallback operation for epoch 9, under another salt, beside it. It is ready, and executed, about 11‑25,
   two days before `E_c`, and the Safe then cancels the fallback. Scheduled by about 11‑23, it still executes
   a day before, with less time to retry an execution whose hotkey was taken (§3.1).
4. **After the operation, within the CTF UID's immunity window: the carry,** in the order the owner's change 3
   above sets out: the guardian's hotkey account on the carry's coldkey, the proxy funded, `ctf-carry review`
   before, the creation with its 1 TAO seed under a fresh private salt, and the review again on the created
   carry (§4.6). Then st.yml's `ctf.carry_address` names it.
5. **Before `end(7)`, about 11‑27 18:25Z: the census and the shadow.** Set ctf.yml's `census.enabled: true`
   with `first_epoch: 7`, and st.yml's `ctf.mode: shadow`, kept until epoch 7's shadow report is published,
   about two hours after `end(7)`.
6. **Before epoch 8 starts, about 11‑27 18:25Z:**
   - the entry v2, naming the carry, signed by the owner with `cli/amendment` (`mainnet/SETTLEMENT-AMENDMENTS.md`),
     beside `E_x`'s entry v1;
   - `amendments.yml` synced to the site (`scripts/sync-amendments.mjs`) and ur.xyz deployed, which also
     publishes the notice and the `/ctf` pages;
   - UR's validator release, sn `57cef96a` or later: the split and its cede rules, the treasury row and
     replay, CTF pool resolution, `ctf: support`, the entry reader and the CTF audit. It is deployed while the
     validator is idle, with or before `E_x`'s validator release (§8.6.7, step 4), and has to weight the CTF
     UID before its immunity ends;
   - the CTF watcher units, on an archive RPC (§8).
7. **After `end(7)`: the shadow run.** The server builds epoch 7's census, draw and ledger from the real
   samples without committing anything, and publishes an unsigned report (`urnetwork-ctf-shadow-v1`), which
   the validator's audit checks with `ctf.Verify`.
8. **Before `end(8)`, about 12‑04 18:25Z: live.** Set st.yml's `ctf.mode: live` with `carry_address`. The
   driver then closes epoch 8, commits its census, draws, builds, commits and finalizes, and recycles the
   carry once each root is final.
9. **Before the first CTF claims, about 12‑07:**
   - ctf.yml's `api.enabled: true`, with its `page_url`. The ledger route and the relay read the CTF pool only
     while it is on and st.yml's `ctf` block runs the driver (§10). Enabled with the driver at `end(8)`, it
     also shows the pending CTF balances from the first root;
   - the app releases, each built on sdk `7387af51` or later, which every app's second pass needs (sdk
     `089b7c3a` brought the first). Until then old apps show a CTF account as "Pool 4294967297" and claim it
     like any pool (§10). The won‑slot lines also need the server with the client route (`eb9ee7a25`) and its
     fixes of 2026‑11‑12 (a network's wins by `ctf_award.network_id`, claim states within five seconds)
     deployed; an older server answers no wins;
   - the site's first import after epoch 8's root (about 12‑04 22:30Z), then a deploy.
10. **The extender pool** starts with epoch 8 too (`E_x`, `WHITEPAPER.md` §8.6.7). Its entry v1 is signed
    beside this one, and its validator release and server parts follow §8.6.7's own plan.

*What would move the start to epoch 9:*

- the operation not executed before epoch 8 starts. Scheduled after about 11‑24 18:25Z, it cannot be. A
  griefer who takes the derived hotkey at every attempt until then has the same effect, and the fallback
  operation then registers the pool from epoch 9 (§3.1);
- R-9 not passed on mainnet's runtime in time for the Safe to schedule the operation, which it has to precede
  (§4.6);
- the carry not created before the entry is signed, since the entry names its address;
- the entry not signed before epoch 8 starts, since the signing tool would then require epoch 9;
- the sampler not running when epoch 8 starts;
- the notice not out before epoch 8 starts.

*What would not:*

- **A shadow mismatch or a late driver.** The operator commits no census for epoch 8, so every slot carries
  (§4.7), and the first winners are drawn in epoch 9.
- **A late validator release,** as long as it lands before the UID's immunity ends. It only shrinks epoch 8's
  funding.
- **A late site deploy,** once the entry is signed in time. Until the site serves the file, validators steer
  by θ and the server's live steps wait (§2.4). That shrinks epoch 8's funding, and served after epoch 8's
  census window, it also costs epoch 8's draw.

## 12. Decisions

### 12.1 Owner decisions

*2026‑11‑11, the design:*

1. **A new pool per network operator, with its own UID**, beside the current mechanism.
2. **The shares.** Of the providers' share: provider pool 0.4, CTF pool 0.1, top‑level miners 0.5.
3. **Head cede.** While no top‑level miner is weighted, the head's share goes to the provider pool only, and
   CTF stays at 0.1.
4. **Slots.** A uniform amount to up to 5 providers and up to 5 extenders per country.
5. **Nomination.** The operator nominates candidates from its own reliability data and picks winners at
   random per country: an auction among eligible miners.
6. **Eligibility.** Online, passing the operator's checks and in the same country for at least half of the
   epoch, and active at its end.
7. **Carry.** Slots that cannot be awarded carry forward to the next epoch, so a country can build a large
   pot.
8. **Carry custody.** The carry is held by an immutable carry contract.
9. **Countries.** All 249 ISO 3166‑1 codes have slots.
10. **Units.** The IPv4 and IPv6 subnet uniqueness rules of the head and extender pools apply: all miners in
    one subnet are equivalent.
11. **Validators** do not probe the CTF pool. Each chooses whether to allocate to it.
12. **Registration.** Miners use the provider pool's registration.
13. **Claims.** The apps claim CTF rewards in the same claim flow as pool rewards.
14. **Inspection.** The pool is externally inspectable, through an API at `sn/api/operator.yml` and a flag grid
    on ur.xyz.
15. **The `/ctf` page.**
    - Flags held are countries whose ten slots were all won.
    - A role is "not fully captured" where at least one of its slots went unclaimed, so a newcomer wins by
      default.
    - The chance to win shows only where all five of a role's slots were won: the draw's exact odds,
      5/entries, or 100% at five entries or fewer.
16. **A fifth of the pot.** Each winner takes its own slot and a fifth of the pot carried into its country
    and role, and the rest keeps carrying. A lone miner in an unclaimed country takes a fifth per epoch, so
    it has to stay about five epochs to capture most of the reward.
17. **Start.** `E_c = 8`, the extender pool's first epoch too, with epoch 7 in shadow (§11.2).

*2026‑11‑12, after the owner reviewed the build:*

18. **The carry fix.** "Merge the carry fix, go ahead." The carry keeps a residual of its own on vault2's
    escrow hotkey, pins the pool hotkey as its auto‑stake destination and opts out of third‑party
    staking‑hotkey growth, and the guardian makes its coldkey a hotkey account before its creation (§4.6,
    §12.2 row 24). It replaces the first carry, which anyone could block for good (§12.4).
19. **The guardian, now.** "Urgent, on chain: go ahead." A guardian coldkey makes vault2's coldkey a hotkey
    account, sent through the MEV shield (`MevShield.submit_encrypted`), and checks that it holds it (§4.6,
    §11.2 step 0).
20. **The build's departures are accepted.** In the owner's words, "accept the updates": this document
    describes the implementation as built, and each departure from the first draft stands, with its reason
    in §12.2. They are a unit's country (row 9), the folded operation and its execution plan (row 17), no
    draw for a census that is not canonical (row 19), fleet‑bound candidates left out before the draw
    (row 20), the 8‑rao tolerance (row 21), a shortfall taken from the largest pot (row 22), the pause gate
    on census commitments (row 23), and rows 25 to 34.
21. **Country pages that differ only by name.** "Go ahead": a country page whose text differs from another's
    only by the country's name is `noindex` until it has data of its own or a local note (§9.2). It replaces
    the decision of 2026‑11‑11 to index all 249 from launch (`design/ctf/SEO.md` §2.1).
22. **Old apps during a CTF pool fault.** "Accept recommendation": a client that does not send
    `partial=true` gets the provider pool as before, without the CTF pool it cannot read, rather than an
    error (§9.1, §10).
23. **Counsel's review.** "Accepted, pass on this": the launch does not wait for counsel's review of the
    questions `design/ctf/SEO.md` §3 raises.
24. **The won‑slot line shows every unclaimed win.** It "should show for all unclaimed wins", not only the
    latest draw's (§10).
25. **One auth for every app.** "We want all the apps to have the same auth and functionality as much as
    possible": `GET /sn/ctf/client` accepts a client token or a network token, and every app, ur.io
    included, shows the won‑slot line (§9.1, §10).
26. **External wallets.** "Claim the largest if not enough gas for both sounds correct": a wallet that cannot
    pay for the batch claims the largest account alone (§10).
27. **The claim minimum everywhere.** "Below the claim minimum" shows on any pool account under the minimum,
    lone or not, in every app, as Android does (§10).
28. **An auction.** "We should call it an auction": this document calls capture the flag an auction. Its
    technical terms stay as they are: the census, the draw, the drand seed and the chance to win.
29. **Every operator, on the page.** "Every network operator participates as part of the protocol", and
    "ur.xyz should aggregate across all network operators as a default rule": the `/ctf` pages combine every
    operator of the operator list, sum what adds up and show each operator's own odds (§9.2).
30. **Start mining opens the miner guide.** "I prefer we actually link to the start mining docs", which "can
    mention URnetwork as an easy alternative to mine from an app": the pages' Start mining links open
    `/docs/miner`, and the guide names URnetwork's apps, with a link to ur.io (§9.2).

*2026‑12‑09, a draw that does not rest on drand alone (`CAPTURETHEFLAG-DRAW-MIX.md`):*

31. **A second random source.** "Build now, in parallel": the census commits the operator's draw secret, the
    seed mixes it with drand's round, and the root reveals it (§4.3, §4.4), from a version 3 entry (§2.4).
32. **The award cap.** "5 α": a winner takes at most 5 α from one draw, and the rest stays in its pot (§4.5).
    The version 3 line states `award cap 5 alpha`.
    - *Clarified 2026‑12‑25, "Yes, 5 per win":* the cap holds for each win. A client that wins as provider and as
      extender in one epoch has two awards, each of at most 5 α, so up to 10 α together.
33. **A block hash later.** "Not now; before a second operator": a later block hash of a proof‑of‑work chain
    joins the draw, by a new version of the entry, before a second network operator is admitted (§12.3).
34. **Version 2 is not signed.** The signing tool refuses version 2 lines, so capture the flag starts under
    version 3. Readers still read version 2.
35. **The draw secret's key.** "New vault key": st.yml's `ctf.draw_secret_key`, held in the vault only, from
    which the server derives each epoch's secret.
36. **The notice.** "At CTF launch": the launch notice and the `/ctf` pages describe the mixed draw and the
    cap when capture the flag starts.

### 12.2 Resolved in this design

Rows 9, 17 and 19 on record where the build departed from the first draft. The owner accepted every one of
them on 2026‑11‑12 (§12.1, item 20).

| # | Question | Resolution | Why |
|---|---|---|---|
| 1 | How is CTF divided across NOs? | By each validator's own pool weights `ŵ_n` | It needs no CTF measurement, and it follows demand and quality like the pool. |
| 2 | Where does an empty CTF channel's share go? | To pool and head 4 : 5, each ceding to the other when empty | That is today's behaviour whenever CTF is absent. |
| 3 | How does a validator choose? | A `ctf` setting, `support` in the sample config | The user's "support it or not". Yuma makes it a stake‑majority choice. |
| 4 | How are the split and `E_c` fixed? | A signed amendment entry v2, not a successor policy | A new policy hash would leave every payout consent outside the new epochs' domain. |
| 5 | Which on‑chain identity? | The vault2 pool `2^32 + n`, through an `STSettlement2` upgrade | One UID, no fake operator, and the consents' NO domain stays the same. |
| 6 | What sets the uniform amount? | Fresh funding ÷ 2,490, with the remainder by slot order | Returned carry pays only what it is owed. |
| 7 | How is a pot paid? | A fifth to each winner per epoch, and the rest carries | Owner decision (§12.1, item 16). It replaces an earlier even split among the epoch's winners. |
| 8 | Who is excluded? | Head‑bound clients, non‑Public providers, the NO's own networks, duplicate addresses | One tier per client, public coverage only, and no self‑dealing (E3–E5). |
| 9 | Which country for a unit? | Its lowest candidate client id's, one country per client per role. The census keeps each candidate's own country, and the draw places the unit | A unit is one ticket, and the auditor can check the rule from the census. |
| 10 | Can one client win both roles? | Yes | Every miner can be a provider and an extender (§8.6 decision 9). |
| 11 | How is the draw kept honest? | The census committed on chain, then a drand round at least 60 s later; from version 3, mixed with the operator's draw secret, which the census commits and the root reveals | The candidates are fixed before randomness exists, and drand cannot be biased. The secret keeps the draw unpredictable even to someone who could compute drand's rounds early (§12.1, item 31). |
| 12 | What if no census is committed? | No draw, and everything carries | Withholding gains the operator nothing. |
| 13 | What if the carry is late? | Pending awards, paid when it returns (§4.5) | A winner never loses its pot to a delay. |
| 14 | What does the census publish? | Candidates' client ids, units and countries. Coldkeys only for winners, counts for exclusions. | The audit needs no more. |
| 15 | Does anyone check CTF roots? | The auditor's arithmetic and draw audit, needed for finalization | vault2 requires approval. This is not probing. |
| 16 | Where are the routes documented? | `/sn/ctf` in `sn/api/operator.yml`, mapped by the conformance test | As `competition.yml` is. |
| 17 | How does the pool register through the timelock? | One operation that upgrades and registers, with the hotkey derived at execution. It is ready days early, its execute is retried, and a fallback operation for the next epoch is scheduled beside it (§11.2) | It saves 72 h, and a hotkey named 72 h ahead could be registered first by anyone. The derived hotkey is still known once its parent block is sealed, so anyone can take it inside the executing block (§3.1). |
| 18 | Is Kosovo included? | No | XK is not an ISO 3166‑1 code, and the server refuses unnamed codes. |
| 19 | What if a committed census is not canonical? | No draw for that epoch, as with none committed (§4.3, §8 check 1) | The commitment is write‑once, so refusing the root would leave the epoch, and every root after it, unbuildable. |
| 20 | What if the census lists a fleet‑bound candidate? | It is left out before the draw, by the chain's bindings, which the builder and the auditor read alike (§4.4) | Refusing a root with a bound winner cannot be repaired: a committed census cannot be rebuilt. |
| 21 | How much rounding does the walk tolerate? | Two cycles', 8 rao, and a partial return writes off as much (§4.5) | With one cycle's 4 rao, rounding left owed at a root's end never shrank, and pending awards piled up for good. |
| 22 | What if returned carry credits more than the epoch's funding? | The shortfall comes from the pots, the largest first, then pending awards (§4.5) | It is at most a few rao. Without it, `F_k` could go negative, and with no fresh funding pending awards never paid. |
| 23 | Does a pause stop census commitments? | Yes, and the window does not wait: a pause across it means no census, so no draw, for that epoch (§3.1, §4.7) | Pause stops settlement, as it stops closes, commits and finalization (`VERSION2-FINAL.md` §4.3, S5). |
| 24 | How can third parties be kept from blocking the carry's claims for good? | The carry keeps a residual of its own on vault2's escrow hotkey, seeded from the TAO it is created with by its own `addStake`, pins the pool hotkey as its auto‑stake destination, and sets the runtime's opt‑out of third‑party staking‑hotkey growth. `seed()` restores a residual root's sweep cleared. A guardian coldkey makes the carry's coldkey and vault2's hotkey accounts (§4.6) | Both hotkeys the carry's claim and move land on stay on its list, which the runtime then admits whatever the list's length. The opt‑out keeps the list short. A coldkey that is a hotkey account can be neither swapped into nor reserved, so no swap can merge into either coldkey or hand them hotkeys, and no reservation can delay the carry. The seed is outside money, so the ledger's carry owed is unchanged. The escrow hotkey cannot be pinned like the pool hotkey: a destination needs a UID, which the escrow hotkey lost to pruning. |
| 25 | How does X3 read an extender's activations? | They must all be in one country, and in `c` only for a record without a derived location (§4.2) | Activations carry GeoLite2's country. Requiring every one in `c` would exclude every extender whose derived country GeoLite2 places elsewhere, while a change between activations is the move the rule is for. |
| 26 | What is the unit of a provider the verify model never pins? | The /29 of its live IPv4 address, else the /48 of its IPv6 address, unpinned (§4.2) | Behind a shared IPv4 address no family is its alone, so the model pins nothing, and P4 still needs its address to keep the lowest client id. |
| 27 | When is the census built? | Once the end boundary is final, and only within 50 minutes of the end. Past that there is none, and every slot carries (§4.3) | It reads the end boundary's state as it stands then, which a later read would not give, and it leaves the driver more than half of the commitment window. |
| 28 | Who sends `recycle`? | The server's CTF driver, with the root key that sends the pool's commits, once each root is final. While vault2's list is full without the pool hotkey it first frees an entry with `absorbStake`, up to eight tries an attempt, and it retries until the recycle lands. With no residual it alerts with the TAO a `seed()` needs and retries hourly; it never sends `seed()` itself (§4.6) | The driver already runs the pool's settlement with that key and knows when each root is final, and a refused recycle leaves the carry account claimable. A seed costs TAO, so a person decides to send it. |
| 29 | Where does the draw's pulse come from? | drand's HTTP relays: four for the server, one for the validator and for `snclaim` (§4.4) | The pulse verifies against quicknet's key from any source, so no relay is trusted. Reading the chain's Drand pallet is a later option. |
| 30 | What does the watcher read for fleet bindings? | What the validator reads: the `FleetBound` events and `bindingAt` at each drawn epoch's boundaries, from an archive RPC (§8) | The builder, the validator and the watcher then draw alike, and a pruned node fails loudly instead of drawing from a short scan. |
| 31 | How does a ledger entry name its pool, and what is a pool that cannot be read? | `kind` `pool` or `ctf`, with a `label`. `unavailable_pools` names an unreadable pool only with `partial=true`. Without it a CTF pool that cannot be read is left out, and any other pool's fault is a 502 (§9.1, §10) | From `E_x` the operator's pool pays extenders too, so it is no provider pool. A client that predates the field never sees a list it cannot draw: it keeps the operator's pool's balance during a CTF pool fault (§12.1, item 22), and it never takes a partial list of the other pools for a whole one. |
| 32 | When do the ledger route and the relay read the CTF pool? | Only while capture the flag is on: st.yml's `ctf` block in `shadow` or `live` mode, and ctf.yml's `api.enabled` (§10) | With it off no fault of the CTF pool can reach a client. It is the one switch that stops every CTF read reaching clients. |
| 33 | How does the page get its data? | From a snapshot of `GET /sn/ctf` taken after each epoch's root is committed and built into static pages, not a five‑minute refresh. Big pots start at twenty slot amounts (§9.2) | Every figure is then in the HTML that search engines read, and the data changes only when a root is committed. A fixed 5 α would show no big pot for about ten epochs. |
| 34 | How does a validator steer before it has the entry, or with `ctf: off`? | By θ until it has verified the amendments file once, as with no price sheet. From `E_c`, with `ctf: off` or no CTF pool, by 4 : 5 (§2.1, §2.3) | An unknown entry gives no basis for the three shares. `off` empties only the CTF channel; the split is still the entry's. |

### 12.3 Later options, not open questions

These are only options, each needing its own signed entry:

- ASN units for both the extender pool and CTF;
- a cap on pots, or a release of territories' pots to countries with winners;
- per‑country slot counts;
- a derived‑location requirement for large pots;
- a wind‑down rule for ending CTF, which must say where the outstanding pots go, since CTF α can leave only
  through CTF accounts;
- CTF pools for operators other than UR;
- a later block hash of a proof‑of‑work chain as a third input to the draw, which the owner wants before a
  second operator is admitted (§12.1, item 33).

### 12.4 Open questions

None. The last one: third parties could fill the first carry contract's staking‑hotkey list with about 128
small transfers, before its first claim or between claims, after which vault2's claims to it would be refused
for good, and the pots and pending awards would never return. On 2026‑11‑12 the owner adopted the fix
(§12.1, item 18): the residual, the pinned pool hotkey and the opt‑outs of §4.6, with the guardian's hotkey
accounts (item 19). What remains is the owner's to do, in §11.2's order:

1. **The guardian, now.** The guardian, a coldkey of its own that never swaps the hotkeys it holds, makes
   vault2's coldkey its hotkey account, through `MevShield.submit_encrypted`, checked with `getHotkeyOwner`
   (§11.2, step 0). Whoever associates vault2's coldkey first holds that hotkey account, and a coldkey swap
   into vault2 could stop every later pool registration (§4.6). At block 9,489,181 it was still
   free.
2. **The carry's creation,** once R-9 has passed on the runtime mainnet runs: the carry's coldkey made the
   guardian's hotkey account, the proxy funded, the 1 TAO seed, a fresh private salt within the CTF UID's
   immunity window, and `ctf-carry review` before and after (§11.2, item 3).
