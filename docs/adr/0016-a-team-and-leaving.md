# ADR 0016 — A team by invitation, and an account that goes for good

Date: 2026-12-27

## Context

Several people want to use one balance, and somebody who leaves ioGrid wants nothing to be left of
them. Both touch every service: a key of a colleague who has gone still spends the balance, and a
name stands in seven databases. ioGrid is open by invitation, so a team must not open it for everybody.

## Decision

**A team is a workspace with more than one member.** The roles are those that the services know:
one owner, admins, members. Somebody gives and takes only roles below their own, so nobody raises
themself, and the owner cannot leave. All changes of one team come one after the other: each holds the
row of the workspace first.

**Nobody is put into a team.** An address is asked in. Whoever has no account comes in with the first
sign-in; whoever has one says yes first, and nobody hears whether an address has an account. An
invitation counts as one to ioGrid as well, with limits: 20 people in a team, 10 invitations in 30
days for one owner, over all of the teams. An owner who was brought by a team cannot open ioGrid
for others, or ten would bring a hundred, without an end.

**Keys go with whoever made them.** `identity-svc` writes down who makes a key before the key is given
out, and says which ones have to end. `gateway-bff` ends them in the call that takes somebody out, and
looks every two minutes for those where that did not work. Every service asks for a key
again after five seconds at most.

**An account goes in seven days.** Until then nothing changes, and one press keeps it. It is refused,
with a word that the page explains, while an order runs, a payment is on its way in or out, a card is
charged each month, or others use a workspace. The balance can be given up: exactly the amount that was
shown. All of that is looked at once more on the last day; what stands in the way then holds it.

**A saga, orchestrated by `gateway-bff`, with its state in `identity-svc`:** look, begin (from here on
there is no way back), end everything in the other services, erase the person in `identity-svc`, and ten
minutes later end everything once more, for what was on its way meanwhile. Each step can be repeated;
one replica at a time has an account, for ten minutes. A service that is away stops the round, never the
account: the next round goes on. A two-phase commit over seven databases was the other way, and none of
them would answer while one is away.

| Service | What it does | What stays, under a number and with no name |
|---|---|---|
| `billing-svc` | ends the keys, stops payouts, forgets the open asks for a wallet | what was charged, earned and paid, with its wallets: the law wants it |
| `build-gateway` | ends phones, builds and links, deletes files, logs, settings | what a build cost |
| `workloads-svc` | cancels what runs, empties the orders | how much, how long, on what kind of computer |
| `providers-svc` | gives the computers back, forgets names, addresses, places, hours | which computer it was |
| `vpn-svc` | ends the connections | how much went through |
| `identity-svc` | deletes the person | the number, so that it is never somebody else's |
| `web` | deletes its own row within two hours | nothing |

A test in each service reads the names of the tables from the database and fails for one that still
knows the person, or that nobody has thought about. So a new table is found on the day it is added.

## Consequences

- `identity-svc` has to run before `gateway-bff`: without it nobody can make a key.
- Keys from before have no maker. An owner looks at them when somebody goes; the page says so.
- We write no mail about an invitation yet. The page tells the owner to say it to the colleague.
