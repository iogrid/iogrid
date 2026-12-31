# 0025 - A second key for each VPN connection, against a quantum computer of the future

Date: 2026-12-31. Refs #1132.

**It has run with the real WireGuard of the computer's program on both ends, and the numbers of the app's tests are closed by one library and opened by another.** No phone has connected with it yet.

## Context

WireGuard agrees on its keys with X25519. No computer of today opens that. A large quantum computer would, and it would also open what somebody has recorded years before. Whoever records the traffic between a phone and an exit today can wait. The best VPN services have closed this door, so ours does too.

WireGuard has a place for it: a preshared key of 32 bytes that goes into its own agreement. As long as that key is secret, a recording stays closed even when X25519 is open. It says nothing about how both ends get such a key.

## Decision

1. **The phone makes a new ML-KEM-768 key (FIPS 203) for each connection** and sends the public half (1,184 bytes) with its request. The exit computer closes a secret with it and sends that back (1,088 bytes). Both know the secret then and nobody else does. Pattern: key encapsulation, and hybrid: the second key is added to WireGuard's own and replaces nothing. If ML-KEM or our use of it were broken, a connection would be as secret as it is today.
2. **WireGuard's preshared key is SHA-256 of a fixed line, the secret, the exit's WireGuard key and the phone's.** So it is good for these two ends alone, and an answer that is given to another phone leads nowhere.
3. **Our server passes both halves on and learns nothing from them**: they are public by their nature. It keeps the question until the answer is there, and both leave the database in the moment in which the phone gets its answer. When our server is stopped in that very moment they stay in the row, and nobody can do anything with them: the phone alone had the other half, in its memory. What stays is one bit: this connection has a second key.
4. **It costs no additional round trip.** The answer travels with the exit's "I have let this phone in", for which the request waits anyway, for up to 3 s when there is a question. An exit that does not listen just then costs the phone these 3 s, and the connection has no second key. So the exit listens again at once after each new phone.
5. **Either both ends have it or neither**, as far as our server knows: the question is closed exactly once, in the database, together with its answer. An exit that is late is refused, asks again at once, hears that there is no question any more and lets the phone in without. An exit or a phone of an older version does not know the fields and connects as before.
6. **A new connection waits at the exit beside the old one until the phone uses it.** The first word of a phone does not say which second key it has: WireGuard mixes that in later. So each connection that the exit has for this phone answers, the phone takes the answer that fits, and its first packet decides. Until then the exit says nothing by itself, because a phone would take that for a sign of life. Two things follow:
   - The answer can get lost on its way to the phone. Then the old connection goes on.
   - Anybody who knows the public key of a phone can ask our server for a connection in its name, and every exit that the phone has used knows it. That cuts nobody: without the private key nobody can use the connection. At most four wait.
7. **The secret is in memory only**, at both ends. When the exit's program starts anew it does not know the second keys of before and lets nobody in without one that should have one. The phone notices the silence after 25 to 29 s and asks for a new connection by itself, as it does when a computer goes off. Without a second key it would be back after 15 to 20 s: that is what a restart costs more.
8. **The app says it only where it is so**, for the connection that is there and as far as its exit, under "What websites see".

For CAP: the bind stays consistent (one row, one transaction); a second key gives way to a connection that comes about.

## The libraries

The phone uses Apple's CryptoKit, which has ML-KEM from iOS 26 on. An older iPhone asks nothing. The computer uses `ml-kem` of the RustCrypto project, in plain Rust for all three systems. **Nobody outside that project has audited it**, as it says itself. That is acceptable here only because of point 1. Both ends take their random numbers from the operating system.

## What it does not do

- **It does not prove who the other end is.** That the exit is the right one still rests on WireGuard's keys, which our server names to both ends. A quantum computer would have to be there at the moment of the connection to pretend, a recording is no use for that. It also means what was true before: whoever controls our server can name a wrong exit.
- **It does not hide who was there.** The first word of WireGuard holds the public key of the phone, closed with X25519 alone. A quantum computer that opens a recording sees which phone was connected to which exit, and nothing of what went through.
- **It ends at the exit.** From there to the website the connection is as safe as the website makes it.
- **The VPN through one's own home on the direct way** ([ADR 0024](./0024-the-vpn-on-the-direct-way.md)) and the one through our server ([ADR 0020](./0020-the-vpn-through-ones-own-home.md)) do not have it yet.

## Not taken

- **An exchange inside the finished tunnel**, as other services do it. It needs a second handshake, so a moment in which the tunnel has none or the phone waits longer. We have a way for the two public halves that is open before the tunnel is.
- **A second, much older method beside ML-KEM** (Classic McEliece). Its public key has 260 kB and more, for each connection of a phone on mobile data. X25519 is the second leg already.
- **One key for a phone that lasts.** The recording of a year would hang on one secret.
