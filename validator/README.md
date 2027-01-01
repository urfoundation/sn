# Run an independent SN25 validator

This guide is for anyone who runs their own validator on Bittensor subnet 25.
You use your own Bittensor hotkey, your own host and your own state. You need
nothing from an existing URnetwork validator, and nothing secret from us.

The validator measures URnetwork providers through the network operator. It
publishes its signed evidence and commits its weights to the chain once per
tempo with commit-reveal. The mainnet defaults are bundled in the binary
(`mainnet-profile.json`), so setup needs only your hotkey.

## What you need

- **A permitted hotkey on subnet 25.** It needs a validator permit and stake
  at or above the subnet's threshold. Registration alone is not enough.
- **A little free TAO on the hotkey.** Each tempo, the hotkey signs one batch:
  a commitment and a timelocked weight commit. The batch pays an ordinary
  transaction fee.
- **The hotkey file.** Use a btcli wallet hotkey (btcli writes these
  unencrypted by default), or a file holding the raw 32-byte or hex sr25519
  seed. The file stays on your host with mode 0600. An encrypted keyfile is
  refused; decrypt it first.
- **A funded EVM key** (secp256k1, hex in a file) on the subtensor EVM. It
  pays the gas to publish your activation, once per activation, and receives
  no authority.
- **A Linux host** with an x86-64 or arm64 CPU and a persistent ext4, xfs or
  btrfs filesystem. See [Ports and resources](#ports-and-resources).
- **Chain endpoints.** You need a subtensor WebSocket endpoint and an EVM
  JSON-RPC endpoint.
  - Both must serve historical state. The EVM one must also serve `eth_getLogs`
    over 1000-block ranges.
  - The bundled defaults are `wss://archive.chain.opentensor.ai` and
    `https://archive.chain.opentensor.ai`. For reliability, run your own
    archive subtensor node with the EVM enabled.
  - Setup checks both endpoints and refuses one that would fail later.

## Install

Release archives contain the binary, this guide, `RELEASING.md` and the
bundled `mainnet-profile.json`. When a release is published, download the
archive for your platform, check it against the release's `SHA256SUMS`, and
put the binary on your path:

```sh
sha256sum -c SHA256SUMS --ignore-missing
tar -xzf validator-VERSION-linux-amd64.tar.gz
sudo install -m 0755 validator /usr/local/bin/validator
validator --version
```

To build from source, you need Go (the version in `go.mod`). Clone these
public repositories side by side; `go.mod` replaces them by relative path:

```sh
mkdir urnetwork && cd urnetwork
git clone https://github.com/urfoundation/sn
for repo in connect sdk server proxy userwireguard glog quic-go goidenticons gvisor; do
  git clone https://github.com/urnetwork/$repo
done
git clone https://github.com/bringyour/warp
make -C sn/validator build GOOS_ARCH=linux/amd64 VALIDATOR_VERSION="$(git -C sn describe --always)"
sudo install -m 0755 sn/validator/build/linux/amd64/validator /usr/local/bin/validator
```

Build a tagged commit of `sn` for production, v2027 or newer. Bittensor has run
runtime 608 since December 31, 2026, and no tag before v2027 admits it: a
validator built from an older tag sets no weights. Until there is a v2027 tag,
build `sn` main. Build the other repositories at their own main branches, or at
the commits a release lists.

## Set up

Run every step as the account that will run the validator. Each step derives
its paths from one home directory, by default `~/.urnetwork/sn25-validator`.
Pass `--home=<dir>` to every step and to `validator run` to use another, such
as `/var/lib/sn25-validator` for a service account.

**1. Keys and configuration.**

```sh
validator setup --wallet.name=<wallet> --wallet.hotkey=<hotkey>
```

`--wallet.path` defaults to `~/.bittensor/wallets`; `--hotkey-file=<path>`
replaces the wallet flags. This step:
- checks the chain endpoints;
- creates the configuration approval key and the measurement key;
- writes the initial configuration, signed with the approval key;
- prints the hotkey's registration.

Look for `permit=true, eligible=true` and the hotkey's UID. If the hotkey is
not yet permitted, finish registration and staking with your wallet tools,
then run the same command again: it reuses what it made.

**2. Durable storage.** The runtime directory holds the validator's state and
evidence. Storage preparation declares that directory on its filesystem,
which must start empty:

```sh
validator setup storage --validator-uid=<UID> --fresh
validator setup storage --apply
```

The first command finds the filesystem's mount point, UUID and type (on Linux;
elsewhere pass `--mount-path`, `--filesystem-uuid` and `--filesystem-type`).
It then prints the preparation plan. Review the plan, then apply it. The
default reserve floors are 100 GiB and 100,000 inodes; change them with
`--min-available-bytes` and `--min-available-inodes`.

**3. Sign in.**

```sh
validator setup auth
```

The hotkey signs in to the network operator, which creates your validator's
network there on the first sign-in. Signing in accepts the operator's Terms of
Service.

**4. Activation.**

```sh
validator setup activate --relayer-key-file=<evm.key> --dry-run
validator setup activate --relayer-key-file=<evm.key> --apply
```

Activation publishes your validator's signed activation through the evidence
journal and renders the run configuration. It takes effect at the next
coordinator epoch, which on mainnet is weekly. Repeat the `--apply` command
when it reports `waiting`, until it reports completion. Then start the
validator promptly: its first weight decision must fall in the native epoch
that activation names.

**5. Run.**

```sh
validator run
```

`validator run` with no `--config` runs the home.

## Run with systemd

This unit runs the validator as the `sn25-validator` account with its home in
`/var/lib/sn25-validator`. Do the setup steps as that account with
`--home=/var/lib/sn25-validator`.

```ini
[Unit]
Description=SN25 validator
Wants=network-online.target
After=network-online.target
StartLimitIntervalSec=0

[Service]
Type=exec
User=sn25-validator
Group=sn25-validator
ExecStart=/usr/local/bin/validator run --home=/var/lib/sn25-validator
Restart=always
RestartSec=30
TimeoutStopSec=90
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true

[Install]
WantedBy=multi-user.target
```

Keep the hotkey file readable by that account only. Do not use
`ProtectSystem=strict`: storage preparation checks the declared filesystem's
real mounts, which strict mode hides behind bind mounts.

## Defaults and overrides

The order of precedence is:
1. command-line flags;
2. the files in the home;
3. the bundled mainnet profile.

`validator setup` takes:

| Flag | Default |
| --- | --- |
| `--home` | `~/.urnetwork/sn25-validator` |
| `--wallet.path` | `~/.bittensor/wallets` |
| `--validator-id` | derived from the hotkey; a local ID, not the UID |
| `--rpc`, `--substrate` | the profile's public archive endpoints |
| `--approval-valid-for` | `8760h` |

Setup records its choices in the signed configuration. To change one, set up
a new home; see [Rotation](#rotation).

`validator run` takes from the home:

| Flag | Default from the home |
| --- | --- |
| `--config` | `runtime/activation/validator.yml` |
| `--durable-volumes`, `--durable-volumes-sha256` | the declaration in `config/storage/result.json` |
| `--progress-file` | `config/progress.json` |
| `--steering-operation-timeout` | `60m` |
| `--startup-verified-progress` | always on |

`--config=<path>` runs a configuration made by hand instead; it excludes
`--home`. A home that is missing, or not yet activated, is an error that names
the missing step.

The home holds:
- `keys/`: the approval and measurement keys.
- `config/`: the signed initial configuration, the storage request, plan and
  result, and `progress.json`.
- `runtime/`: the declared state, evidence and activation files.

Back up the hotkey and the home as
[Disk, history and backups](#disk-history-and-backups) describes. Run a home on
one host only: two validators signing with one hotkey race their nonces and
stall.

## Ports and resources

- **Inbound:** none. The validator listens on no port.
- **Outbound:** TCP 443 to the network operator (`api.bringyour.com`,
  `connect.bringyour.com`), `ur.xyz` and `api.drand.sh`. UDP 443 may also be
  used. Your chain endpoints need their own ports.
- **CPU and memory:** 4 or more cores, and 8 GiB or more of memory. A restart
  reads and replays the retained history before steering resumes. On our
  validator that took about 45 minutes, and the time grows with the history.
- **Disk:** a filesystem of its own for the home, of at least 250 GiB, that
  keeps 100 GiB and 100,000 inodes free. See
  [Disk, history and backups](#disk-history-and-backups).

## Disk, history and backups

The validator keeps its whole history on disk and reads all of it at every
start. Its attempt ledger keeps every trail it has measured. It deletes none
of either, and both have fixed limits: the history a budget, the ledger
lifetime caps.

### Sizing

- **The reserve floor.** The declared filesystem must keep 100 GiB and 100,000
  inodes free, the defaults of `validator setup storage`. Below the floor the
  validator refuses to write.
- **The history budget.** Every start reads the retained history within a
  budget of 32 GiB, `max_history_bytes` in the bundled profile.
- **The attempt ledger.** At most 18 GiB on disk; see
  [Attempt ledger caps](#attempt-ledger-caps).
- **Other state.** Replay scratch takes up to 24 GiB. The rest of the state
  grows more slowly than the history.

Give the home a filesystem of its own of at least 250 GiB, mounted at the
home. That holds the floor, a full history budget and the other bounds with
room to spare, and an image of it holds only the validator. With LVM, for
example, before `validator setup`:

```sh
sudo lvcreate --size 250G --name sn25 <vg>
sudo mkfs.ext4 /dev/<vg>/sn25
sudo mkdir -p /var/lib/sn25-validator
echo "UUID=$(sudo blkid -s UUID -o value /dev/<vg>/sn25) /var/lib/sn25-validator ext4 defaults 0 2" | sudo tee -a /etc/fstab
sudo mount /var/lib/sn25-validator
sudo chown sn25-validator:sn25-validator /var/lib/sn25-validator
sudo chmod 0700 /var/lib/sn25-validator
```

### Growth

The history grows with the number of providers the validator measures. Each
tempo's measurement artifact and input carry about 1.5 KB for each of them,
so the history gains about 30 KB a day per provider. On our validator, which
measures 1,947 providers, that is about 60 MB a day. The measured count
follows the subnet's cohort, up to the cap of 4,096 (`max_providers`).

The attempt ledger grows with the trails the validator runs; see
[Attempt ledger caps](#attempt-ledger-caps).

`validator history` prints the history against its budget and each attempt
ledger against its caps. Each line gives the rate of the last seven days and
the day the limit would be reached at that rate. It only reads, so run it
while the validator runs, as its account:

```sh
sudo -u sn25-validator validator history --home=/var/lib/sn25-validator
```

Run it every week. `df -h /var/lib/sn25-validator` shows the filesystem's
free space.

### Sealing

The intent history is `runtime/state/steering-intents.json`, capped at 64 MiB.
When a new intent would take the file past half the cap, the validator moves
all but its newest entries into a segment,
`runtime/state/intent-segments/<sha256>.json`. It writes the segment first,
then the file that pins it by hash and size. This is automatic, and there is
nothing to do. Segments never change and are never deleted. They count
against the history budget, and a start refuses if one is missing or changed.

### Backups

Back up three things:
- **The hotkey.** Keep its mnemonic, or a copy of its file, offline. Nothing
  else replaces it.
- **The home's `keys/` and `config/`.** They hold the approval and measurement
  keys, the initial configuration and the storage records, so store them as
  privately as the hotkey. They change only at setup.
- **The runtime state, as an export.** The validator binds its state to the
  filesystem's UUID and to its directories' inode numbers, so a plain copy of
  `runtime/` never runs again. `validator restore export` takes a copy that a
  signed restore can bind to a new filesystem.

Export with the service stopped, right after the current intent reads
`finalized` or `applied` in `config/progress.json`; export refuses a running
validator and a home stopped in the middle of a steering write:

```sh
sudo systemctl stop sn25-validator
sudo -u sn25-validator validator restore export --home=/var/lib/sn25-validator --out=/var/backups/sn25-validator/2026-12-05
sudo systemctl start sn25-validator
```

The start replays the history, as after an upgrade, so an upgrade's restart is
a good time to export. Export prints the backup's SHA-256; keep it with the
copy. The backup holds the state and evidence but no keys. Copy the directory
elsewhere as it is, and check a copy with:

```sh
validator restore verify --home=/var/lib/sn25-validator --backup=<dir> --backup-sha256=<hash>
```

A backup is only as recent as its export, so also keep the home on redundant
storage, such as RAID 1 or a replicated volume. A single failed disk then
loses nothing. A block-level image of the home's filesystem, taken with the
service stopped, also restores: it keeps the UUID and inodes, so attach it at
the old mount path and start. An image carries no signed restore, so one older
than the hotkey's last decision holds; export it and restore that backup
instead.

### Restore after a disk failure

1. Make sure the old host never runs this hotkey again: disable its unit, and
   wipe its disk or delete its hotkey file before it can boot. The restore
   checks the chain as well: it refuses while the hotkey has decided within
   the last two native epochs.
2. On the new host, create the service account and put the hotkey, `keys/` and
   `config/` back at their old paths. Create `runtime/` on the new filesystem,
   empty, with mode 0700 and owned by the account.
3. Copy the backup to the new host, owned by the account, and prepare the
   restore. It only reads, and prints what it will bind: the backup's last
   decision, the new filesystem, the chain and the 32 bytes to sign.

   ```sh
   sudo -u sn25-validator validator restore prepare --home=/var/lib/sn25-validator --backup=<dir> --backup-sha256=<hash> --out=<manifest>
   ```

4. Sign it with the approval key, offline if you keep the key offline:

   ```sh
   validator restore sign --manifest=<manifest> --manifest-sha256=<hash> --approval-key-file=<approval key>
   ```

5. Apply the signed restore, then start the service:

   ```sh
   sudo -u sn25-validator validator restore apply --home=/var/lib/sn25-validator --backup=<dir> --backup-sha256=<hash> --manifest=<manifest> --manifest-sha256=<hash> --approval-signature=<signature>
   sudo systemctl start sn25-validator
   ```

A restore keeps the activation, so there is no new activation and no week's
wait. `RESTORE.md` describes the manifest and its checks.

After an outage, the validator bridges the missed native epochs itself and
restarts once, when its last intent was applied, that intent is still the
hotkey's latest commitment on chain, and the gap is at most 240 native epochs,
about 12 days. When the backup is older than the hotkey's last decision,
prepare reports it as `stale`; the signed restore then lets the validator
bridge once, from the backup's last decision over the decision the manifest
names. The decisions in between are lost with the disk. Steering holds instead,
with a `validator steering hold:` line, if the chain moved after you signed.
If no backup is usable, set up a new home with the same hotkey. It needs a new
activation, which takes effect at the next weekly coordinator epoch.

### When the history reaches the budget

Nothing is pruned, and the budget is fixed in the signed configuration. A
start whose retained history is over the budget refuses, and the service
restarts and refuses again. A running validator may go on for a while, but
any restart, for an upgrade or a reboot, refuses once the history passes the
budget.

How soon the budget is reached depends on the providers measured:
- at today's 1,947, about 60 MB a day, so about 19 months after a home starts;
- at 3,000, about 90 MB a day, about 13 months;
- at the cap of 4,096, about 120 MB a day, about 9 months.

A home can reach the budget before its approval window ends. When
`validator history` shows the budget nearing, contact us.

### Attempt ledger caps

Each operator's attempt ledger keeps every trail the validator has measured.
Nothing prunes it, and its caps last the ledger's whole life. The signed
configuration fixes them (`evidence_v2.bounds.disk`); the defaults are:
- 1,310,720 trails;
- 10,485,760 records;
- 32 GiB of record bytes;
- 18 GiB on disk, in at most 10,000 files.

At a cap the ledger refuses new trails or records, and measurement stops.

Our validator runs 8 trails at a time. It adds about 11,600 trails and 53,000
records a day, with 200 MB of record bytes and 90 MB on disk. At the default
of 4 trails at a time, expect about half that. A new home at that pace
reaches:
- the trail cap after about 7 months;
- the record byte cap after about 11 months;
- the record cap after about 13 months;
- the disk cap after about 14 months.

The trail cap comes first, before a one-year approval window ends.
`validator history` projects each cap from your own rate. When a cap nears,
contact us.

## Monitoring and logs

The validator logs to standard error, so under systemd use
`journalctl -u sn25-validator`. `config/progress.json` is a bounded status
file that the validator rewrites as it works. Check these together:

- `heartbeat_at` advances, and `publisher.outcome` reports the last write.
- Each tempo's intent reaches `finalized`, then `applied` after its reveal
  block. A finalized commit waits in `reveal_wait` until then.
- `steering.outcome` is not `hard_error` for long, and settlement reaches its
  target.
- On chain, your hotkey's UID has fresh weights each tempo.
- Diagnostic drop counters do not grow. A quiet error log alone proves
  nothing.

A `validator steering hold:` line that says this build does not admit the
chain's runtime names that runtime. Steering signs nothing until you upgrade.
Trails, settlement and the audit keep running, and the process does not
restart itself. A hold line about a native epoch gap is covered under
[Restore after a disk failure](#restore-after-a-disk-failure).

## Upgrades

- **Validator releases.** Replace the binary and restart the service. Keep the
  home: a new home is a new validator, with a new activation and a week's wait.
  Expect the startup replay after each restart.
- **Subtensor runtime upgrades.** A new runtime is admitted automatically when
  every interface the validator consumes is unchanged. A runtime whose
  interfaces still need review holds steering, as above, until a release
  admits it. Upgrade promptly when one is announced: a validator that stops
  setting weights loses its dividends. `RELEASING.md` describes how releases
  are made.
- **Protocol changes.** These arrive as releases too. A settlement amendment
  that takes effect before its signed entry may need
  `--amendments-fallback=<file>` on `validator run`. Use it only with the
  exact lines the subnet owner publishes, and remove it once the signed entry
  is published (VALIDATOR.md §11.6).

### Rotation

The signed configuration's approval expires after `--approval-valid-for`
(8760h by default), and steering stops at the window's end. To move to a new
configuration, other endpoints or a new approval, set up a second home with
the same hotkey:
1. Set up the new home, then prepare its storage, sign in and activate it,
   while the old home keeps running.
2. When the new activation completes, stop the old service and start the new
   one.

Only one home may run at a time. The new home starts with an empty history,
on a filesystem of its own, as [Sizing](#sizing) describes. A command that
renews a configuration in place is planned.

## What to ask us for

Nothing secret. Contact us (support@ur.io, or your URnetwork contact) before
activation with:
- your hotkey's ss58 address;
- your host's egress IP addresses.

The network operator provisions each validator's capacity for uploading its
evidence. Its api limits requests per address. Once your activation is
admitted, the validator also sends a short-lived validator class token with
its client sign-in on each api request. The operator charges those requests
to a validator rate class sized for a restart's replay. A
`validator diagnostic:` line with `code=validator_class_ready` reports that
the class was gained, and `code=validator_class_unavailable` that it was not;
`cause=hard_error` there means the operator refused it. Without the class,
requests are limited as they were before the class existed. Measurement
traffic through providers is carried like any network's.

The operator's server keeps the validator's evidence, and once it closes
reading that evidence to everyone else, only its admitted validators may read
it. So a restart signs in to each operator that keeps the evidence before it
replays its history (the startup stage `API sign-in`). If a sign-in doesn't
complete, the restart replays its own retained copies instead, and a
`validator diagnostic:` line with `code=startup_replay_local` says so. The
operator's sign-in then keeps retrying as before; if it needs you,
`network_sign_in_rejected` or `authentication_recovery_required` says what to
do.

The validator's measurement traffic is paid from its network's data balance,
and an admitted validator gets a data grant for it. When the validator gains
its class token, the operator grants the network it signed in with 350 GiB,
valid for 30 days, unless its hotkey already holds a grant. The next grant
comes in the last 2 days of the current one while the activation stays
admitted, so a running validator does not run out between grants; what is
left of the old grant stays usable until it ends. A grant is data only, costs
nothing and is not Pro, and it shows in the network's data balance. A
validator whose activation is not admitted gets no grant. The operator sets
the amount and the period.

We announce releases, runtime reviews and protocol changes to registered
validators.

## SN25 rules for validators

- Run an unmodified release, and only one signer per hotkey. Do not run
  another weight setter beside the validator.
- Weights are set once per tempo, by commit-reveal with timelocked commits,
  under the subnet's weights version key. The validator does this itself.
  Never copy another validator's weights.
- Keep the validator permit, stake at or above the threshold, and enough free
  TAO for each tempo's fee.
- Keep the configuration's approval window current, and upgrade promptly when
  a release is announced.

## Other modes and manual setup

`validator run --measurement-only` and `validator run --all-operators` measure
without setting weights. They are useful to check connectivity while
activation waits. VALIDATOR.md §12 describes them.

The setup steps wrap commands you can also run by hand. See `--help` for
each:
- `validator init`
- `validator configure`
- `validator status --config`
- `validator storage-prepare`
- `validator auth --config`
- `validator activate`
- `validator run --config`

`validator register` and `validator stake add` sign with a coldkey seed file
and need their own journal declaration. Most operators use their wallet tools
for these instead.
