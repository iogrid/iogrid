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
row of the workspace first. Only an owner or admin changes something in a workspace: `gateway-bff` asks for
the role in every call that is no question, and a test walks all of its routes as somebody who only looks, so
that a new route is found on the day it is added.

**A member reads whom to ask.** Who only looks gets the addresses of the owner and the admins, and of the others only that they are there:
a team can be people who do not know each other. Who runs the team sees all. The wallets of the balance and the open invitations are for the
owner and the admins too. Nobody reads who has opened a phone.

**Nobody is put into a team.** An address is asked in. Whoever has no account comes in with the first
sign-in; whoever has one says yes first, and nobody hears whether an address has an account. An
invitation counts as one to ioGrid as well, with limits: 20 people in a team, 10 invitations in 30
days for one owner, over all of the teams (table `asked_in`, which taking one back does not shorten). An
owner who was brought by a team (`invited_addresses.by_team`) cannot open ioGrid for others, or ten would
bring a hundred, without an end. The answer to such an owner is the same for each address: `opens` says it
of the team, before and after asking, and never whether this address may sign in.

**Taking an invitation back takes only the door that it opened.** Whoever ioGrid itself has invited keeps
theirs, and whoever has signed in stays. An operator who invites an address that a team has asked in makes
that invitation ioGrid's own.

**Whoever is taken out stays signed in.** Each service asks for the membership with each call, so nothing of
the team opens any more. What they have of their own is not the owner's to end.

**Keys go with whoever made them.** `identity-svc` writes down who makes a key before the key is given
out, and says which ones have to end, 500 at a time. `gateway-bff` ends them in the call that takes somebody
out, asks again until none is named, and looks every two minutes for those where that did not work. Every
service asks for a key again after five seconds at most. `identity-svc` does not forget a person who still has
a key (`keys_left`): its row is all that names both.

**An account goes in seven days.** Until then nothing changes, and one press keeps it. It is refused,
with a word that the page explains, while an order runs, a payment is on its way in or out, a card is
charged each month, or others use a workspace. The balance can be given up: exactly the amount that was
shown. All of that is looked at once more on the last day; what stands in the way then holds it. On that day a
computer of the person does too, as long as it works for somebody else: what it earns is written when that is
over, so it is not in the amount that was given up, and afterwards nobody could be paid.

**A saga, orchestrated by `gateway-bff`, with its state in `identity-svc`:** look, begin (from here on
there is no way back), end everything in the other services, erase the person in `identity-svc`, and ten
minutes later end everything once more, for what was on its way meanwhile. Each step can be repeated;
one replica at a time has an account, for ten minutes. It begins only while all of the services are ready
(`/readyz`), so that nothing stands half done for long. One that goes away after that stops the round, never
the account: the next round goes on. A two-phase commit over seven databases was the other way, and none of
them would answer while one is away.

**A program is over only when it is paid.** A build ends by itself; a program that stays runs until somebody stops
it. `build-gateway` leads its runs (ADR 0014), so it ends them itself, before `workloads-svc` empties its orders: a run
that only the queue has ended would look for another computer. It answers when each run is over and its hold is closed,
and only then forgets the program. Until that the answer is an error, and the next round asks again. While programs are
switched off it forgets those that are over, and refuses to forget one that is not.

**An old session writes nothing.** The cookie of the website is good for 30 days and a token of the API for
15 minutes, and both name the number. `gateway-bff` asks `identity-svc` for each person whether the account is
gone, and keeps the answer for 30 seconds; the website asks the same for its session. Then the answer is 401
`account_deleted`. While `identity-svc` is silent for longer than five minutes nothing can be changed (503), and
questions are answered.

**The website's own row goes last,** at the second look an hour apart, and only for an address that was given up
in `identity-svc`: it keeps the hash of each for 30 days (`gone_addresses`). That nobody knows an address proves
nothing: whoever has not signed in since the website asks `identity-svc` is known to the website alone, under the
id that their computers have.

**`DELETE /api/v1/me`, the call of before, deletes nothing:** it only marked the row, and left keys, computers
and files as they were. It answers 410 `moved` and names `POST /api/v1/me/leaving`, and so does the method
`DeleteAccount` of `identity-svc`.

| Service | What it does | What stays, under a number and with no name |
|---|---|---|
| `billing-svc` | ends the keys, stops payouts, forgets the open asks for a wallet. A hold for calls to AI ends by itself ten minutes after the last one, and pays the owner of the computer | what was charged, earned and paid, with its wallets: the law wants it |
| `build-gateway` | ends phones, builds, programs and links, deletes files, logs, settings. In the teams of others: the builds and programs that they ordered and the links that they made. `program-gateway` has the same database, and refuses the keys of a workspace that is closed | what a build cost; a phone of a team, which is the team's |
| `workloads-svc` | cancels what runs, also what they ordered in the teams of others, empties the orders; of their computers it forgets the address of the home, the country and the hours in which they were there | how much, how long, on what kind of computer |
| `providers-svc` | gives the computers back, forgets names, addresses, places, hours, and what a computer said about itself for AI | which computer it was |
| `vpn-svc` | ends the connections | how much went through |
| `identity-svc` | deletes the person | the number, so that it is never somebody else's |
| `telemetry-svc` | forgets that their address wants news of the status page | nothing |
| `antiabuse-svc` | nothing | records of checked connections, 90 days: they are kept against abuse, and that must not end with an account |
| `web` | deletes its own row within two hours | nothing |
| `admin` | nothing | who has signed in there: the operators, who need no account for it |

Not in the table, because it ends by itself: the events in the message broker, after 90 days at the longest, and
the counters and open sign-ins in Valkey, within a day.

A test in each service reads the names of the tables and of their columns from the database and fails for
one that still knows the person, or that nobody has thought about, and one more finds a service that has
tables and no such test. So a new table is found on the day it is added. `tests/startup` goes the whole way
with the real programs twice: for the owner of a team, and for a colleague with 520 keys.

## Consequences

- `identity-svc` has to run before `gateway-bff`: without it nobody can make a key. The other services that
  take part have to run before it too ([the order](../RUNBOOKS.md#a-team-and-deleting-an-account)).
- Keys from before have no maker. An owner looks at them when somebody goes; the page says how many there are
  and of which day the newest is, from the list of the keys (`no_maker`).
- We write no mail about an invitation yet. The page tells the owner to say it to the colleague.
