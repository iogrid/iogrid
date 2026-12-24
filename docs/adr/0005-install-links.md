# ADR 0005 — How a finished app gets from a build to the iPhone of its maker

Date: 2026-12-24. Builds on [ADR 0001](./0001-ios-build-isolation.md) (which Macs we trust)
and [ADR 0003](./0003-ios-build-delivery.md) (how the results of a build come back).
Refs #866, #861.

## Context

A build gives back an unsigned archive. To get it onto an iPhone, somebody needs a computer
that signs it and a cable. #866 wants to do without both: a helper on the iPhone fetches the
app, signs it there with the Apple account of the person, and installs it. That account and its
password never come to us.

The helper needs two things from us: **one file** in the form that iOS installs, and **a way to
get it** on a device that has neither an API key nor a login of ours. The maker of the app
orders a build on one device and opens a link on another one.

This ADR is the contract for both, on `build-gateway`. The page that a browser shows for a
link, updates and renewals of an installed app, the kind of link that is for other people, and
the button "stop" come later (#866).

## Decision

### 1. The file

`build-gateway` makes the file itself, with its own program, out of a result of the build: an
`.xcarchive`, an `.ipa` or an `.app`. The build command has no part in it, so a customer needs
no script for it and cannot change what we say about the file.

- **Form:** `Payload/<name>.app/…` and nothing else, packed as an `.ipa`. The compressed bytes
  of each entry are copied as they are, their checksum is tested on the way. So nothing is ever
  unpacked to a disk, and a file of 2 GB needs no more memory than a small one.
- **A copy of its own**, with its own SHA-256 and size. The results of a build are deleted after
  three days; this copy stays while somebody needs it (section 4).
- **With it stand:** the build and the attempt, the Mac and since when we trust it, the source
  commit (only if the build was ordered for a commit; a branch or a tag can be moved) or the
  SHA-256 of the uploaded source, name, bundle identifier, version, build number and minimum
  iOS from the app's own `Info.plist`, and the names of the rights it was built for.
- **The rights** come from the `.entitlements` files that the build returned beside the app: an
  app without a signature does not contain them. Without such a file `known` is `false`, which
  means "nobody can say", not "none". A right that Apple gives to paying members only has
  `free_account: false`. That is a hint for the person and refuses nothing.

**What is refused**, before anything goes to an iPhone. The answer has one of these words and a
sentence:

| Word | What it is |
|---|---|
| `package_not_an_app` | no readable archive, or no app in it |
| `package_ambiguous` | two files of one name, also when they differ only in the size of letters or in how an accent is written; or a list that does not fit the files |
| `package_unsafe_path` | a path that leads out, or a link |
| `package_damaged` | a checksum does not fit |
| `package_too_large` | above 100,000 files, 2,000 bundles, 8 MiB of names or 4 GiB **unpacked**; the size that counts is measured, not the one that the archive claims |
| `package_for_simulator`, `package_not_for_iphone` | built for a simulator, or for another device |
| `package_store_copy`, `package_already_signed` | encrypted by the App Store, or with a signature already |
| `package_contains_app`, `package_misplaced_code`, `package_cannot_be_signed` | an app within the app, a program in a place that iOS does not take, or one that cannot get a signature |
| `package_signing_tool` | an app that signs other apps itself: tools of this kind write the person's key into it |

The helper checks the same again on the iPhone. We check first so that the maker reads the
reason beside the build, and not later on the iPhone.

**Only from a Mac that we trust.** The Mac has to have had our mark (ADR 0003) *when the build
began*, without a break until now. A mark that came later says nothing about that build. We ask
`providers-svc` when a link is made, looked at and used, and keep no copy of the answer. If it does not
answer, nobody gets anything, and no link is used up: `503`.

**When it is made:** with the first request for a link, not at the end of each build. Most
builds are tests, and a second copy of each would fill the store. It takes seconds for a small app and minutes for
the largest one; meanwhile the answer is `202`.

### 2. The link

All answers have `Cache-Control: no-store`. Errors are `{"error": "<word>", "message": "<sentence>"}`.

| Request | Who | Answer |
|---|---|---|
| `POST /v1/builds/{id}/install-links`, body empty or `{"file": "<a result>"}` | the maker, with the API key; signed in on the website through `POST /api/v1/customer/builds/{id}/install-links` with `workspace_id` | `201` with the `link`, `kind`, `expires_at`, `app` and `rights`; `202` with `Retry-After` while the file is made |
| `POST /v1/install-links/lookup`, body `{"reference": "…"}` | whoever has the link | `200` with `kind`, `name`, `maker`, `size`, `usable`. Changes nothing |
| `POST /v1/installs`, body `{"reference": "…"}` | the helper | `201` with `installation_key`, `maker_mark`, `statement` (SHA-256, size, bundle identifier, version, build number, time), `name`, `minimum_ios`, `rights`. Uses the link up |
| `GET /v1/installs/current/app`, `Authorization: Bearer <installation key>` | the helper | the file, with `ETag` (its SHA-256) and `Range`; with `?sha256=` only that one |

The link is `https://<host>/install/b#<reference>`. The reference is 32 random bytes, written
as 43 characters (base64url). It stands behind a `#`, which no browser sends to a server.

- It works **once** and for **24 hours**. An hour would be too short: whoever installs their first app
  has to set up the iPhone for that, and may need an evening.
- `404 link_unknown`, `410 link_used`, `410 link_expired`. A body without a whole reference is
  `link_unknown` too, and no error repeats a piece of it.
- `maker` is empty for now. Nobody has checked the name of a maker yet, and a claimed one
  would help whoever wants to pass for somebody else.
- `maker_mark` is a random value, always the same for one maker. By it the helper knows that a
  second app comes from the same maker as the first. It opens nothing.
- The installation key is for one app on one iPhone. If its maker installs the same app with a
  new link, the key before it ends (`410 replaced`).

**The way to the file.** The full contract of an installation has five calls. Only the file is
built now, because without it a used link would lead to nothing. It has its final address and
form already: it is the same call that a renewal will use. So the helper does not have to change later, and
no second, temporary way to a file exists that somebody would have to close again.

**If the answer to `POST /v1/installs` gets lost**, the link is used and nobody has the key. The
maker makes a new link, and the lost key ends when that one is used. The other way, to give the
key out again to whoever repeats the request, would make the link work twice.

### 3. Patterns

| Question | Chosen | Instead of |
|---|---|---|
| Who may install | **Capability link**: having it is the right. The iPhone has no account with us, and needs none | a login on the iPhone; a code to type in, which is short enough to be guessed |
| Used once | **One-time token by an atomic update**: `UPDATE … WHERE redeemed_at IS NULL AND expires_at > now`. One statement decides; whoever comes at the same moment waits for that row and finds it used. **At most once** | read and then write, which two pods can do at the same time; a lock in Valkey, a second store that has to agree with the first |
| Link and installation | **One transaction** in one database | a saga or an outbox: no second service takes part |
| **Order** | Locks always in the order link, maker, file, installation. Uses of links of *one* maker go one after the other, those of different makers do not touch each other. A unique index allows one installation in force per maker and app, whatever the program does | one lock for all; serializable transactions with retries |
| The file | **A lasting job with a lease**: a row in the database says that it is being made, the pod renews it every 30 seconds, and after 5 minutes of silence another one starts anew. Its result counts only while the lease is its own | a queue: whoever waits is a person at a screen, and the next request starts the job again anyway |
| Room | **Reserved before the work**, under the same lock as the files of builds | counting afterwards, when the store is full already |
| Whether a Mac is trusted | A **synchronous** question that **fails closed** (consistency before availability) | a copy in a cache or from events, which would let an app through after the mark is gone |
| Secrets | A **type** that prints `[secret]` in every log, error and trace; only one method gives the characters | care at each place |

### 4. What we keep, and for how long

| What | Kept until |
|---|---|
| the file | no link that can still be used and no installation in force needs it, and it is an hour old |
| the reason why no file could be made | 10 minutes; then the maker can try again |
| a link: hash of the reference, kind, maker, file, times | 12 months after its end, so that an old link says `link_used` and not `link_unknown` |
| an installation: hash of the key, kind, maker, bundle identifier, file, times | 12 months after the last sign of life |
| the mark of a maker | as long as the maker is a customer |

**About the person with the iPhone we store nothing:** no name, no Apple account, no identifier
of the device, no address. The key says *that* there is an installation, not whose. The time of its last
sign of life is written down at most once a day, because more would say when somebody uses the
iPhone. Nothing in this module reads the address of the caller. It is in the traces
of our services, as with every request (existing behaviour, not changed here).

**The maker** is a workspace. Its row is the only thing with a reference to a customer; if it is
deleted, its links and installations go with it, and the sweep deletes the files. Nothing deletes a workspace from
`build-gateway` yet. That has to come with the deletion of an account.

**Limits:** 100 links per maker in 24 hours, 300 requests per minute with one link and with one
installation key, 1000 MB of files per maker
(`BUILD_GATEWAY_MAX_INSTALL_MB`), and half of the whole store for these files, because they can stay for a
year and the results of builds need room again every day. Each pod makes two files at a time,
one per maker. The requests per minute are counted in each pod for itself, so there can be more with
more pods.

**No limit goes by the address of the caller.** Behind some entries every iPhone arrives with the
same address. Such a limit would count the whole world as one iPhone, and one stranger could stop
everybody's installs. Tries with unknown links have no common limit either: before the look into
the database it would stop the real links too, and behind it it would save nothing. 256 random
bits need no protection against guessing.

### 5. Threats

`/v1/install-links/lookup` and `/v1/installs` are open to the whole internet, without an account.

| | Threat | What stands against it |
|---|---|---|
| **S**poofing | Guess a reference or a key | 256 random bits each |
| | Send a person the link of somebody else's app | The page and the helper show name and kind. `maker` is empty rather than claimed. `kind` comes from the database, never from the request. *Left over:* a link of the kind "own" installs on any iPhone; the helper asks the person |
| | Order a link for the build of somebody else | The build is searched within the workspace of the API key, or of a login whose membership `identity-svc` confirms. The internal call needs the service token and is not published |
| **T**ampering | A Mac gives back another app than it built | Only Macs with our mark, from before the build until now. *Left over:* the owner of a trusted Mac. The database has a place for the Mac's own signature |
| | The file changes on its way | SHA-256 in the answer to `POST /v1/installs` and in the `ETag`; the helper compares |
| | An archive that attacks whoever unpacks it | Section 1. We unpack nothing to a disk. All lists have limits, and the readers of the formats are tested with random input |
| **R**epudiation | "I never got a link" | The row says when a link was made and used. By whom, we do not know, on purpose |
| **I**nformation disclosure | A reference or key in a log, a trace, a referrer, a history | Behind `#`, in bodies and in `Authorization` only; one test sends every request through the real middleware and searches all records |
| | Our database gets out | Only hashes of references and keys. The marks are readable, and open nothing |
| | A cache in between keeps an answer | `no-store` on all, errors too |
| | The preview of a messenger uses the link up | It does not get the part behind `#`; and only `POST /v1/installs` uses a link |
| **D**enial of service | Many requests | Limits per link and per installation key, body at most 4 KiB. An unknown reference costs one indexed read, one in a wrong form none. *Left over:* a flood, which the entry has to stop |
| | Stop the installs of others | No limit is shared: not by address, not by unknown links |
| | Many or large files | Limits per maker and in all, two files at a time per pod, fixed memory, 30 minutes at most |
| **E**levation of privilege | Use one link on many iPhones | The atomic update |
| | Use a key for another app | A key is bound to one file; the request names none but by its SHA-256 |
| | Go on after our trust in a Mac is gone | Links that are not used end at once. *Left over:* what is installed already can still fetch its file; stopping that comes with the renewals |

## Consequences

- An installation of ioGrid without a database or an object store answers `503 no_installs`.
- The tables are new, and the release before does not know them. While both run, its pods do not
  count the files for iPhones, so the store can go above its limit by at most those. The quota of the bucket
  holds.
- Who builds from a public repository without secrets may get a Mac that we do not trust, and
  then no link (`mac_not_trusted`). An uploaded source always goes to a trusted Mac.
- The page behind the link is on another host than the API. It has to pass its two requests
  on through its own server, or `build-gateway` has to allow its origin. That is decided with the page.

**Status:** Accepted
