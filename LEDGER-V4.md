# Ledger v4: row ids in place of device ids

Design, 2026-12-12, not implemented. It amends the pool ledger (`VERSION2-FINAL.md` §6, `WHITEPAPER.md` §8.2, §8.6)
and capture the flag's census and awards (`CAPTURETHEFLAG.md` §4.2, §5) from the first epoch of a signed amendment
entry. The owner's decision of 2026-12-12 (provider-records sweep Q12, "Two steps"): step one, a census row that is not
eligible names no wallet (ledger `CheckCensusRows`, a client's nonzero coldkeys agree); step two, this, with capture
the flag's v3 launch release. Only `ledger/rowid.go` exists so far: the derivation every reader and the server share.

## 1. Why

Every published ledger file names devices beside wallets: a provider row is `client_id ‖ coldkey ‖ usage_bytes ‖
head_excluded`; an extender census row names the extender, its provider client and the client's coldkey; relay and
share rows name the client; capture the flag's census names each candidate's client and its awards the winner's client
and coldkey. A `client_id` is the device's stable id, which also appears in trails, proofs and the operator's records,
so anyone holding one links that device to its wallet and its bytes, epoch after epoch (`WHITEPAPER.md` §11.4). v4
publishes, in place of each id, a pseudonym that changes every epoch and that only the id's holder can compute.

## 2. The row id

```
row_id(domain, e, id) = SHA-256(domain ‖ u64be(e) ‖ salt_e ‖ id)[0:16]
```

- `id` is the 16-byte client or extender id; `e` the covered epoch; `salt_e` 32 bytes of `crypto/rand` the operator
  draws when it first builds epoch `e`'s rows, keeps with them so every rebuild reproduces the same objects, and
  publishes in the header (§3).
- The domains (`ledger/rowid.go`), one per list an id is joined in:

  | Domain | Names | Joined with |
  | --- | --- | --- |
  | `urnetwork/ledger-v4/provider` | a provider row's client, in an epoch's provider chunks and in a recovery component's | head bindings (check 6) |
  | `urnetwork/ledger-v4/census-client` | an extender census row's provider client, and the relay and share rows of that component | each other (`CheckRelayRows`, `SplitExtenderPool`), head bindings |
  | `urnetwork/ledger-v4/census-extender` | an extender census row's extender | nothing |
  | `urnetwork/ctf-v4/member` | a capture the flag census row's client and its award | each other (the award check), head bindings, member tickets |

  Separate domains keep one device's provider row, extender rows and capture the flag rows apart: only the coldkey,
  which the rows must carry, still joins them, as it joins a wallet's rows across epochs today. No domain is a prefix
  of another and every other input has a fixed length, so no input reads as another domain's.
- **16 bytes.** A row carries the first half of the digest in its existing 16-byte id field (`ShortRowID`), so every row
  format, codec and chunk bound stays as it is: provider and share rows 57 bytes, census rows 98, relay rows 24, CTF
  census rows 52, award rows 117. A collision inside one list, about `n²/2^129`, is refused by the list's duplicate
  check, never misallocated.
- **Finding one's own row.** A provider computes `row_id` from its client id and the published `salt_e` and looks it up;
  rows stay sorted by their id field, now the row id. Without the client id a row id names no one, and a row id of one
  epoch says nothing about another's.

## 3. The headers

The pool ledger's header becomes `urnetwork-payout-ledger-v4` when it covers an epoch at or after the amendment's
first epoch `E'`. Its entries for earlier epochs keep their v2 or v3 shape, with client ids and no salt, as a v3 header
keeps the entries of epochs before `E_x` without an extender component. Each entry from `E'` carries its salt second,
and a recovery component the salt of its source epoch when that epoch is at or after `E'`:

```
{"epoch":K,"salt":"<64 lowercase hex>","providers":[…],"recovery":[{"epoch":S,"salt":"<64 hex>","amount":A,"providers":[…]}],"extenders":{…}}
```

`"providers": null` (an unrecoverable epoch) has a salt all the same, so the entry's shape never depends on its rows.

Capture the flag's census header becomes `urnetwork-ctf-census-v3`, v2's fields and the salt after the secret:
`{…,"excluded":"sha256:…","secret":"sha256:…","salt":"<64 hex>"}`. The census is committed before the drand round, so
the salt is fixed on chain before the draw's randomness exists. The CTF ledger header keeps its schema: its awards
name the members by the census's ids.

## 4. Rows

| List | Field | v3 | v4 | Sorted by |
| --- | --- | --- | --- | --- |
| provider chunks, recovery components | `client_id` | client id | `row_id(provider)` | row id |
| extender census | `extender_id` | extender id | `row_id(census-extender)` | (client row id, extender row id) |
| extender census | `client_id` | client id | `row_id(census-client)` | |
| relay rows | `client_id` | client id | `row_id(census-client)` | row id |
| extender share rows | `client_id` | client id | `row_id(census-client)` | row id |
| CTF census | `client_id` | client id | `row_id(member)` | (role, country, unit, row id) |
| CTF awards | `client_id` | client id | `row_id(member)` | (role, country, rank) |

Coldkeys, usage bytes, flags, units, relay bytes, amounts, accounts, the sum tree and claims do not change: allocation
aggregates by coldkey and never reads an id (`protocol/ledger_allocation.go`), and a claim is by coldkey.

## 5. Capture the flag's draw

- Head-bound candidates are left out by `bound[row_id(member, k, client)]` for each bound client (`ctf/draw.go:245`).
- A member ticket is `MemberTicket(seed, role, unit, row_id)` (`ctf/draw.go:317`); ties by row id.
- **A unit's country** was its lowest client id's country (`ctf/draw.go:253-258`). Under v4 the operator draws the salt,
  and could draw salts until the lowest row id of a unit whose candidates name different countries lands in the pot it
  wants. So v4 gives a unit the country of its candidate with the smallest member ticket, which the seed decides after
  the round; the winning member is that same candidate. The unit's ticket is then `Ticket(seed, role, country, unit)`
  as before. This changes v4 draws relative to what v3 rules would have drawn, verifiably, from `E'` only. The owner
  confirmed this rule on 2026-12-12: "Confirm (Recommended)".

## 6. What readers compute

- **Validators** (`validator run`'s ledger audit and capture the flag audit) and **snclaim** (`snclaim v2 check`, which
  runs `ledger.Verify`, and its CTF check) map every bound client id they read from the chain to its row id before
  comparing: `ledger/verify.go:906` (provider rows' `head_excluded`), `ledger/verify_extenders.go:138-156` (census
  rows' head-bound flag, by `census-client`), `ctf/verify.go:735-741` (the draw's bound set, by `member`). They check
  that a v4 header's salts are 64 lowercase hex digits and that each covered epoch has one, and otherwise verify as
  today. snclaim's per-client views (a miner asking for its own rows) compute the row id from the client id.
- **The server** draws and keeps `salt_e` with an epoch's rows (one column beside the epoch's stored rows, written once,
  never redrawn), writes row ids from `E'`, and maps client ids to row ids wherever it answers a device about its own
  rows (`GET /sn/ctf/client`, the earnings and ledger views).

## 7. Risks

- **Grinding.** The only place a free salt could choose an outcome is a unit's country (§5), which v4 moves to the
  member tickets. Provider and census row order decides nothing.
- **Linkage left.** The coldkey still joins a wallet's rows across epochs and lists, and units still join an extender's
  rows to its prefix within an epoch; v4 removes the device id, not the wallet.
- **Salt loss.** A server that loses an epoch's salt before its rows are committed draws another; after, the committed
  objects hold it, and a rebuild reads it back from them.

## 8. The amendment

A version 5 line, drafted here and not in the `amendment` package:

```text
UR settlement amendment v5: chain 964, sn 25, no 1, from epoch <E'>, ledger v4 row ids, sha-256 of domain epoch salt and id, salt per epoch in the header, unit country by smallest member ticket
```

Its own kind, so it replaces no extender pool, capture the flag or egress hash scheme entry. Its last clause, "unit
country by smallest member ticket", is the draw rule of §5, which the owner confirmed on 2026-12-12: "Confirm
(Recommended)". It is a fixed term of version 5: a line without it is not a version 5 line.

## 9. Release order

1. The amendment's text is fixed (this document's §8), since every release implements exactly it.
2. sn: the `amendment` package reads version 5; `ledger` decodes and verifies v4 headers and maps bound ids; `ctf`
   reads census v3 and draws under §5; the validator and snclaim releases built on it, and the site's amendments gate.
   Every validator upgrades.
3. The server, its source lock bumped to that sn: salts kept per epoch, v4 headers and census v3 written from `E'`,
   its device-facing views mapping ids.
4. The owner signs the version 5 line during epoch `E' − 1`, with capture the flag's v3 launch line.

A reader built without version 5 refuses a file that lists it, and a reader without v4 refuses a v4 header
(`ErrHeaderSchema`), which is the intended stop: nothing pays on a header a validator cannot read.

## 10. What breaks

- Old validators and snclaim refuse v4 roots; the order of §9 keeps that from happening on mainnet.
- Anything that reads published rows by client id: the site's ledger and capture the flag pages, operator tools that
  look a device up in a root, and support scripts. They compute the row id from the epoch's salt.
- The draw (§5): an epoch under v4 can draw a different country for a multi-country unit than v3 would have.

## 11. Tests each release carries

- `ledger`: the `rowid_test.go` vectors; v4 header round trip with salts, refusals (an entry from `E'` without a salt,
  one before `E'` with a salt, a short or uppercase salt, a salt in a v2 or v3 header); check 6 with bound ids mapped
  through `provider` and `census-client`; relay and
  share rows joined to the census by `census-client` ids; recovery components with their source epoch's salt.
- `ctf`: census v3 round trip and refusals; the draw's bound exclusion by `member` ids; a multi-country unit's country
  by the smallest member ticket, and that a different salt changes no unit's pot once the seed is fixed; awards joined
  to winners by `member` ids.
- `amendment`: the version 5 line's round trip, its fixed clauses, its own kind.
- validator and snclaim: a v4 root approved, a v4 root whose head flags were set by raw client ids refused, a v3 root
  still approved before `E'`.
- server: the salt written once per epoch and reused by every rebuild; v4 objects byte-identical across rebuilds; a
  device finds its own row.
