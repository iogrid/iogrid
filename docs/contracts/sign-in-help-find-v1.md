# An iPhone finds a Mac by itself, version 1

An addition to [help with signing in](./sign-in-help-v1.md). There a person lets his iPhone in with a code on the screen of his own Mac. Here the iPhone of somebody who has no Mac asks ioGrid for one, and the owner of that Mac has said before that other people may. **From the answer on everything is as in [sign-in-help-v1](./sign-in-help-v1.md), unchanged**: the question, the closed answer, the limits. The tests of all ends read `find` in [`sign-in-help-v1/vectors.json`](./sign-in-help-v1/vectors.json): a question with a ticket and its `sig`, what the Mac gets of it, the Mac's answer, wrong questions (one is signed with another key), and what is said without a good ticket and after too many questions. The ticket there is made up, and its 32 bytes say so.

Keys, encodings and `place` are those of sign-in-help-v1, sections 1 and 2.

**Only iPhones with a ticket or a pass get a Mac** (section 3). What is still open is in section 9.

## 1. At the Mac

A second switch, "Help other people sign in", stands beside "Help with signing in" on the page that only the Mac itself can open. Only the person who installed ioGrid can switch it on, from his own account there, because the values come out of his session. No server, no update, no setting and nothing that comes over the line can.

It is off from the start, also after the update that brings it. It goes off with the first switch. **Off counts at once: every iPhone that came by itself is out.** On again is a new beginning.

| | |
|---|---|
| Places | five, together with the iPhones that were let in by code. A code that waits on the screen holds one |
| New ones | three a day (UTC) |
| 30 days without a question | the iPhone is out, and its place is free. Not for one that was let in by code |
| Removed on the page | out at once, and it does not come back by itself as long as the second switch is on, whatever the clock of the Mac says. That counts also for one that was removed before the owner switched it on. A code lets it in again |
| The Mac could not give the nine values when it was asked last | nobody new comes. Who is in keeps its place. The Mac tries again by itself: after 30 seconds, then after twice as long each time, at most 30 minutes |

## 2. The question

`POST https://build.iogrid.org/v1/sign-in-help/find`

```json
{"v": 1, "phone": "...", "time": 1798542000, "nonce": "...16 bytes", "ticket": "...a ticket or a pass", "sig": "..."}
```

`sig` is by `phone` over `iogrid sign-in help 1 find` `00` | time | nonce | phone. `ticket` is not in it.

The answer, `200`, `application/json`:

```json
{"v": 1, "place": "...", "mac": "...", "sig": "..."}
```

`sig` is by `mac` over `iogrid sign-in help 1 joined` `00` | place | phone, as after a code. The iPhone keeps `place` and `mac` only when that is right.

**An iPhone has one place.** When it asks again (the answer was lost, or the app was put on anew with the same key), it gets the same `place` and `mac`, as long as that Mac is there and helps other people.

- It may ask three times within 30 seconds: an answer can get lost, and a Mac can go. One more is `enough`, and `Retry-After` says in how many seconds the next one may come.
- Questions at the same moment are one search and get the same answer.
- After `mac_gone` or `not_let_in` for an `ask`, an iPhone that came by itself asks `find` once more. After `macos` or `mac_failed` it may do that too, a few seconds later: that Mac offers itself no longer, so it gets another one, if there is one.

## 3. The ticket and the pass

`ticket` has the one or the other: 43 letters are a ticket, 140 are a pass. ioGrid takes both, each as long as its setting has something for it.

### The ticket

32 random bytes that a test version of the app carries. ioGrid's setting has only the SHA-256 of these 32 bytes, for how many iPhones it is good, and until when. An iPhone that has come with it once stays on the list, also without a ticket and after its end. ioGrid takes the ticket out before the Mac gets the question, and it stands in no log.

No ticket, a wrong one, one that is over, one that is used up: always the same answer, `none_free`, however often it asks. So the answer tells nobody whether a ticket is right. When ioGrid has no ticket and no key for passes in its settings, or they are wrong, everybody gets `none_free`, also an iPhone on the list. An iPhone that gets no Mac at that moment is on the list all the same, and it counts as one of its ticket once, however often it asks.

### The pass

The server of the app makes one for an iPhone after it has seen Apple's proof that the app there is real. 105 bytes in base64url without `=`, so always 140 letters:

| Bytes | |
|---|---|
| 0 | `01`, the form |
| 1 to 8 | until when it is good: seconds since 1970, big-endian |
| 9 to 40 | the seat: 32 bytes that are the same for the same app on the same iPhone, and say nothing else |
| 41 to 104 | the Ed25519 signature over the 11 letters `door pass 1` and then bytes 0 to 40 |

ioGrid's setting has the public key of that server, or two while it changes. In this order it looks at the length and the letters, the form, the signature, the time (not over, and good for at most two hours more), and then it counts:

- An iPhone that is on the list already counts for nothing, whatever it brings. It stays there as with a ticket.
- At most two iPhones, two different `phone`, come with one seat in 30 days, and the second one not before the first has been there for 24 hours. So one seat leaves room for others at a Mac, which has five places and takes three new iPhones a day. So the app keeps the key of its iPhone: with a second one on the same day, or a third one in 30 days, it hears `none_free`.
- At most 100 seats that ioGrid does not know come within 24 hours, all together. The number is a setting. When it is reached, the operators hear it.
- A seat can be locked.
- With one seat 30 questions a minute count as questions with a good pass, whatever address they come from. One more counts as one without a pass, and so does each question with a seat that was refused, until that minute is over. So one seat never takes what others need.

The same pass may come more than once: after a lost answer the iPhone brings it again. Whatever is wrong with one, the answer is that to a wrong ticket, `none_free`. Only ioGrid's own numbers say which step it was, for all together. Good and bad passes, with made-up keys, are in [`passes.json`](../../coordinator/services/build-gateway/internal/signinhelp/testdata/passes.json). How it is switched on: [passes for a Mac](../operator/passes-for-a-mac.md).

## 4. What ioGrid checks

In this order:

1. At most so many questions come in a minute: from one address, from all whose address it does not know, and in all, as for sign-in-help-v1. Those without a good ticket or pass count apart, and so does what is too much of one seat (section 3). Else `enough`.
2. The question has at most 1 KB, `v` is 1, its fields are there and of the right length, and `sig` is right. Else `bad_question`.
3. `time` is at most 30 s from its own clock. Else `clock`.
4. The iPhone is on the list, or its ticket or its pass is good. Else `none_free`.
5. This iPhone asks at most three times within 30 seconds, and at most 30 of its questions within an hour went on to a Mac. Each iPhone counts for itself. Else `enough` with `Retry-After`. Only an iPhone that passed point 4 hears this.
6. At least one Mac is there that helps other people. Else `none_free`.

Then it asks the Macs that say on [their line](./line-v1.md) that they help other people (`help_others` in `hello`; one that could not give the nine values when it was asked last does not say it), first the one where this iPhone was before: `POST /v1/help/<place>/let-in`, with the question without `ticket`. When one says no, the next. When it is not known whether the iPhone has a place at one (its answer did not come, or not whole; or it was there before and that Mac has too much to do at this moment), no other one is asked, so that the iPhone does not get two places: `mac_failed`, and with the next question the same Mac is the first.

**A Mac that an administrator of ioGrid has stopped is not asked,** also when its line stood before. ioGrid hears of the stop within about a minute, and while nobody can tell it whether a Mac is stopped, that Mac is not asked either. Its `place` answers `mac_gone` to everybody then, because ioGrid cannot tell the iPhone of its owner from one that it has let in. An iPhone that was there gets another Mac when it asks again. A Mac that helps only its own person goes on.

## 5. What the Mac checks

In this order:

1. Both switches are on, the Mac is not paused, and `place` is its own. Else `off`.
2. As ioGrid, point 2. Else `bad_question`.
3. `time` is at most 30 s from its own clock. Else `clock`.
4. The nonce is new. Else `mac_failed`.
5. An iPhone that is let in already, also by code, gets its answer, and nothing changes.
6. It was not removed, a place is free, it is at most the third new one today, and the Mac could give the nine values when it was asked last. Else `503`, `none_free`.

It writes the iPhone down before it answers.

## 6. When there is no answer

As sign-in-help-v1, section 5. The iPhone gets from `find`:

| | `code` | |
|---|---|---|
| 503 | `none_free` | No Mac is there, or none has a place, or this iPhone may not have one. **New, only for `find`.** Later again |
| 409 | `clock` | The clock of the iPhone is wrong |
| 429 | `enough` | With `Retry-After`: this iPhone asked too often, again after so many seconds. Without: too many came from its address, or in all, again in ten minutes |
| 400, 408, 413 | `bad_question` | |
| 502 | `mac_failed` | Again in half a minute |

## 7. What is weaker than with the code

**Whoever has ioGrid's server in his hands can read the nine values of a Mac whose second switch is on.** With the code he cannot, because the iPhone and the Mac know each other from the screen of the Mac. Here ioGrid alone brings the two together:

- It tells the iPhone the key of the Mac. So he can name a key of his own and stand between the two.
- It says to the Mac which iPhone comes. So he can let in one of his own, as long as a place is free.

He never gets a password or a token of Apple: those do not go this way. Whoever only listens, or has a copy of the database, reads nothing. A Mac whose second switch is off is as safe as before.

And the owner of the Mac does not know the people. They get its serial number, and that cannot be taken back.

## 8. What stands where afterwards

Beside sign-in-help-v1, section 6:

| | Keeps |
|---|---|
| ioGrid | in its database, for each iPhone that came with a ticket or a pass: the SHA-256 of its key, of the ticket, if it had one, and of the `place` that it got, and the time. For 30 days, in a list of its own: the SHA-256 of the seat of a pass, beside that of the key of the iPhone. A seat that was locked stays as long as the lock, and alone. None of them can be turned back. The copies of the database that are kept for a restore have a seat for as long as they are kept. In memory, until it starts anew: when each of these iPhones asked, its last 30 times; and for a minute the SHA-256 of a seat with how often it came. In the log: that somebody looked for a Mac, when, and how it ended; nothing of what a limit refused |
| The Mac | the public key of the iPhone, the day on which it came and when it asked last; of a removed one its key, also when it was removed before the second switch went on. No name, no account. All of it is gone when the second switch goes off, or the first |

An iPhone says nothing about its person here: no name, no number, no account.

## 9. Before everybody gets a Mac

A ticket is for the few people of a test. With a pass everybody who has the app can come, so these points count more from then on. The first is there, the others are open:

1. Apple's proof that the question comes from the app on a real iPhone: the server of the app checks it before it makes a pass. ioGrid sees the pass and not the proof, so it believes that server.
2. ioGrid sends an iPhone only to a computer that it has checked. Today it believes `help_others` of every computer with a line: nobody looks whether it is a Mac, and whether its program is ours. An iPhone could get made-up values there, and it stays there.
3. A `place` belongs to one computer, also while that is away. Whoever was let in knows the `place`, and another computer that names it meanwhile keeps it until its line ends. It cannot sign for the Mac, but it shuts the Mac out.
4. An iPhone has one place also when two copies of ioGrid's server run at the same moment, each with other Macs. Today that is so only while a new version rolls out, and it needs two Macs.
