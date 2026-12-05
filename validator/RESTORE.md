# Restore a validator home from a file-level backup

A validator home binds its runtime state to the filesystem that holds it, so
that a copy of the state can never run as a second validator by accident. Two
homes signing with one hotkey race their nonces and stall. The cost of that
protection is that a file-level backup cannot be restored as it is, and a home
whose disk is lost has needed a new home and a new activation.

A restore rebinds one backed-up home to one new, empty filesystem. Only the
configuration's approval key can authorize it, by signing a manifest that
names the old home, the backup, the target and the chain as observed. Nothing
else changes: a home copied file by file is still refused, and so is every
restore without that signature.

## What binds a home to its filesystem

Two layers, both checked at every start:

- **The storage declaration** (`durablevolume`, schema v2). Each declared
  state root records the filesystem UUID, the mount path and type, the root
  directory's inode, a 32-byte generation in the root's
  `user.urnetwork.durable-root-generation` attribute, and the exact bytes of a
  volume marker and of one lease per root.
- **Custody checkpoints inside the state.** Each attempt ledger directory
  carries `user.urnetwork.attempt-ledger-custody`: the directory and database
  inodes, the migration receipts' inodes, and the acknowledged ledger head.

A copy has a new UUID, new inodes and no attributes, so the declaration refuses
it, and even a hand-written declaration leaves every ledger refusing its
checkpoint. A restore rewrites exactly these physical coordinates, after it has
verified every byte they describe, and nothing else. Signed records,
migration receipts, intents, segments and evidence are copied byte for byte.

These bindings guard against accidents. Someone who controls the host can
still rewrite unsigned custody by hand; the signature does not prevent that.
It gates the supported tool, and the chain fences below hold whatever route a
second home took.

## The backup

`validator restore export` takes the backup. The service must be stopped:
export opens every declared root with snapshot access, an exclusive lock on the
root's lease, which the running validator's shared lock refuses. Under those
locks it:

1. checks that the intent history ends in a decided intent (`finalized` or
   `applied`), or holds none. A home stopped in the middle of a steering write
   is refused; export it after the next intent is decided;
2. writes, for each root, a physical inventory (`InventoryPhysical`): every
   directory and file with its kind, mode, size, SHA-256, original inode and
   every `user.urnetwork.*` attribute's exact bytes. An attribute kind this
   version cannot rebind is refused here, at backup time, not at restore time;
3. copies every inventoried file and verifies each copy against the inventory;
4. records the state head and pins everything in `backup.json`.

The backup directory holds:

| Name | Contents |
| --- | --- |
| `backup.json` | The schema, chain, deployment, validator and hotkey; the configuration's path and SHA-256; the old declaration's path and SHA-256 (the old home's identity); each root's path, entry count, bytes and inventory SHA-256; and the state head |
| `declaration.json` | The old declaration's exact bytes |
| `roots/N.inventory.json` | Root N's physical inventory |
| `roots/N.fence.json` | Root N's stopped-writer assertion, which the inventory requires |
| `roots/N/` | Root N's files, exact bytes and modes |

The **state head** is:
- the intent file's bytes and SHA-256, and every sealed segment it pins;
- the current intent: native epoch, status, measurement artifact hash, source
  commitment hash and finalized block;
- each ledger's directory and acknowledged head (last sequence, root, record
  bytes, trail count), and whether a pending record was retained.

The SHA-256 of `backup.json` is the backup's identity. It pins the
inventories, and they pin every byte, so the whole backup can be checked with
SHA-256 alone. `validator restore verify` also decodes it the way a restore
does.

The backup holds no keys. The hotkey, the measurement keys, the approval key,
the ledger auditor key and the network credentials stay outside the declared
roots and are restored from their own backups. Neither does it hold the signed
configuration and its authority files; the restore checks that the
configuration on the new host has the backup's exact bytes.

To keep a backup, copy the backup directory as it is (modes kept; attributes
are not needed, they are inside the inventories), then verify the copy.

## The signed manifest

`validator restore prepare` runs on the new host and only reads. It verifies
the backup completely, observes the target and the chain, and writes the
manifest. All fields are public:

| Field | Meaning |
| --- | --- |
| `chain_id`, `genesis_hash`, `netuid`, `deployment_id`, `validator_id`, `hotkey` | The validator, from the configuration |
| `approval_signer` | The configuration's approval public key |
| `config` | The configuration's path and SHA-256 on the new host, equal to the backup's |
| `old_home.declaration` | The old declaration's path and SHA-256 |
| `backup.sha256`, `backup.head` | The backup's identity and its state head |
| `target` | The new filesystem's mount path, UUID and type; each root's path and the inode of its empty directory; the new declaration's path |
| `chain` | The finalized block read (number and hash), the hotkey's account nonce and source commitment slot there, the backup's relation to the chain (`fresh`, `current` or `stale`) and the quiet bound in blocks |
| `nonce` | 32 random bytes |
| `valid_through_native_block` | The last finalized block at which apply accepts it |

The approval key signs 32 bytes:

```
SHA-256("urnetwork-validator-restore-approval-signature-v1\n" || manifest)
```

where `manifest` is the canonical JSON (two-space indent, field order as
above) without its final newline. This is the convention of the other
approval signatures: a domain-separated digest, signed as raw bytes, passed
back as 128 lowercase hex characters. Prepare writes the manifest, a
`.digest` file with exactly those 32 bytes, and prints them. An owner who
signs offline signs the digest file with their existing signer;
`validator restore sign --approval-key-file` does the same for a home whose
approval key is a file.

Apply verifies the signature under the approval signer of the configuration
on the host, never under a key named by the manifest alone, and refuses
unless every field still holds. The target binding means a signature is good
for one filesystem only; the chain binding means it is good only until the
hotkey signs anything; the expiry bounds the rest.

## Fencing

A restored home must never run beside a live old home. The chain is the one
witness both homes share: every decision is one batch, a source commitment and
a timelocked weight commit, signed by the hotkey, and it writes the hotkey's
source commitment slot and advances its account nonce.

**Prepare** reads, at a finalized block, the hotkey's account nonce and source
commitment slot, and compares the slot with the backup's current intent:

| Relation | When |
| --- | --- |
| `fresh` | The backup has no decided intent and the slot is empty |
| `current` | The slot holds exactly the backup's last decision: its source commitment, written at its finalized block |
| `stale` | The slot holds a later write: the hotkey decided after the backup was taken |

Anything else (an empty slot behind a decided backup, or a slot older than the
backup) is refused: the backup and the chain disagree.

**Apply** reads the chain again and refuses unless:
- the account nonce and the slot are unchanged, so nothing was signed with the
  hotkey since prepare;
- at least the quiet bound, 720 blocks (two native epochs), has passed since
  the slot was written. A running home decides every native epoch;
- the finalized block is at most `valid_through_native_block`.

**At run time** the existing checks fence everything after apply:
- Before each commit, the validator requires the slot to hold a write it can
  account for: its own retained history, or the one write a signed restore
  names. A slot written by anyone else stops steering before it signs. If the
  old home comes back after the restored home has committed, the slot holds a
  write the old home never made, and it stops. If the old home commits first,
  the restored home stops the same way. Either way the loser holds instead of
  racing.
- After an outage, the validator records its own bridge edge only when the
  slot still holds its last decision.

**When the backup is current**, nothing new is needed: the restored home's last
decision is the hotkey's latest, the existing automatic edge bridges the
outage (up to 240 native epochs), the process restarts once and steering
resumes.

**When the backup is older than the last on-chain commit** (`stale`), the
restored history lacks decisions the hotkey made public after the backup.
Without a signed restore such a home holds: the edge is refused with
`source_slot_differs`, and even a pinned bridge cannot commit over the
unretained write. The signed manifest is the person's decision this needs. It
names the stale slot, so apply writes a restore receipt into the state
directory (`restore-receipt.json`, the manifest and its signature). At start
the validator verifies the receipt under the configured approval signer. Then
the edge from the backup's last decision is admitted when the slot holds
exactly the write the manifest names, and the source role check accepts that
one write. The public decision history then continues from the backup's last
decision: the decisions between it and the slot are bridged like missed
epochs, and the head EMA folds once. A slot that moved after signing matches
neither the history nor the receipt, so the home holds. The 240-epoch bound
and the approval window still apply.

**Replays.** Apply refuses a target root that is not empty, a declaration path
that exists, and a manifest whose nonce is already recorded beside the target
declaration. Once the restored home signs anything, the nonce check refuses
every replay, on any host.

## Activation

A new home waits for its activation, at most a week on mainnet. Activation
publishes the home's signed activation through the evidence journal: the
hotkey, each operator's measurement key and where its attempt ledger starts.
The coordinator admits activations only at its own epoch boundary, so every
reader settles a coordinator epoch against one fixed set of measurement
identities and ledgers. A new home brings new keys and empty ledgers, so it
joins that set at the next boundary.

A restore does not join the set. It keeps the signed configuration, the
measurement keys and the activation already in force, and continues each
ledger from its acknowledged head. Only where the bytes live changes. So a
restore needs no activation; it skips the wait instead of shortening it. It
cannot be used to skip activation for a new home: the manifest binds an
existing home's declaration and a backup of that home's own ledgers and
evidence, and a new home has neither. If a measurement key is lost, the
ledger cannot continue, and a new home is the only way back.

What a restore cannot recover is what the old home did after the backup.
Attempt records signed after the backup are gone with the disk, and the
restored ledger signs those sequence numbers again from its acknowledged head.
For a `current` backup those records were never part of a public decision; for
a `stale` one they may have been. So take backups often, take them right after
an intent is decided, and keep the home on redundant storage: a restore is for
losing the filesystem, not for a failed disk in a mirror.

## Commands

On the old host, with the service stopped:

```
validator restore export --config=<config> --durable-volumes=<declaration> --durable-volumes-sha256=<hash> --out=<backup-dir>
```

Anywhere, to check a copy:

```
validator restore verify --config=<config> --backup=<backup-dir> --backup-sha256=<hash>
```

On the new host, as the validator's account, with the configuration, keys and
empty private root directories in place at the old paths:

```
validator restore prepare --config=<config> --backup=<backup-dir> --backup-sha256=<hash> \
  --declaration=<new-declaration> --out=<manifest>
```

On Linux prepare finds the filesystem; elsewhere pass `--mount-path`,
`--filesystem-uuid` and `--filesystem-type`. It prints the manifest's SHA-256
and the 32 signing bytes.

Offline, with the approval key:

```
validator restore sign --manifest=<manifest> --manifest-sha256=<hash> --approval-key-file=<approval-key>
```

or sign `<manifest>.digest` with an existing offline signer.

On the new host:

```
validator restore apply --config=<config> --backup=<backup-dir> --backup-sha256=<hash> \
  --manifest=<manifest> --manifest-sha256=<hash> --approval-signature=<128-hex>
```

Apply writes each root's files and verifies them, rebinds every ledger with the
ledger restore's own checks, which verify the complete signed prefix, writes
new root generations, a new marker and new leases, writes the receipt, and
writes the new declaration last. It then opens every root with the new
declaration and every ledger with the production opener, and prints the
declaration's path and SHA-256 for `validator run --durable-volumes`. If apply
stops before the declaration is written, empty the target roots and run it
again with the same manifest.

With `--home`, each command takes its paths from the home: the run
configuration, the declaration in `config/storage/result.json`, and for apply a
new declaration in `config/storage`, which the new `result.json` names.

## Limits of this version

- Custody kinds rebound: the storage declaration and the attempt ledger
  checkpoint. A backup that holds provider request custody, publication
  namespace custody, a native journal or any other `user.urnetwork.*`
  attribute is refused by export and verify.
- One declared volume, at most 32,768 entries per root (the physical inventory
  bound).
- The target roots have the old absolute paths; the configuration names them.

## Tests

`restore_command_test.go` drives the commands through their CLI entry with a
real signed configuration, real storage preparation, real ledgers and
synthetic mount and chain facts:

- an unsigned restore is refused, and a copy under the old declaration or a
  hand-written one is refused;
- a signed restore binds, and the home opens with the production openers;
- a wrong key, a changed manifest, another backup, another target, an expired
  manifest and a replay are each refused;
- a stale backup holds without the receipt and bridges with it; a slot that
  moved after signing holds;
- the old home is fenced once the restored home has committed.
