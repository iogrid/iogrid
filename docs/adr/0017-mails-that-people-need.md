# ADR 0017 — One mail for one event, from the service that knows the address

Date: 2026-12-27. Related: #20. Changes two sentences of [ADR 0010](./0010-invited-only.md): an operator who invites somebody at the page
of the operators sends a mail by it, and whoever has asked to hear when something opens hears it, once an operator says so.

## Context

So far ioGrid wrote to people only so that they can sign in. An owner whose computer fell silent, or somebody whose GRID were nearly used
up, had to look at the website to know. These things happen in three services with a database each. The address of a person is in a fourth
one, `identity-svc`, and so is the way out to the mail server.

## Decision

**1. `identity-svc` writes all of these mails**, in its package `mails`: it has the words, the addresses, what somebody has switched off,
and the outbox (table `mails`). No other service gets an address or a login for the mail server.

| Kind | When | One at most | Can be switched off |
|---|---|---|---|
| `ready` | somebody has looked at a computer, and it may work | for a computer | yes |
| `first` | the first GRID for a computer | for a person | yes |
| `silent` | no sign of a computer for an hour | in 7 days for a computer | yes |
| `low` | the GRID last for 4 minutes more while a phone is open | in a day for a workspace | yes |
| `kept` | the GRID do not suffice for what a phone keeps | in 7 days for a workspace | no: it is about money |
| `paid` | GRID that somebody bought are in the balance. It goes to the person who placed the order, not to the others of a team; to the owner of the workspace when that account is deleted | for a payment | no: it is about money |
| `opens` | a phone begins that no connected computer could run before. Only to whoever has pressed "Write me a mail" on its page meanwhile | for an opening | no: it was asked for |
| `invited` | an operator has invited an address | for an invitation | no: it is about getting in |
| `opened` | something opens that people have asked for | for a person and a thing, for ever | yes |
| `leaves` | somebody who looks after ioGrid has set an account to be deleted. It goes to every proven address of the person, and not when they set it themselves | for an address and each time that it is set | no: it is about access |

**2. Who knows an event tells it, and nobody asks around.** `providers-svc`, `billing-svc` and `build-gateway` look once a minute into
their own tables and send what is new to `POST /internal/v1/mails` (package `news`). The tables are the memory: an event has a name that
follows from its row, so telling it twice, from two pods or after a restart, is the same event. The table `mails` has each name once.

**3. At least once up to the last dot, at most once after it.** SMTP cannot say whether a mail was taken when the answer to its last dot is
lost. So the row says that the dot leaves before it leaves, with the number of the try as a fence. Before the dot everything is tried
again, after 2 minutes, 4, 8 and up to an hour. After it nothing is: the mail counts as `unsure`, stands in the log and in
`identity-svc mails list`, and a person decides. A second mail about money is worse than a missing one, which the website shows too.

**4. News gets old.** Each kind has a time after which it is no news (10 minutes for `low`, a day for most). An older event is not taken, and
a mail that could not leave until then does not leave. So a mail server that was away for a day sends no pile of old mails, and neither
does the day on which the switch is put on.

**5. A mail has no secret in it, and nothing of its person.** It lies open at each server on its way and in the mailbox. So it has no name that
somebody has typed, as that of a phone, and no amount: the page behind the button has them. The other services do not even tell them (`news.Facts`
has minutes, a day, and whether a payment came late or was a test, and a test looks that nothing else comes). Its one button goes to a page of the website, where one has to be signed in. No link knows who has it,
nothing is loaded, and what stops a kind of mail is a switch in the account. The address is the one that somebody has proven, not the one
in his profile. One exception since 2026-12-31: the mail `paid` names the workspace that has the GRID and opens it, because somebody in several
teams did not find them. `identity-svc` reads the name from its own table when the mail leaves, for a member only; it stands in no event and in no
row of `mails`. The own one is called "your own balance", as on the page. An account that goes takes its rows along, those that wait too, also an invitation to an address of
its own ([ADR 0016](./0016-a-team-and-leaving.md)). Of any other mail the row stays 90 days, the address only until the mail has left.

**6. No word of an advertisement.** The mails share the sender with the sign-in codes: one that lands in the spam folder takes the codes
with it. A test has the list of the words.

**7. "Tell me when" is sent by an operator**, never by itself: `identity-svc mails opened vpn --send`. It goes to people with an account or
an invitation. Addresses that nobody has proven are left out unless `--everybody` says so, because anybody can type any address there.

**All of it is off** until `IOGRID_MAILS` is `true` at `identity-svc`. Until then the service takes no event and keeps none, and the page
`/you` and the page of the operators say that no mail leaves.

## Not done

- No mail knows whether it is night where it is read: ioGrid does not know the time zone of a person.
- "You are on the list" is not written: whoever types an address of somebody else would send that person a mail.
- No mail 7 days and 1 day before a phone is deleted: nothing is deleted by itself today.

## Other ways

- *A mail from each service:* four places with addresses, words and a login for the mail server.
- *Events over the message broker:* the three tables would need an outbox each, for some mails a day. The route takes the same events, so a
  consumer can stand in its place later.
- *The notification service of the platform*, which mails the codes: it has fixed notices, and none for a product so far. The package takes
  a sender, so another way out can take the place of SMTP.

**Status:** Accepted
