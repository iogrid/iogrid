# Submit an iOS build

You give ioGrid a build command. A Mac runs it in a fresh VM, you see the log live
and get the finished app back. The VM is deleted afterwards. The contract behind
this page is [ADR 0003](../adr/0003-ios-build-delivery.md).

This is the only way in: the website's workloads form and
`POST /api/v1/customer/workloads` refuse iOS builds. Refs #868.

For Android the order is nearly the same: [Build an Android app, and install it from a link](./build-an-android-app.md).

| Your code | How | Which Macs |
|---|---|---|
| private | `iogrid build`, or the GitHub action below: they send your checkout | trusted Macs only |
| in a public repository | [one request](#a-public-repository-without-the-tool) with its address | any; trusted ones only if it has secrets |
| | or the same as for private code | trusted Macs only |

## The API key

You make it on the website, on the page [Builds and keys](https://iogrid.org/builds): choose "Order builds". It is
shown once. In a team its owner and the admins can make one, and the team's balance pays. ioGrid is open by invitation.

- It orders builds, reads them and stops them, all those of the workspace. It reads the balance that pays for them, and
  makes and ends the [links to install what was built](#get-the-app-onto-your-own-iphone). It opens nothing else: no phones, no
  [links to show an app](./show-an-app-in-the-browser.md), no programs, no AI, no VPN. Any other key made on the website gets
  `401 invalid_api_key` here, also the one that `iogrid login` stores.
- **A limit for a day.** Say when you make it how many GRID its builds may cost in 24 hours: what they have
  cost, together with the most that those can cost that are not done yet. A build that you got your GRID back for counts
  no more. Each key has its own limit; there is none for the whole workspace. An order above it is refused with
  `429 daily_limit_reached`, before anything is sent to a Mac. The limit of a key cannot be changed: make a new key.
- Give each repository its own key. When you end one, it orders nothing more within a minute. A build that
  runs then goes on to its end, and costs; one that still waits is refused, and costs nothing.

A key that you have from us for builds goes on as before.

Give the key to the tool in the environment variable `IOGRID_API_KEY`, and in GitHub
Actions as a secret. Never commit it.

## From your own machine

Install the tool (Linux and macOS), then build. `v0.1.6-cli` (`iogrid version`) does all that is
written here but two things, which need a newer one: [`--test`](#run-your-tests), and the errors at the
end. One from before it brings nothing back from a build that failed, cannot
[check who made the files](#check-who-made-the-files), and does not send an order again whose
answer was lost.

```bash
curl -fsSL https://iogrid.org/install-cli.sh | sh
export IOGRID_API_KEY=…
cd my-app
iogrid build \
  --command 'xcodebuild -scheme App -sdk iphonesimulator -derivedDataPath build build'
```

This packs the folder, sends it, shows the log and puts the results into
`iogrid-results/`. Lines of the log that begin with a time and `[iogrid]` say what the Mac
does; the others are from your command. The exit code is the one of your command; 124 means
that it ran out of time, 125 that ioGrid could not do its part, 130 that the build was
cancelled, 2 that nothing was built: a wrong option, a file that looks like a key, or an order
that ioGrid refused. And 123 says that the results are not signed as you
[asked for](#check-who-made-the-files), and 122 that the app did not get to
[TestFlight](./submit-ios-app-to-testflight.md). Your command can end with one of these numbers too
(`xargs` knows 123): the text of the tool says who it was.

- **No word about signing** is in this command: an app for the simulator needs no certificate,
  and with `CODE_SIGNING_ALLOWED=NO` it would start but could not use the keychain, so it would
  save no sign-in.
- **What is sent:** what Git would commit, so what `.gitignore` names stays with you.
  The limit is 300 MB, packed. Results that the tool has fetched before stay with you too:
  the folder it makes for them has a `.gitignore` of its own.
- **Files that look like a key** (`.p12`, `.p8`, `.keystore`, `.env.production`, SSH keys
  and others) stop the tool before anything is sent. So does a text with a token in it: one of
  GitHub, GitLab, Slack or AWS, a live key of Stripe, or an API key of ioGrid. So do
  provisioning profiles, which hold the numbers of iPhones, and what
  [`cmd/adhoc`](./sign-ad-hoc.md) reads and writes. The tool names the file and the kind of
  key, and never shows it. It does not look into binary files, and it does not know every kind.
  Two ways out:
  - It is a secret: name it in `.gitignore`, and if it is committed already also run
    `git rm --cached FILE` and commit that. `.gitignore` alone does nothing for a
    committed file. What the build needs from it goes into `--secret`.
    A token goes there too instead of into a text.
  - It is meant to be sent, such as an `.env.production` with public addresses:
    `--allow-key-file .env.production`, in the GitHub action `allow-key-files`.

  React Native's public `android/app/debug.keystore` does not stop the tool.
- **Which Xcode:** `--xcode 26.5`, in the GitHub action `xcode-version`. Without it you get
  one of those that `any_of` names in the list at
  <https://build.iogrid.org/v1/xcode-versions>: the first Mac that is free decides, and the
  build says in `xcode_version` which one it was. A build that names its version waits until a
  Mac has that one; the tool says so while it does.
- **What comes back** when your command ends with 0: without `--result` every `.ipa`,
  `.xcarchive` and simulator `.app` under `build/`. `--result 'out/**/*.ipa'` names
  others, for example an unsigned app for a device: `--result 'build/**/*-iphoneos/*.app'`.
  `--no-results` wants none. Folders come as `.zip`. We keep them for 3 days.
- **What comes back when it fails:** the log, and what `--result-on-failure PATTERN` names,
  also after the time limit: `--result-on-failure 'build/*.xcresult'` for the report of the
  tests with its pictures. These files lie in `iogrid-results-on-failure/` and never among
  the results. If one is missing, the tool says so in one line, and the exit code stays the one
  of your command. Your own logs and pictures come back as they are, so write no secret into them.
  For the iPhone nothing comes that you do not name; for Android the tool names [the reports
  of the tests](./build-an-android-app.md#1-build) for you.
  - **After the time limit** a file that your command was still writing is not complete, and a
    report that Xcode had not closed yet may not open. For a report of slow tests give them a
    limit of their own that ends before `--timeout`.
  - **Files of an earlier build** stay in that folder until you delete them or a file of the same
    name comes. The tool names them each time, so that you do not take an old picture for a new one.
- **Who failed, and on what:** the last line has the exit code and one word for who failed,
  such as `command` or `machine`. Before it stand the versions of Xcode, its iOS SDK and macOS
  and the simulators that the build had, and the errors that the log names, up to 50, with file and
  line. [The API](#when-a-build-has-failed) has all of it too.
- **Settings and secrets:** `--env NAME=value` and `--secret NAME`. A secret's value
  comes from your environment. It is encrypted at our side, given to the one Mac that
  runs the build, deleted when the build ends, and shown as `***` in the log.
- **Lost connection:** the tool goes on by itself, also when it does not know whether its order
  has arrived: it sends the order again, and that makes no second build. Ctrl-C cancels the build.
- **If the tool is gone** without a word, because its machine was switched off, a laptop was
  closed or somebody killed it, ioGrid cancels the build about 8 minutes after its last sign:
  nobody would fetch the result. It costs what a cancelled build costs. If only the connection
  is away, that counts the same; when it is back within 5 minutes, the build goes on. Two ways
  to let a build go on without the tool:
  - `iogrid build --detach …` ends as soon as the source is sent, and prints the id of the
    build. With [`--signed-by`](#check-who-made-the-files) a second line is the command that
    brings the results.
  - `iogrid build --attach BUILD_ID` shows a build again, from any machine, and brings its
    results. From then on the build needs no tool any more, and Ctrl-C only ends the tool.

`iogrid build --help` has all options.

## Run your tests

You need no command for it, only the name of the scheme:

```bash
iogrid build --test App
iogrid build --test App --device 'iPhone 17' --project-directory ios
```

The Mac starts a simulated iPhone, runs `xcodebuild test` on it and films it. Without
`--device` it is the newest iPhone that the Mac has; if it has none of the name that you give, the
build fails and the log says which there are. The exit code is the one of `xcodebuild`: 0 when all tests
pass. These come back, among the results or, when a test fails, in `iogrid-results-on-failure/`:

| File | |
|---|---|
| `tests.xcresult.zip` | the report. Unpacked, it opens in Xcode |
| `tests.mp4` | the film of the iPhone, from before `xcodebuild` begins until it ends. Above 300 MB it does not come back, and the log says so |
| `<test>-<name>.png` | the screenshots of the tests under the name that the test gave them, the first 48; the others are in the report |

The film and the screenshots also play and show on the page of the build: open "Builds" on the website and choose it. Only
members of your account see them there, as long as we keep the results.

- **For screenshots** the test has to keep them: an `XCTAttachment(screenshot:)` with the `lifetime` `.keepAlways`, or
  Xcode throws them away when the test passes.
- **The folder** has to have the project, the workspace or the `Package.swift` in it. If there is one workspace, that is
  used. Share the scheme (in Xcode: Manage Schemes, "Shared") and commit it, or the Mac may not know it.
- **The tests run one after another** on this one iPhone, or the film would not have them all.
- **If your project needs something first**, such as `npm ci` or `pod install`, write the whole command yourself with
  `--command`. The one that the tool sends is
  [`test-scheme.sh`](../../cmd/iogrid/test-scheme.sh), to copy from. `--command` and `--test` together are an error.
- **After the time limit** the film may not play, and the report may not open: see `--timeout`.
- `--result` and `--result-on-failure` name other files instead of these.

In the GitHub action `test-scheme` stands in place of `command`, and `test-device` names the iPhone. For Android see
[Test in a phone, with a film](./build-an-android-app.md#test-in-a-phone-with-a-film).

## Show the app in the browser

An app for the simulator can be tried by others in a browser, without an iPhone: ask for a link
to the finished build ([how](./show-an-app-in-the-browser.md)).

## From GitHub Actions

The job needs no Mac runner:

```yaml
jobs:
  ios:
    runs-on: ubuntu-latest
    timeout-minutes: 180
    steps:
      - uses: actions/checkout@v4
      - uses: iogrid/iogrid/.github/actions/ios-build@<commit>
        with:
          api-key: ${{ secrets.IOGRID_API_KEY }}
          command: |
            npm ci
            npx expo prebuild --platform ios
            (cd ios && pod install)
            xcodebuild -workspace ios/App.xcworkspace -scheme App \
              -archivePath build/App.xcarchive archive CODE_SIGNING_ALLOWED=NO
          results: build/App.xcarchive
          results-on-failure: |
            build/*.xcresult
          env: |
            API_BASE=https://api.example.com
          secrets: |
            NPM_TOKEN=${{ secrets.NPM_TOKEN }}
          # Only if the project has such a file in Git:
          allow-key-files: |
            .env.production
          max-wait: 60m
      - uses: actions/upload-artifact@v4
        with:
          name: app
          path: iogrid-results/
      - if: failure()
        uses: actions/upload-artifact@v4
        with:
          name: failed-build
          path: iogrid-results-on-failure/
          if-no-files-found: ignore
```

Name the action by a commit, as any action that sees your secrets. It fetches the
released `iogrid` tool in the version and with the checksum that are written in its file
[`tool`](../../.github/actions/ios-build/tool). `results-on-failure` and `signed-by` need a
commit in which that file names `v0.1.6-cli` or newer: an older tool brings no files of a failed
build and does not say so, and with `signed-by` it builds nothing. `test-scheme` needs one with a newer
version than that, or it builds nothing.
All inputs are in
[`action.yml`](../../.github/actions/ios-build/action.yml). Cancelling the job
cancels the build. If GitHub ends the job without telling the tool, ioGrid does it about 8
minutes later.

**What your build prints is only text for GitHub.** The tool puts it between
`::stop-commands::<word>` and `::<word>::`, with a random word that the build does not get, so
a package in the build cannot set variables or outputs of the job.

**The API key and the secrets** are not in the environment of the other programs that the
action and the tool start, such as curl and Git. On Linux the running tool is also closed to
other programs of the same user; root can still read them. On macOS any program of the same
user can see what the tool was started with.

Each line of `secrets` is one secret, so a value has to be on one line. Store a file, or a
text of several lines, as base64 without line breaks: `base64 -w0 FILE` on Linux,
`base64 < FILE | tr -d '\n'` on any system.

## Check who made the files

The Mac signs what it returns: name, size and SHA-256 of each file, the number of the
build, the commit or the SHA-256 of your upload, your command and settings, the image,
start and end. No server of ours has the key. With the public key of the Mac you need not
believe us that a file is what that Mac has built.

This is not the signature **in** an app, which a phone asks for and which you make: see
[Signing](#signing), and for Android [Sign](./build-an-android-app.md#2-sign). An app that you
have signed is another file than the one that the Mac has built. So check first, then sign, and
keep what you sign in another folder.

```bash
iogrid build --signed-by mac.pub --command '…'         # build, and take only what is signed
iogrid build verify --signed-by mac.pub                # check the files in iogrid-results/ again
iogrid build verify --signed-by mac.pub --failed       # those in iogrid-results-on-failure/
iogrid build verify --signed-by mac.pub --commit SHA --repo https://github.com/example/app.git DIR
```

`mac.pub` is the public key, as a file or as the text itself. Repeat `--signed-by` if you
trust several Macs. A tool that is too old for this says `flag provided but not defined`
and builds nothing. In the GitHub action the input is `signed-by`. Write the key into the
workflow, not into a variable: one that is missing is empty, and an empty input checks
nothing.

The tool compares the platform, the archive that it sent, the command, the settings, the names of the
secrets, the patterns of the results, the version of Xcode in the image and the time limit
if you named them, and the list of files. If anything is not as signed, or nobody has signed, it says in one
sentence what is wrong, stores no file that is not signed and ends with exit code **123**.

**Files of a failed build**, which you get with `--result-on-failure`, are signed too, as files
of a failed build and with the exit code of your command. So nobody can show you the
pictures of another build. The tool compares them like results. If something is wrong, it says so
and fetches none of them, but it ends with the exit code of your command and not with 123.
`verify` takes them only with `--failed`, because they are no results. If you only run tests, name
a result as well that comes when all goes well, for example a log: with `--signed-by` a build that
succeeds and returns nothing ends with 123.

The folder of the results may then hold nothing but results, and the one beside it nothing but
the files of a failed build: an old file among the new ones would look like one of them. The tool
looks before it orders, and names what has to go. What the last build returned may stay if nobody
has changed it. The tool takes it away when the new files are there, also a file that has another
name now. If you change a file there while the build runs, or add one, it stays: the tool names
it, and the command that fetches the files once it is elsewhere. Builds
that run at the same time need a folder each (`--out`).

**Later, or on another computer.** With every such order the tool sends a random value that
the Mac signs with the rest. So nobody can answer it with an older build of the same
folder, whose signature is right as well. The value also has a checksum of the order in it:
the source, the command, the settings, the names of the secrets, the patterns, the platform if
it is Android, and Xcode and the time limit if you named them. So when you come back for the results, that value is all
the tool needs to see whether they are what you ordered. It prints the command when it ends
before the build does:

```bash
iogrid build --attach BUILD_ID --signed-by mac.pub --nonce VALUE
```

In a script, order with `--detach` and keep what the tool prints: the first line is the id of
the build, and the second one the whole command, with the key, the value and `--out` in it:

```bash
iogrid build --detach --signed-by mac.pub --command '…' > ../order
# later, also in another job:
[ -s ../order ] || exit 1
sed -n 2p ../order | sh
```

`iogrid build verify --nonce VALUE` compares the order in the same way. For a build that was
ordered without the tool, or when the value is lost, nobody can compare the order for you.
`--attach` wants to hear that and ends with exit code 2 if you do not say it: `--nonce none`.
Then it checks the key, the number of the build and the files, and `verify` without `--nonce`
the key, the files and what you ask it for (`verify --help`). They show the rest, and all of
it: source, command, settings, names of the secrets, patterns, image and times. Their last
words are what they did **not** compare. The exit code is 0 then as well, so look at it. A
`nonce` of your own, from an order over the API, is compared by `verify --nonce`.

What the Mac has signed lies beside the files as `iogrid-build.intoto.jsonl`; `verify`
needs it. It has your command and your settings (`--env`), and of secrets the names.
Whoever gets it from you reads them.

**Without our tool.** The format is a standard one, so
[cosign](https://github.com/sigstore/cosign) can check it too, one file at a time. We have
tried 2.6.1, and 3.0.2 with `--new-bundle-format=false` in addition:

```bash
cosign verify-blob-attestation --key mac.pub --type slsaprovenance1 --insecure-ignore-tlog \
  --signature iogrid-results/iogrid-build.intoto.jsonl iogrid-results/App.ipa
```

That says that the key of this Mac has signed this file, and nothing about the build, the
source or missing files, nor whether the build has failed: the files of a failed build pass
as well. So read then what kind of statement it is:

```bash
jq -r .payload iogrid-results/iogrid-build.intoto.jsonl | base64 -d |
  jq '.predicate.buildDefinition.buildType, .predicate.runDetails.metadata'
```

The first line ends with `#ios-build-v1` for results. With `#ios-build-that-failed-v1` these are
files of a failed build, and `iogrid_exit_code` says how it ended. For Android the two are
`#android-build-v1` and `#android-build-that-failed-v1`. A script must accept only the one for
results of its own platform. The order, the source and the list of files are in the same statement.
`--insecure-ignore-tlog` is there because no public log knows about your builds.

**Where the key comes from.** Not from us: a server that can swap a file can swap a key as
well. The owner of the Mac runs `iogridd signing-key` there. That prints the key and its
fingerprint, `SHA256:…`, and when it was made. He gives you the key on a way that you trust to be his, and best
the fingerprint on a second one, for example by telephone. For a Mac of your own do it
yourself.

**A new key.** A Mac gets one after `iogridd uninstall`, when it moves to another account,
or when its disk was erased, and when its owner makes one. An update changes nothing. The
owner tells you on the same way as the first time, before he builds with it. Until then
builds end with 123, and the tool names the key that signed: that is not an announcement.
The build is not lost. The tool prints the command that fetches its results; use it with the
new key once the owner has confirmed that. Nobody can tell you before the build, because our
service does not know the keys of the Macs.
Add the new key and drop the old one for new builds. For files that it signed, the old key
stays good, so keep it for `verify`.

**A Mac is lost, or somebody else had access to it.** That includes its disk and its
backups: the key is in them. It could now sign anything, with any date: the times come from
the clock of the Mac. Take the key out of your list at once. Files that you had checked
before the day on which the others had the key, and that lay with you since, stay as good as
they were. Build everything else again, and everything if nobody knows that day.

**What it does not prove.** The owner of the Mac can still see and change what happens
there. The signature says which Mac's key has made the statement, not that the Mac is
honest. The program that signs comes from our releases, so it protects you from a server
that swaps files, and not from a program that was changed. The key lies on the Mac in the
account in which the VMs run: whoever breaks out of a VM can read it and sign as that Mac. It has the names of your
secrets and not their values, so it does not show if other values reached the Mac. It says
nothing about packages that your command fetches, or about what the app does.

**No statement.** A build has none (`statement_note` says so) if the program on the Mac is
older than this, if it was built without a VM, or if the Mac could not deliver it. The Mac
tries that for two minutes at most, from when the VM is gone. They count as time of the
build, but never beyond `timeout_secs`. Without `--signed-by` a missing
statement changes nothing.

## Signing

**The normal way: sign on your side.** Build with `CODE_SIGNING_ALLOWED=NO`, get the
unsigned archive back, and sign it where your key already is. Your key never leaves
you. That step needs `codesign`, so a Mac of yours or a short job on a Mac runner.
For a signature for your own iPhones, without TestFlight, [Prepare an app for an ad hoc
signature](./sign-ad-hoc.md) makes the profiles and packs the app.

**On a trusted Mac.** Pass the certificate and the profile as secrets with these
names. The Mac puts them into a keychain inside the VM, which is deleted with it:

```bash
export IOS_CERTIFICATE_P12="$(base64 < dist.p12 | tr -d '\n')"
export IOS_PROVISIONING_PROFILE="$(base64 < app.mobileprovision | tr -d '\n')"
export IOS_CERTIFICATE_PASSWORD=…
iogrid build --command '…' \
  --secret IOS_CERTIFICATE_P12 --secret IOS_CERTIFICATE_PASSWORD --secret IOS_PROVISIONING_PROFILE
```

In GitHub Actions store the same one-line texts as secrets of the repository, and pass
each as `NAME=${{ secrets.NAME }}` in `secrets`.

**On the iPhone itself.** For your own iPhone you need no computer and no certificate: see the
next section.

**Never put your key for App Store Connect (`AuthKey_….p8`) into a build,** neither as a file nor as a secret. A build does not
need it: ioGrid [sends the signed app to TestFlight](./submit-ios-app-to-testflight.md) from its own service, and the key
reaches no Mac.

### What the owner of a Mac could see

The VM runs on a machine that somebody else controls. While your build runs, a
determined owner of that Mac could copy the VM's disk or memory, and with it your
code and your secrets, a signing key included. No technique prevents that on a Mac
today. "Trusted" means that ioGrid runs the Mac itself or has an agreement with its
owner. If that is not enough for your code, do not send it; if it is not enough for
your signing key, sign on your side.

Public repositories without secrets also go to Macs that are not marked as trusted.
Their owners could change what the build returns: do not ship such a result.

## Get the app onto your own iPhone

Not usable yet: the helper on the iPhone, which installs the app, is still being built (#866).
What the API does already:

```bash
curl -sS -X POST -H "Authorization: Bearer $IOGRID_API_KEY" \
  "https://build.iogrid.org/v1/builds/$BUILD_ID/install-links"
```

The answer has a `link`. Whoever opens it on an iPhone can install the app there, so send it to
nobody else. It works once and for 24 hours. In a browser it shows what it brings and until when it is
good; to look at it does not use it up. The helper on the iPhone signs the app there, with
the Apple account of the person; we never see that account.

- **The build** has to have ended with `succeeded` on a trusted Mac: send your code with
  `iogrid build` or use a secret. Build for a device, without a signature:
  `xcodebuild … archive CODE_SIGNING_ALLOWED=NO`, and return the `.xcarchive`.
- **`202`** means that the file is still being made. Send the same request again after the
  seconds in `Retry-After`.
- **Several apps in one build:** name the result, `--data '{"file": "App.xcarchive.zip"}'`.
- **`rights`** has what your app was built for, if you return its `.entitlements` file too. Name it
  `<bundle identifier>.entitlements`, for example `org.example.app.entitlements`, and do so for
  every widget or other extension: `"known": true` needs all of them, up to 500 rights in all. An
  app starts without a right that has `"free_account": false`, but what needs it does not work
  with a free Apple account. App Groups and shared keychain groups are allowed by Apple with every account, but the
  helper does not give them to an app yet.
- **After the 3 days** in which we keep results the link still works, and you can make new ones
  as long as the app is installed or a link to it can be used.
- **A new version** of the same app replaces the one before it: old links that nobody has used end,
  and the iPhone keeps the old version until it installs the new one. Only what is larger than
  before counts for your room.

You can take everything back:

```bash
LINKS="https://build.iogrid.org/v1/builds/$BUILD_ID/install-links"
curl -sS -H "Authorization: Bearer $IOGRID_API_KEY" "$LINKS"                     # what became of each link
curl -sS -X DELETE -H "Authorization: Bearer $IOGRID_API_KEY" "$LINKS/$LINK_ID"  # one link, or the installation from it
curl -sS -X DELETE -H "Authorization: Bearer $IOGRID_API_KEY" "$LINKS"           # all from this build, with the file
curl -sS -X DELETE -H "Authorization: Bearer $IOGRID_API_KEY" "$LINKS?file=App.xcarchive.zip"  # only what was made of this result
```

`204` means that it is done. With `400` nothing was taken back, for example because the build has no result of that name.
If you take an app back while its file is still being made, the next one may be `503 busy` for some seconds.
An app that is on an iPhone already stays there and runs until its signature ends. It is not renewed any more.

`422` with a word that begins with `package_` says why the app cannot be installed on an iPhone.
All words and the whole contract are in [ADR 0005](../adr/0005-install-links.md).

## While it waits

A Mac runs one iPhone build at a time, or two if it is large enough and its owner wants
that; the others wait in order of arrival. The tool
says what a build waits for and its place in the queue, in which only those count that a
Mac for your build could run too. The API has the same in
`waiting_reason` and `queue_position`. When no Mac that is connected can run it, there is no
place: `none_can` is `true`, and `could_run` says what kind of computer could, as "a Mac with
macOS 26 or newer", if one was here in the last 30 days. The order stays, costs nothing and
begins by itself when such a Mac connects. After 24 hours without a Mac a build ends as
`rejected`; `--max-wait` sets an earlier end, with `--attach` only for the tool. If ioGrid
does not answer at that time whether a Mac has begun, the tool ends too, and the build is
cancelled like any other whose tool is gone, unless you attach to it. If a Mac disappears with
a running build, another one starts it anew, once. If a Mac cannot even begin it, the build
simply waits on.

## What it costs

A started minute costs 0.5 GRID, from a balance that you fill in advance. An owner or admin of
the workspace buys GRID through Ping on the page **Wallet**. It is a token on a test network,
without value.

You pay for the time from `started_at` to `finished_at`: fetching the source, your command
and returning the results, or the files that you want when it fails. Every minute that began
counts, at least one, and never more than `timeout_secs`. A build that you cancel costs what
it has run until then, and so does one that ioGrid cancels because its customer is gone.

Waiting costs nothing. Neither does a build that never began, nor the time on a Mac that
disappeared, nor a build that failed because our store was full or did not answer
(`results_note` says so then). A build that failed because *your* room was used up is charged:
its minutes were used. See [Limits](#limits). The exit code changes nothing about the price, not even -1, with which a Mac
says that it could not do its part (125 from the tool): a build command can bring that about
too. If it was our fault, tell us, and we give the charge back.

## Limits

| | At most |
|---|---|
| an order, as JSON | 1 MB, with 256 KB of values in `env_vars` and `secrets` |
| source, packed | 300 MB |
| one result | 500 MB |
| all results of a build, and its files after a failure | 1000 MB, 50 files |
| what we keep for you, sources and results together | 2500 MB |
| time that we keep results and logs | 3 days after the end |
| the files for your iPhones, together | 1000 MB; they do not count above. 100 MB you have for sure, more only while our store has room (`507 store_full`). Of each app only the largest version counts |
| links for iPhones that you make in 24 hours | 100 |
| your builds that wait or run | 20 |
| your connections that follow a log or wait for a build | 20 |
| builds in one list | 100 |

Above a limit of size the API answers `413` with `too_large` or `too_much_stored`: return less,
or wait until older results are deleted, or withdraw an app that no iPhone needs any more. Above a number it answers `429` with `Retry-After`.

**Look at the room before you order many builds.** A build that returns something is taken only
while there is room for one result of 500 MB, but that room is not kept for it: when others of
your builds fill it first, this one fails at its end and is charged. The answer to an order has
`room_left_bytes`, what we can still keep for you. It has a `warning` too when that may not be
enough for the largest results of this build and of your others that have not ended. The tool
prints the warning, or else the room. Room comes back 3 days after the end of a build.

`507` is not about you: our store is full (`store_full`) or does not answer
(`store_unavailable`). Submit the build again later; one that ends because of it costs nothing.

If your own limits do not fit your app, tell us.

## The API

Base address `https://build.iogrid.org`, with `Authorization: Bearer <API key>`.

| Request | What it does |
|---|---|
| `GET /v1/xcode-versions` | the Xcode versions, newest first, and the default |
| `POST /v1/builds` | submits a build: `202` with `build_id`, `status`, `room_left_bytes`, a `warning` if that may be too little, and `source_url` if it waits for your source. With `Idempotency-Key` it can be sent again, see below |
| `PUT /v1/builds/{id}/source` | takes the source as one `tar.gz`, with `X-Iogrid-Sha256`; at most three at a time for one workspace, otherwise `503` with `Retry-After` |
| `GET /v1/builds/{id}` | status, place in the queue, results, and the [errors](#when-a-build-has-failed) of a build that failed. `?wait=60` answers when the status changes, at the latest after that many seconds (1 to 60) |
| `GET /v1/builds/{id}/logs` | the log as Server-Sent Events, live or afterwards; `Last-Event-ID` goes on behind a line, `event: end` ends it |
| `GET /v1/builds/{id}/logs?format=text&tail=300` | the last lines of the log as plain text, at once: 1 to 2000, 300 if you name no number. Fewer when they are more than 4 MB |
| `GET /v1/builds/{id}/artifacts/{name}` | a result: the file itself, with its size in `Content-Length` and its SHA-256 in `X-Iogrid-Sha256`; `Range` works |
| `GET /v1/builds/{id}/artifacts-on-failure/{name}` | the same for a file of a failed build |
| `POST /v1/builds/{id}/install-links` | a link that [installs the app on your iPhone](#get-the-app-onto-your-own-iphone), or [on an Android phone](./build-an-android-app.md#3-get-the-link) |
| `POST /v1/builds/{id}/testflight`, `GET /v1/builds/{id}/testflight` | [sends the app to TestFlight](./submit-ios-app-to-testflight.md) in your own Apple account, and says how that stands |
| `PUT`, `GET`, `DELETE /v1/apple-key` | the key for that: gives it, says which one is there, deletes it |
| `PUT /v1/builds/{id}/signed/{name}` | takes back [an app for Android that you have signed](./build-an-android-app.md#3-get-the-link) |
| `GET /v1/builds/{id}/install-links` | what became of the links |
| `DELETE /v1/builds/{id}/install-links/{link}`, `DELETE /v1/builds/{id}/install-links` | takes back one link, or all of the build with the file (`?file=<name>`: of one result) |
| `DELETE /v1/builds/{id}` | cancels it; the status follows within half a minute. What has run so far is charged |
| `DELETE /v1/builds/{id}/lease` | the build goes on although nobody asks for it, see `lease_secs` |
| `GET /v1/builds` | your latest builds, without their `env_vars` (`?status=`, `?limit=`, at most 100) |
| `GET /v1/builds/credit` | [what is left](#what-a-build-costs) of your credit |
| `POST /v1/builds/{id}/demo-links` | makes a [link with which others try the app in a browser](./show-an-app-in-the-browser.md); `GET` lists them, `DELETE …/{link}` ends one |
| `GET /v1/demos`, `DELETE /v1/demos/{id}` | the phones of your [links](./show-an-app-in-the-browser.md) that run now, and the end of one. Phones without a link: [`iogrid phone`](./test-with-an-agent.md) |

Fields of `POST /v1/builds`:

| Field | |
|---|---|
| `build_command` | needed; run with bash in the project folder, at most 8192 characters |
| `platform` | `ios` (default) or [`android`](./build-an-android-app.md) |
| `source` | `git` (default) or `upload` |
| `git_url`, `git_ref` | with `git`: a public `https://` address without a login, and a branch, tag or commit |
| `xcode_version` | one of the list; without it one of `any_of` there: the one that the Mac has. The answer says which |
| `env_vars`, `secrets` | maps. Names may not begin with `IOGRID_`, and those in `env_vars` not with `DEMO_`; a secret has at least 4 characters, and there are at most 100. `secrets` never appears in an answer |
| `artifact_paths` | patterns of the results: `*` matches in one folder, `**` any number of folders; at most 50 patterns with 16 `*` each. `[]`: none. Left out: the three under `build/` |
| `artifact_paths_on_failure` | patterns of the same kind for the case that the command ends with something else than 0 or the time is over, for example `["build/*.xcresult", "logs/**"]`. Left out: none, for Android too; the reports of its tests are `["**/build/reports/**", "**/build/test-results/**/*.xml"]` |
| `timeout_secs` | limit for the build from `running` to its end: source, command and results together. 60 to 7200, default 3600 |
| `lease_secs` | you promise to ask for the build at least this often, 10 to 3600, and ioGrid cancels it when you do not, one and a half times that long after your last request. `GET /v1/builds/{id}` counts, and opening the log does; a log that stays open does not. The time before the source is there does not count. Left out: nobody has to ask. The tool sends 300 |
| `nonce` | a random value of yours, 16 to 128 letters, digits, `-` or `_`. The Mac [signs it](#check-who-made-the-files) with the rest. The tool sends one with `--signed-by` |
| `signing_team_id` | reaches the build as `IOGRID_SIGNING_TEAM_ID` |
| `webhook_url`, `webhook_secret` | signed calls when the status changes (plans pro and enterprise) |

**Send an order again without a second build.** Give each order a header `Idempotency-Key`
with a value of your own, for example a random one: 1 to 255 visible ASCII characters. If the
answer does not come, send the same order with the same key. For 24 hours it gives the build
of the first one. Another order with that key is refused with `422 idempotency_key_reused`.

**A refused order** has `error`, a code that does not change (`validation_failed`,
`invalid_body`, `plan_required`, `too_many_builds` and so on), `message` for a person, and
`field`, the name of the field or header that is wrong, if it is one.

#### What a build costs

A workspace pays from a balance in GRID that is filled beforehand: 0.5 GRID for each started minute from `running` to the end. An
order sets aside what its `timeout_secs` can cost at most, 30 GRID for the default of an hour, and what the build does not use
comes back when it ends. A build that never ran costs nothing, and neither does one on a Mac of your own.

| Answer to an order | What it means |
|---|---|
| `402 insufficient_credit` | the credit does not pay for it, `needed` and `available` say by how much. Add credit, or order with a smaller `timeout_secs` |
| `429 try_again_later` | it fits when builds of yours have ended. `Retry-After` says when to ask again |
| `429 daily_limit_reached` | the key has [a limit for a day](#the-api-key), and this build could cost more than what is left of it, or its builds have run for 20 hours in the last 24. What was spent is free again 24 hours after that build has ended; a smaller `timeout_secs` needs less |
| `403 account_frozen` | an operator has stopped your balance: write to us |
| `503 billing_unavailable` | nobody could say whether there is credit. Send the order again with the same `Idempotency-Key` after `Retry-After` |

`credit` in a build has `price_per_minute`, `reserved`, `reserved_minutes`, `charged`, `charged_minutes`, and `open` as long as it is
not settled. A phone also has `earned_minutes` while it runs: the minutes that are already sure for the owner of the Mac. `refunded_amount` is
what was given back later. `GET /v1/builds/credit` has `balance`: your credit, less each minute that your builds and phones have begun, so it goes down
while they run. `available` is what a new order can use, `reserved` what is set aside, `used` what of that is used already. `runs` says it one by
one: `build_id`, `phone` (left out for a build), `since`, `minutes` and `amount`, which together are `used`. It is not there when nothing runs, and for a
moment when one of them has just been charged. `minutes` says how long the credit lasts for phones of "My phones", which get cheaper after
the first 20 minutes of their day: `open` for all of them that are open now, together (left out when none is), and `phone` for a new one
beside them. Neither goes over 129600, which is 90 days. All amounts are texts with whole numbers of 0.000000001 GRID: `"500000000"` is
0.5 GRID.

**Wait for the end without a connection that stays open:** ask `GET /v1/builds/{id}?wait=60` again and again until `status` is
one of the last five below. Such a question counts for `lease_secs` as long as it waits.

The status goes `awaiting_credit` (for a moment), `awaiting_source` (only with `upload`), `queued`, `dispatched`,
`running`, and then to one of `succeeded`, `failed`, `timed_out`, `cancelled`,
`rejected`. `status_note` says why.

Each entry of `artifacts` has `name`, `size_bytes`, `sha256` and `uploaded_at`, and says where
the file was made: `build_id`, `attempt_id` and `provider_id`, the Mac. An `.ipa` or `.zip`
that nobody should unpack is not returned. The build ends as `failed`, and `status_note` has
one of these reasons: `package_not_an_app` (no readable archive), `package_unsafe_path` (a path
or a link that leads out, or any link in an app for iOS), `package_ambiguous` (two files of one
name, or a list of files that does not fit the files) or `package_too_large` (more than 100,000
files, or 4 GiB unpacked).

`statement` is what the Mac has signed about the files, a DSSE envelope ([its
content](../adr/0003-ios-build-delivery.md#ios-build-v1); for files of a failed build it has [a
type of its own](../adr/0003-ios-build-delivery.md#ios-build-that-failed-v1)). `statement_note` is there
instead when files came back and nobody has signed them. `iogrid build verify --statement
FILE` reads this whole answer too.

### When a build has failed

`failure` says in one word who has failed, so who has to do something:

| `failure` | What happened | What helps |
|---|---|---|
| `command` | your command ended with something else than 0; `exit_code` has it | the log, and the files below |
| `time_limit` | `timeout_secs` were over | a longer limit or a shorter build |
| `source` | the source did not come, could not be cloned, or is no `tar.gz` | look at the address and the branch, or send it again |
| `machine` | the Mac, its virtual machine or ioGrid | the same order again, with a new `Idempotency-Key` if you gave it one |
| `results` | the command went well, but its results could not be returned | `status_note` says why |
| `refused` | the order cannot be carried out as it is | `status_note` says why |
| `cancelled` | you have cancelled it, or its lease was over | |

Without a word nobody knows it: the program on that Mac is older than this field.

**The errors.** `errors` are the lines of the log that name one, the first 50, each once, with `text` and, where the line
says it, `file` and `line`:

```json
"errors": [
  {"text": "error: cannot find 'total' in scope", "file": "/Users/admin/work/App/Cart.swift", "line": 12},
  {"text": "** BUILD FAILED **"}
]
```

A build has them from its end on, when `status` is `failed` or `timed_out`, and as long as its log is kept. They come from the
output of compilers, Xcode, XCTest and Swift Testing. When your command fails with other words there are none, and the end of
the log says it. `GET /v1/builds` leaves them out.

**Files of a failed build.** What `artifact_paths_on_failure` names is listed in
`artifacts_on_failure`, with the same fields as a result, and we keep it as long. It never
stands in `artifacts`: nobody should install the app of a build that has failed. The Mac [signs
these files](#check-who-made-the-files) as those of a failed build. If one of them is missing or
cannot be delivered, that is a line in the log, and status and exit code stay as they are. With
`time_limit` a file that your command was still writing is not complete. Nothing comes back of a
build that was cancelled or whose Mac is gone; `results_note` says so.

They are what your command has written, names and contents, and we do not read them. Your own
logs and pictures come back as they are, so write no secret into them. The log of the build shows
`***` for a secret, these files do not. Think of that before you put them where others can read
them, for example as an artifact of a public repository.

**What it ran on.** `measured` has what the Mac has found just before your command began, also
for a build that went well: `commit` (what `git_ref` was then) or `source_sha256`, `xcode`,
`xcode_build`, `ios_sdk`, `macos`, `macos_build`, `image`, and `simulators` with the `name` and
`os` of each device that `-destination` can name. A build for Android has only the first two and
`image`.

## A public repository without the tool

```bash
curl -sS https://build.iogrid.org/v1/builds \
  -H "Authorization: Bearer $IOGRID_API_KEY" -H 'Content-Type: application/json' \
  --data '{
    "git_url": "https://github.com/example/app.git", "git_ref": "main",
    "build_command": "xcodebuild -scheme App -sdk iphonesimulator -derivedDataPath build build",
    "artifact_paths": ["build/**/*-iphonesimulator/*.app"]
  }'

curl -sS -H "Authorization: Bearer $IOGRID_API_KEY" -O \
  "https://build.iogrid.org/v1/builds/$BUILD_ID/artifacts/App.app.zip"
```

`scripts/submit-ios-build.sh` does both and shows the log in between.

## Building ioGrid's own app

`mobile/ios` needs one step that `xcodebuild` does not do by itself: its VPN
extension links against `libwg-go.a`, a Go library built by a separate Makefile.
Leave it out and the link fails with `ld: library 'wg-go' not found` (#839). The
public images have Node, CocoaPods and the `xcodeproj` gem, but no Go, so the build installs it.

```bash
./scripts/submit-ios-build.sh --ref main --artifact iogrid.app.zip \
  --result 'mobile/ios/build/**/*-iphonesimulator/*.app' --cmd '
  brew install go &&
  cd mobile/ios &&
  npm install --legacy-peer-deps &&
  npx expo prebuild --platform ios --no-install --clean &&
  ruby scripts/add-network-extension-target.rb &&
  (cd ios && pod install) &&
  make -C vendor/wireguard-apple-swift6/Sources/WireGuardKitGo \
    PLATFORM_NAME=iphonesimulator ARCHS=arm64 \
    CONFIGURATION_BUILD_DIR="$PWD/build/Build/Products/Release-iphonesimulator" \
    CONFIGURATION_TEMP_DIR="$PWD/build/wg-go-tmp" &&
  xcodebuild build -workspace ios/iogrid.xcworkspace -scheme iogrid \
    -configuration Release -sdk iphonesimulator \
    -destination "generic/platform=iOS Simulator" \
    -derivedDataPath build ARCHS=arm64 CODE_SIGN_IDENTITY=-'
```

`make` puts the library into the directory `xcodebuild` links from, so
`CONFIGURATION_BUILD_DIR` and `-derivedDataPath` must stay in step.

This is a build for the simulator. The project names a certificate that no Mac of the grid has;
`CODE_SIGN_IDENTITY=-` signs without one. Signed TestFlight builds of this app come from
the `mobile-ios-ci` workflow: the team's shared signing key signs every app of the
team, so it is not given to a Mac of the grid (#839).
