# Attempt reads sign in: the validator side

Design note, 2026-12-12. Branch `privacy/attempt-reader-sign-in-1212`, a
validator release; nothing here goes to sn main before that release.

Owner decision 51 (2026-12-12, "Sign-in, 30-day delete") puts the reads of the
attempt objects (`GET` and `HEAD /sn/attempt-artifact`) behind an st.yml
switch. Once the reads close, the api answers two readers only: its
operator's monitor, which sends `X-UR-Operator-Secret`, and admitted
validators, which send their bearer with `X-UR-Validator-Class`. Everyone else
gets 401. Owner decision 55 (2026-12-12, "Fix validators, 63-day delete") sets
the order:

1. the validators' release;
2. closing the reads;
3. the deletion.

The deletion removes objects 72 days after upload: the 63-day claim window,
plus the 48-hour finalize offset and the 7-day epoch itself. The server side
is on server main, with its runbook in `docs/operations/sn-attempt-artifacts.md`.

The branch already has:

- 8313f479: a runtime's attempt reads and heads carry the bearer and class
  token, or are not sent.
- 8696c16d: the retention. Epochs 8 or more before the newest retained
  terminal are past it, so a restart admits them from local bytes, and
  re-publication and consent recovery skip them.

This note covers what is left:

- the startup replay's sign-in (§1);
- the other readers (§2);
- bounding `admit-committed` (§3).

## 1. The startup replay signs in

### Today

The release starts in fixed stages:

1. EVM identity;
2. native identity;
3. activation history;
4. server-key history;
5. disk and intent history;
6. native retained owner.

Stage 5 replays every retained ordinary cut and terminal at every configured
origin (`release_startup_history_v2.go`). The api identities come later:
`startReleaseOperator` installs them, one per operator, after stage 5. In
production, the runtime's session signs in only once the workers start
(`newProductionReleaseOperator`, `owner.run`). So the replay's reads carry no
credential. Once the reads close, every restart would stop at 401.

### Change

A new stage, **API sign-in**, runs between "server-key history" and "disk and
intent history", so the release has 7 stages. It signs in each operator whose
api is a replica origin: the first configured operator, or the first two. The
replay reads no other operator. It signs them in at once, as their runtimes
do. For each one, the stage:

1. Opens the operator's api session, as its runtime does.
2. Signs in with the operator's own files, as the runtime would:
   - in production, `clientauth.LoadOrRegisterClientJwt`, with the runtime's
     scope and description;
   - elsewhere, `LoadOrCreateClientJwt`.

   Registration is the same durable operation either way, so it runs once.
3. Builds the operator's attempt upload source from its activation input.
   `newReleaseAttemptUploadSourceV2` needs only the config and the
   activation, not the disk state. The stage then installs the operator's api
   identity for its origin.
4. Mints the first class token, and waits for the answer.

When every origin operator holds a bearer and a class token, the replay's
reads and heads carry both.

| Sign-in outcome | Production | Elsewhere |
|---|---|---|
| A bearer and a class token | The replay reads that origin with both. | Same. |
| The class mint answers 404: this api has no validator class, so its reads are still open | The replay reads that origin without the class, as today. | Same. |
| The sign-in doesn't complete: registration or refresh unavailable or timed out, missing or rejected sign-in, revoked client, refused registration, or no class token | See the question below. | The startup fails, as `startReleaseOperator` does today. |
| A local custody error | The startup fails, as today. | Same. |

An identity serves only while its session is signed in:

- The startup identities serve every read the startup makes, through "native
  retained owner", whose steerer re-verifies the retained signed intent at the
  origins.
- A runtime's own identity replaces the startup's once that runtime's session
  is admitted. Outside production that happens when the workers start; in
  production, when `owner.run` admits the session.
- The startup's is always removed first, because a host with two installed
  identities gets neither.
- A session that is never admitted installs no identity, and its api is read
  as before, without credentials.

The session itself passes to that operator's runtime. The runtime adopts the
strategy and the api. The startup's result is its first sign-in, so it makes no
second refresh. Production's `owner.run` handles that result as it handles its
own today: a wait polls, and an API-local failure latches the operator. So a
restart still signs in each operator once.

Two transport rules change:

- **A missing credential is retryable.** `errValidatorAPICredentialMissing`,
  a required read with no class token or bearer, becomes a retryable
  transient read error, so a production stage or a runtime read retries it
  instead of failing hard.
- **A 404 from the mint means no validator class.** The api has no validator
  class, so its required reads go as they are. The next mint, after the usual
  backoff, can still find the class. Operator servers have served the mint
  since 2026-11-24. An older server, or a test fixture without the mint, keeps
  its reads open.

### Question: a sign-in that doesn't complete

Today, production keeps native liabilities apart from the api session:
"Production owns local evidence and native liabilities independently of an
operator's live API session. Only the authenticated session enables new work"
(`production_operator_authentication.go`).

An operator whose refresh times out keeps polling; one whose sign-in is
rejected or revoked is latched. Either way the validator still starts and
follows its signed native intents to their outcome. Two tests pin this:

- `TestProductionAuthenticationRunReleaseRefreshTimeoutKeepsObservation`;
- `TestProductionAuthenticationRunReleaseInvalidApiKeepsObservation`.

Once the reads close, the startup replay can't read the origin of an operator
that isn't signed in.

- **(A) Wait.** The stage retries every `poll_seconds`, reporting
  `startup_api_sign_in_unavailable`, until the sign-in completes. Until then
  the validator stays before "native retained owner", so a signed weight
  intent goes unobserved. No new work could run either way.
- **(B) Replay locally (recommended, built).** The stage passes without that
  operator's credentials:
  - The replay admits every retained unit from the validator's own local
    bytes, as it already does for epochs past the retention and for a
    retained provisional startup.
  - The steerer admits the retained intents the same way. It checks their
    artifact and envelope hashes, source commitment and prepared hotkey, and
    replays nothing at the origins. It remembers none of them as completely
    verified, and the head EMA restore reads them the same way.
  - The startup reports `startup_replay_local`.
  - The sign-in's outcome passes to the runtime as its first attempt. The
    runtime polls or latches exactly as today, and keeps retrying until a
    credential exists.

  Only the restart's check that the origins still serve their public copies is
  skipped, until a restart that signs in.

**Recommendation: (B).** It keeps the startup independent of the api session,
which today's design and the two tests above pin. The local admission it
relies on already ships for older epochs. (A) is a small change from (B): the
stage would return a retryable error instead of passing.

**Decided: (B).** Owner decision 57 (2026-12-12): "Replay locally, continue
(Recommended)". The built option stands.

### Tests

- Fixtures that don't serve `POST /sn/validator-class` get 404, so their
  reads stay open as today. They keep passing unchanged, including those that
  require reads with no `Authorization`.
- With the session handover, the refresh and registration counts stay the
  same.
- The startup progress has 7 stages; "disk and intent history" becomes
  stage 6.
- The production authentication tests keep their meaning under (B):
  - a timed-out refresh still reaches native observation;
  - an invalid or rejected sign-in still latches only its operator.

  The origins are signed in at once, because one test holds both refreshes
  open together.
- New tests check that:
  - a signed-in identity's required reads carry the bearer and class token;
  - a 404 from the mint leaves the reads open;
  - a missing credential is retryable;
  - the runtime adopts the session, and its first sign-in is the startup's.

## 2. The other readers

These must sign in, or send the operator secret, before the reads close
(runbook step 2):

- **Operator runtimes.** Done in 8313f479. In production, between the end of
  startup and `owner.run`'s sign-in, a required read fails retryably. With the
  handover, that gap is the time to the workers' start.
- **The startup replay.** §1.
- **Managed consent recovery** (`release_evidence_consent_recovery_managed_v2.go`).
  Built on this branch. Its core replay reads within the retention, so it now
  signs in before that replay:
  - it refreshes the existing normal client, never creating one;
  - it installs the validator's api identity;
  - it waits for the class mint.

  It used to refresh lazily, on its first metadata write. A held class token,
  or an api with no validator class, lets the replay read. Anything else stops
  the recovery with that error.
- **`admit-committed`.** It opens no signing key, by design, so it can't mint a
  class token. Built on this branch; see §3.
- **The sn mainnet monitor's economic conservation.** It reads provider
  originals through `validator.NewProviderAttemptAuthoritySource`
  (`mainnet/economic_conservation_provider_originals.go`). Built on branch
  `privacy/monitor-attempt-secret-1212`, for sn main before step 2, which this
  branch is stacked on:
  - `ProviderAttemptAuthoritySource.WithOperatorSecret` sends the secret with
    the attempt reads of the configured origins only;
  - the monitor's policy names `attempt_operator_secret`, a private file as
    `wallet_operator_secret` does, and `attempt_operator_origins`.

The runbook's step 2 check, zero anonymous reads served over 7 days, catches
any reader this list misses.

## 3. Bounding `admit-committed`

### Today

`sn-mainnet activate-validators admit-committed`
(`validator/production_bootstrap_committed.go`) is the operator's read-only
activation gate for its own validator roles. It is independent by design: "No
journal header, imported ready projection or service self-report can supply
that verdict" (`mainnet/VALIDATOR-HEALTH.md`).

Each run:

- captures the record and proof streams of every committed cut, at both
  origins, from the activation on;
- replays them in fresh scratch: the signed record chain from sequence 1, the
  lifetime trail index, generations, cuts, terminals and EMA;
- pins the result as a checkpoint (`ProductionBootstrapCommittedObservation`),
  which must extend the previous one.

Its capture is capped at 64 MiB and 8192 objects. It reads with no credential.

Once the deletion is on, a cut's objects are gone 72 days after upload, so a
role older than that can't be replayed from its activation. Once the reads
close, the reads get 401.

### Question: what the gate checks past the retention

A checkpoint alone can't carry the replay across the edge. To continue from a
checkpoint, the replay needs the lifetime state at that point:

- the record chain's anchor;
- the trail index, including the trails still pending there.

A trail's terminal record must match its pending records. A trail that started
before the edge and ends after it needs records the deletion removes.

- **(1) Keep copies.**
  - Each run keeps its captured copies, at most 64 MiB under the gate's
    existing cap, in the activation journal's host custody. They are
    content-addressed and checked against the signed cut references.
  - The next run replays from the activation, as today, and reads at the
    origins only the cuts it hasn't kept.
  - It keeps the full independent check, but must run at least every 8
    epochs from the activation.
  - A role already past the window when the deletion starts can't pass
    without kept copies.
- **(2) Start at the validator's own edge.**
  - The replay starts at the role's newest signed terminal past the retention,
    from the local closures the gate already reads, with that terminal's
    post-fold EMA.
  - A trail pending across the edge is admitted on its own signed records.
  - Every role can pass, within the 64 MiB cap.
  - History before the edge then rests on the validator's own signatures, as a
    restart's does since 8696c16d. That gives up the gate's independent check
    there, and the pending-trail join across the edge.
- **(3) Young roles only (recommended).** The gate keeps its full independent
  check, and refuses, with a clear error, a role whose activation is past the
  retention. Rotations still pass, because a new home starts with an empty
  history. Re-admitting an existing role through this gate does not.

**Recommendation: (3).** The gate exists to admit roles before they start.
Its 64 MiB and 8192-object cap already confines it to young histories. Both
other options cost new custody or weaker checks, for roles the cap mostly
excludes anyway.

Choose (1) if old roles must keep passing with the full check, and the gate
can run every 8 epochs. Choose (2) if they must pass in any case, for example
for the planned in-place configuration renewal.

**Decided: (3).** Owner decision 58 (2026-12-12): "Young roles only
(Recommended)". The gate keeps the full replay. It refuses a role whose
activation is past the 8-epoch window, before reading any origin:
`ErrProductionBootstrapCommittedPastRetention`, which names the operator, its
activation epoch and the current epoch, and points to a new home. Rotations
still pass.

### Credentials (any option)

The gate opens no signing key, so it sends the operator secret (decision 58).
It is the operator's own tool, on the operator's own hosts.

Built: `sn-mainnet activate-validators admit-committed --operator-secret
<file>` reads the secret from a file of the gate's own user (root): a regular
file with one link and mode 0600 or narrower, holding one line. The capture
sends it only with the attempt reads of the configured operator origins
(`ReleaseEvidenceV2CaptureOptions.OperatorSecret`). Without the flag the gate
reads as before, which works until the reads close.

That secret also opens the proof indexes' originals, so the file must be
readable only by the gate's user. Granting it narrower scope would need a
second, reads-only secret on the server.
