# Build an Android app, and install it from a link

You order the build like one for the iPhone. A fresh Linux machine runs your command, you get the app
back, and the machine is deleted. **You sign the app, with a key that never comes to us.** Then you
send it back and get a link: whoever opens it on an Android phone installs the app there, without a
computer. You can also show the app in a browser, on an Android phone of ours.

Where an order answers `503 platform_off`, or a link to a demo `503 switched_off`, Android is switched off
for the moment.

What is the same for both kinds of phone is in [Submit an iOS build](./submit-ios-build.md): the API key,
what is sent and what stops it, secrets, limits, cost, a lost connection. The contract is
[`docs/contracts/builds-v1`](../contracts/builds-v1/README.md), the reasons are in
[ADR 0007](../adr/0007-android-builds-and-demos.md).

## 1. Build

You make the key on the page [Builds and keys](https://iogrid.org/builds): choose "Order builds". It is shown once.
The tool has to know `--platform`: `iogrid build --help` says so. Say nothing about a signature in your Gradle files.

```bash
export IOGRID_API_KEY=…
cd my-app
BUILD_ID=$(iogrid build --detach --platform android --command './gradlew assembleRelease')
iogrid build --attach "$BUILD_ID"
```

The app is then in `iogrid-results/`, mostly as `app-release-unsigned.apk`. With Expo the command is such as
`npm ci && npx expo prebuild --platform android && cd android && ./gradlew assembleRelease`, with plain React Native the same without the step in the middle.

| | |
|---|---|
| The machine | Debian 13 for arm64, with JDK 17, Node 22, Git, Google's Android kit (`ANDROID_HOME`), and `make`, `g++` and Python 3 for npm packages with a part in C or C++. There is no choice of versions in the order: your Gradle files name them, and Gradle fetches what is missing |
| Something is missing | your command may add any package of Debian; the machine is yours alone and is deleted afterwards: `sudo apt-get update && sudo apt-get install -y pkg-config libcairo2-dev`. `npm install -g pnpm` and the like work as they are |
| React Native | its Gradle plugin does not find Hermes' compiler on Linux for arm64 by itself, so the machine names it. You change nothing; a `hermesCommand` of your own stays. Not for versions before 0.71, and not when your command sets another `GRADLE_USER_HOME` |
| What comes back | without `--result`, below every `build/` folder: `.apk` and `.aab`, `mapping.txt`, the reports and the results of tests. A folder comes as a `.zip`, and of two files with one name the second is called `2-…` |
| At most 50 files | with more the build fails. The results of tests are one file for each test class: with many of them name what you want, such as `--result '**/build/outputs/apk/**/*.apk' --result '**/build/reports/**'` |
| When it fails | the reports and results of tests come back all the same, beside the results in `iogrid-results-on-failure/`. `--result-on-failure` names others, `--no-results` wants none. The tool does this from `v0.1.6-cli` on; an older one brings nothing. Over the API nothing comes that the order does not name: `"artifact_paths_on_failure": ["**/build/reports/**", "**/build/test-results/**/*.xml"]` |
| Not for Android | `--xcode`, and `xcode_version` and `signing_team_id` in the API: `400 validation_failed` |

**A key that signs the app is refused** among the secrets (`400 validation_failed`), and the tool does not send a key store
or a file with its passwords. That is a guard against a slip and no wall: your command can load what it likes.

In GitHub Actions the action `iogrid/iogrid/.github/actions/build` does the same with `platform: android`. It does not give you
the id of the build, which the next steps need. So for a link use the tool itself, as in [the whole way](#the-whole-way-in-github-actions).

## 2. Sign

**Do you want to know first that the file is what the Mac has built?** Order with `--signed-by`, as in [Check who made the
files](./submit-ios-build.md#check-who-made-the-files). The Mac signs a list of its files, never the app itself, so the app still comes without
a signature. Leave `iogrid-results/` as it is, as the commands below do: a file that you have signed is no longer the one on that list.
`--detach` then prints a second line after the id, with the command that brings the results.

`zipalign` first, then `apksigner`: after that no byte may change. Both are in the build tools of the Android kit, on your computer
and on GitHub's Linux runners; `-P 16` needs version 35 or newer. `apksigner` asks for the password; in a pipeline it comes from the environment.

```bash
tools="$(ls -d "$ANDROID_HOME"/build-tools/* | sort -V | tail -1)"
"$tools/zipalign" -P 16 -f 4 iogrid-results/app-release-unsigned.apk aligned.apk
"$tools/apksigner" sign --ks release.jks --ks-pass env:KEYSTORE_PASSWORD --out app-release.apk aligned.apk
```

Have you no key yet? This makes one, and asks for a password:

```bash
keytool -genkeypair -keystore release.jks -alias release -keyalg RSA -keysize 4096 -validity 10000
```

**Keep the key for as long as the app lives, and a copy of it elsewhere.** Android installs a new version only if it has the same
signature as the one before. Nobody can replace a lost key, we neither: your users would have to remove the app, with all that it has saved.

**Is the app in Google Play too?** With Play App Signing Google signs it there with another key than yours. Then the app from the
store and the one from the link cannot update each other, and a phone can have only one of them. They can if you have given Google
your own key.

## 3. Get the link

```bash
API="https://build.iogrid.org/v1/builds/$BUILD_ID"
SHA256=$(openssl dgst -sha256 -r app-release.apk | cut -d' ' -f1)
curl -sS --fail-with-body -T app-release.apk -H "Authorization: Bearer $IOGRID_API_KEY" -H "X-Iogrid-Sha256: $SHA256" \
  "$API/signed/app-release-unsigned.apk"
curl -sS --fail-with-body -X POST -H "Authorization: Bearer $IOGRID_API_KEY" "$API/install-links"
```

The first call sends the signed app back, under the name of the result that you have signed. We compare the two file by file: only a
signature may be new. The second one answers with the `link`; `202` means that the file is still being made, so send it again after
the seconds in `Retry-After`.

- **A link** works for 24 hours and gives the app up to five times, because a download can break off. It is for your own phones: who
  has the link has the app. We keep only a hash of it, so a lost one is replaced by a new one.
- **The signed app** stays for at least 3 days, and as long as a link to it can be used. It counts into the 1000 MB for the
  [files of your phones](./submit-ios-build.md#limits).
- **To take a link back** and to see what became of it: the same calls as [for the iPhone](./submit-ios-build.md#get-the-app-onto-your-own-iphone).
  An app that is on a phone already stays there.
- **A new version** ends the links to the one before that nobody has used. It needs a higher `versionCode`, or Android does not install it over the old one.
- **A test version** (`assembleDebug`) is signed by Gradle in the build, with a key for tests. It needs no step 2 and no first call, and the page warns of it.
  Each machine makes such a key anew, so the next test version does not install over this one, unless the key for tests is a file of your project, as with React Native.

| Answer | What to do |
|---|---|
| `409 not_signed` | sign the app and send it back |
| `409 build_not_succeeded` | wait until the build has succeeded |
| `409 several_apps` | the build has more than one `.apk`: name one, with `--data '{"file": "app-release-unsigned.apk"}'` in the second call |
| `422 mac_not_trusted` | the build ran on a machine that we do not vouch for: send your code with the tool, or use a secret |
| `422 package_not_the_build` | the file is not the result of this build with a signature added: sign that one |
| `422 package_not_signed` | mostly `zipalign` came after `apksigner`, which takes the signature away |
| `422 package_signature_too_old` | it is signed in the oldest way only (v1): use `apksigner`, not `jarsigner` |
| `422 package_is_bundle` | an `.aab` is for a store: build an `.apk`, with `assembleRelease` |
| `422 package_split` | it is one part of an app: build one `.apk` with everything in it |
| `422 package_target_too_old` | its `targetSdk` is below 24, which new phones refuse |
| `422 package_resources_compressed` | something has packed the `.apk` once more after Gradle |

Every answer has a sentence in `message` that says it too.

## What the person with the phone does

The page behind the link says it step by step: they tap **Get the app** and open the file. The first time Android asks them to allow the
browser to install apps. Then they tap **Install** and **Open**. They need no account and no app of ours. On a computer the page shows a
QR code instead.

The page also says who has signed the app (the fingerprint of your key), which Android it needs, and what it may ask for: a camera,
the location. It says that we have not checked the app.

What can be in the way, and the page has a sentence for each:

- **The browser of a messenger** often gets no files. The person copies the link into a browser such as Chrome.
- **Samsung's "Auto Blocker"** refuses all apps that are not from a store. It can be switched off for the installation.
- **Google Play Protect** may want to look at the app first. It stops one that was made for an old Android, and in some countries one that wants to read messages.
- **From 2027 on** Android begins to refuse apps whose maker is not registered with Google, also from a web page. You register yourself, with your own
  key: [Android developer verification](https://developer.android.com/developer-verification). We cannot do that for you, for we would answer for your app then.

## Test in a phone, with a film

The machine of a build has an Android phone too. Your command starts it, and `adb` and Gradle find it by themselves:

```bash
iogrid-phone start
iogrid-phone film start build/reports/phone.mp4
code=0; ./gradlew connectedCheck || code=$?
iogrid-phone film stop
iogrid-phone picture build/reports/last.png
exit $code
```

Write that into a file of your project, `test.sh`, and order `--command 'bash test.sh'`. Film, pictures and the report come back by themselves.

**When a test fails, they come back too,** in `iogrid-results-on-failure/`, and the exit code stays the one of your command. If the tool says that the
program on the machine does not return files of a failed build yet, its owner has an older one. For such a machine let the command end with 0 and
write the outcome down, for example with `echo $code > build/reports/exit-code` in the place of `exit $code`. What else holds for these files is in
[When a build has failed](./submit-ios-build.md#when-a-build-has-failed).

The phone is Android 14 with a screen of 720 × 1280. `iogrid-phone start --width 1080 --height 2400 --dpi 420` makes another one. What it cannot do is in the next section.

## Show it in the browser

`POST /v1/builds/{id}/demo-links` makes a link with which others use the app in a browser, on a phone of ours. All of
[Show an app in the browser](./show-an-app-in-the-browser.md) holds here too. What is different:

- **Any `.apk` of the build will do,** also without a signature: the machine of the demo signs it with a key of its own, which is deleted with it.
- **The visitor has a button Back.** There is none for Home and none for the list of all apps: they use your app and nothing else.
- **The phone** is Android 14 from its open sources, on a 64-bit arm processor. `422 app_wrong_processor`: your app has native code, but none for
  `arm64-v8a`. `422 app_needs_newer_android`: its `minSdk` is above 34.
- **It has no Google services:** no push messages, no signing in with Google, no Google Maps, no purchases, no Play Integrity. A video inside the app can stay
  black. There is no camera, no sensor and no Bluetooth. The page tells your visitor.

## The whole way in GitHub Actions

The key of your app is a secret of your repository, and only the runner sees it. Store the key store as one line: `base64 -w0 release.jks`.

```yaml
jobs:
  android:
    runs-on: ubuntu-latest
    timeout-minutes: 180
    steps:
      - uses: actions/checkout@v4
      - name: Build on ioGrid
        env:
          IOGRID_API_KEY: ${{ secrets.IOGRID_API_KEY }}
        run: |
          curl -fsSL https://iogrid.org/install-cli.sh | sh
          BUILD_ID=$(iogrid build --detach --platform android --command './gradlew assembleRelease')
          echo "BUILD_ID=$BUILD_ID" >> "$GITHUB_ENV"
          iogrid build --attach "$BUILD_ID"
      - name: Sign
        env:
          KEYSTORE: ${{ secrets.ANDROID_KEYSTORE }}
          KEYSTORE_PASSWORD: ${{ secrets.ANDROID_KEYSTORE_PASSWORD }}
        run: |
          base64 -d <<< "$KEYSTORE" > "$RUNNER_TEMP/release.jks"
          tools="$(ls -d "$ANDROID_HOME"/build-tools/* | sort -V | tail -1)"
          "$tools/zipalign" -P 16 -f 4 iogrid-results/app-release-unsigned.apk aligned.apk
          "$tools/apksigner" sign --ks "$RUNNER_TEMP/release.jks" --ks-pass env:KEYSTORE_PASSWORD --out app-release.apk aligned.apk
      - uses: actions/upload-artifact@v4
        with:
          name: app
          path: app-release.apk
```

**Make the link not in this job, but yourself,** with the calls of section 3: whoever can read the log of a job could take the link and
have the app. `BUILD_ID` is in the log, and the signed app is a file of the job.
