# The way of the VPN between one's own devices and one's own home, version 1

A phone or a laptop on the road opens a **WireGuard tunnel straight to its owner's computer at home**. Our server introduces the two ends to each other. It passes their encrypted packets on only while no direct way is open, and it can read neither the packets nor the addresses.
Why it is so: [ADR 0024](../adr/0024-the-vpn-on-the-direct-way.md). The tests of both ends read [`vpn-way-v1/vectors.json`](./vpn-way-v1/vectors.json); this text explains it.

| End | Code |
|---|---|
| The home's | `daemon/crates/home-vpn` |
| The device's | `vpn/way`, Go: for Linux, macOS and Windows as `vpn/cmd/iogrid-vpn`, for the iPhone app as a C library in `mobile/iphone/engine` |
| Ours | `coordinator/services/vpn-svc/way` |
| Both ends together, in a made-up world of routers | `e2e/vpn-direct` |

## 1. A device joins

| Call | Who | |
|---|---|---|
| `POST /internal/v1/vpn/accounts/{account}/device-codes` | our own services, for the owner's page | `201 {"code","expires_at"}`: works once, for 10 minutes, or until the next one of this account. The page asks for a sign-in of the last five minutes first |
| `POST /v1/vpn/devices` with `{"code","name","public_key"}` | the device | `201 {"device","name","credential"}`; `404`: no such code; `409`: ten devices already; `429`: ten wrong codes came from this internet address, then one more every six seconds. Good ones are not counted, and where the edge does not say the address nothing is |
| `GET /internal/v1/vpn/accounts/{account}/devices` | our own services | `devices`: name, last seen, here or not, directly or not; `homes`: the computers that are here; `not_offered_in`: countries |
| `DELETE /internal/v1/vpn/accounts/{account}/devices/{id}` | our own services | `204`; everything of the device ends at once |
| `POST /v1/vpn/sessions/home`; `GET …/accounts/{account}/shared`; `DELETE …/accounts/{account}/homes/{id}/guests` | | somebody else's home, section 7 |
| `DELETE /internal/v1/vpn/accounts/{account}` | our own services, when somebody leaves | `204`; all devices and codes of the account end at once. This route is there also while the rest is switched off |

The device makes its WireGuard key itself; the private half never leaves it. We keep the credential as a hash.

**Whose computer, and where.** A device is only ever brought to a computer of its own account, and to none in AE, BY, CN, IQ, IR, KP, MM, OM, RU or TM, or in a country that we do not know. `coordinator/shared/ownhome` decides that for this way and for that of [`vpn-v1`](./vpn-v1.md). It is asked when a home comes and once a minute after that, as is the list of devices. When a computer has moved to another account or into such a country, everything that goes through it ends. When nobody can answer, all stays as it is.

**Switched on** with `VPN_DIRECT=on` at vpn-svc; it is off. `VPN_DIRECT_STUN` names other STUN servers, `VPN_NOT_OFFERED_IN` other countries. The lines lie in the memory of the service, so it runs as exactly one pod (`infra/k8s/base/vpn-svc/hpa.yaml`). The edge passes the first two routes on already; while the switch is off they answer 404, and a computer asks again after five minutes. Still missing before anybody can use it: a page that shows the code, and a program for the device that people can install.

## 2. The line to our server

```
GET /v1/vpn/way HTTP/1.1
Upgrade: websocket
Sec-WebSocket-Protocol: iogrid-vpn-1
Authorization: Bearer <the computer's credential as for its other calls, or that of the device>
```

`401`: not known here. A device then stops and says so; a home tries again. `403`, `kind_not_allowed`: this computer was added for other work only, so it is no home; pairing it again changes nothing. This is asked again once a minute while a line stands: a home that may not be one any more hears `welcome` without a device, and its line ends. After every other end: again after 0.5 s, then 1, 2, 4 … 30 s, with a random half. We ask every 15 s whether the end is there (a ping); 40 s without a word end the line. A device that has sent something and heard nothing for 3 s asks whether we are there, and after 5 s more without an answer it opens a new line. An end that comes again takes the place of its older line.

**Text** is one JSON object with its kind in `t`. An end leaves out what it does not know.

| `t` | From | Fields | Meaning |
|---|---|---|---|
| `home` | home | `v` = 1, `key`, `version`, `lists`, `takes`, `only_guests`, `waits` | Its first words. `key` is its public WireGuard key. `lists` = true: its program refuses the names and the addresses on our lists (section 7). `takes`: how many guests it lets in now; none when it does not say so. `only_guests`: its owner has not said yes to the own devices, and they do not see this home. `waits`: its owner has said yes to guests and it lets in none now, because it runs on its `battery`, is `elsewhere`, has used up the `month`, is `paused`, has no `lists` of fraud and abuse that are young enough, or `looks` which network this is |
| `device` | device, guest | `v` = 1, `hide` | Its first words. `hide` = true: it keeps its address from the home (section 7), so that it comes through us says nothing about the home |
| `welcome` | us | `stun`; to a home `devices`, `guests`, perhaps `why` and `shares`, to a device `homes` | `devices`, `guests`: the ids of all that may come in; whoever is not among them is out at once, also directly. `why` = `not_offered`: this home is brought to nobody, because of where it stands. `shares` = true: a home that `takes` guests gets some; missing: we bring nobody to any home yet, or not to this one. `homes`: `[{"id","line"}]`, the computers that are here; `line` is another number for each new line of that computer. A `welcome` may come again at any time |
| `homes` | us → device | `homes` | It has changed |
| `connect` | device | `home`; without it the only one | Introduce me. It may come right behind the first words. Where its owner has several computers and has named none, a phone takes the one of last time, or else the first one by its `id`, and then stays there |
| `meet` | us → both | `conn`, `key`, `psk`; to the home `device` and `name`, or `device` and `guest` = true, to the device `home` | The introduction, section 3 |
| `no` | us → device | `why`: `home_away`, `refused`, `not_offered` | `not_offered`: the computer stands in one of the countries above |
| `no` | home | `conn`, `why` | It does not let this one in |
| `way` | home | `conn`, `direct` | For the owner's page |
| `removed` | us → home | `device` | Its owner has removed it, or the connection of this guest is over: end all of it |
| `takes` | home | `takes`, `only_guests`, `waits` | So many guests from now on, whether only they, and why none. Without `takes`, or 0: none, and those who are there are out |
| `stop` | us → home | | The owner has said no to guests on our website. The home ends them, writes the no down and says `stopped` |
| `stopped` | home | | It is written down. Until then a `takes` does not count |
| `gone` | us | `conn`, `why` = `removed` | This introduction has ended |

**Binary** is packets for the other end of an introduction: `conn` (4 bytes), then for each packet its length (2 bytes) and the packet; all numbers with the high byte first; at most 64 KB. We pass a message on only between the two ends of `conn`. Who sends more than 25 Mbit/s waits; nothing is thrown away for that. When 256 KB wait for a slow end, what comes then is lost, as on any line that is full.

A line that breaks says nothing about the direct way, which goes on without us. An end that comes back asks for a new introduction. A home lets the tunnel go on for 15 minutes without us, no longer: then a device that has been removed is out as well. The 15 minutes begin when the home notices that we are away, at most 40 s later. A device that has been removed is also forgotten: a home remembers the keys of 500.

**What a device reaches through its home** is decided by the one guard of iogridd, as in [`vpn-v1`](./vpn-v1.md): the public internet over IPv4, not the home's own network or address, and no port for mail. Our own pages open as well. The guard has to know the home's address for that. While we are silent it asks the public STUN servers instead, so that the 15 minutes are true.

## 3. An introduction

`conn` only grows. `psk` is 32 random bytes, new for each introduction. Both are WireGuard's: one peer, `key` as its public key, `psk` as its preshared key.

- **Each end remembers the other one's key at the first introduction** and refuses another one later. So our server can bring two ends together, but it cannot put itself in the place of one that is known.
- The device greets (WireGuard's first message). The older session goes on until the new one stands; the home keeps its keys 10 s longer.
- The way is chosen apart from the keys: packets of an older session may take the way of a newer introduction, in both directions. The home finds the session by the number in the packet, and only among those of the same device.

Inside the tunnel the home is `198.18.111.1`, the device `198.18.111.2`, the largest packet has 1280 bytes. The home answers questions for names at its address, port 53 of UDP. IPv4 only.

**The device lets in only answers**, whatever the home sends: packets to its own address in the tunnel, without options of IP. Of TCP those with `ACK`, or `RST` without `SYN`, and never in pieces. A datagram from an address and a port to which one went from the same port in the last three to six minutes; the later pieces of one have no port and come in. Of ICMP the echo that was asked for, and "not reachable" for such a datagram. So a home cannot begin anything with a device.

**Names.** The home asks the system of its computer, as every program there does. So a name goes where the names of that home go anyway, encrypted if its owner has set that up, and to no other company. The system tells IPv4 addresses and nothing else: a question of another kind gets an empty answer, a name that only the home knows is refused, and an address of the home is never given.

## 4. What the two ends say to each other

Beside WireGuard's packets, on the same socket or through us, each one sealed:

```
"iog1" | tag, 8 bytes | nonce, 24 bytes | XChaCha20-Poly1305(words), with "iog1" and the tag as further data
```

`HKDF-SHA256(secret: X25519 of the two WireGuard keys, salt: psk, info: "iogrid-vpn-1" + the home's public key + the device's public key)` gives 80 bytes: the key from the home to the device (32), that from the device to the home (32), and the two tags in the same order (8 each).

| Words | Bytes |
|---|---|
| Is this way open? | `1`, question (8 random bytes), since (4), number (4); then zeros up to the wanted length |
| Yes | `2`, question, the address the question came from |
| Here I am | `3`, since (4), number (4), flags (1; bit 0: hard, bit 1: many), count (1), that many addresses, 32 at most |
| Goodbye | `4` |

An address is 16 bytes, IPv4 as `::ffff:a.b.c.d`, and 2 bytes of port. No address: port 0.

- **since** is the second since 1970 in which this end came into its network. A higher one than before says: all that was known of me is gone, and I am where this comes from. The other end sends its next packet there already.
- **number** of a question grows with each question of this introduction. Each one counts once, in whatever order they come; one that is 4096 behind the highest is an old one. So a question that somebody on the way has kept does nothing when it is sent again.
- **number** of the addresses grows with each message; an older one that comes late is left out.
- **hard**: two STUN servers see two different ports, so the router gives a new one for each other end. **many**: this end has many sockets open for the other one now.
- A question is answered once, to where it came from.

## 5. Which way a packet goes

Each end decides for itself what it sends. Each question to an address is a random number that only the other end can read, so an answer shows that this very way is open in both directions.

| | |
|---|---|
| Which addresses | the computer's own, IPv4 and IPv6, without those of networks inside it (containers, virtual machines, other tunnels); a port that the router has opened (PCP, NAT-PMP, UPnP; the home); those that two STUN servers see (RFC 8489); those that the other end sees |
| A round | each address is asked at 0, 50, 150, 350, 750, 1550 and 3150 ms. A question from an unknown place is asked back at once |
| An unknown place | gets no more than three times the bytes that came from there, until it has answered (RFC 9000, section 8.1). So the first question back is a short one when a short one came. Whoever sends a question from a false address wins nothing by it |
| Taken | the quickest one through which a packet of full size comes. Later one that is a fifth and 10 ms quicker |
| In use | asked every 500 ms while packets go, else every 20 s |
| 1.2 s without an answer | packets go directly **and** through us; WireGuard drops the second copy |
| 3 s without an answer | only through us. A new round begins at once, then after 5, 10, 20, 40, 60 s |
| The device's network has changed | everything known is asked from there at once, a new line to us is opened; packets wait up to 2 s for a way |
| Only the list of addresses has changed | the way in use stays as long as the system sends its packets from the same address as before. Otherwise the network has changed |
| One end is hard, the other is not | after 0.7 s the hard one opens 256 sockets (at most a quarter of what the program may open), asks from all and says `many`; the other one then asks 1200 random ports of its address, 600 a second. They meet with 99 in 100. Again after 60 s |
| Both are hard, without IPv6; or a network without UDP | through us |

**Direct is not always the faster way.** We take it whenever it is open, and do not compare it with the way through us. Mostly it is quicker. When the two providers have a bad way between them it can be longer, and when that way loses packets, what the device sends is slower than through us: with 40 ms and 1 packet in 100 lost we measured 2.7 Mbit/s against 19.8 ([ADR 0024](../adr/0024-the-vpn-on-the-direct-way.md)). It stays the rule all the same: what goes directly passes no computer of ours, and does not end when we do.

## 6. What an owner is told

Before the yes: "Your own devices go into the internet through this computer. Websites then see the internet address of this home. For that each of your devices learns this address; nobody else gets it from us. Two public servers, of Google and Cloudflare, see that your computer and your device ask them for their own address, and nothing else."

**Who sees what**

| | Which addresses are visited | Whose device, from where |
|---|---|---|
| The owner of the home | is the same person | |
| We, on the direct way | no | the internet address of both ends while they are here; the account |
| We, while the packets go through us | no: they are sealed for the other end | the same, and how much |
| The home's internet provider | what it sees of every computer there: addresses, names that are not encrypted | that a tunnel stands, to which address |
| The network that the device is in | no | that a tunnel stands, to which address |
| The STUN servers | no | that this address asked |

We keep a device's name, its public key, the hash of its credential, when it was made and when it came last, until it is removed. Internet addresses and amounts stand in no table, no log and no trace, and there is no history of when it was used. The home keeps the device's id and public key.

## 7. Somebody else's home as the exit

Why it is so: [ADR 0033](../adr/0033-a-home-is-a-place-of-the-vpn.md). A **guest** is somebody at the VPN who goes out through a home that is not theirs. To the home's program it is a second kind of visitor on the same line: what sections 3 to 5 say holds for a guest as well, and the program of the device needs nothing new but a way to hide, which is at the end of this section.

**Switched on** with `VPN_HOMES=on` at vpn-svc, only together with `VPN_DIRECT`; it is off. While it is off a home may say `takes`, and nothing comes of it. While it is on, `GET /v1/vpn/regions` has `homes` beside `regions`: the countries in which a home has room now, as `["de","tr"]`. An app shows homes only when that is there. `own_home` = true stands there as well while `VPN_DIRECT` is on: an app offers somebody's own home only then. `VPN_HOMES_OF` names the accounts whose computers may be homes, or `all`; it is empty, which is nobody. To the computers of all others `welcome` says nothing of `shares`, and for them `…/shared` answers `404`, as while homes are off.

| Call | Who | |
|---|---|---|
| `POST /v1/vpn/sessions/home` with `{"api_key","client_public_key","region"}` | the app of the guest | `201 {"session_id","credential","region","expires_at","quota_state","your_address"}`. `region`: a country, two letters, or `auto` for anywhere. `your_address`: where the app comes from, as it sees itself before the VPN is on. It lets in whom `POST /v1/vpn/sessions/mobile` lets in, and refuses with the same answers; `503`, `no_provider`: no home has a place now |
| `GET /internal/v1/vpn/accounts/{account}/shared` | our own services | `homes`: `[{"id","takes","guests","waits"}]`, the computers that are here and whose owner shares; `not_offered_in`; `minutes`, `needs_minutes`, `days`, `enough`: how long the computers of this account were there for others in the last days, as it is counted below, and whether that gives the month for nothing |
| `DELETE /internal/v1/vpn/accounts/{account}/homes/{id}/guests` | our own services, for the owner's page | `204`: the owner shares no more. All guests are out at once. If the computer is away, it hears `stop` when it comes |

**The credential** is for the line of section 2, for this one home and for one day, and the guest's app shows it there as a device shows its own. We keep it as a hash, in a row beside that of the connection in `vpn_sessions`, until the connection is over. Whoever has the number deleted (`POST /v1/vpn/forget`) ends it with that, and the home hears it at once. One customer has three of them at the same time: a fourth ends the oldest at once, because a home has few places.

**What a guest is told:** one home, whose `id` is the number of the guest's own connection. So it never learns which computer it is, nor that two guests are at the same one. `GET /v1/vpn/sessions/{id}` and the list of a customer's connections leave the computer, its key and its addresses empty for a guest. `homes: []`: the home is away for a moment. `gone` with `removed`, or `401`: this connection is over, and the app asks for a new one. What it can recognise is the home's public key: it is the same for all guests and on every day.

**What a home is told:** `meet` with `guest` = true, the number of the connection as `device`, the guest's public key for this, and no name. The guest's app makes a new key for each connection if it does not want to be recognised. A home remembers no guest's key.

**Where nobody is brought:** to a home that stands in one of the countries of section 1, or in one that we do not know; whose owner has paused it; that an administrator has stopped; whose program does not say `lists` (`waits` is then `program`); whose internet connection counts as one of a data center (`waits` is then `datacenter`; one that nobody can tell is taken); that is full; or whose owner has said no on the website, until the computer has written that down. We look once a minute, and whatever is no longer so ends the guests who are there. We choose the one with the fewest guests; those last that were reached only through us, and after them those through which nobody has got out yet.

**What counts as time for others.** Our server itself comes as a guest now and then: `meet` with `guest` = true, like any other, through us and never on the direct way. It opens the page of a large website and goes again, after 15 seconds at the latest. Meanwhile it has one of the places, and the owner's page shows one guest more. Time counts from the yes on, once somebody has got out: such a visit, or a guest who stays for five minutes at a home that is full. Homes whose lines come from the same address (IPv6: the same /56) share it, and the computers of one account as well. This address we know as long as the line stands, and write it down nowhere.

**What the home decides alone:** whether it takes any, how many, and everything that a guest reaches. The guard of iogridd has a kind of its own for guests. Beside what is refused to customers and to the owner's own devices it refuses our own server, every port for mail, and all that no browser and no app needs; each guest has limits for new connections, for those that are open at once, and for targets that do not answer; an address on the lists of ioGrid is refused, for a connection as for the first datagram to somebody, and a name on them when somebody asks the home for it. Who asks for the name elsewhere, encrypted, reaches the address that it has: the home does not look into what goes through.

**Names.** The home answers questions for names as in section 3, so its owner could read them. It is the only one that answers plain questions: to port 53 of anybody else nothing goes, and the sender hears so (ICMP). A name that leads into the home has the same answer as one that nobody has, `NXDOMAIN`, and that one comes at a whole second after the question: else whoever tries names would learn what stands there. An app that does not want that asks a resolver itself, encrypted, through the tunnel: that is an ordinary connection to port 443 or 853. The iPhone app always does.

**Who sees what**

| | Which addresses are visited | Who the guest is |
|---|---|---|
| The owner of the home | yes, whoever knows how to look at the own line; not what is encrypted | of a guest who hides: nothing. Of another one on the direct way: the internet address; never a name or a number |
| We, on the direct way | no | the number of the customer, the computer, from when to when, and how much |
| We, while the packets go through us | no: they are sealed for the other end | the same |
| The home's internet provider | what it sees of every computer there | that a tunnel stands, on the direct way to which address |
| A website | is the one visited | the home's address |

**A guest hides from the home.** On the direct way the owner sees the guest's address *and* the addresses that are visited; through us the owner sees only the second, and we see only the first. So a guest goes through us by default, and an app that lets him go directly says before the first packet what the owner sees then. In `vpn/way` it is `Config.Hide`:

- The device says `hide`, tells the home none of its addresses, asks no STUN server and opens no socket for the direct way. What the home says of its own addresses it does not answer.
- If the way through us is not there, there is no way. It never falls back to the direct one.

What it costs stands in [ADR 0033](../adr/0033-a-home-is-a-place-of-the-vpn.md). One's own devices go directly as ever: nobody has to hide from his own home.

**Codes are counted** in `vpn_way_codes_total{is}`: `made`, `used`, `wrong`, `refused` (after too many wrong ones) and `full` (ten devices already). No account and no address stands there.

**What goes through us is counted** in `vpn_way_relayed_bytes_total{from,for}`, each message once: `from` = `home` or `device`, `for` = `own`, `guest`, `hidden` or `visit`. On the wire each byte is there twice, in and out. It is the sum of all, with no number of a customer.
