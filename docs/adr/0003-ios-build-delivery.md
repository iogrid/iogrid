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
| `cannot_build` | why it can take none now, in its own words. It then gets none. `preparing: ` comes first if the Mac is getting ready by itself, for example while it makes its image: the customer then reads that, and not that it has a problem |
| `cannot_fetch` | why it can load no further VM image now, for example for want of space. It then gets only builds whose image it has |
| `images` | with `cannot_fetch`: the names of the images it has, with commas between them. An image that the Mac made itself has the name that `tart_image` has for its version of Xcode |
| `cannot_start` | names of images with which no VM starts on this Mac while it can build with others, with commas between them. It gets no build that needs one of them |

Each assignment has these fields besides the old ones:

| Field | Meaning |
|---|---|
| `protocol` | `2`. An assignment without it comes from an older coordinator: only the old fields count |
| `source` | `git` (`repo_url`, `git_ref`) or `upload` (fetch it, see below) |
| `source_sha256`, `source_size_bytes` | of the archive, with `upload` |
| `env`, `secrets` | maps, never `null`. Secrets stay in memory: not on the Mac's disk, not on a command line |
| `artifact_paths` | patterns of the results, already resolved. Empty: nothing is returned |
| `timeout_secs` | limit from `running` to the final status; the Mac ends the build then |
| `xcode_version` | the version, never `latest`. The image is in `tart_image`, as before |
| `native_allowed` | whether the build may run without a VM: only if the owner of this Mac submitted it. The trust mark changes nothing about that. A Mac with `runner=native` gets no others, and none with a signing certificate |

An assignment comes again with every poll until the Mac has reported on it.

The answer also has `active`: the ids of all attempts this Mac still has. A Mac
that runs an attempt which is not in it stops the VM (the build was cancelled, or
given to another Mac). A Mac that has ended an attempt which is still in it sends its
final status again.

**The source** `GET …/assigned-workloads/{attempt}/source`: the archive, with
`Content-Length` and `X-Iogrid-Sha256`. `Range` works, so a broken download can go
on.

**A result** `PUT …/assigned-workloads/{attempt}/artifacts/{name}`, with
`X-Iogrid-Sha256`. The limit is 500 MB (setting). `201` when it is stored; sending
the same name again replaces it. A name has 1 to 128 characters from
`A-Z a-z 0-9 . _ + -` and does not begin with a dot. A build has at most 50.

**Order.** `running` when the VM is up, then the results, then the final status.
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
`retry`.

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
`.xcarchive`) is returned as `<name>.zip`, and nothing inside it again. Nothing is
returned when the command did not end with 0; the log is.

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
(settings; `429`).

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

One client serves SeaweedFS and MinIO. The settings are `BUILD_GATEWAY_S3_*`, or
the files of the platform's object-storage contract v1 in
`OBJECT_STORAGE_BINDING_DIR`. Without a store the service starts and refuses
builds that need one with `503 no_object_store`. Nothing is kept in memory only.

The log is kept in the database as long as the results, 64 MiB for a build, where each
line counts with its text and 200 bytes more. So it
can be read after the end, and a restart loses no line. The stream of
`GET /v1/builds/{id}/logs` ends with `event: end`. A stream that ends without it was
interrupted: ask again with `Last-Event-ID`.

### 5. Trust

Only an administrator marks a Mac as trusted:
`PUT /api/v1/admin/providers/{id}/build-trust` with `trusted` and `reason`. The
change is written to the provider's audit log with the administrator's id and the
reason, which its owner sees; the owner cannot set the mark. It belongs to the key the Mac
had at that moment: a Mac that is paired again with another key is not trusted until it is
marked again. It belongs to the owner as well: when somebody else pairs the same Mac, the same
database transaction takes the mark from every entry that has its key.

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

One build at a time per Mac, at most two by setting (Apple's limit for macOS VMs).
The others wait in order of arrival, in one queue from which the Macs fetch them.
A build that no free Mac can take does not hold up the ones behind it.

While a build waits, its status is `queued`, with `queue_position` (1 is next) and
`waiting_reason`. It names the first thing that is in the way on all connected
Macs: none is connected, their macOS is too old for this Xcode, none is trusted,
their program is too old, they build without a VM, they have a problem at the
moment, they have no room for the image, one is being prepared, or all are busy. It waits
for 24 hours at most, then it ends as `rejected`. If `workloads-svc` cannot be reached when a build is handed
over to it, the build stays `queued` and is handed over later.

A Mac that has the build and is silent for 15 minutes loses it. A Mac that comes back
gets `409` and stops.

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

A Mac that cannot begin builds must not use up the queue, and a build that can begin
nowhere must not stop a Mac for everybody else. So a failure is counted for the image:

- A Mac that could not begin three different builds with one image, one after another,
  gets none with that image for 30 minutes. It goes on getting builds with others.
- The program on the Mac is stricter. After a VM that did not start it says `cannot_build`
  and makes trial starts, each time with another image that is on the Mac. An image that has started a VM before comes first. As soon as one starts,
  only the images that failed are left out (`cannot_start`), and a trial that works takes
  each of them back in. If the failed image is the only one on the Mac, nothing is known
  about the Mac itself, and only builds with that image go elsewhere.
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

- **Delivery to a Mac is at-least-once**, by polling: the attempt id makes it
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

**Status:** Accepted
