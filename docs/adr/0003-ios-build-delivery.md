# ADR 0003 — How a build gets its source and secrets, and how its results come back

Date: 2026-12-23. Builds on [ADR 0001](./0001-ios-build-isolation.md) (every
customer build runs in a fresh VM, private code goes to trusted Macs only,
signing keys stay with the customer).

## Context

A build ran on a Mac and showed its log, and that was all. The finished app never
came back, because nothing told the Mac where to send it. `env_vars` and
`signing_team_id` were accepted and lost. Private code could not be fetched,
because no login may reach ioGrid or a Mac. Nobody could say which Macs are
trusted.

This ADR is the contract between the coordinator (`build-gateway`,
`workloads-svc`, `providers-svc`), the program on the Mac (`iogridd`) and the
customer's side (`iogrid build`, the GitHub action). How a build is paid for will be
ADR 0004, "Paying for builds". It is in preparation (#868).

## Decision

**One door.** A build is ordered only with `POST /v1/builds` of `build-gateway`. The tool
and the action use it. The website's form and `POST /api/v1/customer/workloads` refuse iOS
builds, and `workloads-svc` takes them from `build-gateway` alone (#868). So one place
decides who may order what, and later who has the credit for it: as ADR 0004 is planned, a
new build first has the status `awaiting_credit`, until its price is reserved. Only then does
it wait for its source or for a Mac. No build has that status yet.

### 1. Source

| `source` | How the code gets to the Mac | Which Macs |
|---|---|---|
| `git` (default) | the Mac clones `git_url` without a login | any; trusted ones only if the build has secrets |
| `upload` | the customer sends one `tar.gz`, the Mac fetches it from us | trusted only |

`git_url` must be `https://` without a user name or password in it. `ssh://` and
`git@` addresses are refused: they work only with a key on the Mac, and no login
may be there.

An order first reserves its price ([ADR 0004](./0004-paying-for-builds.md)): without
enough credit the answer is `402 insufficient_credit`, and there is no build.

With `"source": "upload"`, `POST /v1/builds` answers with the status
`awaiting_source` and a `source_url`. The customer sends the archive there:

    PUT /v1/builds/{id}/source
    Authorization: Bearer <API key>
    X-Iogrid-Sha256: <SHA-256 of the body, hex>

Only then the build is queued. The limit is 300 MB (setting). The answer is `202`
with the build, `400` when the archive arrived damaged or broke off (send it
again), `413` above the limit, `507` when our store is full or does not answer (section 4),
`409` when the build has another source already or is over. The same archive can be sent
again; that changes nothing. A build whose source does not come within an hour ends as
`rejected`.

The archive holds the project folder itself (`./App.xcodeproj`, not
`./my-app/App.xcodeproj`). It is deleted when the build ends. Until then it lies in the
bucket as it came: we do not encrypt it ourselves, so whoever can read the bucket can read it.

**An order can be sent again.** When the answer to `POST /v1/builds` is lost, nobody knows
whether there is a build. With the header `Idempotency-Key` (1 to 255 visible ASCII
characters, chosen by the customer) the same order gives the build of the first one, on
every replica and for 24 hours, whatever has happened to that build since and also when a new
order would be refused. The key belongs to the workspace. Another order with the same key is
refused with `422 idempotency_key_reused`: nobody knows which of the two is meant. We compare
what was understood, not the bytes, and keep only an HMAC of it. When the customer hangs up
before the answer, an order without a key ends as `rejected`, because its number is known to
nobody; one with a key stays, because they will ask again.

**A refused order** is answered with `error`, a code that does not change, `message` for a
person, and `field`, the name of the field or header that is wrong, if it is one.

### 2. Settings and secrets

`env_vars` are settings: they are exported into the build and shown in answers about this
build, but not in lists.

`secrets` is a map as well, and write-only. The values are

- encrypted in our database (AES-256-GCM, bound to the build's id) with a key from
  a setting. Without that key builds with secrets are refused;
- never part of an answer or a log line of ours;
- given to the one Mac that has the build, until it reports `running`;
- deleted in the same database transaction that ends the build;
- replaced by `***` in every log line and in every status note, on the Mac and
  again here. A value of several lines is also replaced line by line. Both sides take
  zero bytes out first and do not count spaces at the ends of a value or line.
  `workloads-svc` cannot mask, so it passes the note of a build with secrets on and
  does not keep it.

A value needs at least 4 characters: a shorter one cannot be masked without making
the log unreadable. Names are those of environment variables (`[A-Za-z_][A-Za-z0-9_]*`),
the prefix `IOGRID_` is reserved, in `env_vars` also `DEMO_`, and a name is either in `env_vars` or in
`secrets`. All values together: 256 KiB. At most 100 secrets, with 1000 lines in all:
each log line is searched for every one of them. A file is best sent as one line of
base64.

`signing_team_id` reaches the build as `IOGRID_SIGNING_TEAM_ID`. `timeout_secs`
limits the time from `running` to the final status, so source, command and results
together: 60 to 7200, default 3600. That is exactly the time that is charged.

### 3. The Mac's calls

A Mac uses the paths it had, with its own provider credential. It gets no
dispatch token and no address of the object store. `workloads-svc` checks the
credential and the attempt, and passes files on to `build-gateway` as a stream.

**The poll** `GET /v1/providers/{id}/assigned-workloads?protocol=2`. With it a Mac
tells what it can do, and gets the first builds of the queue that fit:

| Parameter | Meaning |
|---|---|
| `protocol` | what the program understands: 2 is this ADR. With less, or without it, a Mac gets no builds |
| `runner` | `tart` (default) or `native`: it builds without a VM |
| `max_builds` | how many builds it takes at a time (default 1); our own limit counts as well |
| `cannot_build` | why it can take none now, in its own words. It then gets none. `preparing: ` comes first if the Mac is getting ready by itself, for example while it makes its image: the customer then reads that, and not that it has a problem. `too little space: ` comes first if its disk is too full, also when one of our builds takes the space: then the service knows from its own list that one runs there, or ended less than a minute ago, and the customer reads that he waits for a free Mac |
| `cannot_fetch` | why it can load no further VM image now, for example for want of space. It then gets only builds whose image it has |
| `images` | with `cannot_fetch`: the names of the images it has, with commas between them. An image that the Mac made itself has the name that `tart_image` has for its version of Xcode |
| `off_done` | the number of the last order of the owner to switch something off that this Mac has done, 0 for none ([ADR 0011](0011-a-mac-joins-without-the-terminal.md)). A program that leaves it out does not know such orders and gets none |
| `renews` | `true`: its owner has changed something, has paused it, or a new version waits for its customers. It gets nothing new, and the phones on it move |
| `cannot_start` | names of images with which no VM starts on this Mac while it can build with others, with commas between them. It gets no build that needs one of them |

Each assignment has these fields besides the old ones:

| Field | Meaning |
|---|---|
| `protocol` | `2`. An assignment without it comes from an older coordinator: only the old fields count |
| `build_id` | the number that the customer knows. It stands in the signed statement (addendum). An older `build-gateway` does not send it, and then nothing is signed |
| `nonce` | the random value that the customer sent with his order, if he did. It stands in the signed statement too |
| `source` | `git` (`repo_url`, `git_ref`) or `upload` (fetch it, see below) |
| `source_sha256`, `source_size_bytes` | of the archive, with `upload` |
| `env`, `secrets` | maps, never `null`. Secrets stay in memory: not on the Mac's disk, not on a command line |
| `artifact_paths` | patterns of the results, already resolved. Empty: nothing is returned |
| `artifact_paths_on_failure` | patterns of the files for the case that the command fails (section 4). Left out if there are none |
| `timeout_secs` | limit from `running` to the final status; the Mac ends the build then |
| `xcode_version` | the version, never `latest`: for a build that names none that of the image which this Mac has. The image is in `tart_image`, as before. If that has another version, the Mac ends the build as `failed` |
| `native_allowed` | whether the build may run without a VM: only if the owner of this Mac submitted it. The trust mark changes nothing about that. A Mac with `runner=native` gets no others, and none with a signing certificate |

An assignment comes again with every poll until the Mac has reported on it.

While there is something that the owner has switched off and the Mac has not, the answer has
`switch_off`, for example `{"order": 3, "platforms": ["ios"]}`. The words are `ios`, `android` and `connection`, which
no service sends yet ([ADR 0011](./0011-a-mac-joins-without-the-terminal.md)). There is no word for the opposite.

The answer also has `active`: the ids of all attempts this Mac still has. A Mac
that runs an attempt which is not in it stops the VM (the build was cancelled, or
given to another Mac). A Mac that has ended an attempt which is still in it sends its
final status again.

**The question waits for its answer** (a long poll). The program asks every ten seconds. When there
is nothing that the Mac has not heard yet, `workloads-svc` keeps the question for up to 9 seconds
(`WORKLOADS_SVC_POLL_WAIT`) and answers as soon as a build comes into the queue, or something
changes about a build of this Mac. So an order goes to a free Mac at once, and one that is
cancelled ends there at once. No program on a Mac had to change: each waits 15 seconds for an
answer. The limits on the way are longer as well: the edge has none below a minute, and the
service none for its answers.

- A question that waits holds no connection to the database. Each pod has one connection for all
  of them, on which PostgreSQL says what the pods write (`LISTEN`, `NOTIFY` in the same transaction).
  While that is broken nobody is woken, and an order is found by the next question, as before.
- An order for which several Macs wait goes to one of them; the claim decides, as ever.
- Each pod remembers what it has told a Mac last. Another answer than that is given at once, and so
  is the one after a question whose Mac went away before it was answered.
- When a pod is told to stop it answers all of them at once, and the Macs ask the next one.
- What the Mac has said counts for as long as its question waits. An owner who pauses his Mac in
  these seconds may still get an order that comes in them.

*Rejected:* asking more often, because every Mac would cost the database a look each second; an open
stream, which the edge has cut (#705), and which would need a new program on every Mac.

**The source** `GET …/assigned-workloads/{attempt}/source`: the archive, with
`Content-Length` and `X-Iogrid-Sha256`. `Range` works, so a broken download can go
on. A Mac may ask for it before it reports `running`: it fetches the source while the VM starts,
which takes half a minute in which the line has nothing else to do. Up to 64 MB wait in the memory
of the program, never in a file on the Mac; the rest of a larger one comes when the VM is there.
The customer pays from `running` on, as before.

**A result** `PUT …/assigned-workloads/{attempt}/artifacts/{name}`, with
`X-Iogrid-Sha256`. The limit is 500 MB (setting). `201` when it is stored; sending
the same name again replaces it. A name has 1 to 128 characters from
`A-Z a-z 0-9 . _ + -` and does not begin with a dot. A build has at most 50.

**A file of a failed build** `PUT …/assigned-workloads/{attempt}/artifacts-on-failure/{name}`,
with the same header, limits and answers. It has a path of its own, and is no mark on the one
above: a service in between that does not know the mark would drop it, and the file would be a
result.

**What the Mac has signed** `PUT …/assigned-workloads/{attempt}/statement`: see the
addendum on signed results. `204` when it is stored. The VM is gone by then, and
`timeout_secs` does not end it.

**Order.** `running` when the VM is up, then the results, then what the Mac has signed about
them, then the final status. After a command that failed or a time limit: `running`, then the
files for that case, then what the Mac has signed about them, then the final status.
Log lines may come before `running`. The Mac repeats them while the service is away, and keeps up
to 16 MB; after the build it waits ten minutes for the last ones. The customer pays from `running` on, so the Mac must
not send it before the VM answers. A Mac does not load an image for one build: its program
brings images by itself, one at a time ([ADR 0001](./0001-ios-build-isolation.md), Addendum
13), and until one is there it says `cannot_fetch` with `images`. It begins only when `running` was accepted. Without that report a build has no
start, whatever its end says, and costs nothing. After ten minutes without an answer
it gives the build back. The final status closes the build: what comes later is
refused.

**Answers a Mac acts on.** `409` on any of these calls: the attempt is over, stop
the VM. `403` on the source: this Mac is not trusted any more, stop. `400` on a
result: it broke off, was too slow or arrived damaged, send it again. `413`: the result
is too large, or too much is kept for this customer: report `failed` with exit code 1 and the
reason in the body. `507` with `store_full`: our store is full. Report `failed` with exit code
-1 at once, without `retry`, and the reason in the body: ten minutes of tries would keep the
Mac from its next build. `store_unavailable`, or any other `5xx` whose `error` has the word
`store`: our store does not answer. Send the result again for two minutes, then report the
same. `422`: nobody should unpack this archive
(section 4), report `failed` with exit code 1 and the reason in the body. `401`, `404`, `429`, any other `5xx` or
no answer: try again. That holds for `503 store_unavailable` on the source too; if it stays, the
Mac reports `failed` with -1. `Retry-After` is set where we know it. A status is different: only the Mac knows
it, so nothing but `409` is a final answer to it. The Mac repeats the final one for up to
12 hours.

**The final status** has `status`, `exit_code`, `note` (shown to the customer) and
`retry`, and since 24 December `failure` and `measured` (section 4). A Mac that leaves the two
out is an older one, and nothing else changes.

| What happened | `status` | `exit_code` |
|---|---|---|
| the command ended | `succeeded` for 0, else `failed` | the command's |
| `timeout_secs` have passed since `running`, in whichever step | `timed_out` | 124 |
| the command ended the shell that ran it, and the VM still answers | `failed` | 137 |
| the Mac could not do its part: no VM, source not loaded, result not delivered, its disk nearly full (below 15 GB) or its free space not to be measured | `failed` | -1 |

`-1` says that the Mac could not do its part. It does not say who pays: the command rules
the VM and can bring that about as well. `"retry": true` with it says
that another Mac could do better (the VM did not start, the program was
restarted): the build goes back to its place in the queue, see section 6. When it may not
go back any more, it ends as `failed` and is marked as given up, and nobody pays for it.

### 4. Results

`artifact_paths` are patterns relative to the project folder. `*` matches inside
one folder, `**` any number of folders. A folder that matches (`.app`,
`.xcarchive`) is returned as `<name>.zip`, and nothing inside it again. When the command did
not end with 0 none of these is returned: see "When a build fails" below.

| `artifact_paths` | What is returned |
|---|---|
| left out | `build/**/*.ipa`, `build/**/*.xcarchive`, `build/**/*-iphonesimulator/*.app`, if a store is configured. Otherwise the build runs as before, and `results_note` says that nothing comes back |
| a list | exactly these. Without a store it is refused |
| `[]` | nothing |

The first line keeps old requests valid. `iogrid build` and the action always send
a list.

A build has at most 50 patterns and returns at most 50 files, with 1000 MB together
(setting); a pattern has at most 16 `*`. The Mac looks at no more than 1,000,000 files, for five minutes. A build that
is above one of these limits ends as `failed`.

**The store has an end.** It is one bucket for all, so `build-gateway` limits what it keeps
for one customer (2500 MB) and for all together (5000 MB, both settings). It counts in its
own database: a file is entered with its announced size before its transfer begins, and
taken out when it was deleted or did not arrive. The quota of the bucket is behind that, but
the servers measure it late.

- A build that returns something is taken only while there is room for one largest result.
- A file that is sent again takes the place of the first try, so it counts once.
- The customer's own limit is answered with `413 too_much_stored`, and the build that ran
  into it is charged like any other: the minutes were used. So that nobody is surprised, the
  answer to `POST /v1/builds` has `room_left_bytes`. It has a `warning` too when that is less
  than one largest result for this build and for each other one of the customer that has not
  ended. No room is kept for a build.
- `507 store_full`, and `store_unavailable` for a store that does not answer, are nobody's
  fault but ours. A build that ends as `failed` after one of them, or because its source
  could not be read from the store, costs nothing, and `results_note` says so. If the file
  goes through later, or another Mac makes the result, the build is charged as always.

A customer has at most 20 builds that have not ended, and 20 connections that follow a log
or wait for a build (settings; `429`).

Results lie in an S3 bucket for 3 days (setting), as `builds/<id>/results/…`.
`GET /v1/builds/{id}` lists them with size and SHA-256; its `expires_at` says when
they are deleted. `GET /v1/builds/{id}/artifacts/{name}` returns the **file
itself**, with the customer's API key; `Range` works. Before, it answered with JSON
and a pre-signed address that never worked.

Whoever downloads a result, a phone too, must be able to rely on it:

- **What it is.** The answer has the size in `Content-Length` and the SHA-256 in
  `X-Iogrid-Sha256`, also for a part. We compared it with the bytes we stored.
- **Where it was made.** `build_id`, `attempt_id` and `provider_id`, the Mac, are stored
  with each file and shown with the build. `workloads-svc` names them, not the Mac.
- **That it can be unpacked.** Every `.ipa` and `.zip` is read once from beginning to end
  before it counts as a result. One of the wrong kind ends the build as `failed`:

| Reason | What the archive has |
|---|---|
| `package_not_an_app` | it is no ZIP archive, or a damaged or encrypted one |
| `package_unsafe_path` | a path that leads out of its folder, a file that is neither a file nor a folder, a link that leads out, or any link in an `.ipa` or in an `.app` for iOS, where none belongs |
| `package_ambiguous` | two files of one name (on an iPhone, which does not tell `é` from `e` with an accent), or a list of files that says something else than the files themselves. Two programs would unpack two different apps |
| `package_too_large` | more than 100,000 files, or more than 4 GiB when it is unpacked |

This says nothing about the app itself: not who signed it, nor what it does.

**When a build fails**, the customer wants to know why, who has to do something, and what the
build ran on.

`artifact_paths_on_failure` are patterns for the case that the command ends with something
else than 0 or the build runs into its time limit, for example `build/*.xcresult`. Left out:
nothing, on both platforms. The service adds no pattern of its own, because these files cost the
customer minutes and lie with us for three days: he gets them when his order names them. For
Android the order tool names the reports of the tests, from `v0.1.6-cli` on
([ADR 0007](./0007-android-builds-and-demos.md)). What they match lies in `artifacts_on_failure`, never in `artifacts`, and is fetched
from `GET /v1/builds/{id}/artifacts-on-failure/{name}`. So whoever installs or passes on what
is in `artifacts` cannot take the app of a failed build for a good one.

- Everything else is as for results: names, checks of an archive, access, three days. The
  limits of a build, 50 files and 1000 MB, are for both lists together.
- **None of these files changes how the build ends.** One that is missing, too large or not
  delivered, and a pattern that no file matches, is one line in the log, and `status`, `exit_code` and `failure` stay. A store of ours
  that is full or away does not make such a build free.
  Of more than 50 files the first 50 come.
- The Mac sends them after the end of the command, for five minutes at most. The customer pays
  for these minutes as for returning results, and never for more than `timeout_secs`: after the
  time limit they cost nothing. A program that the command has left may still write, so the Mac
  sends a copy.
- **After the time limit a file can be half of something.** In a VM nobody ends the command
  before its files are copied. The copy is whole and signed as it is, but a file that the
  command was still writing is not complete, and a report that Xcode closes only at its end may
  not open. The Mac writes that into the log.
- `iogrid build` puts them into one folder, and never deletes there what it does not know. If
  that folder has files that did not come with this build, the tool names them each time: a
  picture of yesterday is none of today.
- Nothing comes back of a build that was cancelled, of one whose Mac is gone, and of one that
  ended by something else than its command or its time, or before its source was there. If
  files were ordered, `results_note` or the log says which of these it was. A Mac with an older
  program does not know the field; the note says that too. When a Mac answers but never reports
  the end, `workloads-svc` ends the build 20 minutes after its time limit: what has come stays,
  unsigned, `status_note` says what happened, and the log has no word about the files.
- The Mac signs them, as files of a failed build and never as results (addendum). Nobody masks
  them: we do not read what is in a file, so a secret that the command writes into one comes back
  as it is.

`failure` says in one word who failed. A build that succeeded has none:

| `failure` | What happened |
|---|---|
| `command` | the command ended with something else than 0 |
| `time_limit` | `timeout_secs` were over |
| `source` | the source did not come, could not be cloned, or is no `tar.gz` |
| `machine` | the Mac, its VM or ioGrid. The same order may end well |
| `results` | the command ended with 0, but its results could not be returned |
| `refused` | the order cannot be carried out as it is |
| `cancelled` | the customer has cancelled the build, or its lease was over |

It is a help for programs and decides nothing: not who pays, and no exit code. An older Mac
gives no word. Then ours stands there where we know it for certain, and else none.

`measured` is what the Mac has found where the command ran, just before it began: `commit` or
`source_sha256`, `xcode`, `xcode_build`, `ios_sdk`, `macos`, `macos_build`, `image` and
`simulators` (`name`, `os`); of an Android build only the first two and `image`. The order says what the customer wanted, this says what they
got. What did not answer within a minute is left out, and no build fails for that. It is
there for every build that came so far, also for one that succeeded, but not in lists. It is
not signed: the statement of the addendum has what a Mac answers for.

One client serves SeaweedFS and MinIO. The settings are `BUILD_GATEWAY_S3_*`, or
the files of the platform's object-storage contract v1 in
`OBJECT_STORAGE_BINDING_DIR`. Without a store the service starts and refuses
builds that need one with `503 no_object_store`. Nothing is kept in memory only.

The log is kept in the database as long as the results, 64 MiB for a build, where each
line counts with its text and 200 bytes more. So it
can be read after the end, and a restart loses no line. The stream of
`GET /v1/builds/{id}/logs` ends with `event: end`. A stream that ends without it was
interrupted: ask again with `Last-Event-ID`.

For a program that cannot hold a stream open, such as an AI agent with a tool for web requests (#869):
`?format=text&tail=300` answers at once with the last lines, and `GET /v1/builds/{id}?wait=60` when
the status changes. The one who waits asks the database each second, as a stream of the log does, and
has one of the same places, so it does not matter which replica hears of the change. `errors` are
gathered while the log comes in, so nothing reads 64 MB at the end of a build.

### 5. Trust

Only an administrator marks a Mac as trusted:
`PUT /api/v1/admin/providers/{id}/build-trust` with `trusted` and `reason`, and for a
machine that was set up again with `looked_at`. The
change is written to the provider's audit log with the administrator's id and the
reason, which its owner sees; the owner cannot set the mark. It belongs to the key the Mac
had at that moment: a Mac that is paired again with another key is not trusted until it is
marked again, also when it keeps its entry because its hardware is the same. It belongs to the owner as well: when somebody else pairs the same Mac, the same
database transaction takes the mark from every entry that has its key.

An owner can ask for the check, and with that he accepts the terms for owners; the version, the
time and the person are stored with his question. The answer is still an administrator's, given by
hand ([runbook 7.4](../RUNBOOKS.md#74-check-a-mac-and-mark-it-as-trusted)): no program can see
whether somebody may be trusted.

An owner can also remove a machine. That is not the stop by ioGrid, and lifts none. `providers-svc`
answers for its key with 410 from then on, and each service refuses it. `workloads-svc` alone still
answers its poll, with the list of what it has to do, which is empty: with that the program deletes
its virtual machines, while a refusal would leave them running. The call that ends all at once is
sent once and may fail; the poll does the same.

Builds with an uploaded source or with secrets go to trusted Macs only. The mark
is checked each time the build is handed over, and when the source is fetched. If
it cannot be checked, nothing is handed over. A build that the Mac has not begun
is taken back when the mark goes; one that runs there has its code already and goes
on.

The mark is about what the owner of the Mac could see. It says nothing about the
builds of others: a build without a VM could read what the next one brings, so a Mac
without VMs builds for its owner only, trusted or not.

`build-gateway` tells `workloads-svc` what a build needs with labels of the workload:
`source`, `needs_trusted_mac`, `timeout_secs`, `needs_vm` (it has a certificate or a
profile) and `has_secrets`.

### 6. Queue

One build at a time per Mac, at most two by setting (Apple's limit for macOS VMs), and only
as many as its memory carries.
The others wait in order of arrival, in one queue from which the Macs fetch them.
A build that no free Mac can take does not hold up the ones behind it. Only where it waits
for the memory of a machine that still runs, that Mac takes nothing from behind it that
would be in its way. Where a phone in use has that memory, builds do go past, and further
phones do not (ADR 0007, section 4).

While a build waits, its status is `queued`, with `queue_position` (1 is next) and
`waiting_reason`. An order before it that none of the connected Macs for it can run is not
counted, because it takes none of them. The reason names the first thing that is in
the way on all connected Macs: none is connected, their macOS is too old for this Xcode, none is trusted,
their program is too old, they build without a VM, they have a problem at the
moment, they have no room for the image, phones in use (ADR 0006) have all places, one is
being prepared, or all are busy. Of the phones it says no more than that: not whose they are. It waits
for 24 hours at most, then it ends as `rejected`, and the reason says whether only phones were in the
way. No phone is ended for a build. If `workloads-svc` cannot be reached when a build is handed
over to it, the build stays `queued` and is handed over later.

A Mac that has begun the build and is silent for 15 minutes loses it. Before `running` nothing is
lost with the Mac, so it goes sooner: after 90 s, and after 30 s if the Mac, which asks every ten,
has not asked even once since the hand-over (lid closed, network lost). The next Mac gets the
build then, up to five times. A Mac that comes back gets `409` and stops.

A laptop that sleeps wakes for some seconds now and then, and asks as if it were awake. So a Mac that
was away for a minute gets builds only when it has been back for a minute. Until then it counts as
one that is being prepared.

A Mac that keeps polling can still forget a build, so `workloads-svc` has limits of its
own. Each ends the build as `timed_out`; a report that comes before that counts.

| | Limit | Who pays |
|---|---|---|
| before `running` | 8 hours from the hand-over: older programs load the image in this time | nobody |
| from `running` on | 20 minutes after `timeout_secs`, which `build-gateway` sends along | the customer, for `timeout_secs` at most |

A cancelled build ends at the last sign of life of its Mac: the last poll or report before
the cancellation.

A build that a Mac loses or gives back returns to its place in the queue:

| When | How often | After that |
|---|---|---|
| after `running` | once | it ends as `failed` |
| before it, for example because no VM started | five times | the same |

Then it waits for at least 8 hours more, and first for a Mac that has not had it yet.
A phone in the browser whose machine was there does not begin anew: `build-gateway` ends it then, see ADR 0006, section 13.

A Mac that cannot begin builds must not use up the queue, and a build that can begin
nowhere must not stop a Mac for everybody else. So a failure is counted for the image:

- A Mac that could not begin three different builds with one image, one after another,
  gets none with that image for 30 minutes. It goes on getting builds with others.
- The program on the Mac is stricter. After a VM that did not start it says `cannot_build`
  and makes trial starts, each time with another image that is on the Mac. An image that has started a VM before comes first. As soon as one starts,
  only the images that failed are left out (`cannot_start`), and a trial that works takes
  each of them back in. If the failed image is the only one on the Mac, nothing is known
  about the Mac itself, and only builds with that image go elsewhere.
- A Mac takes no iPhone build before a virtual machine with macOS has started on it once:
  the look into its image shows that, and so does a trial start. Until then it says why it
  takes none, and tries again by itself, at the latest after half an hour. This is written
  down, so a new start of the program closes no Mac that has shown it. Android builds go on.
- A build whose image can have no such name ends as `failed`: no Mac could run it.

The customer pays from the `running` report of the Mac that finished the build
until its final status: every minute that began, at least one, and never more than
`timeout_secs`. Waiting, a Mac that disappeared, a build that never began or was given up, and
one that failed because our store was full or away cost nothing. The customer reads the same in
`docs/how-to/submit-ios-build.md`, "What it costs". Both times come from one answer of
`workloads-svc`; `build-gateway` makes up neither.

**The lease of a customer.** Whoever orders a build with `lease_secs` (10 to 3600) promises to
ask for it at least that often. When they do not, `build-gateway` cancels the build, with a
note such as `no sign of its customer for 5m0s`. It does so one and a half times the lease
after their last sign. `iogrid build` sends 300 and asks every 5 seconds while the build waits
and every minute while it runs, whatever it is answered, until the log has ended. Its build is
cancelled 7 and a half minutes after the last sign. So nobody loses a build who asks every
minute, is away for the 5 minutes of their lease, and tries again within half a minute.

- **A sign** is `GET /v1/builds/{id}` with a key of the customer, or a new request for the log.
  A log that stays open is none: behind a proxy we learn only after about a quarter of an hour
  that a machine without power is gone.
- **What does not count against the customer:** the time before the build has its source (that
  has an hour, section 1), and every time in which we know that they could not reach us:
  `build-gateway` was not running or stood still, its clock jumped, its database was away or
  did not take a sign, or the signs of several customers stopped at about the same time and
  each of them is late by their own lease. The last one means that our edge or our network is
  away. When it is back, all leases begin anew, except those of customers who had left before.
  "About the same time" is four tenths of the lease, for the tool two minutes.
- **What we cannot tell:** if only one customer has builds with a lease, an edge of ours that is
  away looks like a customer who is gone. The build is then cancelled like any other. A second
  customer with a longer lease changes nothing there: their silence says nothing until they
  are late. And if several customers do leave at about the same time and nobody else is there,
  their builds go on as without a lease, until their time limit.
- **It costs what a cancelled build costs**: nothing before `running`, and after it the time
  until then. If it cost nothing, whoever stops asking in the last minute would build for
  nothing.
- **Without a lease** nobody has to ask. That is every order without the field.
  `DELETE /v1/builds/{id}/lease` takes the lease from a build. `iogrid build --detach` orders
  without one and ends when the source is sent. `iogrid build --attach` takes it away first, so
  a build that somebody came back to needs nobody any more.

### 7. Signing

**The normal way.** The build returns an unsigned archive, and the customer signs
it where the key already is. No secret leaves the customer.

**On trusted Macs only.** The customer passes the certificate and the profile as
secrets with these names:

| Name | Content |
|---|---|
| `IOS_CERTIFICATE_P12` | the certificate with its key, base64 |
| `IOS_CERTIFICATE_PASSWORD` | its password |
| `IOS_PROVISIONING_PROFILE` | the profile, base64 |

The Mac puts them into a keychain inside the VM before the command runs. The
keychain is deleted with the VM. The other secrets are only exported. A build with a
certificate or a profile never goes to a Mac without VMs, not even to its owner's own.

**What the owner of a Mac could still see.** The VM runs on a machine that the
owner controls. While a build runs, a determined owner can copy the VM's disk or
memory and read the code and the secrets, the signing key included. Apple Silicon
offers no protection against that (ADR 0001, addendum on confidentiality). "Trusted"
means that ioGrid runs the Mac or has an agreement with its owner; it is not a
technical guarantee. Who cannot accept that uses the normal way, and does not
upload the code.

## Patterns behind it

- **Delivery to a Mac is at-least-once**, by a long poll: the attempt id makes it
  idempotent, and only the first final report counts. A build may run twice when a
  Mac disappears; it is never paid twice.
- **The queue prefers consistency.** Every change locks the build's row in
  PostgreSQL, and a lock per Mac keeps the limit per Mac across replicas. Without
  the database nothing is handed out.
- **Services fail closed at the trust boundary**: no answer about trust, about the
  secrets or about the attempt means "no".
- **Files are streams** from end to end, with 8 MiB buffers and a limit on parallel
  uploads: six sources and six results on each replica. A customer has at most three of each
  on the way at a time, so nobody takes all the places.
  Above a limit the caller gets `503` with `Retry-After`. What is read into memory has a
  limit of its own: the list of files of an archive, the body of a request, a page of a log. A transfer that stands still
  for a minute is ended, and one that stays below 50 KB a second as well.
- **The name of an object is stored before the object.** So the end of a build deletes
  its source also when the service was killed during the upload.
- **Room in the store is reserved**, in the database and under one lock, before a file is
  sent. Two files on their way cannot both get the last room. A service that is stopped
  clears up its unfinished files before it ends. What a killed one leaves is found by the
  others: a file on its way is marked as alive every 30 seconds, and one without that for
  five minutes is deleted.
- **The lease of a customer** is a field of the build in the database, renewed at most every
  tenth of its length. A request renews it also when its sender does not wait for the answer.
  Any replica ends it, after it has read the build again.
- **The object store is behind an interface** (`s3artifact.Storage`).
- **The contract is tested** with the real programs of both sides, PostgreSQL, an S3
  server and the rules of the public edge (`coordinator/tests/builds`). Only Tart
  and macOS are stand-ins.

- **An order is sent at least once and carried out once**: the key of the order is stored in
  the transaction that makes the build.

## Consequences

- Results are gone after three days, and large ones do not fit: 500 MB each. A larger store
  is a matter of settings.
- `workloads-svc` must be updated before `build-gateway`. In between builds wait: it hands
  over only what the new `build-gateway` tells it. The other way round `build-gateway`
  notices that its requirements were not understood, takes the build back and ends it as
  `rejected`.
- `build-gateway` must be updated before anybody sends `lease_secs`: the older one refuses a
  field that it does not know, with `400`. For the same reason it does not go back to one
  before that. During the update a replica of the release before may drop the lease of a build;
  that build then goes on without one.
- The same order holds for the files of a failed build and for `Idempotency-Key`:
  `workloads-svc`, then `build-gateway`, then the rules of the public edge, then the Macs, and
  the tool at the end. Each of them goes on with older ones around it. An older
  `workloads-svc` does not pass `failure` and `measured` on. A Mac gives up after three tries
  when a service does not know the path. An older `build-gateway` refuses the field with
  `400 invalid_body`; the tool then orders without it and says so. An older one ignores the
  header, and a lost answer can make a second build, as before. While it is being updated, a
  replica of the release before drops the new fields of a build that it writes.
- Macs with an old program get no builds any more. The builds wait for one that is updated,
  and `waiting_reason` says so.
- Three things changed for customers: `git_url` with ssh is refused, a download
  returns the file, and a build waits up to 24 hours for a Mac instead of 30
  minutes.
- A bucket and two secrets (the store's key, the key for the secrets) are needed
  before customers can use it. The bucket should have a rule that removes
  unfinished multipart uploads after a day.
- `workloads-svc` ends every build that `build-gateway` does not. It learns `timeout_secs`
  from a label; for a build without it, it takes the longest limit, two hours.
- Losing the key for the secrets loses only the secrets of builds that wait at that
  moment. They end as `failed` and are not charged.

## Addendum (2026-12-24): signed results

The checksum of a result comes from the same service as the result. So until now a
customer had to believe our servers that a file is what the Mac has built. Now the Mac
signs it, with a key that none of our servers has, and the customer checks that with a
public key which reaches him on another way.

**The format is the standard one**: a [DSSE](https://github.com/secure-systems-lab/dsse)
envelope with the type `application/vnd.in-toto+json`, around an [in-toto statement
v1](https://in-toto.io/Statement/v1) with [SLSA provenance
v1](https://slsa.dev/provenance/v1). The type is a part of what is signed, so the
signature is good for nothing else.

**The key** is an Ed25519 key. `iogridd` makes it when it is first needed and keeps it as
`signing.key` in its state folder, readable for its own account only. It is another key
than the one for our services, it is never sent, and no log has it. `iogridd signing-key`
prints the public key, its fingerprint and when it was made.

| What happens to the Mac | The key |
|---|---|
| an update, also one that fails, and a new pairing in the same account | stays |
| `iogridd pair --change-account` into another account | is deleted: it spoke for the owner before |
| `iogridd uninstall`, the disk is erased | is deleted |
| it built without a VM (`native`) before, and now with one | stays, but the commands of those builds could read it: the owner makes a new one |
| the file cannot be read or is damaged | stays as it is, and nothing is signed |
| the file is gone | a new one is made, and never without a word: the log has its fingerprint, and `iogridd status` shows the key and since when it is there |

**What is signed, and when.** One statement for each attempt, when all its files are
with us: its results, or the files for the case that it fails. None for a build that was
cancelled, and none for one that returns nothing. Everything in it is what `iogridd` has
ordered or measured itself, outside the VM or before the first command of the customer ran in
it. So a build cannot choose what is said about it, except for the names and the content of its
files, and the code that its command ends with:

- `iogridd` computes size and SHA-256 of a result from the bytes that it passes on to us.
  A VM that names another checksum than it sends ends its build as `failed`.
- The commit is read right after the clone. With an uploaded source it is the SHA-256 of
  the archive that was unpacked.
- The version of Xcode is that of the image, not the one that was ordered.

**An Android build is signed as one.** Its statement has [a type of its own](#android-build-v1),
for the same reason as below, and names no Xcode. `build-gateway` takes no statement of one
platform for a build of the other, and the tool refuses it. All of this is the signature of
the **Mac** under the list of files. The signature **in** an app is another one: an APK that
the customer has signed himself and sent back (`PUT /v1/builds/{id}/signed/{name}`) is not what the
Mac has built, so no statement has its checksum.

A `native` build gets no statement: without a VM its commands could read the key.

**Files of a failed build are signed as what they are.** A customer believes the report and
the pictures of his tests, so nobody may be able to show him those of another build. The Mac
signs what came back with `artifact_paths_on_failure` like results, and the exit code with it.
It says "this command has run here on this source, it ended with this code, and these files
came back", and never that something good was made:

- **The statement has a type of its own**, [described below](#ios-build-that-failed-v1). Whoever
  does not know the field with the exit code would take the files for results, and SLSA allows
  a field of one's own only where nobody is misled by ignoring it. So a program that knows only
  the type of good results refuses them; a tool from before this change does. `cosign` compares
  no `buildType`: the how-to shows how to read it.
- **Nobody gets them who did not ask for them.** `iogrid build verify` refuses them without
  `--failed`, and results with it. `iogrid build --signed-by` puts them into a folder of
  their own, beside the one of the results.
- **The exit code of `iogrid build` stays the one of the command.** It compares these files like
  results, and the exit code too. If something does not fit, it fetches none of them and says
  why, but does not end with 123: the build has failed either way.
- **`build-gateway`** takes such a statement only for a build that has such files, and
  one about results only for a build that has none. When a build ends in another way than what
  was signed, the statement goes.
- **Signed is what had come** when the Mac had to stop, after five minutes or because its disk was
  full. If the last file came in that very moment, so that the Mac does not know it, the list
  does not fit, and nothing is signed.
- The patterns are signed as well, and the tool compares them when it has the order at hand.
  They are no part of the checksum in the random value (below): an older Mac does not name them,
  and its good results would be refused. With `--attach` and `verify` the tool shows them, and
  says that it has not compared them.

**Which order it answers.** The number of a build comes from us, and a folder that did not
change is packed into the same archive. So a statement about an older build, true and
signed, would fit a new order. And whoever comes back for the results later does not have
the order at hand any more. Therefore the tool sends a random value with the order
(`nonce`, 16 to 128 letters, digits, `-` or `_`), the Mac signs it with the rest, and the
tool takes no statement without it. What the tool sends are 26 random characters, a `-`,
and a SHA-256 over the order: the archive, the command, the settings, the names of the
secrets, the patterns, the platform if it is Android, and the version of Xcode and the time
limit if they were named. So the
value alone is enough: `--attach` and `verify` compute the same from what the Mac has signed,
and a build with another command does not fit. The tool prints the value when somebody has to
come back for the results, with `--detach` also in a line for a script.

An order that was made without the tool, for example of a repository, has another value or
none. Then the tool can compare the key, the number of the build and the files. That this Mac
has signed exactly these files is worth knowing by itself. But the exit code is 0 then, and a
script sees no more than that. So `--attach` asks for the value, and ends before it has asked
the service anything if there is none, or only a part of one. Whoever has none says so:
`--nonce none`. Then the tool shows the whole order, and its last words are what it did not
compare. `verify --nonce` also takes a value of the customer's own.

**What we do with it.** `build-gateway` takes a statement (`204`) if it is about this
build, this attempt and exactly the files that are stored (`400` if not, `409` when the
build has ended). It cannot make one and does not say that a signature is right: it does
not know the key. `GET /v1/builds/{id}` has it as `statement`, and `statement_note` when
files came back without one; lists have neither. It is deleted together with the results,
and when another file or another Mac takes their place. A Mac that cannot sign, or cannot
deliver it within two minutes, ends the build as usual: the results are there, and there
is no statement. These two minutes begin when the VM is gone. The limit of the build does
not cut them off, and the customer never pays for more than that limit. An older program
sends none either. While `build-gateway` is being updated, an old replica that writes a
build drops its `nonce` and its statement. The files stay, and `--signed-by` refuses them.

**A folder with old results.** A file too many would look like a result, so the tool looks
before it orders, when nothing is paid yet. What the last build has returned, unchanged, may
stay until the next results are accepted; then it goes. Before that the tool looks once more:
what somebody has changed or put there while the build ran stays, and the tool names it and
the command that fetches the results. Anything else in the folder ends the tool, and it has
deleted nothing by then.

**Who checks.** `iogrid build --signed-by KEY`, the input `signed-by` of the action, and
`iogrid build verify` for files that are there already. For results they end with exit code 123
when there is no statement, when it has the signature of another key, is about another build,
source, command or setting than what was ordered, or names other files. No file is fetched
before that. One that then arrives different does not get its name.

### iOS build, v1

`buildType` of the provenance is the address of this section. The statement has:

| Field | Content |
|---|---|
| `subject` | each file with `name`, `digest.sha256` and `annotations.size` |
| `buildDefinition.externalParameters` | the order: `source` (`kind` is `git` with `repository` and `ref`, or `upload`), `command`, `env`, `secrets` (names only), `results`, `results_on_failure` if the customer named any, `xcode`, `timeout_secs`, and `nonce` if the customer sent one |
| `buildDefinition.internalParameters.image` | the image: `name`, `xcode` (the version that is in it), `macos`, and `made_on_this_mac` |
| `buildDefinition.resolvedDependencies` | `source` with the `gitCommit` that was checked out, or the `sha256` of the archive; and `image` with its digest, or `base image` with the digest of the one that this Mac has made its image from |
| `runDetails.builder` | the program and its version |
| `runDetails.metadata` | `invocationId` is `<build_id>/<attempt_id>`; `startedOn` and `finishedOn` by the clock of the Mac |

A change that a reader of v1 would misunderstand gets a new `buildType`.

### iOS build that failed, v1

`buildType` of the provenance is the address of this section. The files in `subject` are those
that `results_on_failure` names, and no results. All fields are as above, with two more:

| Field | Content |
|---|---|
| `runDetails.metadata.iogrid_exit_code` | how the command has ended, never 0; 124 when its time was over |
| `runDetails.metadata.iogrid_failure` | `command` or `time_limit` |

### Android build, v1

`buildType` of the provenance is the address of this section. All fields are as in "iOS build,
v1", with these differences: `externalParameters` has `platform`, always `android`, and no
`xcode`; `internalParameters.image` has no `xcode` and no `macos`. The image is a Linux that
this Mac has made, so `resolvedDependencies` has the digest of its base.

### Android build that failed, v1

`buildType` of the provenance is the address of this section. It is to "Android build, v1" what
"iOS build that failed, v1" is to "iOS build, v1", with the same two fields more.

### Keys

The public key has to come on a way that is not ours. From our website or our API it would
prove nothing: whoever could swap a file there could swap the key as well. So the owner of
the Mac reads it there and gives it to the customer, best with the fingerprint on a second
way. A new key he announces on the same way, before he builds with it; that the tool names an
unknown key is no announcement. The old key stays good for the files that it has signed. When
a Mac is lost, or others had access to it, to its disk or to a backup, the customer takes its
key out at once, and builds again what he had not checked before the day on which they had
it. If nobody knows that day, he builds everything again.

There is no list of keys that are no longer valid, and no end date in a key. Each customer
has the few keys of the Macs that he trusts. A public log with trusted times, as Sigstore
has, would tell when something was signed. It would also show everybody who builds what,
and when.

**A customer learns of a new key only after the build.** The tool refuses the results, names
the key and the command that fetches them once the owner has confirmed the new key, so the
build is not lost. To say it before the build begins, we would have to know with which key the
Mac is going to sign, and we do not: no service of ours stores a key, and a Mac shows its key
only to people at that Mac. It would take the fingerprint in what the Mac reports about
itself, a place for it in `workloads-svc`, and a choice among several Macs by key. Such a word
of ours could be a warning and never a proof, because it comes from the server that need not be
believed. That is a piece of work of its own, and there is nothing of it here.

### What it does not prove

- That the Mac is honest. Its owner can still see and change what happens there, the key
  included. The signature says which Mac's key has made the statement, and no more.
- That the program on the Mac is honest. It comes from our releases. A key that we do not
  have protects against a server that swaps files, not against a changed program.
- That nobody has broken out of a VM. `iogridd` and its VMs run in one account of the Mac
  ([ADR 0001](./0001-ios-build-isolation.md)), so whoever breaks out of one can read the key
  and sign as that Mac. Where builds of several customers run on a Mac, its signature is
  as good as the VMs.
- That a build is the newest one, and that it is what was ordered, if nobody compares its
  random value, that is with `--attach --nonce none` and with `verify` without `--nonce`.
- That a build has failed, if it returned no files for that: then its exit code is only our word.
- That the values of the secrets were the customer's. The statement has their names only:
  a checksum of a short secret would give it away.
- That the app does no harm, or that a second build gives the same file. What the command
  fetches from elsewhere, such as packages, is not in the statement.

**Status:** Accepted
