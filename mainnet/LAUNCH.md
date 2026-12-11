# SN25 launch handoff

Prepared 2026-10-06. Use this document in the reviewed SN checkout alongside
[MAINNET.md](MAINNET.md). `mainnet/` is the corrected directory name; do not
recreate `mainnnet/`.

The task is to produce a real, reviewed deployment and then publish its identity
in `config/main/sn.yml`. These configuration fields do not deploy contracts or
prove readiness. At preparation time, activation is `blocked` and all five
fields below are empty. This document does not authorize new transactions or
assert that installation, hardware signing or live readiness has succeeded.

The deployment ran on 2026-10-08. [As launched](#as-launched--october-8)
records what was deployed. Where the launch departed from the plan below, the
plan stays as written and is marked **As launched** or **Superseded** in place.

## As launched — October 8

- **Validator.** The sole validator is UID 1, the SN25 owner hotkey
  `5CyQFykVpfa9xgZVGgBsiNUpjbo1EihBTSkPvDC1FZbL1wxG` (`0x2830…c67b`). Its
  coldkey is `ur-owner`, not `ur-mainnet`. `ur-mainnet` keeps its root seat,
  UID 21, through the [passive root service](ROOT-PASSIVE-SERVICE.md).
- **Runtime.** The pinned runtime is 475: source `d1718c99`, code
  `0x557634c8…d3a0`, metadata `0x983cfdab…95ff`
  ([review](../docs/spec/runtime-475-audit.md)). The validator config opts into
  runtime successors with
  `runtime_successor_profile: urnetwork-validator-producer-interface-v1`
  ([successor admission](VALIDATOR-PRODUCTION-RUNTIME.md#signed-successor-admission)).
- **Policy.** Hash
  `0x6b188830b47e3b7dbfafc2839d7e1f460125115c9fbded053fa46293c79130a2`. Epoch 0
  was a short 7,200-block epoch. `schedulePolicy` then switched to weekly
  50,400-block epochs from epoch 1, effective block 9,247,228.
- **Contracts.** On chain 964 the deployer `0xA9D4…C090` ran all eight actions
  in one plan, `sha256:e93e7b90…ff83`, start block 9,239,923:

  | Order | Action | Block | Contract |
  | --- | --- | --- | --- |
  | 0 | `reserve-create` | 9,239,983 | Reserve sink `0x134a70Cbe45eA14324536feca4d6F08FDDee9245` |
  | 1 | `vault-create` | 9,239,994 | Settlement vault `0x98BF47ba01828676855B5ED10F2f22a867F0cB59` |
  | 2 | `coordinator-create` | 9,240,004 | Coordinator implementation `0x5177268c0a22154866c7a6a79df3deab77c1e509` |
  | 3 | `escrow-register` | 9,240,015 | Escrow registered |
  | 4 | `proxy-create` | 9,240,028 | Coordinator proxy `0xC18925925E2B7bb9059b7d696b8c92762AE86406`; epoch 0 starts |
  | 5 | `reserve-link` | 9,240,039 | |
  | 6 | `vault-link` | 9,240,049 | |
  | 7 | `evidence-create` | 9,240,067 | Validator evidence `0x170617750c98968185b2f40540e60b49adaf7448` |

- **Governance Safe.** The 1-of-1 Safe
  `0x56F4Dad575576CC0B679FEf52899630f9F605418` made three calls:
  - `registerOperator` at block 9,240,168: `no_id` 1, pool hotkey `5H9Cnf…`,
    which is SN25 UID 169;
  - `fixValidatorEvidence` at block 9,240,171;
  - `schedulePolicy` at block 9,240,407.

  All three were direct Safe `execTransaction` calls from the owner, not the
  successor-execution ceremony. The plain `validator activate` path needs only
  the on-chain evidence anchor.
  `sn-mainnet activate-validators admit-current|start` and the installation
  readback were not used.
- **Validator activation.** A relayer transaction at block 9,240,402 published
  the validator's activation for epoch 1.
- **Reserve.** Providers receive momentum, 10% at launch, and `ur-reserve` the
  rest, miner emissions × (1 − momentum). `ur-reserve`, the 2-of-3 multisig,
  registered its recipient hotkeys through its own multisig as SN25 UIDs 170 and
  250.
- **Custody.** Snow keeps custody on its root filesystem, after the USB data
  disk at `/mnt/data` was retired:
  - bootstrap custody `/srv/sn25/mainnet/sn25`, owned by `by`;
  - the validator tree `/srv/sn25/sn-validator`;
  - `/etc/sn-validator` for the pending and final validator configs and the
    durable-volumes declaration.

  Daemon durable custody on `/` is allowed since Connect `e9388b83`.
- **Operator server.** `vault/main/st.yml` carries the mainnet values, the
  signed operator gas policy (digest `e2de5acf…`, 30 gwei fee cap) and the
  launch readiness digest `10541276…1924`. `config/main/sn.yml` activation is
  `reviewed`. The operator's enablement and the reserved validator-upload block
  follow the validator's epoch-1 start.

## The five fields, in plain language

| Field | Meaning | How to obtain it |
| --- | --- | --- |
| `deployment_id` | A stable name for this installation, such as `sn25-mainnet-20261006-01`. This is an example, not a selected deployment. | Choose once, before preparing signed plans. Use exactly the same bytes throughout. |
| `coordinator` | The public EVM address of the coordinator **proxy** that services call. | Take `coordinator_proxy_address` from the approved graph, then prove its finalized creation, implementation and initialized state. |
| `settlement_vault` | The public EVM address of the immutable settlement contract that accounts for provider entitlements and claims. | Take `vault_address` from the graph, then prove its finalized creation, runtime and coordinator binding. |
| `policy_hash` | The fingerprint of the validated protocol rules installed for this deployment. | Load the approved policy with `protocol.LoadPolicy`, then call `Policy.HashHex()`. Match it to initialization and all producer configurations. |
| `readiness_sha256` | The fingerprint of the exact final reviewed launch receipt file. | Assemble and independently review the evidence manifest described below; hash its final bytes. |

Choosing a name or calculating a hash requires no blockchain signature. Creating
contracts, installing policy, anchoring evidence and configuring on-chain roles
do require their respective authorities. A predicted address is useful for
planning; it is not evidence of deployment.

`deployment_id` accepts 1–128 ASCII letters, digits, hyphens and underscores. The
evidence contract binds SHA-256 of the exact label bytes. Separately, Server's
durable payout namespace is `chain_id:lowercase(coordinator)`; changing the label
does not reset journals, liabilities or progress.

Both contract addresses are nonzero 20-byte `0x` EVM addresses. The coordinator
implementation is a different address and must not populate `coordinator`.
Neither field is the native SS58 reserve wallet.

`policy_hash` is `0x` followed by 64 lowercase hex characters: SHA-256 of the
canonical typed policy JSON. It is **not** the policy YAML file hash, a Keccak
hash, the treasury economic policy hash or a bootstrap plan hash.

`readiness_sha256` is 64 hex characters **without** `0x` or `sha256:`. Current
Server code checks its syntax and equality with the operator's configured
`launch_readiness_sha256`; it does not load or authenticate a receipt file. The
local agent and reviewer therefore must perform the evidence review themselves.

## Network and authority inputs

The current public schedule selects mainnet EVM chain ID **964**, netuid **25**,
and native genesis:

```text
0x2f0555cc76fc2840a25a6ea3b9637146806f1f44b090c175ffde2a7e5ab36c03
```

Independently authenticate this identity against the approved mainnet route
before preparing signatures.

The owner selected **Snow's own Finney archive as the mainnet RPC for all launch
work**: `ws://172.28.208.185:9944`, or `http://` for EVM JSON-RPC, reachable from
the restricted management and LAN networks.
- **Published** on October 7 by `xops/main/ansible/run-subtensor.sh
  --publish-mainnet`.
- **Gated** on:
  - the Finney genesis;
  - EVM chain ID 964;
  - runtime 473;
  - sync and peers;
  - advancing finality;
  - being within 10 blocks of an independent Finney head at the same block hash.

  At publication it was at zero lag.
- **Marker:** the verified values are retained in `/etc/subtensor/mainnet-published`
  on Snow.

Use the official Finney endpoint only as the independent reference.
The previous LAN testnet endpoint is not a mainnet fallback. A fresh runtime
number or an RPC response alone does not approve runtime signing authority. The
v470 artifact exception was planning-only. The launch validator pins runtime
475 and opts into runtime successors ([as launched](#as-launched--october-8)).

Collect these inputs before requesting signatures:

- Reviewed source/build locks, exact binary and contract artifact hashes.
- Selected deployment label, validated mainnet protocol policy and all typed
  chain/contract configurations. Fresh composition for this launch uses
  `urnetwork-mainnet-bootstrap-chain-config-v5`: passive root and one `sole` UR
  role, whose hotkey may also hold the root seat under the same coldkey
  ([BOOTSTRAP-CHAIN.md](BOOTSTRAP-CHAIN.md)). The two-role passive form is v4.
- The operator-held Ed25519 approval public key (see [Who signs what](#who-signs-what))
  and separately approved runtime, metadata, network, submission route, attempt
  and value budgets.
- EVM deployer, governance Safe, guardian and commitment oracle; these roles
  are distinct. Actual sender nonces, bounded fees and validity windows. Selected
  for this launch:
  - deployer `0xA9D4A6a331F59942BD7389a5402120D69047C090`, guardian
    `0x450C14EA62F76F11630780e194E01F9f524BAbFd` and Safe relayer
    `0x81E925DAEC15cb334d4b9FD90e9c4f10025eB666`, on Brien's Ledger (Ethereum app);
  - governance Safe: SafeL2 1.4.1 `0x56F4Dad575576CC0B679FEf52899630f9F605418`,
    1-of-1, owner `0x16C372dbBb24cd8473345ab13971E40814C8658F` on the same Ledger
    (owner decision, October 7);
  - commitment oracle `0x56Ddfb8f3E267E98EfDa690110645f31365BCF03`, a service key
    in `vault/main/sn.yml`. Its service, `commitment-oracle`, is built but not yet
    deployed ([commitment oracle](#commitment-oracle)); until it runs, nothing
    mirrors fleet commitments and every `bindFleetMember` reverts `StaleCommitment()`.
- Each operator's distinct EVM `depositSigner` and `rootSigner`, native validator
  identities, signed producer configurations and durable service locations.
- Dedicated native treasury recipient hotkeys and observed UID generations.
- Host and owner-local durable-volume declarations and their exact hashes
  (ext4, xfs or btrfs on Linux; a qualified APFS volume on macOS).

Private keys belong in their existing custody: owners' Ledger devices,
operators' secrets vaults and, for the approval key, the git-crypt `root`
repository. Request packages contain public artifacts, exact
messages and reviewed pins, never seed phrases or copied keys.

## Who signs what

| Authority | Request | Result |
| --- | --- | --- |
| SN25 owner: the `ur-owner` 2-of-3 native multisig (brien-ur-owner on Brien's Ledger account 1, jack-ur, keith-ur) | One call, superseded at launch because the SN25 owner hotkey is itself the validator ([as launched](#as-launched--october-8)): a `set_children` on SN25 naming `ur-mainnet` as the SN25 owner hotkey's child at 100% ([root validator](#root-validator-on-netuid-0)). No ownership or alpha moves. There is no owner trim (step 2 of the [execution order](#execution-order-and-parallel-work)) and no coldkey swap ([hard rule](#hard-rule-sn25-ownership-stays-with-ur-owner)). If a trim is ever selected, two signatories sign it through the [native multisig owner](OWNER-SIGNING.md#native-multisig-owner-ur-owner) path | Finalized native multisig call |
| Ed25519 approval key: one operator-held key in `root/subtensor/approval/` (owner decision, October 7: approvals of plans that don't touch the chain need no multiparty sign-off) | Exact bytes emitted by plan previews for the specified approval domain | Approval envelope binding the exact plan, not transaction custody |
| EVM deployer `0xA9D4A6a331F59942BD7389a5402120D69047C090` (Brien's Ledger, Ethereum app) | Exact approved EIP-1559 creation/link transaction | Binary signed chain-964 transaction |
| Coordinator governance Safe owner: `0x16C372dbBb24cd8473345ab13971E40814C8658F` (Brien's Ledger, Ethereum app), the only owner of the 1-of-1 Safe | Exact evidence-anchor Safe EIP-712 transaction | One accepted 65-byte Safe signature |
| Safe relayer `0x81E925DAEC15cb334d4b9FD90e9c4f10025eB666` (Brien's Ledger, Ethereum app) | Exact outer EIP-1559 `execTransaction` transaction | Binary signed relayer transaction |
| Operator signers | Their separately approved deposit and payout-root operations | Role-specific EVM signatures |
| `ur-mainnet` 2-of-3 multisig (Brien's Ledger account 10, Jack, Keith), which owns the `ur-mainnet` hotkey: planned as the validator, it holds root seat UID 21 at launch ([as launched](#as-launched--october-8)) | SN25 and root registration, root stake, auto parent opt-out and the 18% takes ([root validator](#root-validator-on-netuid-0)) | Finalized native multisig calls |

**As launched.** The Safe owner sent `registerOperator`, `fixValidatorEvidence`
and `schedulePolicy` as direct `execTransaction` calls. The Safe-signature and
relayer rows above describe the successor-execution ceremony, which the launch
did not use ([as launched](#as-launched--october-8)).

`ur-owner` is `5HTeZ5168DjjGWZgbvzGfysEAj9fnexF24gYFKJHENU5cc8a`, the chain's
`SubnetOwner(25)`. brien-ur-owner is `5HnhcDkB7fQcbabDsmQXeP6N4fDKnciKjMkKCScUwkJYHH3u`
at `m/44'/354'/1'/0'/0'` on Brien's Ledger (Polkadot generic app, Ed25519);
jack-ur is `5GeoGiGEvUEQqTfTaUsvXqMQD4zVMNeYtYqMN8JLaMfiDp4J` and keith-ur is
`5DFCNQmzRedo6hbZci4PTFMRuQJQ5PX6f6WrJBxDCDU3yBzS`. If a trim is ever selected,
the tool signs only with a Ledger running the Polkadot generic app, so both trim
signatories would need one.

The Ledger Polkadot owner path is not an Ethereum signing interface. Establish
EVM signer custody separately. `STCoordinator.rootSigner` signs operator payout
roots and is unrelated to the native netuid-0 root validator. The selected
passive native root strategy does not require periodic `SetRootWeights` signing;
its registration and readiness prerequisites still apply.

The `ur-reserve` 2-of-3 multisig receives emissions; it signs only to register its own recipients ([treasury setup](TREASURY-RECEIVE-SETUP.md)):

```text
5CcHGEqKK3RXeEA2sVycHQAQGrqsyhWaYu9FjGtDVN6nwMwR
AccountId32: 0x1815103f41a8d1e24c55d380c6f843fb36d715b4322a4e4f02bff36dfe74a410
```

Those two registrations are its only signing: do not request reserve spending,
gas payment or any other multisig call. This native wallet is distinct from the
immutable EVM `STReserveSink`.

### Hard rule: SN25 ownership stays with `ur-owner`

SN25 ownership stays with the `ur-owner` multisig
(`5HTeZ5168DjjGWZgbvzGfysEAj9fnexF24gYFKJHENU5cc8a`). No launch step may
announce or perform a coldkey swap from `ur-owner`: no `announce_coldkey_swap`,
`swap_coldkey_announced` or `swap_coldkey` with it as the source, by any route,
including btcli, a proxy or a multisig approval. A swap moves subnet ownership
with the coldkey. Any tool that builds a coldkey-swap call must refuse a source
equal to the chain's `SubnetOwner(25)`. No `sn-mainnet` command builds a
coldkey-swap call today. `TestOwnerTrimMultisigNoToolBuildsColdkeySwap` fails
if a tool starts building one, so that tool must add the refusal before it can
pass. The treasury setup needs no coldkey swap at all: `ur-reserve` registers
its recipients through its own multisig
([TREASURY-RECEIVE-SETUP.md](TREASURY-RECEIVE-SETUP.md)).

## Execution order and parallel work

Prepare policy, owner-local signing prerequisites, treasury registration plans,
operator configurations and evidence packaging in parallel. Do not parallelize
nonce-dependent contract sends. Keep services from populating contract storage
until installation readback has completed.

1. Freeze the reviewed source/artifacts, label, policy, identities, route and
   durable custody; construct and review typed plans. Complete fresh storage
   preparation, including the trim snapshot, then run the approved offline
   `bootstrap-chain apply` to establish original journals before `trim-plan`.
2. Role and treasury preparation. **No owner trim** (owner decision, October 7):
   old miner registrations stay and are left to ordinary registration pruning.
   They already earn nothing. At finalized block 9,228,211, 1 of SN25's 256 UIDs
   received miner incentive, and all 14 permitted validators weighted only that
   UID. The bootstrap preparation still carries its census and protection set,
   recording our protected identities. Its
   `owner-trim-execution-and-generation-reconciliation` phase stays unexecuted,
   and the readiness receipt records it as the owner's decision. The multisig
   owner-trim tooling remains available if the owner ever selects it.
   Register our zero-emission keys close to launch, within their 21,600-block
   immunity, so UR's weights reach them before ordinary pruning could: the two
   reserve recipients and the `ur-mainnet` validator hotkey. **Superseded:** the
   launch validator is the SN25 owner hotkey, UID 1, and `ur-mainnet` holds root
   seat UID 21 ([as launched](#as-launched--october-8)).
3. Install the eight-action contract graph sequentially, retaining every receipt.
4. Perform the separately approved Safe evidence-anchor successor and complete
   pristine installation readback **before operator/service population**.
5. Configure and verify operator/validator roles, including the
   [root validator on netuid 0](#root-validator-on-netuid-0), native treasury
   routing, database earning-boundary preparation and service dependencies.
6. Assemble the final receipt, obtain review, hash it, publish matching public and
   operator identity fields, then verify actual service adoption.

**As launched.** Step 4 is superseded. The owner sent `fixValidatorEvidence` as
a direct Safe `execTransaction` at block 9,240,171, with no successor ceremony
and no installation readback, and `registerOperator` had already landed at block
9,240,168. The [launch record](#as-launched--october-8) has the contract, Safe,
activation and operator-server results. The operator's enablement and the
reserved validator-upload block follow the validator's epoch-1 start.

Treasury setup uses `ur-reserve`'s own multisig. Two signatories approve
`register_limit` for each of the two recipients, so there is no coldkey swap and no
36,000-block wait. Register the recipients close to launch, within their immunity
(step 2). Never announce a coldkey swap from `ur-owner`; SN25 ownership stays with it. See
[TREASURY-RECEIVE-SETUP.md](TREASURY-RECEIVE-SETUP.md).

### Native owner requests: portable, owner-local (not used for this launch)

The owner decided on October 7 that this launch performs no owner trim; see
[Execution order](#execution-order-and-parallel-work), step 2. This section and
the multisig sequence below remain the reviewed path if a trim is ever selected.

Follow [OWNER-SIGNING.md](OWNER-SIGNING.md) and
[OWNER-CUSTODY-PREPARATION.md](OWNER-CUSTODY-PREPARATION.md) for the full commands,
SDK/platform qualification, metadata14/15, RFC78 proof, existing account/path,
app version and independently authenticated pins. An owner signing on macOS
needs a separately built and pinned macOS `bittensor_core` extension; the
qualified Linux ELF build does not run there (see [MACOS.md](MACOS.md)).

After fresh storage preparation and offline `bootstrap-chain apply` have
established the original custody, the host sequence for the `ur-owner`
multisig is in [OWNER-TRIM-BEST-EFFORT.md](OWNER-TRIM-BEST-EFFORT.md#native-multisig-owner):

1. `bootstrap-chain trim-plan` with the multisig template prepares the first
   approval. Attach the exact execution approval, then
   `trim-apply` and `trim-export --multisig-step 0`.
2. Send the first signatory the portable request and, through an independently
   authenticated channel, the request content hash, genesis, approval key, the
   multisig owner AccountId32 and that signatory's own AccountId32. On their
   computer they run `owner-signing inspect`, `sign` and `verify` with
   `--owner-account-id` and `--signatory-account-id`, then return the public
   reply and its file SHA-256.
3. The host runs `trim-import-reply --multisig-step 0`, prepares and approves
   `trim-submit-plan --multisig-step 0`, then runs `trim-submit --multisig-step 0`
   under that separate policy. `trim-reconcile --multisig-step 0` must reach
   `approval-recorded`, with the opening event and the pending entry read back.
4. `trim-multisig-plan` builds the second signatory's final approval from the
   read-back timepoint. Approve it, `trim-multisig-apply` it, and repeat steps 2
   and 3 with `--multisig-step 1` for that signatory. Success needs
   `MultisigExecuted` with an `Ok` inner result, `MaxAllowedUids(25)` read back
   as the approved maximum and the census correspondence.

The first signatory's account must hold the 196,000,000 rao deposit plus their
fee reserve. If the first approval is stuck, only that depositor can cancel it
with a `cancel_as_multi` step planned the same way.

The request content hash and reply file hash are different pins. Fresh
best-effort custody uses its own approved domain; never relabel an existing
strict journal. Each signatory uses a fresh owner-local state path per request.
Missing or uncertain signing outcomes require original-custody recovery, not
deleting journals or issuing another signature casually.

### Contract graph: exact action requests

Build the CLI from the reviewed checkout with the pinned Go 1.27.5 toolchain.
It runs on Linux (amd64/arm64) and macOS (arm64/amd64); on macOS, custody
volumes follow [MACOS.md](MACOS.md). Retain the binary's SHA-256 and
`go version -m` output with the other launch locks:

```bash
GOTOOLCHAIN=local CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=true \
  -o /absolute/path/sn-mainnet ./mainnet
```

The examples below use Bash. Set every variable from reviewed artifacts;
placeholders are not runnable launch configuration.

```bash
SN_MAINNET=/absolute/path/sn-mainnet
REVIEW_DIR=/absolute/private/review
RUN_DIR=/absolute/private/original-custody
HOST=(
  --durable-volumes "$HOST_DECLARATION"
  --durable-volumes-sha256 "$HOST_DECLARATION_SHA256"
)

"$SN_MAINNET" bootstrap-contracts preview \
  --config "$CONTRACT_DRAFT" --action evidence-create \
  > "$REVIEW_DIR/contracts-preview.json"

jq -r '.approval_signing_message_hex' "$REVIEW_DIR/contracts-preview.json" |
  xxd -r -p > "$REVIEW_DIR/contract-approval-message.bin"
```

The preview accepts the unsigned
`urnetwork-mainnet-contract-phase-config-v1` draft. Sign the **decoded message
bytes** with the approval key, not the displayed hex text or SHA-256. The helper
beside the key uses only the Go standard library. It checks the key against its
pinned `.pub` file, refuses input without the domain's NUL separator, prints the
domain and message SHA-256 to stderr and the signature to stdout:

```bash
APPROVAL=/absolute/path/root/subtensor/approval
go run "$APPROVAL/sign.go" -key "$APPROVAL/sn25-mainnet-approval.key" \
  "$REVIEW_DIR/contract-approval-message.bin"
```

The approval public key is
`0xbf98605c152091b05f4ad66a328b07a361ccbc36475bf9fa56c743ce0bbf0deb`.

Insert the 128-character unprefixed signature into
`approval_signature_ed25519`, preserving the complete plan and independently
pinned approval public key. The domain is
`urnetwork-mainnet-contract-phase-approval-v1`, followed by NUL and the exact
compact typed plan JSON. Do not reconstruct signing bytes with another JSON
serializer.

```bash
"$SN_MAINNET" bootstrap-contracts plan \
  --config "$CONTRACT_CONFIG" --action evidence-create
"$SN_MAINNET" bootstrap-chain plan --config "$CHAIN_CONFIG"
"$SN_MAINNET" bootstrap-chain contract-role-plan --config "$CHAIN_CONFIG"
"$SN_MAINNET" bootstrap-chain apply \
  --config "$CHAIN_CONFIG" --run-dir "$RUN_DIR" \
  --accept-plan-hash "$CHAIN_PLAN_HASH" "${HOST[@]}"
```

Review plan output and the exact typed fields in
[BOOTSTRAP-CONTRACTS.md](BOOTSTRAP-CONTRACTS.md),
[evm_phase.go](evm_phase.go) and [BOOTSTRAP-CHAIN.md](BOOTSTRAP-CHAIN.md).
`CHAIN_PLAN_HASH` and `CONTRACT_PLAN_HASH` are distinct accepted objects.

| Order | Action | Effect |
| --- | --- | --- |
| 0 | `reserve-create` | Create immutable EVM deposit sink |
| 1 | `vault-create` | Create settlement vault |
| 2 | `coordinator-create` | Create coordinator implementation |
| 3 | `escrow-register` | Register approved vault escrow |
| 4 | `proxy-create` | Create proxy and atomically initialize ownership/policy/links |
| 5 | `reserve-link` | Bind sink recorder to proxy |
| 6 | `vault-link` | Bind vault coordinator to proxy |
| 7 | `evidence-create` | Create validator evidence contract, still unanchored |

All eight use the approved deployer and consecutive nonces starting at `n`.
As launched, all eight ran in one plan, `sha256:e93e7b90…ff83`; the
[launch record](#as-launched--october-8) lists their blocks and addresses.
For one action at a time, after its predecessors are canonically complete:

```bash
"$SN_MAINNET" bootstrap-contracts apply \
  --config "$CONTRACT_CONFIG" --action "$ACTION" \
  --run-dir "$RUN_DIR" --accept-plan-hash "$CONTRACT_PLAN_HASH" \
  "${HOST[@]}" > "$ACTION_REQUEST"

# External EVM signer signs the exact unsigned_transaction from ACTION_REQUEST.
# Return canonical binary signed EIP-1559 bytes, not a JSON or hex-text wrapper.
"$SN_MAINNET" bootstrap-contracts resume \
  --config "$CONTRACT_CONFIG" --action "$ACTION" \
  --run-dir "$RUN_DIR" --accept-plan-hash "$CONTRACT_PLAN_HASH" \
  --signed-transaction "$SIGNED_BIN" \
  --signed-transaction-hash "$SIGNED_BIN_SHA256" "${HOST[@]}"

# Reconcile retained bytes against the approved route before permitting a send.
"$SN_MAINNET" bootstrap-contracts resume \
  --config "$CONTRACT_CONFIG" --action "$ACTION" \
  --run-dir "$RUN_DIR" --accept-plan-hash "$CONTRACT_PLAN_HASH" \
  --online "${HOST[@]}"

# Under the exact scoped authority, permit one durably counted send.
"$SN_MAINNET" bootstrap-contracts resume \
  --config "$CONTRACT_CONFIG" --action "$ACTION" \
  --run-dir "$RUN_DIR" --accept-plan-hash "$CONTRACT_PLAN_HASH" \
  --online --submit "${HOST[@]}"
```

File pins here use `sha256:<digest>`. Import validates sender, chain, nonce,
target, calldata, value and fee envelope. A timeout or lost reply is not proof
that nothing was broadcast: reconcile the original journal and signed bytes.
Never repeat completed CREATEs or change accepted graph/nonces to escape an
ambiguous outcome.

### Safe evidence anchor and installation readback

**Superseded at launch.** The launch did not use this procedure. The owner sent
`fixValidatorEvidence` at block 9,240,171 as a direct Safe `execTransaction`
call, as it did `registerOperator` and `schedulePolicy`. The plain
`validator activate` path needs only that on-chain anchor. The installation
readback below was not used. The procedure is kept as the reviewed successor
path ([as launched](#as-launched--october-8)).

`evidence-anchor` is **not** an accepted `bootstrap-contracts --action`. It is a
separate approved successor calling `fixValidatorEvidence(evidence)` through the
coordinator-owner Safe. Do not expand the original eight-attempt phase cap.

Follow [BOOTSTRAP-SUCCESSOR-EXECUTION.md](BOOTSTRAP-SUCCESSOR-EXECUTION.md),
[BOOTSTRAP-SUCCESSOR-SAFE-CURRENT-CAPABILITY.md](BOOTSTRAP-SUCCESSOR-SAFE-CURRENT-CAPABILITY.md)
and [BOOTSTRAP-SUCCESSOR-SAFE-CURRENT-CUSTODY.md](BOOTSTRAP-SUCCESSOR-SAFE-CURRENT-CUSTODY.md).
The sequence is successor plan/preview, preparation approval, prepare, Safe
review, Safe-owner signatures, relayer signing, execution preview, execution
approval, claim, canonical authorization, reconcile, scoped submit and
installation readback.

This launch uses the single-owner profile (owner decision, October 7), which
only the execution request schema
`urnetwork-mainnet-successor-execution-single-owner-request-v1` selects. It
requires an independently verified 1-of-1 Safe with no modules, guard or
fallback handler. The live governance Safe is SafeL2 1.4.1
`0x56F4Dad575576CC0B679FEf52899630f9F605418`, owner
`0x16C372dbBb24cd8473345ab13971E40814C8658F`, created by the relayer in block
9,229,341. The owner signs the emitted EIP-712 transaction; the accepted
signature is 65 binary bytes. The original request schema keeps the 2-of-3
profile: three sorted distinct owners, two signatures and a 130-byte
concatenation. The relayer then signs its exact outer transaction. Owners can be
added and the threshold raised later by a Safe transaction. Native review expiry
does not revoke Safe signatures. Some planning/review commands intentionally
return exit 3 with unresolved-authority reports; inspect the report rather than
interpreting that exit as blanket success.

Complete-history Safe authentication is not implemented. The supported bounded
alternative requires a separately signed current-only proposal v1, naming the
policy text of the selected owner profile, nested in a separately signed
acceptance revision v2, canonical authorization and the exact
retained acceptance object hash via
`--accept-safe-current-policy` for the selected submission. Importing
`--safe-current-revision` alone does not enable sending. Record this narrower
assurance explicitly; never label it complete-history evidence.

Use `bootstrap-chain contract-successor-execution-readback` with the exact
original config/run/plan, successor/Safe/execution requests, execution approval
and pins, `--online`, canonical approval and any retained runtime/current-policy
authority. For the current-only route, also supply
`--accept-safe-current-policy "$CURRENT_POLICY_V2_OBJECT_HASH"` on readback;
retaining or importing the revision alone does not select this capability.
Readback refuses `--submit`. Preserve its
`urnetwork-mainnet-bootstrap-contract-installation-v1` output, including
`installation_identity_hash`, finality and authority policy. Its
`activation_ready: false` is not an overall launch approval. Complete pristine
installation readback before allowing operator or service writes.

## Produce the protocol policy hash

Use approved mainnet policy YAML with a `policy:` wrapper and schema
`urnetwork-policy-v1`; do not copy testnet settings. Mainnet production cadence
is 50,400 blocks.

The owner approved the mainnet policy on October 7:
[`deploy/mainnet/policy-v1.yml`](../deploy/mainnet/policy-v1.yml), hash
`0x6b188830b47e3b7dbfafc2839d7e1f460125115c9fbded053fa46293c79130a2`. It has one
operator and one validator, the treasury's 32768 weight cap, the zero-price launch
and 12-epoch fleet bindings. It is the deployed policy
([as launched](#as-launched--october-8)). Prices are turned on later under this
same hash, without a new policy: [DEPOSIT-PRICES.md](DEPOSIT-PRICES.md).

Its first epoch is accelerated (`after_accelerated_epochs: 1`) so the validator can
start a day after the contracts deploy rather than a week. `validator activate`
activates only for the coordinator's next epoch, and the coordinator starts epoch 0
at initialization. The coordinator is initialized with the settlement windows:
epoch 0 lasts 7,200 blocks and finalizes 2,400 blocks in, keeping the production
1,200-block root window and 120-block close grace that the operator server applies.
During epoch 0, after the validator's activation is published, the owner Safe
calls `schedulePolicy` with the production cadence (50,400, 1,200, 14,400 and 120
blocks) effective at epoch 1, under the same policy hash. If it lands late, epoch 1
keeps the one-day length and the Safe schedules epoch 2 instead. The settlement
vault's immutable minimum claim window comes from epoch 0: 8 × 7,200 blocks,
about 8 days. Policy claims still stay open 8 epochs plus 1 of grace. The owner
accepted that floor on October 7. The earlier all-weekly policy, hash
`0xca3274895fa7423e1a49d686dbaeea8f970ee1e4b28c268eb624723d4108011c`, is superseded.

As launched, epoch 0 ran 7,200 blocks from the proxy's creation at block
9,240,028. The validator's activation for epoch 1 was published at block
9,240,402, and `schedulePolicy` landed at block 9,240,407. Weekly 50,400-block
epochs start with epoch 1 at block 9,247,228.

There is no dedicated `policy-hash` CLI. Save this helper outside repository
package directories, for example `$REVIEW_DIR/policyhash.go`, then run it from
the reviewed SN module:

```go
package main

import (
    "fmt"
    "os"

    "github.com/urfoundation/sn/protocol"
)

func main() {
    if len(os.Args) != 2 {
        fmt.Fprintln(os.Stderr, "usage: policyhash /absolute/path/policy.yml")
        os.Exit(2)
    }
    policy, err := protocol.LoadPolicy(os.Args[1])
    if err != nil {
        fmt.Fprintln(os.Stderr, err)
        os.Exit(1)
    }
    if policy.NetworkProfile != "mainnet" {
        fmt.Fprintln(os.Stderr, "mainnet policy required")
        os.Exit(1)
    }
    hash, err := policy.HashHex()
    if err != nil {
        fmt.Fprintln(os.Stderr, err)
        os.Exit(1)
    }
    fmt.Println(hash)
}
```

```bash
go run "$REVIEW_DIR/policyhash.go" "$POLICY_FILE"
```

Retain the policy YAML and canonical bytes from `Policy.CanonicalBytes()`.
Compare the digest with approved proxy initialization, on-chain policy and every
signed producer configuration; this launch has one, for its single validator.
Pretty-printing canonical JSON changes file bytes; the protocol hash uses the
original compact bytes.

## Native reserve and service prerequisites

The selected launch economics pay providers **momentum**, the share of the
native miner allocation paid to providers now, which is 10% at launch. The
native reserve, `ur-reserve`, receives the rest, miner emissions ×
(1 − momentum), so its share is not fixed. Paid and free completed traffic carry
equal weight. The signed treasury policy pins providers `1/10`, momentum's
launch value, and treasury `9/10`, 1 − momentum at launch; changing momentum
requires a newly signed treasury policy and approval. This supersedes the
earlier owner-recycling proposal.

At least two ordinary registered recipient hotkeys must be owned by the reserve
coldkey, outside the subnet-owner hotkey set and provider roles. Retain observed
UID/hotkey/coldkey/registration generations; initially split the reserve row
approximately 45% each because of the native per-weight cap. `ur-reserve`
registered its two recipients through its own multisig as SN25 UIDs 170 and
250. In an epoch with no provider weight, the validator submits the treasury's
reserve-only row instead: half to each recipient and nothing to providers, marked
`reserve_only_empty_provider_allocation`, which every verifier rederives
([treasury production](../validator/TREASURY-PRODUCTION.md)). An empty recipient
list identifies a destination but cannot establish routing readiness.

Keep the reserve public configuration in its selected `vault/main/sn.yml`
layout. The operator's EVM signer keys are not there: Server reads only
`vault/main/st.yml`, whose mainnet profile needs three distinct secp256k1 keys,
`deposit_key`, `root_key` and `artifact_key`, each 64 hex characters. Extract a **separate public-only**
`urnetwork-native-treasury-destination-v1` descriptor for `treasury describe`,
`treasury observe` and `treasury policy-plan`. Never pass the combined secrets
file to that strict descriptor reader. Policy-plan output is unsigned and
`approved: false`; independent economic approval is still needed. See
[TREASURY-EMISSIONS.md](TREASURY-EMISSIONS.md).

Provision the separate epoch roster authority and producer described in
[PAYOUT-ROSTER.md](PAYOUT-ROSTER.md). The SN `cli/payoutroster` service signs the
explicitly complete roster, including v2 network-wallet heads when present,
and publishes its retained original to the operator's provider-work API. Its
key custody is separate from the payout artifact worker; match its public
signer/domain/request-key pins to Server's `provider_work.yml`. Supplying a
payout artifact signer or installing contracts does not supply this service.
Verify reviewed epoch input delivery, durable request/signature/receipt storage
and publication adoption as part of operator readiness. Keep unmapped providers
explicit; never infer a complete roster from observed usage.

Verify actual operator registration, distinct deposit/root signers, funds,
validator roles and native treasury routing; dependencies, durable archives,
Postgres/Redis and schema/earnings-boundary preparation; and recovery/status
instrumentation. The bootstrap `readiness` command is a prerequisite observation,
not a final receipt producer:

```bash
"$SN_MAINNET" bootstrap-chain readiness \
  --config "$CHAIN_CONFIG" --run-dir "$RUN_DIR" \
  --accept-plan-hash "$CHAIN_PLAN_HASH" \
  --rpc "$MAINNET_RPC" --retry-window 300s "${HOST[@]}"
```

An exit 0 or `observed-prerequisites` does not assert overall activation. Preserve
reported blockers and actual live adoption evidence separately from local build
and focused-test receipts. Existing code-only evidence is not a mainnet capture.

## Root validator on netuid 0

**As launched.** The sole SN25 validator is the SN25 owner hotkey, UID 1, whose
coldkey is `ur-owner`; it is not `ur-mainnet`. `ur-mainnet` keeps its root seat,
UID 21, through the [passive root service](ROOT-PASSIVE-SERVICE.md). The
October 6 and 7 decisions below are kept as written; each statement that
`ur-mainnet` validates SN25 is marked superseded
([as launched](#as-launched--october-8)).

The owner decided on October 6 ([operator discovery design](../docs/OPERATOR-DISCOVERY.md),
sections 1.6 and 7):

- Our validator hotkey is the dedicated hotkey **`ur-mainnet`** (btcli wallet
  `vault/subtensor/wallets/ur-mainnet`, hotkey `default`), not the SN25 owner hotkey.
  It is the `hotkey_seed_file` of the signed UR validator config, sits on root
  (netuid 0) and validates SN25
  ([current root participation](ROOT-CURRENT-PARTICIPANT.md)). **Superseded:**
  the launch validator is the SN25 owner hotkey, and `ur-mainnet` keeps the
  root seat.
- Its coldkey is the **`ur-mainnet` 2-of-3 native multisig**
  `5C9z2rXL1WFLVF78EVg7LZJ8zSi4FheXmbj8omrVhRZCxnQ3`. The signatories are:
  - `brien-ur-mainnet`, `5Fy6EbewyBPJi565JP1P5zgFsiGXfwSs8ZYpMWNJA8gpfNit`, on
    Brien's Ledger at `m/44'/354'/10'/0'/0'`;
  - `jack-ur`, `5GeoGiGEvUEQqTfTaUsvXqMQD4zVMNeYtYqMN8JLaMfiDp4J`;
  - `keith-ur`, `5DFCNQmzRedo6hbZci4PTFMRuQJQ5PX6f6WrJBxDCDU3yBzS`.

  It follows the same pattern as the `ur`, `ur-owner`, `ur-alpha` and `ur-reserve`
  multisigs. btcli's multisig book (`btcli multisig show ur-mainnet`) derives that
  address, and an independent derivation matches it. Every coldkey step below is a
  native multisig call: one signatory proposes it and a second approves it.
- The delegate take and the SN25 childkey take are both **18%**: 11,796/65,535,
  the runtime's default maximum for each. `validator take status` prints the
  live bounds, and the commands refuse a take above them.
- Anyone, for example through tao.com, may name our hotkey as their child on SN25.
  The parent's coldkey alone signs `set_children`; there is no allowlist and
  nothing for us to approve.
- The validator weights only the operators pinned in its signed release config.
  `--operators-refresh` reports operator-list drift and never changes weights.
- It runs on snow as a systemd service installed by
  `xops/main/ansible/run-validator.sh`.

Each coldkey step is `btcli call <Pallet.call> --args <json> --multisig ur-mainnet`,
signed by one signatory. Brien signs on the Ledger with `--ledger
--ledger-account 10`. A second signatory then approves the pending call, which
`btcli multisig pending ur-mainnet` lists. Preview each call with `--dry-run`
first. The multisig account pays the burns and the stake, so fund
`5C9z2rXL1WFLVF78EVg7LZJ8zSi4FheXmbj8omrVhRZCxnQ3` before the first call. The
proposing signatory's own account holds the 0.196 TAO multisig deposit
(DepositBase 0.132 + 2 × DepositFactor 0.032) until the call executes, and each
signatory pays the fee for their own approval.

`validator take status --config=<path>` reads the live values at an
authenticated finalized block without any key; use it before and after each
step. `validator take set` and `take childkey` sign with a coldkey seed file,
so they are not used for this multisig-owned hotkey.

On October 7 the owner decided that the launch has one operator and one validator:

- `ur-mainnet` is the launch's only UR validator, and UR is the only operator.
  **Superseded** in its identity: the only UR validator is the SN25 owner
  hotkey, UID 1. The approved policy's minimums are one live validator and one
  healthy operator. The config has `controlled_no_ids: []`, so the validator
  scores UR's own pool; nothing independent cross-checks it.
- It steers SN25 only while it holds more than kappa (50%) of validator stake.
  The SN25 owner, the `ur-owner` multisig, signs one call for this, separate from
  the `ur-mainnet` steps: a `set_children` on SN25 naming `ur-mainnet` as the
  SN25 owner hotkey's child at 100%, so the owner hotkey's stake weight counts
  for our validator. No ownership or alpha moves, and there is no coldkey swap.
  **Superseded:** the SN25 owner hotkey is itself the launch validator.

### Register the hotkey on root

`validator register` cannot register on netuid 0. It signs `register_limit`, which
the runtime refuses for root, and the release config rejects netuid 0. Native
`root_register(hotkey)` has no burn ceiling, so a quoted burn is only a reading,
never a limit (see [MAINNET.md](MAINNET.md#root-validator-on-netuid-0)).

Disable auto parent delegation first. It is on by default, and `root_register`
then makes the hotkey the full-weight parent of every subnet owner hotkey, SN25's
included. The runtime skips only a subnet where the hotkey already has current or
pending children, or is itself the owner hotkey. We own SN25, but the SN25 owner
hotkey doesn't run this validator. Left on, our validator's SN25 weight would move
to the owner hotkey, and so would the stake of everyone keyed to us. This
reasoning predates the launch, where the SN25 owner hotkey is the validator
([as launched](#as-launched--october-8)).

With btcli (bittensor 11) through the multisig:

```bash
HOTKEY_SS58=<ur-mainnet hotkey ss58, from validator take status>
MULTISIG=(--multisig ur-mainnet --ledger --ledger-account 10 --network "$MAINNET_RPC")
btcli call SubtensorModule.set_auto_parent_delegation_enabled \
  --args "{\"hotkey\": \"$HOTKEY_SS58\", \"enabled\": false}" "${MULTISIG[@]}" --dry-run
btcli subnets burn-cost 0 --network "$MAINNET_RPC"
btcli call SubtensorModule.root_register \
  --args "{\"hotkey\": \"$HOTKEY_SS58\"}" "${MULTISIG[@]}" --dry-run
```

Review each dry run, then repeat it without `--dry-run` and have a second
signatory approve it. The burn charged is the
one at inclusion. When the root network is full, the hotkey's root stake must be
at least the lowest-staked non-immune member's. Where the burn needs retained
approvals and an explicit balance-exposure acknowledgement, use the reviewed
`sn-mainnet root-register` workflow in MAINNET.md instead. Registration stores an
18% delegate take for a hotkey that has none stored yet.

### Register on SN25, stake and set the takes

The multisig also signs the hotkey's SN25 registration and its stake.
`validator register` and `validator stake add` sign with a coldkey seed file, so
use their dry runs only to read the live burn and pool price.

```bash
btcli call SubtensorModule.register_limit \
  --args "{\"netuid\": 25, \"hotkey\": \"$HOTKEY_SS58\", \"limit_price\": $BURN_LIMIT_RAO}" \
  "${MULTISIG[@]}" --dry-run
btcli call SubtensorModule.add_stake \
  --args "{\"hotkey\": \"$HOTKEY_SS58\", \"netuid\": 0, \"amount_staked\": $ROOT_STAKE_RAO}" \
  "${MULTISIG[@]}" --dry-run
btcli call SubtensorModule.set_childkey_take \
  --args "{\"hotkey\": \"$HOTKEY_SS58\", \"netuid\": 25, \"take\": 11796}" \
  "${MULTISIG[@]}" --dry-run
VALIDATOR=/absolute/path/validator
"$VALIDATOR" take status --config="$VALIDATOR_CONFIG"
```

Review each dry run, then repeat it without `--dry-run` and have a second
signatory approve it.
- Root registration stores the runtime's 18% default delegate take for a hotkey
  with none stored yet, so `take status` normally shows the delegate take already
  at 11,796.
- If it doesn't, pin it with `SubtensorModule.decrease_take`
  (`{"hotkey": ..., "take": 11796}`) through the same multisig.
- 11,796/65,535 is 18%, the runtime maximum for both takes.

An increase waits `TxDelegateTakeRateLimit` (delegate) or `TxChildkeyTakeRateLimit`
(childkey) blocks after the last change. Both are 216,000 blocks, about 30 days, by
default, and every change restarts the wait. Decreases are never rate limited, so
setting 18% once and leaving it is the safe path.

Then `take status` must show:

- `registration (netuid 0)` and `registration (netuid 25)` with a uid;
- `delegate take: 11796/65535 (18.00%) stored`;
- `auto parent delegation: false (stored)`;
- `childkey take (netuid 25): 11796/65535 (18.00%) stored`;
- `children (netuid 25): none`, unless the owner chose children;
- `parents (netuid 25)`: the hotkeys that name ours as their child, including the
  SN25 owner hotkey once `ur-owner`'s `set_children` applies.

### As submitted for this launch

The first approvals went in as two multisig operations, which
`btcli multisig pending ur-mainnet` lists:

1. `register_limit` on SN25 with a 0.01 TAO price limit.
2. The remaining calls as one `Utility.batch_all`:
   `set_auto_parent_delegation_enabled` false, `add_stake` of 1 TAO on netuid 0,
   `root_register`, then `set_childkey_take` 11,796 on netuid 25. Call hash
   `0xf814acf89d736e7956dabdebe03c2d57411896a1f488df6409e961c223ff4e93`.

A batch holds one deposit instead of four, and it is atomic: if any call fails,
none applies and the deposit is returned. The second signatory must approve the
registration first. Until it executes, the multisig doesn't own the hotkey, so the
batch would fail. btcli takes nested calls in enum-variant form,
`{"calls": [{"SubtensorModule": {"<call>": {...}}}, ...]}`, and every signatory
must pass the same calls in the same order.

### Run it on snow

`xops/main/ansible/run-validator.sh` builds the validator from `sn/cli/validator`
for linux/amd64 and linux/arm64 and stamps the version from `git describe`. It
generates the systemd unit and runs `playbook-validator.yml` against snow. The
unit runs this as a dedicated user, with `Restart=always`:

```text
validator run --config=<path> --progress-file=<path> --durable-volumes=<path> \
  --durable-volumes-sha256=<hash> --operators-refresh=1h
```

The paths and hash are inventory variables; nothing secret is committed. The
playbook refuses to start unless the config, seed and durable-volume files exist
with the expected mode and owner. The coldkey seed never goes to snow.

As launched, the validator tree is `/srv/sn25/sn-validator`, and
`/etc/sn-validator` holds the pending and final validator configs and the
durable-volumes declaration, all on snow's root filesystem
([as launched](#as-launched--october-8)).

For the readiness receipt, retain the finalized root registration, the take
journal entries, the `take status` output and the service's progress file.

## Commitment oracle

`bindFleetMember` accepts a fleet binding only against the hotkey's commitment as
mirrored into the coordinator by `mirrorCommitment`, and only the active
commitment oracle may call that (`evm/src/STCoordinator.sol`). Miners publish
their fleet commitment natively (`Commitments.set_commitment` with one
`Raw40` field: the ASCII tag `urfleet1` then the 32-byte manifest commitment
hash); something must copy each finalized commitment to chain 964. That is the
`commitment-oracle` service (`cli/commitment-oracle`, library
`commitmentoracle/`).

**Status, 2026-10-14: built, not deployed.** No xops unit, warp alert or config
key exists for it yet, the oracle `0x56Dd…CF03` holds no TAO, and at finalized
block 9,286,264 no commitment was mirrored on mainnet (support items 7906 and
7916). A read-only
`--dry-run --once` against the public lite and archive endpoints found the four
fleet-format SN25 commitments of factury's
`support/plans/sn25-commitment-mirror-runbook.md` with exactly its arguments,
at a gas estimate of about 107,500.

**Fleet commitment format, 2026-10-15.** A one-field `Sha256` commitment does
not say whose it is. The validator's source commitment
(`crv4/source_commitment.go`) writes exactly that from the validator hotkey,
and the validator refuses any coordinator mirror of its source hotkey
(`validator/release_submit_v2.go` `checkSourceRoleV2`). On 2026-10-15 a manual
mirror of the SN25 validator's source commitment (UID 1, tx
`0x4bb7941d…222b5`) halted its steering. The interim fix excluded hotkeys with a
validator permit or without a standalone fleet `set_commitment`; that was
heuristic (a permit can lapse, it dropped valid fleets, and one unreadable role
stopped all mirroring). Fleet commitments now have their own format: **exactly
one `Data::Raw40` field holding `urfleet1` followed by the 32-byte hash**
(`crv4.EncodeFleetCommitmentInfo`, 42 bytes of `CommitmentInfo`; `Raw40` is
`Data` variant 41 and `Sha256` is 131 in the runtime-478 metadata, and
`pallet_commitments` `types.rs` is unchanged in runtime 479). The oracle
mirrors **only** that format and extracts the hash; the contract is unchanged.
It never mirrors a one-field `Sha256` commitment, whether a validator's source
commitment or a fleet published before the tag, and it reads no role, permit or
block body, so no such read can stop it. The validator source format is
unchanged, and its writer refuses to produce the fleet format. Don't mirror by
hand.

**Republish untagged fleets.** A fleet published before the tag is not mirrored
again. A fleet already mirrored keeps binding through `provider fleet bind`
until its mirrored commitment ages past `commitmentMaxAgeBlocks` (the three
fleets already mirrored stay valid until about block 9,360,673), because
`bindFleetMember` reads only the coordinator's mirrored record. Before then,
each miner runs `provider fleet publish` with a release that writes the tagged
format; the oracle mirrors that new commitment. On the mainnet path a tagged
publish is a new recovery intent, so an earlier finalized untagged publish
does not make it report "already finalized". An unresolved untagged publish is
first finished from its original signed bytes, verified with the legacy
decoder and closed with a "republish in the tagged format" outcome, so it no
longer blocks publish, bind or revoke. `provider fleet status` reports an
untagged native commitment as needing a republish.

### What it does

Every `--poll_interval` (30 s) it runs one cycle:

1. At the EVM finalized block it reads `activeCommitmentOracle()`. If that is not
   the key's address it sends nothing. At startup it also checks the RPC's chain
   id and the coordinator's `netuid()`, and refuses to start on any mismatch,
   including in a dry run.
2. It reconciles its own unfinished transaction, if any, and signs nothing new
   while one is in flight.
3. At the native finalized head it lists `Commitments.CommitmentOf(netuid, *)`
   and keeps only entries that are exactly one `Raw40` field of `urfleet1` and
   a nonzero hash (`crv4.DecodeFleetCommitmentRegistrationWithBlockV454`);
   one-field `Sha256` entries (validator sources and untagged fleets), other
   tags or lengths and multi-field entries are ignored. The format alone
   identifies a fleet: it reads no role or permit. `bindFleetMember` itself
   checks the hotkey's live UID. So a tagged commitment from a deregistered
   hotkey can now be mirrored; that costs only gas, at most `--max_sends`
   mirrors per cycle, and the mirror can never be bound. It skips a commitment that `mirroredCommitments(hotkey)`
   at the EVM finalized block already holds (or holds newer), and one older than
   `policyAt(currentEpoch()).commitmentMaxAgeBlocks`, which could no longer be
   bound.
4. For the rest it derives `mirrorCommitment(hotkey, commitmentHash,
   commitmentBlock, substrateHash(commitmentBlock))` from that same finalized
   state: `LastCommitment` must name the registration's block, and
   `chain_getBlockHash(commitmentBlock)` must be a header of that height. The
   block hash is the Substrate hash, never an EVM hash. The `--substrate`
   endpoints are in order of preference (owner, 2026-12-11: snow's own node
   first, public endpoints as fallback). The first is the source of truth; a
   later one is read only while every one before it fails or hangs past a
   minute (`substrate_source_endpoint` above 1). Every other endpoint is a
   cross-check: one that holds the finalized head must return the same
   commitment bytes and block hash, and any disagreement stops the mirror. One
   that is behind the head, lacks its state (`UnknownBlock`) or does not answer
   is skipped, with a log line and `substrate_cross_checks_skipped`, so a
   lagging public archive no longer stalls mirroring as it did from 11:07Z on
   2026-12-11.
5. It mirrors nearest expiry first, at most `--max_sends` per cycle, one
   transaction at a time: an `eth_call` preflight from the oracle address, an
   estimate plus 20% no higher than `--max_gas_limit` (250,000), a legacy gas
   price no higher than `--max_gas_price_gwei` (20), a balance check, and a nonce
   taken only when the finalized, latest and pending nonces agree, so a
   transaction it did not send (such as a manual `cast send`) makes it wait. The
   signed transaction is written to `<state_dir>/mirror-sends/<hotkey>-<block>.json`
   before its first broadcast. A mirror is done only when its receipt is
   finalized and canonical and `mirroredCommitments` matches. A restart
   rebroadcasts the recorded bytes rather than signing again; a recorded
   transaction whose nonce another transaction consumed, or that reverted, is set
   aside as `.dropped-<nonce>` and the commitment is re-evaluated from chain state.
   A preflight `StaleCommitment` (already mirrored at latest) is skipped.
6. Failed cycles back off exponentially to `--max_backoff` (10 min) and redial
   after three in a row.

It never takes a value from anywhere but finalized chain state, and never logs
key material: the key file must be a regular, owner-only file, and errors name
only its path.

### Command

```text
commitment-oracle run --netuid=25 --chain_id=964 \
  --coordinator=0xC18925925E2B7bb9059b7d696b8c92762AE86406 \
  --state_dir=<path> --substrate=<ws url> [--substrate=<ws url>]... \
  --rpc=<rpc url>... --oracle_key_file=<path> --metrics_file=<path>
```

`--dry-run` reads, preflights and estimates every pending mirror and logs the
exact call and calldata it would send, without signing; with
`--oracle_address=0x56Dd…CF03` instead of the key file it needs no key. `--once`
runs a single cycle and exits non-zero if it failed. A dry run still observes
retained transactions and their receipts, but never rebroadcasts them or
rewrites or renames their signed-transaction records.

### Health gauges

After each cycle it writes `--metrics_file` atomically (mode 0644), a
Prometheus textfile for the same Fluent Bit textfile input the validator's
health gauges use. Every name starts with `urnetwork_sn_commitment_oracle_`:
`sample_timestamp_seconds`, `process_start_timestamp_seconds`, `dry_run`,
`oracle_active`, `coordinator_paused`, `last_cycle_ok`, `cycle_failures`,
`evm_finalized_block`, `native_finalized_block`, `native_lag_blocks` (finalized
blocks not yet covered by a complete cycle), `substrate_endpoints` (the
`--substrate` endpoints configured), `substrate_source_endpoint` (the one,
counted from 1, the last cycle read), `substrate_cross_checks_skipped` (other
endpoints skipped as cross-checks in the last cycle; when it reaches
`substrate_endpoints` minus 1, a mirror rests on one endpoint alone),
`commitments`, `fleet_commitments`,
`fleet_commitments_mirrored`, `fleet_commitments_expired`,
`fleet_commitments_conflicting`, `fleet_commitments_inconsistent`,
`legacy_sha256_commitments` (one-field `Sha256` commitments, never mirrored:
validator source commitments and untagged fleets that must republish),
`pending_unmirrored`, `pending_min_blocks_to_expiry`, `in_flight`,
`in_flight_age_seconds`, `oracle_balance_wei`, `oracle_balance_low` (1 below
`--low_balance_wei`, default 0.01 TAO, or when unknown),
`low_balance_threshold_wei`, `mirrors_sent`, `last_success_timestamp_seconds`,
`last_mirror_timestamp_seconds` and `last_error_timestamp_seconds`.

### Deploying it

Deployment belongs in xops, on snow next to the validator, with the key from
`vault/main/sn.yml` (`commitment_oracle.address`, `commitment_oracle.private_key`)
provisioned as an owner-only host file. The exact unit, settings and alerts ops
must add are in factury's `support/plans/sn25-commitment-mirror-runbook.md`
(step 6). Fund the oracle first: at 5 gwei a mirror costs at most about
0.00065 TAO with the 20% headroom.

## Assemble and review the readiness receipt

There is currently **no complete launch-receipt producer or receipt validator**.
The following manifest is a handoff convention introduced by this document, not
an existing tool schema. Store it as `launch-readiness.json` in durable review
storage, with separately retained evidence files and exact hashes.

Include:

- Exact public network/deployment identity and protocol policy hash.
- Source/build/artifact locks and canonical policy artifact reference.
- Original plans, exact approval references and actual finalized transaction
  receipts, native/EVM block hashes and numbers.
- Authenticated proxy/vault/evidence addresses, code/implementation/immutables,
  policy, links, governance and role readbacks; installation identity hash.
- Selected Safe assurance policy and its precise limitations.
- Runtime/metadata/network authority and approved submission-route evidence.
- Actual native roles and reserve recipient census; the signed treasury policy
  (providers `1/10` and treasury `9/10` at launch).
- Operator/validator public configuration projections, dependencies, schema and
  earning-boundary preparation, monitoring and recovery evidence.
- Explicit unresolved blockers/exceptions and independent reviewer decision.

Do not manufacture a `ready` decision from matching strings or passing local
unit tests. Any unresolved launch blocker keeps activation blocked. Any accepted
exception needs its real scope and approval retained; it must not silently
become a successful check.

Avoid a hash cycle: the receipt must not contain its own digest, or a digest of
a final config file that contains that receipt digest. Bind a precisely defined
public config projection **excluding `launch_readiness_sha256`** (and excluding
secrets). After publication, retain final adopted file hashes, binary hashes and
service instances in a separate adoption record referencing the receipt.

Freeze the exact reviewed receipt bytes, obtain the independent approval over
those bytes or their expressly agreed digest, then calculate:

```bash
sha256sum "$REVIEW_DIR/launch-readiness.json"
```

Copy only the 64-hex digest into `readiness_sha256`. Preserve the original bytes
and reviewer approval. Editing or reserializing the receipt afterward requires
new review and a new digest; do not silently overwrite the accepted file.

## Publish the matching identities

Only after the preceding review, update the existing public schedule. Preserve
its attribution and pre-cutoff obligation policy. This is a field illustration,
not a ready-to-apply configuration:

```yaml
mainnet:
  profile: mainnet
  chain_id: 964
  genesis_hash: "0x2f0555cc76fc2840a25a6ea3b9637146806f1f44b090c175ffde2a7e5ab36c03"
  netuid: 25
  activation: reviewed
  deployment_id: "<exact selected label>"
  coordinator: "0x<actual authenticated proxy>"
  settlement_vault: "0x<actual authenticated vault>"
  policy_hash: "0x<canonical protocol policy hash>"
  readiness_sha256: "<64-hex exact receipt digest>"
```

Match these existing unprefixed operator fields in `vault/main/st.yml`:

```yaml
deployment_id: "<same label>"
coordinator_address: "0x<same proxy>"
settlement_vault_address: "0x<same vault>"
policy_hash: "0x<same canonical policy hash>"
launch_readiness_sha256: "<same receipt digest>"
```

This is not the full operator config: its existing enable/profile/network,
operator ID, deployment block, signers and other required settings still apply.
Do not print the secrets file into logs or the handoff. Validate public
projections and signed validator/operator configurations separately.

As launched, `vault/main/st.yml` carries the mainnet values and the launch
readiness digest `10541276…1924`, and `config/main/sn.yml` activation is
`reviewed` ([as launched](#as-launched--october-8)).

Run `bringyourctl sn-transition-status` with the selected main environment; it
reports configuration/declaration matching, not proof of running services or
chain readiness. Apply database migrations with plain `bringyourctl db migrate`
(or the all-in-one operator's `all db migrate`). The `--sn-schedule-sha256` pin
option was removed once sn went live: migrate keeps an existing earning boundary
unchanged and prints a one-line confirmation, and on a database without one it
prepares the boundary from the installed `sn.yml` with no digest check. Retain
migration results and verify actual worker/service adoption; publishing config
alone does not perform these steps. Follow the operator guide for Warp layout
and `WARP_ENV=main`.

The October 6 00:00 UTC cutoff attributes **new earnings** to mainnet. It is not
the last USDC transfer date: pre-cutoff obligations can finish paying later.
Blocked activation must not convert liabilities, double-pay providers or enable
new post-cutoff USDC fallback.

## Return package for the next agent

Return the selected identity values, receipt file/digest and reviewer approval;
public source/build and config projections; all original request/reply and
approval references; finalized receipts and installation readback; treasury and
role evidence; migration/adoption status; and an explicit remaining-blocker
list. Include original durable journal paths and recovery instructions. Never
include private keys.

For every interrupted action, report whether it is unsigned, signed, submitted,
ambiguous or finalized. Retry transient reads using retained checkpoints; do
not redo completed actions. If a signed or broadcast outcome is unknown,
reconcile the original custody before requesting another signature.

The field definitions are implemented in
[Server's transition gate](../../server/provider_payout_transition.go),
[operator identity matching](../../server/controller/st_payout_transition.go),
[protocol policy canonicalization](../protocol/policy.go),
[contract preview](evm_phase_preview.go) and
[evidence deployment domain](evm_evidence_create.go). Use these current sources
when older planning prose disagrees.
