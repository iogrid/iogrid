# ADR 0031 — A finished app goes to TestFlight in the customer's own Apple account

Date: 2027-01-01. Builds on [ADR 0003](./0003-ios-build-delivery.md) (secrets and results of a build) and
[ADR 0016](./0016-a-team-and-leaving.md) (an account that goes for good).

## Context

A customer gets a signed app back from a build. To get it to testers they had to download it and upload it with Apple's own
programs, for which they need a Mac, or write the upload into the build and give their Apple key to it. Then the key is on the
computer of a stranger for as long as the build runs. Such a key opens a part of a company's Apple account, and it has no end date.

Apple's API takes an app without Xcode and without Transporter. READ on 1 January 2027 in Apple's documentation:

- ["Upload builds"](https://developer.apple.com/help/app-store-connect/manage-builds/upload-builds): "You can upload your app binary
  with the App Store Connect API." Required role: Account Holder, Admin, App Manager or Developer. So **Developer is the smallest**.
- [Build uploads](https://developer.apple.com/documentation/appstoreconnectapi/build-uploads): `POST /v1/buildUploads` for a version
  and a build number, `POST /v1/buildUploadFiles` with name and size, the parts to the addresses in its answer, `PATCH` with
  `uploaded: true`. Then `state` is `AWAITING_UPLOAD`, `PROCESSING`, `FAILED` with `errors[]`, or `COMPLETE`.
- [`buildBetaDetail`](https://developer.apple.com/documentation/appstoreconnectapi/buildbetadetail) says whether testers can have it.
  `COMPLETE` alone does not: Apple may still ask about encryption.

## Decision

### The way of the key and the way of the app

| | goes to | never to |
|---|---|---|
| the Apple key of the customer | our website or API, `gateway-bff`, `build-gateway`, there sealed into the database | a Mac, a log, an answer of ours, Apple (Apple gets only a pass that is signed with it) |
| the app | from our store through `build-gateway` straight to Apple | a Mac a second time |

**The certificate and the profile that sign the app still go to a trusted Mac, as before** (ADR 0003). This record changes nothing
there. An app has to be signed before Apple takes it, and that happens where Xcode is.

### The key

- **One for each workspace.** An owner or an admin gives it on the page of a build, or a program with an API key for builds.
  A new one takes the place of the old one.
- **Asked at Apple before it is kept.** `GET /v1/apps?limit=1` with it has to be answered well. So a wrong issuer or a revoked key
  shows at once and not after the first build. Whether the role is large enough shows at the first upload. *Pattern: compare and
  set.* A key that is deleted or replaced in the seconds of this question stays deleted or replaced, and the person who gave the
  other one reads it. If there was no key yet, there is nothing to delete, and the new one is kept.
- **Kept as this service keeps every secret:** AES-256-GCM with a key out of `BUILD_GATEWAY_SECRETS_KEY`, of its own for this use.
  Workspace and key ID are bound into it, so a row that somebody copies to another workspace does not open.
- **Never readable again.** An answer has the key ID, the kind and the date. In the program the key has a type that prints as
  `[an Apple key]`, also in JSON and in an error.
- **Kept until the customer takes it away,** unlike the secrets of a build, which go when it ends. Else every upload would ask for
  it. It goes when somebody deletes it, with the workspace, and with the account of the person who gave it. At the start and every
  hour the service looks for closed accounts that still have a key or an upload here, and erases them.
- The page says that `Developer` is enough, that a team key sees all apps of the account and an individual one only those of its
  user, and where a key is revoked at Apple.

### The upload

A row in `build_gateway_testflight` for each file of a build. *Pattern: a queue in the database with a lease and a fencing token;
at-least-once steps that Apple's own state makes effectively-once; consistency before availability.*

1. **Before anything is sent** the app is opened: identifier, version, build number, and whether it is signed for the store. What
   Apple would refuse for that is refused here, in a second.
2. **Whichever pod has the lease** takes the row further: app, reservation, parts, "uploaded". Each step is written down with the
   number of the lease, so a pod that has lost it changes nothing.
3. **After a cut** the next one asks Apple first how far it is. Parts of an unfinished file are sent again from the first that is
   missing. What Apple has whole is not sent again, and neither is a version and build number that Apple is checking or has.
4. **Then we ask Apple** every 15 seconds, later every minute and every five. *Not Apple's webhook: it needs a public address, a
   second secret of each customer and a role that may set it up, and polling is needed beside it anyway.*
5. **"Ready" is said only when Apple says it,** in `buildBetaDetail`. If Apple says no, its own words stand beside ours. If Apple
   shows no `buildBetaDetail` for five minutes after `COMPLETE`, it is a question to the person and not "ready": a question about
   encryption may be open there. [Apple's help](https://developer.apple.com/help/app-store-connect/reference/app-uploads/build-upload-statuses)
   calls `COMPLETE` "now ready for testing", and we do not rely on that. The person reads where to look and what to answer, the tool
   ends with 122, and we go on asking for 14 days.
6. **One no is not Apple's last word** about an upload that it has or may have: a 404 or a 401 while it checks can be gone a moment
   later. We ask again, and six in a row, over about five minutes, end it. A redirect, or a page without Apple's own list of
   errors, is no answer of Apple's at all.
7. **"Apple has the app" is said only when Apple has said so:** it has answered "uploaded" well, or calls the upload `PROCESSING` or
   `COMPLETE`. Before that the person reads that the upload has stopped, or that Apple may have the app.

Limits: 3 uploads of a workspace at once, 4 in one pod, 12 tries over about half an hour while Apple does not answer, 26 hours for
Apple's check, and one hour in which Apple may still wait for a file that we have called whole. After that the person reads what is
the matter, and sends again with one press.

### The film of the tests

Since `iogrid build --test` the film and the pictures are results of the build. Now a build has a page that shows them, to members of
the workspace only. The film is made beside the tests, in H.264, at the cost of the few seconds in which `simctl` closes the file.
**Nothing of that is measured on a Mac yet.** So there is no switch for it, but there is a cap: above 300 MB it does not come back
and the log says so. A result above 500 MB would make a failed build out of passed tests.

## What somebody could do

| Who has | can | cannot |
|---|---|---|
| a Mac that builds, also a trusted one | what it could before: change the app that it builds, and misuse the certificate that it gets | see the Apple key: no order, no message to a Mac and no file has it |
| an API key for builds, stolen | send finished builds of the workspace to TestFlight, delete the Apple key, put its own in place | read the Apple key. With an own key nothing of the customer's gets into another account: Apple refuses an app whose signature is not of that account |
| an API key that is only for AI or for programs | nothing here | see or change the key, or send |
| a member who is neither owner nor admin | see how an upload stands, and the ID of the key | give or delete the key, or send |
| another workspace | nothing: a build that is not theirs is "not found", as always | see that a key or an upload is there |
| the database or a backup of it | read key IDs, app identifiers, versions, Apple's reasons | open a key without `BUILD_GATEWAY_SECRETS_KEY`, or move one to another workspace |
| the database and `BUILD_GATEWAY_SECRETS_KEY`, or `build-gateway` itself | **use the keys.** Nothing holds against that but a small role, and that the customer can revoke the key at Apple | |
| the way between us and Apple | see that we speak to Apple | read or answer: TLS, a fixed host name, no proxy, no redirect is followed |
| a false answer of Apple's API | name addresses for the parts | get our pass there: the parts go with a client that has none, only to `https`, only to the public internet |
| the app file (the customer made it) | lie about its version | break out: sizes, names and depth are limited, nothing is unpacked to a disk, and Apple reads it for itself |

**What we do with a key is a list in the code:** look for apps, reserve an upload, send it, ask how it stands. Nothing deletes,
invites, reads testers, or gives a version to the App Store. A call that is not on the list is not made, and a test holds the list.

**Our own Apple account has nothing to do with it.** The service has no key of ours, and the workflows with ours are untouched.

## Consequences

- `build-gateway` speaks to `api.appstoreconnect.apple.com` and to the addresses that Apple names for the parts. Its rule for the
  network allows the public internet on 443 already.
- **Without `BUILD_GATEWAY_SECRETS_KEY` there is no TestFlight,** and the answer says so. After a change of it the kept keys do not
  open any more: uploads end with "give your key again", and nothing else breaks.
- Two new tables and nothing changed in others, so an older image runs on the same database. It does not know them when it closes an
  account; the round of every hour erases what it has left.
- Uploads that have ended are kept 90 days, for the page of the build.
- What stays open: a key that is deleted while a part is on its way is in memory until that part has ended, ten minutes at most. The
  key of a member who leaves a team stays, because the team works with it; the page shows it, and an owner deletes it.
- Between our note that the file is whole and Apple's answer to it lies a moment in which a cut leaves us not knowing. Then we ask
  Apple, and only send again what Apple does not have.
- **Apple's numbers are in no page that we found.** We take 90189 and a code with `DUPLICATE` as a used build number, 90186 and 90062
  as a closed version, and a code with `AGREEMENT` as a missing agreement. One that we do not know gives our general sentence. Apple's
  own text stands beside it in every case, so the person also sees it if we have one of them wrong.

### To try it with the real Apple, after the roll-out

1. In App Store Connect take an app that may get a test build, and make a team key with the role Developer.
2. `iogrid build apple-key --file AuthKey_<ID>.p8 --issuer <issuer ID>`, then `iogrid build apple-key`: only the ID comes back.
3. Order a build that exports with the method `app-store-connect`, with a new build number and `--testflight`. The exit code is 0 only
   when Apple says "ready". Compare with App Store Connect, TestFlight. If it is 122 with "does not show us whether your testers can
   have it", the role Developer may not read `buildBetaDetail`: note it, for then the page has to ask for another role.
4. `iogrid build testflight <build>` again: it says "ready" at once, and App Store Connect has no second build. Then order the same
   number again: "is in App Store Connect already". Note Apple's code if the sentence is another one.
5. `iogrid build --test <scheme>` on any project: open the page of the build, play the film in Safari and in Chrome, and note its size
   and what the last line of the tests and "returning tests.mp4" have between them. Then revoke the key at Apple and delete it here.

## Not chosen

- **The upload from the Mac that builds** (`xcrun altool`, `xcodebuild -exportArchive` with a key). It is easier and gives the key away.
- **The key as a secret of each order.** `iogrid build --secret` can do that today, and then the key is on a Mac. The guide says so.
- **Our own Apple account for everybody.** Apple allows one owner for an app, and it would make us answer for the apps of others.
- **A key in the store of secrets of the platform (OpenBao).** Each customer's key would be an entry that this service has to be able
  to write and read, with the same trust in this service. The other secrets of customers are sealed here too; both move together or not at all.

**Status:** Accepted
