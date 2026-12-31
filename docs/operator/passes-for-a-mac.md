# Passes for a Mac

An iPhone whose person has no Mac finds one by itself at `POST /v1/sign-in-help/find` of `program-gateway`, when it brings a good ticket or a good pass ([the contract, section 3](../contracts/sign-in-help-find-v1.md#3-the-ticket-and-the-pass)). The ticket is one secret that every app of a test version has. A pass is made for one iPhone and is good for an hour: the server of the app that asks signs it, and we check it with the public key of that server. **Without a key in the setting no pass is taken.** That is so after the roll-out.

| Setting in `build-gateway-config` | |
|---|---|
| `SIGN_IN_HELP_FIND_PASS_KEYS` | the public keys: one, or two with a space between them while they change. 43 letters each. Empty or wrong: no pass is taken |
| `SIGN_IN_HELP_FIND_SEATS_A_DAY` | how many iPhones that we do not know may come with a pass within 24 hours, all together. 100 without it. Wrong: no pass is taken |
| `SIGN_IN_HELP_FIND_TICKETS` | the old tickets, as before. Both kinds count, until this one is empty |

Set them in the installation's own overlay, never in this repository. `program-gateway` reads them when it starts, so after each change: `kubectl -n iogrid rollout restart deploy/program-gateway`. A wrong value is one line in its log at the start, `no pass for a Mac is taken: a setting is wrong`, with the name of the setting and never with what stands there. Everything else goes on.

The two keys in `internal/signinhelp/testdata/passes.json` are for our tests, and other people know their private halves. The program takes neither of them, and also no row of zeros or another of the few keys with which everybody can sign: then the setting is wrong, and no pass is taken.

## Switching it on

**Before that:** a pass lets everybody in who has the app, and not only the people of a test. Read [what is still open](../contracts/sign-in-help-find-v1.md#9-before-everybody-gets-a-mac), points 2 to 4, and decide whether that is good enough for so many.

1. Roll out this version of `program-gateway`, until every pod is new. Nothing changes for anybody. Not while a dump of the database runs: at its very first start it changes one table, and until the dump is over the new pod waits, and so does every iPhone that looks for a Mac. Later starts do not wait.
2. Get the public key of the app that asks, on a way on which nobody else can put another one in its place. Put it into `SIGN_IN_HELP_FIND_PASS_KEYS`, leave `SIGN_IN_HELP_FIND_TICKETS` as it is, and restart.
3. Tell the people of the app: we take both. Then they let the app bring passes.
4. The proof: `iogrid_help_find_brought_total{what="pass",step="good"}` at `/metrics` goes up.

**The old ticket goes** when `iogrid_help_find_brought_total{what="ticket"}` has stood still for some days: empty `SIGN_IN_HELP_FIND_TICKETS`, and restart. Who came with it once keeps his Mac, as long as a key stands in the other setting.

**The way back:** empty `SIGN_IN_HELP_FIND_PASS_KEYS`, and restart. As long as a ticket stands in its setting, the tickets go on, and so does everybody who came with a pass before. An older image works with the same database.

## When the key changes

1. We get the new public key, and take both: `<new> <old>`. Restart, and tell them.
2. They begin to sign with the new one, and tell us the hour from which on.
3. **Two hours after that hour, and not before,** we take the old one out. Until then people have good passes of it.

When somebody else has their private key: take its public key out **at once**. Each app fetches a new pass with its next link. When no key and no ticket is left then, nobody finds a Mac, also not who has found one before, until the new key is there.

## When the alarm comes: the new iPhones of a day are used up

It stands on `Today` of the administrator view, and one mail about it goes out, some minutes after the last free one is taken. From then on every new iPhone hears `none_free`, the same as when no Mac is there. The iPhones that came before go on. It ends by itself, when the first of the new ones are a day old. While it stays full there is one alarm for each day (UTC).

**Tell the people of the app on the same day.** They do not see how many of their passes came to us, and those whom we refuse only see that no Mac is free.

Is it many people, or one? In the database of `build-gateway`, the seats that came last, and how many iPhones came with each. A seat is the same app on the same iPhone; what stands there is only its SHA-256:

```sql
SELECT encode(seat_hash, 'hex') AS seat, count(*) AS iphones, min(came_at) AS first, max(came_at) AS last
FROM sign_in_help_seats GROUP BY seat_hash ORDER BY first DESC LIMIT 100;
```

- **People are coming:** put a higher number into `SIGN_IN_HELP_FIND_SEATS_A_DAY`, and restart. Look first how many Macs are there for them.
- **One person makes many seats** (they come evenly, or in one burst at night): leave the number as it is. It holds. Ask the people of the app whether they gave out so many.
- **One seat does harm:** lock it. This also takes the iPhones that came with it in the last 30 days off the list (which ones came before that, nobody knows any more), and it leaves nothing but the locked seat. Run it twice: one more may have come at the very moment of the first time.

```sql
WITH locked AS (INSERT INTO sign_in_help_locked_seats VALUES (decode('<seat>', 'hex')) ON CONFLICT DO NOTHING),
     its AS (DELETE FROM sign_in_help_seats WHERE seat_hash = decode('<seat>', 'hex') RETURNING phone_hash)
DELETE FROM sign_in_help_phones WHERE phone_hash IN (SELECT phone_hash FROM its);
```

To let it in again: `DELETE FROM sign_in_help_locked_seats WHERE seat_hash = decode('<seat>', 'hex')`. It counts after a minute at most.

**What locking a seat does not do:**

- **It takes no Mac away.** It only ends the search for one. An iPhone that has a Mac goes on asking it, until the owner of that Mac removes it on his page, or it has not asked for 30 days. We cannot tell the Mac.
- **It does not stop the old ticket.** As long as `SIGN_IN_HELP_FIND_TICKETS` has one, whoever knows that ticket comes in with it, also an iPhone of a locked seat: a ticket has no seat.
- **It does not stop the person.** The app, removed and installed again, has a new seat. Then only the number of new ones for a day holds.

## Our numbers

The iPhone gets the same answer whatever was wrong. Only `iogrid_help_find_brought_total` at `/metrics` says it, with `what` (`ticket` or `pass`) and `step`. An iPhone that has a Mac already counts there too, and keeps its Mac whatever it brings.

| `step` | |
|---|---|
| `good` | the iPhone may have a Mac. Whether one was free is not said here |
| `refused` | a ticket: wrong, over, or used up |
| `length`, `form` | it is no pass |
| `signature` | of none of our keys. Many of them at once: the key has changed, or it stands in no setting yet |
| `time` | it is over, or good for more than two hours. Good passes of an hour never have that, so look at the clocks |
| `seat` | two other iPhones have come with its seat in 30 days, or one in the last 24 hours |
| `day` | the new iPhones of a day are used up |
| `locked` | its seat is locked |
| `often` | more than 30 questions with its seat came within a minute: somebody sends one pass again and again. It takes nothing from others |
| `failed` | the database did not answer |

After `seat`, `day` or `locked` the program does not look into the database again for that seat until the minute is over, and counts each of its questions there.

One seat gets two places of a Mac in 30 days. After that we have forgotten its first iPhone, and it may bring another one. Who keeps all of them asking can so fill the five places of one Mac, on the 61st day at the earliest.

## What is kept

The SHA-256 of a seat stands beside that of the iPhone that came with it, for 30 days, and then it goes by itself. A locked one stays, alone, until somebody lets it in again. Neither a seat nor a pass is in a log, a number or a trace. The copies of the database that are kept for a restore still have a seat for as long as they are kept.
