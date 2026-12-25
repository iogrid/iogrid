# ADR 0006 — Trying an app in the browser: a relay of its own, a link that is a capability

Date: 2026-12-24. Issue #862, point 2. Builds on [ADR 0001](./0001-ios-build-isolation.md) (a fresh VM per order) and
[ADR 0003](./0003-ios-build-delivery.md) (what an order is). This is the server and the page. The program inside the VM is
work of its own; the messages between the two are in [`docs/contracts/demo-v1`](../contracts/demo-v1/README.md).

**Marks.** READ = seen in the code on `main` at 72aa796c. MEASURED = with a test of this change. INFERRED, ASSUMED = not checked.

## Context

A build for the iOS simulator runs on any Mac, and its picture can be sent to a browser. So a person without an iPhone can
try an app. The visitor is a stranger without an account. The machine stands in somebody's home. The maker of the app pays.

## Decision

### 1. A demo is an order

A demo is an ordinary order of `build-gateway` in the workspace that made the link: source (the app, and our script), one
secret (the key of the device), a time limit, a VM of its own that is deleted afterwards, trusted Macs only. The programs on
the Macs are not changed. *Rejected:* a kind of workload of its own. It would need its own line, limits, isolation and bill.

- `needs_vm` is always set: not even the owner of a Mac runs a demo of his own app without a VM, for the visitor is a stranger.
- It is metered like each build, in the maker's workspace, because it is one. `Job.DemoID` names the demo: the ledger of
  [ADR 0004](./0004-paying-for-builds.md) can give demos a price or a budget of their own there.
- The results of a build are kept as long as a link to it lives (7 days instead of 3), and count as stored for the maker.

### 2. Two services

| | `build-gateway`, packages of their own | `demo-gateway`, new |
|---|---|---|
| Has | links, demos, limits, orders; the only writer | nothing. A session lives in the memory of one pod |
| Calls | `/v1/builds/{id}/demo-links`, `/v1/demos`, `/v1/demos/{id}/state` | the two WebSockets `/v1/demos/{id}/view` and `/device` |
| May reach | database, object store, `workloads-svc`, as before | `build-gateway`, and pods of its own |

Why the sockets are not in `build-gateway`:

- **Trust.** That process holds the key of the customers' secrets, the login of the database and of the object store. The
  parser of binary messages from strangers does not belong beside them. `demo-gateway` has one token for one call.
- **Roll-out.** Each push to `main` rolls every service (READ `coordinator-ci.yml`). A stream ends 5 s after the signal to
  stop (READ `shared/server`), and a demo lasts 10 minutes. `demo-gateway` waits 12 minutes, `build-gateway` need not.
- **Load.** 10 demos at 3 Mbit/s are 30 Mbit/s in and 30 out. That takes nothing from the uploads of builds here, and the
  memory is bounded: at most about 5 MiB per demo (a line of 2 MiB, and one message of 1 MiB in each hand), 50 MiB for 10.

*Rejected:* the calls of the visitor in `demo-gateway` too. They write the database, and a store has one owner.

### 3. How the visitor and the device meet

A demo is held by one pod. **Pattern: a lease with a fencing number.** The first pod that gets a socket for a demo takes the
lease from `build-gateway` (`POST /internal/v1/demos/{id}/hold`; the row in PostgreSQL decides), renews it every 5 s and
loses it 30 s after the last time. Each taking adds 1 to the number; a call with an old number gets `409`, and that pod drops
the session. A pod that cannot renew drops it by itself after 29 s, counted from before its last call that was answered, and no call
of it lasts longer than that. So the old holder is gone before a new one can begin.

A pod that gets a socket for a demo of another pod **connects to that pod and passes the messages on**, one at a time. So
the two TCP connections slow each other down as one would, and back-pressure still works. A passed-on socket is never
passed on again: if the holder has changed meanwhile, both ends connect anew.

- *Rejected:* a relay over NATS core. Its message limit is 1 MiB, a picture with its header can be larger; a slow reader is
  cut off instead of slowing the sender; and what strangers see and type would pass a broker that every service can read.
- *Rejected:* sticky sessions at the edge. The device and the visitor have no common address or cookie.
- **CAP:** consistency. While `build-gateway` is away no new demo begins and running ones go on for 30 s. A roll-out of
  `build-gateway` starts the new pod first, so it is not away.
- The renewal every 5 s also brings the state of the order (what is before it) to the visitor. It is the one poll here. An
  event would need a consumer on every pod for one number that changes every few minutes.

### 4. Capability links

| What | Where it is | How long |
|---|---|---|
| Reference of the link, 256 random bits | in the part after `#`, which a browser sends to nobody; in the body of `POST /v1/demos`. Stored as SHA-256 | 7 days, 20 starts |
| Key of the visitor, 256 bits | in an answer, then in the first message of the socket. Stored as SHA-256; in the browser in the tab, on a phone also outside of it until the end | one demo |
| Key of the device, 256 bits | a sealed secret of the order; `Authorization` of its socket. Stored as SHA-256 | one demo, once |

Nothing secret is in a path, a query or a sub-protocol, because those are written to logs on the way. Hashes without a salt
are enough for 256 random bits. The device's key is **spent at its first `hello`**, not with the connection: an answer that
is lost on the way must not cost the demo. After that a second device is refused.

The calls and sockets are on the host of the build service, the page on the website's. So no cookie of the website reaches
a service for strangers, and the page may connect to one host only. The browser's `Origin` is checked against a list for the
visitor's calls and socket; the device's socket refuses every `Origin`, so no website can play the device.

### 5. WebSocket, back-pressure

**WebSocket, not WebRTC.** The entry has no UDP. WebRTC would run over TURN on TCP: the same delays as a WebSocket, and a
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

| Reason | When |
|---|---|
| `ended_by_visitor` | he pressed "End" |
| `left` | he has closed the page and did not open it again within 30 s, or was away for longer than he may be: 5 minutes in the line, 2 with a Mac |
| `idle` | 2 minutes without a touch or a key. The warning has a button "I am still here" (WCAG 2.2.1) |
| `time_over` | 10 minutes after the first picture |
| `device_lost` | the device's socket or its order ended |
| `start_failed` | the order ended before a picture came, or none came within 15 minutes of the begin on the Mac |
| `no_machine` | no Mac took the order within 30 minutes of "Start", the line included |
| `link_ended` | the maker ended the link |
| `switched_off` | an operator switched demos off |
| `interrupted` | the pod with the session is gone |

`build-gateway` writes the reason once; later ones change nothing. The order is cancelled in the same round and again until
it has ended, so no failure leaves a machine running longer than the time limit of the order. The link gets its start back when
no picture came, for three reasons only: `no_machine`, `switched_off` and `interrupted`. All others can be brought about again and
again: by a visitor who leaves, or keeps away until the time is over; by an app that is broken; by a maker who has no room for the
order. With such a start for nothing one link could use machines without end, which its maker pays, or in minutes all the starts
that he has for a day. The price: a start that fails by a fault of ours costs the link one of its 20 too, and the page does not
promise it back.

**Roll-out of `demo-gateway`:** a pod that is told to stop goes on with demos that have a device, up to 11 minutes. The
others are closed with code 1012, and the page connects again at once, to the new pod. **A crash** ends its demos with
`interrupted`; the device's key is spent, so the page offers a new start. Whoever still waits in the line keeps his place: the page
connects again, and his time to do so begins with the end of the old lease. The same holds when the database was away for a while.

**A visitor with a phone** is the first one who opens most links, and his way has to work. A phone locks itself after half a minute
without a touch, and stops the page.

- The page keeps the screen on from the click on "Start" to the end (Screen Wake Lock), and asks for that again when it comes back. A
  phone may refuse it, to save power for example. Then the page tells him to touch it now and then.
- He may be away: 5 minutes in the line, and 2 minutes once a Mac works for him, which is as long as a demo runs without a touch. So a
  Mac works for nobody no longer than before he had a phone in his hand. The page says that time, and has it from `build-gateway`.
- In the line it costs nothing, because nobody gets a Mac who is away. His place is kept, others go first, and he is the next one when
  he is back. Who is away the relay knows after half a minute, so whoever leaves in the very minute in which his turn comes has only the
  2 minutes.
- The time counts from the last sign of him, a message or the answer to a ping, not from when the relay notices that the line is dead. A page
  that was hidden for more than 20 s connects anew when it is seen again, and says that he is here.
- A browser that closes the connection itself (1000, 1001) has closed the page or loads it again: then 30 s are enough. So the machine
  of a tab that was closed is deleted as soon as ever.
- When a phone needs its memory, it ends the whole browser, and the tab comes back without what it knew. So on a phone, which is what a
  finger is used with, the key of the demo is in `localStorage` too, until the demo is over and for an hour at most. The page finds it with the link or
  without. On a computer it is not: that one can belong to several people, and the next one would find the app with what was typed.

*Rejected:* a hidden video that keeps the screen on where the lock is refused. It works against what the owner of the phone has set.
Not tried on a real iPhone yet: that Safari behaves so is INFERRED from Apple's documents.

### 7. Limits, so that builds do not suffer

All are settings. In one transaction under one lock, so two starts do not both get the last place.

| Limit | Default | Answer |
|---|---|---|
| on or off, for the whole function | off | `503 switched_off`; running demos end within 5 s of the new setting |
| links per build; life; starts per link | 5; 7 days; 20 | `409 too_many_links`; `410 link_expired`, `link_used_up` |
| links that a workspace makes at a time | 1 in each pod | `429 one_at_a_time` |
| starts in a row without a picture, on a Mac | 3, then the link has ended | `410 app_does_not_start` |
| open demos per link | 1 | `409 already_running` |
| open demos per workspace, and per person who made their links; starts a day, also of each | 2; 100 | `429 too_many_for_workspace` |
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
after 30 that there was no Mac, and is the next one when he starts again. When an order is refused because its maker has too many
builds, that demo goes behind all the others, and the next one of the same maker does not go with it. When a fault of ours prevents
it, that demo keeps its turn and is tried again 10 s later: the fault would hit the next one too. A demo that has its order keeps
the place, so nothing of the maker's may hold up an order. Its source does not count among the uploads he may have at a time, nobody
but us can send it, and the demo ends when there is no room for it. And every order runs on the Xcode that a build gets by default,
whatever the app was built with: for another version there may be no trusted Mac. An app that needs a newer iOS than that one has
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
any of them can use is shared, and only a flood of calls lets one of them shut the others out:

- **Tries with an unknown reference** have no limit: 256 random bits cannot be guessed. Such a try is answered after one read of an
  index, before the lock of the starts, and all calls of visitors share 4 of the 10 connections to the database in each pod, so the
  builds keep theirs. Up to 2000 calls wait for one of the four, up to 3 s, in the order in which they came; whoever is one too many
  hears `503 busy` at once. So who calls faster than the four can answer, some thousand times a second, does keep visitors out for as
  long as he goes on. He does not reach the demos that run or begin: the keys that `demo-gateway` asks about have 2 places of their
  own. The body of a call has 64 KB and 20 s, as at most routes of the service, and a start takes its place only when it is
  there.
- **Sockets without a key:** 100 in each pod. When one more comes, the one that has been silent the longest has to go, at once and
  without the word that a WebSocket ends with: waiting for its answer would keep thousands of them in a flood. The page
  shows its key at once, so 100 silent sockets do not keep it out. Whoever wants to has to open 100 new ones within the one round
  trip that the page needs for its key, about 1000 a second at 100 ms, and go on with it: the page tries again by itself.
- **Devices whose key is not checked yet:** 100 wait in each pod, one more hears `503` and tries again. Keys are checked 10 at a
  time.
- **Sockets of a demo that this pod has** wait behind none of those: nobody can guess the id of a demo, so its visitor and its device
  have places of their own. Its visitor does know it, so not more than 8 devices of one demo wait.
- **Sockets with a key:** 8 of one demo, 400 in each pod.

A flood that fills the line of the entry itself is the business of the entry.

### 8. What is never stored or logged

Pictures, touches, keys and text are in memory until they are sent on, and in no log, metric or trace, neither here nor in the
page. The logs have the id of the demo, its state, its reason, counts and times. The page loads no analytics, no wallet and
no third-party script, and takes the reference out of the address bar before anything else.

One place is out of its reach: the browser's own history, on the disk of the visitor, keeps the address of the first load with the
reference (MEASURED: it is in the history file of Chromium). So whoever uses the same browser profile later can start the link as long as it lives. He gets
a fresh machine and nothing of the first demo. A reference that works once would prevent it, and a link that is opened again on
another day would be dead; the maker's 7 days, 20 starts and `DELETE` limit it instead.

### 9. Threats (STRIDE)

| | Threat | What stands against it |
|---|---|---|
| S | a stranger guesses a link or a demo | 256 random bits; equal answers for unknown and foreign ones |
| S | a website plays the device, or connects a visitor's browser | `Origin` refused on the device's socket, and on a list for the visitor's |
| S | a program of the maker in the VM plays the device | it can: the app's maker owns this order. It reaches only this visitor's page, which takes pictures and five kinds of short messages, and shows no text of a device as HTML |
| T | huge or broken messages | size, rate and form are checked before anything is passed on; JSON must have one `t`, once |
| R | who made a link that is misused? | link, workspace and user are stored; the maker answers for the app, an operator ends the link |
| I | the visitor learns where the Mac is | the relay ends both connections; the device's messages have no field for it, and unknown kinds are dropped. The phone says that it is at a made-up place, and its other programs are covered, Safari too. **What is left:** the app itself, or a page of the web inside it, can show the address of the line, and such a page can lead on to any other; every server that the app calls sees that address, and so the region. The maker of the app answers for that, and reads it when he makes the link |
| I | the visitor attacks the home network of the Mac from inside the app | the VM's fence (ADR 0001) is the same as for each build: the app is code of a stranger there anyway |
| I | an operator or a log reads what is typed | section 8 |
| D | many sockets, slow ones, 100 idle ones | first message within 5 s, the oldest silent one makes room; places per demo and in all; bounded lines |
| D | one stranger closes demos for all | no limit on an address, and no shared count that he can use up. What a flood of calls still does: section 7 |
| D | a link is spread and burns the maker's minutes | 20 starts, one at a time, 2 per workspace and maker, three failed ones in a row end the link, `DELETE` ends it at once |
| D | demos take the only Mac | section 7 |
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

## Not met yet

- `demo-gateway` calls `build-gateway` with a static token only. The others show a token of the cluster too by now (`token: shown` in
  `infra/k8s/connections.yaml`), and `build-gateway` counts their calls, not this one. Before `build-gateway` refuses callers without
  such a token, `demo-gateway` needs it as well: that mark in its row, the volume, and its name in `coordinator/shared/workload`.
- **Who makes a second account is a second person.** Each brings him 2 places and a turn of his own, for one successful build and pages
  that stay open. Nothing here can tell them apart. An operator sees them in the table of the links and can end those (runbook).
- **Who has a link can end it.** He can use up its 20 starts, and three demos in which he takes the places of the device away look as
  if the app did not start. The maker makes a new link.
- Traces have no span per message, on purpose. Metrics are on `/metrics`, as with the other services here.
- A device that loses its connection for a second loses the demo. A key to resume is possible later without a new version.
- No sound.
- A screen reader gets everything around the picture and nothing inside it: the device sends a film. The simulator has the
  texts of the app (its accessibility tree), so a later message can carry them.

## Consequences

- `demo-gateway` has no pod and the switch is off until a demo has worked on a real Mac. The page `/demo` exists; nothing links to it.
- The program for the device (`demo-device/`, 2.7 MB) is built into the image of `build-gateway`, so the two always fit together, and a
  new version is a new image. A ConfigMap was the first choice and holds 1 MiB at most. The image grows by those 2.7 MB. The program
  itself needs a Mac only to run: its Swift part is compiled in the machine by the Xcode that is there.
- One more service to run: 32 MiB at rest, one replica, up to 12 minutes to stop.
- While demos are the only work of a Mac, a build that comes in waits for a VM slot if one Mac has only one: as a rule up to
  12 minutes, at worst 25 (15 without a picture, then 10 with one).
- The time from "Start" to the picture is that of a fresh VM, and then the start of the simulated iPhone. Measured on a real Mac, from
  the order to the first picture: 219 s, and about 60 s when the image of the VM holds an iPhone that was started once. The page
  says at which step it is and how long a start can take: all but one of the last ten took no longer. Until there are ten it says
  4 minutes, or more if one took longer. So the sentence follows the image by itself, and nobody has to change a number.

**Status:** Accepted
