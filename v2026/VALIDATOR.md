# `/verify` — The Validator's Routing-Verification Protocol

Design document for the `/verify` API route — the **validator's** cryptographic
routing-verification protocol: a competition in which **validators** walk
server-assigned chains of **providers** (`client_id`s), proving in real time that
they can egress from each provider, and producing per-provider liveness and latency
statistics.

This document specifies the three things needed to implement the route correctly:
the **signature mechanism**, the **probabilities / trail selection**, and the
**statistics**. It also fixes the wire format, the server state model, and the
security scope. **§0.5** then frames the validator's *second* job — turning these
statistics into the per-tempo CRv4 weight vector that steers the release-1.0 two-tier UR subnet
(Bittensor SN25, netuid 25; detailed in **§11**).

---

## 0.5 The validator's two jobs

Release 1.0 merges the old "verifier" and "validator" roles into **one** —
*"Validator (was verifier)"* (`WHITEPAPER.md` §3). That one role has **two jobs**,
and this document is mostly about the first:

1. **Measure (this document, §1–§10).** Run `/verify` trails — walk server-assigned
   chains of providers, proving real-time transit (§3–§6) — and aggregate the
   completed/failed trails into **per-provider liveness and latency statistics**
   (§7), the subnet's core signal: *which providers are the weakest links.* This is
   the cryptographic measurement protocol, kept intact below.

2. **Steer (§11).** Each **tempo** (~72 min), turn those per-provider statistics into
   a Bittensor **weight vector** and submit it under commit-reveal, so the
   validators' evaluation — not a fixed formula — drives the 41% miner emission, the
   Bittensor way (`WHITEPAPER.md` §10). The two miner tiers use **two different metrics**
   (`WHITEPAPER.md` §8.1, §8.4; D25/D27): the per-provider stats aggregate to a **pool
   scalar `Q_n`** for the per-NO **pool** tier (weighted `implied_usage_n × Q_n`, the
   deposits+tier read off-chain, §11.3), while the **head** ranks fleets by their
   **split-adjusted count of distinct routable egress-IP-hashes** (§11.1). For this work
   the validator earns **native Yuma dividends** (∝ stake × vtrust); the fee-funded
   effort bounty is **out of release-1.0 scope**, not a committed later phase
   (`WHITEPAPER.md` §9.2–§9.3, D29).

The two jobs are separated by design: §1–§10 produce an attributable measurement
under an open, adversarial validator set; §11 is the thin consuming layer that maps
that measurement onto on-chain UIDs and weights. **Nothing in §1–§10 changes because
of §11** — the steering reads the statistics, it does not perturb them.

> **Terminology & symbols.** "Validator" is the role formerly called "verifier"; the
> route is still `/verify`. The signing key a validator endorses a trail with is
> still its **path key `vpk`** (its `client_id`'s registered Ed25519 key, §2). Release
> 1.0 has no EVM validator registry or effort claim; the validator separately proves
> its native hotkey/UID when submitting CRv4. The proof's validator signature
> keeps its wire name **`verifier_sig`** (`WHITEPAPER.md` §9.1) — a field name, not
> the role.

---

## 1. What this proves (and what it does not)

Read this first; it bounds every design choice below.

A completed trail proves:

- **Key custody** — the holder of the validator path key `vpk` endorsed this exact path.
- **Real-time sequential transit** — the validator egressed from each assigned
  provider, in a server-chosen order revealed one hop at a time, so the path
  cannot be precomputed and the provider egresses were live during the trail.
- **Server attribution** — the server non-repudiably records which provider sat
  at each hop (the *canonical provider*).

A completed trail does **not** prove:

- **Honest relay of real user traffic.** It measures reachability to *one known
  destination* (the `/verify` endpoint) over the *cold path* with tiny packets. A
  provider can prioritize that path and degrade everything else ("teaching to the
  test"). Closing this needs **destination diversity** (§10), not signatures.
- **Non-self-dealing per-hop.** At the server, "provider X relayed the validator's
  packet" and "X originated the packet from its own egress" are the same
  observable. A party that runs both the validator and provider X can fake X's
  *own* measurement. Whole-trail forgery is bounded by §6 (needs majority of
  `client_id`s); per-hop self-dealing is **not** — it needs only X, and is
  defended only statistically, conditional on an independent validator population
  (§7.7, §10).

**Operating assumptions** (the system is only as good as these):

1. No single party controls a majority of provider `client_id`s.
2. The validator population is **independent of the providers it measures.** This is
   an **open competition** — anyone may run a validator — so this is a property we
   *approximate*, not a precondition we can assume. v1 relies on an honest validator
   *majority* providing a clean baseline against which self-dealing and adversarial
   abandonment show up statistically (§7.5, §7.7); the structural defenses that make
   it hold under adversarial validators are the §10 roadmap. The SN25 mainnet launch
   does not meet this assumption: by owner decision (October 7) UR runs the only
   operator and the only UR validator, which scores UR's own pool, so no independent
   validator cross-checks UR's scoring.
3. Source IP cannot be spoofed (TCP return path) — so a request's source IP is
   evidence the packet truly egressed from that provider.
4. Each eligible provider maps to exactly one egress IP, and that IP resolves to
   exactly that provider (§8) — enforced by eligibility, not assumed.

**v1 scope — best effort as a first step.** This document specifies a shippable
first version for an open competition. v1 includes the affordable defenses
(real-time unpredictable paths §5.1, server-stamped time §3.4, per-trail nonces,
SEED auth + rate limits + poisoning §9, per-step latency §7.5, reputation-weighted
stats and anomaly detection §7.7). v1 **defers** the structural defenses —
**proof-of-routing**, **destination diversity**, and **validator Sybil resistance**
(§10) — and is therefore suitable initially for *internal liveness/latency
monitoring and provisional scoring*, not yet for high-value payouts. §10 is the
explicit path from here to payout-grade.

---

## 2. Roles and identities

Every `/verify` request involves three identities. Keeping them distinct is the
single most important implementation point.

| Role | Identity | How the server learns it |
|------|----------|--------------------------|
| **Validator** | Ed25519 public key `vpk` — the **validator's path key** (a `client_id`'s registered key) | From the request body + signature |
| **Hop / provider** | provider `client_id` | From the **source IP** of the request → egress-IP index (§8.1) |
| **Server** | Ed25519 server key `(server_key_id, server_sk)` | Published out of band |

- The **validator** is whoever is building the trail. Reuse the existing per-client
  Ed25519 key: `model.GetClientPublicKey(ctx, validatorClientId)` already returns a
  raw 32-byte Ed25519 public key (`network_client_key_model.go:24`,
  Redis `ckey_<clientId>`). The validator signs with the matching device private
  key. (A competition-only ephemeral key also works; the protocol only needs an
  Ed25519 `vpk`.) The `vpk` is the validator's **path key** and authenticates its
  routing evidence; it is intentionally distinct from the native CRv4 hotkey.
- The **hop** is the provider the validator is *currently egressing through*. The
  server derives it from the request source IP — the validator never asserts it.
  This is the anchor of the whole proof.
- The **server** holds a dedicated Ed25519 signing key for assignments and
  finalization. Publish the public half so third parties can verify finished
  trails. Carry `server_key_id` (1 byte) in signed messages for rotation.

---

## 3. Cryptographic mechanism

### 3.1 Primitive

**Ed25519 (EdDSA), everywhere.** Rationale: deterministic nonces (no ECDSA
nonce-reuse footgun), 32-byte keys, 64-byte signatures, fast, in the Go stdlib
(`crypto/ed25519`), and already the per-client key type in this codebase. This is
a **signature** scheme — there is no encryption in this design; confidentiality is
not a goal.

> If a validator signature is ever used as a map key / dedup token, hash it
> (SHA-256) first or enforce RFC 8032 canonical `S`. Do not use a raw signature as
> a unique identifier — Ed25519 signatures are weakly malleable.

### 3.2 The four signatures

Two are produced by the validator, two by the server. Each is computed over a
**canonical binary message** (Appendix A), never over JSON. Each message begins
with the global context string `"urnetwork/verify/v1"` and a 1-byte `msg_type`,
which together provide domain separation from every other Ed25519 use in the
codebase and from each other.

| # | Name | Signed by | `msg_type` | Binds / proves |
|---|------|-----------|-----------|----------------|
| 1 | **SEED** | validator `vsk` | `0x01` | "I, holder of `vpk`, am starting a trail" (key ownership) |
| 2 | **EXTEND** | validator `vsk` | `0x02` | "`vpk` has reached this exact ordered path under this trail nonce" |
| 3 | **ASSIGN** | server `server_sk` | `0x03` | "the server assigned this next hop in this trail" (non-repudiable, unpredictable) |
| 4 | **FINAL** | server `server_sk` | `0x04` | "the server attests `vpk` completed this exact timed path" |

What each one is *for*:

- **SEED** authenticates trail creation to `vpk` from the very first hop, so a
  trail cannot be started or hijacked by anyone not holding `vsk`.
- **EXTEND** is the validator's claim, signed at every hop, over the whole path so
  far *including the hop it is currently claiming to have reached*. Because the
  EXTEND at depth `M` covers all `M` `client_id`s, **the final EXTEND alone
  endorses the entire completed path** — that is the signature published in the
  proof. EXTEND covers `client_id`s and the trail header only; **times are not
  signed by the validator** (the server is authoritative for time, §3.4).
- **ASSIGN** commits the server to each randomly-sampled next hop. Because it is
  bound to the per-trail `server_nonce` and returned only *after* the current hop
  succeeds, it is the anti-precomputation commitment: the validator cannot learn or
  grind future hops.
- **FINAL** is the published attestation. It covers all `M` confirmed hops **with
  their server-stamped times**, so the public proof carries timing.

### 3.3 The published proof

When a trail reaches depth `M`, the server returns the proof to the validator that walked it, and keeps it in its
proof index (§6.2):

```
proof = {
  header:      { trail_id, server_nonce, vpk, M },
  hops:        [ (client_id_1, time_ms_1, egress_ip_hash_1), …, (client_id_M, time_ms_M, egress_ip_hash_M) ],
  final_sig:   FINAL signed by server_sk,   // server_key_id included; signs over the full hop tuples incl. egress_ip_hash
  verifier_sig: EXTEND at depth M signed by vsk   // the validator's signature (wire field name, WHITEPAPER.md §9.1)
}
```

Each hop record carries an **`egress_ip_hash`** (v0.4, D27) — `H(prefix(egress_ip, g))`
at the configured subnet granularity `g` (§8.1) — so validators compute the head
**routable-IP score** (§11.1) from the signed proof. It is inside the `final_sig`
preimage (the server attests the egress-IP-hash, not just the client_id), so a fleet
cannot forge which IPs it routed. (The ASSIGN/FINAL canonical encodings of Appendix A
gain this field; a hop tuple is `(client_id, time_ms, egress_ip_hash)`.)

Anyone who holds a proof and the server's published Ed25519 public keys (§3.5) can verify:

- `final_sig` ⇒ the server attests this timed path occurred, and
- `verifier_sig` ⇒ the holder of `vpk` walked exactly this path.

Together they are a non-repudiable completed trail credited to `vpk`. (Recall from
§1: this attests *transit*, not honest relay.)

**Who reads the proof index.** A proof names providers' client ids, when each hop was confirmed and a keyed
hash of each one's egress prefix, so the operator's indexes are not public (owner decision, 2026-12-12: "Sign-in
only"). `GET /verify/proofs` and `GET /verify/stats` answer two readers:

- the operator's own monitor, which sends the operator secret in `X-UR-Operator-Secret`;
- an admitted validator, which sends its bearer with the validator rate class token the operator minted for that
  client in `X-UR-Validator-Class` (`POST /sn/validator-class`).

Everyone else is answered `401`. Only the monitor is served the original transitions (`originals=true`); a
validator that asks for them is answered `403`. A validator verifies and keeps its own trails from the FINAL it is
returned. No validator reads the indexes for scoring (§7).

### 3.4 Time

Every hop time is **server-stamped** with `server.NowUtc()` at the instant the hop
is confirmed, encoded as unix-milliseconds `uint64`. Validator-supplied time is
never trusted and never signed by the validator. This makes the latency signal
(§7) authoritative and unforgeable by the validator.

### 3.5 Server key management

- One active Ed25519 signing key, addressed by `server_key_id` (1 byte), included
  in every ASSIGN/FINAL message so old proofs verify across rotations.
- Store the private key alongside the existing JWT signing material
  (`jwt/by_jwt.go` loads keys from the `jwt.yml` vault resource — add a
  `verify.yml` peer, or an Ed25519 entry).
- Publish all historical public keys (keyed by `server_key_id`) at a stable URL so
  proofs remain verifiable.

---

## 4. Trail lifecycle

```
            routes through A (validator's chosen entry)
validator ─────────────────────────────────────────────►  POST /verify   (SEED: vpk, vsig)
                                                           src IP → hop = A
                                          server: new trail_id, server_nonce,
                                                  trail = [A@t0], sample next = B
            ◄───────────────────────────────────────────  { trail_id, server_nonce,
                                                             trail, next_hop=B, assign_sig }

            routes through B
validator ─────────────────────────────────────────────►  POST /verify   (EXTEND over [A,B], vsig)
                                                           src IP → hop = B
                                          server: verify vsig under vpk,
                                                  check src==B==pending tail,
                                                  stamp t1, record latency(B),
                                                  trail = [A@t0, B@t1], sample next = C
            ◄───────────────────────────────────────────  { …, next_hop=C, assign_sig }

            … repeat until depth == M …

                                          server: depth==M → FINAL, publish proof
            ◄───────────────────────────────────────────  { status: "complete", proof }
```

### 4.1 SEED (depth 0 → 1)

The validator picks an entry provider `A`, routes through it, and calls `/verify`
with no trail.

Request body:
```json
{ "vpk": "<base64 32B>", "client_nonce": "<base64 32B>", "seed_sig": "<base64 64B>", "M": 8 }
```

Server:
1. Resolve source IP → hop `client_id` `A` (§8.1).
2. Verify `seed_sig` is a valid SEED signature under `vpk` (Appendix A.1).
3. Check `vpk`'s `client_id` is allowed to verify (`vpk` is its registered key) and is
   **not** `A` (a validator may not seed through itself). Apply seed rate limits (§9).
   A `vpk` that is not registered → **poison path** (§9) whatever the source resolves
   to, with a synthetic seed hop in `trail[0]`: the caller learns nothing of
   resolution. Under a registered `vpk`, an unresolved source's first two attempts of
   this signed SEED are answered as **retryable** (`421`, §8.2) with no trail; after
   that → **poison path** (§9), but proceed indistinguishably.
4. Check `A` is an eligible provider: `model.GetProvideModes(ctx, A)` is non-empty
   **and** `A` holds an eligibility token (§5.3).
5. Create trail: `trail_id = server.NewId()`, `server_nonce` = 32 random bytes,
   `M` (clamp to `[MMin, MMax]`), `t0 = server.NowUtc()`, confirmed hops `= [A@t0]`.
   **`A` is the validator-chosen seed — exclude it from statistics (§7.6).**
6. Sample next hop `B` (§5). Append pending `B`. Produce ASSIGN.
7. Persist trail (§8.2). Return `{ trail_id, server_nonce, trail, next_hop: B, assign_sig }`.

### 4.2 EXTEND (depth k → k+1)

The validator routes through the pending hop it was given and calls `/verify` with
the trail.

Request body:
```json
{ "trail_id": "<id>", "trail": ["<A id>","<B id>", …, "<pending hop id>"],
  "extend_sig": "<base64 64B>" }
```

Server (all checks must pass; any failure → §4.4):
1. Resolve source IP → hop `client_id` `C` (§8.1).
2. Load trail by `trail_id`. Require `status == active` and not expired.
3. Verify the submitted `trail` equals the server's recorded confirmed hops **plus
   the single pending hop** — the validator may not rewrite history.
4. Verify `extend_sig` is a valid EXTEND under the trail's `vpk` over the canonical
   path of those `client_id`s (Appendix A.2).
5. **Check `C == pending_hop`** — the request truly egressed from the assigned
   provider. (This is "caller `client_id` matches the tail.") If the source resolved
   to no provider, or to another provider than the pending one (co-located providers
   that indexed different families, §8.2), answer the first two such attempts of the
   step as **retryable** (`421`, §8.2), changing nothing; the third fails the step
   (§4.4).
6. Confirm the hop: stamp `t_k = server.NowUtc()`, move pending → confirmed,
   **record `latency = t_k − assigned_at` for provider `C` (§7)**. With the server's
   `hop_latency_from_attributed_attempt` on, a confirmed hop's `assigned_at` is the
   start of the attempt that was attributed: the ASSIGN, or the step's last `421`, after
   which the resend went (§7.5). Off, the default, it is the ASSIGN. The step's deadline
   always counts from the ASSIGN.
7. If `depth == M`: produce FINAL, mark `complete`, persist & publish proof (§3.3),
   return `{ status: "complete", proof }`.
   Else: sample next hop `D` (§5), append pending `D`, produce ASSIGN, return
   `{ trail_id, server_nonce, trail, next_hop: D, assign_sig }`.

### 4.3 Idempotency / retries

A validator may resend the same EXTEND (packet loss). If the submitted trail matches
a hop already confirmed, return the **same** ASSIGN response (store the last
response per trail). Do not double-count latency or advance depth.

### 4.4 Failure / expiry

- If any EXTEND check fails, or the pending hop is not confirmed within `StepTimeout`
  `T`, the step **fails**. The exception is a source that resolves to no provider, or
  to another one: its first two attempts are retryable (§8.2). Record the failure
  against the **pending next hop**
  (the provider that was never reached) — see §7.2 — and move the trail to
  `expired`. Do not publish.
- Failures and expiries are the raw material for the statistics. They are inferred
  from *silence* (an ASSIGN that never produced a matching EXTEND), so they are
  noisy; §7 handles the attribution and confounds.

---

## 5. Trail selection & probabilities

### 5.1 Next-hop sampling

At each assignment step the server draws the next hop **uniformly at random,
without replacement within the trail**, from the eligible set:

```
eligible(trail) = { c : c has an active ProvideMode }
               ∩ { c : c has a family whose one live egress attributes to c (§8.1, §8.2) }
               ∩ { c : c holds an eligibility token (§5.3) }
               \ { hops already in trail }  \ { validator's own client_id }
```

Draw with a CSPRNG (`crypto/rand`). Let `n = |eligible(trail)|` at the draw; record
`n` with the assignment so the analysis knows the exact assignment probability
`1/n` (§7.3). Without replacement guarantees each trail exercises `M` *distinct*
providers (path diversity) and lets a failure be attributed to a single provider.

**Removed and disconnected clients.** A removed client is never drawn. Its removal deletes
its ProvideMode and closes its connections, and the draw also reads whether the client was
removed, for a removal whose cleanup was lost. A client without a connection is not drawn
once its last egress lapses, within 10 minutes. With a cohort, a member that is gone keeps
its place until the settlement epoch ends: it isn't drawn, the draw is uniform over the
others, and while the cohort is full nobody enters it. The next epoch's cohort admits only
eligible providers, so it leaves the member out. A device that is created anew is another
provider. Server: `verifyCandidateAssignable` in `model/verify_model.go`.

**Dead-hop bench (server, owner decision 2026-12-02, from the operator's first server
release after that; the probation of 2026-11-04 before it).** A provider with at least 20
assignments over the trailing 24 h of its §7 rollup, at most a tenth of them confirmed, is
benched:

- **On the bench** the draw skips it, except once every 8 h (a probe, an ordinary
  assignment), the first time 8 h after it was benched, so that a provider that comes back
  can confirm again. A draw that takes the probe and records no assignment, a poison
  trail's (§9), gives it back.
- **Out.** Its first confirmation in a 15-minute period that began after it was benched
  ends the bench, and its count starts afresh: only periods that began after its release
  count toward another one. A provider that has had no assignment for 24 h leaves 30 days
  after it was benched.
- **Outages.** The draws of providers that confirmed in the 24 h before say whether trails
  work at all. Two adjacent 15-minute periods with fewer than 50 such draws, or with under
  half of them confirmed, leave every provider's count. While the last two complete
  periods are such a pair nobody is benched and no probe is drawn, and a probe sent in one
  is given back: the provider's next probe is due at once.
- **Cap.** The rule benches at most half of the epoch's cohort (of the eligible set without
  a cohort), the members with the fewest confirmations per assignment first; the others
  stay in the draw. The cap ends no bench.

Why: each hop drawn on a provider that confirms nothing ends its trail, and admission
checks identity, egress and provide mode, never outcomes. On 2026-11-28, the first full day
after the cohort was refilled, 629 of the 1,462 providers drawn confirmed none of their
assignments and took 39% of them. The probation before this rule needed 50 assignments and
no confirmation, so it caught up over four days, and a provider that confirmed a few
percent was never on it. Replayed on that epoch's draws, the bench holds 511 of the 1,500
members after 24 h instead of 48, and the share of trails that complete rises from 1.6% to
34% on that first day and from 25% to 43% on the fourth. No provider that confirmed more
than half of its draws in the 24 h before and in the 24 h after was benched. A total
outage of 26 h would bench 84% of the working providers without the outage rule, and 1%
with it.

The bench reads `a_Y` and `c_Y` and never writes them, and a skipped draw is not an
assignment or a miss. With no confirmation, a provider's Wilson bound (§7.3) is 0 at any
exposure, so for a provider with no confirmation in the payout epoch skipping it moves no
reward, and one that confirmed keeps the bound of the assignments it actually got. Pool
pay from settlement v2 on is by verified usage alone (WHITEPAPER §8.2). `n` still counts
benched providers, as the v1 server counts members without a token (§7.4). Server:
`model/verify_dead_hop.go`.

> **Anti-precomputation:** the ASSIGN for hop `k+1` is computed and returned **only
> after** hop `k` is confirmed, and is bound to `server_nonce`. The validator
> therefore cannot see, grind, or pre-position the path beyond the current hop.

### 5.2 Core probabilities

Let `N` = number of eligible providers, `M` = trail depth, and consider a provider
`X` that is not the seed.

- **Per-step assignment:** at a draw with candidate-set size `n`,
  `P(assign X) = 1/n`. With a stable eligible set, `n ≈ N − (hops used)`.
- **Appearance in a trail:** the `M−1` server-assigned positions are a uniform
  random `(M−1)`-subset of the `N−1` non-seed providers, so
  ```
  P(X ∈ trail)  ≈  (M − 1) / (N − 1)  ≈  M / N      (large N)
  ```
- **Exposure rate (sizing):** if trails start at rate `λ` (trails/sec), the total
  assignment rate is `λ(M−1)`/sec, spread over `N` providers, so each provider is
  assigned about
  ```
  ρ  ≈  λ (M − 1) / N      assignments per second.
  ```
  Use `ρ` to size the eligibility interval (§5.3) and to know how long until a
  provider accumulates the minimum sample `a_min` (§7.3): `≈ a_min / ρ` seconds.

### 5.3 Eligibility (rate / coverage control)

Each provider carries a token bucket that refills **one token every
`EligibilityInterval`** seconds (the original "a token every N seconds for each
ip"), capped at a small burst. A provider is assignable only if it has a token; on
assignment, spend one. This:

- caps each provider's measurement rate (spreads coverage over time), and
- bounds how often any one provider can be measured — which also bounds how often a
  self-dealer can harvest its *own* node's measurements (§7.7).

**Design note (deliberate change from the original sketch):** the server *samples
among eligible providers and pushes* the assignment, rather than granting the token
to "the first request after the eligible time." A first-come grant is a latency
race that biases assignment toward fast-polling validators and well-connected
providers — i.e. it biases by network proximity, not provider quality, which would
invalidate the equal-probability baseline the statistics depend on. Server-push
sampling keeps the baseline clean.

Implement the bucket in Redis: key `{velig_<clientId>}` (own hash-tag slot),
`INCR`+`EXPIRE` style as in `connect/transport_rate_limit.go:124`, or a token count
with a refill timestamp.

**v1 — guardrails off, validator sets its own rate (D26).** For v1 we run this throttle
**off** (or wide open) and let each **validator drive its own testing/trail rate** as
fast as the network allows — UR is the largest validator by far, and we want to
experiment with maximum measurement throughput. Concretely: `EligibilityInterval` and
the §9 **soft** seed limits become **validator-configurable with a permissive/off
default** (server-push sampling stays, so the equal-probability baseline is intact); only
the **hard per-source-IP DoS backstop** (§9, the state-creation bound on the
nginx-forced `$remote_addr`) remains, because `/verify` still faces non-validator
callers. **Trade-off, accepted:** the token bucket also bounded how often a self-dealer
harvests its *own* node's measurements (§7.7 per-hop self-dealing) and spread coverage
over time; running it off re-opens that cadence — fine while validators are owner-run,
flagged for the independent-validator phase (`WHITEPAPER.md` D26, §12.3).

### 5.4 Resistance to whole-trail forgery (the "needs majority" result)

If one party owns `k` of the `N` providers (fraction `f = k/N`), the probability
that *every* randomly-assigned hop of a trail lands on owned providers is
```
P(all M−1 assigned hops owned) = C(k, M−1) / C(N−1, M−1)  ≈  f^(M−1).
```
Example: `N = 10000`, `M = 8`, `k = 1000` (10%) → `0.1^7 = 1e-7`. To complete a
meaningful fraction of trails purely through owned nodes, `f` must approach 1 —
i.e. whole-trail integrity reduces to "no party owns a majority of `client_id`s,"
an existing network assumption. **This does not bound per-hop self-dealing**, which
needs only `k = 1` (§7.7).

### 5.5 Parameters

| Symbol | Name | Default | Notes |
|--------|------|---------|-------|
| `M` | trail depth | 8 | `f^(M−1)` forgery resistance vs. completion difficulty |
| `MMin/MMax` | clamp on requested `M` | 4 / 16 | reject out-of-range |
| `T` | `StepTimeout` | 30 s | defines a step "failure" |
| `EligibilityInterval` | token refill | **off / validator-configurable (D26)** | v1 runs it off — validators set their own rate (§5.3); a positive value re-enables coverage spreading |
| `TrailTTL` | trail lifetime | `M·T` + 60 s | GC abandoned trails |
| `a_min` | min exposure to report a provider | 30 | §7.3 |
| soft seed limits | per-source-IP, per-`vpk` seed rate | **off / configurable (D26)** | §9; the **hard** per-source-IP DoS backstop always stays on |
| egress-IP-hash granularity `g` | head-score prefix | /29 IPv4, /48 IPv6 (**subnet-configurable**) | the "distinct routable IP" unit for the head score (§8.1, §11.1, D27) |

---

## 6. Trail state model

### 6.1 Records (Redis, with cluster-safe hash tags)

> **Cluster rule:** keys touched in one pipeline/transaction must share a `{…}`
> hash tag (see the Redis pipeline slot rule the codebase already follows, e.g.
> `{pm_<clientId>}`). Tag every key for one trail with `{vtr_<trail_id>}` so a
> single `TxPipelined` over that trail stays in one slot.

Per trail (`{vtr_<trail_id>}`):
```
header        : vpk(32B), server_nonce(32B), M, status, created_at, last_activity
hops          : ordered [ (client_id, assigned_at, confirmed_at|null, assign_n) ]
                // a confirmed hop's assigned_at: its ASSIGN, or with
                // hop_latency_from_attributed_attempt its attributed attempt's start (§7.5)
pending       : (client_id, assigned_at, assign_n)         // the tail awaiting arrival
last_response : cached JSON for idempotent retries (§4.3)
unattributed  : per depth, the step's retryable answers and the last one's time (§8.2)
window        : the head-hash scoring window of the trail's SEED (§8.1)
```
Set `EXPIRE = TrailTTL`; an expired key whose status was `active` is an abandoned
trail and should be swept into the failure stats (§7) by a reaper before/at expiry.

Per provider, for statistics (`{vstat_<clientId>}`):
```
assignments, confirmations          // counters
latency samples (reservoir or t-digest for percentiles)
```

### 6.2 Kept proofs (Postgres)

Persist completed and expired proofs for audit and point accounting, readable only as §3.3 says:
```sql
CREATE TABLE verify_trail (
    trail_id      uuid PRIMARY KEY,
    vpk           bytea NOT NULL,         -- validator Ed25519 path key
    server_key_id smallint NOT NULL,
    server_nonce  bytea NOT NULL,
    depth         smallint NOT NULL,      -- = M for complete
    status        smallint NOT NULL,      -- complete | expired
    hops_json     text NOT NULL,          -- [(client_id, time_ms), …]
    final_sig     bytea,                  -- server FINAL (null if expired)
    verifier_sig  bytea,                  -- validator EXTEND@M signature (null if expired)
    create_time   timestamp NOT NULL,
    complete_time timestamp
);
```
Use `server.Tx` / `server.Db` (`db.go:540` / `:376`). Points per proof are computed
from this table; the scoring function is out of scope here.

**Kept 30 days.** A trail row, and each original transition with the request index rows that name it, is kept
30 days after it was written, then deleted by the operator's retention task alone (owner decision, 2026-12-12:
"30 days"). A guard on each table refuses every other delete, every update and every truncate: it admits a delete
only in a transaction that sets `urnetwork.verify_retention`, and only of a row past its 30 days
(`server/verify_retention_schema.go`). A recovery request for an original past its 30 days (`POST
/verify/original`) is answered with none retained.

---

## 7. Statistics — finding the weakest provider

Goal: per-provider quality, comparable across providers. The naive "incomplete
trails per `client_id` / completed trails per `client_id`" is **wrong** because a
trail is a path — it confounds which hop failed, censors providers downstream of a
failure, and mixes validator abandonment with provider failure. Use the following.

### 7.1 Why rewarding *complete* trails yields the cleanest *incomplete*-trail data

The data we want is the failures; the thing we pay for is completions. That is not a
contradiction — it is the mechanism. Rewarding completion is exactly what makes a
failure *attributable to a provider* instead of noise:

- **Completion reward ⇒ maximum validator effort.** A validator paid only when a trail
  finishes will push every trail as hard as it can. So a hop that fails *despite* a
  validator straining to complete it is strong evidence the **provider** was the
  blocker — not that the validator was lazy or lost interest. The failure signal is a
  *byproduct* of honest maximal effort, and it gets cleaner as the reward grows.

- **The unpredictable reveal makes "tried hardest" structural, not just rational.**
  Each next hop is revealed only after the current one is confirmed (§5.1), so a
  validator cannot see the path ahead and cannot route around a provider it suspects
  is weak. At the assigned hop its only choices are *attempt it* or *abandon the
  whole trail* and forfeit all accumulated progress. The mechanism thus forces the
  validator to exercise the very providers we sampled, in the proportion we sampled
  them — it cannot cherry-pick the easy ones, so every provider's failures get
  observed under the same maximal-effort conditions.

- **Incentivizing failure *directly* would be the real mismatch.** If we paid for
  reported failures we would get *manufactured* ones — validators inducing or faking
  failures for reward. Completion is the only incentive that aligns the validator with
  *trying*, rather than with the outcome we are trying to measure. We never pay for a
  failure; we pay for the effort, and read the failures that effort could not
  overcome.

- **The reward sorts marginal providers onto the right axis — a feature.** A validator
  straining to finish will retry a marginal hop rather than quit, turning a
  near-failure into a *high-latency completion* instead of an incomplete. So the
  binary incomplete signal collapses toward "**truly dead / unreachable**," while the
  graded quality of slow-but-working providers moves into the **latency tail** (§7.3).
  Read both axes: latency percentiles for degradation, incompletes for outright
  failure.

This is why the rest of §7 is built the way it is. **Per-transition attribution**
(§7.2) blames a failure on the one provider that was never reached, so maximal effort
points the signal at a single hop. **Per-step latency recording** (§7.5) ensures that
even when a validator rationally restarts a slow trail, the slow measurement it already
produced is kept rather than censored. The honest residual — that rewarding completion
*purifies* but does not *eliminate* abandonment (a validator can still crash, or
adversarially abandon to grief a competitor) — is what reputation weighting and the
independence assumption (§7.7, §1) are for, and is the boundary v1 accepts (§10).

### 7.2 Attribution: per-transition, not per-trail

A trail fails at exactly one hop: it reached confirmed tail `Z`, was assigned next
hop `Y`, and never produced a valid EXTEND from `Y`. **Attribute the failure to the
pending next hop `Y`** (the provider that was never reached), never to the whole
path. Concretely, per provider `Y`:
```
a_Y = # times Y was a (server-assigned, non-seed) next hop      // exposure
c_Y = # times an EXTEND from Y confirmed within T               // success
f_Y = a_Y − c_Y                                                 // failures
```
This is a hazard/survival framing: each provider is judged only on the trails where
it was actually assigned, which automatically handles **right-censoring** (a
provider downstream of an earlier failure simply has no assignment from that trail,
so it is neither credited nor blamed).

### 7.3 Two signals

- **Liveness / step-completion rate** `r_Y = c_Y / a_Y`. Report with a **Wilson
  score** confidence interval, not a point estimate. Flag `Y` whose interval lies
  below the global rate. This captures *dead / unreachable* providers.
- **Latency distribution** (primary graded signal). For each *confirmed* step into
  `Y`, `latency = confirmed_at − assigned_at`. Report per-provider median / p95 /
  p99. Because the completion incentive (§7.1) converts marginal providers'
  near-failures into *slow successes*, the quality signal lives in the latency
  **tail** — read p95/p99, and treat `r_Y` as a separate liveness flag.

### 7.4 Exposure, baseline, and known-not-equal weighting

- **Minimum exposure:** do not report `Y` until `a_Y ≥ a_min`. Sparse providers
  have meaningless ratios.
- **Baseline:** under the null "all providers equal," `r_Y` and the latency
  distribution are equal across providers up to sampling noise. Test outliers with
  non-overlapping Wilson intervals (liveness) or a peer-percentile threshold on p95
  (latency).
- **Uniform is not required — *known* is.** Eligibility (§5.3) can make the draw
  non-uniform. Because the candidate-set size `n` is recorded at each assignment,
  the assignment probability `1/n` is known, so estimates can be inverse-probability
  (Horvitz–Thompson) weighted if needed. Equal probability only equalizes *power*
  across providers, not correctness.

### 7.5 Record latency **per step**, not per trail

Write the latency/confirmation sample at the instant a hop confirms (§4.2 step 6),
**not** at trail finalization. Otherwise a validator that abandons a slow trail to
start a fresh one (rational under per-completion rewards, §7.1) removes the slow
provider's measurement entirely — **survivorship bias** that makes slow providers
look fast. Per-step recording captures the slow hop that *triggered* the
abandonment.

> Tension to accept: per-step recording lets a self-dealer (validator = provider `Y`)
> bank a flattering measurement for `Y` without completing the trail. Mitigate by
> weighting samples by validator reputation and by §7.7's anomaly detection — do not
> rely on per-step recording alone where validators are untrusted.

**Count the attributed attempt only.** A step answered `421` (§8.2) should be measured
from the step's last `421`, when the resend through the other family went, not from the
ASSIGN: the attempt that landed on a family the provider has not indexed is not the
provider's latency. With the server setting `hop_latency_from_attributed_attempt` on
(a server-only key of `verify.yml`'s `settings`, read once at start),
the server records that start as the confirmed hop's `assigned_ms`, so
`confirmed_ms − assigned_ms`, the published percentiles and the provider-attempt
receipts all exclude the `421`'d attempts; a step with no `421` keeps its ASSIGN time.
The pending hop's record, and its `assigned_ms` in the receipt that assigned it, are
unchanged, so a receipt check must accept a confirmed hop whose `assigned_ms` moved
forward from its pending one's, no later than its `confirmed_ms`. The setting is off by
default: a confirmed hop then keeps its ASSIGN time, the only record a current receipt
check accepts, and its latency still holds the `421`'d attempts. A validator timing its
own steps times the resend alone.

### 7.6 Exclude the seed hop

Only the `M−1` **server-assigned** positions are unbiased random samples. The seed
hop (§4.1) is validator-*chosen* (they pick a working entry), so it is
selection-biased upward. Never count the seed position in `a_Y` / `c_Y` / latency.
**This rule is load-bearing twice over:** it keeps the statistics clean *and* —
because the same server-assigned-only sampling underlies the head **routable-IP score**
(§11.1) and the deferred effort bounty — it is what stops a top-level miner from *farming
its own measurement* (it cannot seed itself, §4.1, so it cannot manufacture routable IPs
it does not serve; the assigned hops it appears in are drawn at random by the server,
§5.1). See §11.4, `WHITEPAPER.md` §9.3.

### 7.7 Known biases the numbers still carry

- **Incomplete = silence.** A failure can be the provider *or* a validator that
  crashed, was rate-limited, or rationally quit. Rewarding completion (§7.1) makes
  engaged validators try hard, which purifies this signal, but cannot remove
  abandonment entirely.
- **Adversarial abandonment.** A competitor can inflate victim `Y`'s `f_Y` by
  abandoning specifically when assigned `Y`. This needs no `client_id`s and is not
  caught by §5.4. It is bounded only by validator independence / reputation.
- **Per-hop self-dealing.** `Y`'s operator can run a validator and self-originate
  `Y`'s step (needs only `Y`). Detect statistically: with enough *independent*
  validator volume, self-dealt samples appear as a too-perfect / bimodal cluster, or
  as good numbers that only ever come from one validator identity. This detection
  exists **only to the degree the validator population is independent** (§1
  assumption 2).
- **Correlated outages.** Providers in one ASN/region fail together; model time and
  region as covariates before declaring a provider individually bad.

For anything beyond ranking (e.g. payouts), fit a per-hop logistic/hazard model
with covariates {assigned provider, position-in-trail, validator (random effect),
time/region} rather than reading marginal ratios.

---

## 8. Source-IP → provider mapping

### 8.1 The mapping (partly new work)

The hop `client_id` comes from the request **source IP**, which is the egress IP of
the provider the validator routed through. Extract it exactly as
`session/client_session.go` does: **`X-UR-Forwarded-For`**, which Warp must
overwrite, then `r.RemoteAddr` only when that header is absent or malformed.

The egress IPs exist in `proxy_client.client_ipv4` / `proxy_client_ipv4`
(`db_migrations.go`), but there is **no reverse index** `egress_ipv4 → client_id`
today — **this is new work**:

- Maintain a Redis hash `verify_egress:<ipv4>` → `client_id`, written when a
  `proxy_client` egress is allocated/released
  (`network_client_proxy_model.go:583`). Look up by encoding the source IPv4 as the
  same `bigint` used in `proxy_client`.
- Or store **salted hashes** of egress IPs (`HMAC(server_salt, ipv4)`), matching
  the original "known ip hashes from providers" so the table does not hold raw
  provider IPs at rest. Look up by hashing the source IP.

Only providers satisfying the one-provider-⇄-one-egress-IP-per-family invariant (§8.2)
are present in this index; everyone else is absent and therefore ineligible. Do the
lookup in **constant-ish time** regardless of hit/miss (§9).

As built, the forward entry `verify_egress_v2_<hash>` names the one provider egressing
from an exact address, in either family (keyed hash, never the raw IP), and an IPv6
address also feeds the entry of its **/64** (§8.2). The reverse hash
`{vce4_<clientId>}` holds one field per live address of that provider,
`<address hash>_4` or `<address hash>_6_<its /64's hash>`, whose value carries the
address's egress-IP-hash (below). A source resolves by its exact address's entry
first; an IPv6 source falls back to its /64's entry only when no client holds the
address and one client holds the /64. It resolves when that entry names the provider
and the source's egress, its IPv4 address or its /64, is the only live egress of its
family in the reverse hash.

**Egress-IP-hash on the trail (head score, D27).** Two granularities, do not conflate:
the reverse index above resolves a hop to a `client_id` at the **exact egress IP**
(the bijection, §8.2). Separately, for the head **routable-IP breadth** score
(`WHITEPAPER.md` §8.4, §11.1) the server records on each confirmed hop an
**egress-IP-hash** = `H(prefix(egress_ip, g))` at a **configurable subnet granularity**
`g` (default **/29 IPv4, /48 IPv6** — what UR uses today), carried in the published proof
(§3.3, Appendix A) so validators count each fleet's distinct routable IP-hashes **from
their own trails**. The prefix hash never exposes the raw exit IP, and coarsening to a
prefix is what makes IPs *shareable*: two distinct exact exit IPs in the same prefix (two
`client_id`s, possibly two fleets) collapse to one hash — counted **split** across the
fleets claiming it (§11.1), so co-located supply is not double-counted. A provider
records **one** hash per scoring window, the settlement epoch (a UTC hour when the
server's epoch mirror is unknown). The first hop it confirms in a window pins its
**IPv4 address's** egress-IP-hash while its IPv4 family attributes to it, else its IPv6
address's, else the hop's own source's: a rule of its index, so no caller steers the
pinned prefix by choosing the family the first hop lands on. Every hop it confirms in
the window records the pin, whichever family it lands on and however its IPv4
transport closes, reconnects or overlaps a new lease. The pin lives its window and a
grace: an epoch of the mirror's length, or a mainnet epoch (50400 12-second blocks,
seven days) when the mirror does not carry it. A trail's hops pin in the window of its
SEED, so one trail never mixes two windows. A poison trail's hop reads the pin but
never sets one. A second family does not double a provider's head score. The seed hop,
which never scores (§7.6), records its own source's hash.

**The key of a window (egress hash scheme, amendment version 4).** `H` is
`HMAC-SHA256(key, "urnetwork/egress-prefix/v1" ‖ masked_prefix)`. Before the scheme's
amendment is in force the key is the one `egress_hash_key_id` names. From its first epoch
each scoring window has a key of its own, 32 random bytes the server draws when the window
starts and deletes a day after it ends, and the exact-address index above is keyed with the
window's key too. A hop records its hash under the key of its trail's window, so two hashes
of one prefix compare equal only within one window. Validators need nothing more than they
do today: they compare egress hashes only within one native tempo and one settlement
generation (`validator/stats.go` `TakeEgressIpHashes`, and the egress reset at a settlement
advance). A trail seeded in the last moments of an epoch can bring the previous window's
hash of a provider into the first tempo after the boundary, at most one more unit for that
tempo.

### 8.2 Eligibility invariant: one provider ⇄ one egress IP per family

The hop lookup must be unambiguous, so eligibility enforces a **bijection** between
eligible providers and egress IPs within each address family. We do not attempt to
disambiguate shared egress — we exclude.

- **An IPv6 egress is its /64.** A host's temporary IPv6 addresses rotate inside its
  /64 (RFC 8981), so its later connections leave from another address than its
  transport's. The addresses of one /64 are one egress of the family, and an address no
  client holds resolves through its /64 when one client holds it. Two providers in one
  /64 each keep their own address and stay attributable; only an address of the /64
  that neither holds, as a rotated temporary one, resolves to neither.
- **Refuse a family with more than one egress IP.** A provider may hold one live IPv4
  and one live IPv6 egress (connect `IPV6.md` A runs one transport per family), and a
  hop resolves when its source is its family's only live egress for that provider. Of a
  family with two live egress IPs (two IPv4 addresses, two IPv6 /64s) neither resolves.
  The provider stays eligible (§5.1) while another family attributes to it: a hop that
  lands on a shared, ambiguous or refused family is answered as retryable (below) and
  resent on the other. A live address whose entry names *another* client, or is
  ambiguous, does not attribute its family, and a hop from it is answered as
  retryable too. (CGNAT-style ambiguity is explicitly a non-goal.)
- **The reverse index must be unique.** If an egress IP is ever observed backing
  more than one `client_id`, that IP resolves to *no* provider — drop it, never guess.
- Maintain the invariant where `proxy_client` egresses are allocated/released
  (`network_client_proxy_model.go:583`): on a provider gaining a second egress IP in
  one family, remove it from the eligible index; on returning to one per family, re-add
  it. Each address keeps its own lease and expiry, so one family's lapsing leaves the
  other attributed.
- **IPv6 / churn:** index both families; expire entries when a `proxy_client` is
  released so a reassigned IP is not miscredited to the previous holder.

**Address family of a hop.** The validator gives IPv4 and IPv6 equal attempts. The hops of
a trail (its SEED and EXTEND posts) alternate the family their tunnel tries first, and each
trail starts on the family the trail before it did not, the first trail on IPv4. Over any
two consecutive trails every depth therefore tries each family first once, whatever `M`.
A retry of a hop keeps the hop's family, except after a `421` (below), which the validator
resends pinned to the other family. Each request falls back to the other family when
the first fails (connect `IPV6.md` C7). The source IP is the provider's egress on the
family that landed, and it resolves when it is that family's only live egress for the
provider. A request whose source the step cannot attribute is answered as retryable: a
registered validator's SEED whose source resolves to no provider, and an EXTEND whose
source resolves to no provider (a family the provider has no live indexed egress in, or
one that is shared, ambiguous or refused) or to another provider than the pending one
(a co-located provider's address: two providers behind one NAT, or in one /64, that
indexed different families):

- **Wire.** `421 Misdirected Request`, `Content-Type: text/plain; charset=utf-8`, body
  `source-egress-unresolved` and a newline. No other `/verify` answer uses `421`.
- **Nothing changed.** A SEED creates no trail and takes no active-trail slot; an
  EXTEND leaves the trail active with the same pending hop; nothing is charged to or
  credited to the provider, or recorded as its hop. The caller resends the identical
  body through the same hop, its tunnel trying the other family first, within the step.
- **When.** An EXTEND is answered so only once it is otherwise valid (trail active,
  step not expired, path matching, `extend_sig` valid), a SEED after `seed_sig` is
  verified and only under a registered `vpk`: any other SEED takes the poison path (§9)
  as it always did.
- **Cap.** Each step answers so at most twice: per trail and depth for an EXTEND, per
  signed SEED (its `seed_sig`) for a SEED. The third unattributed attempt gets the old
  answer: a SEED is poisoned (§9), an EXTEND fails the trail (`400 trail failed`, reason
  `source-egress-unresolved`, or `source-egress-mismatch` for another provider's
  source), so a genuine misroute still fails. A validator sends a step at most three
  times.
- **Latency.** With `hop_latency_from_attributed_attempt` on, a hop confirmed after a
  `421` counts its latency from the step's last `421` (§7.5); off, the default, from the
  ASSIGN.
- **Metering.** Every attempt counts against the seed and EXTEND meters (§9).
- **Validator.** After a `421` the validator resends the step's identical body through
  the same hop pinned to the other family (`tcp4` or `tcp6`, never falling back), and no
  later attempt of the step returns to a family a `421` ruled out: the family is the one
  the answered request reached the server on. Once both are ruled out the step fails
  without another request. A step holds `ExtendAttempts` = 3 attempts, which must stay at
  least the server's `VerifyUnattributedAttemptLimit` (2) plus one: the first try, the
  resend and one retry of it. The hop latency it records counts only the attempts from
  the last `421` on, which the server attributed to the hop. It spaces every SEED
  attempt, these resends included, across all its workers at three quarters of the
  per-`vpk` hard limit, so the resends fit inside its seed pace rather than adding to it.
  The resend rides the identity's open transfer sequences to the hop: the validator
  closes an identity's contracts once each attempt's packet path has joined, except
  after a `421`, and closes what that attempt kept before the identity's next attempt
  through another hop. New sequences would cost the resend, inside the attributed
  latency, the provider's replacement of the sequences it holds for the identity: on a
  carrier it does not know to be reliable, connect drops the new sequence's first
  packet until the sender resends it.

**A second family does not double a provider's budgets.** Seeds under a registered
`vpk` and EXTENDs from a resolved source also count against per-provider meters held
to the same hard limits
(`hard_seed_per_minute_per_source`, `hard_extend_per_minute_per_source`), so the two
families' source IPs share one budget; the concurrent-trail cap
(`hard_active_trails_per_source`) counts per `vpk`, whatever the source; and the head
score's egress-IP-hash is one per provider per window (§8.1).

**Rolling deploy.** The server's reverse index moved from v2 (bare exact-address
hashes) to v4 (fields `<address hash>_4` and `<address hash>_6_<its /64's hash>`; the
v3 layout never shipped). Writers feed only v4. The two versions share the exact
address's forward entry, so each sees the other's claims on an address, and are judged
apart in the reverse index: v2 under its own rule, the client's one live v2 address.
v2 entries lapse one egress TTL after the last v2 writer stops, and withdrawals (proxy
release, reaping) clear them before that. **Deploy order:** the API and the
taskworker first (readers of both versions), then connect (the writers), then the
validators (which handle the retryable answer). Turn `hop_latency_from_attributed_attempt`
on only after every validator, third-party ones included, runs the receipt check that
accepts a confirmed hop's `assigned_ms` moving forward to the step's last `421` (§7.5):
a current validator resends any failed attempt, so it can confirm a hop after a `421`
as soon as the server answers one, and its receipt check refuses the moved
`assigned_ms`. **Rollback order:** turn `hop_latency_from_attributed_attempt` off
first; then connect, so the writers return to v2 while the readers still read it; then
the API and the taskworker. v4 entries left behind lapse within one egress TTL, and
receipts issued while the setting was on keep their moved `assigned_ms`.

> **Bijection (attribution) vs. splitting (head score) — no contradiction.** The
> exact-IP bijection here keeps **hop attribution** unambiguous: one exact egress IP ⇄
> one `client_id`, so a trail hop names exactly one provider. The head **score** counts
> the coarser **egress-IP-hashes** (§8.1) across a fleet's `client_id`s, where two
> *distinct* exact IPs can share a prefix hash and are counted **split** (D27, §11.1).
> Attribution is exact and one-to-one; the score's sharing lives one granularity up.

---

## 9. Anti-deanonymization (poisoning) & DoS

`/verify` must not become an oracle that tells anyone "is IP X a provider, and which
`client_id`?"

- **Poison unknown seeds.** If a SEED's source IP does not resolve to a provider,
  still create a normal-looking trail with valid ASSIGNs and carry it **all the way
  to depth `M`**, then silently decline to publish (mark `poison`, never write
  `verify_trail`). The caller cannot distinguish a real trail from a poisoned one
  until proofs publish.
- **Indistinguishable responses & timing.** Real-vs-poison must match in payload and
  latency. Resolve the IP mapping (§8.1) in constant-ish time; issue ASSIGNs for
  poison trails identically.
- **This is delay+cost, not a wall.** A routing-capable attacker who completes a
  trail still learns the truth via their own `vpk` when proofs publish; poisoning
  only raises the cost to "complete a full trail." It also does **not** address the
  separate leak that *published* proofs reveal `client_id` sequences and timing —
  that is inherent to publishing the canonical provider.
- **DoS bound.** Carrying poison trails to depth `M` costs server state, so rate-
  limit SEEDs per source IP and per `vpk` (Redis `INCR`+`EXPIRE`,
  `transport_rate_limit.go:124`), and optionally require a small proof-of-work on
  SEED. Cap concurrent active trails per `vpk`. A registered key's resolved SEED and
  any resolved EXTEND also count against the provider (§8.2); an unknown trail's EXTEND
  does the same metering whether or not its source resolves.
- **The retryable answer reveals resolution, to a registered key only.** An
  unattributed source's first two attempts of a step are answered `421` instead of
  being poisoned or failed (§8.2), so the caller learns whether its source resolves.
  This is the cost of retrying on the other family (owner decision, 2026-10-13); the
  cap bounds it to two answers per step. A SEED gets it only under a registered `vpk`,
  an EXTEND only with a valid signature for that step. A SEED under any other key takes
  the poison path whatever its source resolves to, with a synthetic `trail[0]` that
  names no client, and its seeds do not count against a provider, so an address in a
  provider's /64 (which resolves to it through the /64) or behind its NAT learns
  nothing.
- **Residual: a published key learns attribution.** A registered key is any key a
  client published, so anyone who publishes one learns whether its source is
  attributed, and a caller in a provider's /64 learns the provider in `trail[0]`, as a
  neighbour behind a provider's NAT already can on main.

---

## 10. Roadmap to payout-grade (deferred from v1)

Because this is an **open competition** (§1), the following structural defenses are
what v1 does not yet include. They are required before per-provider stats drive
high-value payouts or public rankings; until then, treat v1 output as
liveness/latency monitoring and provisional scoring.

- **Proof-of-routing (provider co-attestation).** Have each hop cryptographically
  attest it forwarded the validator's packet, chained through neighbors, to raise the
  bar on per-hop self-dealing (§7.7). Note: a hop signing its *own* attestation is
  forgeable by its operator; the value comes from *neighbor* attestation, which
  again leans on `client_id` independence.
- **Destination diversity.** Have the validator fetch an unpredictable, server-chosen
  *external* resource through each hop instead of only hitting `/verify`, so a
  provider cannot pre-optimize the single measured path ("teaching to the test",
  §1). This is the only thing that converts the measurement from
  *reachability-to-us* into *routing-quality*.
- **Validator Sybil resistance.** If validators are open and points have value, bind
  validator identity to stake / a permissioned set; otherwise per-hop self-dealing
  and adversarial abandonment (§7.7) are cheap. (In the subnet this is exactly what
  the validator's α stake + Bittensor permit and a broad **independent** validator
  set provide, `WHITEPAPER.md` §9.7 — the primary v1 lever toward this roadmap.)
- **Hierarchical stats model.** The logistic/hazard model of §7.7 for payout-grade
  attribution.

---

## 11. Feeding the subnet — steering the two miner tiers

§1–§10 produce the measurement; this section is the **validator's second job** (§0.5):
each **tempo** (~72 min), turn the per-provider statistics into a Bittensor **weight
vector** and submit it under commit-reveal, so the validators' evaluation — not a
fixed formula — drives the 41% miner emission. This is the consuming layer; it reads
§7's output and maps it onto on-chain UIDs. The canonical on-chain treatment is
`WHITEPAPER.md` §10 (setting weights), §8.4–§8.5 (the two tiers and the split θ), and
§9 (the validator's rewards). Nothing here changes §1–§10.

### 11.1 The two tier metrics — pool quality, and head routable-IP breadth (release 1.0)

For every provider with enough exposure (`a_Y ≥ a_min`, §7.4), compute the §7 quality
signals — the **Wilson-score step-completion (liveness)** interval (§7.3) and the
**latency percentiles** (median / p95 / p99, §7.3) — over the **server-assigned,
non-seed** hops only (§7.6). **EMA-smooth** each provider's signal across epochs
(template default α ≈ 0.1). The **two tiers use two different metrics**
(`WHITEPAPER.md` §8.1, §8.4, D25/D27):

- **TAIL — pool quality (`Q_n`).** For a per-NO **pool**, aggregate the per-provider
  stats over the NO's *tail* providers into a single **pool scalar `Q_n`**. The pool's
  weight is `implied_usage_n × Q_n` (§11.3). Release 1.0 fixes `Q_n` as the exact
  exposure-weighted mean of the providers' PPM quality values: exclude every client
  bound into a head fleet, weight each remaining `q_p` by its current assignment
  count (or one for a carried EMA with no current assignment), sum in integers, and
  floor once on division by total exposure. A new provider below `a_min` is absent;
  an established provider below `a_min` carries its prior EMA unchanged. This rule
  lives **only on the tail** (`WHITEPAPER.md` §8.4) and is applied independently per NO.

  **Idle retirement (rule R1, `VERIFY-COHORT-V2.md` §2.1).** At each settlement fold, an
  established provider with **no** assignment in the whole closing window leaves the
  census: its exact and reporting EMAs are dropped, and if it is measured again it
  starts fresh, scored from its first window with `a_min` or more assignments. A window
  in which the validator assigned nobody retires nobody, so an outage can't empty `Q_n`.
  One sparse window (1 to `a_min − 1` assignments) still carries the EMA unchanged. The
  validator's census is therefore at most the providers assigned in its last two
  windows, which is what lets the operator's verify cohort admit new providers. A
  verifier accepts a signed post-fold that is either this fold or the release-1.0 fold,
  which keeps every prior, of the same signed statistics, and nothing else: history from
  before R1 and a validator rolled back to a keep-all build stay verifiable.
- **HEAD — routable-IP breadth (`score`).** A top-level miner is a **fleet** (a hotkey
  binding many `client_id`s, §11.2), ranked **not** by quality but by **how many unique
  IPs it can route through**. From its own trails the validator collects, per fleet, the
  set of **distinct routable egress-IP-hashes** its `client_id`s served (an IP-hash is
  *routable* iff a verified trail hop egressed from it, §7 — liveness is baked in), and
  scores the fleet by that count, **splitting any hash shared with other top miners**:

```
for each measured provider p (client_id c, a_p ≥ a_min, server-assigned hops only):
    q_p = EMA_e( Wilson_liveness(p), latency_percentiles(p) )    # §7.3, §7.6
# TAIL: roll up per-provider quality to a pool scalar
Q_n = aggregate{ q_p : p is a TAIL provider of NO n }            # WHITEPAPER §8.4 (tail only)

# HEAD: split-adjusted distinct routable egress-IP count per fleet (D27)
IPs(u)   = { egress-IP-hash h : some client_id ∈ fleet(u) egressed a verified hop from h }   # §8 (hash at the configured granularity)
claim(h) = #{ top-miner fleets u' : h ∈ IPs(u') }               # how many top miners share this hash
score(u) = Σ over h ∈ IPs(u) of  1 / claim(h)                   # EMA-smoothed; the top-level miner's weight, directly
```

So two fleets sharing an egress-IP-hash (e.g. distinct exact exit IPs in the same
configured prefix, §8.1) each get **0.5** for it — overlapping/co-located supply cannot
be double-counted, and breadth of independently routable scoring units earns head emission.

### 11.2 Mapping a measured `client_id` to a head UID — the binding

A validator measures providers by **`client_id`** (the proof's hops, server-derived
from the unspoofable source IP, §8.1) — it never learns a provider's on-chain UID from
a trail. To steer the **head** it must resolve `client_id → UID`, and it does so by
reading the **dual-signed `client_id ⇄ hotkey` binding** (`WHITEPAPER.md` §11.4 and
`docs/spec/fleet-binding-v1.md`). The canonical payload is the ASCII domain
`urnetwork/fleet-binding/v1`, followed without padding by `chain_id:u64be`,
`netuid:u16be`, `coordinator:20`, `fleet_id:32`, `hotkey:32`, `client_id:16`,
`client_key:32`, `generation:u64be`, `valid_from_epoch:u64be`,
`valid_to_epoch:u64be`, and `commitment_hash:32`. The client Ed25519 key and hotkey
sr25519 key both sign `keccak256(payload)`; sr25519 uses the Substrate signing context.

The hotkey publishes the fleet-manifest hash in the **commitments pallet**. A finalized
indexer mirrors that exact commitment and finalized block/hash into the coordinator,
which checks both signatures at `0x402`/`0x403`, freshness, non-overlapping generation
and a live `(netuid,hotkey) → UID` at `0x804` before recording a future-effective member.
Before crediting any score to a UID, the validator independently rechecks the canonical
payload, commitment, active epoch interval and current UID. Any mismatch contributes
zero head weight; it is never guessed. For epoch 8 only, a binding signed from epoch 9
that landed in blocks 9,600,028 through 9,615,060 is active for epoch 8 from its block,
for the head census, trail hops, and the extender and capture the flag censuses alike.
Epoch 8's provider rows are the one exception: the releases that carry the window went
live later than planned, so a device bound only through the window keeps its epoch 8
pool share for the work measured before the validator release went live, and its
fleet's head score counts from then on. The settlement audit holds those rows' head
flags to the coordinator's own `bindingAt` answers, without the window
(`protocol.Epoch8LateBindingPoolCredit`, `mainnet/notices/2026-11-27-epoch-8-late-binding.md`).

The coordinator checks that the binding's client key signed it, not that the key is the
client's: any registered hotkey can bind any `client_id` under a key it holds, and a
key rotation leaves a fleet's binding on the old key. So a binding also counts only
when its `client_key` is the measured client's own key, as the operator's signed key
history states it at the decision boundary. A binding signed for any other key
contributes zero head weight and its provider is scored exactly as an unbound one. The
measurement row keeps the coordinator key beside that signed key, so the exclusion
replays from retained evidence, and the attempt goes on.

**Binding ⊥ quality.** The binding proves *ownership* only; the trail (§1–§7) proves
*quality*. They are kept strictly separate — identity says *whose* UID this is, the
measurement says *how good* it is — and composed, never merged. Invalid bindings never
enter coordinator state; a client can sign a future-effective revoke, and anyone can
clean up an expired, deregistered or UID-reused binding.

**Privacy.** Publishing `client_id → hotkey` (→ egress IP via §8.1) **does**
deanonymize the provider — exactly what §9 works to prevent for the general population.
So the binding is **opt-in self-deanonymization**, only for providers claiming a public
top-level slot; claiming the public UID *is* the consent. The long tail publishes no
hotkey, but it is not `client_id`-pseudonymous: the published ledger puts each paid
provider's `client_id` beside its payout coldkey, its trail hops carry its `client_id`,
`network_id` and keyed egress hash, and the operator holds the key behind that hash
(`WHITEPAPER.md` §11.4).

### 11.3 The two-channel weight vector

Each tempo the validator builds **one** `u16` weight vector over all miner UIDs, with
the two tiers combined and divided by the **governance head share θ** (`WHITEPAPER.md`
§8.5 — SN13-style weight reservation, started ≈ 0.3 and ramped):

```
# HEAD — top-level miners, split-adjusted routable-IP breadth (D27; no deposit, no quality)
for each top-level-miner UID u (fleet — bound, verified client_ids C_u, §11.2):
    head[u] = score(u)                     # §11.1; = 0 for the validator's own UID (self-mask)
normalize head so Σ head = θ

# TAIL — NO pools, implied-demand × quality (D25)
for each NO-pool UID n:
    audit  deposit_n == floor(bytes_n × rate_gib(tier_n) / GiB + users_n × rate_user(tier_n)), capped   # usage signed for the previous epoch; else pool[n] = 0
    implied_demand_n = (bytes_n × rate_gib(0) / GiB + users_n × rate_user(0)) × min(1, cap / owed_n)  # audited usage at the conviction-zero tier
    implied_demand_n = 1                                                                         # while the price in force is zero
    pool[n] = implied_demand_n × Q_n       # §11.1; = 0 if n is in this validator's controlled_no_ids (self-mask)
normalize pool so Σ pool = 1 − θ

w = head ⊕ pool                            # ONE vector over all miner UIDs
apply signed-policy max_weight_limit_u16   # v453 native getter remains 65535/no-cap; fail if infeasible
commit / reveal w                          # commit-reveal ON: the score / θ signal is subjective, anti-copy
```

From capture the flag's start epoch `E_c` (epoch 13 on SN25) a third channel joins these
two, and capture the flag's shares replace θ (§11.5).

Runtime v453 retains `MaxWeightsLimit` storage but its effective getter is
hard-coded to `65535`, so changing that storage does not impose a native cap.
Release 1.0 validators therefore load the cap from the exact signed policy,
apply it before serialization, persist it with the intent, and audit the
finalized applied vector using `max(value)/sum(values) ≤ cap/65535`. The testnet
bootstrap uses `32768`, the smallest feasible cap with two positive recipients; its
feasibility check counts one pool per healthy operator. The approved mainnet policy
also uses `32768`, which the treasury policy requires. On mainnet the check counts
the treasury's two reserve recipients, so the cap holds with one operator.
After half-up `u16` conversion, validators deterministically add the minimum
rounding units to lower, positive entries in UID order until the same exact
integer inequality holds; they never sign a rounded vector which exceeds it.
Until the runtime restores a native cap, this convention depends on the same
honest stake-majority as θ and the scoring rules and cannot constrain a
non-conforming validator by itself.

**Where the pool inputs come from (D25).** At every steering pass, at a hash-pinned finalized
block, the validator reads each NO's `epoch_deposit_n`, cumulative conviction and conviction
added this epoch from the **coordinator's counters**, which finalized `Deposit` and
`ConvictionAdded` events reproduce (`WHITEPAPER.md` §7.5); the counters enforce caps but compute
no weight. The tier comes from the conviction before the epoch. The validator reads the NO's
signed usage for the previous epoch (`total_usage_bytes`, `total_users`): the payout artifact for
a source epoch before the pool's switch epoch `E_s` (`WHITEPAPER.md` §5.2), and from `E_s` the
usage statement on the operator's public `/sn/evidence` routes (kind `epoch-usage-v1`, run
`<noId>-<epoch>`, signed by the artifact key). Only a signed entry in force switches a source epoch
from `E_s` to the statement; a deployment priced by its signed policy alone keeps the payout
artifact. For such an epoch the validator takes the latest root committed for it in its root window,
from the epoch's end block to `rootCommitWindowBlocks` after it under `policyAt` of that epoch; a
refused, deleted or later root does not change that choice. Of the
operator's statements for the epoch it uses the one whose provider chunks are those that root's
header lists, and its rows must match its `provider_rows` and sum to its `total_usage_bytes`.
`total_users` remains an operator attestation. An epoch whose committed header gives it an extender
component (from `E_x`, §11.6) has a version 2 statement instead, kind `epoch-usage-v2`
(`docs/spec/epoch-usage-v2.schema.json`), and the validator reads only that kind for it; every
other epoch is read exactly as before, under `epoch-usage-v1` only. The validator also reads the
component's census and share-row chunks, within the same per-root byte budget and retained for
replay like provider chunks, and they must pass the ledger's rules. It chooses the statement whose
provider, census and share-row chunks are the header's. Its `extender_pool_bytes` must be the
header's `Z`, its `extender_census` and `extender_chunks` the header's chunk lists in order, its
`eligible_extenders` and `extender_units` the census's `N` and `M`, and its
`extender_pool_weight_bytes` the share rows' sum, which must itself be `Z' = min(Z, W_k)` (`W_k` the
eligible provider rows' usage), or 0 with no eligible extender. Its `total_usage_bytes` is the
provider rows' usage plus all of `Z`, not only `Z'`, and that is what the deposit prices
(`WHITEPAPER.md` §8.6.4). `intra_platform_bytes` and `intra_network_bytes`, which sum to `Z`, and
`extender_pool_contracts` and `extender_pool_payers` are the operator's attestation. A measurement
artifact's audit names the kind it read in `usage_evidence`. The validator reads the two‑component
`rate(tier_n)` and the cap in force for this epoch from the **signed price sheet** at
`https://ur.xyz/price.yml`, or from the signed policy's tier→rate schedule while no signed entry is
in force (`WHITEPAPER.md` §7.1, §7.3). It reads the sheet at most every five minutes, waits at most
ten seconds for it, and never uses an unverified file. It keeps the last good sheet in its state
directory, replacing a stored copy that no longer verifies with the next verified one; a failed read
is logged, and with no sheet ever verified the signed policy's schedule applies. Each measurement
artifact carries the signed entry it priced with, so anyone can check its rates offline under the
deployment's pinned signer. If the coordinator's epoch cap is below the cap in force, or its
campaign cap below the larger of the signed policy's campaign cap and that epoch cap, the validator
stops, as it stops on other policy mismatches.

The deposit so far this epoch must equal that usage priced at the NO's own tier, or the pool has no
weight on that pass, and overpaying fails too. A missing commit, ledger object or statement leaves
the audit `artifact_pending` until the source epoch's root window closes and `artifact_unavailable`
after it, as does a root whose ledger objects pass the per-root byte budget (`--ledger_max_bytes`),
or a read cut short by the audit's time budget: one per audit for all its reads of the operator's
answers, three minutes and never more than half of what the pass has left. A header, chunk, history
or statement that fails its checks, or an object already held that exceeds its size bound, is
`artifact_invalid`, as is a census or share-row chunk that fails them, share rows that do not sum
to `Z'`, a statement whose extender pool differs from the committed component, or a statement
published under the other version's kind. Two statements that verify for the same chunks with
different totals or extender pools, or a history of more than eight, are `artifact_equivocation`. Each of these costs only that pool its
weight on that pass: nothing an operator controls can stop steering. From the start of each priced
epoch until the source epoch's usage is committed on chain, its totals are published and the deposit
has landed, the pool carries no weight. Under the cap safe harbor, settlement amendment version 5
(`mainnet/CAP-SAFE-HARBOR.md`), a deposit of exactly the cap in force is `cap_safe_harbor` while the
source epoch's root is not committed, inside its window or after it, weighted by the last verified
usage: the statement of the latest earlier epoch, at most eight back, whose root was committed in its
own window, read and retained like a source statement, under the source epoch's observation. Once the
root is committed the cap deposit stays compliant when the statement verifies, weighted by its usage.
The audit carries the signed entry it applied and names the epoch it read in `usage_source_epoch`. The weight prices the same usage at the conviction‑zero tier,
so below the per‑epoch cap a NO that staked into a lower tier posts less α for the same usage and earns the same
weight (the stake is a discount). A capped NO's demand is truncated to `cap × rate(0) / rate(tier_n)`
with one priced component, so at the cap a lower tier raises its weight. Under the zero‑price launch
mode (`zero_rate_action: equal_demand`, every rate 0), to which a signed entry of all zero rates
returns, no deposit is required or audited: each active NO's audit is recorded as `zero_price` /
`zero_price_no_deposit_required` with no usage read, every pool's implied demand is
exactly 1, and `Q_n` alone steers the tail; the head, θ and the cede rule are unchanged.

Because Yuma clips each validator to the κ-stake-weighted median, **θ, the rate schedule,
and the scoring rules are a validator-software convention a stake-majority must run in
common** — published governance parameters, not per-validator discretion (`WHITEPAPER.md`
§8.5, §10). Both shares go to **real recipients** (top miners; vault-owned pool UIDs),
so the June-2026 `(1 − miner_burned)` penalty does not apply — never reserve a share by
burning to an owner UID.

For this work the validator earns **native Yuma dividends** (∝ stake × vtrust — accurate,
consensus-aligned scoring; `WHITEPAPER.md` §9.2). The fee-funded effort bounty is out of
release-1.0 scope (§9.3); steering both tiers is one extra sub-vector, not a new reward.

### 11.4 Why a top miner cannot farm its own head weight

The head channel pays a fleet **directly** on its `score` — its count of distinct
routable egress-IP-hashes (§11.1). Four rules keep the count honest:

- **Only routable IPs count — server-assigned, seed excluded (§7.6).** A hash enters a
  fleet's `IPs(u)` only if a **verified trail hop egressed from it**, and a fleet cannot
  place itself on a trail: it cannot seed through itself (§4.1), and the hops it appears
  in are drawn **uniformly at random by the server** after the previous hop confirms
  (§5.1). So a fleet cannot manufacture routable IPs it does not actually serve.
- **Can't claim IPs it does not own (§11.2).** An egress-IP-hash is attributed to a
  fleet only through a `client_id` in its **dual-signed** binding — a fleet cannot claim
  another operator's `client_id` (hence its IP) without that client key.
- **Shared IPs are split (D27).** Two fleets presenting the same egress-IP-hash each get
  `1/claim(h)`, so spinning up overlapping exit IPs (or colluding fleets fronting one IP
  pool) **cannot** multiply credit — breadth of distinct routable score units is the
  only thing that moves the score.
- **Self-weight mask + independent baseline, provisional until §10.** A validator's
  head/tail vector zeroes its own UID and the NOs it lists in `controlled_no_ids`
  (§11.3); a config may not list every configured NO, which would leave no weight.
  With an independent validator majority (§1, §7.7) the κ-median tracks ground truth.
  The SN25 launch has neither safeguard: its one UR validator is run by UR, lists no
  NO and scores UR's own pool (owner decision, October 7). Head rewards remain
  **provisional** until the §10 structural defenses land; the `WHITEPAPER.md` §8.4
  score-dip protections (high `immunity_period`, the `score` EMA of §11.1, θ headroom)
  keep native deregistration churn from evicting a good top miner on one thin stretch.

### 11.5 Capture the flag: the third channel and its audit

From `E_c` each network operator `n` has a second vault2 pool, its **CTF pool**
`2^32 + n` (`CAPTURETHEFLAG.md`). The validator never probes it. Its one decision
is whether to weight it, and as an auditor it approves its roots after recomputing
them.

**The split.** From `E_c` the providers' row splits three ways (`CAPTURETHEFLAG.md`
§2.1). The shares replace θ:

```
# CTF — each NO's CTF pool takes its own pool's weight (§2.2)
for each NO n whose CTF pool resolves:
    ctf[n] = pool[n]                       # masked with n's pool UID; 0 when the audit zero-weighted pool[n]

# the cede rules, in order
1. a non-empty CTF channel takes exactly s_ctf = 1/10
2. pool and head share the rest 4 : 5 (s_pool = 4/10, s_head = 5/10), or all of the row when
   CTF is empty; an empty one cedes to the other, so with no head fleet the pools take 9/10
3. CTF is empty with ctf: off, with no CTF pool resolved, or with no pool weight; its share joins 2
4. with no pool or head weight there is no provider row (the treasury's row is reserve-only)
```

On mainnet's treasury row, where the providers' row is 1/10 and each of the two
`ur-reserve` recipients 9/20, that is pool 4/100, CTF 1/100, head 5/100 and 9/20 each,
u16 `[5825, 1456, 7282, 65535, 65535]`, while fleets are weighted, as they are in
December 2026. Without a weighted fleet it is pool 9/100, CTF 1/100 and 9/20 each,
`[13107, 1456, 65535, 65535]`. Every entry stays under the 32768 cap. Before `E_c` the
row is θ's, `[10194, 4369, 65535, 65535]`, and `[14563, 65535, 65535]` without a
weighted fleet. `weights_version_key` does not change: support is each validator's
choice, and Yuma clips a dissenting row by about 1/100.

**`E_c` and the shares** come from the signed settlement amendment entry v2 in force
for each operator and decision epoch (`CAPTURETHEFLAG.md` §2.4), read like the price
sheet:

- from `https://ur.xyz/amendments.yml`, verified against the price sheet's pinned key,
  at most every five minutes and for at most ten seconds;
- the last verified file is kept in `<state_dir>/amendments/amendments.yml` and stays in
  force through an outage; a file that drops or changes an entry is refused;
- with no file ever verified, what is in force is unknown, and the pass steers by θ;
- `amendment_fallback` in the configuration holds configured lines in the exact line
  grammar. They stand in only where no signed entry of their kind is in force for their
  operator, never for an unknown file (`WHITEPAPER.md` §8.6.7). Remove one once a signed
  entry covers its epochs: on a production configuration that is a re-signed successor,
  and each earlier decision replays under the configuration it was made with.

**The setting.** `ctf: support | off` in the release configuration. The sample
configuration sets `support`, and an absent setting is `support`, so a signed
configuration need not change to support capture the flag. `off` treats the CTF channel
as empty (rule 3), keeps the 4 : 5 split from `E_c`, and audits no CTF pool. Neither key
changes the hash of a configuration without it. Replay finds a decision's setting and
configured lines in its configuration, as it finds `controlled_no_ids` there. So on a
configuration whose retained history replays under the running document (schema 1),
both are fixed for that history, as `controlled_no_ids` is: changing either refuses the
replay of decisions made with capture the flag.

**Resolving a CTF pool,** as the provider pool's v2 destination is resolved (§13 of
`VERSION2-FINAL.md`): vault2's `pools(2^32 + n)` at the finalized head decides, and
`STSettlement2.ctfSettlementAt(n, epoch)` at the decision's block must name exactly
that pool (vault, hotkey and first epoch), or the pass stops. A CTF pool that vault2
does not hold, that starts after the epoch, or whose hotkey holds no UID (pruned) leaves
that operator's CTF channel empty. `ctfSettlementAt` is never asked before vault2 holds
the pool, so a contract without the upgrade is never called.

**The decision record.** A v2 measurement artifact from `E_c` carries
`capture_the_flag`: the entries in force (each line with its signature, or none for a
configured line), the setting, and the CTF pools it weighted. Live steering reads the
CTF contracts only for a decision with an entry in force under `ctf: support`. Replay
authenticates the signed entries, finds the setting and every unsigned line in the
decision's own configuration, resolves the CTF pools again at the decision's block, and
must reach the same row; the treasury row checks each CTF pool's UID and hotkey against
the native census as it checks a provider pool's. An artifact without it was steered by
θ and keeps its bytes. The legacy v1 transcript refuses capture the flag.

**The CTF audit** (`CAPTURETHEFLAG.md` §8). The settlement v2 audit audits each
operator's CTF pool beside its provider pool, with the same custody, objects, head
bindings, decisions and auditor key, and runs `ctf.Verify` in place of `ledger.Verify`.
At its pinned finalized block it reads:

- the entry in force at the pending root's epoch, which names the carry contract; every
  entry in force at a covered epoch must name the same one. The carry contract must
  serve vault2's pool `2^32 + n`, and gives its coldkey and `recycledFor(k)`;
- each covered epoch's `ctfCensus(n, k)` and, for a committed census, the EVM timestamp
  of its block and the quicknet pulse of its draw round from `--drand_url` (default
  `https://api.drand.sh`). The relay is trusted for nothing: the pulse must verify
  against quicknet's key. Every committed census is drawn as committed, an epoch
  before `E_c`'s too.

It approves only a root whose census, draw, slot amounts, pots, pending awards and
accounts reproduce exactly, and challenges, demands or refuses as for the provider
pool (`VERSION2-FINAL.md` §9.3), as UR's watcher and `snclaim v2 check` do. A pulse that no
relay serves or that does not verify, or no entry in force, decides nothing and is
tried again. The draw leaves out the census's head-bound candidates, as the operator's
must, so no winner holds a fleet binding. A census that lists one breaks P5: the audit
reports it (`ledger_audit_ctf_census_bound`) but judges the root as built, since a
committed census cannot be rebuilt and refusing it would refuse every later root of the
pool. The watcher, `snclaim v2 check`, reads the same bindings from an archive RPC and
reaches the same draw: it approves such a root and names the client it left out. Through
an outage of the published amendments the audit keeps the last verified file, as steering
does; a later entry it misses can only name another carry contract, which the root's
header then fails.

### 11.6 The extender pool: `E_x`, the ledger audit and `--amendments-fallback`

From `E_x`, the first epoch of the extender pool amendment (`WHITEPAPER.md` §8.6, epoch 9 on
SN25), a covered epoch's root carries an extender component, and its header names the schema
`urnetwork-payout-ledger-v3`: `Z`, the census chunks, the relay-row chunks and the share-row chunks of
the split of `Z' = min(Z, W_k)` over the census's eligible extenders, which are allocated with the
provider rows (`VERSION2-FINAL.md` §6.5). A root that covers no such epoch keeps the v2 header byte
for byte.

**`E_x`** comes from the signed settlement amendment entry v1 in force for each operator, read from
`https://ur.xyz/amendments.yml` by the settlement v2 audit:

- every entry verified against the price sheet's pinned key, at most every ten minutes;
- the last verified file is kept in `<state_dir>/settlement-v2-amendments/amendments.yml` and
  stays in force through an outage; a file that drops or changes an entry, or adds one before an
  entry it holds, is refused;
- that copy is the audit's own. Capture the flag's steering keeps its verified copy of the same
  file in `<state_dir>/amendments/amendments.yml` (§11.5), and each reads and writes only its own,
  so neither can walk the other back;
- with no file ever verified, what is in force is unknown: the audit decides nothing and retries,
  and no configured line stands in for the file.

**The ledger audit** (`ledger.Verify` check 11, `WHITEPAPER.md` §8.6.4) refuses a root unless
exactly its covered epochs from `E_x` that are not declared unrecoverable carry a component, each
census is well formed (chunk hashes, sorted and unique rows, flags that agree with each other, one
counted record per provider client) with head-bound flags that agree with the chain's bindings at
both boundaries, each list of relay rows is well formed (chunk hashes, sorted and unique client ids
with positive relay bytes, each of a census client), and the share rows are exactly the split of
`Z'`: half, `Z_r = floor(Z'/2)`, over the eligible extenders in proportion to their relay bytes, the
leftover bytes to the largest remainders, when any of them relayed, and the rest by unit, over the
units by unit hash, then over each unit's eligible extenders by client id, the remainder bytes to
the lowest (owner, 2026-11-16). An epoch's component, once found valid, is a fixed input like its
provider rows. The census and the relay rows themselves, which extenders are active, gated or
declared, what each relayed, and their wallets, are the operator's attestation; the validator
recomputes the arithmetic only. `snclaim v2 check` runs the same check
on each component as declared, without the amendments file.

**`--amendments-fallback=<path>`** is the fallback the owner chose for an entry whose signing cannot
happen before its first epoch starts (`WHITEPAPER.md` §8.6.7). It is a run flag of `validator run`,
not part of the signed release configuration, so adding or removing it changes no configuration
hash and needs no re-signed successor:

- the file holds configured amendment lines, one per line, each exactly as the line grammar writes
  it, for example
  `UR settlement amendment v1: chain 964, sn 25, no 1, from epoch 9, intra-platform and intra-network extenders, units egress prefix, free and paid, zeta 1, half by unit half by relay bytes`.
  Blank lines and lines starting with `#` are passed over; any other line that is not a valid line
  for the deployment stops `validator run` at startup;
- a configured line stands in only for a kind and operator with no signed entry in force at an
  epoch, never for an unknown file;
- every reader must configure the same lines: the network operator's server in its st.yml
  `amendments:` block and every validator through this flag. A reader without them builds or audits
  those epochs without the component, so the roots of a mismatched pair are refused;
- remove the line from every reader once a signed entry covers its epochs. Left in place it still
  stands in for every epoch before a later signed start, so postponing a start means removing it
  everywhere;
- capture the flag's configured lines are `amendment_fallback` in the release configuration
  (§11.5), not this flag.

Without the flag no line is configured, which is the normal case once the entry is signed.

---

## 12. Running against the operator list

The operator list (`operators.yml`, published at `https://ur.xyz/operators.yml`; canonical
copy `sn/operators.yml`) names each network operator's domain, API URL and Connect URL. It
says where operators serve, never who is weighted or paid. The contract is
`docs/OPERATOR-DISCOVERY.md` §4.

**Choose measurement explicitly.** `validator run --measurement-only` runs the
existing single-operator measurement path. Its API, Connect, concurrency, trail,
state and legacy-key-adoption options are unchanged; add `--measurement-only`
to earlier single-operator flag-mode commands. It cannot write weights. The
existing `--all-operators` form below selects operator-list measurement.

**Flag mode: measure every listed operator.** This mode never steers.

```
validator run --all-operators [--operators-url=<url>] [--operators-refresh=<duration>]
    [--auto-register --hotkey_seed_file=<path>] [--state_dir=<path>] ...
```

- The list is cached at `<state_dir>/operators.yml` and refreshed every
  `--operators-refresh`, a Go duration of at least `1m` (default `1h`). The last good copy
  stays in use while the list can't be fetched.
- Each listed operator gets the existing measurement runner on its own URLs. Its state lives
  in `<state_dir>/operators/<domain>/`: the network JWT `jwt`, the measurement key
  `.validator.key`, and the client JWT `.validator.jwt`. The single-operator
  `<state_dir>/.validator.key` and `~/.urnetwork/jwt` are not used.
- List changes:
  - a newly listed operator starts;
  - a delisted one stops, and its state is kept;
  - an operator whose URLs change restarts.
- A failed runner restarts after 30 s, doubling to 10 min. One operator never stops another.
- **Credentials without `--auto-register`.** An operator with no JWT logs
  `operator <domain> is awaiting auth: validator auth --operator=<domain>` and is rechecked
  every 5 minutes.
- **Credentials with `--auto-register`.** The hotkey signs in through the operator's existing
  wallet sign-in and writes the JWT. The pristine operator directory's measurement identity
  is then provisioned (`validator/MEASUREMENT-CLIENT-AUTH.md`). The seed file must already
  exist; it is never created.
- Without `--auto-register`, a directory with no measurement identity is refused and retried,
  and the log names the flags that provision it.
- With `--operators-refresh`, the list report below is also written, to
  `<state_dir>/operators-report.json`. In flag mode no operator is pinned.

**Authenticating one operator.**

```
validator auth --operator=<domain> [--operators-url=<url>] [--state_dir=<path>]
    ([<auth_code>] | --user_auth=<user_auth> [--password=<password>] | --hotkey_seed_file=<path>) [-f]
```

This resolves the operator from the list (cached at `<state_dir>/operators.yml`) and writes
`<state_dir>/operators/<domain>/jwt`. `--hotkey_seed_file` signs in with the hotkey instead of
an auth code or password. Without `--operator`, `validator auth` writes `~/.urnetwork/jwt` for
`--api_url` as before.

**Production mode: weights only from the signed config.**

```
validator run [--config=<path> | --home=<path>] ... [--operators-refresh=<duration> [--operators-url=<url>] [--observe-unpinned-operators]]
```

- Without `--config`, `run` uses the home that `validator setup` made, by default
  `~/.urnetwork/sn25-validator` (`validator/README.md`). The home supplies the
  rendered configuration, the storage declaration and the progress file. It
  keeps verified startup progress and a 60-minute steering budget. Each yields
  to its flag. A home without a rendered configuration is a clear error naming
  the missing setup step. There is no embedded configuration document.
- An explicit `--config` names the complete document. A missing, empty or
  invalid explicit file never falls back to a home. `--config` and `--home`
  exclude each other, and measurement flags cannot be combined with either.
- The bundled `mainnet-profile.json` holds only public terms: the deployment,
  policy, runtime anchor and operator endpoints. `validator setup` and
  `validator configure` combine it with the validator's own hotkey, keys, paths
  and signed approval. Production still needs the activation evidence and
  durable-volume declaration that setup's later steps produce. Settlement-v2
  adoption still follows `VERSION2-LAUNCH.md` step 10 and passes the adopted,
  re-signed config explicitly. `init`, `register`, `activate` and the other
  commands keep their explicit config requirements.
- The list is used only with `--operators-refresh`. It is cached at
  `<config.state_dir>/operators.yml`. It never changes the signed config's operators,
  weights, evidence or protocol state; the release runs exactly as without it.
- **Drift report.** It is logged at startup and at each list change, and written to
  `<config.state_dir>/operators-report.json`. It covers:
  - each pinned operator, matched to the list by normalized `api_url`, as listed or delisted,
    with any `connect_url` mismatch;
  - each listed operator the config does not pin.

  The file has schema `urnetwork-validator-operator-list-report-v1` and mode 0600. It holds
  at most 16 entries per section, plus an omitted count. It is operational output; nothing
  reads it back.
- **`--observe-unpinned-operators`** also runs the flag-mode runner for each listed operator
  the config does not pin, for observation only, under
  `<config.state_dir>/observed-operators/<domain>/`. It signs in and provisions with the
  config's `hotkey_seed_file`. Its results never reach weights, evidence or production state.
- **A rejected network sign-in.** When an operator rejects the network JWT a registration
  carries (401: the sign-in expired, its credentials were rotated, or the network is gone),
  the production operator latches with `code=network_sign_in_rejected` instead of
  `authentication_recovery_required`, and native observation continues. Sign in again, write
  the fresh network JWT to that operator's `network_jwt_file`, and restart. The measurement
  runner reports `the network sign-in at <path> was rejected or has expired; run
  `validator auth` to sign in again`, naming `validator auth --operator=<domain>` under
  `--all-operators`. The validator never renews its own network JWTs. `validator auth` and
  the hotkey sign-in write a network JWT under its registration owner lock, the lock a
  miner's renewal and a measurement registration hold; a held lock is waited for up to
  45 s, then reported as "a running miner or validator is using <path>".
- Pinned operators keep their configured `network_jwt_file`. A missing one is reported as
  before and never created.

---

## Appendix A — Canonical signed-message encoding

All signatures are over these exact byte strings (not JSON). All integers
big-endian. Fixed widths: `Id`/`client_id` = 16 B, Ed25519 pubkey = 32 B, signature
= 64 B, `server_nonce` = 32 B, `time_ms` = `uint64`. The global context
`CTX = "urnetwork/verify/v1"` is the 19 ASCII bytes, written verbatim. Variable hop
lists are prefixed by a 1-byte count (`= depth`, ≤ `MMax`).

### A.1 SEED (`msg_type = 0x01`, signed by `vsk`)
```
CTX(19) ‖ 0x01 ‖ vpk(32) ‖ client_nonce(32) ‖ M(1)
```
`seed_sig = ed25519.Sign(vsk, that)`. Server verifies with `vpk`.

### A.2 EXTEND (`msg_type = 0x02`, signed by `vsk`, at depth `k`)
```
CTX(19) ‖ 0x02 ‖ trail_id(16) ‖ server_nonce(32) ‖ vpk(32) ‖ M(1)
        ‖ k(1) ‖ client_id_1(16) ‖ … ‖ client_id_k(16)
```
where `client_id_1..k` are the confirmed hops `1..k−1` **plus** the pending hop the
validator is claiming at position `k`. **No times.** `extend_sig = ed25519.Sign(vsk,…)`.
The depth-`M` EXTEND is the validator's signature (the `verifier_sig` field) in the
published proof (§3.3).

### A.3 ASSIGN (`msg_type = 0x03`, signed by `server_sk`)
```
CTX(19) ‖ 0x03 ‖ server_key_id(1) ‖ trail_id(16) ‖ server_nonce(32) ‖ vpk(32)
        ‖ M(1) ‖ depth(1) ‖ client_id_1(16) ‖ … ‖ client_id_depth(16)
```
where the last `client_id` is the newly assigned (pending) next hop. Returned with
each non-final response so the validator (and later auditors) hold the server's
commitment to the path.

### A.4 FINAL (`msg_type = 0x04`, signed by `server_sk`, at depth `M`)
```
CTX(19) ‖ 0x04 ‖ server_key_id(1) ‖ trail_id(16) ‖ server_nonce(32) ‖ vpk(32)
        ‖ M(1) ‖ (client_id_1(16) ‖ time_ms_1(8)) ‖ … ‖ (client_id_M(16) ‖ time_ms_M(8))
```
**Includes** server-stamped times. `final_sig = ed25519.Sign(server_sk, that)`;
verified with the published server public key for `server_key_id`.

---

## Appendix B — Implementation checklist

**Reuse (exists today):**
- `server.Id`, `server.NewId()`, `server.ParseId()` — ids (`id.go`).
- `server.NowUtc()` — server-authoritative time (`util.go:53`).
- `model.GetClientPublicKey(ctx, clientId)` — validator Ed25519 path key (`network_client_key_model.go:24`).
- `model.GetProvideModes(ctx, clientId)` — provider eligibility (`network_client_model.go:920`).
- `server.Db` / `server.Tx` / `server.Redis` — storage (`db.go`, `redis.go`).
- `router.NewRoute("POST", "/verify", handlers.Verify)` + `handler(w, r)` (`api/api.go`, `auth_handlers.go:22`).
- Source-IP extraction order from `session/client_session.go:41`.
- Redis `INCR`+`EXPIRE` rate-limit pattern (`connect/transport_rate_limit.go:124`); `{…}` hash-tag rule.

**New work:**
- `egress_ipv4 → client_id` reverse index (§8.1), kept in sync with `proxy_client`.
- Server Ed25519 verify keypair + `server_key_id` rotation + published public keys (§3.5).
- Trail state in Redis under `{vtr_<trail_id>}` (§6.1); per-provider stats under `{vstat_<clientId>}`.
- Eligibility token buckets `{velig_<clientId>}` (§5.3).
- `verify_trail` Postgres table + proof persistence (§6.2).
- `/verify` handler implementing SEED / EXTEND / finalize, poisoning, idempotency,
  and the four signatures (Appendix A).
- Reaper that sweeps expired `active` trails into failure stats (§4.4, §6.1).
- Stats job: Wilson intervals, latency percentiles, per-transition attribution,
  `a_min` gating (§7).
- **Steering (validator-client, §11):** EMA per-provider quality; read & verify the
  `client_id ⇄ hotkey` binding (`WHITEPAPER.md` §11.4); build the head/tail weight
  vector split by θ; commit-reveal `set_weights`. (The trail/measurement server above
  is run by the NO; the steering loop is the validator's own Bittensor software,
  `WHITEPAPER.md` §16.)
