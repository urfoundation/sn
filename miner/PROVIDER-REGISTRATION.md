# Durable provider client registration

`provider provide` and `provider auth-provide` retain an immutable versioned
client operation before sending it to `/network/register-client-v1`. If the
server commits and its reply is lost, restart replays the original request and
server identity. It cannot fall back to `/network/auth-client`, rotate a key or
invent a validator identity to get past an error.

This is local provider client custody. It does not prove miner admission,
processed client-key registration, validator membership, native finality,
contract authority, account funding or an actual fee. API authentication still
comes from the configured server and its network principal.

## Operator decisions

- A signed-in device that never sent a registration registers by itself on a
  bare `provide` (owner 2026-12-10, "Let the miner self-register"). The
  2026.3.23 miner kept only the network sign-in token and made a new client on
  every start, and its installs run `urnetwork provide` with no flag. So a
  state directory that holds the sign-in token (`jwt`, naming a network
  principal and no client) and no provider file but `.provider.key`, its
  `.provider.key.identity` and the owner lock creates its key and registers
  every slot, as `--allow-client-registration` would
  (`clientauth.ProviderClientKeyOptions.SelfRegister`). A first start stopped
  after it published the key and before any request finishes the same way.
  Everything else keeps the rules below: no sign-in, a sign-in that names a
  client, any client history (a credential, request, first-send anchor,
  existing-client marker, rejection, slot lock, certificate or unknown
  `.provider` file) without its key, a key that differs from its marker, and
  unsafe custody. Capture launches and `--adopt-legacy-provider-key` never
  self-register. `provider start` in a terminal still asks first; outside one
  (the service `provider service install` makes) it starts and the device
  registers by itself.
- A new installation that isn't signed in, or a new proxy member of a device
  that has registered, requires `--allow-client-registration`. New key
  creation also requires no retained provider history. This flag never clears
  an operation, first-send anchor, existing-client marker, rejection or
  key-identity mismatch.
- A signed-out provider starts again after a new sign-in, as a new provider.
  Every slot of its identity is blocked (below), and no start, flag or renewal
  clears that. `provider login` with an auth code, or with a password typed in
  a terminal, moves the blocked identity into `provider-signed-out-<utc time>` in the state
  directory, prints where, and deletes nothing
  (`clientauth.SetAsideSignedOutProvider`); the next start registers the device
  as one that never registered. The new provider has a new key and client id:
  its record starts again, and a device's own payout address and an onchain
  binding stay with the old id. An operator with their own hotkey binds the new
  one; for a spot claimed in the app the server chooses the devices. Nothing
  moves while a slot still has its credential, a provider runs, a `.provider`
  file is unknown, or the directory holds a measurement role. `auth-provide`, a
  hotkey sign-in, a password on the command line and a password without a
  terminal move nothing. Until then a start reports `signed_out`, and `provider
  start` in a terminal stops and names the sign-in. A capture launch keeps needing its original
  identity and never registers by itself.
- An ordinary restart with retained key/marker and operation or credential
  needs no creation flag. A persisted request can resume without the flag even
  if it has not received its first reply.
- An older installation with an unmarked `.provider.key` and legacy client
  JWTs requires the separate `--adopt-legacy-provider-key` first-upgrade
  assertion. The operator must have recovered and identified the original seed.
  JWT claims cannot establish its historical link to that key. This option is
  mutually exclusive with new-client permission, grants no new allocation, and
  first-upgrade adoption permits only existing-client refresh. Publishing a
  missing marker accepts only legacy JWT names and legacy certificate/extender
  side files. In that missing-marker case, any retained versioned operation,
  lock, first-send/existing marker, rejection or unknown provider history makes
  this a recovery case instead of an automatic upgrade.
- Missing or unsafe key material, a key/marker mismatch, or a missing key marker
  with retained versioned history requires custody recovery. Neither flag
  repairs it. A bare existing seed with no provider history may finish the
  seed-before-marker crash window using those exact bytes.

Keep the key, identity marker, per-slot credentials and all registration side
files together in a private backup. Complete deletion of all local history is
indistinguishable from a fresh directory, and since 2026-12-10 a signed-in
fresh directory registers a new client by itself. Losing every trace for one proxy slot
is likewise indistinguishable locally from a genuinely new slot. Explicit
creation is an operator assertion about new work, not proof that no earlier
allocation exists. Never use it as an automatic lost-key recovery policy.

## Scope and ordering

The canonical scope has `client_role=provider-v1`, the exact endpoint returned
by the SDK, the Ed25519 public key derived from the retained 32-byte seed, and
`client_slot=direct` or `proxy-sha256:` plus the full SHA256 of the effective
proxy `Network + NUL + Address`. The SDK trims a trailing slash and validates
the endpoint; it does not normalize host case or default ports. Credentials,
proxy iteration order, executable version, paths and serving policy do not
select identity. The registration description is the fixed string `provider`.
All chain, deployment, netuid, validator and operator fields are empty/zero.
Historical validator scope encodings omit the additive role/slot fields and
retain their original bytes.

The key owner locks `.provider.key.registration.lock` across all provider
workers. It publishes and fsyncs `.provider.key`, then `.provider.key.identity`,
before any API allocation. Each independent slot retains its existing JWT
filename, plus `.registration`, `.registration.started`, and when adopting an
existing token, `.registration.existing`. The existing 8-byte proxy filename
suffix is only a path: the full scope digest is authoritative for local replay.
Duplicate effective slots and duplicate credential paths are refused before
workers start. A changed scope at an existing path is refused.

The versioned loader fsyncs the original request and independent first-send
anchor before POST. It validates the response against that request and original
principal, retains the exact client/device binding, then installs the token.
The server's qualified versioned protocol serializes allocation and enforces
per-network operation/scope uniqueness. Legacy allocations do not have that
server registration row; a lost legacy reply cannot be reconstructed here.

The shared key owner remains held until every device and API callback joins.
Registration stores are opened relative to that owner's directory descriptor;
bootstrap/rejection reads and refresh/logout credential writes use the same
physical custody. Renaming or replacing the state directory stops new work
before it can select replacement files. A completed response cannot write into
a substituted directory. Provider revocation retains a sticky `blocked` marker;
a fresh network login never erases it, and only sets the whole blocked identity
aside when a person made it (Operator decisions).
Device setup receives the retained seed and must return the same seed. Its
best-effort certificate/extender writes cannot overwrite the critical client
key. File ownership, private modes, no-follow opens, link refusal and directory
identity checks come from the durable registration store. The supported store
implementation is Linux/Darwin; unsupported platforms fail closed. These checks
do not claim protection from a malicious local owner or complete filesystem
rollback. A directory census is bounded at 4096 entries/members.

Each API attempt has a 300-second ceiling. Only an entirely typed transient
availability cause tree can retry, at one-second intervals under the service
context, with the same retained operation. Completed refusals, unsupported
routes, malformed replies, changed identity and local custody errors stop that
worker. Cancellation retains the error and joins its owners. The CLI preserves
its prior daemon-completion exit policy; the internal runner returns the cause.
Admission failures offer a closed `startup_recovery_required` message with flag
and custody guidance before the existing bounded diagnostic drain. Unavailable
output remains best effort and never holds authentication or shutdown.
Live refresh checks stable principal, roles and client/device identity before
persisting. SDK integrity notices cancel only their still-current credential
generation, including protection against stale equal-byte replacement logins.

## Network sign-in renewal

The network JWT in the state directory's `jwt` (written by `provider auth`, or
by the hotkey sign-in of `provide --all-operators --auto-register`) expires 30
days after its sign-in. Providers run on their own client JWTs, which refresh
themselves; the network JWT is read again only to register a client (a new
slot, an interrupted registration) and by the supervisor's hourly hotkey wallet
upkeep. So every `provide` process renews its state directory's network JWT
(`miner/network_token_renewal.go`):

- **When:** at the token's point between 40% and 50% of its lifetime, measured
  from its `iat`, so never later than its half-life: the schedule of the SDK's
  token refreshes. The point is a hash of the token's id (`jti`), else of its
  signature, else of its whole text (an unsigned token without an id, or text
  that is not a JWT), so points are uniform across tokens: every renewal answers
  a token with its own point, providers that renewed together (after an outage
  or a fleet restart) spread out instead of renewing in lockstep, and a
  restarted process takes the same point for the same token. A token read past
  its point is renewed at once, including one whose point passed while its
  process was not running. Within one process, a renewal is never sooner than 5
  minutes after the previous one; the floor is not written to the state
  directory, so a process restarted right after a renewal that answered a token
  already past its point (a clock far ahead of the server's) can renew it once
  more at once. A token without an expiration, or an expired one, is renewed at
  once while the server still accepts it.
- **How:** `POST /auth/network-refresh` with the network JWT, over the first
  provider's transport (direct, or the first proxy). The renewal must name the
  same network, user, roles and principal, and no client.
- **Write:** `clientauth.RenewNetworkToken`, under the token's registration owner
  lock (`jwt.registration.lock`, the lock a measurement registration takes to
  borrow it), and only while the file still holds the token it renewed. A
  sign-in that replaced the file first wins. The file must be a regular file
  with owner-only permissions and one link, in a directory without symlinked
  components.
- **Failures:** a transient failure retries after 10 s plus jitter doubling to
  15 minutes; another 4xx (a server without the route answers 404) retries after
  a day; a held owner lock retries only the write. A renewal that answers a
  token itself due at once is spaced from 5 minutes, doubling to 7 days.
- **Stops**, until a new sign-in replaces the file: a 401 (`network_sign_in_rejected`),
  a refusal or an answer of another identity, an API key, or a file the custody
  refuses (`network_sign_in_renewal_stopped`). Both diagnostics name the command
  that signs in again. A provider slot whose registration gets a 401 reports
  `network_sign_in_rejected` instead of `startup_recovery_required`.
- **Quarantine** (only an operator child of `provide --all-operators --auto-register`,
  which passes the internal `--quarantine-rejected-sign-in`): a 401 from the renewal
  call itself sets the token aside instead (`clientauth.QuarantineNetworkToken`),
  under the owner lock and only while the file still holds that token, as
  `jwt.rejected-<unixnano>-<n>` with its mode and content; the newest 3 are kept.
  The child reports `network_sign_in_quarantined` with the file and exits with
  status 75, and the supervisor signs in again with the hotkey, rate limited
  (docs/OPERATOR-DISCOVERY.md). The lineage stays until that sign-in replaces it.
  Revoked provider clients stay blocked: provider custody blocks on any marker.

**Rejection markers across renewals.** A rejected client's `.rejected` marker
names the network JWT file by fingerprint (token and modification time), so that
only an explicit sign-in permits recreating the client. A renewal continues the
same sign-in, so it records the fingerprints of the file it replaces and of the
file it writes in the token's lineage, `jwt.lineage`, before renaming the
renewed file into place. A fingerprint marker blocks while the current file and
the marker belong to the lineage; a crash at any step leaves a state that still
blocks. An explicit sign-in (`provider auth`, `provider auth --operator` and
the hotkey sign-in, through `clientauth.WriteNetworkTokenWithContext`) writes a
file outside any lineage and removes the old lineage, which unblocks on purpose.
It does so under the same owner lock as renewal: an unserialized sign-in landing
between a renewal's lineage write and its rename would leave the renewal of the
old sign-in current with no lineage, losing the sign-in and unblocking a revoked
client. It waits up to 45 s for a held lock, then fails with "a running miner or
validator is using <path>; stop it or try again" and writes nothing.
`"blocked"` markers, and every marker in provider directory custody, block
regardless, as before.

## Qualification and remaining scope

Deterministic fixtures use private temporary files, real local HTTP and the real
SDK/daemon authentication path. Barriers cover seed fsync, request/binding
publication, committed lost replies, restart, proxy membership and joined key
ownership. Daemon fixtures stop at the authenticated handoff before constructing
a full serving device; refresh/logout callbacks are exercised separately. No
fixture establishes live API or chain authority. Independent
normal/race and causal qualification must name the exact source and physical
module graph; compiling this candidate alone is not behavioral qualification.

The active no-config measurement validator, nonproduction legacy release branch,
swarm credential consumption and simulation orchestrator are separate consumers.
This provider change does not migrate or qualify them. In particular,
`validator/run.go` still has its legacy allocation seam; the schema3 configured
production validator already uses the separately qualified durable owner.

The physical build must include the versioned registration/integrity SDK APIs.
The reviewed graph pins SDK `516521fb16da46c9f4bff0b58221e1941694f616` and Connect
`b163f9dd9ac374942fe97331f26631248a9c1f81`. SDK `42241118` lacks those interfaces.
No server wire change is introduced by this provider adapter.
