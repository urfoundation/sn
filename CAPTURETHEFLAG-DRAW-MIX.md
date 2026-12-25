# Capture the flag: a mixed draw and an award cap

Design, 2026-12-09. It amends the draw (`CAPTURETHEFLAG.md` §4.4), the amounts (§4.5) and the audit (§8) from
the first epoch of a signed version 3 amendment entry. Nothing changes for an epoch under a version 2 entry.
The owner's decisions of 2026-12-09 are in §10.

## 1. Why

Each epoch's draw takes its randomness from one drand quicknet round, published at least 60 s after the census
commitment (§4.4). The draw is fair because nobody knows that round when the census is committed. drand's rounds are
BLS12-381 threshold signatures. If that signature scheme were broken, for example by a large quantum computer, the
rounds could be computed before drand publishes them, and the draw would rest on nothing else.

So the draw mixes in a second source that does not depend on drand, and until that ships, each award is capped.

## 2. The mixed draw

- **The secret.** For each epoch the operator makes a 32-byte draw secret that nobody else can compute, and keeps it
  private.
- **The commitment.** The census header names the secret by reference, last in the header:

  ```
  {"schema":"urnetwork-ctf-census-v2", …the v1 fields…, "excluded":"sha256:…", "secret":"sha256:…"}
  ```

  `commitCtfCensus` commits `sha256(header)` at block `B_k`, so the secret is fixed on chain before the drand round
  `ρ_k` exists. The census objects published before the commitment do not include the secret.
- **The seed.**

  ```
  σ_k = keccak256("urnetwork/ctf-draw/v2" ‖ chain_id:u64 ‖ netuid:u16 ‖ pool_id:u64 ‖ k:u64 ‖ censusHash ‖ rand_k ‖ secret_k)
  ```

  The integers are big‑endian, and `secret_k` is the object's 32 bytes. Tickets, member tickets and the rest of §4.4
  are unchanged.
- **The reveal.** The root that first covers `k` publishes the secret object with its other objects, before its header.
  Anyone checks it against the reference in the committed census and recomputes the draw.

## 3. What it guarantees

- **Without the secret, nobody can predict or steer a draw,** even someone who can compute drand's rounds early: the
  seed depends on a value they never see before every input is fixed.
- **With drand intact, nobody can steer it either,** the operator included: the operator commits its secret before the
  round exists, as it commits the census today.
- **No second chance.** The census is write-once, and the secret is fixed by it, so a draw cannot be redone. Withholding
  the secret only delays the roots that cover the epoch, as missing census objects do (§4.3).
- **What it does not cover.** An operator that could also compute drand's rounds early. The operator already attests
  the census (§7, §8), and while one organisation is owner, operator and validator, this is the same trust. A third
  input from another chain (§5) would cover it.

## 4. The award cap

- A version 3 line states the cap in whole α, `award cap N alpha`, or `no award cap`. The owner chose 5 α
  (§10).
- The cap holds for each award, one win in one country and role. A client that wins as provider and as extender has two
  awards. An award takes its slot amount first, then its pot share, together at most the cap. What the cap holds back
  stays in that pot and carries, as an unfilled slot does. A pending award (§4.5) is capped when it is made. Every rao is still allocated: the root's total stays `fundedThrough[e]`.
- The auditor recomputes the cap, so it refuses a root that pays more, or less.
- The operator's routes estimate with it too: `win_estimate` (GET /sn/ctf, `api/operator.yml`) is at most the cap of the
  entry in force for the current epoch, whose draw is the next, and null while the server cannot read that entry.

## 5. Options considered

| Option | Who can no longer steer a draw | Cost |
|---|---|---|
| **The operator's committed secret (chosen)** | Everyone without the secret | No new data source. Verifiers read one more published object |
| A later block hash of a proof-of-work chain | Also an operator that can compute drand's rounds | A new data source and header checks for every verifier, about an hour's wait for confirmations, and roots that may miss their window |
| Both | The same as the block hash | Both costs |

The owner's decision (§10): not now; the block hash joins the draw, by a new version of the entry, before a
second network operator is admitted.

## 6. The terms: amendment version 3

```
UR settlement amendment v3: chain 964, sn 25, no 1, from epoch 12, capture the flag, ctf pool 4294967297, carry 0x<carry contract>, shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census mixed with operator secret committed in census, award cap 5 alpha
```

- Version 3 is capture the flag's kind, so from its first epoch it replaces a version 2 entry. Its other terms are
  version 2's. What varies: the deployment, the operator, the first epoch, the carry contract and the cap.
- `cli/amendment` signs version 3 only, and capture the flag starts under version 3. Readers still read
  version 2.
- Readers that predate version 3 cannot read a file that holds one, and keep their last verified copy. So the server,
  the validator and `snclaim` are released before a version 3 line is signed.

## 7. Verification (§8, amended)

1. **Census.** Under version 3 the committed census must be `urnetwork-ctf-census-v2`; under version 2,
   `urnetwork-ctf-census-v1`. A census of the other schema gives no draw, as a census that is not canonical does. So
   does a secret object that is not 32 bytes.
2. **Seed.** The secret object must match its reference. A missing secret, or one served with other bytes, is a
   missing object, never a reason to cancel the draw. `σ_k` is the mixed seed.
3. **Amounts.** The walk applies the cap of the entry in force for the epoch.

`snclaim v2 check` and the validator read each epoch's entry and run the same audit (`ctf.Verify`).

## 8. Who sees what, and when

| When | Public | The operator only |
|---|---|---|
| The census, at most 50 minutes after `end(k)` | The census objects, with the secret's reference | The secret |
| `B_k` | The census hash, on chain | |
| `ρ_k`, at least 60 s after `B_k` | drand's round | The draw's outcome |
| The root that covers `k` | The secret, the draw and the awards | |

## 9. Implementation

- `ctf`: `CensusSchemaMixed`, `Census.Secret`, `SeedMixed`, `Rules` (the mixed draw and the award cap) per covered
  epoch in `Build` and `Verify`, and the cap in the walk. The zero `Rules` are version 2's.
- `amendment`: `V3`, `NewCaptureTheFlagMixed`, and `CtfTerms.MixedDraw` and `AwardCapRao`.
- `cli/amendment`: refuses to sign a version 2 line.
- The validator and `snclaim v2 check`: each covered epoch's rules come from its own entry.
- The server: each epoch's secret, derived from st.yml's `ctf.draw_secret_key`, the v2 census, the reveal
  with the root, and the shadow report.

Tests: `ctf/mix_test.go` (a party that can compute drand's rounds picks every winner with drand alone and wins only at
chance with the mix; the auditor reproduces a mixed draw from the published objects alone; the rules bind the census
schema; the cap holds, above and below the slot amount and for pending awards) and `amendment/mixed_test.go`.

## 10. Owner decisions, 2026-12-09

1. **Build it now,** in parallel with the rest of the plan.
2. **The cap:** 5 α per winner per draw. The version 3 line states `award cap 5 alpha`.
   - *Clarified 2026‑12‑25, "Yes, 5 per win":* the cap holds for each win. A client that wins as provider and as
     extender in one epoch has two awards, each of at most 5 α, so up to 10 α together (§4).
3. **A block hash:** not now; before a second network operator is admitted (§5).
4. **Version 2:** the signing tool keeps refusing it.
5. **The secret's key:** a new key in the vault, st.yml's `ctf.draw_secret_key`.
6. **The notice:** at capture the flag's launch, with the `/ctf` pages. No draw has run, so no past draw needs
   one.
