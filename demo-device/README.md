# demo-device

Shows an app to a visitor in a browser: one for the iPhone, and one for Android ([below](#a-phone-with-android)). What follows is about
the iPhone. It runs on a Mac, in the virtual machine that is there for one demo:
it starts a simulated iPhone, installs the app, sends the screen as H.264 and gives the visitor's touches and keys to
the phone. The other end is `demo-gateway`. The messages between them are in
[docs/contracts/demo-v1](../docs/contracts/demo-v1/README.md).

```
demo-device (Go)  --WebSocket, outwards only-->  demo-gateway  -->  the visitor's browser
   |              <- - - - - - WebRTC, when the two reach each other - - - - - ->  |
   |  xcrun simctl: start the phone, install and open the app
   +- screen (Swift): picture out of the simulator's memory -> H.264; fingers, turn -> the phone
   +- letters (Swift, runs inside the phone): the visitor's keyboard
   +- sign (Objective-C, runs inside the phone): stands in the place of every other program of the phone
```

**Why more than one language.** The program is Go, as the other end is, with the same WebSocket library: so the protocol, the
order of what a visitor does and the back-pressure are tested without a Mac. Swift and Objective-C are only what needs Apple's
frameworks. They come ready-made in the kit, or are compiled in the machine by the Xcode that is there; no built program lies in the
repository. When `screen` does not compile, the demo ends before the phone starts: the first error stands in the log, all that
the compiler said in `build/compile.txt`. The one other library is Pion, for the direct way. No telemetry.

**Ready-made programs.** To compile them takes 5 to 8 s in a new machine (Xcode 26.5, 4 processors) and 13 s on a Mac at home, as long as
it is alone: beside a phone that starts it took 49 s. So an order of our own makes them once: `bash kit.sh --programs <folder>`, and in the
machine `bash programs.sh`. It gives `programs.tar.gz`, which goes to a release of this repository, and the line for `programs.lock`:
its checksum, the sum of the sources, its address. `kit.sh` fetches that file and compares the checksum. The machine takes the programs
only when they were made from the very sources that lie beside them, with the same flags, on a macOS that is not newer; else it says why
and compiles, as it does with an empty `programs.lock`. None is ever kept from a machine that has run the app of a stranger.
After a change of `screen.swift`, `letters.swift`, `sign.m` or their flags a test says that `programs.lock` is old: make them again, or take its line out.

## The rest of the phone is closed

A visitor is a stranger, and the phone uses the internet with the address of the Mac's owner. So he gets the app and no other
program of the phone (`closed.go`).

- **Before the phone starts,** an empty file system in the memory of the machine is laid over the folder of each program that a
  person can open: Safari, Settings, Messages, Files, all of them. In it stands our sign (`sign/sign.m`) under the same name
  and with the same links. It is done from outside and once, so nothing that the visitor does can undo it.
- **When one of them cannot be covered there is no demo,** and the phone does not start: "the rest of the phone cannot be
  closed, so there is no demo". So it is when Safari and Settings are not where we look for them, as in an iOS to come.
- **A phone that never ran starts once without covers,** before anybody can see it. iOS makes the list of its programs in its first
  start and leaves out a covered folder: no link would lead to the sign then, and the visitor would not learn why nothing happens.
  An image of the machine whose phone was started once has that behind it.
  A phone that ran before and yet names no Safari, because its first start was cut short, is erased and begins anew.
- **Then iOS itself has to show it.** Before the visitor gets the phone, iOS's own list of its programs (`simctl listapps`, kept in
  `build/listapps.txt`) is compared with what was covered, and Safari is opened once: the sign has to come. A list that is not as
  we know it ends the demo too, with its words in the log. When a cover is gone later, the demo is over within half a second.
- **What he sees:** the button Home, a link that leads out of the app, "open in Safari" show a dark page: "This leads out of the
  app. In a demo you can use only the app itself. You will be back in it in a moment." After three seconds the app is back,
  as he left it. The page can leave the button Home away.
- **A link that he opens himself** (the menu of the page) reaches this app and no other: on the iPhone only when the app has declared
  its first part and no program of iOS takes it (`link.go`), on Android because the link goes to the app's package
  (`android_link.go`). It can hold a secret, so no log has it. The part `link` of both trials below shows it.
- **The phone is at Apple's head office,** the place that Xcode itself offers. An app that asks where it is hears that, and no demo
  begins without it. Where the line of the Mac ends in the internet, an app can find out like every page can: a map that is told
  no place begins with the country of that line.
- **A finger from the upper edge of the app** would bring the messages of iOS or its switches over it, and nothing would lead back.
  So no finger that moves or rests begins there (`edge.go`): it begins a little further in, and pulls what the app has there. A tap
  goes where it is, and a list goes to its top. Of two fingers iOS takes one from deeper, so on the right half of the glass a hand
  begins 130 points below its top. Which side of the glass that is depends on how the app lies, so it follows from the
  app's `UISupportedInterfaceOrientations` (on an iPhone first the list with `~iphone`):
  - When all in it are upright, only the top of the glass is closed in this way. A finger that begins in the
    outermost 10 points of its left or right side says so in iOS's own way, so a drawer opens and the page before comes back as on
    an iPhone.
  - Else the two long sides too, also when there is no list or something in it that we do not know: 35 points of each, and 60 in
    the last 175 before the corner where iOS has its switches when the app lies on that side. A drawer of the app that hears only
    a finger from the very edge (`UIScreenEdgePanGestureRecognizer`) does not open then, and a small thing in that strip cannot be
    dragged, only tapped. An app that is always upright should say so in its list.
- **What stands over the app all the same,** and the home screen when an app goes there by itself, goes away with the first touch
  that it gets. iOS writes into its log which of its windows gets a touch; that line, without a place or a letter, is all that is
  read of it. Only a question of iOS to the visitor and a page that iOS opens for the app may stay (`mayStay` in `edge.go`); every
  other window brings the app back.
- **When the app has ended** the home screen is there. Nothing of the visitor goes to it, only `restart`.
- **What stays:** Spotlight, of which the home screen is made, without its way to the net (`services.go`); the program that
  draws the background; the hidden programs whose links do not lead out of the app (one that takes links and is not named in
  `closed.go` is covered too); what iOS shows inside of an app, as the photo picker; and the page of the web that an app can open inside itself,
  also to sign in, which has no field for an address. The list of a demo is in `build/closed.txt`.
- **What the app itself may reach** is not limited here. It speaks to the internet from the line of the Mac: every server that the
  app or a page in it calls sees the address of that line, and a page of the web inside the app can lead on to any other page.
- **It needs `sudo` without a password** for `mount_tmpfs`, as the machine of an order has it. On a Mac of your own the covers stay
  until the Mac starts again, or until `sudo umount` takes them away.

## What it does

1. It connects and says `hello` at once. The visitor sees how far it is, and the key is used up before the app, which is not
   ours, runs on this machine.
2. It covers the phone's other programs, starts the newest plain iPhone, installs the app and opens it once. iOS keeps all
   processors busy for a minute after its start, so nothing waits that need not: the screen program opens and the app is
   installed while iOS still starts.
   **How long the visitor waits** from the order to the first picture (Xcode 26.5, macOS 26, 4 processors, with the shared
   cache of iOS): 60 s with a phone that was started once; 219 s on a new machine, where the unseen first start takes 168 s of
   it; 125 s with a new phone on a machine that has started another one before (87 s). Making the cache takes 75 s more, and
   without it the first start takes 422 s.
   So the image of the machine should hold the shared cache (`simctl runtime dyld_shared_cache update --all`) and the plain
   iPhone of the newest iOS, started once without covers, left alone until the machine rests, and shut down.
   The screen program sends one blank picture through GPU and encoder at its start and throws it away, because the first
   one takes some seconds.
3. When the app is open, `running` and the pictures come. It does not wait until the phone has done all of its own work after
   a start: that takes 90 s and more, and touches were as quick before it was over.
   Open means that something is on the glass. iOS can start an app and not show it: when the app ends under a page that iOS
   has laid over it (the photo picker's "Learn more"), iOS starts it again by itself and then takes away what it is shown in. The
   glass stays black, and no touch gets to the app until it is ended once more. So `restart` ends the app, gives iOS 0.8 s, and
   starts it. After a start and after each `restart` the state stays `launching` until something has been there for a second. After
   2 s of black the app is started once again (at the first start it is only brought to the front: an app may need that long), after
   2 more it is brought to the front, and after the last 2 he hears `app_stopped`, for which the page says how to start it again.
   When it comes later, he hears `running`.
4. It ends with exit code 0 when the relay closes with 1000 or answers 410, and by itself 60 s after `DEMO_SECONDS`.
   A phone has no time limit: for it `build-gateway` writes two years there, 63072000.

A line to the relay that breaks ends nothing (`line.go`, `internal/line`; [the contract](../docs/contracts/demo-v1/README.md#a-line-that-breaks)).
The program connects again, for as long as it runs, with a key that it has made itself and keeps in its memory only. It runs until its order
ends. Only when it had no connection at all for 24 hours it ends itself: then its Mac is offline, and nobody could tell it that the order is over.

- **Pictures:** 800 x 1744, 30 a second while something moves, none while nothing does. A key frame only when somebody asks.
- **Slow connection:** a picture that has waited half a second is dropped, with all others up to the next key frame. So after
  a gap the first picture is always a key frame of what is now. The bits go down to 70 %, and slowly up again. While pictures go
  out, and for 5 s after, a ping of the relay has no other answer than them: one that does not get into a full line would end it.
- **The direct way** (`internal/direct`, `ways.go`; [the contract](../docs/contracts/demo-v1/README.md#the-direct-way)). When the visitor
  wants it, this machine and his browser look for each other with STUN, through what their routers let out anyway: no port is
  opened, nobody else can come, and there is no server in between. From then on both get the same pictures, and when he sees the
  direct ones the relay gets none. It counts what goes directly and says so to the relay.
  - It ends when he leaves, when the relay says so or is lost, when nothing comes from him for 0.5 s, and when he sends what is
    not in the contract. The pictures come through the relay again then, from a key frame on, and his finger is lifted.
  - When only his network is another one, the connection waits for him for 30 s and goes on over the new one.
  - The rate follows what his browser says about each packet, ten times a second (`line.go`): 200 to 6000 kbit/s. What is lost goes out again
    before he asks for it (`film.go`).
  - The encoder makes Constrained Baseline since then, for both ways: High is not in every browser's WebRTC.
  - **`DEMO_DIRECT=off`** in the environment switches it off, for an owner who does not want that a visitor's browser learns the
    address of his line. Unset or `on` is on; any other word is off.
  - `internal/visitor` is the other end for tests and trials. `internal/made-up-device` is a device without a phone: it plays a
    recording, for the tests with a browser.
- **What is typed** goes through a program inside the phone (`letters/letters.swift`), one thing after the other, so no
  letter can overtake another. Letters go in as from a keyboard that sends Unicode: every script in the same way, capital
  letters without a key that is held, and quotes and dashes stay as they were typed. Enter, delete, tab, escape and the arrows
  are real keys. Not by the clipboard: iOS puts blanks around what is pasted beside a word, so "straße" became "stra ß e".
  When that program never ran, keys go in from outside and the rest is pasted. When it does not answer for 30 s it is ended and
  started again for what comes next: the text that it had is not typed a second time, because nobody knows how much of it is there.
- **The keyboard of glass** comes with a tap on a field and stays while letters are typed. The phone also has a
  keyboard at a cable, and with its enter or delete iOS takes the one of glass away, as an iPhone does. The next letter
  brings it back.
- **The time** (`zone.go`; [the contract](../docs/contracts/demo-v1/README.md#the-time-of-the-visitor)) is that of the visitor: his page says its
  time zone, mostly before the phone starts. A simulated iPhone follows the zone of its Mac within seconds, the clock at the top and the apps, also
  while it runs (measured with iOS 26.5). So this machine gets it, with `sudo ln` on `/etc/localtime`. Android gets it as from its settings
  (`cmd alarm set-timezone`). Only a name from the zone files is taken, for it comes from a stranger and ends in a command. What the page says again
  changes nothing: a zone that the owner has chosen on his Android phone stays until the next opening.
- **The phone's own work:** the service that looks for faces in the sample photos is switched off before the phone starts
  (`services.go`): it took three of the four processors. So are the two that ask the net for the phone's search. All others stay on.
- **Keychain:** an app that was built with `CODE_SIGNING_ALLOWED=NO` lacks the rights that the keychain asks for
  (error -34018). `internal/rights` writes them into the program and signs it with the local signature. No certificate
  and no account is involved. An app that Xcode has signed has them already and stays as it is.
- **The log** can be read by the maker of the app. No text, key or place of a touch goes into it, only their number.

**Not there:** the message `keyboard` is never sent; the keyboard of glass is part of the picture instead. To know
that a text field is in use, code has to be loaded into the visitor's app or a test runner attached to it (tapflow has done
both), and we do neither. No sound.

## A phone with Android

When `DEMO_APP` ends in `.apk` the same program shows it on a phone with Android 14. That is a container in a Linux machine for Android
orders ([ADR 0007](../docs/adr/0007-android-builds-and-demos.md)); the Docker image `iogrid-android-phone:14` is there already. The messages, the direct way, the pace of the
pictures and the queue of what a visitor does are the same (`android.go`).

```
demo-device (Go)
   |  docker, adb: start the phone, close it, install and open the app        (internal/android)
   +- H.264 or JPEG, made here from the pictures                              (internal/paint, internal/h264)
   +- phone.apk in the phone: Eye gives the picture and takes the fingers;     (android/)
   |                          Sign and Home stand in the place of what is closed
   +- inside in the phone: becomes its first process, and proves that it is closed  (cmd/inside)
```

- **No encoder in Android.** It has none without a graphics card here, so `Eye` writes each picture as it is into a file that both sides
  have in their memory. This program encodes it with OpenH264, a file beside it that is opened at run time. A page that asks for
  JPEG gets that, at most 10 a second.
- **The container is no border,** the virtual machine is. So the key is used up before the app is in the phone, as for an iPhone, and an app
  is kept from what would lead into the machine (`internal/android/close.go`): adb, which has no password here, through every address of the
  phone; every service of the machine; and the sockets that go past the network, which `inside` takes from Android's first process and so
  from all that comes from it. **Then it is tried from the place of an app. When anything answers there is no demo,** and the phone ends.
- **The rest of the phone** (`internal/android/rest.go`): every program with an icon, a home screen, settings, web pages or a telephone is
  switched off, but the one that picks files. Messages and switches cannot be pulled down. What leads out of the app, a link too, shows
  our sign for three seconds, and the app is back. Android itself is asked afterwards who would open each of these; another answer than
  ours ends the demo. When something else has the glass all the same, the app is brought back.
- **Back** is a button of the page, home does nothing. Letters go in as keys; other scripts, and texts of more than 200 letters, through
  the clipboard. A field that takes no paste does not take those.
- **An app has to have** code for `arm64-v8a`, or none of its own. An unsigned one is signed in the machine with a key that is thrown away (for a phone that stays: kept in its data). What
  Android refuses is said in a sentence. **There are no Google Play services,** no camera, no sensors; a film inside an app can stay black.
- **`iogrid-phone`** (`cmd/iogrid-phone`, [the contract](../docs/contracts/builds-v1/README.md), section 5) is the same phone for the tests of
  an order: `start`, `picture`, `film start`, `film stop`, `stop`. It is closed in the same way, but nothing is switched off in it.

**What was measured, and what not** (25 December 2026): the tests run against a made-up phone (`internal/android/madeup`), the encoder and the
rule for the sockets are real. On a real phone nothing of this has run yet; `try/android` is made for that.

## The phone of its owner

With `DEMO_HOME=1` and `DEMO_APPS` in the order ([the contract](../docs/contracts/demo-v1/README.md#the-phone-of-its-owner)) nothing of the phone is closed: it begins at its
home screen with all apps of the list, Home and Back work, and settings, browser and photos are his (`whole.go`, for Android `internal/android/whole.go`, for the iPhone `iphone_whole.go`). Everybody else gets the
one app, as above. `newWhole` reads the two words once, at the start, and refuses an order that says it only by half: a locked phone has no path that opens it.
What keeps an app from the machine (adb, its services, the sockets) is the same for both.

- **Without any app** the list is `[]`, and the ending of `DEMO_APP` says which kind of phone it is: there is no such file. The phone opens, is saved and comes back as with apps.
- **Apps** go in one after the other, and one that the phone does not take ends nothing: the log says which and why, and the service hears `not_installed` for its card.
  An Android phone has them in its data, so only a file that is another one than there is installed again. One that is gone at the end, because he has removed
  it on the phone, is `removed`. A phone that ends before each app has had its turn reports none: what is not there yet nobody has removed.
- **An Android phone has a size** (`DEMO_SIZE`, `internal/android/size.go`), and may come back in another one. A phone has 4 by 4 icons on its home screen in each size. As a tablet
  it has 6 by 5, and the launcher keeps a list of its own for that, which has none of their apps at first (measured on 27 December 2026 with `SHORT=sizes`, `try/stay/sizes.go`). So the division goes with the data beside the names of the apps that have got their icon, and in another one they get it again (`icons.go`).
  The launcher of a phone that was a tablet would take a third list, with Android's own icons in it, so before Android starts it gets the word that it had before.
- **An iPhone has a size**, too (`iphone_size.go`): each word is another simulated one, small an iPhone SE, normal the plain iPhone, large a Pro Max and tablet an iPad. Xcode has
  no small one ready, so the program makes it, in a moment. A Mac whose Xcode cannot make it opens the usual one, and the page says so. What is kept are folders, and the next
  opening lays them into the other model. An iPad arranges its home screen in another way, so the two lists go side by side (`home-screen`, `home-screen-tablet`), and whoever
  has got an app while the phone was the other kind finds it on both.
- **An iPad has windows** (iPadOS 26.5, measured with `SHORT=sizes`). An app that is made for the iPhone alone opens in one, about as wide as four fifths of the glass. The first press of Home
  moves it aside, where it goes on, and the second one takes it off the glass; that is how Apple has it, and its owner can choose full screens in the settings. Somebody who
  opens the home screen by its name only ever moves it aside. So at the end of a visit the program presses the button until every app is at rest (`allLeave`): many write
  only then what was done last.
- **A phone that was locked** in its last opening has programs of Android switched off in its data. Our own app in it is the sign for that: then all that we have switched off is
  switched on again, and our app goes last, so a phone that is cut off in the middle does the same at its next opening. What its owner switches off himself stays so.
- **How an Android looks** is `android/look`: round icons of one kind, a wallpaper that `Wallpaper.java` draws, the time and the date where a bar for searching was, full
  battery and the usual sign for the internet, home and back with a finger from the edges. No program is changed or added for it, and none can be asked for it: `look.sh` makes a
  small file for each program of Android that looks different, with pictures, names and numbers that Android lays over those of its own (runtime resource overlays), and `style.go`
  puts them among the files of its system before it starts. So a phone that is kept has the look at its next opening. Two things of it get into its data. One is the row of icons
  below the pages, because the camera in it leads nowhere: `icons.go` says what comes in its place, and leaves alone what its owner has moved. The other is home and back with a
  finger, which Android keeps as its setting; they can choose the three buttons again, and that stays. So from a kit without these files a new phone looks as before, and a kept
  phone has the old pictures again, but keeps the new row and the finger. A tablet has a wallpaper of its own form, because Android's own one for tablets would go before the
  other, and the same four icons stand in the middle of its row of six (`default_workspace_6x5.xml`). A visitor who sees one app gets only the clean signs at the top, and the phone of a customer's test (`iogrid-phone`) nothing of all this.
- **An iPhone** has no covers over the programs of iOS, no page that something was closed, and no closed edge: what an earlier phone on this machine has laid over
  them is taken away first. The program never opens an app in it, also not after a restart: what it has in front is the home screen. When its owner switches it off,
  the visit ends in order. This was tried with a made-up iPhone only (26 December 2026); the trial for a Mac is `WHOLE=1` of `try/stay`.
- **A link** can be the address of a web page here: `hello` says `"browser":true`, and iOS or Android opens it as if its owner had tapped it. A phone that is locked to
  its app says nothing and refuses it. `env WHOLE=1 WEB=1 bash stay.sh` of `try/stay` tries that on a real phone, together with a long address that is pasted into the
  browser. With iOS 26.5 the link has opened Safari and was asked for whole (26 December 2026); the pasted address, and Android, are not proven yet.
- **At the end of an iPhone** the home screen comes to the front and iOS is asked, by its own log, which apps still run: the last one gets the time to write down what it has,
  as on a phone in the hand. That log is read from before the owner gets the phone, or an app that he opened first would be missed.

- **What is on the glass now** (`still.go`; [the contract](../docs/contracts/demo-v1/README.md#what-is-on-the-glass-now)) is for a program that uses the phone. On Android the picture is
  the newest one of the film, before it is packed (`internal/paint/still.go`); of an iPhone it is a screenshot by `simctl`. Both are made smaller here. The texts of an Android come from `Reader.java` through Android's own
  accessibility service, and `internal/android/texts.go` makes of them what a person would read and press. It hands on all windows that lie above the app, and `covers.go` leaves out what they or the keyboard
  hide. One question at a time, beside the film and the fingers.
- **The key `clear`** is Ctrl+A and Delete, as from a keyboard on a cable: only on Android, and only a program sends it.

## A phone that stays

The machine under a phone is new each time. When the order has `PHONE_DATA_URL` and `PHONE_KEY`, the phone's data comes from the service before
the start and goes back at the end ([ADR 0008](../docs/adr/0008-phones-that-stay.md), [the contract](../docs/contracts/phones-v1/README.md)). Without them
nothing of this happens: the phone is there for one visit. `stay.go` says when, `internal/keep` how, and `android.go` and `iphone_stay.go` do it with
their phone.

**When it is saved.**

- **At the end of the visit,** whenever the app was open: the app leaves the glass, the phone ends in order, the data is packed and sent, and only then
  the service hears `done`. Touched or not: an app that starts may renew its sign-in, and the old one is then worth nothing.
  - Many apps write only when they leave the glass, some ask for more time for that, and on a busy Mac iOS told an app 5 s late that it has left.
    So no fixed time is right, and the phone says itself when the app is at rest: iOS in its log (`Suspending task.`, for the app's process), Android
    in its list of activities (`STOPPED`). When that does not come within a minute, or 30 s with Android, the log says what may be missing. On the phone of its owner that goes for all apps that were on the glass. Those of iOS itself get 10 s at most, and one that iOS never shows to a person (`SBAppTags`: `hidden`) none: iOS says of the program that draws the widgets, too, that it is in the foreground.
  - On a busy Mac an iPhone was off before iOS had written the settings of the last seconds down. So the app ends next, then iOS has to write
    them, and we wait for it.
  - iOS's keeper of settings (`cfprefsd`) does not always write when it is told to end: seen twice on real Macs, once in 94 rounds of a trial. So
    iOS is asked for the settings of each app before that, for 5 s at most, and what its files still lack when the phone is off is put in.
  - What the visitor touches and then closes the phone at once gets a second to reach the app.
- **Every 5 minutes while the visitor uses it** (the service says how often), if he has touched it since the last time. All is copied while the phone
  goes on, then the phone stands still and only what has changed is copied again, then it goes on and the copy is packed. That save goes out with
  at most 4 Mbit/s, so the picture keeps the line. A save in use is what a phone holds whose battery is taken out in that moment: files and
  databases are whole, but what an app had only in its memory is not in it. iOS has the newest settings of an app (`UserDefaults`) in the memory of
  one program and writes them down up to 14 s later. So such a save waits until nobody has touched the iPhone for 30 s, for a minute at most; when he
  touches it without a pause, the save after it is made in any case. An iPhone stands still
  for a second at most: a copy that needs longer is given up, the next one may take 2 s, and one after that 4 s. After that there is only the save at the end.
- **At `SIGTERM`** at once as in use, without waiting for anything, because nobody says how much time there is; and then in order, as at the end of
  each visit, which needs 5 to 19 s on an iPhone. When the time was only enough for the first, the service hears no `done`, and that one counts.
- **When the machine vanishes** the last save counts, so up to 5 minutes are lost, on an iPhone one more.

**What is in it for Android** (recipe `android-1`): all of `/data` with owners, rights, security labels and times, but caches and what Android makes again
(`recipes.go`); beside it the key of an app that nobody has signed, else the next opening could not install it over the data. The app itself comes with
the order each time. An app with another signature than the one in the data is refused with a sentence; an older version of the same app is taken.

**What is in it for an iPhone** (recipe `iphone-1`): the keychain of the phone, the folder of the app, and the folders that it shares with other apps of
its maker, by their names; without `Library/Caches` and `tmp`, which iOS itself empties. Not the permissions that the app was given (camera, notifications), no
photos and nothing of Safari. The iPhone under it is another one each time. The keychain goes in while the phone is off, because iOS holds it open
afterwards; the rest when the app is installed, before it is opened for the first time and while the phone stands still, so that no widget of the app
goes on beside it. iOS's keeper of settings begins anew then, for it would go on with those that it has read before. The phone of its owner (recipe `iphone-2`) has the same for each of his apps, for Safari and for the files on this iPhone, and what belongs to
the phone itself: the order of its home screen, its settings, bookmarks, photos, answers to the questions of apps, contacts and calendar. A phone that was kept in
that way stays so when it is locked again, and carries along what it does not show; an app that is not in the order any more loses its data.
So an opening needs no second start of the phone. All programs of a simulated iPhone are children of its `launchd_sim`: that they stand
still is a `SIGSTOP` for each. macOS does not say of a file that a program wrote into it through its memory, so at a standstill a file that looks
unchanged is compared with its copy. A shared folder that the next version of the app does not have any more is dropped, and the log says so.

**What a package may do.** It comes back from a store, and the apps in it are of strangers, so nothing in it is believed: a checksum over all of it is
checked before anything of it is used; its size, the number of things and each path are limited; no path and no link leads out of the phone's
folder; there are no devices, and only the attributes that the phone itself needs. It is unpacked beside the phone's folder and takes its place in one step.
Only for Android the packing and unpacking runs as root, as a second start of this program (`demo-device keep`), and it ends as soon as the first one does.
The files of a simulated iPhone belong to the user of the Mac, who has no more rights for this than for the rest.

**What can go wrong,** and the word of the contract for it: the data does not come out as it was, or Android does not start with it (`unreadable`); it is of
another system (`other_system`); it is too large (`too_large`); it could not be packed or sent (`not_packed`, `not_sent`). In each of them the
versions before stay as they are, and the service decides which one is next.

## Checks

| | |
|---|---|
| `bash check.sh` | everything that needs no Mac and no phone, with stand-ins for Apple's programs and for a phone with Android |
| `bash kit.sh kit.tar.gz` | the kit for `BUILD_GATEWAY_DEMO_KIT`, on Linux |
| `bash kit.sh --try <folder>`, then on a Mac `bash try.sh` | the whole device with a small app against a stand-in for relay and visitor: start, every way out of the app that we know, what iOS shows inside of an app (pickers, print, Look Up, sign-in), the links of the programs that stay, touch to picture, text in many scripts, typing while all processors are busy, a page of the web in the app, two fingers, turning, pictures a second, the same directly (seconds until the first picture, touch to picture beside the way through the relay, back, and whether the STUN servers tell the machine its outer address; both ends are on that Mac, so nothing about a line), a slow visitor, a slow line, the end of the encoder, JPEG, restart, ten minutes with the memory of our programs, a second start, and our own app when it lies there as `own.app.tar.gz`. The app starts afresh for each of them; where an answer is missing for 5 s, `build/look/` has what app, keyboard and home screen did then. Lines that begin with `VERDICT:` say how it went. `PARTS="touch direct"` in front takes only these parts. Before that our programs are compiled and linked with the product's own call, and the covers are laid and taken away once (`mac_test.go`; alone: `bash try.sh prepare`). When the visitor cannot get the phone, the steps follow that need no screen program. Results in `build/results.json`; the exit code is 1 when something is wrong or too slow. As an order of a build: `bash try.sh \|\| true`, because results only come back from a command that ends with 0 |
| `bash kit-android.sh kit.tar.gz` | the kit for `BUILD_GATEWAY_DEMO_KIT_ANDROID`, on Linux for Intel with a JDK. With `--phone` it makes `iogrid-phone` with its files, for the machines |
| `bash lab.sh`, or with a few words of one visit | how smooth it is: this program with its real encoder, `demo-gateway`, the page's own code and headless Chromium over a pretended line (`internal/pretend`), 14 visits in six minutes. A row for each: how old the pictures are, how long a finger takes, the gaps, and what happens when the network changes. Linux, Node and the Chromium of `web/`; it needs `demo-gateway`'s Go as well |
| `TRIAL=1 bash check.sh -run AndroidTrial .` | the trial below against the made-up phone, two minutes |
| `bash kit-android.sh --try <folder>`, then in a Debian 13 machine for arm64 `bash try.sh` | the whole demo with a small app against a stand-in for relay and visitor, and then `iogrid-phone`: start, touch to picture, text in several scripts, the edges of the glass, the ways out of the app, what the app reaches of the machine, turning, a page inside the app, pictures a second, a crash. Lines that begin with `WRONG` say what is; numbers, pictures and films are in `build/` |
| `TRIAL=1 bash check.sh -run StayTrial .` | the next two against the made-up phones, four minutes |
| `env WHOLE=1 SHORT=agent WEB=1 bash stay.sh`, in the folders of the next two | a program uses the phone with our tool `iogrid phone`, which the kit puts beside the trial: looks, taps by a text, types, opens an app and a web page by its name, pauses. It says how long a tap and a look take |
| `bash kit-android.sh --stay <folder>`, then in a Debian 13 machine for arm64 `bash stay.sh` | a phone that stays, against a stand-in for the service: an app that keeps a sign-in, a database and a count is opened, saved in use and at the end, and opened again in a phone that is new; the machine vanishes; the program is ended; the next version of the app and the one before it; data that is broken; an app without a signature. Each case prints `GOOD` or `BAD`. The phone's data lies in `out/phone.data`: beside `stay.sh` in the next machine, it is the first phone that is opened there |
| `bash kit.sh --stay <folder>`, then on a Mac in a machine for one order `bash stay.sh` | the same cases with an iPhone. The app keeps things in the keychain, a setting, a file, a shared folder, a database and a file in its memory, and writes without a pause, so that a copy that is not of one moment is seen. For each new machine all that was in the iPhone of the machine at first is laid back, so an opening takes as long as in a new one: only for a machine that is thrown away. `env SHORT=1 bash stay.sh`: three openings only |
