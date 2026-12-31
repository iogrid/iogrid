# 0028 - The VPN in disguise: where a network stops WireGuard

Date: 2026-12-31. Refs #1122.

**It has run with the app's own WireGuard code and with the exit's own code, each against its tests, and not on an iPhone in such a network yet.**

## Context

Some hotels, offices and countries stop every VPN. WireGuard is easy to recognise: each packet begins with a number from 1 to 4 and three zeros, and its first messages always have the same length (148 and 92 bytes). Whoever filters by that needs no list of our computers.

## Decision

1. **A message goes out in a disguise that only the exit can take off.** The key of it is made from the public key of the exit, which the phone has from our server. Whoever sees the packets and does not know that key sees bytes without a pattern.
2. **It protects nothing and says so.** What is inside is WireGuard as always: its keys, its seals, its second key ([0025](./0025-a-second-key-for-the-vpn.md)). The key of the disguise is no secret, because the exit's public key is none.
3. **No new door, and the direct way stays.** The same UDP port, the same socket, the same address that both ends have found ([0024](./0024-the-vpn-on-the-direct-way.md)). An exit answers each phone as it speaks, so phones with and without a disguise use it side by side.
4. **The phone finds out by itself.** It begins as WireGuard. When nobody answers within a second and a half, the next try is in disguise, the one after that is plain again, and so on. What has worked is tried first the next time. The switch "Always in disguise" leaves the plain tries out, for whoever does not want to show a VPN even once.
5. **Through two countries only the first way is disguised.** That is the one in the network of the phone.

## How it is made

| | |
|---|---|
| Key | BLAKE2s-256 of `ioGrid disguise 1` and the 32 bytes of the exit's public key |
| Mask | BLAKE2s-256 of the key, the last 16 bytes of the packet, and a counter: 32 bytes for each count. The last 16 bytes are the seal of WireGuard or filling, so they look like chance and are different in each packet |
| Packet with traffic (kind 4) | Only its first 16 bytes are masked: kind, number of the connection, counter. The rest is encrypted already |
| Other messages (kinds 1 to 3) | All but the last 16 bytes is masked |
| Filling | Chance behind the message: 16 to 136 bytes for the kinds 1 to 3, 0 to 63 for a packet with traffic, none when it would grow over 1,200 bytes. Its length stands in the second byte, where WireGuard has a zero |
| What comes in | A number from 1 to 4 and three zeros: plain. Otherwise the mask is taken off, and it is a message when the same stands under it. Of packets made by chance one in four million passes, and WireGuard throws that one away |

The exit has it in Rust ([disguise.rs](../../daemon/crates/routing/src/disguise.rs)), the phone in Go (`WireGuardKitGo/entry/disguise.go`). Both tests hold the same three packets. For the phone it costs 0.15 microseconds a packet, measured on a server.

## What it does not do

- **It does not look like something else.** A network that lets only known kinds of traffic through, or no UDP at all, still stops it. The next step would be a way over TCP and TLS, which would go through a server of ours and not from point to point.
- **Large packets keep their length and their pace.** Somebody who looks at the flow for a while can still guess that it is a tunnel.
- **Our server is not disguised.** A network that stops `api.iogrid.org` keeps the app from getting a computer.
- **A computer with a version before 0.1.19 does not understand it.** It throws the packet away, and the phone speaks plainly with its next try.

## Not taken

- **AmneziaWG**, WireGuard with other numbers in its head and junk before the first message. Both ends would need its fork of WireGuard, and the numbers have to be agreed on for each exit.
- **WireGuard inside TLS or QUIC.** It looks more like the web, but it needs a certificate and a name at each home, and a second connection with its own losses under each packet.
