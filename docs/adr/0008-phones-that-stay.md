# ADR 0008 — A phone in the browser stays: it has an owner, a name and its data; the machine under it does not

Date: 2026-12-26. Related: #865 (Apple's licence), #904 (Android). Builds on [ADR 0001](./0001-ios-build-isolation.md) (a fresh
machine per order), [ADR 0003](./0003-ios-build-delivery.md) (order, trusted Macs), [ADR 0004](./0004-paying-for-builds.md) (balance and
holds), [ADR 0006](./0006-demo-in-the-browser.md) (picture, relay, links) and [ADR 0007](./0007-android-builds-and-demos.md) (Android).

**Marks.** READ = in our code or records on `main` at 267918225, or on the page named, on 25 and 26 December 2026. MEASURED = tried on a
real Mac, in the record named. INFERRED = concluded, nobody has tried it. ASSUMED = a number that we chose. **Pieces 1 to 3 are
built, and of piece 5 the saving while a phone runs** (sections 10 and 11), the others are not. What has to be measured first stands under "Not met yet".

## Context

For somebody who is signed in and pays, **a phone stays by default**: with its apps, its sign-ins and its data. A temporary phone is a
choice. Today there are only temporary ones:

| Fact | |
|---|---|
| Every phone is a demo: opened by a link, without an account, its machine deleted at the end. It has no time limit since 25 December 2026 | READ ADR 0006, 6 and 7 |
| It is an ordinary order in the workspace of whoever made the link. That of a build lasts two hours at the most, that of a phone has no such end | READ ADR 0006, 1 and 6 |
| When a demo is over the order is cancelled in the next round, and a cancelled order brings nothing back | READ `demos/round.go:92-152`, ADR 0003 |
| The machine deletes machines of orders that it finds at a start | READ `daemon/crates/workload-ios/src/tart.rs:497-523` |
| Apple allows two running machines with macOS on a Mac. Our program runs two only from 24 GB on; a Mac with 16 GB runs **one in all**, iPhone or Android. One iPhone (8 GB) beside one Android phone (4 GB) is written for it, not merged and not tried on a real one | READ ADR 0001, addendum 4; `workload-ios/src/lib.rs:186-222` |
| First picture: Android after 13 s (M4, 24 GB). iPhone after about 60 s when the image holds one that was started before, 219 s when not | MEASURED, ADR 0007; ADR 0006, consequences |
| The device program comes with each order out of the image of `build-gateway`. The time limits of a session come from `build-gateway` with every renewal of the lease | READ `demos/order.go:27-122`, `demos/hold.go:38-64`, `demo-gateway/internal/relay/session.go:85` |
| The store for files is one bucket of 6 GiB. All builds of all customers share 5000 MB of it, sources and results lie there as they came | READ `docs/RUNBOOKS.md` 7.5; `internal/builds/files.go` |
| Builds and phones are paid: a phone in slices of 10 minutes from the balance of its workspace, renewed while it runs | READ ADR 0004, 3 |

So a phone that stays needs no new program on the Macs, for the part that saves it comes with the order. What has to grow is the store.

## Decision

### 1. A phone is a thing, an opening is an order

Two things are told apart that are one today:

- **The phone** has an id, an owner (a workspace, and the person who made it), a name, a platform, limits, people who are let in, and
  saved data with a version number. It lives until its owner deletes it. It is a row, and it holds no Mac.
- **An opening** is one stretch of time on one Mac: today's demo with today's order, lease, relay, direct way and fresh machine. It takes
  the phone's newest data in and gives a newer version back.

**An opening has no time limit** (decided on 25 December 2026: whoever pays uses his phone as long as he wants). It ends when its owner ends it, when
his balance is used up, or when the Mac is gone. Any other end is a wish of the owner and empty by default: after some time without a touch, on
a day, at an amount.

| State | What is true | Goes to |
|---|---|---|
| `paused` | the data lies in the store, no Mac works | `running` when somebody opens it; `deleted` |
| `running` | there is an opening. The page shows its step: waiting for a Mac, starting, open, saving | `paused` once it is saved; `moving` |
| `moving` | an opening ended because the owner of the Mac needs it. Its page begins the next one as soon as it is saved; when no Mac is free it waits in the line | `running`; `paused` when nobody is at the page, and then one press opens it |
| `deleted` | nobody can open it. It can be brought back for 7 days (ASSUMED), then its key is deleted | `paused` by "Bring back"; gone |

A phone that was never opened is `paused` with nothing saved. **One phone has one opening at a time.** Each opening gets the next number
of that phone, and only the opening with the newest number may save (lease with fencing number, as in ADR 0006, 3).

**A phone has a size, and an opening keeps the one that it began with** (27 December 2026). Whoever makes a phone, or a link that shows an Android app, chooses small,
normal, large or tablet: four words that everybody knows, and no list of models that is old in a year. What an app sees of a size is its points, 360 by 640, 411 by 914,
448 by 996 and 800 by 1280 on Android, so those four show whether it fits. The size belongs to the phone like its name. A change counts from the next opening on, and what is saved goes
along: it belongs to no size. The order says the word alone (`DEMO_SIZE`, [demo-v1](../contracts/demo-v1/README.md)), and the program of the device, which comes with each order,
knows the form. So no owner of a Mac has to update anything for it. What was made before there were sizes stays small, which is the form that it had.
An iPhone has the same four words: 375 by 667, with a Home button, 402 by 874, 440 by 956, and an iPad with 820 by 1180. Each is another simulated device, and nothing that is
kept belongs to one (`demo-device/iphone_stay.go`): the next opening lays the same folders into the other model of the same iOS. Only the home screen of an iPad has a list
of its own, which goes along beside that of the phone, so both are there on the way back. An iPhone behind a link keeps its one size, because the parts of the glass that are
closed there are measured for that alone.
Tried on a real Mac on 27 and 28 December 2026 (`demo-device/try/stay`): a phone of each kind went through all four, and each opening found the apps, their data, the look
and the moved icon of the one before. One thing does not stay: an icon that its owner took off the home screen is there again after a time as a tablet.

**Who may open it.** The owner's workspace, by sign-in. Whoever has a link that the owner made for this phone: a capability of 256
random bits, stored as SHA-256, behind the `#`, as in ADR 0006, 4. A link has a name ("the designer"), an end or none, and a mark if it
may start a paused phone, for that costs the owner. The form offers 7 days; "without an end" is a choice. The owner sees when each was
last used and takes it back with one click, which ends a visit that goes on. One person at a time looks and touches; the page says who, and
the owner can always take over.

`build-gateway` stays the only writer: a new package `internal/phones` in the same service and database. ADR 0006 refused a kind of
workload of its own, and that still holds: `workloads-svc` and the Macs see an order.

*Rejected:* a time limit for each opening, however long (it helps nobody who pays; what it was for is done by the lease, by the renewed quota of
section 3 and by saving while the phone runs). A
service of its own now (order, app file, links and limits are in `build-gateway`; a second writer needs a saga for each opening. The package
border keeps the way open). Guests with accounts only (whoever shows an app to a colleague would have to sign him up first; can be added).

### 2. What "stays" means on real Macs

| | **A** Always running | **B** Machine suspended on its Mac | **C** Only the phone's data is kept |
|---|---|---|---|
| What survives | everything, until the Mac or its machine ends | everything, open apps too | apps, their data, sign-ins; Android: the whole data partition. Apps start anew |
| How fast it is back | at once | not documented; to be measured | start of a fresh machine (Android 13 s, iPhone about 60 s, MEASURED) plus fetching the data |
| How large | 8 GB of memory for an iPhone, 4 for Android, for good | a file up to the machine's memory (INFERRED) plus the changed part of its disk, on the owner's Mac | the data only; to be measured. The image's own fresh iPhone takes up to 1.9 GB (MEASURED, ADR 0001) |
| Another Mac | no | no: "No other Mac or user account can read another's save file" (READ Apple, WWDC23 session 10007) | yes, any trusted Mac with an image that is not older |
| The Mac is off | the phone is off | the phone cannot be opened | nothing happens |
| The Mac is gone | lost | lost | nothing is lost but what was not saved |
| Android | yes | not with our Tart 2.32.1: "You can only suspend macOS VMs" (READ `Run.swift:326-333`). From 2.42.0 on, under a licence that ADR 0001 does not accept | yes: `/data` is a folder of the machine (READ `demo-device/internal/android/phone.go:34, 176-221`) |
| Program on the Macs | **no change**: it follows the time that the service sends | new order field, other start flags, no deletion at a start | **no change** |

**Measured on 25 December 2026** (a small app of ours with a stored sign-in; each second half in a fresh machine; for the iPhone also on another Mac, from an M4 with 24 GB to an M1 with 16 GB; for Android on the same Mac only):

| | iPhone | Android |
|---|---|---|
| What is kept, packed | 0.6 MB for the app, its folder and the keychain; the whole phone 832 MB | 2.9 MB for the whole data partition (28 to 32 MB unpacked) |
| Sign-in, setting and file in a fresh machine | all three there, on the other Mac too | both there (sign-in and the last note) |
| From the ready phone to the phone with its data | 49 to 52 s, of them 30 to 33 s for installing the app | start with the data 11 to 18 s |
| The phone stands still for a copy while it is used | 0.08 s | 0.15 s |
| Last note before a quick stop | not measured | kept |

So of an iPhone the app's data is kept (`iphone-1`), not the whole phone. The app itself comes with every order.

**The default is C.** The phone stays, the machine does not: the rule "a fresh machine for each order, deleted afterwards" holds as before,
and a home can end, sell or restart its Mac without a customer losing his phone.

**What we know about B, and why it is not the default.** Tart saves a machine that was started with `--suspendable` and restores it at the
next `tart run` (READ `Suspend.swift`, `Run.swift:446-575`, 2.32.1). Apple says that not every configuration can be saved, that a
restore fails when the configuration is another one, and that a file from another version of macOS may not be restored; then the machine
starts anew (READ `validateSaveRestoreSupport`, `restoreMachineStateFrom`, session 10007). Softnet's rules are set when a machine starts
(READ ADR 0001). No document says what happens to Softnet, to a running iPhone simulator, to its picture and to our open connection. Open
reports name a network that is left behind at each suspend and a restore that fails half the time in one set-up (READ Tart issues 1489 and
1400). Each suspended iPhone is also one more installed copy of macOS on that Mac, and Apple's words count copies (section 4). B may
come later as a **quick way back** on the same Mac for some hours, on top of C, never as the only place of the data.

**A is a choice, later:** "keep it running", for an app that has to receive something. It needs a Mac of which nobody else needs a place, and
it saves like every other phone.

**What is kept: a recipe with a number**, written into each saved version together with platform, system version and app signature.

| Recipe | Content | Why |
|---|---|---|
| `android-1` | `/data` with owners, rights and attributes, without what Android makes again (compiled code, caches, our own file for the installation). In the head of the package the key with which our machine signs an unsigned app | Android's own border between system and user. Without the key an update of such an app would be refused |
| `iphone-1` | the app's data folder, its shared folders with their names, and the simulator's keychain. Not the app: it comes with the order | small, and it goes into a phone with a newer iOS as after an update of the system. Not kept: photos, Safari, the settings of iOS, and what the app was allowed (camera, notifications): it asks again |
| `iphone-2`, later | the device folder of the simulator as a whole | keeps everything. To be used when its size is measured: 1 GB needs 400 s at 20 Mbit/s of a home's line |

A kept iPhone is opened with any image that we take for an order without a version (ADR 0006), and all of them have the same iOS: a rarer,
newer one would write data that only the few Macs with it could open again. Until 31 December 2026 it was only the image of the default
Xcode; when the one Mac with that image went to other work, no kept iPhone could be opened.
An older recipe stays readable for as long as one phone has it (**tolerant reader**). Data goes to the same or a newer system, never to an
older one: `workloads-svc` hands such an opening only to a Mac with a fitting image, and an image is taken away only when no phone needs it.

**The way of the data.** The device program fetches it before the phone starts and sends it after the phone was shut down, over HTTPS straight to
`build-gateway`, which encrypts and streams it to the store (section 5). It gets a key for that with the order: for this phone, this
opening, these two calls. Not through the build's source and results: these have limits made for builds, three days of life, and come
back only when a command ended well.

**Saving at the end.** The relay closes with 1000, as today. The device program shuts the phone down, packs, sends, and ends with 0.
`build-gateway` waits for that, 10 minutes at the most (ASSUMED), and only then cancels the order. A version counts when size and checksum are
right and its opening is still the newest: then one row changes from the old version to the new one. The version before stays until the
next one. When saving fails the phone opens with the version before, and the page says with its time what is lost.

**What Android has only in its memory** (READ in the source of version 14). A phone that is switched off writes all of it. A container is ended from
outside: its first process does not take the signal, because a privileged one could switch the machine off, and two seconds later it is killed. So the data was that
of a phone whose battery died, and lacked what its owner had chosen last:

| What | Written after | How it gets into the save |
|---|---|---|
| what he allows an app in the settings: all files, unknown apps, over other apps | 30 minutes | Android's own order, `cmd appops write-settings` |
| when an app was used, by which Android takes rights from unused ones | 20 minutes | `dumpsys usagestats flush` |
| programs that are switched off, folders opened to an app | 10 s | there is no order for it. The phone rests until 11 s after his last touch |
| an app that may go on without regard to the battery | 5 s | the same |
| camera, notifications, location; settings, the keyboard | 2 s | the same |

Both come before the save at the end and before each one in between; when somebody ends the program there are only the orders and no rest. *Rejected:* allowing it again at the
next opening (then we decide about rights, and one that he has taken back could return); Android's own way of switching off, which in a privileged
container ends with orders to the kernel of the whole machine.

**Saving while it runs,** every 5 minutes (ASSUMED) when something was touched, limits what a Mac that vanishes takes along. The
state is that of a phone whose battery died: whole files, of one moment, without what an app had only in its memory; Android itself has written. For that the phone stands
still for a moment (`docker pause`, `SIGSTOP`; MEASURED above), so no snapshot of the disk is needed.

A package is of one state, or it is none: name, size, place on the disk and both times of each thing are compared before the first read and after the
last. Counting them was not enough, for a database and its log can be rewritten with the same sizes. If something still writes when the last package is made,
as when an iPhone goes off by itself, it is made again, for up to a minute (launchd gives a program 20 s to end). Before, one such file cost what
its owner had done since the save before, up to five minutes. What no package takes may change meanwhile, as the caches of an app. What a program writes by way of its memory a Mac shows only when it writes that down.

**Nothing of the phone may run while the data comes.** A simulated iPhone whose `launchd_sim` is killed leaves its programs behind, and they still know their folders
by name (MEASURED on a real Mac: files changed up to 2.6 s after it, and a folder that was emptied file by file got a new one meanwhile, so the opening ended). Before the
data goes in, each program out of this iOS that no other phone's launchd stands over is ended, and it is waited until they are gone, 10 s at most. After that a folder is
not emptied: the old one gets another name and the new one its place, which is one step each. A program that cannot be ended ends the opening, and nothing is saved from it.
The folders of the apps are filled while the phone runs, and stands still. By then iOS's keeper of settings may have read those of any app or shared folder, for whoever asked,
and it goes on with them. So it is ended before the data comes, each time, and iOS starts it again: else its answer at the end (below) would go over the saved settings of an app
that nobody has opened (READ in the code by a second reader; not seen on a Mac).

**The last setting is asked for, not hoped for.** iOS keeps the newest settings of an app in the memory of one program, `cfprefsd`, and that writes them when it is told to
end. Not always: on real Macs it ended without writing twice, once in a trial of a whole phone and once in 94 rounds of a trial of its own (MEASURED; why is not known).
So it is asked before its end for the settings of each app and shared folder (`defaults export`, all together 5 s at most), and when the phone is off, a file that is still
as it was and lacks the answer gets it. A file that has changed since is iOS's own and newer. An empty answer changes nothing, for it may only mean that iOS did not find them.
*Rejected:* waiting until iOS writes by itself (up to 14 s at each end, and no sign when it is done).

*Rejected:* A or B as the default (table). Copying whole machines between Macs (40 to 46 GB each, READ ADR 0001). A network disk under
the running phone (each write over a home's line; a broken line is a broken disk). Saving only what differs from the image's phone (binds the
data to one image for good).

**Pattern:** the machine is **cattle**, the phone is the **aggregate**; **snapshot with compare-and-set** on the current version, **fencing number** for
the writer. What may be lost is what came after the last save (recovery point), not the phone.

### 3. Money

**Three things can have a price, and each is a row in `price` that only a migration changes** (as in ADR 0004): a minute of a running iPhone and a
minute of a running Android phone, and a day of a kept GB. A minute costs 0.5 GRID for the first 20 minutes of the phone's day and 0.01 GRID after that, and what is saved 0.1 GRID a day for
each started GB, whether the phone is open or paused (since 26 December 2026; the rule and its reasons: [ADR 0004](./0004-paying-for-builds.md), section 5). The page says all of it before a phone is opened.

- **Running time, built.** Each opening is an order. It holds a **slice** of its price ahead, and `build-gateway` renews the slice before it is used up
  (**quota renewal**, as in prepaid credit control, RFC 8506); what was used is charged, the rest goes back at the end. The slice is an inner step
  and never an end that somebody sees. The workspace of the phone pays. Charged are the started minutes from its first picture until somebody ends it, or something
  else does ([ADR 0004](./0004-paying-for-builds.md), section 4). So the start, putting the data in and the last save are ours, and so is waiting for a Mac that had no line at the end.
- **Kept data, built.** Once a day `build-gateway` tells `billing-svc` the size of each phone's current version. It books once per phone and day
  (`unique (kind, reference)`, reference = phone and date). The version before and the backups are ours, and so is a deleted phone in its 7 days. `stored_on` in the row of the phone
  only saves the question: any pod may ask, and a day on which none was there is a gift. **Accepted:** whoever deletes his phone, brings it back within the 7 days and deletes it again before
  the next question, which comes within a minute, keeps what is saved for nothing. We lose 0.1 GRID a day for each started GB of a phone that he cannot use meanwhile; to charge for
  deleted phones as well would make everybody pay who really deletes one.
- **The owner's limit:** minutes a day and an amount a month, for all phones and for each one. Guests use the same limit.
- **Temporary phones** cost the same minutes and no storage. Whoever makes the link pays, as today: 0.5 GRID for each minute, for every guest gets a new phone.

**When the credit ends, the phone is not deleted, it is paused:**

| Step | What happens |
|---|---|
| credit for less than some days of storage, or less than an hour of use (to be set) | a line on "My phones" and a mail |
| the balance pays for 10 and for 2 more minutes | a warning in the open phone, with the way to fill up |
| used up | an orderly pause, saved like every other. No new opening |
| storage cannot be paid | **built:** the phone is kept **without charge**, for 30 days at least, and nothing is owed for them; its card says so, with the day until which that is promised. As soon as there is credit, the current day is charged. **Not built:** mails at the beginning, at half, 7 days and 1 day before the end |
| end of these days | `deleted`, and from there 7 more days to bring it back |

Without proof that the mails were sent there is no deletion, and the days stand still. Today there is no such mail, and **no code that deletes a phone because of its balance.**

**What is there** (READ ADR 0004, "Work"): the ledger, the holds and their renewal, and the end with `no_credit`. The balance is in GRID of a test
chain; real money is a decision of its own. So phones are open to every workspace, and the balance is the limit. Of the table above only
"used up" is built, with its save; its first two rows are a line on the card and a warning in the open phone.

*Rejected:* a flat price a month (one phone could hold a Mac for all of it). A hold for the whole
opening (nobody knows how long it lasts, and it would lock the balance). A balance below zero (credit is a
decision of its own). Deleting as soon as the credit ends.

**Pattern:** the saga of ADR 0004, with a renewed quota instead of one hold; for storage an **idempotent daily posting**, delivered at least once.

### 4. Sharing the few Macs

- **One place is always for builds.** With two or more Macs of a kind connected, phones never take the last place that could run a build
  (**bulkhead**). With one Mac an opening waits behind every waiting build, as demos do today (READ `dispatcher/builds.go:66-77`).
- **Nobody is thrown out,** neither in the middle nor after some hours. A build that waits does not end an open phone. The price: an open phone keeps its
  place on a Mac for as long as it is paid. So the number of phones and builds at a time is a matter of how many Macs there are, never of a clock, and
  whoever cannot begin sees his place in the line and what is ahead of him.
- **A phone that nobody touches goes on,** also when the page is closed, because its owner pays for it. "My phones" shows what runs and since when, and ends it
  with one click. "Pause it after ... without a touch" is a choice of the owner, off by default.
- **His open phones leave a place for others.** A workspace, and a person in all his workspaces, has at most one open phone fewer than there are places
  (`BUILD_GATEWAY_DEMO_ORDERS`; with one place it is that one). A phone keeps its place for as long as it is paid, so without this one customer
  would shut out all others for as long as he likes. Demos of his links are counted apart (ADR 0006), so with a visitor on one of them he can still have all
  the places. Kept phones have no limit but the room of their apps. Waiting goes in turn between workspaces.

**What the owner of a Mac at home agrees to.** Today he says yes to iPhone builds and, apart from that, to Android builds, on the machine itself
(READ `docs/RUNBOOKS.md` 7.7; `daemon/crates/core/src/lib.rs:121, 241`). Demos came in under these. Phones need **a yes of their own**, off by default,
because three things are new: somebody works for hours on the Mac, not for minutes; with the direct way the person at the phone learns the
home's internet address (READ ADR 0006, 12); personal data of others passes through the Mac. The text says so, says that nothing of a phone stays
on the Mac when it is closed, and that the owner may stop at any moment: the phone then goes on elsewhere from its last save. He sets the hours. Until
that yes exists, phones that stay run only on Macs that ioGrid runs itself. What he earns is shown to nobody while payouts are off.

**Whose iPhone.** Apple allows two more copies of macOS in machines on a Mac for developing software, for testing while developing, and
for personal use that is not commercial, and forbids "service bureau, time-sharing, terminal sharing" (READ macOS Tahoe licence, 2B(iii) and 2I). To
others a Mac may be leased, as a whole, for at least 24 hours, for "continuous integration services", automated tests among them, after a notice to
Apple (READ section 3; #865). A phone that a person keeps and uses by hand is not named there (INFERRED; no lawyer has been asked). Therefore:
**an iPhone that stays is open for our own projects at once, and for other companies only after #865 has an answer**, most likely in the form of
a Mac that is reserved for one customer for at least a day. A setting says which workspaces, and its default is ours only. Android has no
such condition and is open to all.

*Rejected:* phones first (a customer with a build that waits pays for a machine). A fixed share of each Mac (a Mac with 16 GB has
one place, and at best a second one for an Android phone only).
Cutting a phone at once for a build. Android's yes included in the yes to builds.

### 5. Safety

**A demo had nothing worth stealing in it** (ADR 0007, 2). A phone with sign-ins has. What changes:

- **No paused phone lies on a Mac.** It lies in our store, and on a Mac only while it is open, in a machine that is deleted at its end and, after a
  crash, at the next start of the program.
- **Trusted Macs only**, that is Macs which we run or whose owner has signed (READ `docs/RUNBOOKS.md` 7.4). While a phone is open, the owner
  of the Mac could read its memory and disk; nothing that Apple gives us prevents it (READ ADR 0001, addendum 7). The page says it
  in one sentence.
- **Encrypted in the store.** One data key per phone, AES-256-GCM in pieces, bound to the phone and the place of the file, so that nothing can be swapped
  or cut off (section 11). `build-gateway` encrypts and decrypts while the data streams through; the key never reaches a Mac. It lies in our database, wrapped with a
  key of the service that comes as a mounted file from the secret store, another one than that for the secrets of builds (**envelope encryption**).
  **We hold the key**, not the owner: only so can a guest open the phone and a forgotten password not destroy it. The page says that too.
- **Erasure.** Deleting the wrapped key makes every copy of the data unreadable (**crypto-shredding**); then the files go. The database's backups
  hold the wrapped key for 30 days longer (READ `infra/k8s/base/data/postgres.yaml:101`), so erasure is complete after 30 days, and we say so.
  "Erase now" leaves out the 7 days in which it could be brought back. Erasing a workspace erases its phones.
- **A stolen Mac** holds at most the phone that was open on it. Its disk is protected by FileVault when it is on; whether it is on is to be
  checked for each Mac before it gets such phones, and an operator takes back the trust mark of a stolen one. Its open phone has to be
  treated as read: the owner gets a mail that tells him to change his passwords.
- **Not in a log, a list or a mistake report:** no picture of the screen, no text, no app names of others. So "My phones" shows no last picture either.

| STRIDE | What is new | Answer |
|---|---|---|
| **S** | a stranger opens a phone with a link that was passed on | link with an end by default, last use shown, taken back at once. *Left over:* whoever has the link is the guest |
| | an old machine calls itself the phone's machine | the key for the data is bound to one opening; the number of the opening decides |
| **T** | an old or slow opening saves over a newer state | compare-and-set with the fencing number |
| | somebody with access to the store changes or swaps files | authenticated encryption, bound to phone and place; the version before is still there |
| | the owner of a Mac changes what the phone that is open there saves | *Left over:* he rules the machine. Trusted Macs only, and he reaches this one phone while it is open there |
| | a file in the package that points out of the phone's folder when it is unpacked | made and read by our program only; the unpacker refuses links and paths that lead out. The machine is the border as ever |
| **R** | "I did not do that, it was a guest" | the owner sees which link was in the phone and when. Not what was done |
| **I** | a guest acts with the owner's sign-ins, reads his messages | the form for a link says it in plain words and offers "a fresh phone for each visitor" beside it. A guest does not get Home or other apps when the owner opens only one |
| | the data key, or the store alone, gets out | one without the other is worth nothing. *Left over:* whoever rules `build-gateway` has both |
| | an app in Android breaks out of its container | expected (ADR 0007): it then has this one phone and the internet. **New:** sign-ins of other apps in the same phone. The page says: no app that you do not trust into a phone with your sign-ins. The patches of this Android stand still since May 2024 |
| | what is left on the Mac's disk after a deletion | machine and file are deleted; FileVault for the rest |
| **D** | many large phones fill the store | size per phone and per workspace, checked before an opening; an own share of the store, so builds go on. **A save is taken above the limit too**, up to a hard one, and the next opening is refused until something is removed: a limit may cost comfort, never data |
| | a guest or a stuck page keeps a Mac busy | the owner pays for it, sees it on "My phones", ends it with one click, and can set a limit for guests |
| **E** | a link for looking becomes a right to delete, rename or let others in | a link reaches "open" and "close" only; everything else needs the sign-in |
| | the owner opens Home and Safari in the phone | he may run any code in a build machine already (ADR 0003). Softnet around it as ever |

*Rejected:* a key that only the owner has (see above; and the phone runs in the clear on a Mac anyway). Encryption by the store itself (the
key lies beside the data). The key in the machine on the Mac (one more place, and no gain). Data on the Macs with FileVault as its only
protection (the owner of the Mac has that key).

### 6. What people see

**"My phones"** (`/phones`), a page of whoever is signed in: each phone is a picture of a phone with its apps, its name, its state in words and one button.
All about one phone stands at `/phones/<id>`: its apps, what it keeps and what that costs, its name, and "Delete". A new one is made at `/phones/new`.

| Action | |
|---|---|
| **New phone** | choose a finished build or a file, iPhone or Android. **"Stays" is chosen; "Temporary" stands beside it**: gone after the visit, nothing is kept |
| **Open** | the same picture as of a demo. A line while it waits: place, and about how long |
| **Pause** | saves and lets the Mac go. Closing the page does not: the phone goes on, and the page says that it uses tokens |
| **Rename, delete, bring back** | delete asks once and names the 7 days |
| **Let somebody in** | *into this phone*, with my apps and sign-ins, with an end or without; or *a fresh phone for each visitor*, today's link of ADR 0006, which never holds any data of mine |
| **Its apps** | the page of the phone has all of them. "Bring an app": a file from his device or one that is here; a newer version of one that he has takes its place, and its data stays. "Take it off" asks once, and its data goes with it |
| **In the phone** | its home screen first, and no app by itself. "Home", and "Back" on an Android phone, are signs above the phone or beside it on a computer, and in the menu on a mobile |
| **Without GRID** | one button pays with Ping, and then the phone opens by itself. The browser keeps the number of the order, and our service says whether it is paid |

**The phone shows the time of whoever has it open** (27 December), also a demo behind a link: his browser says its time zone behind the key, `demo-gateway` keeps
the last one for the device (**last value wins**, no store), and the device takes it when the zone files know it. *Rejected:* a setting of the phone (one more
question, and wrong as soon as he travels) and a field of the order (it would be in the database, and too early: the visitor comes after it).

After the first start nobody is asked anything. The phone is called "My iPhone" or "My Android phone" until he calls it something else, and stays. Whoever opens a link without an account has a temporary
phone, as today.

An open phone has an address (`/phone/<id>`), so it can be kept as a bookmark. **The address alone never opens a phone that is paused**, for that costs
tokens: it shows the button. Warnings, times and states are text and not colour alone
(WCAG 2.2 AA). *Rejected:* a question before the first start (the default has to be right without one). Turning a stranger's demo into his own phone (the
app belongs to the maker of the link; needs his yes, later).

### 7. The path

Each piece can be used alone. "Macs" = needs a new version of the program on the Macs. `G:` = `coordinator/services/build-gateway`,
`R:` = `coordinator/services/demo-gateway`, `W:` = `coordinator/services/workloads-svc`, `V:` = `demo-device`.

| | What the user gets | Files | Macs |
|---|---|---|---|
| 1, **built** | **A phone with a name.** "My phones": make, open, pause, rename, delete, bring back. It runs until its owner pauses it or his balance is used up. The app is there again each time; the page says plainly that its data is not kept yet | new `G:internal/phones`; `G:internal/demos/{demos,start,hold,round,order}.go` (limits per phone), `G:internal/demos/http.go`; `W:internal/dispatcher/builds.go` (one place for builds); `coordinator/services/gateway-bff`; new `web/src/app/customer/phones`, `web/src/app/customer/nav.ts`, `web/src/app/demo/player.tsx` (shared); new `docs/contracts/phones-v1` | no |
| 2, **built** | **An Android phone stays.** Data, sign-ins and settings are there again after a pause, on whichever Mac | `G:internal/phones` (versions, data key, the two calls), `G:internal/s3artifact`, `G:internal/demos/round.go` (wait for the save before cancelling), `G:cmd/build-gateway/files.go`; `V:main.go`, `V:demo.go`, `V:internal/android`, new `V:internal/keep`; `scripts/check-public-routes.py`, the rule of the edge; `docs/contracts/phones-v1`, `docs/RUNBOOKS.md` | no |
| 3, **built** | **An iPhone stays**, recipe `iphone-1`, for our own projects | `V:phone.go`, `V:closed.go` (leave the owner's apps alone), `V:internal/rights`, `V:internal/keep`; the setting for whom, in `G:internal/phones` | no |
| 4 | **Let somebody in**, with an end or without | `G:internal/phones`, `G:internal/demos/links.go` (shared), `web/src/app/demo`, `web/src/app/customer/phones` | no |
| 5 | **Nothing is lost when a Mac goes, and it goes on elsewhere:** saving while it runs (**built**), and `moving` by itself when the owner needs his Mac (**built**, [ADR 0012](0012-a-mac-gets-new-versions-from-us.md#a-phone-that-has-to-go)). When a Mac is gone without a word its customer opens the phone himself, for he has to read first what is missing. That a phone goes on when its line breaks or the relay is renewed is built (ADR 0006) | `V:internal/keep`, `V:main.go`, `G:internal/phones`, `G:internal/demos/hold.go`, `R:internal/relay`, `R:internal/control` | no |
| 6 | **Own limits, warnings, mails**, the steps to deletion, "erase now" | `G:internal/phones`, `web/src/app/customer/phones` | no |
| 7 | **Paying by kept day.** By minute is there | `coordinator/services/billing-svc/internal/{ledger,store}` (one price, one kind of entry), `G:internal/phones`, `web/src/app/customer/billing` | no |
| 8 | **The whole phone** for its owner: Home, settings, browser, several apps | `V:closed.go`, `V:screen.go`, `web/src/app/demo/player.tsx`; recipe `iphone-2` when its size allows | no |
| 9 | **Macs of other people** take part: the yes to phones, hours, a stop that saves first | `daemon/crates/core`, `daemon/crates/workload-ios/src/{lib,build}.rs`, `W:internal/dispatcher`, `web/src/app/provider`, `legal/` | **yes** |
| 10 | **Back at once, or always on:** a suspended machine as the quick way back, "keep it running", a Mac reserved for one customer | `daemon/crates/workload-ios/src/{tart,vm_host}.rs`, `W:internal/dispatcher`, `G:internal/phones`. Only when the measurement speaks for it | **yes** |

Android comes before the iPhone: no question of licence, back in seconds, and its data is one folder. **The store needs a place that does not
hang on one disk before customers rely on it**: today's bucket is made for files that live three days, and phones live for years. That is no
code: the settings of the store name another one (`docs/RUNBOOKS.md`, 7.6).

### 8. What fails closed

| Missing or wrong | Then |
|---|---|
| no store or no key of the service | phones go on without their data, and the page says so. A phone that has data is refused: none starts empty over it |
| the key or the store is another one than before | noticed at the start of the service: nothing is kept, and every phone that has data is refused |
| saved data cannot be read, or its checksum is wrong | the version before is offered with its time; nothing is overwritten until the owner has chosen |
| no Mac with a fitting image | the phone waits, it does not start with an older system |
| the opening is not the newest | its save is refused |
| `billing-svc` away | no new opening; an open one goes on for a day beyond what is reserved (ADR 0004); nothing is deleted for it. The page shows the phones without a balance |
| the program does not know the recipe | no start, a clear text, an alarm |
| the switch for phones is off | nothing opens, nothing is deleted, open ones are saved and paused |

### 9. Patterns

| Question | Chosen | Rejected, and why |
|---|---|---|
| Phone and machine | **aggregate** with its own state machine above **disposable machines** | a pet machine: lives and dies with one home |
| Where the state lies | outside the machine, **immutable versions and one pointer** | a disk that moves: size, and two writers |
| One writer | **lease with fencing number**, compare-and-set at the pointer | trust in a single Mac's clock |
| CAP and PACELC | row of the phone: consistency first, PostgreSQL decides. Saved data: durable before it counts; latency is accepted, for nobody waits for a save | the newest state wins by time |
| Delivery | saves and daily bookings **at least once, effective once** (opening and number; phone and day) | exactly once by agreement of two databases |
| Database and store together | **write the file, then the pointer**, and a sweeper for files without a pointer | a commit across both |
| Access of guests | **capability**, can be taken back | roles for people without an account |
| Sharing | **bulkhead**, and turns between workspaces in the line | time slices: they throw out somebody who pays; priorities alone: starve whoever is last |
| Erasure | **crypto-shredding** | hunting copies in backups |
| Growth | additions to `demo-v1`; whoever does not know the new words shows a temporary phone (**tolerant reader**) | a second protocol for the same picture |

### 10. As built: piece 1

| Question | Built | Why, and what was left out |
|---|---|---|
| Phone and opening | one row with a state in `build_gateway_phones`. An opening is a demo with the next number, begun by a **link that belongs to the phone** and that nobody ever sees: lease, line, relay, credit and end are those of every demo | a second way to start a machine beside `internal/demos` would have to learn all of its limits again |
| One opening at a time | the **lock** of all demos, then the row of the phone. "Open" on an open phone gives the way to it: **idempotent** | an answer "it is open already" helps nobody |
| The viewer's key | **derived** from the service's key and the id of the opening's demo (HMAC), so every device of the owner gets the same and no row holds it | a stored key: one more secret at rest |
| An app of one's own | **an upload past the website:** `gateway-bff` gets a signed **permit** for one file of one size and one workspace, good for 15 minutes; the browser sends the file with it straight to `build-gateway`, which looks into it as into a build's result before it is stored. It becomes a finished build without a Mac: kept, counted and shown like one | an address of the store itself (it is not public, and what comes past us is not looked at); the bytes through website and `gateway-bff` (memory and time limits of two more services) |
| Room for the apps | a **share** of the store (**bulkhead**): two fifths of what a workspace may keep, and of what all may, are for apps from devices, 1000 and 2000 MB | no share: such apps stay for good and cost nothing, so 19 of 250 MB from somebody without a token would have stopped every build, link and phone |
| Who gets what | the workspace pays and owns. The website's session names the person, `gateway-bff` asks whether he is a member, and an owner or admin for everything but looking, `build-gateway` takes the workspace from the path and from no body | |
| Whose iPhone | `BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES`, by default only our own workspace (#865). To others the page offers Android and says so. While Android is off (ADR 0007), it says that new phones are switched off | |
| Deleted | a mark with a day; after 7 days a sweeper takes the row, and the app goes with the rules for results | |
| A workspace that is erased | `phones.Service.EraseWorkspace`, once the workspace is closed: every row goes at once, also of phones that are deleted or open, and with it the key of the data (**crypto-shredding**). The files follow within a minute | the 7 days: whoever deletes his account does not want anything back |

### 11. As built: the data

The calls between the program of the device and `build-gateway` are [`contracts/phones-v1`](../contracts/phones-v1/README.md), and both sides are
tested with its examples. What a package holds is up to the program (`demo-device/internal/keep`); the service never looks into one.

| Question | Built | Why, and what was left out |
|---|---|---|
| How a machine gets at the data | the order brings the address of this one opening, and a key that is good once. With it the program shows the sum of a key that it has made itself, and only that one counts from then on. It lies in the memory of the program alone | the key of the order for all calls: an app that breaks out could read it in the environment of the machine, and save something into the phone |
| Which save counts | first the file, at a place that no other ever had; then the row of the phone names it, in one transaction that looks whether the opening is still the newest and the save a new one (**compare-and-set, fencing number**). The version before is kept, a sweeper deletes what no row names | overwriting one file: a save that breaks off in the middle would be the end of the phone |
| Two machines | "Open" waits while the last machine still saves: until it says that it is done, its order has ended, or 10 minutes are over. Whoever does not want to wait opens the phone as it was at the last save; whatever the other machine sends after that is refused for good | opening at once from the last save: he would lose his last minutes without having been asked |
| A Mac that vanishes | the phone keeps its place for 15 minutes, as in ADR 0006, section 13: most often only the line is away, and then nothing is lost. The page says so, and that he may pause it and open it on another Mac as it was saved last, which is up to five minutes back. When he does, it also says that nobody knows whether the old one still saves. When no Mac has the order any more, nobody waits for a save | going on elsewhere by ourselves after a minute: a router that starts anew would cost him his last minutes |
| Encryption | each phone has 256 random bits, which lie in its row, wrapped with AES-256-GCM under a key that comes out of `BUILD_GATEWAY_PHONES_KEY` (HKDF), bound to the id of the phone (**envelope encryption**). Each file has a key of its own, out of that of its phone, 32 random bytes and its place in the store. It is sealed in pieces of 64 KiB, each with its number and whether it is the last (**STREAM**, as in age) | one key for all: no erasure by deleting a key. A library for it: about a hundred lines above the AES and HKDF of Go, and one more supplier |
| Another key, another store | when it starts, the service opens the keys of the ten phones that were saved last, and looks for one of their files. If they do not fit, it keeps nothing and refuses the phones that have data | going on: some phones would need the one key and some the other |
| **Room** | **a share of its own** (**bulkhead**): 1000 MB for all phones, counted apart from the files of builds and from the apps of section 10, so neither takes anything from the other. Each workspace has a share of that, 500 MB, and one save half of a share. With more than its share it opens no phone until it deletes one: a few customers cannot close the door for all others, as long as there are several shares. The files lie in the bucket of the builds, under `phones/` | counting it with the apps: what people do in their phones grows by itself, and would stop builds one day |
| Who opened it | the call to open carries the person, and the order names him: on a Mac of his own it costs nothing and earns nothing (ADR 0009) | whoever made the phone: in a workspace of several people that is somebody else |
| What is lost, and who says so | the program says why the end of an opening is in no save. When it says nothing, its Mac has vanished. The card and the page of the phone name the time from which on something is missing | |
| Data that no phone starts with | the program says `unreadable`, or the service sees it while it decrypts. The owner is asked: the version before, or once more. Nothing is overwritten until he has chosen | taking the version before by ourselves: perhaps it was the Mac, and not the data |
| A Mac that gets an update, or is paused | the program says `renews`, and each opening ends with the reason `moving` after 70 seconds of notice and is saved ([ADR 0012](0012-a-mac-gets-new-versions-from-us.md#a-phone-that-has-to-go)). A program up to 0.1.19 says it only when its settings change: there an operator ends the openings (`docs/RUNBOOKS.md`, 7.6). Without either the machine ends without a word, and up to five minutes are lost | a signal from the program on the Macs to the machine, which then has 30 seconds: too short for an upload |
| Price | what is kept costs something by the day, for each started GB: section 3. The version before is not charged | |

**The service's key** is one Secret, and the whole of the protection: whoever has it and the database reads every phone, so whoever rules `build-gateway` or its
cluster does. The store alone, or a copy of the database alone, is worth nothing. If it is lost, everything that was saved is lost with it, so it never
changes, and a copy lies outside the cluster before it is used. Changing it means wrapping the key of each phone anew, not its data; there is no
program for that yet.

### 12. As built: the whole phone

The first phones showed one app on the whole glass, with no way out of it: an app of one's own, and not a phone of one's own. That is right for a
visitor, who has a link to one app, and wrong for an owner. What the program of the device does with it stands in
[`contracts/demo-v1`](../contracts/demo-v1/README.md).

| Question | Built | Why, and what was left out |
|---|---|---|
| Who gets a whole phone | the **order** says it, and only the order of a phone with an owner does. A visitor's order is the same as before, byte for byte, and there is no message of a page that makes his phone a whole one (**least privilege, fail closed**) | a word of the page, or a setting of the link: whoever has a link could try it |
| Where the apps lie | in a table of the owned link, the oldest first, at most 20. Several have 150 MB together, for with Android they are in each save, and one of those has 250 MB; one app alone may be as large as ever. The link's own row still has the oldest one (**expand, and no contract yet**), so a pod of the release before opens the phone with that app and loses nothing | a list in the row of the phone: two calls at once would write over each other, and the rules that keep the files of a build ask for rows |
| Which app is which | its package, or its `CFBundleIdentifier`, read by the service out of the file. The same again is a newer version: it takes the place of the old one and the data stays | its name: two apps can have the same |
| What an opening shows | the list as it was when the order was made, **kept with the opening**. A second try sends the same, and the page can say which app is there only the next time | reading it anew at each try: the phone and the page would not know which list it has |
| Added while it is open | there at the next opening, and the card says so | putting it onto the running phone: a new message through the relay, and one more way for a file into a machine. Later, if somebody misses it |
| Removed in the phone itself | the program says at the end which apps have gone, and the service takes them out of the list, unless a newer version was sent meanwhile. The last one goes like every other | keeping them: they would come back, empty, at each opening |
| A phone without any app | is made by its kind and a name, and opens at its home screen with the browser and the settings of the system. His first app can come at any time, and the last one may go. Its link has no build and no row in the table of apps, and the order an **empty list, which is not the same as none**: none is the order of a visitor, locked to one app. So nothing that was missed can open a visitor's phone, and nothing can lock an owner's. Where whole phones are switched off there is no such phone: making one and taking the last app off are refused, and one that is there does not open, holds up nobody and keeps its data | an app of ours in each new phone, so that there is always one: it would stand between his own, be in each save and be taken off by the first owner who sees it. A new column that says "without an app": it could say something else than the list |
| An app that does not install | the phone opens without it, its data is carried along, and the card names it | no phone at all for one bad file |
| An app whose file we do not have any more | the phone does not open and says why, and its card names the app. Its owner adds it again and all is as it was, or takes it off. **Nothing takes an app off the list but its owner**, on the page or in the phone, for with the list goes what is saved. And **nothing deletes a phone that stays but its owner**, or the end of his account, also when the files of all its apps are gone | taking it off by ourselves: the next opening would delete its data, and nobody was asked. Clearing away a phone that has no app left: what is saved in it is worth more than the row |
| A temporary phone | has its home screen and the app that it was made with, if there was one, and takes no other: that would be there at the next opening, and it has none | adding before the first opening: he can choose that app when he makes the phone |
| A screen lock whose numbers its owner has forgotten | nobody opens it any more, as with a phone in the hand, and the menu says so: he deletes the phone and makes a new one | the version before: every save after he has set the lock has it, and after two openings no other one is left |
| Phones from before | a round of the service gives each its list, in which the one app stands (**backfill**). An app that does not say what it is called cannot be in a list: its phone stays as it was, and takes no second app | a migration at the start: it would read every file before the service answers |
| Price | the minute of a phone, however many apps are on it. What is saved is one file for the whole phone and is charged once. With an Android phone its apps are in that file, with an iPhone only their data | a price for each app |
| On, and the way back | `BUILD_GATEWAY_PHONES_WHOLE`, which names the platforms. Without a value there is none, so an image that comes before its setting changes no phone (**secure by default**). With `off` each phone of another one opens with its oldest app as before, and all others are there again when its platform is | the image before: its program does not know how the data of a whole iPhone is packed. It says so and starts nothing, so nothing is lost, and no such phone opens either |

## Not met yet

Measured on a real Mac before the piece in brackets is built:

- Whether an iPhone's sign-ins live on under a newer iOS (3), and the size of its whole device folder (8).
- A phone with hundreds of MB: how long it stands still for a save, and how long it takes on a home's line (2, 3).
- That the store does not hang on one disk. It has no copy either (2, 3).
- Everything about suspend: whether it is possible with Softnet, size, time, network, the iPhone inside, our connection (10).
- FileVault on each Mac that gets such phones (2).
- An iPhone and an Android phone together on 16 GB: `main` does not start both yet, and 8 + 4 + 4 GB for the owner leave nothing over. No piece needs it, but
  without it a Mac with 16 GB that has an open phone does nothing else.

Open without a measurement: Apple's licence for customers' iPhones (#865); a new key for
the service; the text for owners of Macs; taking one's data out as a file; push messages to a paused phone, which nobody receives; sound; Google's services.

## Consequences

- A phone that stays is back within seconds to about a minute, not at once. That is the price for surviving every Mac.
- An open app is started anew after a pause. Whoever needs more takes "keep it running" when it exists.
- Phones that stay hold a Mac longer than demos did. With two Macs one phone can be open while the other builds; more phones at a time need more Macs.
- We keep people's personal data for the first time. Encryption, erasure and the switch are part of piece 2, not a later one.
- ADR 0006 goes on for the phones behind a link: no account, nothing kept.
- **Order of the roll-out** of each piece: `workloads-svc`, `demo-gateway`, `build-gateway`, `gateway-bff`, website, then the switch for one workspace. Back:
  the switch off. Saved data stays readable for the version before, because recipes are only added.

**Status:** Accepted
