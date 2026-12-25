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

iOS builds cannot be ordered yet. Only our own projects have a key for them: the operator
adds it to the settings of build-gateway. A key made on the website, also the one that
`iogrid login` stores, does not work here and gets `401 invalid_api_key` (#868).

Give the key to the tool in the environment variable `IOGRID_API_KEY`, and in GitHub
Actions as a secret. Never commit it.

## From your own machine

Install the tool (Linux and macOS), then build. It has to be `v0.1.4-cli` or newer
(`iogrid version`); an older one does not do all that is written here.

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
cancelled, and 2 that nothing was built: a wrong option, a file that looks like a key, or an
order that ioGrid refused.

- **No word about signing** is in this command: an app for the simulator needs no certificate,
  and with `CODE_SIGNING_ALLOWED=NO` it would start but could not use the keychain, so it would
  save no sign-in.
- **What is sent:** what Git would commit, so what `.gitignore` names stays with you.
  The limit is 300 MB, packed. Results that the tool has fetched before stay with you too:
  the folder it makes for them has a `.gitignore` of its own.
- **Files that look like a key** (`.p12`, `.p8`, `.keystore`, `.env.production`, SSH keys
  and others) stop the tool before anything is sent. So does a text with a token in it: one of
  GitHub, GitLab, Slack or AWS, a live key of Stripe, or an API key of ioGrid. In tools after
  `v0.1.4-cli` so do provisioning profiles, which hold the numbers of iPhones, and what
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
  the version that `resolves_to` names in the list at
  <https://build.iogrid.org/v1/xcode-versions>. A build waits until a Mac has its version;
  the tool says so while it does.
- **What comes back** when your command ends with 0: without `--result` every `.ipa`,
  `.xcarchive` and simulator `.app` under `build/`. `--result 'out/**/*.ipa'` names
  others, for example an unsigned app for a device: `--result 'build/**/*-iphoneos/*.app'`.
  `--no-results` wants none. Folders come as `.zip`. We keep them for 3 days.
- **Settings and secrets:** `--env NAME=value` and `--secret NAME`. A secret's value
  comes from your environment. It is encrypted at our side, given to the one Mac that
  runs the build, deleted when the build ends, and shown as `***` in the log.
- **Lost connection:** the tool goes on by itself. Ctrl-C cancels the build.
- **If the tool is gone** without a word, because its machine was switched off, a laptop was
  closed or somebody killed it, ioGrid cancels the build about 8 minutes after its last sign:
  nobody would fetch the result. It costs what a cancelled build costs. If only the connection
  is away, that counts the same; when it is back within 5 minutes, the build goes on. Two ways
  to let a build go on without the tool:
  - `iogrid build --detach …` ends as soon as the source is sent, and prints the id of the
    build.
  - `iogrid build --attach BUILD_ID` shows a build again, from any machine, and brings its
    results. From then on the build needs no tool any more, and Ctrl-C only ends the tool.

All options are in the text at the top of [`cmd/iogrid/build.go`](../../cmd/iogrid/build.go).

## Show the app in the browser

An app for the simulator can be tried by others in a browser, without an iPhone: ask for a link
to the finished build ([how](./show-an-app-in-the-browser.md)). It is switched off until the first
demo has worked on a real Mac.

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
```

Name the action by a commit, as any action that sees your secrets. It fetches the
released `iogrid` tool in the version and with the checksum that are written in its file
[`tool`](../../.github/actions/ios-build/tool). Take a commit in which that file names
`v0.1.4-cli` or newer: an older commit fetches an older tool, which does not do all that is
written here.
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

One build runs on a Mac at a time; the others wait in order of arrival. The tool
says what a build waits for and its place in the queue. The API has the same in
`waiting_reason` and `queue_position`. After 24 hours without a Mac a build ends as
`rejected`; `--max-wait` sets an earlier end, with `--attach` only for the tool. If ioGrid
does not answer at that time whether a Mac has begun, the tool ends too, and the build is
cancelled like any other whose tool is gone, unless you attach to it. If a Mac disappears with
a running build, another one starts it anew, once. If a Mac cannot even begin it, the build
simply waits on.

## What it costs

You pay for the time from `started_at` to `finished_at`: fetching the source, your command
and returning the results. Every minute that began counts, at least one, and never more than
`timeout_secs`. A build that you cancel costs what it has run until then, and so does one that
ioGrid cancels because its customer is gone.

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
| all results of a build | 1000 MB, 50 files |
| what we keep for you, sources and results together | 2500 MB |
| time that we keep results and logs | 3 days after the end |
| the files for your iPhones, together | 1000 MB; they do not count above. 100 MB you have for sure, more only while our store has room (`507 store_full`). Of each app only the largest version counts |
| links for iPhones that you make in 24 hours | 100 |
| your builds that wait or run | 20 |
| your connections that follow a log | 20 |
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
| `POST /v1/builds` | submits a build: `202` with `build_id`, `status`, `room_left_bytes`, a `warning` if that may be too little, and `source_url` if it waits for your source |
| `PUT /v1/builds/{id}/source` | takes the source as one `tar.gz`, with `X-Iogrid-Sha256`; at most three at a time for one workspace, otherwise `503` with `Retry-After` |
| `GET /v1/builds/{id}` | status, place in the queue, results |
| `GET /v1/builds/{id}/logs` | the log as Server-Sent Events, live or afterwards; `Last-Event-ID` goes on behind a line, `event: end` ends it |
| `GET /v1/builds/{id}/artifacts/{name}` | a result: the file itself, with its size in `Content-Length` and its SHA-256 in `X-Iogrid-Sha256`; `Range` works |
| `POST /v1/builds/{id}/install-links` | a link that [installs the app on your iPhone](#get-the-app-onto-your-own-iphone), or [on an Android phone](./build-an-android-app.md#3-get-the-link) |
| `PUT /v1/builds/{id}/signed/{name}` | takes back [an app for Android that you have signed](./build-an-android-app.md#3-get-the-link) |
| `GET /v1/builds/{id}/install-links` | what became of the links |
| `DELETE /v1/builds/{id}/install-links/{link}`, `DELETE /v1/builds/{id}/install-links` | takes back one link, or all of the build with the file (`?file=<name>`: of one result) |
| `DELETE /v1/builds/{id}` | cancels it; the status follows within half a minute. What has run so far is charged |
| `DELETE /v1/builds/{id}/lease` | the build goes on although nobody asks for it, see `lease_secs` |
| `GET /v1/builds` | your latest builds, without their `env_vars` (`?status=`, `?limit=`, at most 100) |
| `POST /v1/builds/{id}/demo-links` | makes a [link with which others try the app in a browser](./show-an-app-in-the-browser.md); `GET` lists them, `DELETE …/{link}` ends one |

Fields of `POST /v1/builds`:

| Field | |
|---|---|
| `build_command` | needed; run with bash in the project folder, at most 8192 characters |
| `platform` | `ios` (default) or [`android`](./build-an-android-app.md) |
| `source` | `git` (default) or `upload` |
| `git_url`, `git_ref` | with `git`: a public `https://` address without a login, and a branch, tag or commit |
| `xcode_version` | one of the list; without it the one that `resolves_to` names there |
| `env_vars`, `secrets` | maps. Names may not begin with `IOGRID_`, and those in `env_vars` not with `DEMO_`; a secret has at least 4 characters, and there are at most 100. `secrets` never appears in an answer |
| `artifact_paths` | patterns of the results: `*` matches in one folder, `**` any number of folders; at most 50 patterns with 16 `*` each. `[]`: none. Left out: the three under `build/` |
| `timeout_secs` | limit for the build from `running` to its end: source, command and results together. 60 to 7200, default 3600 |
| `lease_secs` | you promise to ask for the build at least this often, 10 to 3600, and ioGrid cancels it when you do not, one and a half times that long after your last request. `GET /v1/builds/{id}` counts, and opening the log does; a log that stays open does not. The time before the source is there does not count. Left out: nobody has to ask. The tool sends 300 |
| `signing_team_id` | reaches the build as `IOGRID_SIGNING_TEAM_ID` |
| `webhook_url`, `webhook_secret` | signed calls when the status changes (plans pro and enterprise) |

The status goes `awaiting_source` (only with `upload`), `queued`, `dispatched`,
`running`, and then to one of `succeeded`, `failed`, `timed_out`, `cancelled`,
`rejected`. `status_note` says why.

Each entry of `artifacts` has `name`, `size_bytes`, `sha256` and `uploaded_at`, and says where
the file was made: `build_id`, `attempt_id` and `provider_id`, the Mac. An `.ipa` or `.zip`
that nobody should unpack is not returned. The build ends as `failed`, and `status_note` has
one of these reasons: `package_not_an_app` (no readable archive), `package_unsafe_path` (a path
or a link that leads out, or any link in an app for iOS), `package_ambiguous` (two files of one
name, or a list of files that does not fit the files) or `package_too_large` (more than 100,000
files, or 4 GiB unpacked).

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
