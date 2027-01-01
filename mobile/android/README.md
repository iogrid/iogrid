# ioGrid VPN for Android

Kotlin and Jetpack Compose, Android 10 and later. The VPN of [the iPhone app](../iphone/README.md) and nothing else: no wallet, no
buying, no advertisement, no library that reports to anybody.

| Folder | What is in it |
|---|---|
| `app/src/main/kotlin/io/iogrid/vpn/core` | What is no Android: the driver of a connection, the movement of the globe, the numbers. Tested without a phone |
| `…/tunnel` | The service that Android runs while the VPN is on, its notification, the tile of the quick settings, what is kept |
| `…/ui` | The screens |
| `engine` | WireGuard for Android: a thin layer over the Go code of the iPhone app |
| `trial` | A run of the app on one of our Android phones, with pictures |

- **The driver** (`core/Driver.kt`) is `Tunnel/PacketTunnelProvider.swift` of the iPhone in Kotlin: it asks our server for a computer,
  brings WireGuard up, and finds another computer when one goes away. It knows Android only through `Wire` and `Ground`.
- **Nothing goes past the tunnel.** It takes all of IPv4 and IPv6, and names are asked through it. The sockets of the engine and our
  own calls to our server go over the phone's network (`protect`, `Web.kt`).
- **"Protected" has to be proven.** A website is asked over the tunnel whom it sees (`Web.look`, `core/Proof.kt`): the country that
  the person asked for, whatever our server says, another address than that of the phone itself, and the tunnel has to have grown by
  the answer. Until then it says "Checking your connection". It is asked anew after each change of the place or the network, when
  somebody looks, and every quarter of an hour. `Standing` is the one word for it, and the page, the notification and the tile say
  that one.
- **Killed, it comes back.** A second small process (`tunnel/Keeper.kt`) knows of it at once and starts it again. It also has the tunnel
  open, so Android keeps it and everything ends in it until the new process has its own. That one opens a tunnel without an exit first
  and then looks for a computer, for as long as it takes. Not closed without "Always-on VPN" and "Block connections without VPN" of
  Android: the start of the phone, an update of the app, and when both processes end at once.
- **Every text can be read.** `ReadableTest` draws the pages without a phone and measures each text against its ground.
- **No account.** The phone makes up a number of its own. It lies in the app's private folder, sealed by a key of the Android
  Keystore, and no backup takes it along (`tunnel/Identity.kt`).

## The same twice

Not copied but used from where the iPhone has it: the engine (`../ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo`, with the
second key's place, the way through two countries and the disguise), the shape of the land and the cities of the time zones
(`../iphone/Common/land.bin`, `zones.txt`).

Written a second time, in Kotlin: the driver, the movement of the globe, the texts. Who changes one of these on the iPhone looks here
too. `engine/main.go` stands beside `api-apple.go` for the same reason: that one speaks Apple's language.

## Building

Needed: Java 17, Go as `engine/go.mod` says, Android's platform 37.0, build tools 37.0.0 and NDK 27.1.

```
./gradlew testDebugUnitTest lintDebug assembleDebug
./gradlew assembleRelease -Pprocessors=arm64-v8a      # for one kind of phone only
(cd engine && go vet ./inner && go test ./inner)
```

Lint and the compiler stop at each remark. The release package is signed with the key for trials of the machine that builds it. What
people get is signed elsewhere.

## Of others

The signs in `res/drawable` are [Material Symbols](https://github.com/google/material-design-icons) by Google (Apache 2.0). WireGuard is
a registered trademark of Jason A. Donenfeld.

## Trying it on one of our phones

In a folder with the package as `app.apk` and the two files of `trial`:

```
iogrid build --platform android --command 'bash trial.sh' --result 'out/*' --timeout 30m
```

`out` then holds the pictures and `trial.txt`. Our phone has no device for a tunnel, so the script makes one first. On a phone opened
in the browser nobody does that yet: there the app says that this phone does not let it make a connection.
