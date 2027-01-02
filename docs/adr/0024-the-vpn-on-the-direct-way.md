# 0024 - The VPN on the direct way: WireGuard straight to one's own computer

Date: 2026-12-27. Refs #20. The messages: [`docs/contracts/vpn-way-v1.md`](../contracts/vpn-way-v1.md).

**Changed by [ADR 0038](./0038-every-service-goes-directly.md):** our server passes on no packets any more. Where this text says "through our server", there is no way, and the device says `no_direct_way`.

**It has run in a made-up world only, with the real programs of both ends.** No phone and no real router has seen it yet; the first walk decides whether it is opened.

## Context

Somebody travels and wants to be in the internet as if at home. A way in which every byte passes our server twice is late, narrow and dear, and it ends with us. The two ends are the same person's and could speak to each other; between them stand two routers, one of which has never let anybody in. The computer at home runs Windows, Linux or macOS, and its owner is no administrator for us.

## Decision

1. **WireGuard, from the device to the home, with our server as the one who introduces.** Pattern: rendezvous, hole punching and a relay as graceful degradation. Our server gives both ends each other's key and a secret for this one introduction, no more.
2. **It begins through our server and moves to the direct way** when that is open, without a break: nobody waits for the punching. When the direct way dies, packets go both ways for a moment and then through us. Lost packets are TCP's to repair and doubled ones WireGuard's to drop.
3. **Each end remembers the other one's key** at the first introduction (trust on first use). What the two say about their addresses is sealed with keys made of both WireGuard keys, so we do not read it.
4. **The tunnel ends inside the daemon.** No administrator, no network device, the same on three systems. Each connection of the device goes on through a socket of the daemon, if the home's guard lets it. The price is a TCP of our own at the home's end.
5. **That TCP is ours** (`tcp.rs`, about 1,000 lines, and BBR beside it), with selective acknowledgements and RACK-TLP. The finished one for Rust, smoltcp, repairs one lost packet per round trip, which on a mobile network is a standstill.
6. **The device uses wireguard-go unchanged**, with our way as the network under it. The same package serves a computer and the iPhone.
7. **A change of the network keeps the session.** The first question from the new network says since when it is there; the other end believes it, because only the right one can have sealed it, and sends its next packet there.
8. **Only one's own devices through one's own computer, off by a switch.** A device joins with a code from its owner's page and is out at once when it is removed. Without our server the tunnel goes on for 15 minutes, no longer. Whose computer it is and in which country it stands is decided in the same place as for the way through our server ([ADR 0020](./0020-the-vpn-through-ones-own-home.md), points 1 and 8), and the owner's one yes at the computer counts for both.
9. **Direct whenever it is open**, not whenever it is faster. The relay is for those who have no direct way: that is what makes the VPN cheap for us and independent of us. The price is written down below.
10. **What a stranger can send does nothing.** Each sealed question has a number and counts once. A place that nobody but a question has named gets no more than three times what came from there (the rule of QUIC, RFC 9000, 8.1). One thing is left, as in WireGuard itself: somebody on the way who holds back the first question after a change of the network and sends it from a false address gets the next packets sent there, until the first answer is missing: 3 s at most.

For CAP: a tunnel that stands prefers availability, for those 15 minutes; a new introduction needs us, so there it is consistency.

## Measured

In `e2e/vpn-direct`: both real programs, made-up routers and lines, 40 ms between the ends, 30 ms from each to our server.

| | |
|---|---|
| Usual routers, or IPv6, on both ends | direct each time, mostly from the first byte on: 0.29 s after the start |
| One end, whichever, has a router that gives each other end a new port, the other a usual one | direct in 39 of 40, after 1.2 s; until then through our server, first byte after 0.31 s |
| Both ends have such a router and not both have IPv6, or no UDP at all | through our server |
| Added by the programs, there and back | 1 ms |
| From Wi-Fi to mobile in the middle of a download | 0.1 to 0.2 s without a byte, 0.5 s where the way has to be opened anew |
| The direct way dies without a word | 2.1 s at most without a byte |
| 100 Mbit/s with 0, 2 and 5 packets lost in 100, to the device | 87, 85 and 80 Mbit/s; an ordinary TCP: 37, 4 and 1.5 |
| The same, from the device | 36, 2.4 and 1.5 Mbit/s |
| One core at home | 4 Gbit/s, both ends on one Linux computer |

From the device to the home the device's own TCP decides, and with losses that is as slow as without a VPN. **When only the direct way loses packets, the way through our server would be faster for it**: 4 MB up in 19.8 Mbit/s through us, directly in 2.7, 2.0 and 1.3 Mbit/s with 1, 2 and 5 packets lost in 100. The stack inside `iogrid-vpn` (gVisor) has only Reno and CUBIC, both of which take a loss for a full line, and on a phone the system's own TCP sends. The repair would be to send lost packets again below TCP, between the two ends of the direct way, for both directions and every device. That is not done yet.

## Rejected

- **The system's WireGuard at home:** an administrator, a driver, and three ways to set up addresses.
- **A finished network (Tailscale, NetBird):** a second identity for each computer, and another company between a person and their home.
- **ICE and TURN with a library:** made for calls that begin and end. It chooses once; here the way changes for days, and the relay has to be there from the first byte.
- **QUIC instead of WireGuard** (MASQUE): a phone's system takes packets, not streams, and WireGuard is small enough to be read by anybody.
- **Opening a port by hand:** that is the owner's work, and we asked for none.

## Consequences

- An iPhone needs our app for it. For whoever wants no app, a way through our server stays the only one.
- The device's owner can see the home's address in the device, and our server sees it because the computer calls us, as with every connection. Nobody else gets it from us. The STUN servers of other companies see that an address asks them.
- The home asks its computer's own system for names, not a public resolver: no company more hears of them than of everything else in that home. The price is that a program inside the tunnel gets IPv4 addresses and no other kind of answer.
- Somebody else's home is not an exit yet. There the direct way shows the owner the customer's address and what is visited; "hide my address from the owner" is then a choice that goes through our server ([contract, section 7](../contracts/vpn-way-v1.md)).
- IPv6 does not go through the tunnel. Names have no IPv6 address inside it, so programs do not try.
- The service has the lines in its memory: one pod. When it starts again, direct ways go on and the others come back within seconds.
- Our own TCP is ours to keep. Its tests run it against another one, with losses, with packets in another order and with nonsense.

**Status:** Accepted
