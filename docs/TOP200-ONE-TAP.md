# Claiming a Top 200 spot with one tap

How a network claims a Top 200 spot from the URnetwork app, and what each part signs.
While the server says binding is closed, its routes do nothing and devices rarely ask.

The whole flow is in the sdk (`sn_fleet_claim.go`, `sn_fleet_device.go`). Apps supply their
secret store, wallet transports and screens, and `provider` runs the same device code.

Every screen of the flow, from the claim through Leave, says what the owner wrote for the
easy flows. Where a key of the claim is on the device, which on the wallet path too means the
fleet hotkey that device made: "This key is stored locally in the app secure storage. It is
never shared with URnetwork. URnetwork does not touch and is not responsible for any user
funds." Where only an outside wallet's coldkey is involved, its last sentence. The sdk's states
carry which (`FundsDisclaimer`), and `provider fleet leave` prints the last sentence.

## Who signs what

| Step | Who signs | Who pays |
| --- | --- | --- |
| Authorize the hotkey | The coldkey | Nothing; it's a message |
| Convert just enough alpha, or receive the top-up | The coldkey | Fee in alpha, or URnetwork's one top-up |
| Register the hotkey | The coldkey (`register_limit`) | The burn and its fee |
| Choose the devices and build the manifest | The server | Nothing |
| Publish the manifest's commitment | The hotkey (`set_commitment`) | Nothing: the call pays no fee |
| Mirror the commitment | The commitment oracle | URnetwork |
| Sign each device's binding | The hotkey | Nothing |
| Sign the binding on each device | That device's client key | Nothing |
| Submit each binding (`bindFleetMember`) | URnetwork's relay | URnetwork, for fleets of up to 7 devices |

A sale of SN25α has to pay at least 0.002 TAO, so a key holding less than about 0.66 SN25α
can't convert; it gets the network's one top-up instead. Every transaction the flow signs is
checked first against what the chain would refuse, since the chain keeps the fee of one that
fails.

A binding starts at the next settlement epoch and lasts at most 12 epochs. Renewing takes
no tap, but it isn't only the last three rows: the coordinator requires each client's
generation to go up, a generation is a new manifest, and a manifest is a new commitment and
mirror. So the key holder's device publishes and signs again, whenever it's running.

## The authorization

A device signs with no person looking, so it needs its own reason to trust a hotkey. That
reason is the coldkey's signature over this exact text, with no trailing newline:

```
Authorize URnetwork fleet hotkey
This lets the hotkey below claim a Top 200 spot for this network's devices. It can't move funds.
schema: urnetwork-fleet-hotkey-authorization-v1
chain_id: 964
netuid: 25
coordinator: 0xc18925925e2b7bb9059b7d696b8c92762ae86406
network_id: <the network's uuid>
coldkey: <ss58, prefix 42>
hotkey: <ss58, prefix 42>
```

The signature is sr25519 in the `substrate` signing context, or ed25519, over those bytes as
they are or wrapped in `<Bytes>...</Bytes>`. It's the check the server uses for any wallet
signature. A device rebuilds the text from the fields it parsed and accepts only an exact
match, and the first line is one no consent or sign-in message starts with, so a signature
over anything else can't stand in for one.

The server stores the authorization only from the network owner's session, and only if it
names this network and deployment and is signed by the coldkey of the network's newest payout
consent. The admin is emailed when it changes the hotkey.

## What a device checks

A device signs only if the binding names its own client id and key, carries a valid hotkey
signature, and names a hotkey authorized by the coldkey it pinned. The refusals are in
`sdk/sn/protocol/fleet_refusal.go`, and a device reports which one stopped it.

- The coldkey is pinned the first time the device sees its network's consent, before there is
  anything to attack.
- The hotkey is pinned the first time the device sees one authorized.
- A changed coldkey or hotkey stops signing until someone runs `provider fleet reset`, or
  the app's equivalent.
- One signature for each generation: a different binding of a generation it signed, or an older
  one, is refused. A restart resends what it saved.
- A signature leaves only after it's saved, and a save over a file another process changed is
  refused. So `provider fleet leave` holds even when a check is running beside it.
- `provide --no-fleet-auto-sign`, or `URNETWORK_FLEET_AUTO_SIGN=0`, asks for nothing and signs
  nothing.

## A coldkey in a wallet

A network that consented with a wallet has its coldkey there, so the tap stops at up to two
wallet approvals, once:

1. **The authorization.** The app shows the text above, and any wallet that can sign a message
   signs it. The wallet transports the apps have today can do this, and so can btcli.
2. **The registration,** if the hotkey isn't registered yet. It's the coldkey's own transaction,
   since whoever signs `register_limit` owns the seat. Where a wallet can't send it, the app shows
   the hotkey's address, and btcli can:

   ```
   btcli call SubtensorModule.register_limit \
     --args '{"netuid": 25, "hotkey": "<hotkey ss58>", "limit_price": <burn limit in rao>}'
   ```

   The burn floor is 0.0005 TAO, and it rises with registrations and falls again within hours. The
   limit makes the chain refuse a higher burn. This route hasn't been rehearsed on testnet yet.

A new UID is immune from replacement for 3 days and a binding can be up to 7 days away, so the app
asks to register within about 3 days of the next epoch's start. Registering earlier leaves the new
UID exposed for longer before it earns.

After that the flow is the same, and renewals and new devices need no wallet.

An operator with their own registered hotkey keeps using `provider fleet`: that hotkey isn't on the
app's device, and their devices never sign by themselves.

## The server's limits

- Devices: one per IP prefix, and one per client key, up to the per-fleet priority share of the
  verify cohort and at most 7. A device on a release without this support never asks, so it's never
  chosen and stays in the pool.
- Manifests: at most one per network per settlement epoch.
- Top-up: the live burn plus its fee and the account's existential deposit, once per network, only
  for a network the app prompts to claim. It isn't sent with no funded key, or while the burn is more
  than ten times its floor.
- The relay holds its own keys, which own nothing else. A binding is signed by the hotkey and the
  client, a revocation by the client, and a top-up pays only the coldkey it names.
