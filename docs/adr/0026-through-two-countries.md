# 0026 - The VPN through two countries: in at one computer, out at another

Date: 2026-12-31. Refs #1133.

**It has run with the app's own code on Linux through real computers of the network, and not on an iPhone yet.**

## Context

One computer between the phone and the internet sees two things: the address of the phone and the servers that it reaches. In a network whose computers belong to many people that is one person who could know both.

## Decision

1. **A WireGuard connection inside another, made in the phone.** The outer one goes to the first computer, the inner one through it to the second. The first computer sees the phone and that it speaks WireGuard with the second one. The second one sees the first and where the traffic goes.
2. **The computers of the network do nothing new.** For the first one it is ordinary UDP traffic of a customer to a public address; its rules for that hold ([egress](../../daemon/crates/routing/src/egress.rs)). So it works with every computer that shares its connection today.
3. **A key of its own for each of the two, and a third one for a way through one computer.** With one key, two computers that compare their lists would find the same phone in both, and an exit would know a phone again that it has had before without the first computer. For the same reason our server tells a computer the number of the connection and not that of the customer.
4. **The exit never hears from the phone itself.** At every change the exit of before is forgotten first, then the way in changes, then the new exit is named; when a step fails, nobody is named. While there is a way in, no socket of the phone is open for the inner connection. An end that was heard or named behind the first computer keeps that mark, so what is still under way in WireGuard is not sent out of the phone itself after the way in has gone. The tests look at it from the side of the exit, also while settings and network change all the time.
5. **When there is no first computer, there is no VPN.** The app says so. It does not go straight on by itself, because the person has asked for something else: from the moment of the wish the tunnel leads nowhere until there are two computers. The switch counts at once, also while the VPN is on its way: whoever leaves the app after it would otherwise go on with one computer for hours. In the other direction the two go on until there is a way through one. If our server gives none, the tunnel takes the one of before, which is good for a day.
6. **The app chooses the first computer**: one of the large crossings near the phone, in another country than the exit. It names six, because the tunnel may have to do with them for a day without the app. When the connection dies or does not begin, the next one is taken, because the phone cannot tell which of the two has gone.
7. **What goes through counts at both computers**, because both carry it. So the free 2 GB are used twice as fast, and the switch says that it counts twice.

The code is one package in Go beside WireGuard's own (`WireGuardKitGo/entry`): a network card in memory for the outer device, a network for the inner one that packs its datagrams into UDP over IPv4. The settings travel in one text with those of WireGuard, so every way in which iOS starts or changes a tunnel carries both.

The largest packet of the tunnel stays 1,280 bytes. With both layers it is 1,404 bytes over IPv4 and 1,424 over IPv6, which fits through ordinary networks in one piece.

## Measured

| | |
|---|---|
| In at Zurich, out at Tokyo, from a server in Europe | first answer after 2.6 s; packets of 1,280 bytes there and back in 335 ms |
| In at London, out in California | 1.9 s; 266 ms |
| What the internet sees | the exit, not the entry |

## What it does not do

- **Our server knows both computers and the phone**, because it names them to each other. It keeps which computer a phone was connected to and how much went through, and not where to.
- **Somebody who watches both computers at once** can tell from the time and the size of the packets that they belong together. No way through two computers prevents that. The same goes for an owner of both: our server does not look at whose they are.
- **It has IPv4 alone behind the first computer**, as the VPN has everywhere.

## Not taken

- **The first computer passes the traffic on by a rule of ours.** It would save one layer, but every computer would need a new version, and the first one would hold a secret about the second.
- **The same two computers for everybody**, as some services have it. Here nearly every pair of countries is possible.
