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

This ADR is the contract for both, on `build-gateway`, and for the page that a browser shows for a
link (section 6). Updates of an installed app, and the kind of link that is for other
people come later (#866).

**Since 25 December an install link can also bring an app for Android.** The routes, the life of a link and the page are those of
this ADR. An Android phone needs no helper: its browser fetches the file, and the maker has signed it. So the file, its refusals and the
way to it are different: [ADR 0007](./0007-android-builds-and-demos.md), section 6, and
[the contract](../contracts/builds-v1/README.md#7-the-install-link). What stands below about the file, about the helper and
about installations holds for the iPhone.

## Decision

### 1. The file

`build-gateway` makes the file itself, with its own program, out of a result of the build: an
`.xcarchive`, an `.ipa` or an `.app`. The build command has no part in it, so a customer needs
no script for it. SHA-256, size and form are what we measured. Name, version and rights are what
the build says about its own app: we check their form and pass them on, we do not vouch for them.

- **Form:** `Payload/<name>.app/…` and nothing else, packed as an `.ipa`. The compressed bytes
  of each entry are copied as they are, their checksum is tested on the way. So nothing is ever
  unpacked to a disk, and a file of 2 GB needs no more memory than a small one. Before that the
  whole result is compared with the SHA-256 that the Mac delivered.
- **A copy of its own**, with its own SHA-256 and size. The results of a build are deleted after
  three days; this copy stays while somebody needs it (section 4).
- **With it stand:** the build and the attempt, the Mac and since when we trust it, the source
  commit (only if the build was ordered for a commit; a branch or a tag can be moved) or the
  SHA-256 of the uploaded source, name, bundle identifier, version, build number and minimum
  iOS from the app's own `Info.plist`, and the names of the rights it was built for.
- **The bundle identifier** has at most 155 characters, and only those that Apple takes: `A` to
  `Z` in both sizes, digits, hyphen and dot. That holds for the extensions inside too; for a framework only the length.
- **The rights** come from the `.entitlements` files that the build returned beside the app: an
  app without a signature does not contain them. They are given for each program, the app itself
  and each extension such as a widget:
  `{"known": true, "programs": [{"bundle_id": "…", "list": [{"name": "…", "free_account": false}]}]}`.
  - Such a file does not say whose it is, so its **name** has to:
    `<bundle identifier>.entitlements`, or `<name of the program>.entitlements` as Xcode calls it.
    A file with another name says nothing about this app.
  - `known` is `true` only if every program in the app has its file. Else it is `false`, which
    means "nobody can say what else it needs", never "it needs nothing". A program without a file
    is not in the list; one whose file is empty is there with an empty list.
  - A right that Apple gives to paying members only has `free_account: false`. That is a hint for
    the person and refuses nothing.
  - All `.entitlements` of a build together have at most 500 names, 64 KiB of names and 1 MiB in
    all. With more there is no file for the iPhone. An app with twenty extensions has perhaps 100.

**What is refused**, before anything goes to an iPhone. The answer has one of these words and a
sentence:

| Word | What it is |
|---|---|
| `package_not_an_app` | no readable archive, or no app in it |
| `package_ambiguous` | two files of one name, also when they differ only in the size of letters or in how an accent is written; or a list that does not fit the files, also one that points behind the end |
| `package_unsafe_path` | a path that leads out, or a link |
| `package_damaged` | a checksum does not fit, or the file is not the one any more that the Mac delivered |
| `package_too_many_rights` | more rights than the limits above allow |
| `package_too_large` | above 100,000 files, 2,000 bundles, 8 MiB of names or 4 GiB **unpacked**; the size that counts is measured, not the one that the archive claims |
| `package_for_simulator`, `package_not_for_iphone` | built for a simulator, or for another device |
| `package_store_copy`, `package_already_signed` | encrypted by the App Store, or with a signature already |
| `package_contains_app`, `package_misplaced_code`, `package_cannot_be_signed` | an app within the app, a program in a place that iOS does not take, or one that cannot get a signature |
| `package_signing_tool` | an app that signs other apps itself: tools of this kind write the person's key into it |

This is the customer's own archive: an answer to the customer, and no error in our log. The one
exception is a result that is not the one any more that the Mac delivered. That is our store's
fault, so it is an error in our log as well. The helper checks the same again on the iPhone. We check first so that the maker reads the
reason beside the build, and not later on the iPhone.

**Only from a Mac that we trust.** The Mac has to have had our mark (ADR 0003) *when the build
began*, without a break until now. A mark that came later says nothing about that build. We ask
`providers-svc` when a link is made, looked at and used, and keep no copy of the answer. If it does not
answer, nobody gets anything, and no link is used up: `503`.

**When it is made:** with the first request for a link, not at the end of each build. Most
builds are tests, and a second copy of each would fill the store. It takes seconds for a small app and minutes for
the largest one; meanwhile the answer is `202`. Each pod makes two files at a time, in the order
in which they were asked for, and a maker has only one that is being made or waits. So the makers
take turns, whoever asks most often. One that its maker takes back meanwhile counts too, until
whoever is at work on it has let go and deleted what was there: at once in the same pod, within 5
seconds in another one, and after 5 minutes if that pod is dead. Until then the next one is `503 busy`.

**Whoever waits for a file that then goes** hears why: `410 withdrawn` if its maker has taken it back,
`410 replaced` if a newer version was ready at the same moment, `413` or `507` if there was no room.

**A new version** of an app, that is one of the same maker with the same bundle identifier, takes
the place of the one before it as soon as its file is ready. Links to the old one that nobody has
used end (`link_replaced`). An iPhone that has the old one keeps it, with its file, until the
new one is installed there. While the new one is being made, nothing changes; if it is refused,
nothing has changed.

### 2. The link

All answers below these paths have `Cache-Control: no-store`, also `401`, `404` and `405`. Errors are `{"error": "<word>", "message": "<sentence>"}`.

| Request | Who | Answer |
|---|---|---|
| `POST /v1/builds/{id}/install-links`, body empty or `{"file": "<a result>"}` | the maker, with the API key; signed in on the website through `POST /api/v1/customer/builds/{id}/install-links` with `workspace_id` | `201` with the `link`, its `id`, `kind`, `expires_at`, `app` and `rights`; `202` with `Retry-After` while the file is made |
| `GET /v1/builds/{id}/install-links` | the maker, both ways as above | the newest 100 links for this build, each with `id`, `state`, `created_at`, `expires_at`, `used_at`. Never a link itself: we do not have it. `state` is `open`, `installed`, `expired`, `replaced`, `withdrawn`, or `used` if we know nothing of that installation any more, for example because the app was removed from the iPhone |
| `DELETE /v1/builds/{id}/install-links/{link}`, with the `id` of a link | the maker | `204`. The link ends, or the installation from it if it was used |
| `DELETE /v1/builds/{id}/install-links`, with `?file=<name of a result>` for that one only | the maker | `204`. All links for the build and all installations from it end, and the file is deleted. `400`, and nothing has changed: `unknown_result` if the build has no result of that name and no app made of one is kept, `invalid_query` for anything else in the query. So a slip neither looks as if it were done, nor takes back more than was meant |
| `POST /v1/install-links/lookup`, body `{"reference": "…"}` | whoever has the link | `200` with `kind`, `name`, `maker`, `size`, `usable`, `minimum_ios`, `expires_at`. Changes nothing. Only whoever has the reference gets it, and could have the whole app as well: so no word of it tells a stranger anything |
| `POST /v1/installs`, body `{"reference": "…", "attempt": "…"}` | the helper | `201` with `installation_key`, `maker_mark`, `statement` (SHA-256, size, bundle identifier, version, build number, time), `name`, `minimum_ios`. Uses the link up. The same request again gets the same answer |
| `GET /v1/installs/current`, `Authorization: Bearer <installation key>` | the helper, before each renewal | `200` with `kind`, `installed` (`name`, `minimum_ios` and `statement` as above) and `known_until` |
| `POST /v1/installs/events`, body `{"event": "installed", "sha256": "…"}` or `"renewed"`, with the same key | the helper | `204`, also when it says it again. `404 no_such_file` if that is not the file of this installation, `400 invalid_event` for another event, `400 invalid_body` for no such body. What else stands in the body is ignored |
| `DELETE /v1/installs/current`, with the same key | the helper, when the person removes the app there | `204`, also when it says it again, and for every key in the right form that we do not know |
| `GET /v1/installs/current/rights`, `Authorization: Bearer <installation key>` | the helper | the rights, as in section 1. A call of its own, so that no other one has to read a list that a build has written |
| `GET /v1/installs/current/app`, `Authorization: Bearer <installation key>` | the helper | the file, with `ETag` (its SHA-256) and `Range`; with `?sha256=` only that one |

The link is `https://<host>/install/b#<reference>`, for an app of one's own. `/install/i` is for the
kind `invitation`, an app of somebody else, which nobody can make yet. The reference is 32 random
bytes, written as 43 characters (base64url). It stands behind a `#`, which no browser sends to a server.

**It stays in the address as long as the link can be used.** As soon as `build-gateway` says that it is
used, expired, replaced, taken back or unknown, the page takes it out with `history.replaceState`. An
earlier version of this ADR wanted it out as soon as the page had read it. That would cost more than it
gives:

- A person needs it there. A reload, "Open in Safari" in the browser of a messenger, and a tab that iOS
  has thrown away while somebody was in another app all load the address once more. Without the
  reference they would say of a good link that it is not whole.
- It would not keep the link out of the history for sure: a browser may have written down the first
  address by then, and a page cannot delete what stands there.
- What a messenger or a sentence has put behind the 43 characters, such as a full stop, does not belong to
  the reference. One more letter does, and the link is not whole.
- What is left is small: the history is that of the person whom the link is for, the link works once and
  for 24 hours, and the page loads nothing from others.

- It works **once** and for **24 hours**. An hour would be too short: whoever installs their first app
  has to set up the iPhone for that, and may need an evening.
- `404 link_unknown`, `410 link_used`, `410 link_expired`, `410 link_replaced` (there is a newer
  version, with a new link), `410 link_withdrawn`. A body without a whole reference is
  `link_unknown` too, and no error repeats a piece of it.
- `408 late_body`: the body did not arrive within 20 seconds. Nothing is used up, and the same request may
  come again. It is a word of its own so that nobody takes a good link for unknown. A call that needs no body
  may answer it as well, if one begins and does not end. It has done nothing then: what is done says `204`.
- `413 too_large`: the body has more than 64 KB. Nothing is used up here either.
- `attempt` is a secret in the same form that the helper draws by itself for this one use of the link. It may be
  left out; one in a wrong form is `400 invalid_attempt`, and nothing is used up.
- `maker` is empty for now. Nobody has checked the name of a maker yet, and a claimed one
  would help whoever wants to pass for somebody else.
- `maker_mark` is a random value, always the same for one maker. By it the helper knows that a
  second app comes from the same maker as the first. It opens nothing.
- The installation key is for one app on one iPhone. If its maker installs the same app with a
  new link, the key before it ends (`410 replaced`).

**What the maker takes back.** A link, an installation, or everything from one build. On an
iPhone that has the app nothing happens: the app stays and runs until the signature of its
person ends, after seven days or a year. We cannot reach it, and do not want to. The helper
hears `410 withdrawn` with its next call and then does not renew the app any more. To take
something back is no ban: whoever may order builds in the workspace can make a new link, as long
as the build has its results.

**If the answer to `POST /v1/installs` gets lost**, the link is used. That can happen at any time: the network
of the iPhone goes away, or a pod of ours stops in the middle of the answer and the entry says `502`. So
the helper draws `attempt`, keeps it, and only then sends the request. The key of the installation is made out
of both, attempt and reference (HMAC-SHA256). Whoever sends the same request again gets the same answer with
the same key, also after the 24 hours of the link; or `410 replaced` or `410 withdrawn` if the installation
has ended meanwhile. The link still works once: with another attempt, or without one, it is
`410 link_used`. We keep neither the attempt nor the key, only the hash of the key, as before.

Without an `attempt` a lost answer costs the link. The maker makes a new one, and if the same app was
installed before, that installation has ended too: until the new link is used, no iPhone has a working key for
this app. The app on it goes on running meanwhile.

**From the first day to the last.** With a free Apple account an app runs for seven days, then it has to be
signed anew. So the helper comes back every few days, for years, with the one key that the link gave it:

1. It asks `current`. `200`: the app may be renewed, with the file that `statement` names. `410 replaced` or
   `410 withdrawn`: not any more, as with every call with this key, and that does not change again.
2. It takes the file, from the iPhone or once more from us, signs it and installs it.
3. It reports `renewed`, and repeats that until it has an answer: `204`, or a word of ours with a status from 400
   to 499 other than `408` and `429`. The same holds for `DELETE`.

- **How long we know it.** Any call with the key is a sign of life, and `known_until` is 12 months after the last
  one. There is no other end: a row that is used every week is there after ten years, with its link and its file.
  We write the sign of life down once a day at most, and `known_until` goes by what is written down. So it is 364 to
  365 days away, and it is a promise: we forget nothing before it. After it the key is `401 key_unknown`.
  With a key that has ended, calls are no sign of life any more: it says `410` until 12 months after the last one.
- **A new version** of an own app changes nothing here. It has a link of its own, and until that is used, `current`
  answers with the version that is on the iPhone. The answer has no hint of the new one: whoever has a link of the kind
  `own` is its maker and knows. An installation from an invitation will get a field `newer` beside `installed`.
- **What a report is good for.** An own installation has one file as long as it lives, so there is nothing to choose
  by a report, and we keep none. It counts as a sign of life, and its SHA-256 is compared: a helper that has put another
  file on the iPhone hears it. With invitations it will say which of two versions has to stay. The helper sends it
  today already, so that it does not have to change then.
- **The app is removed.** `DELETE` deletes the row of the installation, at once and whether it had ended or not. Every
  other call with the key is `401 key_unknown` after that. The link stays `link_used`, also with the same `attempt`, as long
  as a link is kept (section 4). Its maker reads `used`. The file goes with the next clearing-up if no other link or installation
  needs it and it is an hour old, and its maker has the room again.
- Whether we still trust the Mac is not asked again here (section 5), and there is no switch yet with which we could
  stop the helper as a whole.

### 3. Patterns

| Question | Chosen | Instead of |
|---|---|---|
| Who may install | **Capability link**: having it is the right. The iPhone has no account with us, and needs none | a login on the iPhone; a code to type in, which is short enough to be guessed |
| Used once | **One-time token by an atomic update**: `UPDATE … WHERE redeemed_at IS NULL AND expires_at > now`. One statement decides; whoever comes at the same moment waits for that row and finds it used. **At most once** | read and then write, which two pods can do at the same time; a lock in Valkey, a second store that has to agree with the first |
| Link and installation | **One transaction** in one database | a saga or an outbox: no second service takes part |
| A lost answer | **An idempotent request**: the client brings the secret by which we know the request again, and the key follows from it. So there is no answer that we would have to keep | the usual stored answer of an idempotency key, which would be the installation key itself in our database; a key that the helper confirms with a second call, which can get lost as well |
| How the helper hears of news | **It asks, and the answer is the whole state**, not what has changed since. An iPhone sleeps, so nobody can be sure to reach it; whoever slept for a month has missed nothing. One question a week costs less than any line. No `ETag` on `current`: the answer is some hundred bytes, and a `304` would cost the same question at the database | server-sent events or a long poll: a line that iOS cuts soon after the helper has left the screen and that ends with every new version of ours, for news that come once in some weeks |
| How we hear of the iPhone | **At least once, with an idempotent receiver**: the helper repeats a report until it has an answer. A report says what is so and not what has changed, so the same one twice, or two in the wrong order, do no harm, and it needs no key by which we would know a repeated one | a stored list of reports, which would say when somebody uses the iPhone, and which nobody reads |
| The app is removed | **Delete the row**. Then nothing is left of the installation but the row of its link, which says when it was used, and the second `DELETE` is as good as the first. It locks this one row and then no other, so it fits the order below | a third way to end beside `replaced` and `withdrawn`, which a pod of the release before would not know, and which would keep a row for a year that nobody asks for |
| **Order** | Locks always in the order link, maker, file, installation, and several links in the order of their hashes; so it is for the clearing-up as well. Uses of links of *one* maker go one after the other, those of different makers do not touch each other. A unique index allows one installation in force per maker and app, whatever the program does | one lock for all; serializable transactions with retries |
| The file | **A lasting job with a lease**: a row in the database says that it is being made, the pod renews it every 5 seconds, and after 5 minutes of silence another one starts anew. Its result counts only while the lease is its own | a queue: whoever waits is a person at a screen, and the next request starts the job again anyway |
| Room | **Reserved before the work**, under the same lock as the files of builds, once it is known which app it is and how large its file becomes | counting afterwards, when the store is full already |
| Room among makers | **A share for each that no other can take**, and one common part above that (section 4) | one limit for all, with which two makers can stop everybody else; a fixed share only, which wastes the store |
| Turns in making | **First come, first served, with one place in the line per maker** | whoever finds a free place at the right moment |
| Turns in clearing up | **Round robin**: once a minute 100 files, one of each maker, then a second one of each | the oldest or any 100, with which one maker who leaves many keeps the others from their room |
| Callers without an account | **A bulkhead**: they have 4 of the 10 connections to the database together, and wait in one line for them. A question goes on when its caller hangs up, because it would else take its connection along | a limit by number, which refuses the real ones with the others (section 4) |
| How the page asks about a link | **A direct call from the browser, which `build-gateway` allows to one origin**: that of the website, which it knows already because it writes it into each link. The reference passes no other server of ours, no connection of the website is held for the up to 50 seconds of an answer, and nothing between the services has to be opened. That one origin may read the answer is **no protection**: whoever has a reference can ask without a browser. There is no cookie that somebody else's page could misuse | a pass-through in the website (backend for frontend): one more place that sees each reference, and one more to keep apart from the logs |
| Whether a Mac is trusted | A **synchronous** question that **fails closed** (consistency before availability) | a copy in a cache or from events, which would let an app through after the mark is gone |
| Secrets | A **type** that prints `[secret]` in every log, error and trace; only one method gives the characters | care at each place |

### 4. What we keep, and for how long

| What | Kept until |
|---|---|
| the file, with the workspace, the build and the Mac it is from | no link that can still be used and no installation in force needs it, and it is an hour old. At once if a new version has taken its place and no iPhone has the old one, or if its maker has taken it back |
| the reason why no file could be made | 10 minutes; then the maker can try again |
| the reason why a file is gone | one minute after it was deleted, for whoever still waits for it |
| a link: its id, hash of the reference, kind, maker, build, file, times | 12 months after its end, so that an old link says `link_used` and not `link_unknown`; with an installation in force as long as that, so that its maker can end it |
| an installation: hash of the key, kind, maker, bundle identifier, file, link, times | 12 months after the last sign of life, or until the helper says that the app is removed |
| what the helper reports | not at all, but for the time of the last sign of life |
| the mark of a maker | as long as the maker is a customer |

**About the person with the iPhone we store nothing:** no name, no Apple account, no identifier
of the device, no address. The key says *that* there is an installation, not whose. The time of its last
sign of life is written down at most once a day, because more would say when somebody uses the
iPhone. Nothing in this module reads the address of the caller. It is in the traces
of our services, as with every request (existing behaviour, not changed here).

**The maker** is a workspace. Its id stands in two places: in its own row, on which its links and
installations hang, and beside each of its files. If the row of the maker is deleted, the links
and installations go with it, nobody needs the files any more, and the sweep deletes them with
their rows within two hours. Nothing deletes a workspace from
`build-gateway` yet. That has to come with the deletion of an account.

**Limits:** 100 links per maker in 24 hours, 300 requests per minute with one link and with one
installation key, all its calls together. The requests per minute are counted in each pod for itself, so there can be more with
more pods.

**Room.** The files for iPhones can stay for a year, while the results of builds need room again
every day. So half of the store is meant for them, and it is shared so that no maker can take the
room of another. In numbers for a store of 5000 MB (`BUILD_GATEWAY_MAX_STORED_MB`):

| Part | Rule | Here |
|---|---|---|
| each maker for sure | a fiftieth of the store. Whoever stays below never hears `store_full`, whatever the others do, as long as the bucket really has the room that we count with | 100 MB |
| above that, all makers together | three tenths of the store. When it is used up, or the whole store is by our count, whoever wants more than the sure part gets `507 store_full` | 1500 MB |
| one maker in all | `BUILD_GATEWAY_MAX_INSTALL_MB`, else `413 too_much_stored`; the answer names the three largest files, which the maker can withdraw | 1000 MB |
| meant for the sure parts | the rest of the half. It is enough for 10 makers who use theirs up | 1000 MB |

- With more than 10 such makers their files go into the room of the builds. From 80 % of these
  1000 MB on there is a warning in the log: then the store has to grow. The program does not take
  anything back from a maker who has room for sure. Behind it stand the quota of the bucket and the disk.
  If these are full before our count is, everybody gets `507 store_full`, and there is an error in our log.
- Of one app only the **largest** file counts. For a while up to three are there: the one on
  the iPhone, the one that a link is for, and the one that is being made. So a new version needs
  only the room that it has more than the one before it, and the count of a maker says less than the
  disk holds. The whole store is counted in full. A file that was given up counts in full for its maker
  too, from the moment its size is known until it is deleted.
- *Left over:* whoever has builds in many workspaces has many sure parts. For builds a workspace
  needs an API key, which an operator gives out.

**No limit goes by the address of the caller.** Behind some entries every iPhone arrives with the
same address. Such a limit would count the whole world as one iPhone, and one stranger could stop
everybody's installs. Tries with unknown links have no common limit by number either: without the
address nothing tells a stranger from a guest before the answer is there, so it would refuse the real
links with the others. 256 random bits need no protection against guessing.

**What a flood of unknown links must not do** is stop the customers. So the calls without an account
have at most 4 questions at the database at a time, in each pod, and the rest waits in line. That holds
for looking at a link, using it and checking an installation key, not for sending the file. A call gets no
turn later than 45 seconds after its start, and a turn takes 5 seconds at most. Whoever has no answer by then hears
`503 busy` with `Retry-After`, within the minute that a request has. When it is the database that does not
answer, a warning in the log says so, once a minute. No link is used up by that. The one
exception is a database that does the very last step and does not say so in 5 seconds; the same `attempt` again
gets the answer then. The choice was made
by a measurement in an independent reading, with a trial of each: one process on one processor, 600
connections that ask for unknown links as fast as they can, one run each:

| | unknown links a second | a customer's list of builds, half in / worst | a real link, half in / worst | real links refused |
|---|---|---|---|---|
| no flood | | 1 / 2 ms | 1 / 4 ms | 0 of 40 |
| without the line | 6,260 | 103 / 187 ms | 191 / 280 ms | 0 of 40 |
| **4 at a time, the rest waits** | 5,843 | **2 / 21 ms** | 115 / 152 ms | **0 of 40** |
| a common limit of 200 a second | 9,835 | 162 / 947 ms | 71 / 641 ms | 38 of 40 |
| a common limit of 5,000 a second | 10,949 | 89 / 520 ms | 145 / 565 ms | 5 of 40 |

The program as it is now, measured again on another machine with and without the line: a customer's list 4 ms instead
of 142 (worst 55 instead of 273), a real link 158 ms instead of 267, an installation key 311 instead of 425, none refused.
It has a price where the database is 2 ms away: with 600 strangers a real link takes 479 ms instead of 369. With 3,000 it is
faster again (2.3 s instead of 2.7), and a customer's list takes 4 ms instead of 1.4 s.

Strangers who **hang up** are another case. A question that ends with its caller takes its connection to the
database along, and everybody waits for new ones, the customers too: with 20 who hang up within 4 ms a customer's
list took 150 to 620 ms, worst 2.3 s, and 159 to 615 connections were opened in 12 seconds. So the question goes on without its
caller: 2 to 4 ms, worst 0.2 s, and 2 connections (four runs each on one machine, 1 ms without strangers). On a machine
without a processor to spare all of it is slow, and the gain was about a half. Only the use of a
link ends with its caller, because nobody would have the key. That costs a connection only with a real link.

The line protects the customers, and in this flood it refused no real link. It does not end a flood: with a
larger one the wait gets longer, up to the 45 seconds. Only the entry could end it, and nothing there does today.

### 5. Threats

`/v1/install-links/lookup` and `/v1/installs` are open to the whole internet, without an account.

| | Threat | What stands against it |
|---|---|---|
| **S**poofing | Guess a reference or a key | 256 random bits each |
| | Send a person the link of somebody else's app | The page and the helper show name and kind. `maker` is empty rather than claimed. `kind` comes from the database, never from the request: a link of somebody else that was given the address for one's own gets the heading of its kind as soon as the answer is there. *Left over:* a link of the kind "own" installs on any iPhone; the helper asks the person. A maker can also call an app "Checked by iogrid": beside each name the page says not to believe it |
| | Order a link for the build of somebody else | The build is searched within the workspace of the API key, or of a login whose membership `identity-svc` confirms. The internal call needs the service token and is not published |
| **T**ampering | A Mac gives back another app than it built | Only Macs with our mark, from before the build until now, or until the Mac was set up again after the build was finished (`trusted_before`). *Left over:* the owner of a trusted Mac. The database has a place for the Mac's own signature |
| | The file changes on its way | SHA-256 in the answer to `POST /v1/installs` and in the `ETag`; the helper compares |
| | An archive that attacks whoever unpacks it | Section 1. We unpack nothing to a disk. Every list has a limit that is checked before the list is kept: files, bundles, 8 MiB of names, 1 MiB for one `Info.plist` and for all `.entitlements` together, 500 rights. The readers of the formats are tested with random input |
| | A build says that its app needs no rights, or those of another one | The rights are what the build says, and the contract says so. The app does not get more by it: Apple decides that with the person's own account |
| **R**epudiation | "I never got a link" | The row says when a link was made and used. By whom, we do not know, on purpose |
| **I**nformation disclosure | A reference, attempt or key in a log, a trace or a referrer | Behind `#`, in bodies and in `Authorization` only; one test sends every request through the real middleware and searches all records. The `id` of a link stands in addresses; it opens nothing |
| | A reference in the history of the browser | It goes out of the address when the link is over, and not before (section 2 says why). *Left over:* whoever uses the browser of that person within the 24 hours, before the link is used, or gets the history of it from a sync. That is the person's own browser; the link works once, and its maker can take it back |
| | A program on the way writes the `#` of a link as `%23` | The page is a `404` then and says that the link is not whole; nobody but us gets the address. *Left over:* the reference has gone to our own edge and to the website as a path. The link works once |
| | A link that has lost its `/b` leads to a page with our statistics | They leave out what stands behind the `#` |
| | A page of somebody else asks about a link, or shows our page inside its own | It would need the reference first. Only the website's origin can read an answer in a browser, and `frame-ancestors 'none'` stands on the page |
| | Our database gets out | Only hashes of references and keys, and nothing of an attempt. The marks are readable, and open nothing |
| | A cache in between keeps an answer | `no-store` on all, also on `401`, `404` and `405` |
| | The preview of a messenger uses the link up | It does not get the part behind `#`; and only `POST /v1/installs` uses a link |
| | Try keys until one is known | 256 random bits. The other calls say `401` to every key that is not in force and has not ended, whatever its form; `DELETE` says `204` to every one in the right form |
| | Read out of our records when somebody uses the iPhone | One time per installation, moved once a day at most. A report is not kept |
| **D**enial of service | Many requests | Limits per link and per installation key, body at most 64 KB. An unknown reference costs one indexed read, one in a wrong form none, and all calls without an account share 4 of the 10 connections to the database. No open call reads anything that a build can make long; with the largest list of rights and 32 callers at once a process stays below 100 MB. *Left over:* a flood makes the installs slower as long as it lasts (section 4). Only the entry can end it, and nothing there does today |
| | Stop the installs of others | No limit goes by the address or by unknown links. Each maker has room for sure, and the makers take turns, in making and in clearing up. Who begins files and takes them back has one at a time, and what is left of it goes at once. *Left over:* two makers who fill the common part leave the others 100 MB each |
| | Many or large files | Limits per maker and in all, two files at a time per pod, fixed memory, 30 minutes at most for each |
| | Remove the installation of somebody else | It needs the key. *Left over:* whoever has it can do that, or keep the installation alive. Nothing happens on the iPhone but that the app is not renewed; a new link brings it back |
| **E**levation of privilege | Use one link on many iPhones | The atomic update. The same request again gives no second key |
| | Send the same request again to get the key of somebody else | It needs the attempt as well, 256 random bits that were never in the link. *Left over:* a helper that does not draw it at random gives its key to whoever has the link |
| | Use a key for another app | A key is bound to one file; the request names none but by its SHA-256 |
| | Go on after our trust in a Mac is gone | Links that are not used end at once. *Left over:* what is installed already can still fetch its file. Its maker can withdraw it; an operator cannot yet |
| | Take back what belongs to another maker | Link, build and workspace have to fit together; else `404`, as for one that does not exist |

### 6. The page

`/install/b` and `/install/i` on the website are one page with two headings. What stands before the
answer is the same for everybody, with the status `200` and without a redirect: also while the rest of the
website leads to `/in`, and for a messenger that fetches a preview.

- **It only looks.** It asks `POST /v1/install-links/lookup` and never `POST /v1/installs`. So neither a
  reload nor a curious person uses the link up.
- **For Android it has a button, "Get the app".** It asks for an address of the file and sends the browser there: the only thing on this page that
  uses something up, one of five addresses. Below it stands what the phone asks, step by step, what can be in the way, and who has signed
  the app. Which phone the app is for says the answer of `lookup`, so the page says nothing about it before. A kind of phone that it does
  not know is none of the two: "This page does not know this kind of app yet."
- **For the iPhone there is no button "Open".** The address of the link is itself what opens the app that installs it: iOS
  looks into `/.well-known/apple-app-site-association`. That app gets its entry there from the setting
  `IOGRID_INSTALL_APP_ID`, with exactly the two addresses. Our own app must name nothing below `/install/`,
  a test holds that. The page can copy the whole link, for whoever wants to paste it there.
- **As long as that app is not out**, the page says so, and until when the link is good. Later the setting
  `IOGRID_INSTALL_APP_URL` puts "Get the app" there. A link in one's own hand has to be tapped once more after that:
  no page can give it to an app that was not there before.
- **On a computer** it draws the link as a QR code, itself: a service that draws one would get the reference.
- **While there is no answer** it tries again after 5, 10, 20, 40 and then every 60 seconds, with up to a quarter
  more by chance so that not all come back at once, and never earlier than `Retry-After` says. In a tab that nobody
  sees it does not ask. It looks again when somebody comes back to it, and once an hour: a link does not stay
  good, and the clock of the device can be wrong. An answer that is not in our form, for example the `404` of an
  entry while a new version starts, says nothing about the link, so it is a reason to try again.
- **Without the script** it says what the link is for and what to do.
- **What it is allowed** is what the page of a demo is allowed ([ADR 0006](./0006-demo-in-the-browser.md)), without
  the connection for the picture: its own files and `build-gateway`, no frame around it, no referrer, nothing of the
  website's analytics. The preview names neither the app nor its maker, and no address: without the part behind
  the `#` it would be a link to nothing.
- **All else below `/install/`** is a `404` that says "This link is not whole", with the same policy: a piece of a link can stand in
  such an address. It is no `200`, because the commands that install the daemon hand
  `/install/mac` and its like to a shell.

The sentences about links that do not work are agreed with the app that installs. They stand in
`web/src/lib/install/words.ts`, and those for Android in `android-words.ts` beside it.

## Consequences

- An installation of ioGrid without a database or an object store answers `503 no_installs`.
- The tables are new, and the release before does not know them. While both run, its pods do not
  count the files for iPhones, so the store can go above its limit by at most those. The quota of the bucket
  holds.
- Who builds from a public repository without secrets may get a Mac that we do not trust, and
  then no link (`mac_not_trusted`). An uploaded source always goes to a trusted Mac.
- The website has one address. `www` redirects to the bare host at the edge, because the page could not read an
  answer there.
- An installation whose website has another address has to say it in `BUILD_GATEWAY_INSTALL_BASE_URL`: else its links
  lead elsewhere, and its page cannot read the answer.

**Status:** Accepted
