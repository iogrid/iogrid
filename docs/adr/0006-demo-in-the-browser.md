# ADR 0006 — Trying an app in the browser: a relay of its own, a link that is a capability

Date: 2026-12-24. Issue #862, point 2. Builds on [ADR 0001](./0001-ios-build-isolation.md) (a fresh VM per order) and
[ADR 0003](./0003-ios-build-delivery.md) (what an order is). This is the server and the page. The program inside the VM is
work of its own; the messages between the two are in [`docs/contracts/demo-v1`](../contracts/demo-v1/README.md).
**Since 25 December section 12 holds:** pictures and fingers go directly between the machine and the visitor where they can. It
overrules what section 5 says of WebRTC, and adds to the threats of section 9. **Since 26 December section 13 holds:** a line that breaks, a new
version of our services and a database that is away end no phone.

**An app for Android** runs in an Android phone in a machine of its own ([ADR 0007](./0007-android-builds-and-demos.md)). The relay, the link, the
limits and the page are the same. The page has a Back button then, and says which services of Google the phone does not have.

**Marks.** READ = seen in the code on `main` at 72aa796c. MEASURED = with a test of this change. INFERRED, ASSUMED = not checked.

## Context

A build for the iOS simulator runs on any Mac, and its picture can be sent to a browser. So a person without an iPhone can
try an app. The visitor is a stranger without an account. The machine stands in somebody's home. The maker of the app pays.

## Decision

### 1. A demo is an order

A demo is an ordinary order of `build-gateway` in the workspace that made the link: source (the app, and our script), one
secret (the key of the device), a VM of its own that is deleted afterwards, trusted Macs only. The programs on
the Macs are not changed. *Rejected:* a kind of workload of its own. It would need its own line, limits, isolation and bill.

- `needs_vm` is always set: not even the owner of a Mac runs a demo of his own app without a VM, for the visitor is a stranger.
- It is metered like each build, in the maker's workspace, because it is one. `Job.DemoID` names the demo: the ledger of
  [ADR 0004](./0004-paying-for-builds.md) can give demos a price or a budget of their own there.
- Unlike a build it has no time limit (section 6).
- The results of a build are kept as long as a link to it lives, and count as stored for the maker. A link that is used up ends by itself a week after
  its last visitor.

### 2. Two services

| | `build-gateway`, packages of their own | `demo-gateway`, new |
|---|---|---|
| Has | links, demos, limits, orders; the only writer | nothing. A session lives in the memory of one pod |
| Calls | `/v1/builds/{id}/demo-links`, `/v1/demos`, `/v1/demos/{id}/state` | the two WebSockets `/v1/demos/{id}/view` and `/device` |
| May reach | database, object store, `workloads-svc`, as before | `build-gateway`, and pods of its own |

Why the sockets are not in `build-gateway`:

- **Trust.** That process holds the key of the customers' secrets, the login of the database and of the object store. The
  parser of binary messages from strangers does not belong beside them. `demo-gateway` has one token for one call.
- **Roll-out.** Each push to `main` rolls every service (READ `coordinator-ci.yml`; since 28 December 2026 only those it
  changes). A stream ends 5 s after the signal to
  stop (READ `shared/server`), and a demo lasts as long as its owner wants. `demo-gateway` gives its demos to the next pod (section 13), `build-gateway` need not.
- **Load.** 10 demos at 3 Mbit/s are 30 Mbit/s in and 30 out. That takes nothing from the uploads of builds here, and the
  memory is bounded: at most about 5 MiB per demo (a line of 2 MiB, and one message of 1 MiB in each hand), 50 MiB for 10.

*Rejected:* the calls of the visitor in `demo-gateway` too. They write the database, and a store has one owner.

### 3. How the visitor and the device meet

A demo is held by one pod. **Pattern: a lease with a fencing number.** The first pod that gets a socket for a demo takes the
lease from `build-gateway` (`POST /internal/v1/demos/{id}/hold`; the row in PostgreSQL decides), renews it every 5 s and
loses it 30 s after the last time. Each taking adds 1 to the number; a call with an old number gets `409`, and that pod drops
the session. **A pod that gets no answer keeps the session** (section 13): only `build-gateway` can give the demo to another pod, and it can do that
only when it answers.

A pod that gets a socket for a demo of another pod **connects to that pod and passes the messages on**, one at a time. So
the two TCP connections slow each other down as one would, and back-pressure still works. A passed-on socket is never
passed on again: if the holder has changed meanwhile, both ends connect anew.

- *Rejected:* a relay over NATS core. Its message limit is 1 MiB, a picture with its header can be larger; a slow reader is
  cut off instead of slowing the sender; and what strangers see and type would pass a broker that every service can read.
- *Rejected:* sticky sessions at the edge. The device and the visitor have no common address or cookie.
- **CAP:** who gets a demo is a matter of consistency: while `build-gateway` is away no new one begins. A demo that runs is a matter of
  availability: it goes on for as long as that takes (section 13).
- The renewal every 5 s also brings the state of the order (what is before it) to the visitor. It is the one poll here. An
  event would need a consumer on every pod for one number that changes every few minutes.

### 4. Capability links

| What | Where it is | How long |
|---|---|---|
| Reference of the link, 256 random bits | in the part after `#`, which a browser sends to nobody; in the body of `POST /v1/demos`. Stored as SHA-256 | until the maker ends the link, or as long as he has set |
| Key of the visitor, 256 bits | in an answer, then in the first message of the socket. Stored as SHA-256; in the browser in the tab, and with the link also outside of it until the end | one demo |
| Key of the device, 256 bits | a sealed secret of the order; `Authorization` of its socket. Stored as SHA-256 | one demo, once |
| Second key of the device, 256 bits | it makes that itself, and has it in its memory only; `Authorization` of its socket after a break. Stored as SHA-256 (section 13) | one demo, each time with a higher number |

Nothing secret is in a path, a query or a sub-protocol, because those are written to logs on the way. Hashes without a salt
are enough for 256 random bits. The device's key is **spent at its first `hello`**, not with the connection: an answer that
is lost on the way must not cost the demo. After that a second device is refused.

The calls and sockets are on the host of the build service, the page on the website's. So no cookie of the website reaches
a service for strangers, and the page may connect to one host only. The browser's `Origin` is checked against a list for the
visitor's calls and socket; the device's socket refuses every `Origin`, so no website can play the device.

### 5. WebSocket, back-pressure

**WebSocket, not WebRTC** (overruled on 25 December: section 12. The WebSocket stays as the way back). The entry has no UDP. WebRTC would run over TURN on TCP: the same delays as a WebSocket, and a
second server, a second port, ICE and certificates, and addresses of machines in homes in its candidates. Cost: one lost
packet holds up what comes after it. On a line with 1 percent loss a picture can be late by one round trip (INFERRED). When
the entry gets UDP, WebTransport or WebRTC can replace the socket behind the same messages.

**The device never waits for the visitor.** Each session has one line of at most 45 messages, 2 MiB and 1 s for him. When
a picture does not fit, all pictures in the line are dropped, and so is each one up to the next key frame, which the relay asks
the device for, once a second at most. For JPEG only the newest is kept. Short messages (`hello`, `keyboard`) are never dropped.
The buffers between the relay and a browser hold megabytes too, which is half a minute on a slow line. So a ping goes behind a
picture, and the next picture waits while the answer is a second late or 256 KiB are behind the ping.
**The visitor waits for the device:** his messages have no line at all. Each one is written before the next is read, 120 a
second at most, so his own connection slows him down. A device that takes nothing for 10 s is lost.

### 6. How a demo ends

**A demo has no time limit** (decided 25 December 2026). Whoever made the link pays for each minute, so he may have as many as he pays
for. Until then a demo ended 10 minutes after the first picture, after 2 minutes without a touch, and half a minute after its page was
closed; a link lived for 7 days and 20 starts, and a workspace had 100 starts a day. All of that is gone as a default. Three kinds of
limits stay, and nothing else ends a phone that shows its picture:

- what the maker of a link sets for this link, and nobody for him: an end after so many seconds without a touch, a number of minutes for one phone, a number of starts, a last day;
- what protects the machines: a start that never shows a picture, a Mac or a session that is lost, the size of an app, and section 7;
- his own end: `GET /v1/demos` lists the phones of his links that run at his cost, `DELETE /v1/demos/{id}` ends one.

A closed page ends nothing: the phone is his who pays, not the visitor's whose browser was closed. The price: a stranger who closes the page
leaves a phone behind that costs its owner money until he ends it. So the list shows it, and a limit without a touch is one field. A
stranger can go around that one, his page only has to say "I am still here": what a phone may cost at most is `max_minutes`.
Whoever is signed in makes and ends such links on the website, too (`/show`, and "Shown to others" on `/phones`). The list there says how often each
one was opened, what that cost, and whether somebody has it open now.
Only a phone whose visitor has never come at all ends by itself, 5 minutes after the start: its key was lost with the answer, so nobody can.

An order needs a number for its time. "No limit" is 63072000 seconds there, two years, in `timeout_secs`, `DEMO_SECONDS` and the lease: programs
that are on the Macs today take any number, and 0 means a limit of their own to them. *Rejected:* a word of its own for it. Every Mac would have
to have a new program first. `workloads-svc` takes the number for demos only.

| Reason | When |
|---|---|
| `ended_by_visitor` | he pressed "End" |
| `ended_by_maker` | the one who pays has ended it from the list of his phones |
| `paused` | its owner has paused or deleted it on "My phones" ([ADR 0008](./0008-phones-that-stay.md)). Never for the phone of a link |
| `left` | he was away for more than 5 minutes while he waited in the line, or half a minute after he had closed the page there. With a Mac: only when he has not come once within 5 minutes of "Start" |
| `idle` | only when the maker has set it for this link: so long without a touch or a key. The warning, 30 s before, has a button "I am still here" (WCAG 2.2.1) |
| `device_lost` | the device's order ended, it said good-bye, or its Mac is gone: `workloads-svc` has not heard of it for 15 minutes, or it says itself that it lost the machine |
| `start_failed` | the order ended before a picture came, or none came within 15 minutes of the begin on the Mac |
| `no_room` | the files of the one who pays take up all the room that his workspace has, so his order was not taken |
| `app_gone` | only for the phone of its owner with several apps ([ADR 0008](./0008-phones-that-stay.md), section 12): the file of one is not there any more, so no order was made. Its card names the app |
| `no_machine` | no Mac took the order within 30 minutes of "Start", the line included |
| `link_ended` | the maker ended the link |
| `switched_off` | an operator switched demos off |
| `no_credit` | the one who pays has no credit for more: his balance is used up, his workspace is frozen or his key revoked ([ADR 0004](./0004-paying-for-builds.md), section 4). The page is told about 5 minutes ahead |
| `time_over` | only when the maker has set it for this link: so many minutes for one phone. The page is told a minute ahead |
| `interrupted` | the pod with the session is gone, and the device cannot come back: a program of before section 13. Or nobody could say for a day whether there is credit |
| `moving` | the owner of the Mac needs it: he updates it, pauses it or switches phones off ([ADR 0012](0012-a-mac-gets-new-versions-from-us.md#a-phone-that-has-to-go)). The page is told 70 seconds ahead. Or an operator ended it, without that ([runbook 7.6](../RUNBOOKS.md#76-demos-in-the-browser)) |

`build-gateway` writes the reason once; later ones change nothing. The order is cancelled in the same round and again until
it has ended, so a failure leaves a machine running for the lease of the demo and the round after it, not longer. The link gets its start back when
no picture came, for three reasons only: `no_machine`, `switched_off` and `interrupted`. All others can be brought about again and
again: by a visitor who leaves; by an app that is broken; by a maker who has no room for the
order. With such a start for nothing one link could use machines without end, which its maker pays, although he has set a number of starts. The
price: a start that fails by a fault of ours costs the link one of them too, and the page does not promise it back.

**Roll-out of `demo-gateway`:** a pod that is told to stop gives all its demos away and closes both ends with code 1012. Both connect again
at once, to the new pod, and the phone runs on (section 13). **After a crash** they do the same as soon as the old lease is over, 30 s at most.
Whoever still waits in the line keeps his place: the page
connects again, and his time to do so begins with the end of the old lease. The same holds when the database was away for a while.

**A visitor with a phone** is the first one who opens most links, and his way has to work. A phone locks itself after half a minute
without a touch, and stops the page.

- The page keeps the screen on from the click on "Start" to the end (Screen Wake Lock), and asks for that again when it comes back. A
  phone may refuse it, to save power for example. Then the page tells him to touch it now and then.
- He may be away for 5 minutes in the line. The page says that time, and has it from `build-gateway`. Once a Mac works for him he may be away
  for as long as he likes.
- In the line it costs nothing, because nobody gets a Mac who is away. His place is kept, others go first, and he is the next one when
  he is back.
- The time counts from the last sign of him, a message or the answer to a ping, not from when the relay notices that the line is dead. A page
  that was hidden for more than 20 s connects anew when it is seen again, and says that he is here.
- A browser that closes the connection itself (1000, 1001) has closed the page or loads it again: then 30 s are enough in the line.
- When a phone needs its memory, it ends the whole browser, and the tab comes back without what it knew. And because a closed page ends nothing,
  somebody has to be able to come back to what he has closed. So the key of the demo is in `localStorage` too, next to the link that began it, and
  goes when the service says that the demo is over. On a phone, which is what a finger is used with, the page finds it with the link or without.
  On a computer only with the same link: that one can belong to several people, and the next one must not find the app with what was typed by
  opening `/demo`. The price: who has the same link and the same browser profile does find it. Another browser does not, and reads that the link
  is in use.

*Rejected:* a hidden video that keeps the screen on where the lock is refused. It works against what the owner of the phone has set.
Not tried on a real iPhone yet: that Safari behaves so is INFERRED from Apple's documents. In Safari 26.5 of a simulated
iPhone Start, the picture, a tap inside the app and the phone on its side work with a finger (MEASURED, 25 December 2026). The lock of the screen and a
tab that iOS throws away were not tried there.

**A visitor with a computer** gets a window of its own for the phone, in the phone's shape and as high as the screen allows.

- It is opened in the click on "Open", because a browser stops a window that opens later. Its address is `/demo?window`: no link and no key.
  Both are in `sessionStorage`, of which a browser gives a new window its own copy, so a window that is loaded again finds its phone.
- The window has no way back into the page (`opener` is cut at once). The two talk over a `BroadcastChannel` with a random name, which no other
  website can hear: how the phone stands, and the key of the demo, so that the page can open it again after the window was closed. Never the link.
- One of the two shows the phone, never both. The page says that the phone is in its own window, and has "Bring it to the front" and "End the demo".
- Several pages with one link: "Open" first looks for a demo that another page has begun, and a page whose window is gone looks for it every
  5 seconds. So there is one phone, and each page says where it is.
- Where the browser refuses the window, or gives a tab, the phone stands in the page at full height.

*Rejected:* `noopener`. The page would not learn whether the browser has refused the window, and could not bring it to the front.

### 7. Limits, so that builds do not suffer

All are settings. In one transaction under one lock, so two starts do not both get the last place.

| Limit | Default | Answer |
|---|---|---|
| on or off, for the whole function | off | `503 switched_off`; running demos end within 5 s of the new setting |
| links per build | 5 | `409 too_many_links` |
| last day and starts of a link | none; its maker can set them | `410 link_expired`, `link_used_up` |
| links that a workspace makes at a time | 1 in each pod | `429 one_at_a_time` |
| starts in a row without a picture, on a Mac | 3, then the link has ended | `410 app_does_not_start` |
| open demos per link | 1 | `409 already_running` |
| open demos per workspace, and per person who made their links | 2 | `429 too_many_for_workspace` |
| what the starts of a workspace, and of a person, may take in 24 hours beyond the time that they had phones; a start is free, and one that fails counts for 5 minutes at most | an hour | `429 too_many_starts` |
| open demos in all, those that wait included | 20 | `503 busy` |
| **orders of demos at a time** | 1 | the visitor waits in the line and sees his place among the visitors |
| orders of demos while one Mac is connected | behind every build that waits (`workloads-svc`) | the visitor reads how many builds are before him |

**The page tells what is before the visitor.** "Builds first" means that with one Mac the builds of a single customer can keep every
demo waiting for as long as they take. So the page shows no sign of work in that time, but a number: how many builds have to end
before a Mac is his. Those that wait and that a Mac for demos gets first count, and what these Macs have now counts as one: the first
that ends takes the next in the line. With room on a Mac that one does not count, and each further room takes one of those that wait.
`workloads-svc` counts them, because only it knows the queue and what each Mac can run. A build that no Mac for demos can run does not count: it never goes first. When
the number is not known the page says only that it waits for a Mac. The time that others needed is counted from the begin on a Mac,
since what was before them says nothing about him. The number says nothing about whose builds they are.

**No customer holds up the others.** The makers of the links take turns: the next order goes to the one whose last one is the
longest ago, and among his demos to the oldest. A workspace is one maker, however many people it has, and a person is one maker in
all his workspaces: anybody can make any number of those, and they bring him neither more places nor more turns. The person is the
owner of the key with which the link was made; when we do not know him, the workspace counts alone. So a visitor waits for one demo
of each other maker, not for all that they start again and again, and his place in the line can go up by one when somebody comes who
had no turn yet. It is still one place: an app that never shows a picture has it for 15 minutes, so behind two of them he hears
after 30 that there was no Mac, and is the next one when he starts again. And a phone that runs has it until it is ended: with one
place nobody else gets a phone in that time, which more places cure, not a limit. When an order is refused because its maker has too many
builds, that demo goes behind all the others, and the next one of the same maker does not go with it. When a fault of ours prevents
it, that demo keeps its turn and is tried again 10 s later: the fault would hit the next one too. A demo that has its order keeps
the place, so nothing of the maker's may hold up an order. Its source does not count among the uploads he may have at a time, nobody
but us can send it, and the demo ends when there is no room for it. And every order runs on the Xcode that a build gets by default,
whatever the app was built with: for another version there may be no trusted Mac. That is the one that the Mac has, of those that a
build without a version may get (ADR 0003), so a Mac with macOS 15 takes phones too. An app that needs a newer iOS than that one has
does not start in a demo. The names in the archives of a build are read for one call at a time in each pod, because that can take
100 MB. So one customer waits for that once at a time, and not at all for a link that he may not have.

**An app that does not start ends its link.** A Mac works up to 15 minutes on such a start, the maker pays them, and a visitor cannot
know that the next one will fail too. After three in a row the link has ended, `GET` of the links says `ended_why:
"app_does_not_start"`, and the next visitor reads that he should tell whoever gave him the link. What counts is `start_failed` and
`device_lost` before a picture, after a Mac had begun; a picture sets the count back to nothing, and a visitor who leaves, or has no
Mac, changes nothing. It can also be a fault of ours, for all links at once. So the app is kept as long as it would have been, its
maker can make a new link, and an operator can open the old one again (runbook).

**No limit, block or trust uses the address of a visitor.** Our entries hide it: on both installations every visitor arrives with
the same inside address (measured by the platform). A limit on it would count the whole world as one visitor, and one
stranger could close all demos. So what counts is what somebody has: a link, a workspace, a demo. What strangers without
any of them can use is shared, with places of its own, so that neither the builds nor a demo that runs feel it. A flood of calls is
the business of the entry in front:

- **Tries with an unknown reference** have no limit: 256 random bits cannot be guessed. Such a try is answered after one read of an
  index, before the lock of the starts, and all calls of visitors share 4 of the 10 connections to the database in each pod, so the
  builds keep theirs. Up to 2000 calls wait for one of the four, up to 3 s, in the order in which they came; whoever is one too many
  hears `503 busy` at once. The demos that run or begin do not wait there: the keys that `demo-gateway` asks about have 2 places of
  their own. The body of a call has 64 KB and 20 s, as at most routes of the service, and a start takes its place only when it is
  there.
- **Sockets without a key:** 100 in each pod. When one more comes, the one that has been silent the longest has to go, at once and
  without the word that a WebSocket ends with: waiting for its answer would keep thousands of them in a flood. The page
  shows its key at once, so 100 silent sockets do not keep it out, and it tries again by itself.
- **Devices whose key is not checked yet:** 100 wait in each pod, one more hears `503` and tries again. Keys are checked 10 at a
  time.
- **Sockets of a demo that this pod has** wait behind none of those: nobody can guess the id of a demo, so its visitor and its device
  have places of their own. Its visitor does know it, so not more than 8 devices of one demo wait.
- **Sockets with a key:** 8 of one demo, 400 in each pod.

### 8. What is never stored or logged

Pictures, touches, keys and text are in memory until they are sent on, and in no log, metric or trace, neither here nor in the
page. The logs have the id of the demo, its state, its reason, counts and times. The page loads no analytics, no wallet and
no third-party script, and takes the reference out of the address bar before anything else.

One place is out of its reach: the browser's own history, on the disk of the visitor, keeps the address of the first load with the
reference (MEASURED: it is in the history file of Chromium). So whoever uses the same browser profile later can start the link as long as it lives. He gets
a fresh machine and nothing of the first demo. A reference that works once would prevent it, and a link that is opened again on
another day would be dead; `DELETE` ends it instead, or the last day and the number of starts that the maker has set.

### 9. Threats (STRIDE)

| | Threat | What stands against it |
|---|---|---|
| S | a stranger guesses a link or a demo | 256 random bits; equal answers for unknown and foreign ones |
| S | a website plays the device, or connects a visitor's browser | `Origin` refused on the device's socket, and on a list for the visitor's |
| S | a program of the maker in the VM plays the device | it can: the app's maker owns this order. It reaches only this visitor's page, which takes pictures and five kinds of short messages, and shows no text of a device as HTML |
| T | huge or broken messages | size, rate and form are checked before anything is passed on; JSON must have one `t`, once |
| R | who made a link that is misused? | link, workspace and user are stored; the maker answers for the app, an operator ends the link |
| I | the visitor learns where the Mac is | **over the direct way he does: section 12.** Through the relay: it ends both connections; the device's messages have no field for it, and unknown kinds are dropped. The phone says that it is at a made-up place, and its other programs are covered, Safari too. **What is left:** every server that the app calls sees the address of the line, and so the region, and the app itself can show it. The maker of the app answers for that, and reads it when he makes the link |
| I | the visitor attacks the home network of the Mac from inside the app | the VM's fence (ADR 0001) is the same as for each build: the app is code of a stranger there anyway |
| I | an operator or a log reads what is typed | section 8 |
| D | many sockets, slow ones, 100 idle ones | first message within 5 s, the oldest silent one makes room; places per demo and in all; bounded lines |
| D | one stranger closes demos for all | no limit on an address, and no shared count that he can use up: section 7 |
| D | a link is spread and burns the maker's minutes | one at a time, 2 per workspace and maker, three failed ones in a row end the link, `DELETE` ends it at once; a number of minutes for a phone, a number of starts, a last day and an end without a touch, when the maker sets them. Without them his balance is the limit |
| D | demos take the only Mac | section 7 |
| S, E | somebody who has seen the first key of a device takes the phone over | section 13 |
| E | a breach of `demo-gateway` | it has no database, no store, no key of a customer, and may connect to two services |

### 10. Keys as a finger

Whoever can use neither a mouse nor a touch screen has to be able to tap and swipe (WCAG 2.1.1). After "Tap with keys" the arrow
keys move a point over the picture, Enter is the finger there, for as long as it is held, and Shift with an arrow swipes. A point that moves counts as a sign of him. It is a
mode with a button, because the app needs the arrow keys and Enter too, in a text for example; all other keys type also in the
mode. The page makes touches of them, so the relay and the device know nothing of it. A swipe goes over 60 percent of the
picture and rests for 0.1 s before the finger goes up: a page turns from its half on, and without the rest a list would run on past
what was not read (INFERRED from how iOS scrolls, not tried with a real app). It helps people who see the picture.

**The keyboard in the picture.** It comes with a tap on a field and stays while letters are typed. After Delete and Enter it goes away, and comes
back with the next letter or a tap on the field (measured on a Mac), so there is no button and no message for it. The page says it in
one sentence under its field for text.

### 11. The app, and nothing else of the phone

The visitor is a stranger, and the phone uses the internet from the line of the Mac's owner. So the page has no button Home,
and in the machine every other program of the phone is covered by a sign before the phone starts; when that fails there is no demo
(`demo-device/README.md`). A link that leads out shows the sign for three seconds, then the app again. The sign is a part of the
picture, so the protocol has no word for it. What iOS shows inside of an app stays, as the choice of a photo, and so does a page of the
web that the app opens inside itself.

### 12. The direct way (25 December)

**What changes.** This record had rejected WebRTC one day before. The owner of the product decided otherwise: picture and fingers go directly
between the machine and the visitor, for the iPhone and for Android, and the relay is the way back. The reasons above were right for
a WebRTC that runs through **our** entry, and that was the mistake in them: they never looked at a connection that needs no entry of ours at
all. What they say against it is true and stays the price: ICE, certificates, and an address of a home in the candidates.

**What it brings.** The way through the relay is two lines long, for each picture and for each touch, and TCP holds up all that comes after a lost
packet. The direct way has neither, and the traffic of the relay falls to the messages. How much sooner a touch is answered is not measured
yet on a real line.

**Pattern:** ICE with STUN and trickled candidates; the relay as the signalling channel and as the fallback; a failure detector with a fixed
time (0.5 s, [section 14](#14-smooth-over-every-line-27-december)) instead of ICE's own; one row of commands over two channels by sequence number, at least once on the way and once in effect.

- **The relay first.** The picture begins over it, and the page goes over only when it **shows** one that came directly. So no try can cost more
  than itself, and a network without UDP is no error.
- **No TURN server.** The relay on port 443 works wherever a page works. A second one would do the same again.
- **No SDP between the two.** Each side writes the other's description itself from three fields and a list of addresses, and the relay checks
  each of them. *Rejected:* passing the text on. With a browser's whole list of codecs it is longer than the 4 KiB (INFERRED) at which a relay ends the
  connection, and nobody can check it but the parser that it would attack.
- **The device offers.** It knows what it sends, so all numbers in the description are fixed by the contract. The page's part is ICE and a certificate.
- **Each touch goes over both ways** with one number, and the device does it once. *Rejected:* only directly, with answers and a second try: then
  what was on the way when the direct way died has to be found out and sent again, and the relay would have to believe somebody that a visitor is
  there. Cost: about 100 bytes a touch at the relay. So the time without a touch is counted where it always was.
- **The data channel sends nothing twice.** A lost packet would hold up all touches behind it, for a second with SCTP. The copy that comes
  through the relay is sooner.
- **H.264 Constrained Baseline on both ways,** from one encoder. It is the one profile that each browser has to take (RFC 7742, 6.2). Firefox
  takes no other one but plain Baseline. High would be about a tenth smaller (INFERRED). Two encoders for a tenth are not worth it.
- **Library: [pion/webrtc](https://github.com/pion/webrtc) v4.2.30** (MIT, 13 December 2026), in Go as the program is. With it come 15 modules of the same
  project (MIT) and six others (`google/uuid`, `wlynxg/anet`, `golang.org/x`: BSD-3-Clause); READ, the licence file of each. MEASURED: a trial
  program for the Mac with it has 10.3 MB, not packed. *Rejected:* Google's libwebrtc: C++, with a build of its own for each system.

**For whom it works.** MEASURED from inside the machine on the Mac, three sockets and five STUN servers: always one outer address and one outer port, 7 to
12 ms, no IPv6. So the home gives a socket the same port for everybody, and a visitor can reach it whose own net does the same or is open.
A visitor whose net gives a new port for each other end (some companies, some mobile networks) reaches it only when the router of the home lets
in any port of an address that it has sent to; we do not know that of a router. Where UDP is closed it never works. All of them stay on the
relay. How many that are only the metric will say. MEASURED in a made-up network, with our program and a STUN server
(`demo-device/internal/direct/routers_test.go`):

| Router of the home | Router of the visitor | Direct |
|---|---|---|
| one port for everybody, and lets in only the port that it has sent to | the same, or lets in more | yes |
| one port for everybody, and lets in any port of the address, or everything | a new port for each other end | yes |
| one port for everybody, and lets in only the port that it has sent to | a new port for each other end | **no** |
| a new port for each other end | one port for everybody, and lets in any port of the address | yes |
| a new port for each other end | the same | **no** |

**The addresses.** The visitor sees the address of the home where the Mac stands, and the program in the machine sees his. Neither is
in a log or a metric.

- The owner of a Mac can switch it off for his machine: "Let visitors connect straight to this Mac" on the page that `iogridd services` opens, or
  `iogridd configure --demo-direct no`. It is on until then, and counts from the next phone on. The program on the Mac keeps it (`demo_direct` in its settings) and sets
  `DEMO_DIRECT=off` behind all that the order says, so no mistake of the server can overrule it. When it cannot read its settings, it is off. It hides the address
  from the visitor's browser only: the app goes into the internet from this line, so its maker and each server that it calls see it all the same.
- The operator can switch it off for all (`BUILD_GATEWAY_DEMO_DIRECT`, on by default when demos are on).
- The page says before "Start" that the machine learns the visitor's address. The privacy page and the guide say both.
- The STUN servers see the addresses of both, and nothing of the demo. By default Cloudflare's ("free and unlimited", its FAQ) and Google's, for which
  Google promises nothing; `BUILD_GATEWAY_DEMO_STUN` names others. Without them everything goes through the relay.
- Browsers show the page no inner address, and it sends none (Chrome, Safari and Firefox give a name that ends with `.local`).

#### Threats of the direct way (STRIDE)

| | Threat | What stands against it |
|---|---|---|
| S | somebody else reaches the machine's port | he has neither the password of ICE nor the certificate. Both come through the relay, from the one visitor whom it has let in, and are new in each try. A packet of anybody else is thrown away (READ, `pion/ice` v4.4.10, `agent.go`), and DTLS begins only with an end that ICE has found |
| S | somebody between the two | both fingerprints are checked. Whoever holds the relay could exchange them; he sees everything today as well |
| T | the visitor sends what the relay would have stopped | the device reads the data channel as strictly as the relay: the same vectors test both. 120 messages a second, 4 KiB each, one channel, no media towards the machine |
| T | a hostile description | there is none: three fields with a fixed form |
| R | the page says that it is on the direct way, and is not | then it sees nothing. The device sends no pictures to the relay until it hears otherwise |
| I | **the visitor learns the address of the home** | that is how it works. The owner's switch, the operator's switch, and plain words before. **What is left:** he can keep the address, look up its region, and send traffic there after the demo. Nothing of ours prevents that |
| I | **the machine learns the address of the visitor,** and with it perhaps the maker of the app, whose program runs beside ours | the page says it before he starts. Our program keeps it in memory only. **What is left:** the app runs on the same machine and can look at its connections |
| I | the STUN servers learn who tries when | two addresses and a time, no name and no demo |
| I | a proxy of the visitor's browser is passed by, because UDP does not go through it | a browser takes only the way that the system uses for everything (INFERRED). **What is left:** whoever hides behind a web proxy without a VPN shows his own address |
| I | the visitor makes the machine knock at devices in the home; or the device makes his browser do that in his | only addresses of the open internet with a port from 1024 on count, at the relay and again in the machine. The machine also refuses those of the networks that it is in itself: with IPv6 the devices of a home have addresses of the open internet. The fence of the VM (ADR 0001) stands behind that |
| D | the machine is made to send packets at somebody else | 8 addresses a try that the visitor names, 32 with those from which a packet with the password came (its sender can be made up), 10 tries, 25 small packets to each from each of its own few addresses, and nothing more until the other end has answered with the password |
| D | he asks again and again for what he says is lost, or for key frames, and fills the line of the home | packets are sent again at the rate of the pictures at most; a key frame once a second at most. When his browser says nothing about 2000 packets the try is over |
| D | the direct way dies, or is only half there | 0.5 s without a word and without a packet, seen by each side for itself; then the relay, from a key frame on (section 14) |
| D | the visitor goes on without the relay when the demo is over | the relay closes the device's socket and the device closes both ways; when the visitor's socket ends it says `gone`, and the direct way ends at once. A device that hears nothing from the relay for 40 s closes by itself, so while its line is broken he can go on for that long and no longer |
| E | a fault in the library for WebRTC | it runs in the machine that is there for this one demo, beside the app of a stranger, and holds no secret: the key of the device is spent by then. `demo-gateway` has none of it |

**What we looked up,** on 25 December 2026:

| What | Where |
|---|---|
| each browser must take Constrained Baseline and `packetization-mode=1`; parameter sets in the stream | RFC 7742, 6.2 |
| Firefox takes `42e01f` and `42001f` only; it knows the header for the delay of the picture and gives feedback for the whole line | `dom/media/webrtc/jsep/JsepCodecDescription.h`, `jsapi/PeerConnectionImpl.cpp`, on its `main` |
| Chrome compares the profile, not the level; Safari takes it too (MEASURED, 26.6 on a Mac: it answers `recvonly` with 102 and shows the picture) | libwebrtc, `api/video_codecs/h264_profile_level_id.cc` |
| after 3 s without a picture Chrome asks for a key frame, as long as a packet came in the last 5 s | libwebrtc, `video/video_receive_stream2.cc`. MEASURED: on a glass where nothing moves it asked every 3 s for as long as we looked, because each answer is a packet |
| header `playout-delay` with 0 and 0: show it at once, "gaming, remote desktop" | libwebrtc, `docs/native-code/rtp-hdrext/playout-delay` |
| `jitterBufferTarget`: Chrome 124, Firefox 115, Safari 27; `requestVideoFrameCallback`: Chrome 83, Safari 15.4, Firefox 132 | MDN's browser-compat-data |
| Safari gives a page only candidates that end with `.local`, or `srflx` ones | WebKit, `PeerConnectionBackend.cpp` |
| a muted video, or one without sound, may start by itself with `playsinline`, when it is seen | webkit.org/blog/6784 (2016) |
| "Cloudflare's STUN service at stun.cloudflare.com is free and unlimited" | developers.cloudflare.com/realtime/turn/faq (18 December 2026) |

MEASURED with these descriptions, pion and headless Chromium 151 on one machine, pictures of 402 x 874: Chromium takes the offer and pion the answer; the
device was reached with none of the page's candidates. From sending a picture to seeing it, half of them took at most **5 ms** with the header
and `jitterBufferTarget` 0, and 33 ms without both. A first version also promised the MID header without sending it: Chromium dropped every
picture. Firefox is not tried: no build host has it. Safari: below.

**How the device paces itself:** [section 14](#14-smooth-over-every-line-27-december), which took the place of the first version two days later.

**Tried as a whole,** with the page in headless Chromium, `demo-gateway`, `build-gateway` and a made-up device with the program's own
direct way (`web/tests/demo/both-ways.journey.ts`), on one build host. MEASURED:

| | Inside of the machine | Over the STUN servers of Cloudflare and Google, at the outer address, programs as in the images |
|---|---|---|
| from the visitor's wish to the picture that he sees | 0.1 to 0.2 s | 0.3 to 0.4 s |
| from a cut to the moving picture of the relay | 1.4 to 1.5 s | 1.4 to 1.5 s |
| 580 taps and more while the way changes six times, 100 messages a second at most | each was done once | each was done once |
| the visitor's connection to the relay is cut, and his page keeps the direct one open and goes on answering | nothing comes over it any more after 1.5 s, when we looked | the same |

This holds below the limit of 120 messages a second, which two fingers that move all the time do not reach. Above it the relay lets the
messages wait, and what waits when the demo ends, or when his connection breaks, is not done. The answers to the pings and the words about
the ways wait behind them too: with 138 a second and more for half a minute a new direct way did not always come about.

A network that lets no such packet through, the operator's switch in the middle, the owner's switch and a machine that hangs are tried there as well.

**Safari, between two networks.** MEASURED on 25 December 2026 on the live system: Safari 26.6 in a machine on one Mac, the demo on a Mac in
another network. The direct picture was there 0.9 s after the first one of the relay for an app for iPhone, 0.7 s for one for Android. Taps and the end worked.

**Safari of a simulated iPhone never gets a direct way, and that is the simulator.** It asks each STUN server from another port than the
one that it names (MEASURED with `tcpdump`: it named one and sent from two others). That it asks the device in the same way is INFERRED: more than 80 asks, no answer. Safari on the same
Mac sends all from the port that it names. That a real iPhone does what the Mac does is INFERRED. So a trial of the direct way in a simulator proves nothing;
the demo stays on the relay there and works.

**Not met yet.**

- Two homes with real routers between them, and what is gained from a touch to its picture on a real line.
- Firefox: no build host has it. Safari on a real iPhone: only the simulated one was there.
- When a key frame is only there because something was lost, a picture that builds on an older one which the browser surely has (a long-term reference) would be a fraction of its size. Both encoders can do that; neither is used so.

### 13. A phone outlives its lines (26 December)

A phone has no time limit since 25 December, and its owner pays for each minute. But it ended when the line between its machine and the relay broke
once, for a second; when the relay's pod got a new version and seven days were over; and when `build-gateway` or its database was away for 29 s, all
phones at once. The phone itself was well each time: it is in its machine, and nothing of it is in our services.

**Patterns:** a session that is resumed with a credential of its own (as a TLS session ticket, or the resume token of a message stream); the lease of
section 3 as a **fencing number** for the pods, and the number of the connection as a second one for the device; hand-over instead of draining; static
stability: what runs goes on without the service that starts it; retries with backoff and jitter. The contract has the messages:
[a line that breaks](../contracts/demo-v1/README.md#a-line-that-breaks).

- **The device makes the second key itself.** Its hash goes with the first `hello`, and `build-gateway` stores it (`again_key_sha256`) in the write that spends the
  first key: two facts, one row, one statement. *Rejected:* a second key in the order. Then it is where the first one is, and the app can read both.
  *Rejected:* a first key that works again and again, for the same reason.
- **The app comes into the phone only after `kept`.** From then on the first key is worth nothing, and only then there is somebody on the machine who could read
  it. While `build-gateway` is away in just that moment, the start waits.
- **Exactly one machine for each phone.** The key belongs to one program, and that has one connection at a time. A higher number takes the place of the one
  before, because the relay may take a minute to see that the old one is dead. An old connection that arrives late has a lower number and gets no further.
- **Exactly one pod for each phone.** `build-gateway` decides, and each taking adds 1 to the epoch. A pod that takes a demo also tells the one that had
  it (`POST /internal/v1/demos/{id}/moved`, with the epoch), again and again until that one hears it or the device is there: it may not hear of it from
  `build-gateway`, when that does not answer it alone. As long as this call fails too, both
  have a session, and the device is still in one of them only, because it has one connection. The visitor who is in the other one reads that the line
  is being restored, until he loads the page again. That needs a pod that neither `build-gateway` nor the other pods reach, while the device still does.
- **No answer is no end.** While `build-gateway` is away a pod keeps its demos for as long as that takes, and asks again each second. *Rejected:* a longer lease,
  ten minutes for example. Then a crash of a pod costs each of its phones ten minutes, and an outage of eleven all of them.
- **An "End" is not lost, and it is not over before it is.** The owner pays until his machine ends, so a page that says "ended" too early costs him money without a word. When
  `build-gateway` is away the pod ends the machine itself, over its line, and the visitor reads "ended" when the machine has said yes. When that line is away as well, nobody can end anything. Then the
  wish is in two places that do not fail together: the pod says it to `build-gateway` until that has heard it, also when no socket is left; and the page keeps it, over a reload and also
  over the end of the browser, on a computer in both windows (section 6). It says "the demo has not ended yet" and sends it again in each new connection, to whichever pod has the demo by then. `build-gateway` takes it down from a pod
  that has lost the demo in the meantime, too: a demo is one phone for ever, so there is nothing that an old "End" could mean by mistake (**idempotent and final**, so it needs no fencing number).
  *Rejected:* the relay writes it on a disk of its own. It has none, and the page is there anyway. **What is left:** the pod dies, its page is closed, and `build-gateway` and the line of the machine are
  away, all at the same time. Then the phone goes on, and stands in its owner's list, where he can end it.
- What a pod cannot do while `build-gateway` is away: begin a demo, take one over, let somebody in whose key it has not seen. So whoever loads his page again gets in at the
  pod where he was, and elsewhere the page says that it goes on trying.
- **After an outage `build-gateway` ends nothing for two minutes.** Its rows are old then: a page that waits in the line seems to be gone, a lease is over.
  So a pod of it ends demos by a time only when the database has answered it for two minutes without a gap. "Switched off" counts at once.
- **No time ends a phone whose line is away.** Its owner pays for a phone, and a router that starts anew takes three to five minutes. The machine goes on all that
  time. So the phone keeps its place for as long as its order stands, and one service says when that is over: a person ends it, the time without a touch
  that the maker of the link has set is over (it goes on meanwhile, and the visitor can say that he is here), the machine ends, or **`workloads-svc` has not heard of the
  Mac for 15 minutes** (`ProviderSilentLimit`; a Mac asks every 10 s). *Rejected:* two minutes in the relay, as this section had it at first. Two services then
  decide the same thing, and the one that knows less decides first.
- **A phone is its machine.** An order that a Mac has lost goes back into the queue once, and another Mac builds anew. For a phone that is wrong: the next machine is another
  phone, without what was in this one, and its key is spent. So `build-gateway` ends the demo as soon as it reads that the order was taken back, and gives no Mac
  the order again (`NotAnew`). A machine that never said hello is no phone yet: that one is tried once more elsewhere, and the visitor only waits longer.
- **A Mac that comes back later** still has the machine, running. With its first answered question it hears which orders are its own, and stops and deletes every other
  machine, within 10 s or so. What it says about the order gets `409`, so nobody is paid for it, and the order was closed as "given up", so nobody pays. A Mac that never
  comes back and stays on could not hear any of that. So **the program in the machine ends itself after 24 hours in which it had no connection at all.** That is the one clock
  here, and by then the order is over for almost a day. It would also end a phone whose Mac is heard of and whose machine alone finds no way to the relay for a day.
- **A line that is dead without a word is seen after 6 s, and what was in it is thrown away.** A router that starts anew ends no connection. For up to 54 s the visitor touched a still picture, and
  when the line lived again all of it was done at once, on whatever was on the glass by then. A payment, for example. Now each of the two asks: the relay sends a `clock` every 2 s and the device sends it back,
  a **heartbeat** on the level of the messages, because the answer to a ping may come from a pod in between. After 6 s without anything the visitor reads that the line is being restored, and
  from then on what he does stays with him. What he did before that has a time on it (`at`), and the machine does nothing that is more than 2 s late (**a deadline that travels with the work**). It
  compares with the fastest message of the last minute and not with a clock, so a wrong clock in a machine throws nothing away. *Rejected:* that the relay drops what is old. It has written all of it to the
  system long before anybody knows that it does not arrive. *Rejected:* to end the connection after 6 s. A line that stands still for ten seconds then costs a new connection and a new picture each time.
- **At each new connection all fingers go up,** also when the direct way goes on. The word that he has lifted one may be lost there, and a finger that stays down holds on to what is under it. When
  he is in the middle of a swipe just then, he has to begin it again.
- **When nobody could use a phone is written down,** because its owner shall not pay for that: `build_gateway_demo_gaps`, a row for each time, `lost_at` and `back_at`
  (NULL: it is away). It begins with the last sign of the machine, not when somebody noticed, and ends with its next `hello`, or with the demo. While the visitor has
  the direct way nothing is counted, since he uses the phone. The pod says each gap until it has an answer (**at-least-once, idempotent by its beginning**), so an outage of
  `build-gateway` loses none. Between two pods nobody can say it: there `build-gateway` opens the gap, when a pod gives the phone away, or from the last renewal of one that is gone.
  It does so in its next round, so the end of a phone comes no nearer while no pod of the relay runs. A pod that had the phone all the time and only did not reach
  `build-gateway` takes that gap back with its next renewal.
  In doubt a gap is a few seconds too long and never too short. Where two of them lie over each other the time counts once.
  What this time does to the bill: [ADR 0004](./0004-paying-for-builds.md), "Without a line".
- **A pod that stops** tells its machines to connect again and gives its phones away, all at once. So it stops within seconds and has five minutes, not seven
  days (`DEMO_GATEWAY_STOP_MINUTES`). It needs them when `build-gateway` is away in that moment: nobody else could take the phones, so they stay. When the five
  minutes are over too, the machines go on trying by themselves, and get in when `build-gateway` is back.

What a visitor notices: a break of a second, or a new version of the relay, is a still picture for one to three seconds. A longer one: a sentence over the
picture. After two minutes another one: the Mac has lost its connection, the phone goes on by itself and comes back when the connection does, and a button to end
it. It names no time, since nobody knows one. Until the phone is back the page takes nothing that would be lost: no touch, no key, no button, and the field for text is
locked with a word why, and keeps what is in it. On the direct way he notices nothing for 40 s. Who presses "End" reads that the demo is ending, and when that takes more
than 3 s that it has not ended yet, why, and that the page has to stay open.

| | Threat (STRIDE) | What stands against it |
|---|---|---|
| S | the maker of the app reads the first key in the machine, and connects as the device | it is spent before the app comes in: `409`. In the moment between the two the relay has had a device already: 1012 |
| S | he looks for the second key | it is in no file, no variable, no log and no program that we start; it is in the memory of our program. **What is left:** who gets the rights of our program in the machine can read its memory. He is in the machine of this one phone then, and the key opens no other |
| S | the second key of one phone at another one | the hash is in the row of one demo, and the id is in the path |
| T | somebody who knows the first key sends a hash of his own later | the first hash counts, and only in the write that spends the key |
| R | a phone changes its pod, or its machine comes back | one line in the log each, with the number, without a key or a hash; `demo_gateway_device_lines_total` |
| I | the hash of the second key goes to the page | the relay writes each message anew, and has no field for it there |
| D | a device that connects again and again takes the places of its demo | 8 sockets of a demo; pauses with a random part |
| E | another pod's call `moved` ends sessions | the token of the pods, a listener that no Service has, and an epoch that has to be higher |

### 14. Smooth over every line (27 December)

**Context.** The direct way was there, and nobody had measured how it feels on a line that is not good. So there is a stand now (`bash demo-device/lab.sh`): the real
program with its encoder, the real relay, the page's own code and Chromium, over a pretended line with a width, a length, losses and a change in the middle. Each picture carries the time at
which it was painted, and one clock says how old it is when it is seen, whichever way it went. What it showed: a picture four seconds old after the line had become narrow, 37 stops at 5 % loss,
and up to 7.6 s without a picture when somebody leaves his Wi-Fi.

**Patterns:** a delay-based estimate from the feedback about each packet (transport-wide congestion control; a standing queue as in CoDel, RFC 8289); pacing at the rate of the narrow place, so that the queue is
here and nowhere else; selective repeat with a tail loss probe (RFC 8985); an ICE restart (RFC 8445, 9); happy eyeballs (RFC 8305) for the page's connection to the relay; a failure detector on the level of the messages.

- **The rate comes from the line, and not from steps on a timer** (`demo-device/internal/direct/line.go`). About every 60 ms the browser says when each packet came. When even the quickest one of 150 ms is 50 ms
  later than the way explains, a queue stands: what came through meanwhile is what the line carries, so the rate is there with **one** look and not after some halvings. Up it goes quickly to what the line is known
  to carry, and slowly beyond. Losses up to one in ten are how radio is, and no reason to send less. *Rejected:* pion's own estimate (`gcc`): it is made for a stream that may be late by some hundred ms.
- **A packet goes out at the pace of the narrow place.** A key frame is ten times as large as the pictures after it. Whoever sends it at once puts it into the queue of a router, and the finger's picture behind it.
- **What is lost is sent again before the browser asks,** and twice, 6 ms apart: who loses one packet of fifty loses the second one as well once in fifty times. The last packet of a picture goes twice on a line that loses some,
  because behind it comes nothing from which the browser could see that it is missing. When so much is missing that it would take longer than 0.2 s, a key frame comes instead, once the queue is empty.
- **Fewer pictures on a narrow line, and not worse and worse ones:** 30 a second from 1,500 kbit/s on, 14 at 700. The encoder left some out by itself before, in the wrong moments.
- **On a narrow line the first pictures go over one way.** While a direct way is tried both ways get the same pictures, and below 1,500 kbit/s that was too much for the line: the relay rests for 1.5 s then.
- **Another network ends no connection.** Certificates, keys, channel and decoder are the same when somebody walks out of his Wi-Fi; only the way is gone. So both ends keep them for 30 s, and the next try asks for
  another way for the same connection. *Rejected:* a new connection each time, as before: 5 s of waiting and a second more for the handshakes. *Rejected:* two ways at once all the time (as Multipath TCP does): a browser gives a page one network.
- **The relay is watched as well.** Its way over TCP says nothing when the network is gone. So the page asks after 0.3 s of silence and opens a second connection beside the first one, 0.4 s later at the earliest and later on a line that is always slow;
  whichever speaks first goes on. A visitor in a network that lets only port 443 through has this and nothing else, so the relay follows his line in the same way (`flow.go`): pings behind the pictures say how long one had to wait and how much came through.
- **The finger never waits behind a picture.** It goes over both ways, and against the pictures. What it waits for is its answer, and that is what the queue makes late.
- **Nothing of this is a setting,** and each of the three parts can be older than the other two: new fields are left out by who does not know them.

MEASURED on 27 December 2026 on one build host, headless Chromium, one visit of 10 to 24 s each, all times in ms: **before → after**. A finger is the time from the touch in the page to the first picture that shows it; "never": not within the visit.

| Line | direct after | age of a picture, half of them / 95 % | finger, half / worst | longest gap / gaps over 200 | pictures a second |
|---|---|---|---|---|---|
| good line, 40 ms there and back | 629 → **879** | 48 / 64 → **49 / 66** | 69 / 97 → **74 / 98** | 52 / 0 → **51 / 0** | 30.7 → **30.9** |
| the same, only the relay | never → **never** | 47 / 65 → **49 / 66** | 73 / 95 → **67 / 96** | 271 / 2 → **50 / 0** | 28.1 → **30.9** |
| 2 % lost, 40 ms | 699 → **850** | 49 / 103 → **48 / 84** | 97 / 157 → **78 / 126** | 221 / 1 → **83 / 0** | 19.2 → **29.3** |
| the same, only the relay | never → **never** | 45 / 80 → **54 / 90** | 77 / 171 → **74 / 114** | 170 / 0 → **76 / 0** | 29.6 → **30.1** |
| 5 % lost, 40 ms | 778 → **1178** | 78 / 176 → **57 / 98** | 153 / 554 → **89 / 129** | 506 / 37 → **109 / 0** | 8.1 → **27.4** |
| 2 % lost, 100 ms | 1737 → **1832** | 78 / 180 → **87 / 176** | 136 / 293 → **165 / 255** | 278 / 3 → **170 / 0** | 21.8 → **24.9** |
| 1 Mbit/s, 60 ms | never → **2445** | 2479 / 3244 → **128 / 212** | 2704 / never → **187 / 279** | 354 / 3 → **156 / 0** | 18.7 → **16.6** |
| the same, only the relay | never → **never** | 985 / 1779 → **145 / 311** | 1129 / 1902 → **197 / 415** | 213 / 1 → **109 / 0** | 16.9 → **20.1** |
| 6 Mbit/s, for 7 s only 0.7, and back | 995 → **790** | 75 / 2946 → **66 / 220** | 661 / 3767 → **102 / 753** | 878 / 25 → **552 / 12** | 5.3 → **20.7** |
| the same, only the relay | never → **never** | 65 / 1108 → **61 / 339** | 130 / 1272 → **109 / 967** | 254 / 1 → **454 / 3** | 14.9 → **21.8** |
| from Wi-Fi into the mobile network | 597 → **535** | 61 / 93 → **73 / 108** | 7583 / never → **1265 / 1430** | 6749 / 2 → **962 / 1** | 7.5 → **28.7** |
| the same, only the relay | never → **never** | 62 / 94 → **75 / 108** | 7576 / never → **1272 / 1837** | 7613 / 1 → **1854 / 1** | 7.6 → **26.6** |
| UDP ends in the middle | 645 → **549** | 47 / 61 → **48 / 73** | 89 / 1236 → **79 / 607** | 1185 / 1 → **607 / 1** | 13.8 → **29.3** |

After the walk out of the Wi-Fi the picture goes on after 962 ms (6.7 s before) over the relay, and directly again after 1951 ms, over the same connection. When only the direct way dies the relay takes over after 607 ms. No finger is lost or done twice by that
(`TestDirect_GoesOn`, and the journey `both-ways`). Processor time of the program with its encoder: 16 % of one core on a good line and 3 % when nothing moves, no more than before.

**What this does not say.** The line is a pretended one, on one machine and with Chromium. The encoder is OpenH264 as in the machine with Android; an iPhone's picture comes from Apple's encoder, which follows the rate but is told nothing about fewer pictures.
A fall of the line to a tenth still costs one stop of half a second to a second: what is in the queue of the router then is lost or late, and a key frame has to go through the narrow line.
The rate is below what the line carries after 0.4 s (`TestLine_Changes`). But at 700 kbit/s the pictures come less evenly than on a wide line: as long as it was so narrow, a tenth to two fifths of them, another part in each run, were
between 0.3 and 0.8 s old. Before, they were up to 3.8 s old until the line was wide again.

**Firefox and Safari** get nothing that only Chromium has. That Firefox says when each packet came is in section 12. Looked up on 27 December 2026: `getSynchronizationSources` for a video since Firefox 68, Safari 12.1 (MDN's browser-compat-data).
A bug of Firefox lets a video freeze when the header `playout-delay` says 0 only after some packets without it (1771101, open): ours have it from the first packet on, and for that case the report says that it works. Neither browser is on our build hosts, so both are not tried.

**Not possible by nature, so the relay stays:** a network that lets only port 443 of TCP through, and two routers that both give a new port for each other end. UDP on port 443 would help some company networks and needs an entry that takes it (HTTP/3); ours does not today.

## Not met yet

- `demo-gateway` calls `build-gateway` with a static token only. The others show a token of the cluster too by now (`token: shown` in
  `infra/k8s/connections.yaml`), and `build-gateway` counts their calls, not this one. Before `build-gateway` refuses callers without
  such a token, `demo-gateway` needs it as well: that mark in its row, the volume, and its name in `coordinator/shared/workload`.
- **A person is known by his account only.** An operator sees the makers in the table of the links and can end those (runbook).
- **Who has a link can use it up.** So the maker gives it to people whom he knows, and makes a new one when it is over.
- Traces have no span per message, on purpose. Metrics are on `/metrics`, as with the other services here.
- In the 6 s before a dead line is seen, what the visitor does is lost without a word, also a text that he types. The picture stands still meanwhile, and a text that came later could land in another field.
- When the visitor's own line to the relay stands still and lives again, what he did in that time comes at once, and nothing in it says how old it is: the page puts no time on it. Only his browser knows when he did it.
- When the machine itself starts anew, or the program on the Mac, the phone is gone: the second key is in its memory, and the phone was too.
- A machine that hangs while its Mac is well, or whose app has silenced our program, looks like one without a line, for as long as nobody ends it. The visitor is told that he may. After the free time it is charged again (ADR 0004, "Without a line").
- No sound.
- A screen reader gets everything around the picture and nothing inside it: the device sends a film. The simulator has the
  texts of the app (its accessibility tree), so a later message can carry them.

## Consequences

- `demo-gateway` has no pod and the switch is off until a demo has worked on a real Mac. The page `/demo` exists; nothing links to it.
- The program for the device (`demo-device/`, 4.5 MB packed) is built into the image of `build-gateway`, so the two always fit together, and a
  new version is a new image. A ConfigMap was the first choice and holds 1 MiB at most. The image grows by those 4.5 MB (2.7 before the direct way). The program
  itself needs a Mac only to run. What only Apple's compiler makes can lie in it ready-made: an order of our own makes it once, `demo-device/programs.lock` names it by
  its checksum, and a machine takes it only for the same sources and flags on a macOS that is not older. Else the machine compiles it with the Xcode that is there, which
  takes 5 to 13 s of each opening (measured). *Rejected:* keeping it on the Macs of others, where a stranger's app has run; a Mac in our own build of the image, which has none.
- One more service to run: 32 MiB at rest, one replica. It stops within seconds, and phones go on in the next pod.
- While demos are the only work of a Mac, a build that comes in waits for a VM slot if one Mac has only one: until the phone is ended.
- The time from "Start" to the picture is that of a fresh VM, and then the start of the simulated iPhone. Measured on a real Mac, from
  the order to the first picture: 219 s, and about 60 s when the image of the VM holds an iPhone that was started once. The page
  says at which step it is and how long a start can take: all but one of the last ten took no longer. Until there are ten it says
  4 minutes, or more if one took longer. So the sentence follows the image by itself, and nobody has to change a number.

**Status:** Accepted
