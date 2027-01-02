# 0038 - Every service goes directly between two of our programs

Date: 2027-01-02. Refs #1222. Builds on [ADR 0024](./0024-the-vpn-on-the-direct-way.md) (the direct way),
[ADR 0021](./0021-the-pass-of-a-room.md) (the form of a pass), [ADR 0015](./0015-the-line.md) (the line) and
[ADR 0033](./0033-a-home-is-a-place-of-the-vpn.md) (strangers at a home). The formats: [`direct-v1.md`](../contracts/direct-v1.md).

READ = stands in this repository. INFERRED = concluded, not measured. Nothing here was run.

## Context

The order: what runs between a customer's computer and a provider's computer goes point to point. Our server introduces the two, and carries nothing.
This is about **two programs of ours**. A browser on our website, a browser at a program's public address and an iPhone that installs from a link have no program of ours at their end:
they stay as they are, and so does the one app file that such a page needs.

| Service | Today (READ) | The customer's end |
|---|---|---|
| VPN to one's own home | direct, else through `vpn-svc` (`way/hub.go`, `relay`); switched off in the base settings | the VPN application |
| AI and voice | all through `program-gateway` and the line; one pod | two customers' servers |
| Programs | the same | a server or a tool |
| Builds | source up to 300 MB and results up to 1,000 MB, each in and out again through `build-gateway` and our store | `iogrid build` |
| Proxy | no pod runs | none yet |

## Decision

1. **One way for all: the one of the VPN.** WireGuard from the door to the computer, ended inside `iogridd`; `vpn-svc` introduces. The door is the VPN's tunnel (`vpn/way`, `vpn/inside`) with a listener on the customer's own
   computer. At the computer a door is a third kind of visitor, beside the owner's device and the guest: same engine, other rights. It reaches one thing, the run of its pass. *Pattern: rendezvous with hole punching; ambassador (the door); one mechanism, three policies.*
2. **A pass opens it**: signed by `program-gateway`, good for 10 minutes, for one door, one computer, one run and one amount. `vpn-svc` and the computer check it alone. It is bound to the door's WireGuard key, so a stolen pass opens nothing. *Pattern: capability with proof of possession; lease.*
   *When the network is divided:* no new pass without us (consistency: nobody works without credit), and a tunnel that stands goes on until its pass ends (availability, 10 minutes at most).
3. **The door signs what it owes, and the computer stops when it does not.** Each receipt is the sum so far; the highest counts. *Pattern: cumulative voucher, as in a payment channel. Delivery: at least once, and idempotent because the maximum is taken.*
   The ledger stays as it is: one pass is one hold, `Begin` and `End` with the number of the pass (READ: `billing-svc/internal/ledger/ai.go`; an open hold is given up after 30 minutes, ours after 6 hours, so that a stop of `program-gateway` costs no owner his money; it is closed after 25 minutes at most while that runs).
4. **Our server carries no packets of customers, devices or guests.** It passes on only the small sealed words with which two ends find each other.
5. **Where both routers block it, another ioGrid computer passes the sealed packets on.** It makes the way to each end as a home does today and joins the two. It has no key. *Pattern: blind relay (TURN), on a third party's computer, for one introduction; graceful degradation.* Before that helps, the choice does:
   doors and computers say how they can be reached, and a computer that can be reached directly is chosen first.
6. **Programs and builds need no receipts.** Both are charged by the minute, and we see the minutes without their traffic: our question once a minute whether a program answers, and the status of a build, stay on the line (READ: `programs-v1.md` section 5). Only AI and the proxy are charged by what flows.
7. **A build's files go from the tool to the Mac and back.** The source waits at the customer until a Mac has the build. Log, status, secrets and the signed statement stay with us: they are small, and the statement lets the tool check a file whoever brought it.
8. **No new store, broker or language.** One table `direct_passes` in the database of build-gateway; Go for the door, Rust for the computer.

### If one end is not there at the end of a build

| | What happens |
|---|---|
| The tool is there (it waits for the build anyway, READ: `cmd/iogrid`) | it fetches the files at once |
| The tool does not wait (`--detach`) | it stays until a Mac has the source. Does that Mac fail before the end, the build ends as `source_gone` and costs nothing, because nobody has the source for another Mac |
| The tool is gone at the end | the Mac keeps the files for 3 days, as our store does today, and says to us that it has them. `iogrid build --attach <id>` fetches them later |
| The Mac is off or asleep then | we say: "The files are on the Mac that built them. It is off since 14:10. They are fetched when it is back." A Mac that takes builds stays awake on its charger until its owner says no (READ: `core/src/awake.rs`), so this is for one that is switched off or carried away |
| The Mac does not come back | the files are gone. The customer gets the minutes back. A sealed second copy on another computer is a later step: it needs a key that the customer keeps (`IOGRIDO1`), and first we count how often this happens |

## What voice gains

**Nobody has measured what the way through us costs** (READ: `docs/operator/ai-models.md` has goals only, speech begins within 3 s). Known is the made-up network of ADR 0024, with 40 ms there and back between the ends and 30 ms from each to us: the first byte came after 0.29 s directly and 0.31 s through us,
1.2 s when one router is hard, and the programs add 1 ms. So INFERRED: a call saves tens of milliseconds and the question to the ledger before each call, not seconds. The tunnel stays open between calls, so the 0.29 s come once.

The larger gain: one pod less in the middle that every call hangs on, and we no longer see the words. **Hardly any traffic is saved with voice**, because both customers' servers run in our own cluster (INFERRED); builds and the proxy save that.
The first piece to go live measures both ways with the same calls before anybody is switched over.

**A customer's server** gets the door as a second container beside it and changes one address. Its key stays where it is. It needs leave for outgoing UDP. That is the whole change.

## What can go wrong on purpose

| | Threat | Answer | Left over |
|---|---|---|---|
| S | Somebody finds a pass | it needs the door's private key, which never leaves its memory | none |
| S | A false computer takes the calls | `to` is in the signed pass; WireGuard proves it | none |
| T | The computer that passes on changes packets | WireGuard throws them away | it can stop them: then another one |
| T | The computer answers wrongly | as today: direct or not changes nothing | as today |
| R | The computer says it did more | only a signed amount counts, and the door signs what it counted | tokens that the door cannot count: at most one for each byte |
| R | The customer signs nothing, or less | the computer takes no new call after 5 s; with more than 2,000 units unsigned the door gets no other pass to it; after two such passes the workspace gets none to it, and after three owners none at all | the calls that ended in these 5 s |
| I | The owner reads the content | as today; the lock for that is ADR 0021, not this | as today |
| I | Each end sees the other's address | said before (below) | that is what direct means |
| D | A door floods a computer | limits for each pass; the computer ends the tunnel and says so | its address is known: the owner can be flooded from outside |
| D | Our server is away | tunnels that stand go on, up to 10 minutes | then nothing new |
| E | A door looks around in the owner's home | its way ends at one address and one run; no way to the home network, tested as for guests | a fault in our program |

The signing key lies as a file in `program-gateway` alone, with a next and a previous one, as in `room-v1`. Who has it can have work done for nothing until the key is changed, but charges nobody and reads nobody's calls.

## What people are told

- **The owner, before the first door comes**, with a yes of its own: "Customers whose work your computer does connect straight to it. They see the internet address of your home." Without that yes no door comes, and the computer gets no such work once the old way is closed.
- **The owner of a computer that passes on**, with a switch of its own: "Your computer passes on sealed packets for two others who cannot reach each other. It cannot read them. It uses your line, at most 50 GB a month."
- **The customer, when the door starts and on the page of the service**: "The computer that does your work sees the internet address you come from, and so does one that passes the sealed packets on, where one is needed."
- **"Two countries"** (ADR 0026) hides the customer's address from the computer, and nothing else: the customer still sees the owner's. It costs twice the traffic and goes over machines that we pay. So it is for a person at the VPN, not for a server. Who hides at a home
  (`hide`) goes over a computer that passes on, where it went through us before.

## What breaks for older versions

| | |
|---|---|
| An older `iogridd` | does not say `customers`, so no door comes. It works on the old way until that is closed. It updates itself |
| An older `iogrid build` | works until the old way for files is closed; then `426` with the sentence how to update |
| A server that calls our address | works until the old way for AI is closed; then `410` with the name of the door |
| A device of the VPN | an older one at hard routers waited for packets through us: it finds no way now. The direct way is switched off in the base settings, so INFERRED nobody has that |

Each old way is closed for itself, as soon as all its computers say `customers` and nobody has used it for a day: we know who uses it, and they are moved, not waited for. Until then `"through": true` keeps a door working where no direct way is open.

## Order

1 AI and voice, 2 programs, 3 builds, 4 one's own home without our server, 5 the proxy. The computer that passes on comes before any old way is closed.

## Risks

- **How many pairs have no direct way is not known** (READ: ADR 0006 section 12 says so for phones, nothing else counts it). A guess: 1 to 3 of 100 between a server and a home, 5 to 15 of 100 from a mobile network to one's own home. `vpn_way_reach_total` counts it from the first day.
- **Sending from the door is slow when packets get lost**: 36, 2.4 and 1.5 Mbit/s with 0, 2 and 5 of 100 lost (READ: ADR 0024). Voice does not feel it; a source of 300 MB does. So builds send over 4 connections and continue where they broke off, and are measured before the old way closes.
- **A network without UDP** has no way at all. We say it when the door starts, before an order.
- **Few say yes to passing on.** Then a pair of two hard routers has no way, and is told so.

## Not taken

- **Both ends say how much it was, and the smaller number counts:** a customer who says 0 pays nothing.
- **A new protocol for each service, or WebRTC:** two more ways to keep safe; the tunnel is there and tested.
- **The computer that passes on as an end of WireGuard** (as in ADR 0026): it would need a tunnel inside a tunnel, and the two addresses in clear. Two open ways joined need neither.
- **The pass from `vpn-svc`:** it knows neither runs nor credit. It would have to ask for both.
- **A receipt in the ledger itself:** more rights and a new table in `billing-svc` for what one sum tells it already.
