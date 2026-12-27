# The direct way, version 1

How a customer's own computer talks to his program, or to an AI model, on a computer at somebody's home **without our server in between**. Our server introduces the two. It carries their bytes from the first moment, so that nobody waits, and only until a direct way is open.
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

`400` without that subprotocol; `401`, `403` and `404` mean that there is no direct way for this key or program, and everything goes through the door over HTTPS.

**The home** is asked over its line, once for each customer's end and each copy of the program: `POST /v1/runs/{run}/direct`. Both bodies stay open. A daemon that does not know this route answers `404`; it is left alone for 5 minutes, and the door is used.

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
| `home` | us | `slot`, `cert`, `counted` | a home, and its number on this link |
| `gone` | us | `slot` | not over us now. A direct way stays |
| `open` | us, to the home | `cert`, `stun`, `counted` | somebody wants to connect |
| `ready` | home | `cert` | made for this connection |
| `try` | both | `round`, `user`, `password` | look for a direct way now (RFC 8445, 5.3) |
| `at` | both | `round`, `candidate` | an address of mine (RFC 8839, 5.1) |
| `again` | home | | my addresses have changed |
| `way` | tool | `way`, `type` | `relay`, or `direct` with the kind of the home's address |
| `count` | both | `call`, `units`, `broken`, `signature` | section 7 |
| `budget` | us, to the home | `units` | section 7 |
| `bye` | us | `why` | last message: `words`, `unknown` |

Between the tool and us a message is a text message of the WebSocket and names the `slot`. A packet of QUIC is a **record** in a binary message: one byte with the slot, two with the length, the packet; as many records in one message as are waiting, up to 64 KB. On the line to the home the first byte is `0` for a message and `1` for a packet.

A packet has at most 1,500 bytes. **We drop what does not fit** into a queue, as a router does, and QUIC sends it again: a slow home never holds up another one.

## 4. The connection

- **QUIC version 1 with TLS 1.3**, ALPN `iogrid-direct-1`. The tool is the client.
- **Keys:** each end makes a new key (ECDSA P-256) and a certificate for it, the home one for each connection. Each accepts exactly the certificate that we have named, and nothing else. So nobody else can join, and we cannot read what we carry.
- **One stream for each connection to the program.** Its first byte says what it is: `1` goes to the program's port as it is, HTTP, WebSocket or any other TCP; `2` is a question to a model, counted. A stream costs no round trip, and a lost packet holds up only its own stream.
- The home ends a stream with `1` when that run is not there, and with `2` when the program does not answer. After `1` nothing has reached a program, so the tool asks another copy, or the door.
- 128 streams at once for each connection, 32 connections to one run and 256 to one computer; who comes later goes through the door. Alive for 60 s without a packet.
- **How fast the home sends** is measured and not tried out: `pace.rs`, and section 9 for what it gives.

## 5. Finding a way

[ICE, RFC 8445](https://www.rfc-editor.org/rfc/rfc8445), with addresses sent one by one as they are found. The tool is the controlling end and gives each look a number that only grows, the `round`. QUIC, ICE and STUN share **one UDP socket** at each end, because a router opens a port for a socket and not for a program.

| An end offers | How it learns it |
|---|---|
| its own addresses, **IPv6 first** | from its system. Not those of tunnels, bridges and virtual networks |
| how the internet sees its port | STUN, RFC 8489, from the same socket |
| a port that the home's router opens | PCP, NAT-PMP or UPnP, whichever it speaks. Only with the owner's yes, and only while somebody is connected |

Both ends check all pairs at the same time, which opens the routers in between. The tool takes the first pair that works, and QUIC checks it once more before it is used.

A look that finds nothing is repeated after 1 s, 5 s, 30 s, 1 min and then every 5 min; and at once after a change of the network, after the loss of a direct way, on a new link and on `again`.

**Who is told what.** The address of a home goes to the customer's end that is being connected to it and to nobody else, and the other way round. An address **inside** a home is told only when both ends come to us from the same IPv4 address or the same IPv6 network; that is what we see and not what an end says. Nobody can ask us who is where. We write no address down.

**A home is silent.** Its socket answers a packet only when it comes over us, or from an address that has proven the password of the present round. Everybody else gets nothing, not even a refusal.

## 6. When a way dies

- While a request waits and nothing comes, the tool asks for a sign of life every 250 ms. After three without an answer, 0.9 s at the earliest and later on a slow way, it goes back over us and begins a new look.
- A change of the network is seen within half a second.
- The link to us is checked every 2 s and given up after 4 s, 1 s after a change of the network. A direct connection does not need it: when we bring a new version, it feels nothing.
- With several copies the tool takes the nearest one that has fewer than 16 connections, and the next one when that is gone. **It never repeats a request that may have reached a program.**

## 7. What is charged by its amount

**Time is charged as before** ([programs-v1](./programs-v1.md), section 7): from the state of the run, whatever way its bytes take.

**Questions to a model** are charged by units, and on a direct way we do not see them. So both ends count.

1. The tool gives each call a number and sends it in the header `Iogrid-Call`.
2. The home has the model say what it used (`stream_options.include_usage`), and lets it write only as much as the budget allows.
3. Each end counts by the same rule, that of programs-v1, and signs:

```
"iogrid-direct-count-1" · SHA-256(tool's certificate) · SHA-256(home's certificate) · call (8 bytes) · units (8 bytes) · broken (1 byte)
```

with ECDSA P-256 and SHA-256, ASN.1. The certificates bind it to this one connection; the number, to one call.

| The tool says | The home says | Charged |
|---|---|---|
| the same units | the same units | these |
| `broken`: I have not seen the end | units | what the home says. Who hangs up pays for what he got |
| units | `broken` | what the tool says |
| `broken` | `broken` | nothing |
| nothing within 2 minutes | units | what the home says |
| other units than the home | | **nothing, and these two do not meet again for a day.** Who does it with three others counts with nobody for a day: his calls go through the door, where we count ourselves |

- The home serves within a **budget** that we have taken from the customer's credit before, and stops after 8 calls that the tool has not signed.
- A call is charged once, by its number, however often it is said.
- The direct way is for **chats and speech**. Transcriptions go through the door: the length of a sound is not in the answer, and two ends that decode it may differ.
- Only computers that ioGrid has checked get questions to a model, as over the line.
- A refusal of the home itself has the header `Iogrid-Direct` and is not shown to the customer: the tool asks the next copy or the door. The home takes this header out of the answers of programs.

## 8. What cannot be direct

These go over us by their nature, and we do not pretend otherwise:

- **A stranger's browser that opens a website on somebody's computer.** It knows an https address and nothing else, a certificate for that name cannot lie on a computer at somebody's home, and browsers let no page open such a connection by itself.
- **A program that only knows HTTPS to our address**, with nothing of ours beside it. `iogrid connect` on the same computer or server makes it direct.
- **Two strict routers:** both give each other end another port, or one does and the other lets in only whom it has sent to before, port by port. Nobody can then name the port in time. A router at the home that opens a port, or IPv6 at both ends, solves it.
- **A network without UDP**, as in some companies.

For the first two only the way from the customer to us is HTTPS. From us to the home it is direct as well as soon as it can be: program-gateway then takes the part of the tool (`near`).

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

27 of the 30 pairs in which both have UDP. Both in one home: direct inside it.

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

What goes **to** the home is sent by the QUIC of the tool, which has only the usual control: with loss it is as slow as a TCP connection of that kind.

| Real sockets on one computer | speed | processor time for 1 GB |
|---|---|---|
| direct | 3.4 Gbit/s | home 4.0 s, tool 6.1 s |
| a plain TCP connection | 18 Gbit/s | 0.5 s and 0.3 s |

At 100 Mbit/s that is a twentieth of one core at home.

| What happens under a running stream | Longest silence | |
|---|---|---|
| the direct way dies | 1.2 s | over us until it is back, then direct again after 0.15 s |
| from Wi-Fi to a mobile network with the strictest router | 1.5 s | direct again |
| we are away for 3 s, direct | none | |
| we are away for 3 s, no direct way | 4.2 s | goes on |

In each of them every byte came once and in its place.

## 10. A later version

Another way to talk gets another subprotocol, `iogrid-direct-2`. A new field needs no new version. Neither end sends a new kind before the other has named it in a field of `hello`, `welcome`, `open` or `ready`.
