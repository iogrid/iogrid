# ioGrid VPN for Android

Kotlin and Jetpack Compose, Android 10 and later. The VPN of [the iPhone app](../iphone/README.md) and nothing else: no wallet, no
buying, no advertisement, no library that reports to anybody.

| Folder | What is in it |
|---|---|
| `app/src/main/kotlin/io/iogrid/vpn/core` | What is no Android: the driver of a connection, the movement of the globe, the numbers. Tested without a phone |
| `…/tunnel` | The service that Android runs while the VPN is on, its notification, the tile of the quick settings, what is kept |
| `…/ui` | The screens |
| `app/src/store`, `app/src/page` | The two ways to get the app: from a store, or from our own page. Only the one from our page looks for a newer version |
| `engine` | WireGuard for Android: a thin layer over the Go code of the iPhone app |
| `release` | How a version is signed and gets onto our page, and who signs |
| `trial` | A run of the app on one of our Android phones, with pictures |

- **The driver** (`core/Driver.kt`) is `Tunnel/PacketTunnelProvider.swift` of the iPhone in Kotlin: it asks our server for a computer,
  brings WireGuard up, and finds another computer when one goes away. It knows Android only through `Wire` and `Ground`.
- **Nothing goes past the tunnel.** It takes all of IPv4 and IPv6, and names are asked through it. The sockets of the engine and our
  own calls to our server go over the phone's network (`protect`, `Web.kt`).
- **"Protected" has to be proven.** A website is asked over the tunnel whom it sees (`Web.look`, `core/Proof.kt`): the country that
  the person asked for, whatever our server says, and the tunnel has to have grown by the answer. Until then it says "Checking your
  connection". It is asked anew after each change of the place or the network, when somebody looks, and every quarter of an hour.
  `Standing` is the one word for it, and the page, the notification and the tile say that one.
  A third check waits for our server: the website must not see the address of the phone itself (`your_address`). Today our entrance
  hides the callers, so the server tells each phone the entrance's address, and this check can never say no. In the person's own
  country it is therefore the tunnel's growth alone that tells the VPN from the open internet.
- **One tunnel for as long as it is on.** While Android puts one tunnel in the place of another, the apps of the phone are in the open
  for a moment (measured: 0.3 seconds). So the tunnel always has the same address, and the engine puts the one that the computer has
  given in its place and back (`engine/inner/card.go`): another place, two computers instead of one and a new process need no other
  tunnel. Only another choice of what is blocked does, because Android sets the name servers once and for all when a tunnel is opened.
  The app says "Not protected for a moment" then.
- **Killed, it comes back.** A second small process (`tunnel/Keeper.kt`) knows of it at once and starts it again. It also has the tunnel
  open, so Android keeps it and everything ends in it, and gives it back to the new process, which looks for a computer for as long as
  it takes. Not closed without "Always-on VPN" and "Block connections without VPN" of Android: the start of the phone, an update of the
  app, and when both processes end at once. After an update it goes on by itself. When both have ended, Android's clock brings it back
  after about a minute, and so does somebody who opens the app (`BackReceiver`). Where it cannot come back, a notification says that it
  is off.
- **It looks for another computer only while that can help.** With the free part used up, with the VPN stopped by us or without
  Android's yes, it says so and waits for the person. Nothing leaves the phone meanwhile.
- **Without a store it finds its newer version itself** (`app/src/page`, `newer/Newer.kt`). Once a day, when somebody opens it, it reads
  `iogrid-vpn-android.json` on our page. A newer package is loaded, and only one that is signed by who signed the app itself, or by who he has named, is offered:
  one line with a button, and Android asks before it puts it in. The app for a store has neither this code nor the right to do it.
- **Every text can be read.** `ReadableTest` draws the pages without a phone and measures each text against its ground.
- **No account.** The phone makes up a number of its own. It lies in the app's private folder, sealed by a key of the Android
  Keystore, and no backup takes it along (`tunnel/Identity.kt`). When Android has lost that key, the phone gets another number and the
  app says so, because a paid month belongs to the number and comes back with its code. An error of the Keystore that may pass changes
  nothing.

## The same twice

Not copied but used from where the iPhone has it: the engine (`../ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo`, with the
second key's place, the way through two countries and the disguise), the shape of the land and the cities of the time zones
(`../iphone/Common/land.bin`, `zones.txt`).

Written a second time, in Kotlin: the driver, the movement of the globe, the texts. Who changes one of these on the iPhone looks here
too. `engine/main.go` stands beside `api/api-apple.go` for the same reason: that one speaks Apple's language.

## Building

Needed: Java 17, Go as `engine/go.mod` says, Android's platform 37.0, build tools 37.0.0 and NDK 27.1.

```
./gradlew testStoreDebugUnitTest testPageDebugUnitTest lintStoreDebug lintPageDebug
./gradlew assemblePageRelease -Ptrial -Pprocessors=arm64-v8a      # for a phone of ours, and for one kind of processor only
(cd engine && go vet ./inner && go test ./inner)
```

Lint and the compiler stop at each remark. With `-Ptrial` the release package is signed with the key for trials of the machine that
builds it, without it not at all. What people get, and what has to be done before: [RELEASE.md](RELEASE.md).

## Of others

The signs in `res/drawable` are [Material Symbols](https://github.com/google/material-design-icons) by Google (Apache 2.0). WireGuard is
a registered trademark of Jason A. Donenfeld.

## Trying it on one of our phones

In a folder with the package as `app.apk` and the files of `trial`:

```
iogrid build --platform android --command 'bash trial.sh' --result 'out/*' --timeout 30m
```

`out` then holds the pictures and `trial.txt`. Our phone has no device for a tunnel, so the script makes one first. On a phone opened
in the browser nobody does that yet: there the app says that this phone does not let it make a connection.

`trial.sh` is a walk through the app. `falls.sh` instead is for what goes wrong: the app killed, updated, without an answer, with the
free part used up (`stand-in.py` is our server then) and without a network. It counts what leaves the phone past the tunnel meanwhile.
`newer.sh` is for the app from our own page: it finds its next version and Android puts it in. Beside `app.apk` that needs the next package,
with the same key, as `iogrid-vpn.apk` and its list as `iogrid-vpn-android.json`.
