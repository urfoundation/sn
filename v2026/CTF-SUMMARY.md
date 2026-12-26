# Capture the flag on the live settlement: `STSettlement2CtfTopUp`

**For the internal peer review.** This note summarizes the contract change that lets capture the flag (CTF,
`CAPTURETHEFLAG.md`) start on the settlement coordinator as it runs today, with the operator top-up kept. Nothing
described here has been sent, scheduled or signed: every on-chain step is the owner's, through the 72 h timelock.
Please send feedback on the open questions in §7, and anything else you find.

- Branch: `feat/ctf-topup-impl-1221`, merged to `main` with `--no-ff` (the merge commit is in the commit log).
- Target: CTF's first epoch E = 13 (block 9,852,028, about 2027-01-01 19:00Z); fallback E = 14 (block 9,902,428).

## 1. What changes and why

The `STSettlement2` proxy (`0xB5e3e23CD1A733410d769b0C95e1c4CA25e821b0`) has run the operator top-up
implementation, `STSettlement2TopUp` (`0x0187474c997f7e7367EDcE1c2D282BaD2C188faE`), since 2026-12-19. That is
phase C plus `topUp`/`topUpTarget`, which let a pool's deposit signer add its operator's own alpha to the pool's
next unfunded epoch.

The CTF upgrade written in November, `STSettlement2Ctf`, is built on phase C. It restates phase C (phase A's
`registerOperatorPool` and `commitDistribution` are not virtual) and so has no `topUp`. Upgrading to it now would
silently remove the top-up, and `upgrade-settlement2 review` already refuses that.

`STSettlement2CtfTopUp` (`evm/src/STSettlement2CtfTopUp.sol`, ~100 lines) closes the gap:

```solidity
contract STSettlement2CtfTopUp is STSettlement2Ctf {
    // + topUp(noId, epoch, minAmount), topUpTarget(noId)   -- STSettlement2TopUp's, plus one refusal
    // + event OperatorTopUp, errors TopUpBelowMinimum, TopUpAccountingMismatch   -- identical signatures
    // no storage
}
```

- It inherits `STSettlement2Ctf` unchanged; `STSettlement2Ctf`'s source does not change.
- It restates the top-up's two functions line for line. Inheriting them is not possible: `STSettlement2TopUp`
  inherits phase C, and phase C and `STSettlement2Ctf` both declare phase A's state.
- One behavioural addition: `topUp` and `topUpTarget` refuse any id from 2^32, the CTF pools' ids
  (`NoIdOutOfRange`, `STSettlement2Ctf`'s error).
  - A CTF pool is funded by its UID's emission and the carry's return (`CAPTURETHEFLAG.md` §4.5, §4.6), never by a
    top-up.
  - The ledger counts fresh funding and recycled carry separately, and a top-up would be a third kind.
  - Without the check, a CTF id would pass `pools(id).registered` and the next-epoch check, then revert inside the
    v1 coordinator's `operatorAt` (`UnknownOperator`). Or it would succeed if a v1 operator were ever registered
    at that id.
  - The owner's timelocked `assignSurplus` still serves every pool.

The upgrade and the CTF pool's registration go out as one timelock operation, as `CAPTURETHEFLAG.md` §3.1 planned:
`upgradeToAndCall(STSettlement2CtfTopUp, registerCtfPool(1, maxBurn, E))`, with value `maxBurn × 10^9` wei.

## 2. Function by function, against both parents

Legend:
- **=**: the same selector, the same code path (restated or inherited);
- **+**: new to that parent;
- **Δ**: changed behaviour.

| Function / event / error | vs `STSettlement2Ctf` | vs `STSettlement2TopUp` (live) |
| --- | --- | --- |
| `initialize`, `setAuditors`, `auditors`, `quorum`, `auditorSetVersion`, `v1Coordinator`, `vault`, `receive` | = (inherited) | = (Ctf restates phase A's) |
| `settlementAt`, `closeOperatorEpoch`, `approveDistribution`, `finalizeDistribution`, `approvalCount`, `hasApproved` | = | = |
| `registerOperatorPool` | = | Δ refuses `noId ≥ 2^32` (`NoIdOutOfRange`): Ctf's change |
| `commitDistribution` | = | Δ for a CTF pool id, the root signer is the operator's: Ctf's change |
| `assignSurplus`, `recordV1Sweep`, `v1Sweep` (phase C) | = | = |
| `registerCtfPool`, `commitCtfCensus`, `ctfCensus`, `ctfSettlementAt`, `ctfPoolId` | = | + Ctf's |
| `topUp(noId, epoch, minAmount)` | + | = except Δ: `noId ≥ 2^32` reverts `NoIdOutOfRange` first |
| `topUpTarget(noId)` | + | = except Δ: `noId ≥ 2^32` reverts `NoIdOutOfRange` |
| `upgradeToAndCall`, `proxiableUUID`, `owner`, `transferOwnership`, `renounceOwnership`, `UPGRADE_INTERFACE_VERSION` | = | = |
| events: `AuditorsSet`, `DistributionApproved`, `V1SweepRecorded`, `Upgraded`, `Initialized`, `OwnershipTransferred` | = | = |
| event `CtfCensusCommitted` | = | + |
| event `OperatorTopUp(uint256 indexed, uint256 indexed, bytes32 indexed, uint256, address)` | + | = |
| errors: phase A's, `NotV1SweepRoot`, `V1SweepAlreadyRecorded` | = | = |
| errors `NoIdOutOfRange`, `InvalidCensusHash`, `CensusAlreadyCommitted`, `BlockHashUnavailable` | = | + |
| errors `TopUpBelowMinimum(uint256,uint256)`, `TopUpAccountingMismatch()` | + | = |

The ABI is exactly the union of the two parents' ABIs (Go `TestCtfTopUpArtifactIsCtfAndTopUpTogether`), so:
- the existing stabi bindings serve the proxy whole: `STSettlement2` is the Ctf ABI, and `STSettlement2TopUp` holds
  what the top-up adds;
- every reader's selectors and event topics are unchanged: the validator, the server's `V2OperatorTopUp` mirror
  and the CTF watcher.

**Sizes:** runtime 13,669 B (EIP-170 margin 10,907), initcode 13,883 B.

## 3. Storage layout, before and after

| Slot | Live (`STSettlement2TopUp`) | After (`STSettlement2CtfTopUp`) |
| --- | --- | --- |
| 0 | `v1Coordinator` | same |
| 1 | `vault` | same |
| 2 | `_auditors` (array) | same |
| 3 | `quorum` | same |
| 4 | `auditorSetVersion` (uint64) | same |
| 5 | `_approvalCount` mapping | same |
| 6 | `_approved` mapping | same |
| 7–49 | `__gap` (uint256[43]) | same |
| 50 | `_v1Sweeps` mapping → `V1Sweep {uint64 epoch; bytes32 payoutRoot; bytes32 artifactHash}` | same, member for member |
| 51 | (unused) | `_ctfCensuses` mapping(noId ⇒ mapping(epoch ⇒ `CtfCensus {bytes32 censusHash; uint64 blockNumber}`)) |
| ERC-7201 | OpenZeppelin `Ownable` and `Initializable` (version 1) | same |

The new contract declares no storage, so its layout is `STSettlement2Ctf`'s. The upgrade writes no slot. Slot 51 is
empty on the live proxy, and is first written by `commitCtfCensus`.

**The layout tests:**
- **The pin.** `evm/layout/STSettlement2CtfTopUp.json`, checked by `scripts/test-solidity-static.sh` against
  `forge inspect` like the other four pins. It must equal `STSettlement2Ctf`'s pin entry for entry and type for
  type. It must also extend the live `STSettlement2TopUp` pin by exactly one entry, at the slot after its last,
  with every live type's encoding, size, key, value and members unchanged. Only a type's label may differ, since
  it names the struct's declaring contract.
- **Go.** `TestSettlement2CtfTopUpLayoutExtendsTheLiveTopUp` asserts the same from the JSON pins. The gate's census
  tests (`TestSolidityStaticGate*`) run the script with stand-in tools and require it to analyze 14 roots and fail
  on a changed or missing CtfTopUp layout.
- **forge CTU-1.** Upgrades from the top-up implementation with live-like state: auditors v2, a half-approved
  pending root, a v1 sweep record and a top-up already assigned. Every word of slots 0–51, the sweep and census
  entries, an auditor array element and both ERC-7201 slots must be unchanged.
- **forge CTU-2.** Reads each slot by name through the proxy, the mapping entries included.
- **Mainnet fork MF-1.** The same 54 words on the live proxy, before and after the real timelock operation.

## 4. The upgrade path

**Governance, read on chain on 2026-12-21:**
- The proxy is owned by an OpenZeppelin 5.6.1 `TimelockController`, `0x5529dfe070f73A96C14b5aFCf4fb3DdeA6122fAc`.
  - Its minimum delay is 259,200 s (72 h).
  - From its whole event history, `PROPOSER_ROLE` and `CANCELLER_ROLE` are held by the governance Safe alone.
  - `EXECUTOR_ROLE` is held by `address(0)`, so anyone may execute a Ready operation.
  - `DEFAULT_ADMIN_ROLE` is held by the timelock itself.
- The Safe, `0x56F4Dad575576CC0B679FEf52899630f9F605418`, is SafeL2 1.4.1, 1-of-1, with no modules and no guard.
  Its single owner signs with a Ledger by sending `execTransaction` itself (an approved-hash signature).

**Steps.** Every step is the owner's except where anyone may act; each is previewed by `sn-mainnet
upgrade-settlement2 review`, which neither signs nor sends:
1. **Create the implementation (anyone).** It goes through the deterministic deployment proxy
   (`0x4e59b44847b379578588920cA78FbF26c0B4956C`), CREATE2 salt 0, so its address follows from the creation code
   alone. The review prints the creation call and the expected runtime code hash, and refuses any other code at the
   address.
2. **Fund the timelock (anyone).** It must hold the value, `maxBurn × 10^9` wei, which it pays to the proxy at
   execution. vault2 burns at most `maxBurn` rao for the CTF UID, and the refund of the surplus returns to the
   timelock.
3. **The Safe schedules the operation (owner).** It is `schedule(proxy, value,
   upgradeToAndCall(impl, registerCtfPool(1, maxBurn, E)), 0, salt, delay)`, with E = 13 under salt 0, and beside
   it the fallback with E = 14 under salt 1.
4. **After the delay, anyone executes it.** It must land before E starts, because `registerCtfPool` requires
   `E > currentEpoch()`.
5. **The Safe cancels the operation not used.** Once E = 13 has executed, the E = 14 fallback can only revert,
   since vault2 already holds the pool.

**Review tool changes** (`mainnet/evm_v2_upgrade.go`):
- An artifact that declares both the CTF and the top-up functions is now accepted, as "capture the flag with
  operator top-up". Before this change it was refused as "no reviewed implementation".
- It takes the same flags and builds the same folded call as `STSettlement2Ctf`'s artifact.
- It may replace the running top-up implementation. `STSettlement2Ctf`'s artifact still may not.
- Neither a phase C artifact, nor a top-up artifact, nor `STSettlement2Ctf`'s may later replace it.

## 5. Invariants and risks

- **The top-up is preserved.**
  - `topUp`/`topUpTarget` behave as the live implementation's for every provider pool id, with the same event and
    errors.
  - The whole TU-1…TU-19 suite reruns on the new implementation.
  - On mainnet's runtime, a state-override `eth_call` gives the same `topUpTarget(1)`, and the same `topUp` refusal
    (`NothingToAbsorb`), as the live implementation.
  - `topUp` still writes no proxy storage, and can only add: vault2 never lowers funding, and the call checks that
    the escrow's live stake and `escrowAccounted` each grow by exactly the absorbed amount.
- **Access control.**
  - Owner-only: `upgradeToAndCall`, `registerCtfPool`, `registerOperatorPool`, `assignSurplus`, `recordV1Sweep` and
    `setAuditors`. The owner stays the timelock.
  - `topUp` is open only to `operatorAt(noId, currentEpoch()).depositSigner`, while that operator is active.
  - `commitDistribution` and `commitCtfCensus` are open only to the epoch's root signer.
  - Initializers are disabled on the implementation, and the proxy cannot be initialized again (CTU-3, TU-18).
  - Pause (`whenNotPaused`, the v1 coordinator's flag) stops `topUp`, `commitCtfCensus`, closes, commits and
    finalizes, as before.
- **Reentrancy.**
  - The proxy has no guard of its own, as in both parents. vault2 is `nonReentrant` on every mutating entry.
  - A runtime callback inside a top-up's absorb cannot re-enter a close (`Reentrancy`), nor `topUp`
    (`Unauthorized`: the runtime is no deposit signer).
  - A callback inside the CTF registration cannot re-enter a close either (CTU-7).
  - `registerCtfPool`'s refund goes to `msg.sender`, the timelock, only after vault2's call has returned.
- **The derived hotkey and execute griefing.**
  - The CTF hotkey is `keccak256(proxy, poolId, block.number, blockhash(block.number − 1))`, known only once the
    parent block is sealed.
  - Someone who sees the execute pending can take that hotkey inside the same block. vault2's registration then
    fails and the execute reverts; the operation stays Ready, and the next block derives another hotkey.
  - Mitigations: the execute is sent right after a block seals, with a bounded gas limit, and the fallback
    operation for E + 1 stands beside it. A zero parent hash is refused (`BlockHashUnavailable`).
- **The open executor and the UID's immunity.**
  - Anyone can execute a Ready operation, so the operation's ready time is the earliest the CTF UID can be
    registered.
  - SN25's immunity period is 21,600 blocks (72 h). The validator weights the CTF UID only from E's first tempo.
  - So the owner's schedule uses a delay longer than 72 h, making E = 13 ready about 55 h before E.
  - The E = 14 fallback is likewise ready only in its own window. Scheduled with the minimum delay, a third party
    could execute it days early: the pool would register for E = 14, and E = 13 would be blocked.
- **Carry griefing and R-9.** The carry contract (`STCtfCarry`) and vault2 are unchanged.
  - The known griefing surfaces are in `CAPTURETHEFLAG.md` §4.6: third-party fills of the staking-hotkey lists,
    coldkey-swap reservations, root's sweep of the residual, and vault2's list held full.
  - They are handled by the residual, the pinned auto-stake destination, the opt-outs, and the guardian's hotkey
    accounts on vault2's and the carry's coldkeys.
  - The CC suite reruns with the new implementation at the proxy.
  - Rehearsal R-9 qualifies the carry, BLOCKHASH and the griefing cases on a real runtime (a local node of
    upstream's `v600`, mainnet's spec). It passed on spec 490, and on 2026-12-21 on spec 600 (sn `9ab17783`;
    `scripts/runtime-rehearsal/README.md`, "R-9 on runtime 600"), with `STSettlement2Ctf` and, through
    `RUNTIME_REHEARSAL_CTF_IMPLEMENTATION=STSettlement2CtfTopUp`, with this implementation installed over
    `STSettlement2TopUp` as on mainnet: it passed on the tested commit `3a57f92b` in 571.8 s (upgrade, census, carry,
    griefing). On the real node, the creation took 3,040,138 gas and the folded upgrade 1,607,526 gas.
  - Spec 600 takes coldkey swaps at once (announcements answer `Deprecated`), and still refuses a swap into a
    hotkey account (`NewColdKeyIsHotkey`), which the guardian's associations rely on. Gas on 600 is higher than on
    490: a close +23,750, a recycle +72.5k; the server's limits (estimate + 1/5) cover it.
  - `registerCtfPool` is byte-for-byte `STSettlement2Ctf`'s logic. A state-override `eth_call` on mainnet's
    runtime 600 ran the whole folded call: a fresh derived hotkey registered within a 0.02 TAO ceiling (§6).
- **What does not change:** vault2 (immutable), the v1 coordinator, `STCtfCarry`, `STSettlement2Ctf`'s source, the
  stabi bindings, and the server and validator readers.

## 6. Tests and results

On the merged tree (Foundry 1.7.1 `4072e487`, solc 0.8.24, Cancun, via-IR, the release lock's pinned
OpenZeppelin and forge-std commits):

| Suite | Result |
| --- | --- |
| **forge, everything** (`forge test`, with the fork tests enabled) | 70 suites, **1,063 passed, 0 failed, 0 skipped** |
| `V2SettlementCtfTopUp.t.sol`: CTU-1 to CTU-7 (CTU-5 fuzzed, 256 runs) | 8/8 |
| `V2SettlementCtfTopUpRegression.t.sol`: TU-1…TU-19, CS-1…CS-16, CT-1…CT-6, the carry's CC suite, phase A's S suites, SC-1…SC-17 and TL-1…TL-6, all on the new implementation | 10 suites, 167/167 |
| `V2SettlementCtfTopUpMainnetFork.t.sol`: MF-1, MF-2 on a fork of mainnet at block 9,769,689 | 2/2 |
| The parents' own suites (`V2SettlementTopUp*`, `V2SettlementCtf*`, `V2CtfCarry`), unchanged except for the implementation hooks | all pass |
| Go `mainnet`: the upgrade, CTF, top-up, owner-call, timelock, carry and CTF e2e tests, including the new UP-12 (`TestCtfTopUpUpgradeFromTheTopUpImplementationKeepsTopUp`) and UP-13 (`TestCtfTopUpArtifactIsCtfAndTopUpTogether`) | 26/26 (54 subtests) |
| Go `sim-testnet`: the static gate's census (14 roots) and the four layout tests, including `TestSettlement2CtfTopUpLayoutExtendsTheLiveTopUp` | 6/6 |
| A mutation of the pin (the census moved to slot 52) | caught by the layout test |
| R-9 on a local spec-600 node (upstream `v600` image), with this implementation over `STSettlement2TopUp` | pass, 571.8 s (4/4 parts) |
| A state-override `eth_call` on mainnet's spec-600 runtime: the folded call for E = 13 and E = 14 with a 0.02 TAO ceiling, from the timelock | succeeds; controls (no code, a 1-rao ceiling, the Safe as caller, a started epoch) revert |

The tested commit is the branch head `3a57f92b` (tree `7908ca74`), which merged `origin/main` `9ab17783` before
the test run. The CTU-5 and CTU-7 fixes in it are test-only. In the first full run, both tests read state between
a prank and the call under test.

The implementation's creation code hashes to `0xd0d4f8e95e757060559ee9eb0910d7aeba693910e4b73a724fd58e2a2001592d`.
Its CREATE2 address through the deterministic deployment proxy with salt 0 is
`0x4399C43F0c8d5cd82633DE9e48ed272b3A5f930D`, and its runtime code hash is
`0xac42191e5d7dce8d92ea3d77c3606c023341a41499ddb9935fb7242b7f9835d2`. The same environment rebuilds the live
`STSettlement2TopUp`'s creation hash `0xbe4eef3a…89bd` exactly.

**To reproduce** (from a clean sn checkout with `evm/lib` populated per `evm/README.md`):

```sh
cd evm
forge build --sizes src/STSettlement2CtfTopUp.sol           # runtime 13,669 B
jq -r .bytecode.object out/STSettlement2CtfTopUp.sol/STSettlement2CtfTopUp.json | cast keccak   # creation hash, §6
forge test                                                   # the full suite; MF-* skip without an RPC
forge test --match-path 'test/V2SettlementCtfTopUp*'         # the new suites only
SN_MAINNET_FORK_RPC="$EVM_RPC" SN_MAINNET_FORK_BLOCK=9769689 forge test --match-path test/V2SettlementCtfTopUpMainnetFork.t.sol -vv
cd ..
go test ./mainnet -run 'TestCtfTopUp|TestCtfUpgrade|TestUpgradeSettlement2'
# sim-testnet is Linux-only; on Linux:
go test ./sim-testnet -run 'TestSolidityStatic|TestSettlement2.*Layout'
```

**The fork test (MF-1, MF-2)** forks mainnet's EVM at a pinned block. It runs the owner's exact route against the
live proxy, timelock and Safe:
- the implementation is created through the factory;
- the timelock is funded;
- the Safe's owner sends `execTransaction(schedule)` for E and for the fallback;
- after the warp, a stranger executes.

Only the runtime's staking and neuron precompiles, which no fork can execute, are replaced by the suite's mocks.
The escrow position and its lock are seeded from the node's own answers at the fork block (`vm.rpc`).

## 7. Open questions for the reviewer

1. **The CTF-id refusal in `topUp`/`topUpTarget`.** Is refusing CTF ids right, rather than allowing an operator to
   top up its own CTF pool? Our reasoning is in §1. A CTF top-up would need the ledger's §4.5 accounting to learn a
   third funding source.
2. **Inheritance or restatement.** The contract inherits `STSettlement2Ctf` and restates only the two top-up
   functions. Would you rather it restated everything into one flat file, as `STSettlement2Ctf` did with phase C?
   We chose inheritance, so `STSettlement2Ctf`'s reviewed source stays the reviewed source.
3. **`maxBurn`.** The owner's kit uses 0.02 TAO, 40 × the current SN25 burn of 0.0005 TAO, which is at
   `MinBurn`.
   - The surplus stays in the timelock until another 72 h operation moves it.
   - A burn that rises more than 40× before the execute would revert it, and only the fallback with a new
     operation could recover.
   - Is the headroom right?
4. **R-9 coverage.** R-9 on spec 600 ran with this implementation over the top-up one (§5). It covers the
   registration, the census, closes and the carry, but no `topUp` on the real runtime; `topUp`'s runtime calls
   (`absorbStake`, `assignSurplus`) are vault2's, the same ones the live top-up implementation makes since 12-19.
   Is that enough?
5. **Ready windows.** The ready time for E = 13 is ≈ E − 55 h. Is that a good balance between the 72 h immunity
   (the validator weights the CTF UID only from E) and the time to retry a griefed execute (≈ 55 h)? So is
   E = 14's equivalent ready time.
6. **Fork-test fidelity.** The fork test mocks only the two precompiles. Is that enough, beside the
   state-override `eth_call` on the real runtime, or should the e2e also run against a local spec-600 node (the R-9
   harness)?

## 8. Owner steps and timeline

**Prerequisites before the schedule** (`CAPTURETHEFLAG.md` §11.2; the owner's command kit is kept outside this
repository):
- R-9 passes on spec 600: done (§5).
- This review's feedback is addressed.
- vault2's coldkey is the guardian's hotkey account: confirmed on chain on 12-21.

**The latest schedule for E = 13 is about 2026-12-28 19:00Z.** With the 72 h minimum delay, an operation scheduled
on 12-29 19Z would only be ready as epoch 13 starts, when `registerCtfPool` refuses a started epoch. The kit
schedules by 12-28 18:00Z, leaving at least a day to retry a griefed execute. The E = 14 fallback is scheduled
beside it, with its ready time in its own window (by 2027-01-04 18:00Z at the latest).

**Preflight, read on mainnet on 12-21:**
- the SN25 burn is 0.0005 TAO, at its minimum (`maxBurn` 0.02 TAO);
- `ImmunityPeriod` is 21,600 blocks (72 h);
- the UIDs are 256/256, so the registration prunes one zero-emission UID (252 non-immune, 210 with zero emission);
- the guardian's balance is enough for its two associations;
- the carry's `seedMinimum()` is 0.2 TAO, so the 1 TAO seed is enough;
- the CREATE2 proxy's mapped account holds 0, so its 501-rao funding is needed before the carry's creation.

| When (UTC) | Step | Who |
| --- | --- | --- |
| 12-22 … 12-27 | create the implementation; fund the timelock (0.02 TAO) | owner (Ledger) or any key |
| after epoch 11's close (~12-25 19Z), by 12-28 18:00 (never after ~12-28 19:00) | the Safe schedules E = 13 (ready 12-30 12:00) and E = 14 (ready 01-06 12:00); the monitor enrolls both ops | owner (Ledger) |
| 12-30 12:00 … 01-01 ~18:00 | execute E = 13 right after a block seals; retry the next block on a revert | anyone (owner) |
| right after | the Safe cancels E = 14 | owner (Ledger) |
| within the CTF UID's 72 h immunity | the guardian associates the carry's coldkey, the proxy's mapped account gets 501 rao, the carry is created (1 TAO seed), `ctf-carry review` | owner |
| before 01-01 19:00 (E = 13) | st.yml `ctf:` block (shadow, then live with the carry address and the draw secret), taskworker restart; the v3 entry signed ("from epoch 13 … carry 0x…, award cap 5 alpha") and published; notices | owner |
| if E = 13 never executes | from 01-06 12:00, execute E = 14 instead and cancel E = 13 | owner |

Commits: the branch's commits, oldest first:
- `00d16acb`: the contract, its layout pin and the static gate;
- `88448ded`: the CTU, regression and fork suites, and the parents' implementation hooks;
- `1693e952`: the review tool and its UP-12 and UP-13 tests;
- `f21186a3`: CAPTURETHEFLAG.md and BOOTSTRAP-CONTRACTS.md;
- `365ca1b9`: a merge of `origin/main` `9ab17783` (R-9 on 600);
- `3a57f92b`: the CTU-5 and CTU-7 test fixes. This is the tested tree.

Then this file, and the `--no-ff` merge into `main`.
