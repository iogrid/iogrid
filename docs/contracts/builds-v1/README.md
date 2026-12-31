# Builds, version 1: what an order for Android adds, from the customer to the machine

An order for the iPhone is as it was: [ADR 0003](../../adr/0003-ios-build-delivery.md) (order, poll, job, results),
[ADR 0005](../../adr/0005-install-links.md) (install links) and [ADR 0006](../../adr/0006-demo-in-the-browser.md) (demos).
This file has only what Android adds to them; why it is so stands in [ADR 0007](../../adr/0007-android-builds-and-demos.md).
[`vectors.json`](./vectors.json) has examples. **Each side has a test that reads that file**, so two sides that fit the file
fit each other. In the text, *section x* names a list in it.

Four rules hold everywhere:

- The word is `platform`, with `ios` or `android`. **Missing or empty means `ios`**, in every message, for good.
- A word that is not known is refused by our servers, and an order with it is given back by a provider. It never counts as `ios`.
- Only additions. No field of today changes its name, its type or its meaning, and none goes away.
- "Machine" is the short-lived virtual machine of one order. "Provider" is the computer in somebody's home that starts it.

## 1. The order (customer to `build-gateway`)

`POST /v1/builds`, section `orders`.

| Field | For Android |
|---|---|
| `platform` | new. Missing, `""` or `"ios"`: for the iPhone. `"android"`: this file. Any other: `400 validation_failed` |
| `xcode_version`, `signing_team_id` | with `android`: `400 validation_failed`. Nothing is ignored in silence |
| `secrets` | as ever, but no signing key: `400 validation_failed`, section 6 |
| `artifact_paths` | empty: the default of section `results` |
| all others | as ever: `git_url` or `"source": "upload"`, `build_command`, `env_vars`, `timeout_secs`, `lease_secs`, webhook |

- Off by default: without `BUILD_GATEWAY_ANDROID=on` the answer to `"platform": "android"` is `503 platform_off`. It is
  switched on only when every pod is new: an old pod refuses the field (`400`), but would send a stored order on as one for the iPhone.
- There is no choice of tools yet. An Android project names its versions itself, in its Gradle files.
- The build in every answer has `platform`, always filled in. `xcode_version` is `""` for Android. The webhook is unchanged.
- The order tool sends the field only for `--platform android`, so it still works with an older server. `--platform`
  with another word, or `--xcode` with it: a wrong call, exit code 2, nothing is sent.
- The website takes no build of either kind through `gateway-bff`. It refuses the new type as it refuses `IOS_BUILD`.

## 2. The hand-over (`build-gateway` to `workloads-svc`)

`SubmitWorkload` with `type = WORKLOAD_TYPE_ANDROID_BUILD` (5) and `android_build` (24) as its payload: `AndroidBuildRequest` in
`proto/iogrid/workloads/v1/submit.proto`. Section `handovers`, in the JSON form of Protobuf. As text the type is `ANDROID_BUILD`
in events and in the daemon, and `android_build` in the table of `workloads-svc`.

`workloads-svc` refuses with `InvalidArgument`: another payload than the type says; no `source`; `GIT` without a `repo_url` that is
`https://` and has no login; `UPLOAD` with a `repo_url` or with `any_owner`; an empty `build_command` or `image`; `cpu`, `memory_mib` or
`timeout_secs` of 0; no label `build_id`. No other label counts: a label that says something about trust has no meaning here.

`any_owner` is set only when the code is public (`git`) and the order has no secrets. A demo never sets it: it has the key of its device.

## 3. The poll (machine's provider to `workloads-svc`)

`GET /api/v1/providers/{id}/assigned-workloads`, with new parameters. Section `polls`.

| Parameter | |
|---|---|
| `platforms` | `ios,android`: what the owner allows and the provider can do. Missing: `ios`. Words that are not known are left out. Without `ios` in it no iPhone order comes |
| `memory_mib` | the most memory that this provider can give to one more machine now: without what its running machines have, what the orders need that it has not begun yet, and 4096 for itself. No number: 0. Missing: 0 for an Android order; the program is one for the iPhone alone, and memory is no question for it, as ever |
| `machines_mib` | the most memory that all its machines can have together. With it the service sees which orders `memory_mib` is already without, and takes none off twice. Missing: the next order that needs memory waits until the ones before it have begun |
| `images` | is sent with every poll that has `android`, and names every image that is ready there. Until now it came only with `cannot_fetch`; what it means for the iPhone is unchanged |
| `off_done` | the number of the last order of the owner to switch something off that this provider has done, and 0 for none ([ADR 0011](../../adr/0011-a-mac-joins-without-the-terminal.md)). Missing: an older program, which gets no such order |

`max_builds`, `cannot_build`, `cannot_start`, `cannot_fetch`, `protocol` stay, and count for both platforms together.
A `cannot_build` that begins with `too little space: ` is no fault of the provider while an order runs there: those that wait for it then count as
waiting for a free machine.

The answer may take up to 10 seconds when there is nothing new for this provider, and comes at once when there is (ADR 0003, section 3). A provider gives
an answer 15 seconds.

An Android order goes to a provider only when **all** of these hold (section `choices`): `android` is in `platforms`; `runner` is not `native`; the
provider is trusted, or the order has `any_owner`; `images` has its image and `cannot_start` has not; `cannot_build` is empty; its `memory_mib`
is not more than the poll's; there is room in `max_builds`. An iPhone order needs 8192, and a poll with `memory_mib` that says less gets none. The memory of
all orders in one answer is added up.

A Mac with 8 GB has 4096 MiB for others: one phone. From version 0.1.9 on its program says `platforms=android`, `max_builds=1`, `memory_mib=4096` and
`machines_mib=4096`, and so it gets phones and nothing else; every order that is no demo it gives back (`failed`, `-1`, `retry`), whatever memory that names.
The same holds for each Mac below 16 GB, with what is left beside the 4096 for itself.

An order that waits only because the memory is taken holds back those behind it in the line: such a one goes to this provider only if it would also fit beside the
one that waits. So smaller orders never take the memory for which a bigger one waits. Only builds do go past where the one that waits could not begin beside the demos that run there, as nobody knows when a demo ends. Where that memory is only still taken by a machine whose order is over,
the poll brings nothing from behind the one that waits: the next poll finds the memory free. That needs `machines_mib`; without it a smaller one may still go first.

What the customer reads while he waits says "machine", not "Mac", for an Android order.

## 4. The job (`workloads-svc` to the provider)

Section `assignments`. As in ADR 0003, section 3, and:

| Field | For the iPhone | For Android |
|---|---|---|
| `platform` | `ios`; missing from an older service | `android` |
| `image` | the same as `tart_image` | `iogrid-android:1`, the machine of section 5. It is a name and no version: a provider renews its image and says the same name |
| `tart_image`, `xcode_version` | as ever | not there |
| `memory_mib` | not there: 8192, as ever | what the machine gets |
| `native_allowed` | as ever | always `false` |

A provider that is given a platform which it does not know or does not allow, or an Android order without `image` or `memory_mib`, reports `failed`, `-1`,
`"retry": true`. It never tries it as the other one.

The calls about an attempt, the states, the exit codes and the time limit are those of ADR 0003. For Android `running` is sent when the machine
is up **and Google's kit is in it** (section 5), or, for a demo, when the machine is up. Until then the customer pays nothing.

| What went wrong before `running` | Report | And |
|---|---|---|
| Google's address does not answer | `failed`, `-1`, `retry` | |
| a file or the text of the licence is not the one that we know | `failed`, `-1`, `retry` | the provider leaves `android` out of `platforms` until its program is updated |

## 5. The machine, as a command finds it

An arm64 Debian 13 in a virtual machine of its own, for one order. It can run x86-64 programs too, which Google's tools for Linux are.

| | |
|---|---|
| user | `admin`, with `sudo` and Docker. The shell is `bash -lc`, in the project folder `$HOME/build/repo` |
| there | JDK 17 (`JAVA_HOME`), Node 22, `git`, `adb`, `apksigner` (both from Debian). From 0.1.6 of the provider's program on also `make`, `g++` and `python3`, for npm packages with a part in C or C++ |
| React Native | from 0.1.6 on `~/.gradle/init.d/iogrid.gradle` names Hermes' compiler to its Gradle plugin, which knows none for Linux on arm64. An app that names one itself (`hermesCommand`) keeps it |
| Google's kit | `ANDROID_HOME` and `ANDROID_SDK_ROOT`: `/opt/android-kit`, writable, with `platform-tools`, one platform, one version of the build tools, and `licenses/`. What else a project names Gradle fetches there by itself |
| in the environment | `IOGRID_PLATFORM=android` (from now on also `ios` in the machine for the iPhone), and what the order sets |
| `ANDROID_SERIAL` | `127.0.0.1:5555`: the phone of this machine, once it is started |

Two programs of ours. Their words and exit codes are the seam between the machine and the phone.

**`iogrid-kit`** (called without a word behind it) fetches the kit from Google's own address, compares the checksum of each file and of the licence text, and writes what we have accepted into
`licenses/`. The provider calls it before `running`, and never for a demo. Exit codes: 0 done, 1 not fetched, 3 the licence text is another one, 4 a
file is another one. Nothing of the kit is in the image, in a store on the provider, or in a result.

**`iogrid-phone`** is the Android phone, for the customer's tests:

| Call | |
|---|---|
| `iogrid-phone start [--width 720] [--height 1280] [--dpi 320] [--fps 30]` | returns when an app can be installed. `adb` and `./gradlew connectedCheck` find it by themselves |
| `iogrid-phone picture <file.png>` | one picture |
| `iogrid-phone film start <file.mp4>`, `iogrid-phone film stop` | a film. The file is whole after `stop`, and also when the phone is stopped |
| `iogrid-phone stop` | the next `start` is quick |

Exit codes: 0 done, 1 it did not work, 2 a wrong call, 3 there is no phone in this image, 5 the phone could not be closed. *Closed* means: no app in it
reaches `adb` or any other service of the machine. `start` tries it from the place of an app, and without that proof there is no phone.

The phone is Android 14 from its open sources, for 64-bit arm only, without Google's services. In the machine it is the Docker image `iogrid-android-phone:14`.

`picture` and `film start` make the folder of the file. So this is a test with a film, and the film is there when a test fails too:

```bash
iogrid-phone start
iogrid-phone film start build/reports/phone.mp4
code=0; ./gradlew connectedCheck || code=$?
iogrid-phone film stop
exit $code
```

## 6. Results and keys

- `.apk` and `.aab` are read as `.ipa` and `.zip` are, with the same words (`package_unsafe_path`, `package_ambiguous`, `package_too_large`,
  `package_not_an_app`). One difference: names are compared byte for byte. A shrunk Android app has files whose names differ only in the size of their
  letters, and nobody unpacks it onto a disk that takes them for the same.
- The default patterns and what they find: section `results`.
- **When the command fails** or its time is over, nothing of this comes back. For that case an order has patterns of its own, `artifact_paths_on_failure`, on both platforms, and what
  they find is `artifacts_on_failure` in the build ([ADR 0003](../../adr/0003-ios-build-delivery.md#4-results), "When a build fails"). The service adds none, on
  either platform: bringing the files takes time that the customer pays, so an order that does not name them ends as it did before there were any. Over the API, whoever wants the
  reports of the tests of an Android project names `**/build/reports/**` and `**/build/test-results/**/*.xml`. The order tool does that itself from `v0.1.6-cli` on, unless its
  user names other patterns or says `--no-results`: without the reports nobody sees the film of a test that failed. For the `Idempotency-Key` they are part of the order like
  everything else in it. A folder that matches comes as one zip, as for results.
- **What a Mac signs about an Android build** ([ADR 0003](../../adr/0003-ios-build-delivery.md#android-build-v1), "Android build, v1") says that these files came from this order and this
  source. It is not the signature inside an APK or AAB: that one is made by the owner of the app, with a key that we never see.
- **We never take a key that signs an app.** The server refuses it among the `secrets`, by the name and by the beginning of the value (section `keys`). The order tool
  also does not send a file that is a key store or holds its passwords (section `source_files`), unless `--allow-key-file` names it, as ever: a key store of a test for
  example. This is a guard against a mistake and no wall: a command can load what it likes.
- An order without a signing setting gives `…-release-unsigned.apk`. Its maker signs it, at home or in his own pipeline (section 7).

The bill: as a build for the iPhone, by the begun minute from `running` on. Metering goes out on `BILLING.metering.android_build` with
`workload_type` `ANDROID_BUILD`; its price is the row `android_build_minute`.

## 7. The install link

The same routes as for the iPhone, and three things more.

**The signed file comes back.** `PUT /v1/builds/{id}/signed/{result}` with the API key and `X-Iogrid-Sha256`; `{result}` is the name of the unsigned result. The
server compares the two: every entry of the built one has to be there with the same content, and new are only the signature's own files (`META-INF/MANIFEST.MF`,
`*.SF`, `*.RSA`, `*.EC`, `*.DSA`) and the signing block. Else `422 package_not_the_build`. `201` with `app`, as in the answer below. Sending it again
replaces it. `POST /v1/builds/{id}/install-links` for a result that nobody has signed: `409 not_signed`. A result that the build itself has signed, as Gradle signs each
debug variant, needs no second file.

**An app is known by its platform and its name.** For the iPhone the key is the `bundle_id` in small letters, as ever; for Android it is `android:` and the package name,
with its letters as they are (section `app_keys`). So the two apps of one maker with the same name live beside each other.

**The page looks a link up and gets more** (`POST /v1/install-links/lookup`, section `lookups`):

| Field | |
|---|---|
| `platform` | always there from now on |
| `minimum_ios` | stays, and is `""` for Android |
| `minimum_android` | the version as people know it, `"8.0"` (section `android_versions`; a number that is not there: `"API 40"`) |
| `package_name`, `certificate_sha256` | who the app is for Android: small hexadecimal digits without colons |
| `registered` | whether Google knows the maker: `yes`, `no`, `other_key` or `unknown`. `unknown` as long as we cannot ask |
| `permissions` | what the app may ask for, by Android's names |
| `warnings` | words of section `warnings` |

`app` in the answers for the maker has the same new fields.

**A browser fetches the file.** `POST /v1/install-links/download` with `{"reference": "…"}` gives `201` and the answer in section `downloads`. The `url` is `/v1/install-files/<secret>/<name>.apk`, an address for this one
file: 32 random bytes of its own in it, good for 10 minutes and written into no log of ours, `GET` and `HEAD`, with `Range`. The answer to it has `Content-Type: application/vnd.android.package-archive`,
`Content-Disposition: attachment; filename="<name>.apk"`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`, and never forwards to another place. A link gives five such
addresses in its 24 hours, then `410 link_used`: a download that broke off, or began in the browser of a messenger, may not cost the link. The reference itself never
stands in an address. The page may read the answer to `download` as it may read that to `lookup`: from our own website and no other. `POST /v1/installs` for an Android link: `409 other_platform`; the helper of the iPhone has no use for it. The download for an iPhone link: the same.

**Refusals and warnings.** Section `apks`: what an app is like, and what becomes of a link for the maker's own phone (`own`) and of one for somebody else (`invitation`, which nobody can make yet). The
page needs a sentence for each word of section `refusals` and `warnings`. `mac_not_trusted` and the other words of ADR 0005 hold here too, with their old names.

## 8. A demo

The order of ADR 0006 with `"demo": true`: its source is `demo/` and `app/app.apk`, the command `bash demo/run.sh`, and `DEMO_ID`, `DEMO_URL`, `DEMO_APP`, `DEMO_SECONDS` and the
secret `DEMO_DEVICE_KEY` are there as ever. Its `timeoutSecs` is 63072000, two years, which stands for "no time limit": only an order with `"demo": true` may say it. The program for it is a second file on the server, `BUILD_GATEWAY_DEMO_KIT_ANDROID`; without it, or without
`BUILD_GATEWAY_ANDROID=on`, a demo link for an Android build is refused with `switched_off`.

| Word | When a link is asked for |
|---|---|
| `no_app` | no result is an APK |
| `app_wrong_processor` | it has native code, and none for `arm64-v8a` |
| `app_needs_newer_android` | its lowest version is above Android 14 (34) |

An unsigned APK is signed in the machine, with a key that is made for this one demo and dies with it. Demos do not count as builds of a platform: their limits hold for both together.

`platform` is also in the answers about a demo and in its links. The messages with the visitor: [`demo-v1`](../demo-v1/README.md#which-phone).
