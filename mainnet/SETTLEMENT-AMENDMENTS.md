# Signing a settlement amendment

How the owner fixes when an amendment to settlement starts, on the sn side. Two amendments start at epoch 8:

- the extender pool, whose first epoch is `E_x` ([WHITEPAPER.md](../WHITEPAPER.md) §8.6.7);
- capture the flag, whose first epoch `E_c` and split ([CAPTURETHEFLAG.md](../CAPTURETHEFLAG.md) §2.4).

Each is fixed by one line of plain text, signed with the price sheet's pinned key: the sole owner of the governance
Safe, on its Ledger. The signed lines go in [`amendments.yml`](../amendments.yml), beside `price.yml`, which the site
publishes at <https://ur.xyz/amendments.yml>. The server, the validator and `snclaim` read it through the
`amendment` package.

Both entries for epoch 8 are due during epoch 7, before epoch 8 starts at block 9,600,028 (about 2026-11-27 18:25Z).
The tool refuses an entry whose first epoch has started, so a missed deadline moves the start to epoch 9.

## 1. Before signing

- **The carry contract's address,** for capture the flag's line. The contract is created after the timelock
  operation, with a private random salt, so the line is signed once it exists ([CAPTURETHEFLAG.md](../CAPTURETHEFLAG.md)
  §11.2). Take the address from `sn-mainnet ctf-carry review` after the creation, which checks the code, the
  residual and the opt-outs at it ([BOOTSTRAP-CONTRACTS.md](BOOTSTRAP-CONTRACTS.md), "Capture the flag carry").
  Write it in its EIP-55 checksum form, as `cast to-check-sum-address` prints it. The tool refuses any other
  form, so a mistyped address fails before anyone signs it.
- **The readers' releases.** The server and every validator must run a build that reads amendments before epoch
  8.
- **The site.** It must serve `amendments.yml` before any reader depends on it, which is before the signing: the
  file without entries verifies too. A reader with a pinned signer that has never verified the file treats the
  amendments in force as unknown, and configuration does not stand in for that.
  - **The server.** Its settlement v2 builder builds no epoch's rows until it holds a verified file. So the site
    serves the file before the taskworker that reads amendments is deployed, which is before the end of epoch 6
    (about 2026-11-20 18:25Z).
  - **Since 2026-11-12** (web 2026.11.12-outerwerld-1096925520), <https://ur.xyz/amendments.yml> serves the file
    without entries, and `verify --url` reads it.

## 2. Sign each line

The lines for epoch 8:

```text
UR settlement amendment v1: chain 964, sn 25, no 1, from epoch 8, intra-platform and intra-network extenders, units egress prefix, free and paid, zeta 1, half by unit half by relay bytes
UR settlement amendment v2: chain 964, sn 25, no 1, from epoch 8, capture the flag, ctf pool 4294967297, carry <the carry contract's address>, shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census
```

**The extender pool was signed from epoch 9.** The version 1 line above shows epoch 8, as first planned. The signed
entry, published in [amendments.yml](../amendments.yml), is the same line with `from epoch 9`.

Only the chain, sn, operator, first epoch and carry contract can vary. Every other term is fixed by the owner's
decisions, and the tool refuses a line that differs from them in any character.

**Capture the flag is signed as version 3 (2026-12-09).** Its draw mixes the operator's draw secret with drand's
round, and each award is capped ([CAPTURETHEFLAG-DRAW-MIX.md](../CAPTURETHEFLAG-DRAW-MIX.md)). Capture the flag did
not start with epoch 8, and the tool no longer signs the version 2 line above. Its line, from the epoch the owner
announces, with the owner's cap of 5 α:

```text
UR settlement amendment v3: chain 964, sn 25, no 1, from epoch <E_c>, capture the flag, ctf pool 4294967297, carry <the carry contract's address>, shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census mixed with operator secret committed in census, award cap 5 alpha
```

Before it is signed: the server, validator and `snclaim` releases that read version 3 are out; st.yml's
`ctf.draw_secret_key` is in the vault and the taskworker has restarted onto it; and the site's amendments gate
reads version 3 ([CAPTURETHEFLAG.md](../CAPTURETHEFLAG.md) §11.2).

The extender pool's line binds the owner's split of 2026-11-16, "half by unit half by relay bytes" (WHITEPAPER.md
§8.6.8, decision 17): every reader must run a build that reads it before the owner signs, since a reader built for
the line without it refuses it, and a line without it is not one this release reads.

The extender pool's "intra-platform" covers exactly the platform endpoint kinds the operator's registry accepts:
sidecar's TLS, SMTP and MX edges (`tlsedge`, `smtpedge` and `mxedge`), each a client on one of the operator's own
networks ([WHITEPAPER.md](../WHITEPAPER.md) §8.6.2). The registry refuses any other kind. A new kind is a new
rule, so it needs a new signed entry.

**The egress hash scheme is version 4 (drafted 2026-12-12, not signed).** From its first epoch the operator keys
each settlement epoch's egress prefix hashes ([WHITEPAPER.md](../WHITEPAPER.md) §8.4, [VALIDATOR.md](../VALIDATOR.md)
§8.1) with 32 random bytes of that epoch's own and deletes them a day after the epoch, so the operator can no
longer test an address against an old epoch's hashes. The policy's `egress_hash_key_id` (`mainnet-v1`) then names
the scheme rather than one key, and the operator's `GET /verify/stats` publishes `mainnet-epoch-v1` as
`egress_hash_scheme_id`, beside the policy's `egress_hash_key_id`, from that epoch. The amendment changes no settlement value: validators compare egress hashes only within one native tempo
and one settlement generation, which the scheme needs and nothing more. It is a line rather than a successor
policy because a new policy hash would move every payout consent out of the new epochs' domain (the `amendment`
package's doc). Its line, from the epoch the owner announces:

```text
UR settlement amendment v4: chain 964, sn 25, no 1, from epoch <E>, egress hash scheme mainnet-epoch-v1, one random key per settlement epoch, units egress prefix, key deleted one day after its epoch
```

A reader built without version 4 refuses a file that lists a version 4 line, so the order is:

1. Validator and `snclaim` releases that read version 4 are out, and every validator runs one. So does the
   server, built against this sn (its source lock bumped): its settlement builder holds no verified file with a
   line it cannot read, and builds no epoch's rows without one. The site's amendments gate (web
   `scripts/amendments-gate.mjs`) reads version 4, so ur.xyz can publish the file.
2. The server's switch is configured for `<E>`: verify.yml `egress_epoch_keys_from_epoch: <E>` and
   `egress_epoch_key_scheme_id: mainnet-epoch-v1`, and the api, connect and taskworker restarted onto it before
   `<E>` starts.
3. The owner signs the line during epoch `<E> − 1`, as below, and it is merged and served before `<E>` starts.
4. A day after `<E>`'s first key is in use, the static `egress_hash_key` leaves vault/main/verify.yml.

For each line, in this repository:

1. Print what to sign. The owner supplies the signing key's derivation path:

   ```bash
   go run ./cli/amendment message --in=amendments.yml --rpc="$RPC" \
     --ledger-path="<the owner key's derivation path>" --line="<the line>"
   ```

   `$RPC` is an EVM RPC endpoint for chain 964. The tool reads the current epoch from the coordinator and refuses
   in these cases:
   - a node whose latest block is more than five minutes old;
   - a first epoch that has started;
   - an entry that would come before one already in the file.

   It also says how many blocks remain before the first epoch starts.
2. Run the `cast wallet sign --ledger` command it prints. Approve only if the device shows exactly the printed
   line.
3. Attach the signature:

   ```bash
   go run ./cli/amendment attach --in=amendments.yml --rpc="$RPC" --signature=0x... --line="<the line>"
   ```

   Attach checks the epoch again. It accepts only the pinned signer's signature over exactly that line, and it
   writes nothing unless the whole result verifies.

`--current-epoch=N` can stand in for `--rpc` where no RPC is at hand. The tool then trusts N.

## 3. Verify and publish

```bash
go run ./cli/amendment verify --in=amendments.yml --rpc="$RPC"
```

During epoch 7 it reports, for no 1, that neither amendment applies yet and that each entry from epoch 8 is next.

Merge `amendments.yml` to `main`. The site serves its own copy, refreshed from this file outside this repository,
as it does for `price.yml`. Then, before epoch 8 starts:

```bash
go run ./cli/amendment verify --url=https://ur.xyz/amendments.yml --rpc="$RPC"
```

## If the signing cannot happen in time

Configuration is the fallback (WHITEPAPER.md §8.6.7).

- **Configure the line.** Every reader names the same line, unsigned and identical. A configured line stands in
  only for epochs where no signed entry of its kind is in force.

  | Line | Network operator's server | Each validator |
  | --- | --- | --- |
  | Extender pool (`v1`) | st.yml `amendments:` | the file named by the run flag `--amendments-fallback` ([VALIDATOR.md](../VALIDATOR.md) §11.6); on UR's validator, xops `sn_validator_amendments_fallback` |
  | Capture the flag (`v3`; `v2` is not signed) | st.yml `ctf.amendment_lines` | the release configuration's `amendment_fallback` ([VALIDATOR.md](../VALIDATOR.md) §11.5) |

  For the extender pool, a reader without the line builds or audits those epochs without the component, so the
  roots of a mismatched pair are refused ([VALIDATOR.md](../VALIDATOR.md) §11.6).
- **Sign later.** Sign the entry from the next epoch that has not started. From then on the signed entry applies.
- **Remove the configured line** once the signed entry covers its epochs. A line left in place still applies
  before a later signed start, so postponing a start also means removing the line from every reader.

## A signed entry is permanent

Readers refuse a file that drops or changes an entry, or adds one that takes effect before an entry they hold. So
the file lists its entries in the order they take effect, and only a later entry of the same kind can correct a
mistake, from its own first epoch.

`sign --key-file=PATH` signs with a key held in a file, readable only by its owner, and attaches the entry. It
refuses any key but the pinned signer's, so it is not the owner's path: the owner's key is on its Ledger.

## Version 5, the cap safe harbor

The cap safe harbor ([CAP-SAFE-HARBOR.md](CAP-SAFE-HARBOR.md), owner decision 2026-12-14, signed 2026-12-24, from
epoch 12, block 9,801,628): from its first epoch, a deposit of exactly the epoch cap in force is compliant while the
source epoch's root is not committed, inside its window or after it, weighted by the last verified usage, and stays
compliant once the source statement verifies. Its line, signed and attached with the same commands as above:

```text
UR settlement amendment v5: chain 964, sn 25, no 1, from epoch <E>, cap safe harbor, deposit exactly the epoch cap, compliant while the source root is not committed or once its statement verifies, pool weight from last verified usage within 8 epochs
```

It has no configured fallback: a configured version 5 line is refused, so it applies only from a signed entry. A
reader built without version 5 refuses a file that lists its line, so the validator, the server, `snclaim` and the
site's amendments gate read it before it is signed (CAP-SAFE-HARBOR.md §8).
