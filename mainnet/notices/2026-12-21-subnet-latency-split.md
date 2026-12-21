# Notice: reliability within a shared subnet follows latency

December 21, 2026. All times are UTC. This change is rolling out: it takes
effect with the network operator's next server release, planned for the night
of December 21 to 22.

## Today

A provider's reliability weights how often clients are offered it, and with
that, the traffic it carries. Reliability is counted in 60-second blocks. Each
block of a subnet, the /29 of an IPv4 address or the /56 of an IPv6 address,
is worth the same, and today it is shared evenly between the devices that
provide from that subnet in the block.

## What changes

From the network operator's next server release, a subnet's block is shared
between its devices by latency:

- **One measurement per subnet.** The devices of a subnet are compared by the
  network operator's network checks: each device's latency is the median time
  its three newest successful checks of the last hour took to open a connection
  to a website through the device. A subnet where fewer than two devices have
  such a check compares its devices by their connection latency to the network
  operator's platform instead.
- **A device without that measurement** is compared by the other one, against
  the lowest of the other one on its subnet, and is weighed as the slowest of
  the devices compared by the subnet's measurement.
- **Far behind the lowest latency: no share.** A device at 1.5 times or more of
  the lowest latency it is compared against gets no share of the block. The
  lowest latency counts as at least 10 ms, so devices a few milliseconds apart
  are not cut off. Devices on one subnet should not differ that much; a
  difference that large points to a different network path.
- **No latency at all: no share.** A device with neither measurement gets no
  share of the block while another device on its subnet has one. Where no
  device of a subnet has either, the block is shared evenly, as today.
- **The rest share the whole block by latency.** A device's weight falls by a
  factor of e (about 2.7) for every 10 ms it is behind the lowest latency.
- **Capped by measured throughput.** A device's share may not give it more
  than half of the throughput the network operator measured on its connection,
  counted against the subnet's traffic in the block. What it cannot carry goes
  to the devices nearest the lowest latency first.

## What does not change

- Each subnet keeps exactly the reliability it has today, so subnets do not
  gain or lose against one another.
- A device alone on its subnet is not affected.
- Clients are still offered providers weighted by their reliability, as now.
- SN25 pool rewards are still split by completed usage.
- Reliability recorded before the release keeps the even split.

## What this changes in the payout

On a shared subnet, traffic, and with it completed usage and pool rewards,
moves toward the devices with the lowest latency and away from devices well
behind them. A network with many devices on one subnet keeps the same
reliability there in total, held by its fastest devices. Where devices of
different networks share a subnet, earnings move between those networks.

## Rollout

- **From the network operator's next server release until December 23 at
  18:00 UTC,** half of the shared subnets, chosen by a fixed hash of the
  subnet, use the new split, and the other half keep the even split, for
  comparison.
- **From December 23 at 18:00 UTC,** every shared subnet uses it. This date is
  written in the release, so no further release is needed.
- The network operator compares delivery, latency and device load between the
  two halves, and can stop the change with a server release.

## Devices far behind their subnet

A device at twice or more of its subnet's lowest latency may be providing
through another provider. Such devices are counted for review only; nothing is
done to them beyond the split above.

## What you need to do

Nothing. Providers do not need to change anything.

The change is on the [mainnet timeline](https://ur.xyz/mainnet#subnet-latency-split).
