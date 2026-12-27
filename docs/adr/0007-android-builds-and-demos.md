# ADR 0007 — Android: a Linux machine per order, and the same order, queue, bill and link

Date: 2026-12-25. Issue #904. Builds on [ADR 0001](./0001-ios-build-isolation.md) (a fresh machine per order),
[ADR 0003](./0003-ios-build-delivery.md) (order, poll, job, results), [ADR 0005](./0005-install-links.md) (install links) and
[ADR 0006](./0006-demo-in-the-browser.md) (demos). The exact messages, words and numbers are in
[`docs/contracts/builds-v1`](../contracts/builds-v1/README.md) and [`docs/contracts/demo-v1`](../contracts/demo-v1/README.md#which-phone).

**Marks.** READ = in our code on `main` at 0fa840ec, or on the page named, on 25 December 2026. MEASURED = tried. INFERRED = concluded.
**The machine has run on a real Mac** (M4, 25 December 2026): made in 2 minutes, started in 4 to 7 s, a Gradle app in Java built in 15 s and one with C++ in 42 s,
both with Google's x86-64 programs under Rosetta, and a demo with its first picture after 13 s and 30 pictures a second. What is still open stands under "Not met yet".

## Context

Four things are wanted: use an Android app in the browser, order an Android build, test in an Android phone with pictures and film, and install a finished
APK from a link. A person's Mac with an M1 is the only provider today; homes with Linux come later.

| Fact | |
|---|---|
| Google's emulator for the Mac has no border between a stranger's app and the home network, and in a virtual machine it does not run: that needs an M3 | READ developer.android.com, `emulator-acceleration`; tart.run/faq |
| Android 14 from its open sources (redroid, 64-bit) runs as a container in an arm64 Linux machine on an M1, with picture, finger and keyboard in a browser | READ redroid-doc, pull request 939. Not with Tart, as far as we found |
| Debian 13's own kernel has what that needs (`binder`, pages of 4 KiB) | READ its kernel configuration |
| Google's build tools, NDK and CMake for Linux are x86-64 only | MEASURED on the files |
| Google's licence allows the use, and no copy for others (3.4) | READ developer.android.com/studio/terms |
| A React Native build takes 8.4 to 10.9 GB of memory | MEASURED earlier, on a build host. Our machines have 8 GB (READ `tart.rs`) |
| Our queue reads every row of the type `ios_build`, takes an image that it does not know as one for every Mac, and programs on Macs ignore fields that they do not know | READ `store_pg.go`, `scheduler.go`, `api.rs` |
| An app has mostly the same name on both kinds of phone, and a new file with the same name ends the older one's links | READ `store/installs.go` |

## Decision

### 1. The machine

One kind of machine for builds, tests and demos: **Debian 13 for arm64 in Tart, a clone for one order, deleted afterwards**, with Softnet around it as for the iPhone, and Apple's
Rosetta in it for Google's x86-64 programs. A build gets 12 GB, a demo 4 GB; a provider keeps 4 GB for itself.

Each provider **makes the image itself**: from Debian's machine image by its checksum, Debian's packages, and the redroid image by its checksum, which is started once so that the next
start is quick. It is never handed on, because redroid holds parts of others whose licences nobody has listed yet.

**`iogrid-android:1` is the name of this machine and no version of its recipe.** A provider gets only orders for an image that it says it has, and services and programs are never new at the
same moment: with a new name for each recipe one side would wait for the other, and its providers would get no order. The version is known to the provider's program alone and stands in the record of its
image. When it goes up, the program makes the image anew once no order runs, takes none for the minutes that this needs, and until then builds run in the older one.
While it waits it keeps no order away, because a phone in the browser can run for days. The price: a provider that is never without an order keeps the older image, and
`iogridd status` says what the new one waits for. A provider whose Android image works and that has no iPhone image (yet, or after an update) makes that one only when no Android phone is open any more, and until then it gets no iPhone order. *Rejected:* a new name with a service that
knows both (every later recipe would need a service first, and the old name could never go).

**What it has for apps in JavaScript** (since the second recipe):

- `make`, `g++` and Python, for npm packages with a part in C or C++ whose maker has nothing ready for arm64: `node-gyp` compiles them. An iPhone machine has the same from Xcode. They take 252 MiB (READ, Debian's
  package data). No `pkg-config`: it only finds libraries, and those are not there either. A build adds both to its own machine, with `sudo apt-get`.
- **Hermes' compiler for React Native.** Its Gradle plugin knows it on Windows, macOS and Linux for Intel and ends every other release build with "OS not recognized" (READ `detectOSAwareHermesCommand`, in 0.76,
  0.81 and the main branch), although the packages hold one that runs here under Rosetta. A Gradle init script names our finder to it (`iogrid.gradle`, `iogrid-hermesc`); an app that names a compiler itself keeps it. *Rejected:* the variable
  `REACT_NATIVE_OVERRIDE_HERMES_DIR`: the template of Expo names its own command, so the variable is never read there, and since 0.74 another part of React Native takes it for the folder with Hermes' source.
  MEASURED with the real plugin that was told it runs on arm64: React Native 0.76, 0.81 and 0.83 and Expo 54 and 58, one of them with pnpm, fail without the script and give Hermes' bytecode with it. Not met: an app older than
  React Native 0.71, and an order that sets its own `GRADLE_USER_HOME`.

*Rejected:* containers on a shared Linux machine (a container is no border for a stranger's code). A macOS machine for Android (50 GB, and one of the two that Apple allows at a time);
it is the way back for **builds** when Rosetta fails in the trial, and only the name of the image would change, for that is another machine. A second image for demos (two recipes to keep, 1 GB saved).

### 2. The border

The machine is the border, and nothing inside it is one. The phone is a privileged container: an app that breaks out of Android rules the machine and
reaches what the machine reaches, the open internet. So nothing that is worth stealing is in it: the device's key of a demo is used up with `hello`, before the
app starts. In a build the customer's own secrets are in the machine with his own code, as ever.

The phone is closed from the inside as well, against the app: `adb` has no password there, so no app may reach it. `iogrid-phone start` tries that from the place of an app, and
without the proof there is no phone.

### 3. Google's kit

Every machine fetches it itself for its one order, from Google's own address, with the licence that we have accepted, and it dies with the machine. Nothing of it is in an image, in a store on the
provider or in a result. The checksums of the files and of the licence text are in our program; when one differs the build does not begin. A demo needs none of it: the
program that signs an app comes from Debian.

That is about 140 MB for each build (MEASURED on Google's files), fetched before `running`, so the customer does not pay for the time. What a project needs beside it Gradle fetches during the
build, about 690 MB more for one with C++: that time is the customer's. *Rejected:* a store on the provider, which would save it: that is a copy for the owner of the Mac.

### 4. How the platform enters the order

**A field `platform` for people, a type of its own between services.** An order without the field is one for the iPhone, for good. Inside, Android is
`WORKLOAD_TYPE_ANDROID_BUILD` with `AndroidBuildRequest`, not a label on the iPhone's type: an old service refuses the new type and an old program is never given one, while a label
would be overlooked, and an iPhone machine would run an Android order. What the queue decides by is in the message; the labels stay out of it.

**The provider says what it can do.** `platforms`, `memory_mib`, `machines_mib` and `images` in its poll; nothing said means only the iPhone. The owner switches Android on by itself: his yes to
iPhone builds was none to this. One queue, one number of places for both.

**The memory decides which machines run beside each other.** 4 GB stay for the owner. With 16 GB, 12 are left: a machine for the iPhone (8) and a demo (4), or an Android build (12) alone.
With 24 GB and 10 processors, 20 are left: one of each, or two for the iPhone. With 24 GB and fewer processors two for the iPhone are too many, so the program says a little less than 16: a machine for
the iPhone and a demo, or an Android build alone. It counts that itself and never starts a second one for the iPhone on less, whatever the service sends.
An iPhone order needs its 8 GB like any other: a provider that has less free gets none, and the order goes to another one or stays in the line. A program that says nothing about its memory
is one for the iPhone alone and gets its orders as ever.

**A tablet fits where a phone fits.** MEASURED on 27 December 2026 on a machine that had 3.9 GB in all: with a tablet of 1000 by 1600, web pages and the settings open, 2.0 GB
stayed free and Android ended no app for want of memory. With the whole device, our apps and the saving of the data at least 1.8 GB stayed free in each of the four sizes, also with the look of the home screen. So each size asks for the same 4 GB, a Mac with 8 GB can hold a tablet, and no size waits longer than another.

**A Mac below 16 GB runs phones and nothing else** (from version 0.1.9 of the program on; before, it was refused as too small). With 8 GB, 4 are left beside the owner: one demo.
A build for Android takes 12, and a machine with macOS 8, so it says `platforms=android` alone, and the service gives it nothing else. With `WORKLOADS_SVC_DEMOS_WAIT=one-mac`
it is no second Mac: there only those count that could also run one of the builds that wait. It makes the same image, in a machine of
4 GB instead of 8. A second image without what only builds need (Java, Node, the compilers) would be about 1 GB smaller (INFERRED) and a second recipe to keep, so there is none.
The owner's yes is one of its own: neither an update nor an older yes to iPhone builds switches the phones on. On such a Mac no phone and no making of the image begins
while macOS itself reports memory pressure (`kern.memorystatus_vm_pressure_level` above 1); what runs goes on.

**The processors are divided.** Where two machines may run, each gets half of what the owner leaves (all but two), and at least four: 4 and 4 of 8 or 10, 5 and 5 of 12. So both together never have
more than the provider. An order that names a number gets that many, at least four and at most this half: 4 for one that names 6 on 8 processors. How many a machine has is fixed when it starts, and
nobody knows then what comes beside it. *The price:* with two places every iPhone build on 8 processors has 4 instead of 6, also when nothing runs beside it, and on 8 the owner's two are not kept free
while both are busy. With one place a machine has all but two, as before. *Rejected:* for each as many as it would have alone, shared by macOS: 10 for 8, and nobody has measured what that does to
a build and to the owner.

**What waits for memory is not overtaken by what would take it.** The line is gone through from the front. An order that waits only for the memory of a machine that still runs holds back each one
behind it, unless that one would also fit beside it. So it begins at the latest when what ran and what stood before it is over, as on a provider with one place. Where an order is over and the
provider only still deletes its machine, that memory is for the one that waits: until it is free the provider gets nothing from behind it. The service sees that by `machines_mib`. A program that
does not say it (those of before) can still give the place to a smaller order that came later, once for each order that is cancelled, until it is updated.
Where phones in use have so much memory that the one that waits could not begin beside them, builds do go past it: nobody knows when a phone ends, and until then they take nothing from it. Further
phones do not. Once the phone has ended only builds are in the way, and nothing more goes past, so small builds cannot keep a big one away for ever.

**With `WORKLOADS_SVC_DEMOS_WAIT=first` a build goes before the demos when it has waited for 30 minutes.** Else demos that keep coming would keep it away for ever. 30 minutes is what a visitor
waits at most for his demo. After that the build waits only until what runs is over. With the other values nothing moves up: they keep the order of arrival, or put the builds first.

*Rejected:* a second queue with a second set of calls (two places that hand out one Mac); names that hold both, like `build` with a sub-type (every row and every price of today would have to
move); a choice of tools in the order (the Gradle files say it already; it can come later as one more field).

### 5. The phone, for tests and for demos

`iogrid-phone` starts it, takes pictures and a film, and stops it: a program in the machine, with no word in the order. So a customer's own command decides when his tests run
and what he keeps when they fail. The same program shows the phone to a visitor; it comes with each demo order in the version of the server, as ADR 0006 does it.

The visitor's messages are those of `demo-v1`, with `platform` in `hello` and one more button, Android's Back. The app must have code for `arm64-v8a` or none that is native; an
M1 runs no 32-bit code.

### 6. Results, signing and the link

- **The customer's key stays with the customer.** We give back an unsigned APK or AAB; he signs it at home or in his own pipeline and brings the APK back for the link. The server
  checks that it is the built one with nothing but a signature added. So what stands under a build is what was built.
- Key stores and their passwords are refused among the secrets and stopped by the order tool. That is a guard against a mistake, no wall.
- A command that fails brings back what the order names for that case, in a list of its own ([ADR 0003](./0003-ios-build-delivery.md), section 4). The service adds nothing to an order. The order tool names the reports and results of the tests, where Gradle writes them, from `v0.1.6-cli` on, unless the customer names his own or wants none (`--no-results`). An order of an older tool goes on as it was: no more minutes and nothing kept.
- **What a Mac signs is the list of files**, for both platforms, under a type of its own for each (ADR 0003, addendum). That is not the signature in an APK, and has nothing to do with the customer's key.
- An app is known by its platform and its name, so the two apps of one maker do not end each other's links.
- A browser can show no key when it downloads. So the page gives the reference of the link in a body and gets **an address for this one file, for ten minutes**. A link gives five, because a
  download breaks off, or begins in the browser of a messenger that cannot install.
- The page says who has signed (the certificate), whether Google knows the maker, and what the app may ask for. From January to March 2027 on, Android refuses apps of makers whom Google does not know, also
  from a web page (READ, Android developers' blog, 19 November 2026). The customer registers himself: with our name on it we would answer for his app.

### 7. What fails closed

| When | Then |
|---|---|
| no switch on the server | `503 platform_off`; no demo link for an Android build |
| an unknown platform | refused by the servers, given back by a machine, never taken for the iPhone |
| a field that decides about trust is missing in the hand-over | refused, or the strict case: trusted providers only, the machine's own words are not kept |
| the provider does not name `android`, or not this image, or too little memory | it gets no such order |
| Google's licence text or a file is another one | no build, and this provider takes no Android order until its program is updated |
| the phone cannot be closed, or that cannot be proven | no phone: a demo ends, a test gets exit code 5 |
| the signed file is not the built one | no link |

### 8. Patterns

| Question | Chosen | Rejected, and why |
|---|---|---|
| Old and new parts side by side | **tolerant reader** for a missing `platform`, **closed list** for a present one; additions only (**expand and contract** without the second half) | a new version of all calls: two of everything for one field |
| Tell the kinds apart | **tagged union**: a type and its own payload | a flag on the iPhone's message: nobody is forced to look at it |
| Who takes which order | **pull with declared capabilities**, checked by the queue at the hand-over (lease as in ADR 0003, delivery at least once, one result) | push to a provider that is guessed from its hardware |
| Two machines on one provider | **admission by declared memory**, checked by both sides (**bulkhead**), and the head of the line keeps its claim on it | first fit: a big order can wait for ever behind small ones |
| Demos before builds (`first`) | **ageing**: after 30 minutes a build goes before them | strict priority: demos that keep coming keep a build away for ever |
| Platform in the code of a provider | **strategy** behind one interface: image, preparation, command, results | `if android` in each step |
| Isolation | **one disposable machine per order** | shared machine with containers |
| Kit | **fetched for one use, pinned by checksum** | a cache or a baked image (licence) |
| Two sides that are built at the same time | **contract tests** on one file of examples (`builds-v1`, `demo-v1`) | tests against each other's code |
| The file for a browser | **capability address**, short-lived (as signed addresses of object stores) | the reference in the address: it lives a day and stands in every history |
| CAP and PACELC | as before: PostgreSQL decides who has an order, consistency first; without it nothing new begins | |

### 9. Threats (STRIDE), what is new

| | Threat | Answer |
|---|---|---|
| **S** | a provider calls itself trusted, or names a platform to get private work | trust is ours and in our database, as in ADR 0003. The poll can only widen what the owner's machine is asked to do, never what it may see |
| | an app that looks like another maker's | name and certificate on the page, `maker` stays empty. *Left over:* a name is no proof; only the registration at Google is one |
| **T** | another file in the place of the build, with a stolen API key | the signed file must be the built one, entry by entry. *Left over:* whoever has the API key can order another build, as ever |
| | a changed kit or phone image on the way | checksums in our program; nothing is taken by its name alone |
| | an APK that two programs read in two ways | the checks of ADR 0003 for archives; the package that is compared is the one that is given out, byte for byte |
| **R** | "I did not install this" | nothing about the person is kept: times of the link and of its five addresses only |
| **I** | an app in a demo looks at the home around it | Softnet: the machine reaches the open internet only. *To be measured with Linux on the Mac* |
| | an app takes the device's key, or another order's data | the key is used up before the app starts; the machine has one order in its life |
| | the address of a file gets into a log or a history | ten minutes, one file, not in our logs. *Left over:* whoever reads it on the way in that time can have the app, as whoever has the link can |
| | the customer's signing key | we never ask for it and refuse it where we see it |
| **D** | Android orders push the iPhone's away | one queue in the order of arrival, the limits for each customer count both; whether a demo goes before or behind builds is a setting (`WORKLOADS_SVC_DEMOS_WAIT`), and with `first` a build goes before them after 30 minutes. What waits for the memory of a build is not overtaken (section 4) |
| | an app that never lets go of the machine | time limit from outside, as ever |
| **E** | out of Android into the machine | expected. There is nothing more to get there |
| | out of the machine into the Mac | Apple's virtual machine, and Softnet as a program of the system, as in ADR 0001. Security patches of redroid's Android 14 stand still since May 2024: one more reason that only the machine counts |

## Not met yet

- **An M1 with 16 GB:** the trial ran on an M4 with 24 GB. The times above are its times. How an iPhone build and a demo do beside each other on 16 GB and 8 processors, 4 for each, is not measured.
- **A Mac with 8 GB:** nothing of it has run on a real one. How long it makes its image, whether macOS moves memory to the disk while a phone runs, how the owner's programs feel
  beside it, and how often macOS reports memory pressure, only such a Mac shows.
- **No Google services in the phone:** no push, no sign-in with Google, no maps, no purchases. Video inside an app may stay black (READ redroid-doc, pull request 939).
- `registered` says `unknown` until we have a key for Google's question about it.
- Whether a service that builds for others is covered by Google's words "to develop applications" has no sentence in the licence, and no lawyer has been asked.
- With `WORKLOADS_SVC_DEMOS_WAIT=first` a build can wait 30 minutes for the demos and then for what runs. That can be a phone that stays open: nobody knows when it ends,
  no phone is ended for a build, and the build says so while it waits (ADR 0003, section 6). An iPhone build fits beside one demo on 16 GB, so mostly an Android build waits like that.
- Until its program says `machines_mib`, a provider can give the place of a cancelled order to a smaller one that came later (section 4).
- Registration of a maker, a key made in the phone's browser, more than one phone, sound: later.

## Consequences

- **Order of the roll-out:** `workloads-svc`, the price, the website, `demo-gateway`, `build-gateway`; when no old pod is left, the switch; then the providers' programs. Back: the switch off. Then
  nothing new comes in, and what was taken goes on.
- Every Android build loads 140 to 830 MB through the line of a home. That is the price of the licence.
- Names that say iPhone or Mac in old fields (`minimum_ios`, `tart_image`, `mac_not_trusted`) stay. New ones say platform, machine and provider.
- The guides have to say that an app from our link and the same app from Google Play mostly have different certificates and cannot update each other.

**Status:** Accepted
