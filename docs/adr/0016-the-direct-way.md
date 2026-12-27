# 0016 - The direct way: two ends talk to each other, and our server only introduces them

Date: 2026-12-27. Refs #20. Builds on [ADR 0015](./0015-the-line.md): the line stays, it introduces, and it is the way back. The messages: [`docs/contracts/direct-v1.md`](../contracts/direct-v1.md).

## Context

Over the line every byte of a customer's program goes through our server. That is a detour for the customer, a bill and a limit for us, and a place where the bytes are readable. Most routers let two ends reach each other when somebody introduces them. A direct way opens late, or never, and may die at any moment; nobody may wait for it, and no request may break because of it.

## Decision

1. **One QUIC connection between the two ends, and our server is one more path of it.** It begins over us at once and moves to the direct way by QUIC's own connection migration (RFC 9000, section 9), and back. *Pattern: blind relay as a path.* The question "which byte did the other one get before the way died" is answered by QUIC and not by us.
2. **ICE finds the way** (RFC 8445): the ends' own addresses with IPv6 first, STUN, a port that the home's router opens (PCP, NAT-PMP, UPnP), all pairs checked from both sides at once. One socket for all of it.
3. **Our server introduces and nothing else** (*rendezvous, capability per connection*): it knows who both are, names each the other's certificate for this one connection, and passes on addresses. Both ends pin that certificate. *Trust on introduction:* who runs our server could introduce himself; that is true of every service that introduces, and is not hidden here.
4. **Go at the customer's end with `quic-go` and `pion/ice`, Rust at the home with `quinn` and `is`.** No driver, no administrator's rights, one file as before; Windows, Linux and Mac alike.
5. **The door and the line stay** for everything that has no tool of ours beside it, for old daemons, and as the first moment. *Graceful degradation:* a missing part means the way of before and never an error.
6. **Two signatures where the amount is charged** (*dual-entry statement, idempotent by call number*). A call costs the smaller of the two amounts, and nothing when only one end has signed. So neither end has to be believed. What a home may give away before it is confirmed is bounded: one budget, or 8 calls. Time is charged as before.
7. **Direct where it is the better way** (*measure, then choose*). The tool compares time and arrival of both ways and leaves a direct one that is slower or loses too much. "Direct at any price" would have been slower for some.
8. **Our server can take an access back.** It tells the home, and a home that has not heard of us for 15 minutes ends the connection by itself (*lease*).
9. **A congestion control of our own at the home.** Rate and time of the way are measured as BBR does (draft-ietf-ccwg-bbr), and only what fills the line is kept on its way. The owner's calls do not stutter because a customer downloads, and a lossy way stays fast.

*CAP:* our server and the ends may disagree on the way for a moment; the way is the business of the tool alone, and our server only hears of it. *Delivery:* bytes exactly once within a connection; requests at most once.

## Threats (STRIDE)

| | Answer |
|---|---|
| Somebody pretends to be the home, or the customer | certificates pinned on both sides, new for each connection |
| Our server, or somebody on the way, reads or changes bytes | TLS 1.3 between the two ends, also for what goes over our server. That holds as long as our server names the right certificates (decision 3). Not for the door: there it ends at our server, and `iogrid connect --private` never uses the door |
| A home invents calls, or says too much for one | what the home alone has signed costs nothing; else the smaller amount, and never more than the budget. Eight such calls in a day, and it does not count with this customer any more; three such customers, and with nobody |
| A customer's end denies calls, or signs too little | then they cost less or nothing. The home stops after 8 that are not signed, and no new connection to it begins while 8 wait. The same count of eight and three holds against it |
| A model says made-up numbers of tokens | both ends cap them by the letters of the question and by what has arrived |
| A question asks for what nobody counts | the home lets only the fields in that it knows; everything else takes the door |
| A customer without credit has a home work, or read large questions | the credit is held before there is a connection, and a question that has none is refused before its body |
| An access is taken back while a direct connection lives | `end` to the home as soon as our service knows; it looks at the key again every 30 s. When nobody can say whether a key is good, the connection ends after 10 s more (*fail closed*). A home that hears nothing from us ends it by itself after 15 minutes. That is so for a customer's key today: it is taken back with a restart of `program-gateway`, which tells the homes nothing |
| An end asks the other one to search without end, or to send to a stranger | 8 looks at once and one every 5 s, 16 addresses in each, for a home 64 and 4 a second in all; no address that is nobody's |
| Long names, large messages, a flood of them | lengths and numbers in the contract, held at the one who hears; what is over them ends that one link |
| Our server forgets who has not said the same when it starts again | it does. It only says how often somebody may try, and nothing of such a try is charged |
| An address is learned that is nobody's business | told to the one other end only, inside addresses only within one home as we see it, never in a log or a trace. Each end can stay hidden (contract, section 5a) and still has a connection that is encrypted from end to end |
| Whoever runs a STUN server collects addresses | it sees that somebody asked, and not what for. Who is hidden asks nobody. `PROGRAM_GATEWAY_STUN` names others |
| The home is flooded, or used to flood somebody | it is silent to strangers; checks go only to addresses that the other end has named, at most 16 of them, 20 ms apart |
| A customer reaches more than the own program | a stream leads to the port of that one run, and to nothing else in the home |
| A web page of others uses the address on the customer's computer | it is bound to 127.0.0.1, and refuses foreign names, origins and sites |

## Rejected

- **HTTP/3 between the ends:** it brings nothing that one stream for each connection does not, and WebSocket and plain TCP would need more.
- **WireGuard:** needs a driver and rights, or a second network stack in the program, and has no path over port 443.
- **WebRTC data channels:** SCTP over DTLS with a TURN server as its way back, so a second way beside our line; and one loss control for all channels together.
- **libp2p, iroh:** near to this, but there is no end in Go that speaks to the one in Rust, or a relay and an address book come with it.
- **QUIC with several paths at once:** still a draft, and `quic-go` does not have it.
- **TURN servers:** our server on 443 already is the way back, and it knows both ends.
- **The BBR of `quinn`:** it calls itself experimental. Measured, it filled the router's queue as Cubic does.

## Not done yet

- **Many ports against one strict router.** Two of the three pairs of 30 that are left can be opened by a few hundred sockets at one end and as many guesses at the other. It is not built here: each guess needs ICE on a socket of its own, and a carrier that shares one address among many homes may count them. The third pair, two routers that both give new ports, stays closed without IPv6 or an opened port.
- **A congestion control of our own at the tool.** `quic-go` lets nobody bring one. Until then a tool that loses packets while it sends goes back over our server.

## What was there before

`daemon/crates/routing` has a `stun.rs` and an `ice.rs`. The first is sound, but it opens a socket of its own for each question and so tells the address of a port that nobody uses. The second picks one address and checks nothing. Neither could be built upon. They stay as they are, because the VPN's report reads them; when the VPN takes this way they can go.

## Consequences

- An owner's address becomes known to the customers whose programs run on the computer, so **it is off at both ends until somebody switches it on**: `iogridd configure --direct-way on` at the home, `PROGRAM_GATEWAY_DIRECT` at our server. The owner's page has to say it in one sentence, with the switch, before an owner is asked for it. Without it a computer serves over the line only.
- **`--direct-way hidden` tells nobody anything**: the same encrypted connection, always over our server. It costs an owner no address and takes the bytes of a customer with the tool out of the sight of our door. So it can become the way every computer begins with, without a question to its owner. That is a step of its own, after this one has been in use.
- Our server no longer sees requests on the direct way. What it counts there are connections and their ways, never paths or sizes.
- `Cargo.lock` grows by 100 packages, from 331, most of them from the port mapping, which watches the network on three systems. MIT, Apache or BSD, and a few Zlib and Unicode-3.0, which ask for no more.
- The tool grows to about 12 MB.
- Two ends ask public STUN servers, the two that the daemon asks today, unless `PROGRAM_GATEWAY_STUN` names others. An own answer on our address needs a UDP port and is a decision of its own. For `near` our pod needs UDP to the outside; without it these requests take the line as before.
- Behind two strict routers, and where UDP is closed, the bytes stay with us. The share of these in real homes is not known yet; `way` counts it from the first day.

**Status:** Accepted
