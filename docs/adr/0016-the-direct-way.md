# 0016 - The direct way: two ends talk to each other, and our server only introduces them

Date: 2026-12-27. Refs #20. Builds on [ADR 0015](./0015-the-line.md): the line stays, it introduces, and it is the way back. The messages: [`docs/contracts/direct-v1.md`](../contracts/direct-v1.md).

## Context

Over the line every byte of a customer's program goes through our server. That is a detour for him, a bill and a limit for us, and a place where his bytes are readable. Most routers let two ends reach each other when somebody introduces them. A direct way opens late, or never, and may die at any moment; nobody may wait for it, and no request may break because of it.

## Decision

1. **One QUIC connection between the two ends, and our server is one more path of it.** It begins over us at once and moves to the direct way by QUIC's own connection migration (RFC 9000, section 9), and back. *Pattern: blind relay as a path.* The question "which byte did the other one get before the way died" is answered by QUIC and not by us.
2. **ICE finds the way** (RFC 8445): the ends' own addresses with IPv6 first, STUN, a port that the home's router opens (PCP, NAT-PMP, UPnP), all pairs checked from both sides at once. One socket for all of it.
3. **Our server introduces and nothing else** (*rendezvous, capability per connection*): it knows who both are, names each the other's certificate for this one connection, and passes on addresses. Both ends pin that certificate. *Trust on introduction:* who runs our server could introduce himself; that is true of every service that introduces, and is not hidden here.
4. **Go at the customer's end with `quic-go` and `pion/ice`, Rust at the home with `quinn` and `is`.** No driver, no administrator's rights, one file as before; Windows, Linux and Mac alike.
5. **The door and the line stay** for everything that has no tool of ours beside it, for old daemons, and as the first moment. *Graceful degradation:* a missing part means the way of before and never an error.
6. **Two signatures where the amount is charged** (*dual-entry statement, idempotent by call number*). Our server compares. Time is charged as before.
7. **A congestion control of our own at the home.** Rate and time of the way are measured as BBR does (draft-ietf-ccwg-bbr), and only what fills the line is kept on its way. The owner's calls do not stutter because a customer downloads, and a lossy way stays fast.

*CAP:* our server and the ends may disagree on the way for a moment; the way is the business of the tool alone, and our server only hears of it. *Delivery:* bytes exactly once within a connection; requests at most once.

## Threats (STRIDE)

| | Answer |
|---|---|
| Somebody pretends to be the home, or the customer | certificates pinned on both sides, new for each connection |
| Our server, or somebody on the way, reads or changes bytes | TLS 1.3 between the two ends |
| An end denies a call, or invents one | both sign; who counts differently is not introduced again |
| An address is learned that is nobody's business | told to the one other end only, inside addresses only within one home as we see it, never in a log |
| The home is flooded, or used to flood somebody | it is silent to strangers; checks go only to addresses that the other end has named, at most 16 of them, 20 ms apart |
| A customer reaches more than his program | a stream leads to the port of that one run, and to nothing else in the home |
| A web page of others uses the address on the customer's computer | it is bound to 127.0.0.1, and refuses foreign names, origins and sites |

## Rejected

- **HTTP/3 between the ends:** it brings nothing that one stream for each connection does not, and WebSocket and plain TCP would need more.
- **WireGuard:** needs a driver and rights, or a second network stack in the program, and has no path over port 443.
- **WebRTC data channels:** SCTP over DTLS with a TURN server as its way back, so a second way beside our line; and one loss control for all channels together.
- **libp2p, iroh:** near to this, but there is no end in Go that speaks to the one in Rust, or a relay and an address book come with it.
- **QUIC with several paths at once:** still a draft, and `quic-go` does not have it.
- **Opening hundreds of ports to hit a strict router by chance:** routers and carriers take it for an attack, and it wins the three pairs of 30 that are left only sometimes.
- **TURN servers:** our server on 443 already is the way back, and it knows both ends.
- **The BBR of `quinn`:** it calls itself experimental. Measured, it filled the router's queue as Cubic does.

## What was there before

`daemon/crates/routing` has a `stun.rs` and an `ice.rs`. The first is sound, but it opens a socket of its own for each question and so tells the address of a port that nobody uses. The second picks one address and checks nothing. Neither could be built upon. They stay as they are, because the VPN's report reads them; when the VPN takes this way they can go.

## Consequences

- An owner's address becomes known to the customers whose programs run on his computer. His page has to say so in one sentence and let him switch the direct way off; his computer then serves over the line only.
- Our server no longer sees requests on the direct way. What it counts there are connections and their ways, never paths or sizes.
- `Cargo.lock` grows by 100 packages, from 331, most of them from the port mapping, which watches the network on three systems. MIT, Apache or BSD, and a few Zlib and Unicode-3.0, which ask for no more.
- The tool grows to about 12 MB.
- We ask public STUN servers, the two that the daemon asks today. An own answer on our address needs a UDP port and is a decision of its own.
- Behind two strict routers, and where UDP is closed, the bytes stay with us. The share of these in real homes is not known yet; `way` counts it from the first day.

**Status:** Accepted
