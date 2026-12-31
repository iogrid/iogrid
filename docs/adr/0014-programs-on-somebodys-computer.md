# 0014 - A customer's own program runs on somebody's computer

Date: 2026-12-27. Refs #20. Builds on [ADR 0003](./0003-ios-build-delivery.md) (order, queue, job), [ADR 0004](./0004-paying-for-builds.md) (paid in advance), [ADR 0008](./0008-phones-that-stay.md) (slices) and [ADR 0009](./0009-providers-earn.md) (85 % for the owner). The messages: [`docs/contracts/programs-v1.md`](../contracts/programs-v1.md).

**Nothing of this has run at an owner yet.** This record fixes the seams; what each place has to show first stands in section 8 of the contract.

## Context

Everybody shall be able to run an own program, packed as a container image, on other people's computers: Windows, Linux and Mac side by side, with a graphics card where there is one. Some programs end, others stay and answer requests. Answers of AI and speech stand on the same base. The owner of the computer has one switch, and ioGrid decides what runs where.

The parts made earlier for this (the types `DOCKER` and `GPU`, the crates `workload-docker` and `workload-gpu`) used the Docker of the owner's own computer and were never switched on.

## Decision

1. **One kind of work, `program`, in the queue that is there.** A new type (6) beside the builds for iPhone and Android: the same poll, the same reports, the same ledger. A computer gets one only if its own poll names `program`, which no earlier version does.
2. **The order says what a program needs, never where it runs:** processor, memory, memory of the card, internet, checked, country, copies. Windows, Linux or Mac is no field.
3. **A run is one copy on one computer.** When the computer goes away the run is over and the copy gets a new one, with an empty disk. We never repeat a request that failed.
4. **A place locks a run away, and a container alone is none.** One trait in Rust, four places behind it, one after the other: gVisor on Linux (the only way to share a card without giving it away), WSL containers on Windows, Tart on a Mac, KVM on Linux without a card.
5. **No internet, unless ordered and allowed.** Without it a run has no network at all; requests come in over the line. With it, only at owners who have said yes to the use of their line, which is a yes of its own.
6. **Secrets only on checked computers.** The owner of a computer can read what runs on it. So an order with settings goes to checked computers only, and the queue and all answers have the names of the settings and not their values.
7. **Charged by the minute from ready on, in slices**, as phones are. What a program that stays costs without a card is ten times less than one that ends: it competes with small rented servers. All prices are rows.
8. **AI is a customer like any other.** Models are our own programs that stay, behind one door in the form that all libraries know.
9. **An image is fetched by the place itself, through one way out.** The customer has written the name of the registry, so a stranger says where the parts lie, who gives out the token, and where to go on. The place asks over https on port 443 only, at public IPv4 addresses only. That is looked at after a name was looked up, for exactly the addresses that are then connected to, and again at each redirect. containerd and its tool get an archive over a pipe and no address: they ask nobody. The table of addresses is the one that the traffic of customers has (`daemon/crates/routing/src/egress.rs`), with the address that the home has outside and the ways of its owner's VPNs; as long as the place does not know that address, it fetches nothing and says so. A token is shown to the registry that asked for it, and from the first redirect to another host on to nobody.
10. **What is not paid is not held for long.** Before `ready` nobody pays, and how long the way there takes is up to a registry that can be anybody's. So an image holds the place of its program only for as long as it would need over an ordinary line at home, and then gives way when somebody else needs it. That is no limit of time: a large image on a slow line comes to its end when nobody else is there.
10. The types `DOCKER` and `GPU` stay in the protobuf and are refused; both crates go.

## Pattern

Work queue with pull and leases (at least once until `ready`, then never twice for the same run). The orders are desired state, the runs observed state, and build-gateway drives one to the other. Ports and adapters at the place. Availability before consistency for requests: a copy that is gone is left out at once, and the queue agrees two minutes later. Egress policy at the connection, and an anti-corruption layer, between a registry and containerd: one component speaks with the stranger, and what comes out of it is only bytes with their digests.

## Rejected

- **Kubernetes on the owners' computers** (a node for each home): the control plane would trust each home, and a node in and out ten times a day is its normal fault, not its normal state.
- **The owner's own Docker:** its socket is root on his computer.
- **A service and a queue of its own:** two places that give one computer away, and two ledgers.
- **A field for the system** (Windows, Linux, Mac): customers would choose by it, and half of the computers would stand idle.
- **containerd's own fetch behind a proxy that is set for it:** its library never uses a proxy for this computer's own addresses, so exactly those would stay open (measured with containerd 2.4.4).
- **A limit on addresses in the unit of the service instead** (`IPAddressDeny`): the name server of a home is mostly its router, so the router would have to stay allowed, with all of its ports. As a second layer it has the same fault: with it, no name would be found in most homes.
- **An open address for everybody in the first version:** a customer's page under our own domain could reach our visitors' sign-ins. It comes with another domain.

## Consequences

- A program that stays goes on after a computer went off only when another one has fetched the image, which takes minutes. Who needs it at once orders two copies.
- What a program writes on its disk is gone with its run. A copy of the data is a later step.
- A computer that has IPv6 only gets no image, and a registry on another port than 443 is not reached.
- The place asks ioGrid's server which address its home has. While that server is away, a computer that has just started begins no program; those that run go on.
- The computer of an owner asks any public https address that a customer names, from the home's address. What the owner agrees to has to say so.
- What is wrong with a computer is not blamed on the image: a full or broken disk, or a registry that refuses this one address (403, 429). Then another computer tries it. An image that needs more space than the order allows is at fault itself, for it does so everywhere.
- The version of ioGrid on an owner's computer has to be new, and he has to say yes anew: his yes was to builds.
- What a computer says of the end of a run is only its word. So it never ends a program that stays: the copy goes on elsewhere, until three computers could not run it.
- `ready`, too, is only its word. With a port we see it ourselves, by requests down the line, and charge only the time with answers; the time in which program-gateway is away is then paid by nobody and earned by nobody. It does not prove that the right program answers: only its customer knows that. Without a port there is nothing to see, so a customer who does not trust a stranger's word orders `checked`, and reads that at the order.

## Open points


**Status:** Accepted
