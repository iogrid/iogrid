# The direct way, version 1

How a customer's own computer talks to the customer's program, or to an AI model, on a computer at somebody's home **without our server in between**. Our server introduces the two. It carries their bytes from the first moment, so that nobody waits, and only until a direct way is open.
Why it is so: [ADR 0016](../adr/0016-the-direct-way.md). The tests of both ends read [`direct-v1/vectors.json`](./direct-v1/vectors.json); this text explains it. The way that stays for everything else is [line-v1](./line-v1.md).

| Part | Code |
|---|---|
| The customer's end: `iogrid connect`, or program-gateway itself (`near`) | `coordinator/direct` |
| Ours, which introduces | `coordinator/direct/meet` |
| The home's end | `daemon/crates/direct` |

## 1. In one picture

```
customer's tool ──── one QUIC connection, encrypted between these two ──── computer at home ── program
       │                                                                          │
       ├── over us: WebSocket on 443 ── program-gateway ── the line, on 443 ──────┤   from the first moment
       └── direct: UDP, found by ICE ─────────────────────────────────────────────┘   as soon as it is open
```

There is **one** connection and two ways for its packets. It changes the way as RFC 9000, section 9 has it (connection migration). What was on its way is sent again on the other one: no byte is lost and none comes twice, and no request notices.

## 2. Opening

**The customer's end** opens a WebSocket, with its ioGrid key as for every other call:

```
GET /v1/programs/{id}/direct     or  GET /v1/ai/direct, with the model in hello
Sec-WebSocket-Protocol: iogrid-direct-1
```

`400` without that subprotocol; `401`, `403` and `404` mean that there is no direct way for this key or program, and everything goes through the door over HTTPS. While `PROGRAM_GATEWAY_DIRECT` is off these addresses are not there, so it is `404` as well.

**The home** is asked over its line, once for each customer's end and each copy of the program: `POST /v1/runs/{run}/direct`. Both bodies stay open. A daemon that does not know this route, or whose owner has not switched it on (`iogridd configure --direct-way hidden` or `on`, section 5a), answers `404`; it is left alone for 5 minutes, and the door is used.

1. The tool says `hello` within 5 s, we say `welcome`.
2. We send `open` to each copy that is ready. The home answers `ready`, and we tell the tool of a `home`.
3. The tool begins the QUIC connection over us, and at the same moment the first look for a direct way.

A copy that becomes ready later comes as another `home`, one that ends as `gone`. The same tool and the same run find the same session at home for 60 s after a break: the connection goes on over the new link.

## 3. Messages and records

A message is one JSON object of at most 8 KB with its kind in `t`. A field that an end does not know is left out. A kind that it does not know ends the link.

| `t` | From | Fields | Meaning |
|---|---|---|---|
| `hello` | tool | `version`, `cert`, `model` | first message |
| `welcome` | us | `stun` | servers that say how the internet sees one, up to 4, as host:port |
| `home` | us | `slot`, `cert`, `counted`, `hidden` | a home, and its number on this link. `hidden`: as it says itself |
| `gone` | us | `slot` | not over us now. A direct way stays |
| `open` | us, to the home | `cert`, `who`, `stun`, `counted` | somebody wants to connect. `who` tells this customer's end from another one and says nothing else: it is a hash of the certificate and the workspace |
| `ready` | home | `cert`, `hidden` | made for this connection. `hidden`: this home tells nobody its address, so a look would find nothing |
| `try` | both | `round`, `user`, `password` | look for a direct way now (RFC 8445, 5.3) |
| `at` | both | `round`, `candidate` | an address of mine (RFC 8839, 5.1) |
| `again` | home | | my addresses have changed |
| `way` | tool | `way`, `type` | `direct` with the kind of the home's address (`host`, `srflx`, `prflx`), or `relay`. With `slower` or `loses` a direct way is there and is not taken (section 6) |
| `count` | both | `call`, `units`, `signature` | section 7 |
| `budget` | us, to the home | `units` | section 7. 0: nothing more on this connection |
| `end` | us, to the home | | this customer may not come here any more. The home ends the connection at once, also a direct one |
| `bye` | us | `why` | last message: `words` (something that is not in this contract), `refused` (for good), `later` |

Between the tool and us a message is a text message of the WebSocket and names the `slot`. A packet of QUIC is a **record** in a binary message: one byte with the slot, two with the length, the packet; as many records in one message as are waiting, up to 64 KB. On the line to the home the first byte is `0` for a message and `1` for a packet.

A packet has at most 1,500 bytes. **We drop what does not fit** into a queue, as a router does, and QUIC sends it again: a slow home never holds up another one.

**Everything that an end can say has a limit, at the one who hears it.** What is longer than here is not in the contract, and ends the link:

| | At most |
|---|---|
| `user` and `password` | 4 to 64 and 22 to 128 letters, digits, `+` and `/` (RFC 8839, 5.4) |
| `candidate`, `signature`, `cert` | 256 letters, 80 bytes, 4 KB |
| messages of a tool to us | 4,000 at once, then 200 a second |
| messages of a home to us, for one connection | 200 at once, then 20 a second |
| `ready` | one on each pipe, for the customer's credit is held for it |

## 3a. What an end may ask of the other

A look (section 5) sends packets to addresses that the other end has named. So one end could have the other send to somebody who has nothing to do with it. Both ends and we count that:

- **8 looks at once, then one every 5 s**, for each connection, and 16 addresses in each. A look with a number that is not higher than the last one is none.
- A home does **64 looks at once, then 4 a second**, for all connections together.
- An address of the computer itself, of the network's own first step (link-local), of nobody or of a group is never passed on. An address inside a home: section 5.

## 4. The connection

- **QUIC version 1 with TLS 1.3**, ALPN `iogrid-direct-1`. The tool is the client.
- **Keys:** each end makes a new key (ECDSA P-256) and a certificate for it, the home one for each connection. Each accepts exactly the certificate that we have named, and nothing else. So nobody else can join, and what we carry is encrypted for the other end and not for us. Both ends rely on us in one thing: that the certificate we name is that of the other end. A service that named one of its own instead could read along. This one does not, and `meet` is the only place where a certificate is named.
- **One stream for each connection to the program.** Its first byte says what it is: `1` goes to the program's port as it is, HTTP, WebSocket or any other TCP; `2` is a question to a model, counted. A stream costs no round trip, and a lost packet holds up only its own stream.
- The home ends a stream with `1` when that run is not there, and with `2` when the program does not answer. After `1` nothing has reached a program, so the tool asks another copy, or the door.
- 128 streams at once for each connection, 32 connections to one run and 256 to one computer; who comes later goes through the door. Alive for 60 s without a packet.
- **15 minutes without us, and the home ends it**, however well the direct way works. We are the ones who know whether a customer still may come. A customer whose key is taken back, whose program is not there any more or who is not introduced to this home any longer is told to the home at once with `end`; where that word does not arrive, these 15 minutes are the longest that an access lives on.
- **Nobody lives on unchecked.** We check a key again every 30 s. When there is no answer, we ask every 2 s, and after 10 s without one we do as if the key were not good: `end` to each home, which ends the direct connection too, and `bye` with `later` to the tool. The tool comes back by itself, and nobody gets in before there is an answer. Those 10 s are there because a service is away for a moment with each new version, and one lost request must not cut what runs. Today this never happens: the keys are a list in the settings of `program-gateway`, which it reads when it starts. So a key is taken back with a restart. After it nobody gets in with that key, but the homes hear no `end`, and for a direct connection that is open the 15 minutes above count.
- Two **datagrams** of one byte (RFC 9221) are no part of any stream. `0`, from the tool: please say that this came, for that times the way. `1`, from the home: 1 in 20 of my packets is lost.
- **How fast the home sends** is measured and not tried out: `pace.rs`, and section 9 for what it gives.

## 5. Finding a way

[ICE, RFC 8445](https://www.rfc-editor.org/rfc/rfc8445), with addresses sent one by one as they are found. The tool is the controlling end and gives each look a number that only grows, the `round`. QUIC, ICE and STUN share **one UDP socket** at each end, because a router opens a port for a socket and not for a program.

| An end offers | How it learns it |
|---|---|
| its own addresses, **IPv6 first** | from its system. Not those of tunnels, bridges and virtual networks |
| how the internet sees its port | STUN, RFC 8489, from the same socket |
| a port that the home's router opens | PCP, NAT-PMP or UPnP, whichever it speaks. Only with the owner's yes, and only while somebody is connected |

Both ends check all pairs at the same time, which opens the routers in between. The tool takes the first pair that works, and QUIC checks it once more before it is used, and whether it is worth it (section 6).

A look that finds nothing is repeated after 1 s, 5 s, 30 s, 1 min and then every 5 min; and at once after a change of the network, after the loss of a direct way, on a new link and on `again`.

**Who is told what.** The address of a home goes to the customer's end that is being connected to it and to nobody else, and the other way round. An address **inside** a home is told only when both ends come to us from the same IPv4 address or the same IPv6 network; that is what we see and not what an end says. Nobody can ask us who is where. We write no address down. Either end can choose to be told nothing and to tell nothing: section 5a.

**A home is silent.** Its socket answers a packet only when it comes over us, or from an address that has proven the password of the present round. Everybody else gets nothing, not even a refusal.

## 5a. Who can read what, and who learns whose address

**Three ways for the bytes, and who can read them:**

| | Encrypted | Our service |
|---|---|---|
| **direct** | from the customer's computer to the one where the program runs, TLS 1.3 | does not see them |
| **over us** (`relay`) | the same connection, the same two ends | passes packets on. It sees when and how many |
| **the door**, HTTPS to our address | from the customer to us, and from us to the home: two pieces | can read them on their way through |

The door is used until the first connection stands (about 0.2 s), when there is none, for what only the door can do (section 7), and for everybody who has no tool of ours beside the program. `near` is a door as well: the part of the way from the customer to us is HTTPS that ends here.

At both ends the bytes are in the clear: in the program there, and in the memory of the computer that it runs on.

**On a direct way each end learns the address of the other one on the internet**, as on every connection. Either end can say no, and nobody is asked for a reason:

| | Choice | What it does |
|---|---|---|
| The customer | `iogrid connect --private` | everything over us, encrypted from end to end. No home learns an address. No look, no STUN server, and never the door: without a connection a request waits 15 s and fails |
| The owner of a computer | `iogridd configure --direct-way` | `off`, which is how it begins: no such connection, everything over the line. `hidden`: encrypted from end to end, always over us, no address to anybody, no port that a network reaches, no question to the router. `on`: direct where it can be |

One of the two is enough: with a home that is `hidden`, or a tool that is `--private`, there is no look at all. `near` leaves a hidden home to the line, for it could only give it a second way over us.

**Who learns what:**

| | Learns |
|---|---|
| The customer's end | the address of each computer at which it is connected directly to a copy of its program, or for a model of each checked computer that has it. An address inside a home only when both are in the same one. Not whose computer it is |
| The home | the address of the customer's end, and for `near` that of our service. Of the customer only `who`, a hash that is another one with each start of the tool |
| Us | the addresses from which both ends come to us, and those that they name; in memory, as long as they are connected. And which way a connection takes |
| The STUN servers, two public ones or those of `PROGRAM_GATEWAY_STUN` | that a computer with this address asked how it is seen, and when. Not what for, and not who the other end is |

**What is kept, and for how long:**

| | Where | How long |
|---|---|---|
| Addresses | memory | until the end is gone. In no table, log, trace or metric |
| Calls of a connection: their numbers, their units, hashes of the two certificates | memory of one process | an hour after its last link |
| Who did not say the same: the workspace, the provider, a count, a time | memory of one process | 24 hours |
| A call to a model that is charged: number, workspace, name of the key, run, provider, units, time | the ledger | as for a call through the door |
| Which kinds of ways are taken | a metric with two words, `way` and `kind` | as every metric. No name in it |

Nothing of a question, an answer, a path or a name of a host is in any of these.

**A question to a model carries only the question.** The home gets its path, the number of the call and the body, from which the tool has taken `user`, `metadata`, `safety_identifier` and `prompt_cache_key`. No key, no cookie, no name of a program. And the answer carries only the answer: its kind and length, and `Iogrid-Compute-Ms`, `Iogrid-First-Sound-Ms` and `Iogrid-Computed-On`. Of its errors the customer reads only a `400`, which is about the question; any other one is `Iogrid-Direct: model`, for it could name a folder of the owner. A request to a program of the customer's own goes there as it is, for both ends of it are the customer's.

## 6. When a way dies, or is the worse one

- While a request waits and nothing comes, the tool asks for a sign of life every 250 ms. After three without an answer, 0.9 s at the earliest and later on a slow way, it goes back over us and begins a new look.
- A change of the network is seen within half a second.
- The link to us is checked every 2 s and given up after 4 s, 1 s after a change of the network. A direct connection does not need it: when we bring a new version, it feels nothing.
- **Direct is not always better:** two providers may be connected badly, or a radio link loses packets. So the tool compares.
  - *Time:* it times the way over us before it changes to a direct one, and every 30 s while something is open on it. The direct one is worse when it takes a quarter and 10 ms longer. A new one is then not taken; one that is used is left when a second look, 5 s later, says the same.
  - *Loss:* when 1 in 100 packets of the tool is lost, or the home says that 1 in 20 of its own is, two times one after the other, it tries the way over us for 4 s and keeps the one on which a quarter more arrives.
  - That holds for 5 minutes, then the direct way is asked again. `way` says `slower` or `loses` meanwhile.
- With several copies the tool takes the nearest one that has fewer than 16 connections, and the next one when that is gone. **It never repeats a request that may have reached a program.**

## 7. What is charged by its amount

**Time is charged as before** ([programs-v1](./programs-v1.md), section 7): from the state of the run, whatever way its bytes take.

**Questions to a model** are charged by units, and on a direct way we do not see them. So both ends count, and

> **a call costs the smaller of the two amounts that both ends have signed. What only one end has signed costs nothing.**

So a home alone can charge a customer nothing, whatever it invents, and a customer alone cannot take a call back. We do not have to find out who is right.

1. The tool gives each call a number and sends it in the header `Iogrid-Call`.
2. The home has the model say what it used (`stream_options.include_usage`), and lets it write only as much as the budget allows.
3. Each end counts by the same rule, that of programs-v1, and signs:

```
"iogrid-direct-count-1" · SHA-256(tool's certificate) · SHA-256(home's certificate) · call (8 bytes) · units (8 bytes)
```

with ECDSA P-256 and SHA-256, ASN.1. The certificates bind it to this one connection; the number, to one call. 0 units are not signed: such a call is not there.

| | Charged |
|---|---|
| both sign the same | that |
| both sign, and not the same | the smaller one |
| only one signs, whoever it is | nothing |
| an end signs twice for one call | the first one counts |
| the tool has not seen the end of an answer | it signs what came until then, and so does the home. Who hangs up pays for what came |

**What a model says about itself has a limit.** Its answer is somebody's computer talking. Both ends count the tokens of a question as at most its letters and 500, and those of an answer as at most what the question allows. A stream that ends without a number that can be read counts as one token for four letters of the question and one for each piece that came; an answer in one piece without such a number is not given out.

**The home gives nothing away for long.** Three things hold it:

- a **budget**, the most that may be open on one connection or not signed yet. We hold the credit for it before (up to 100 units, or what the customer has), and ask for it anew every 20 minutes. Who has less gets a smaller one, and who has nothing no connection. A question that does not fit is refused before its body is read;
- after **8 calls that the tool has not signed** the home answers no more on this connection;
- and while 8 calls of a home wait for the word of a customer, over all their connections, no new connection between the two begins. The old one may come back and sign.

So what a customer's end can get without paying is at most one budget on each connection that it had opened before, and the credit for all of that had to be there. That is why a call that nobody confirms may be free: the other way round, a home could charge for calls that nobody made.

**Two who do not say the same.** We count these calls, whoever is wrong. After 8 of them within 24 hours these two do not count together for a day, and who is apart from three others counts with nobody: the calls then go through our door, where we count ourselves. A connection that is there is ended with that. We remember it in the memory of one process, so a new version of ours forgets it. That is enough, for nothing of it is charged; it only says how often somebody may try.

- A word waits 10 minutes for that of the other end, at most 128 of them on one connection. Both say their last 64 again on each new link.
- A call is charged once, by its number, however often it is said and whichever pod hears it.
- The direct way is for **chats and speech**. Transcriptions go through the door: the length of a sound is not in the answer, and two ends that decode it may differ.
- **Only what both ends can count is let in.** A question has only the fields that the home knows, one answer (`n` is 1) and text as its content. Everything else is refused by the home, and the tool takes it through the door, which knows more.
- Only computers that ioGrid has checked get questions to a model, as over the line, and a workspace that is bound to named computers reaches no other one.
- A refusal of the home itself has the header `Iogrid-Direct` and is not shown to the customer: the tool asks the next copy or the door. The home takes this header out of the answers of programs.

## 8. What goes over us

**By its nature**, and we do not pretend otherwise:

- **A stranger's browser that opens a website on somebody's computer.** It knows an https address and nothing else, a certificate for that name cannot lie on a computer at somebody's home, and browsers let no page open such a connection by itself.
- **A program that only knows HTTPS to our address**, with nothing of ours beside it. `iogrid connect` on the same computer or server makes it direct.
- **Two routers that both give each other end another port**, without IPv6 at both ends and without a port that one of them opens. Nobody can name a port in time.
- **A network without UDP**, as in some companies.

For the first two only the way from the customer to us is HTTPS. From us to the home it is direct as well as soon as it can be: program-gateway then takes the part of the tool (`near`).

**Not done yet:** one router that gives each other end another port, and one that lets in only whom it has sent to before, port by port. It can be opened: the first end opens a few hundred ports, the second one guesses, and one pair meets. Here that would need as many sockets with ICE on each. Until then such a pair goes over us, unless one of them has IPv6 or a port that its router opens.

## 9. Measured

Both ends as they are, in a network that is made up: the home sees the internet through routers that the test plays (RFC 4787), 10 ms from the customer and 15 ms from us, one way. `TestEveryPairOfRouters` and its neighbours run in `direct-ci`; `TestMeasure` prints the rest. **Not measured yet: real homes.** IPv6 from end to end and a real router that opens a port are not in these numbers either; the sockets of both ends are tested with both kinds of addresses.

**Which pairs find a direct way**, in 0.3 to 0.6 s after the start:

| Customer ↓, home → | no router | lets anybody in | by address | by address and port | a port for each other end | the same, and opens one | no UDP |
|---|---|---|---|---|---|---|---|
| no router | direct | direct | direct | direct | direct | direct | over us |
| lets anybody in | direct | direct | direct | direct | direct | direct | over us |
| by address | direct | direct | direct | direct | direct | direct | over us |
| by address and port | direct | direct | direct | direct | over us | direct | over us |
| a port for each other end | direct | direct | direct | over us | over us | direct | over us |
| no UDP | over us | over us | over us | over us | over us | over us | over us |

27 of the 30 pairs in which both have UDP. Of the three that are left, one cannot be opened and two are not done yet (section 8). Both in one home: direct inside it.

| From the start of the tool | |
|---|---|
| first byte of an answer, through the door | 0.12 s |
| connected over us | 0.19 s |
| direct | 0.33 s |

| One request, there and back | middle | 95 of 100 |
|---|---|---|
| a plain connection to the program that is open already, if there could be one | 20.9 ms | 21.1 ms |
| the same, opened for this request | 41.7 ms | 42.4 ms |
| **direct** | **22.0 ms** | 22.7 ms |
| over us, by QUIC | 62.5 ms | 63.7 ms |
| through the door | 61.8 ms | 64.6 ms |

| A home that sends 40 Mbit/s, one large download | speed | a small request meanwhile |
|---|---|---|
| ours | 37 Mbit/s | 35 ms |
| ours, 2 % lost | 35 Mbit/s | 34 ms, 95 of 100: up to 68 ms |
| Cubic, the usual one | 37 Mbit/s | 172 ms |
| Cubic, 2 % lost | 5 Mbit/s | 35 to 45 ms |

| Loss on a way without a limit | 8 MB from the home | the same with Cubic | 1 MB to the home | a small request, 95 of 100 |
|---|---|---|---|---|
| 0 % | 218 Mbit/s | 212 Mbit/s | 68 Mbit/s | 23 ms |
| 2 % | 58 to 99 Mbit/s | 5 Mbit/s | 4 Mbit/s | 48 to 70 ms |
| 5 % | 55 Mbit/s | 3 Mbit/s | 2 Mbit/s | 75 to 94 ms |

What goes **to** the home is sent by the QUIC of the tool, which has only the usual control: with loss it is as slow as a TCP connection of that kind. That is why the tool goes back over us when it loses packets (section 6): there each part of the way sends again by itself. An upload of 40 MB with 3 % lost on the direct way is over us after 8 s, with 30 to 35 Mbit/s for the whole of it.

| Real sockets on one computer | speed | processor time for 1 GB |
|---|---|---|
| direct | 3.4 Gbit/s | home 4.0 s, tool 6.1 s |
| a plain TCP connection | 18 Gbit/s | 0.5 s and 0.3 s |

At 100 Mbit/s that is a twentieth of one core at home.

| What happens under a running stream | Longest silence | |
|---|---|---|
| the direct way dies | 1.2 s | over us until it is back, then direct again after 0.15 s |
| the direct way becomes 200 ms longer than the one over us | 0.3 s | over us after 35 s |
| from Wi-Fi to a mobile network with the strictest router | 1.5 s | direct again |
| we are away for 3 s, direct | none | |
| we are away for 3 s, no direct way | 4.2 s | goes on |

In each of them every byte came once and in its place.

## 10. A later version

Another way to talk gets another subprotocol, `iogrid-direct-2`. A new field needs no new version. Neither end sends a new kind before the other has named it in a field of `hello`, `welcome`, `open` or `ready`.
