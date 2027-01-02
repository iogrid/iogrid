# ADR 0033 — "Share my internet": a home is a place of the VPN

Date: 2027-01-01. Refs #1211. Builds on [ADR 0024](./0024-the-vpn-on-the-direct-way.md) (the direct way),
[ADR 0020](./0020-the-vpn-through-ones-own-home.md) (where the VPN is not offered) and
[ADR 0011](./0011-a-mac-joins-without-the-terminal.md) (the owner's switches). The messages:
[`vpn-way-v1.md`, section 7](../contracts/vpn-way-v1.md).

**Changed by [ADR 0038](./0038-every-service-goes-directly.md):** our server passes on no packets of a guest any more. Where this text says "through us", there is
no way, also for a guest who hides, until another computer can pass on what it cannot read.

Two words here: the **owner** has the computer and the line, a **guest** is somebody at the VPN who goes out through that home.

## Context

All places of the VPN are machines of ours in data centers. Some websites work only from a home. Whoever has the VPN on a computer
should be able to switch on "Share my internet", and then that home is a place for others.

There are two ways into the internet in our program:

| | Our machines today | One's own home (ADR 0024) |
|---|---|---|
| Where it runs | Linux, as administrator, with an open port | Linux, Windows, macOS, as an ordinary program |
| Behind a home's router | no | yes: direct where the router allows it, else through our server |
| Whose traffic | anybody's | the owner's own devices only |

The second one has everything that a home needs. What is missing is that it knows strangers.

## Decision

1. **The direct way gets a second kind of visitor, the guest.** The same line to our server, the same introduction, the same tunnel that
   ends inside the program. The app at the other end uses the library that is there (`vpn/way`). *Pattern: rendezvous with a
   relay as graceful degradation, as in ADR 0024; one engine and two policies, no second engine.*
2. **A yes of its own.** "Share my internet" is neither `share_connection`, which was given for other things and is on at our own
   machines, nor the yes to one's own devices. It is a file at the computer. Only the owner at the computer writes yes: with a click on the
   page that the program shows itself (`127.0.0.1:7777/connect`), or with `iogridd configure --share-my-internet yes`. The website sends that
   page the wish, in an address. The program does nothing then but show what sharing means, in its own words and with the numbers that
   would count, and ask. Higher limits than before are a new yes. An update never says it, and a computer that gets a new owner begins with no.
   *Pattern: the consent is given at the trust boundary, to the side that acts on it.*
3. **Everybody who may say no can say it, and it counts at once.** The owner at the computer, the owner on the website, an administrator,
   and the computer itself when it waits. What is open ends with it. Our server can switch off and never on. *Pattern: fail closed.*
4. **The guard is at the computer and has the last word.** `EgressGuard` gets a third kind, the guest, and it is the strictest one: see the
   table below. Our server asks first, and nothing relies on that.
5. **No attack and no scan goes out.** Each guest has limits, and all guests together have them as well, because a router at home
   holds only a few thousand connections. The numbers stand below. A page with a hundred pictures stays below them, a scan does
   not. *Pattern: token bucket.*
6. **A home stays a home.** At most 20 Mbit/s and 100 GB in a month, and five guests, until the owner says otherwise. While the line is
   needed in the home, guests go slower. While they are active the program asks a server twice a second how long a small packet takes.
   When that takes 30 ms longer than in quiet times, or nothing comes back, they get a third less, again and again, down to
   16 KB/s. Otherwise it grows by a tenth a step. *Pattern: less than best effort, as LEDBAT (RFC 6817).* So it sees everybody
   in the home, not only this computer. What comes for a guest and is thrown away has used the line too, so it counts in the speed and
   in the month. Who still sends more than twice what gets through after five seconds does not listen, and the guest's port is closed.
   What he sends then still comes to the home's router until he stops: nobody at home can prevent that, and the owner reads it before
   the yes.
7. **Only on the home's own network and on the charger.** The network is remembered by its router (the hardware address) at the moment of the
   yes. In any other network, on a phone's hotspot and on a battery it waits, and goes on by itself when it is back. A network whose
   router cannot be recognised is none. Another network is noticed at once when the computer's own address is another one or it has
   slept, and else within 15 seconds. A look that hangs keeps nobody: after 3 seconds the home is closed, and a no counts at once
   meanwhile. The owner's page says why it waits.
8. **Where the VPN is not offered, no home is a place.** The one list of ADR 0020, point 8 (`shared/ownhome`). Here the country has to be
   known: a computer whose country we do not know does not share. And people ask for a home: a computer whose internet connection
   counts as one of a data center (`shared/uplink`) gets no guests. One that nobody can tell gets them.
9. **Whoever shares has the month of the VPN for nothing.** When a home of an account was there for 24 hours in the last seven days, the
   account's month costs 0, one in 30 days. It is the month of [ADR 0004, section 10](./0004-paying-for-builds.md#10-a-month-of-the-vpn), bought the same way with the same code, and it
   stays when the home goes. No second pass, and no payout.
   *Time counts only while the home was really open.* Our server visits it as a guest of its own and opens the page of a large website there,
   whose certificate nobody at the home can make up: when it opens, and then again after three to six hours, at no time that
   somebody could know. So an honest home to which nobody came has its time, also that before the first visit, up to an hour. After a
   visit that did not get out nothing counts until one does; we come again after a minute, then after two, and every ten in
   the end. A full home has no place for a visit: there a guest who has stayed for five minutes is as good.
   *Each hour counts once for a computer and once for a line.* Homes behind the same address share the time, and so do the computers of one
   account. Ten accounts on one machine have the time of one home between them. So do ten honest homes behind one address, as
   in a student hostel; for them the month takes longer, and that is the price. The address is the one that our own edge has
   seen, never one that a caller names; it is kept in memory as long as the line stands, and written nowhere. Where the entry in front
   does not pass it on, all lines look the same: then no hour counts for anybody, and the log says so, because a guess would give ten
   accounts on one machine ten months or take an honest home's time away. *Pattern: an active health check, and a quota for each shared resource.*
10. **The guest's credential is a connection like any other.** Whoever may connect today may here: the same key, the same free share, the same
    stop by an administrator. It is a row of `vpn_sessions` and lasts a day. One customer has three at the same time, and a fourth ends
    the oldest: else one person could hold every place of every home. It stays at the home that it was made for: no failover brings it to
    another one, so its row always says where the guest was.
11. **Behind a switch of our server, `VPN_HOMES`, that is off.** Until it is on, no home is brought to anybody, whatever its owner has said.
    Beside it stands whose computers may be one, `VPN_HOMES_OF`: some accounts, or `all`. Empty is nobody, so the first homes are our own.
    The website reads the same one. Before, `/connect` says "Not open yet" and `/terms` has the text of 28 December. Nobody is asked about the
    new one: what it says of guests is read before the yes to them.
12. **A guest hides from the home.** The owner can see which addresses are visited. Together with the guest's own address that would say who
    visits them, and nobody can know in whose home he comes out. So the app sends a guest through our server by default: the owner sees what is
    visited and not by whom, we see who it is and not what is visited, and neither can find out the other half alone. It is an exception to
    the rule that everything goes directly, made for the one case in which the other end is a stranger. It costs little: see below. *Pattern: a relay as
    a separation of knowledge, as in Oblivious HTTP (RFC 9458).* When our server is not there, there is no way; it never falls back to the
    direct one.
13. **The device lets in only what answers it.** The home's own program sends a guest nothing else, but the program runs on a stranger's
    computer and he can change it. So `vpn/way` looks at each packet behind WireGuard, on a phone as on a computer, and also where the
    home is one's own: nobody in the home's network can begin anything with the device. For TCP it keeps no list, because a connection
    may be silent for hours: what begins one stays out. *Pattern: a stateful firewall for datagrams, a stateless one for TCP.*

For CAP: as in ADR 0024, a tunnel that stands goes on without our server for 15 minutes, and a new one needs us. A no of the owner at the
computer needs nobody.

## What can never go out of a home for a guest

| What | How it is held |
|---|---|
| This computer, the home's network, its router, other private networks, carriers' inside, multicast | the guard of today, unchanged: refused unless public, and refused while the home's own address is not known |
| The home's own address and its neighbours | the guard of today (`/24`) |
| IPv6 | the guard of today |
| Our own server | new for guests: whatever the way they came |
| The other places of our VPN | new for guests: the one port that those machines have open, 51820, is closed to every address. So no home has to be told where they all are |
| Mail: 25, 465, 587, 2525 | 25 as today, the others new for guests. Ports for reading mail (110, 143, 993, 995) are not open either: whoever reads mail in the browser can |
| Everything that no browser and no app needs | new: a short list of ports for TCP. For datagrams the ports below 1024 are closed but for time, QUIC, encrypted names and calls over Wi-Fi. Plain names (53) are asked of the home's program and of nobody else |
| Remote control (SSH, Telnet, RDP, VNC), file shares, databases | not in that list |
| Hosts on the lists of `antiabuse-svc`: fraud (PhishTank, and Destroylist under its MIT License) and what we have closed ourselves (`BLOCK_DOMAINS`) | the filter of this computer, asked for each name, each connection and the first datagram to somebody. The computer has them whole, so nobody is asked where a guest goes: while sharing is on it asks `vpn-svc` every five minutes whether they are still the same. **Without them, or when they are older than two days, it lets in nobody, and those who are there are out.** Both lists of fraud count: when one is missing or nearly empty there is no new list, and the age is that of the older one. A host is on it or it is not: a fraud page on a host that many others share (a big cloud's storage, a place for everybody's pages) stays open, because closing it would close them all. A name that an app asks encrypted passes the lists of names; addresses and ports hold then |
| A false sender, other protocols, `ping`, packets in pieces | there is no way for them: each connection goes on through a socket of the program |

**How much**, so that a scan and an attack stay small:

| | One guest | All guests |
|---|---|---|
| New connections | 120 at once, then 10 a second | 300, then 30 |
| Those that nobody answers | 60, then one in 4 seconds | 120, then one in 2 seconds |
| Questions for names | 300, then 20 a second | 600, then 60 |
| Names that are looked up at the same time | 8, and fewer where more than 16 may come: the places of one are never taken by another | 128 |
| Open at the same time | 200, and 64 to one address | 1,000, and 128 to one address |
| Datagrams to somebody who has not answered | 32, then 1,024 for each answer | |

## Who sees what

| Who | sees | does not see |
|---|---|---|
| The **owner** | how many guests there are, how much went through, whether straight or through us. Whoever knows how to look at their own line can see which addresses are visited, and the address of a guest who does not hide. All who use our app do | the guest's number, name or device, and the address of whoever hides; what is encrypted (https); which names are asked for, when the app asks them encrypted, as the iPhone app always does. The name that a website is greeted with stays open unless the browser hides it |
| The **guest** | the home's address, as every website they visit | the owner's name, the computer, the addresses inside the home, and which names exist there: each has the answer of a name that nobody has, and no sooner. What a guest can recognise is the key of the home's tunnel, which stays the same: whoever comes twice may see that it is the same home |
| **ioGrid** | which VPN number used which computer, from when to when, and how many bytes | what is visited: that never comes to us, and what passes through us is sealed between the two ends |
| **A website** | the home's address | the guest's |

**What hiding costs,** measured in the made-up world (`TestWhatHidingCosts` in `e2e/vpn-direct`), with 40 ms between guest and home and 30 ms from each of
them to our server and back, one connection, Mbit/s:

| The home's line | What the owner allows | Straight | Hidden | Cost | There and back |
|---|---|---|---|---|---|
| 10 | 20 | 8.7 | 9.0 | none | 43 to 64 ms |
| 20 | 20 | 17.6 | 17.8 | none | 43 to 63 ms |
| 50 | 20 | 19.4 | 18.5 | 4 % | 43 to 63 ms |
| 100 | 20 | 18.8 | 18.5 | 1 % | 42 to 63 ms |
| 50 | 1000 | 42.0 | 23.3 | 44 % | 42 to 63 ms |
| 100 | 1000 | 88.5 | 23.3 | 74 % | 42 to 63 ms |

An owner allows 20 Mbit/s unless they say otherwise, and our server passes on 25 for one tunnel. So at nearly every home it costs 20 ms and no speed, and
only where an owner allows much more it costs a part of that. The other side of it: all of that goes over the line of our server. At 400 Mbit/s for
all, 20 guests at full speed fill it. `vpn_way_relayed_bytes_total{for="hidden"}` says how much it is, and that line has to grow
before the number of guests does.

## After a complaint

A letter about a line comes to its owner. Who was it?

- **What we can say:** which VPN numbers had a connection through this computer at that time. That stands in `vpn_sessions` already, and nothing new
  is written down. With several guests at once it is all of them and not the one.
- **For how long: 31 days,** the time after which the link between number and connection is cut today. The rows are needed for so long
  to count a month's free share, and a letter mostly comes within that time. Longer would need a reason of its own.
  A guest who has the number deleted ([ADR 0004](0004-paying-for-builds.md), section 10) cuts it earlier: their connections end at once,
  and the rows then say only that somebody was there.
- **What we do:** the number is stopped, for all places. The owner gets in writing that the address was used by others through us at that time.
- **What we cannot say:** what was visited. Nobody writes it down, neither here nor at the computer.

## What somebody could do

| Who | can | cannot |
|---|---|---|
| A guest who means ill | visit what a browser can, with the home's address, until their number is stopped; use up what the owner has allowed | reach the home, scan, send mail, flood somebody, or take more than the owner allows |
| An owner who means ill | see which addresses are visited, cut or slow the line, answer names falsely, as the owner of any Wi-Fi can | read or change https; learn who the guest is from us; open a connection to the guest's device, or send it a datagram that it has not asked for (13) |
| An owner who wants the free month for nothing | let our visits out and not the guests, if they can tell them apart: a visit looks like any guest, but it always comes through us and is short. They win no more than an honest home at that line | count an hour twice, with more accounts or more computers; have a closed home counted |
| Somebody who steals the owner's sign-in on the website, or changes what the website shows | switch sharing off; bring the owner's browser to the question at the computer | switch it on, or raise the limits: that needs a click there, under the program's own words |
| A false answer of our server | bring a guest whom we should not have brought | get past the guard: it asks nobody |
| Somebody at the line to our server | nothing: the tunnel is between two keys that never leave the ends | |

## The routers

Measured for a guest with made-up routers (`TestRoutersForAGuest` in `e2e/vpn-direct`), five connections each, the first byte after about 300 ms:

| The home's router | The guest in a usual Wi-Fi | Mobile, one port | Mobile with IPv6 | Mobile, a new port for everybody | No datagrams (some companies) |
|---|---|---|---|---|---|
| opens a port when asked (most at home) | straight | straight | straight | straight | through us |
| does not | straight | straight | through us | through us | through us |
| does not, and has IPv6 | straight | straight | straight | through us | through us |
| gives a new port to everybody | through us | straight | through us | through us | through us |

The owner's own devices do better in some of these cells: for them an end opens many sockets and tries many ports of the other one. For guests
it does not, because from a home that looks like a scan, and a guest could name somebody else's address as the own one.

What does not go straight goes through our server: every byte comes in and goes out there once, at most 25 Mbit/s for one tunnel and
400 Mbit/s for all. Sixteen busy tunnels fill that. A home that can only be reached through us is offered last. The table is about a guest who does not
hide. Whoever does goes through us at every router, and that works wherever a website opens.

## What is not done

- **No payment.** Nobody earns with it, and no page says so.
- **Phones do not share.** Only computers do.
- **Only the iPhone app goes to a home,** from version 2.6. The apps for computers and for Android and the website's list of places come in their own
  work. The list of places has its own decision on what counts as a home (#1212).
- **No switch to go directly.** The iPhone app always hides.
- **No picture of a real day.** It runs in the tests of a made-up world. A home of ours comes first, with a phone of ours, for a day.
- **No second line, no IPv6, no port of a guest that is open to the outside.** Nobody from the internet can begin to speak to a guest.

**Status:** Accepted
