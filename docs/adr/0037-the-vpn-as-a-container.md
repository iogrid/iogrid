# ADR 0037 — The VPN as a container: for some of the containers of a Linux computer

Date: 2027-01-02. Refs #1213. Builds on [ADR 0032](./0032-the-vpn-for-a-computer.md) (the VPN for a whole computer) and
[ADR 0034](./0034-iogrid-as-a-container.md) (how ioGrid comes as a container, and how it gets new versions).

## Context

Somebody with a server at home wants some of its containers to be online from another country, and the rest of the computer not. The
usual way is one small container with the VPN and others that use its network (`--network container:vpn`, in a compose file
`network_mode: service:vpn`). The VPN for Linux that we have is for the whole computer: a service of root.

## An image of its own, or a mode of ioGrid's image?

**An image of its own, `localhost/iogrid-vpn`.**

1. ADR 0032 keeps the VPN out of `iogridd`, so that neither ends with the other. One image for both would tie them together again.
2. It needs one file, the program `iogrid-vpn`, and the certificates of the web. ioGrid's image has four tools more.
3. Whoever only uses the VPN gets no program that can share something, and no switch to get wrong.
4. The first process starts newer programs. In one image it would have to know two programs, with two kinds of proof.
5. What it costs: one more file in a release. The same two scripts write both images.

## Decision

1. **The engine of the VPN stays as it is.** The same loop, calls, free amount and month as on every computer. What is different in a
   container stands behind the interface `system` and in few places of the engine. *Pattern: dependency inversion.*
2. **The container is closed before anything else happens, and it stays closed.** The first act of the first process is a firewall that
   lets nothing public out. Every later set of rules replaces the one before in one step. The rules do not belong to a process, as they do on a whole
   computer: they stay when the tunnel falls, when the program ends, and when somebody kills it. *Pattern: deny by default.*
3. **Off means: no internet.** On a whole computer "off" gives a person their own connection back. Here it would send containers out at home
   that are meant to be elsewhere. Off holds over a restart, until somebody switches it on or makes a container with another place.
4. **No question for a name goes past the tunnel.** Docker and Podman have name servers of their own, which ask from the computer. So every
   question to port 53 goes to our name server in the tunnel, whomever it was meant for. Without a tunnel it is refused.
5. **The rights: `NET_ADMIN` and `/dev/net/tun`.** An account of its own, all other rights dropped, a root that cannot be written, never
   `--privileged`, never the socket of Docker. `NET_ADMIN` counts for the network of the container. So a container with the network of
   the computer (`--network host`) ends with a sentence before it touches anything.
6. **The place stands in the command,** `IOGRID_VPN_PLACE=de` or `de-frankfurt`. A country alone is any place there. Switching works with
   the commands that `iogrid-vpn` has: `docker exec vpn iogrid-vpn on gb-london`.
7. **The code of a paid month is typed or comes by a file** (`/run/secrets/iogrid-vpn-month`), never by the environment: a container with
   `IOGRID_VPN_MONTH` in it ends and says so.
8. **New versions as in ADR 0034:** `iogrid-vpn container` is the first process and keeps one child, `iogrid-vpn serve`. The
   same signed list names the program, and it is checked at every start. It has proved itself when it answers as the new version, and is on
   again if it was on. The list is fetched past the tunnel, so that a new version can also repair a VPN that does not get on.
   The containers beside it keep their network meanwhile, and are closed in for these seconds.
9. **The health check is true:** healthy is "on". So `condition: service_healthy` starts the others when they are in the other country.

### What must stay the same between versions

The keeper of an old image starts newer programs: `iogrid-vpn serve`, the variables `IOGRID_VPN_CONTAINER`, `IOGRID_VPN_PLACE`,
`IOGRID_VPN_SOCKET`, the lines over the socket, that the program takes the right it was given for itself, and the names of
the files in the folder `update` of the volume.

## What it does not do

- **Not against somebody who wants to get out.** A container beside it that has `NET_ADMIN` or `NET_RAW` (Docker gives the
  second one by itself) can send packets that no firewall of an address sees. The guide drops it: `cap_drop: [NET_RAW]`.
- Names of neighbouring containers are not known in it: our name server answers, not Docker's.
- The home network can be reached, as on every computer with our VPN. A published port answers there, and not to the internet.
- IPv6 goes nowhere.
- When the VPN container is started anew, its network is a new one. The others have no network until they are started again. When it is
  made anew, they have to be made anew, too: Docker and Podman keep which container it was, not its name. That is their way, and nothing
  gets out in that time. So a country, a code and a new version need no new container.

## Not chosen

- **The rules with this process as their owner** (ADR 0032): they end with it. Docker takes the card of a container away about a second
  after its first process is gone, and for that second everything would be open.
- **A proxy instead of a network:** each program would have to be told, and those that cannot be told go past it.
- **A forwarder for names in the program:** one more thing that can stand still. A rule of the firewall is enough.

**Status:** Accepted
