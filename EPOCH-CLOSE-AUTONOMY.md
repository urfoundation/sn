# SN25: every epoch closes itself

Written 2026-12-15 after the owner's rule of
12-15 ~05:10Z, verbatim: **"we need each epoch to be able to close itself without requiring a deploy or any config/vault
update"**.

It takes stock of everything in the SN25 epoch close path (deposit, root commit, statement, payout and price) that today
needs a deploy, a configuration or vault change, or a person's signature, per epoch or every few epochs. It then gives a
design that removes each one, says where an owner signature is truly needed and how to make it rare, gives a proof plan
and an ordered implementation plan, and lists the decisions only the owner can make.

Inputs: the 12-14 epoch close review (RC1-RC7, A1-A9, B1-B5, C1-C9), the held price entries note, the make-up policy
and the treasury renewal kit (operator documents, not in this repo), sn `mainnet/CAP-SAFE-HARBOR.md`, `mainnet/ROOT-WINDOW.md`,
`mainnet/SETTLEMENT-AMENDMENTS.md` and `mainnet/DEPOSIT-PRICES.md`, and three read-only code reviews of server
`c4de1756d`, sn `e26400b2`, web `12e0a157`, warp `0befb85` and xops main. Line references are at those commits. Chain
facts were read on 12-15 ~05:20Z from the public RPC (read-only `eth_call`).

**Nothing here changes the 12-18 close.** Code that touches the close stays on pushed branches until after the 12-18
freeze (18:00-23:00Z; no taskworker roll 14:00-18:00Z). Only this document is merged.

## 1. Summary

**What still needs a person.** Most of the close already runs by itself: the price entry in force carries forward with no
expiry, amendments carry forward, the root window is read from the chain, per-epoch egress keys and capture-the-flag
secrets are derived automatically, and the funder buys each deposit's α from USDC. What still needs a person:

- **Per incident, and it keeps happening (3 of the last 7 roots):** a missed root makes the next deposit unpriceable, and
  only an owner-signed zero-price entry plus a site deploy ends it (A1). A zero-demand epoch does the same, because the
  server commits no root for it (A3, found here). A build defect needs a code fix and a roll inside a 4-hour window (A4).
  Each loss then needs a hand-built make-up (A8).
- **Per epoch while the current rules stand:** the next priced entry is held and published by hand after the root (A2),
  and the shadow rehearsals, watchers, freezes and break-glass rules are armed by hand for each window (A7).
- **Every few epochs, with no advance warning today:** the validator's treasury approval (about every 10 epochs; the live v2
  window ends 12-17 04:48Z and the v3 install is being retried today), the operator gas policy (yearly, plus lifetime
  caps), the coordinator's campaign deposit cap (51 more cap deposits), and the funding wallets and signer gas (B1-B6, A5,
  A6). When one lapses the close stops, or the pool loses its weight, with nothing said.

**The design in one line each.**
- A1, A2, A3: **sign the cap safe harbor once** (amendment v5, built and merged in sn `1ab10c7b`; the server half is
  SVC1216's). A missed, late or skipped root then costs no weight; one standing priced entry stays in force; no more
  bridges or held entries.
- A4: a **two-day window** (decided, one Safe call), a **scheduled shadow close** from the taskworker days before each
  boundary, and **quarantine-and-commit** near the window's end, so a defect never needs a deploy inside the window.
- A7: watch work becomes code: the shadow close runs from the taskworker, freezes read the commit-window gauge, and a
  standing break-glass replaces the per-epoch rule.
- A8: with v5 a missed root needs no make-up; the rest use the operator top-up (ready 12-19) from a pre-funded reserve.
- B1-B6, A5, A6: **one signature covers many epochs**, every standing authority reports its horizon, and alerts fire 60
  days (or 8 epochs) and 14 days (or 2 epochs) ahead, with no configuration. The first of those gauges and rules are built
  on branches today (§8).

**Built today (§8):** sn `feat/epoch-close-autonomy-1215` (a 12-epoch proof test, test-only), server
`feat/st-close-horizons-1215` (horizon gauges for the operator gas policy and the campaign cap, with a dashboard panel),
warp `feat/sn-close-horizons-1215` (two alert rules). None is merged.

**The owner decides (§7):** ten questions, each with a recommendation. The biggest: sign v5 as soon as its readers run;
retire held entries after that; the treasury approval's window length; pre-fund N epochs of deposits; and the
quarantine-and-commit semantics.

## 2. Inventory

Cadence: **per epoch**; **per incident** (on a failure, which happened in 3 of the last 7 epochs); **per N** (every N
epochs, a standing authority); **once**. "Who" is who acts today. Evidence is `repo:path:line` at the commits above.

### 2.1 Per epoch or per incident

| # | Step | Cadence | Needs today (kind, who) | When it is missed | Evidence |
| --- | --- | --- | --- | --- | --- |
| A1 | **A zero-price bridge after a missed root.** Epoch e's deposit is priced from e−1's usage statement, which exists only if e−1's root committed in its window. | per incident (e7→e8, e9→e10) | **Signature** (owner, Ledger EIP-191) + sn commit + web sync + **web deploy** (ur.xyz serves `price.yml` as a static file) | The pool has no weight for all of e (`zero_pool_weight_after_root_window`); about 3 days each time until the bridge; lost share then needs a make-up | sn `demand/pricesheet/pricesheet.go:81-94` (carry forward), `:393-395` (append only); sn `validator/release_deposit_usage_v2.go:368-373` (pending/unavailable); server `controller/st_ledger_v2_usage.go:666-671,694`, `controller/st_demand.go:417-424` (blocked); web `web/nginx/nginx.conf.j2:599-630`; review RC2 |
| A2 | **Hold and publish the next priced entry by hand** once the root commits (entry 11 on 12-18; zeros 12-14 held) | per epoch while MAKEUP-POLICY §5 stands | A person checks the root, then sn commit + **web deploy** (~30-40 min) | Early: a miss costs the next epoch too. Late: the epoch stays zero-priced (no buyback) | `HELD-PRICE-ENTRIES.md`; `MAKEUP-POLICY.md` §5; web `ur.xyz/scripts/sync-price.mjs:9-19,246-256` |
| A3 | **A zero-demand or zero-capture epoch gets no root.** The server concludes the commit "skipped" when the funded total does not exceed the finalized total, or when no usage is eligible (`ErrStLedgerV2NoRoot`). With no root there is no statement, so the next priced deposit blocks. *Found by this review.* | per incident (none yet on mainnet) | Today only the A1 bridge ends it | Self-perpetuating: no weight → zero capture → skipped root → the next deposit blocks again. No missed-window alert fires, because a skip counts as committed; since the 12-15 roll SnEpochStepSkipped warns on the skip and SnEpochDepositBlocked pages once the deposit blocks | server `controller/st_ledger_v2_driver.go:669-671,684-685`, `controller/st_ledger_v2_builder.go:21-24`, `controller/st_ledger_v2_driver.go:430-431` (a skip counts as committed); proof: sn `validator/epoch_close_autonomy_test.go` (control run, decision 9) |
| A4 | **A defect in the close that needs a code fix** (build time limits e3, e7; revoked binding e9) | per incident | **Deploy**: a server build (~29 min) + a gated roll inside a 1,200-block (~4 h) window; a per-epoch **break-glass sudo rule** (xops) | The root misses → A1 | review RC1; server `taskworker/work/st_ledger_v2_work.go:32-33,54-58`; xops `main/ansible/playbook-epoch1218-breakglass.yml:1-14` |
| A5 | **Funding each deposit.** The funder buys the epoch's α from USDC (Jupiter, bridge, stake), up to `conversion.max_usdc_per_epoch` (6,000) | per epoch automatic; **per N** a person refills USDC and SOL | **Owner transfer** of USDC (and SOL) to the funding wallet | `refuse` rows every 15 min and an Error log. Until 12-15 nothing paged (epoch 7 was unweighted all week, 11-20 to 27); since the 12-15 taskworker roll the failing deposit rows page through SnEpochStepFailing after 20 minutes, but only once the money is already short: **no advance warning** | server `controller/st_demand.go:577,593-599,692-693`; sn `demand/funder.go:27-32`; server `controller/st_controller.go:4690`, `taskworker/work/st_work.go:64` |
| A6 | **Signer gas.** The root signer and the deposit signer pay TAO for every close, commit, finalize and deposit | per N | **Owner transfer** of TAO | Every signature fails; the close stops. No balance gauge exists | review R:350; an operator security review (0.99 and 0.24 TAO on 12-0x) |
| A7 | **Per-window watch work**: shadow-close rehearsals and the 12-18 runner armed by hand on an operator machine; date freezes written into the deploy kits; a per-epoch break-glass rule on a Main host | per epoch | Agent and human **config** each epoch | Ops land in windows (RC5: 11-20, 11-27, 12-11); a missed rehearsal hides a defect until the window (RC1) |; build `all/deploy-rollout.zsh:27-30,230-277` (validator-idle gate only, no freeze); xops `playbook-epoch1218-breakglass.yml` |
| A8 | **Make-ups** for lost share and missed deposits | per incident | Owner: Safe schedule (Ledger) + 72 h timelock + buy + transfer + absorb + execute. After 12-19: buy + transfer (owner) + `topUp` (operator key) | Providers lose the share (L8 stayed unpaid 10 days) | sn `evm/src/STSettlement2PhaseC.sol:55-60`; `MAKEUP-POLICY.md` §7, §10; sn `evm/src/STSettlement2TopUp.sol:51-72` |
| A9 | **Payout holds** list their epochs in st.yml | per epoch while a hold continues | **Vault** (st.yml `payout_holds[].epochs`) | The hold lapses; a malformed block refuses every new root | server `controller/st_ledger_v2_payout_hold.go:37-47` |

### 2.2 Standing authorities, every N epochs

| # | Authority | Horizon now | Needs at renewal (kind, who) | When it lapses | Evidence |
| --- | --- | --- | --- | --- | --- |
| B1 | **Validator treasury production approval** (`valid_through_native_epoch`) | v2 ends native block 9,739,882 (**12-17 ~04:48Z**). v3 is signed (window to block 10,231,642, ~2027-02-23, mid epoch 20); its joint install stopped 12-15 05:04Z and is retried at 10:01Z. Renewals run about every 68 days (~10 epochs) | **Signature** (owner, Ed25519) + **vault** (3 files and the st.yml pin) + **config** (xops `sn_validator_config` → validator-vN.yml) + **deploy** (validator restart, then every api process) | Steering fails, and after 10 failures the validator exits; the xops stopgap then keeps UID 1's weights in reserve mode (pool UID 67 at about 10%). The api refuses validator uploads (503/403) | sn `validator/recycle_production_approval.go:59-64`, `validator/release_submit_v2.go:633-641`, `validator/release_steer.go:1059,1246`, `validator/validator_upload_runtime.go:131-142`; xops `main/ansible/group_vars/validator.yml:21,165-187` (stopgap `reserve` row, UID 67 at 14563 of 145633); renew-v3 `INSTALL.md` |
| B2 | **Operator gas policy** (st.yml `operator_gas_policy`), signed by an independent approver | `valid_until_unix` is 2027-10-08 in the go-live template (the live revision's value is in the vault and was not read); lifetime caps 50 TAO (revision 1) and 10,000 attempts (template) | **Signature** (independent approver) + **vault** (st.yml) + **config** (`operator-gas-authority.yml` pin) + restart | Every deposit, v2 close, commit and finalize signature is refused | server `st_operator_gas_policy.go:39,44-46,200-201`, `controller/st_transaction_gas_policy.go:31-95`, `model/st_transaction_gas_model.go:333-347`; server `local/sn25golive/sn25-mainnet-gas-params.json` |
| B3 | **Coordinator campaign deposit cap**, the lifetime limit on every deposit | 156,000 α, 3,000 reserved (chain, 12-15): **51 more 3,000 α deposits**, through about epoch 61 (~2027-12) | **Safe** `schedulePolicy` (owner, Ledger; no timelock) | A deposit past it reverts; the pool has no weight that epoch | sn `evm/src/STCoordinator.sol:514,527`; sn `mainnet/DEPOSIT-PRICES.md` §3; sn `validator/release_deposit_price.go:126-136` |
| B4 | **Coordinator policy versions** | at most 64; each `schedulePolicy` uses one | Safe | No further schedule possible | sn `evm/src/STCoordinator.sol:23` |
| B5 | **Any validator configuration change** | the approval binds the whole config hash (only the approval reference is blanked) | **Signature** (Ed25519) + config + restart | A changed config is refused at startup | sn `validator/treasury_policy.go:133-144` |
| B6 | **A subtensor runtime upgrade** | per chain upgrade | Renewal unless `runtime_successor_profile` admits it | Steering stops | sn `mainnet/VALIDATOR-PRODUCTION-RUNTIME.md:58-70` |

### 2.3 Once, not per epoch (listed so they are not mistaken for per-epoch steps)

- **The v5 cap safe harbor line** (owner, EIP-191 once) after its readers run: the validator release, the server (SVC1216),
  snclaim and the site's gate (on web main since `e9f6bbab`). From epoch 12 at the earliest.
- **The v4 egress line** (once) and verify.yml `egress_epoch_keys_from_epoch` (once).
- **The 14,400-block root window** (one Safe `schedulePolicy`, no timelock), after a validator release from sn `2b062a79`+.
- **The top-up upgrade's execute** (owner, from 2026-12-19 00:23:48Z).
- **st.yml `deposit_epoch_cap_rao`** must be at least the entry's cap (per cap change).
- **Settlement pages by Slack @channel and email**: done 12-15 04:22Z.

### 2.4 Already self-closing (no action)

The price entry in force carries forward with no expiry or recency check (sn `pricesheet.go:83-94`;
`validator/release_deposit_price.go:87-89`); amendments carry forward (sn `amendment/file.go:135-170`); the root window is
read from each epoch's coordinator policy, by the contract, the validators, the server and the alerts (sn
`mainnet/ROOT-WINDOW.md`; warp `grafana/alerting/sn-epoch-steps.yml:18-24`); per-epoch egress keys are `crypto/rand`
(server `model/verify_egress_epoch_key_model.go:8-12`); each epoch's capture-the-flag secret is an HMAC of one key (server
`controller/st_ctf_draw_secret.go:8-13`); a late-published priced entry re-prices the open epoch within 15 minutes (server
`controller/st_deposit_late_entry.go:27,74-107`); the funder buys α each epoch within its budget.

## 3. Design, item by item

The test for every item: **N consecutive epochs close with no deploy, configuration or vault change and no signature
between them** (§5). Where a signature must stay, it covers many epochs and its lapse is announced weeks ahead and has a
safe default.

### A1, A2. Price: one standing entry, no bridges

- **Mechanism.** Sign the v5 cap safe harbor line once. From its first epoch a deposit of exactly the cap is compliant
  while the source root is not committed (inside its window or after a miss), weighted by the last verified usage within 8
  epochs, and stays compliant once the statement verifies (sn `mainnet/CAP-SAFE-HARBOR.md` §2). The server sends the cap at
  the boundary (server branch `feat/cap-safe-harbor-1214`, SVC1216's; `controller/st_cap_safe_harbor.go`).
- **Then:** publish one priced entry and leave it in force. It carries forward with no expiry, so there is **no
  per-epoch price signature**. Held entries, the zero insurance entries 12-14 and MAKEUP-POLICY §5's hold rule become
  unnecessary (decision D2). A missed root costs only a week of payout delay: the next root pays the missed epoch.
- **A standing price formula?** Not needed now. Every priced epoch so far owed more than the 3,000 α cap, so the cap is
  the price; a formula changes nothing while that holds. If the owner later wants the α price to follow TAO, the
  deterministic form is an entry priced in TAO and converted at the subnet pool's α/TAO price at the decision's pinned
  block. That is a new entry format, a validator release and one signature; it is not proposed now.
- **Where a signature stays:** a price change (rare, by choice). **Lapse default:** none; the entry never lapses.
- **Cost to know:** under v5 the server deposits exactly the cap every priced epoch, before the root commits, whatever
  the usage owes (the proof in §5 asserts it). That is what UR pays today; if usage ever prices well below the cap, the
  rule can wait ~30 minutes for the root first (decision D6).

### A3. Zero-demand and zero-capture epochs

- **With v5:** a skipped root is "not committed", so the next deposit goes at the cap and is weighted by the last verified
  usage. The loop is broken after one epoch, as long as a verified epoch exists within 8. The proof covers it (§5).
- **Without v5 (today):** it needs the A1 bridge. Until v5 is signed, keep the held zero entries as the backstop.
- **Alerts:** since the 12-15 taskworker roll the skip warns (SnEpochStepSkipped: its reasons are not benign skips) and
  the blocked deposit pages (SnEpochDepositBlocked). Nothing more is needed once v5 is in force.
- **Not proposed:** committing an empty root for a no-allocation epoch. It changes the ledger's carry rules (sn §6.4) and,
  with the cap sent at the boundary, saves nothing.

### A4. A defect never needs a deploy inside the window

1. **Two-day window** (decided 12-14): one Safe `schedulePolicy` to 14,400 blocks from epoch 12 or 13, after a validator
   release from sn `2b062a79`+ (`mainnet/ROOT-WINDOW.md`). A fix that exists 4 minutes late (epoch 9) is in time.
2. **Scheduled shadow close (review B5), server-only:** the taskworker runs the read-only `st v2-shadow-close` path
   (server `bringyourctl/st_ledger_v2_shadow.go`, merged `9268d6174`) at B−72 h, B−24 h and B−4 h, records the result and
   per-phase durations, and pages if it fails or projects more than 60 minutes of work in the window. Its reads run under
   the shadow close's own statement and time bounds and off the commit window, and must not hold a long snapshot on Main: it reads the usage precompute's rows where it can. This replaces the operator-machine
   rehearsals.
3. **Quarantine-and-commit (review C4):** near the window's end, if the full build still fails, commit a valid root with
   the failing rows set aside, and pay them in the next root. Nothing is lost: the next cumulative root covers them.
   Needs the owner's agreement on the payout semantics (decision D9).
4. **Row-level invariants degrade, not fail:** a divergent binding row (epoch 9) is quarantined, not fatal, under the
   same rule.
- **Signature:** none. **Lapse default:** with v5, even a root that misses costs no weight.

### A5, A6. Funding and gas: runway, not per-epoch transfers

- The funder already buys each deposit automatically. What a person does is refill USDC, SOL and signer TAO.
- **Mechanism:** pre-fund N epochs (decision D7) and report the runway, in epochs, of each wallet: USDC (and SOL) at the
  last epoch's conversion price, α already held on the deposit hotkey, and TAO for the root and deposit signers at the
  trailing per-epoch gas use. Warn below 3 epochs, page below 1.5, from the same horizon report as §8's gauges (C3 in the
  review). Server-only, no decision for the gauges themselves.
- **Funder failures already page** since the 12-15 taskworker roll (failing deposit rows, SnEpochStepFailing). The
  runway gauges add the warning epochs before, which is what removes the scramble.
- **Signature:** the owner's transfers stay the owner's (owner 12-14: trades and transfers stay with the owner); they
  become one refill every N epochs, announced epochs ahead.

### A7. Watch work becomes code

- **Shadow close:** from the taskworker (A4.2).
- **Freeze as code (review C2):** the deploy kit (build `all/deploy-rollout.zsh`), the Main restart and migration kits,
  MinIO restarts and vault deliveries refuse to start from B−2 h until the epoch's commit is confirmed, reading the
  existing `urnetwork_st_publish_step_*` deadline series or chain time. No per-epoch dates.
- **Break-glass:** with a two-day window, the shadow close and quarantine, a per-epoch sudo rule should not be needed.
  If the owner wants one anyway, make it standing and narrow: the same two commands, the current epoch only, inside its
  own window, the binary's digest checked (decision D8).

### A8. Make-ups only when something else failed

- With v5, a missed root costs no weight, so most make-ups disappear. What remains: an unfunded or refused deposit
  (A5), an approval lapse (B1).
- After the top-up upgrade (ready 12-19), a make-up is buy, transfer, `topUp`: no Safe step, no 72 h wait, no Ledger.
- **For no human step at all:** the owner keeps a make-up reserve of one cap (3,000 α) as stake on the deposit hotkey
  under the operator's own wallet, and the server tops up automatically, within MAKEUP-POLICY §4's budget, by
  `transferStake` to vault2's coldkey and `topUp`. That is a transfer by the operator key, so it is the owner's call
  (decision D5). Anything over budget goes back to the owner.

### A9. Payout holds

A hold should name its own end (an epoch or a condition) once, not list every epoch. Server-only, low priority; holds
are rare.

### B1. The treasury approval: one signature per long window

- **Facts.** A successor may extend the window freely: the continuity rule constrains neither `ValidThrough*` nor the
  census age (sn `validator/production_authority_history.go:261-345`), and no policy caps the window's length (sn
  `validator/configure.go:42,251` defaults to 30 days; `validator/setup_command.go:42` to 365 days). The approval binds the whole config hash, so each
  renewal adds a history entry, changes the config and needs a restart (§2.2 B5).
- **Options.**
  - (a) **One long window per signature**, for example 12 months, renewed once a year with the existing kit. No code.
  - (b) **A pre-signed ladder**: the owner signs several successors in one sitting (each binds its predecessor's bundle,
    so they are signed in order), and the validator switches to the next by itself at the predecessor's end. One install
    for several windows, but a validator and api change, and the same exposure as one long window, because every
    pre-signed approval is usable.
  - **Recommended: (a)** at the next renewal (due before ~2027-02-16), with the window the owner chooses (decision D3).
    The window is a dead-man's switch on the owner's authority; a ladder gives no security a long window lacks.
- **Decided (D3, owner 12-15):** the next renewal, due before ~2027-02-16, signs a **12-month** window.
- **Visibility (built on branches, not merged):** the taskworker cannot read the approval; the api loads it with its
  upload lane. sn `ValidatorUploadDeployment.ApprovalWindow()` reports the loaded approval's window (it copies the signed
  values and grants nothing), and every api process serves
  `urnetwork_api_reserved_upload_approval_valid_through_timestamp_seconds` (the newest native head's chain time plus 12 s
  a block to the approval's last block), `_native_block` and `_native_epoch` (the signed values, so a renewal can confirm
  that every api process loaded the new pin), on the api dashboard. warp `SnTreasuryApprovalNear` warns 60 days ahead and
  `SnTreasuryApprovalCritical` pages 14 days ahead (and after a lapse), on the earliest end any api process serves, so a
  process left on the old pin after a renewal keeps them firing until it restarts. xops `health.py` could also report the
  validator's own reading.
- **Lapse default, and it is the safe one:** when the window ends the validator stops steering (it signs no weights), the
  api refuses its uploads, and the xops stopgap keeps UID 1's weights in reserve mode, with the pool at about 10%. Nothing
  else stops: the deposit, the root, the statement and payouts go on; only the pool's share falls until a renewed approval
  is installed on the validator and every api process has restarted onto its pin. A lapse is not an outage.

### B2. The operator gas policy: years, not months

- At the next revision, set `valid_until_unix` and the lifetime caps for at least two years of closes at the observed
  rate (41 signed transactions by early December, against 50 TAO and, in the template, 10,000 attempts; decision D4).
- **Built today:** its expiry and both lifetime caps are gauges, with a panel and two alert rules (§8).
- **Lapse default:** none possible: no signature, no close. Hence the early pages.

### B3, B4. The campaign cap and policy versions

- Raise the campaign cap once to cover about two years (104 epochs × 3,000 α ≈ 312,000 α beyond what is reserved), in
  the same Safe call as the root window if the review tool can change both, otherwise in the next one (decision D10).
  Each call uses one of the 64 policy versions, so combine where possible.
- **Built today:** remaining cap deposits are a gauge with alerts at 8 and 2 epochs (§8).

### B5, B6. Configuration and runtime changes

Both stop steering by design, and neither stops the close. The safe default is the same as an approval lapse: the
validator signs no weights, and the xops stopgap keeps UID 1's weights in reserve mode (pool at about 10%) until the
cause is fixed.

- **B5, any change to the validator's configuration.** The approval signs the whole configuration hash (only its own
  reference is left out), so a changed configuration is refused at startup ("approval names a different complete
  configuration") and the validator does not run.
  - *Announced by* the validator health pages (SnValidatorUnitInactive, SnValidatorProgressDown, SnValidatorRestarted).
  - *Avoid it:* batch configuration changes into the yearly renewal, and load a rendered configuration with the release's
    own loader before any restart, as the renewal kit's verify step does.
  - *No early gauge:* the api loads only its own pin, never the validator's live configuration, so it cannot see B5
    coming. That needs a check in the validator's deployment that refuses the restart when the loader refuses the
    rendered configuration, or a validator health gauge of the loaded configuration hash against the approval's.
- **B6, a subtensor runtime that `runtime_successor_profile` does not admit** (a changed consumed interface, or a raised
  transaction version no review covers). The validator holds steering and says why once a minute; trails, settlement
  and the audit keep running. The api's upload lane refuses the validator's uploads until the api admits the runtime too.
  - *Announced* before enactment by SnRuntimeUpgradePending (the runtime upgrade watch). After enactment
    `SnValidatorApiRuntimeNotAdmitted` pages when no api process admits the live runtime for 5 minutes. It names the
    spec and transaction version, from `urnetwork_api_reserved_upload_native_runtime_admitted`, and a process restart
    does not reset it. The validator's own steering pages also fire.
  - *Fix:* the existing allowlist process: review the runtime, add its tuple, and ship the validator and the api
    together, with the fleet runtime authority document.

## 4. Where an owner signature stays

| Authority | Signer | Why it must stay | Today | Proposed | When it lapses |
| --- | --- | --- | --- | --- | --- |
| Price entry | Owner, Ledger EIP-191 | It sets what operators pay and validators audit | per bridge, plus held entries | **only on a price change** | Never lapses |
| Settlement amendments (v4, v5) | Owner, Ledger EIP-191 | They change settlement rules for every reader | — | **once each**; an entry stays in force until a later one of its kind, so no future lines need pre-signing | Never lapse |
| Treasury approval | Owner, Ed25519 | Bounded authority for the validator's treasury steering | every ~68 days | **once a year** (D3) | The stopgap keeps UID 1's weights (pool ~10%); paged 60 and 14 days ahead |
| Operator gas policy | Independent approver, Ed25519 | Bounded spending by the operator's hot keys | ~yearly | **every two years**, caps sized to match (D4) | The close stops; paged 60 and 14 days ahead (built) |
| Coordinator policy (root window, campaign cap) | Owner Safe | On-chain parameters | per raise | **once for two years** (D10) | Deposits revert; paged 8 and 2 epochs ahead (built) |
| Make-ups | Owner (Safe, transfers) | Moves the owner's α | per incident | **rare** with v5; automatic within budget from a reserve if D5 | — |
| Funding refills | Owner transfers | Moves the owner's funds | per N | **per N, announced** (D7) | The deposit is refused; paged 3 and 1.5 epochs ahead (planned) |

## 5. Proof plan

**P1: a 12-epoch validator proof (built, sn `feat/epoch-close-autonomy-1215`).**
`validator/epoch_close_autonomy_test.go` runs one validator through twelve consecutive decision epochs on the cap safe
harbor's fixture, with live gathering, the pure measurement verifier and replay at every audit. Nothing it reads changes:
one signed price entry, one signed v5 line, one release configuration, byte-identical before and after. The epochs hold
a root committed late in its window (3), a missed root (5), an epoch over the cap (7), a **zero-demand epoch with no root**
(8), and **two misses in a row** (10, 11). The operator sizes each deposit by the server's v5 rule and never re-sizes it.
- `TestEpochCloseAutonomyTwelveEpochsCloseWithNothingChanged`: all 48 audits (start, late in and after the source window,
  end) are compliant and weighted by the last verified usage; every decision epoch from 2 deposits exactly the cap.
- `TestEpochCloseAutonomyWithoutTheSafeHarborEachMissCostsTheNextEpoch` (the root cause): without the line, decisions 4,
  6, 9, 11 and 12 lose their weight.
- `TestEpochCloseAutonomyTheOldBridgeNeededASignaturePerMiss`: a zero bridge restores one epoch only with two more signed
  entries.

**P2: a 12-epoch server proof (after SVC1216 lands the safe harbor's server half; server-only, no decision).** A DB test on
the v2 driver's fake chain (`controller/st_ledger_v2_fake_test.go`) runs the real deposit chain and epoch step for 12
epochs with the v5 line held, the builder failing past one window and one epoch with no eligible usage. It asserts that
every epoch's close, commit (or skip), statement and deposit rows conclude without retries piling up, that the cap goes
out for the epochs after the miss and the skip, that `StConfig` and the stored price sheet and amendments are unchanged
between epochs, and that no close horizon crosses a threshold.

**P3: end to end.** Extend sn `mainnet/settlement_v2_e2e` (`TestSettlementV2E2ETenEpochsThenOneClaim`, a geth EVM that
jumps epochs) with deposits and the validator's deposit audit, plus the missed-commit drill; then the review's game day
(C7) on the sn rehearsal node.

**P4: production.** A ledger of real epochs, one line per boundary from epoch 12: deploys of taskworker, api, validator
or web, vault and config commits, Safe or Ledger actions, and whether any was needed for the close. **Target: 10
consecutive epochs (13-22) with none needed.** Owner-scheduled renewals land outside the windows and are announced by the
horizon pages.

## 6. Implementation plan, in order

**Now to 12-18 23:00Z (freeze): nothing that touches the close merges or deploys.**
1. This document (merged). The sn proof, the server horizon gauges and the warp rules on pushed branches (§8).
2. Not this agent's: SVC1216 lands the sn lock bump, the safe harbor's and the top-up's server halves; the peer's
   validator release carries the v5 and window readers; the v3 treasury install (retry 12-15 10:01Z; hard stop 12-17
   04:48Z).

**12-18 23:00Z to 12-25 (epoch 11):**
3. Owner: sign the v5 line from epoch 12 (D1), and the v4 line. Site sync and a web deploy (one-time).
4. If root 10 commits: publish entry 11 as planned; it becomes the standing entry (D2). Void the held zeros once v5 is
   in force.
5. Owner: the Safe `schedulePolicy` for 14,400 blocks from epoch 12 or 13, with the campaign raise if combinable (D10).
6. Merge the server horizon gauges (taskworker roll) and the warp rules (grafana deploy), after merged-tree tests.
7. Merge the sn proof test.

**By epoch 13 (01-08), server-only, no decision:**
8. Scheduled shadow close in the taskworker (A4.2).
9. Funding and gas runway gauges, and funder errors as pages (A5, A6), with warp rules.
10. Freeze as code in the deploy kits (A7), in build and xops.
11. The treasury approval's window as a gauge: sn accessor, api gauge, warp rule, xops health check (B1).
12. P2, the server's 12-epoch proof.

**January:**
13. Quarantine-and-commit (A4.3), once D9 is answered.
14. The automatic make-up from a reserve, if D5 is yes.
15. Treasury renewal with the window from D3, before ~2027-02-16.
16. P3 and the game day; P4's ledger runs from epoch 12.

## 7. Decisions for the owner

Each is one question, with a recommendation.

- **D1. Sign the v5 cap safe harbor line from epoch 12** as soon as the validator release, the server, snclaim and the
  site gate read it? *Recommended: yes*, during epoch 11 (12-18 23:00Z to 12-24). It ends the bridges and held entries.
- **D2. Once v5 is in force, keep one standing priced entry and retire held entries,** the held zeros 12-14 and
  MAKEUP-POLICY §5? *Recommended: yes.*
- **D3. The treasury approval's window at the next renewal (due by ~2027-02-16):** 12 months, or keep ~68 days?
  *Recommended: 12 months*, with pages 60 and 14 days ahead; a pre-signed ladder adds code and no security.
- **D4. The operator gas policy's next revision:** valid at least two years, with lifetime caps sized for two years of
  closes? *Recommended: yes*, at the next revision; nothing is urgent (template valid to 2027-10-08).
- **D5. Automatic make-ups:** may the server top up within MAKEUP-POLICY §4's budget, with no go, from a reserve of one
  cap the owner keeps on the deposit hotkey? *Recommended: yes.* Over budget stays the owner's.
- **D6. Under v5, keep sending the cap at the boundary every epoch,** or wait ~30 minutes for the root and size from the
  statement when it arrives? *Recommended: keep the cap* while usage prices above it; revisit if it falls below 80%.
- **D7. Pre-fund N epochs of deposits** (USDC and SOL for the funder, TAO for both signers), with runway pages at 3 and
  1.5 epochs? *Recommended: N = 4* (about 11,500 USDC at $0.958 per α, the price when the cap was set).
- **D8. Break-glass:** retire the per-epoch sudo rule after 12-19, or replace it with a standing one (same two commands,
  current epoch only, inside its window)? *Recommended: retire it* once the two-day window and the scheduled shadow close
  run; until then, standing and narrow.
- **D9. Quarantine-and-commit:** near the window's end, commit a valid root without the rows that fail and pay them in
  the next root? *Recommended: yes.* Nothing is lost, and a defect no longer needs a deploy in the window.
- **D10. Raise the campaign deposit cap once for two years** (about 312,000 α beyond what is reserved), in the same Safe
  call as the root window if the review tool allows? *Recommended: yes.*

## 8. Branches made today

None is merged. Close-path code merges only after 12-18 23:00Z, with merged-tree tests.

| Repo | Branch | What | Tests |
| --- | --- | --- | --- |
| sn | `feat/epoch-close-autonomy-1215` (pushed, `5388f688`) | P1: `validator/epoch_close_autonomy_test.go`; the deposit usage fixture lists history per run. Test-only | the three tests pass with the cap safe harbor and deposit usage suites; the full validator suite under `nice` (see the handoff) |
| sn | `feat/epoch-close-price-1215` (pushed; contains `5388f688`) | P1 extended: in decisions 4, 6, 9, 11 and 12 the safe harbor's own audit keeps the weight; a second control deposits the cap at every boundary with no line and is refused in the same audits; a zero-capture epoch is covered as a miss is; the miner's amendment reader reads the v4 and v5 lines; D2 in `mainnet/DEPOSIT-PRICES.md` and `mainnet/CAP-SAFE-HARBOR.md` §9. Test and docs only | `TestEpochCloseAutonomy*` (five tests; with the safe harbor's predicate disabled, the three that need it fail), `TestV2AmendmentsReadTheCapSafeHarborAndEgressLines`, the full validator suite |
| server | `feat/st-close-horizons-1215` (pushed, `bad2ff2ea`) | `controller/st_close_horizon_metrics.go`: `urnetwork_st_close_horizon_timestamp_seconds` (operator gas policy end), `_remaining_ratio` (its lifetime liability and attempt caps), `_remaining_epochs` (campaign cap), served from the sync turn's step report every 10 minutes; `model.StOperatorGasLifetimeUsed`; taskworker panel 218 | root cause `TestStCloseHorizonMetricsReadTheSettlement` (DB, test database) fails on origin/main (no series) and passes on the branch; `TestStCloseHorizonReport`, `TestStCloseHorizonCollector`, `./grafana` (with coverage and `TestStCloseHorizonPanelShape`), `TestBuildsForDarwin`, taskworker/work `TestSt*` (554 s) and controller `TestStPublishStep*`, `TestStCloseHorizon*`, `TestStEpochStep*`, `TestStOperatorGas*` and `TestStDeposit*` (68 DB tests, 744 s), all against the test database |
| warp | `feat/sn-close-horizons-1215` (pushed, `28366e6`) | `grafana/alerting/sn-close-horizons.yml`: SnCloseHorizonNear (warn: 60 days, a quarter of a cap, 8 epochs) and SnCloseHorizonCritical (page: 14 days, a twentieth, 2 epochs), service `sn-settlement` | `TestSnCloseHorizonRulesShape`, `TestSnCloseHorizonEvaluate` (promtool 3.5.0), the warp grafana package |
| sn | `feat/treasury-window-accessor-1215` (pushed) | B1, B6: `ValidatorUploadDeployment.ApprovalWindow()` (the loaded approval's window, read-only) and `ValidatorUploadAdmission.NativeStatus()` (the last native head read and whether its runtime is admitted); §3 B1, B5, B6 text | `TestValidatorUploadApprovalWindowReportsTheLoadedApproval`, `TestValidatorUploadNativeStatusFollowsTheRefreshes`, `TestValidatorUploadNativeStatusNamesSuccessors`, and the package's upload and runtime tests |
| server | `feat/treasury-window-gauge-1215` (pushed) | `api/reserved_upload_authority_metrics.go`: `urnetwork_api_reserved_upload_approval_valid_through_timestamp_seconds`, `_native_block`, `_native_epoch` and `urnetwork_api_reserved_upload_native_runtime_admitted{spec_version,transaction_version}` per api process; api dashboard panels 140-143; the sn lock moves to the sn main commit that carries the accessor | `TestReservedUploadAuthorityMetrics*`, `TestSnReservedAttemptUploadReportsItsNativeStatus`, `TestApiDashboardShowsTheValidatorAuthorityTheLaneHolds`, `./grafana` (with coverage), `./local/source-graph` |
| warp | `feat/treasury-window-alerts-1215` (pushed) | `grafana/alerting/sn-validator-authority.yml`: SnTreasuryApprovalNear (warn, 60 days), SnTreasuryApprovalCritical (page, 14 days), SnValidatorApiRuntimeNotAdmitted (page, 5 minutes), service `sn-validator` | `TestSnValidatorAuthorityRulesShape`, `TestSnTreasuryApprovalEvaluate`, `TestSnValidatorApiRuntimeNotAdmittedEvaluate` (promtool 3.5.0), the warp grafana package |
