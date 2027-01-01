# Before people get the Android app

Nothing of this has been done yet. What Google asks was read on its help pages on 1 January 2027.

## The key

- **Android knows an app by its key.** Who has installed a package with one key never gets an update with another one. So the key is
  made once, before the first package leaves the house, and lasts as long as the app.
- **Who and where:** whoever is responsible for ioGrid's releases makes it, on the computer that holds ioGrid's other signing keys.
  Never on a build machine, never in this repository, never in a build that anybody can start. The password is typed, not written
  into a command. A second copy lies in another place, and somebody has opened it once to see that it works.

  ```
  keytool -genkeypair -storetype PKCS12 -keystore iogrid-android.p12 -alias iogrid -keyalg RSA -keysize 4096 -validity 20000 -dname CN=ioGrid
  ```
- **The same key in the store and on our own page.** Google makes one of its own unless we give it ours ("Change key" under app signing,
  before the first open test). With ours, a phone can go from one place to the other. What we hand in there is signed with a second
  key, the upload key, which Google can replace when it is lost.
- **Here nothing is signed.** `./gradlew assembleRelease` gives a package that no phone installs. `-Ptrial` signs it with the trial key of
  the machine: for our own phones only. Who has such a package takes it off first, and the phone then gets another number; a paid
  month comes back with its code.

## The numbers

`versionCode` and `versionName` stand in `app/build.gradle.kts`. The code grows by one with every package that leaves the house, also
for a test, and is never used twice. The name is what people read: 1.0, 1.1.

```
./gradlew bundleRelease                                  # for the store: jarsigner with the upload key
./gradlew assembleRelease -Pprocessors=arm64-v8a         # for our page: apksigner sign, then apksigner verify --print-certs
```

## What Google asks, and what is true

| Question | Answer |
|---|---|
| The account | VPN apps need one of an organisation, with a D-U-N-S number. Packages from our own page need a developer whom Google has checked too: in some countries since 30 September 2026, in all during 2027 |
| Is a VPN what the app is for? (`VpnService`) | Yes, and nothing else. The listing has to say it too, and that the computers belong to people of the network |
| Encrypted as far as the end of the tunnel? | Yes, WireGuard, from the phone to the computer it goes out at. With "Extra privacy" through two |
| Is the traffic of other apps used to earn money? | No advertisement, nothing read, changed or sold. But the owner of a computer is paid for what it carries. Say so there, before somebody asks |
| The service that goes on (`systemExempted`) | It holds the tunnel. The person switches it on, and the notification has "Disconnect" |
| Data safety: collected | The number that the app makes up (an identifier), and for each connection the computer, the time and the amount. For the app to work, encrypted on the way. The phone's address is seen and not written down |
| Data safety: shared | Nothing with advertisers or anybody who measures. The computer sees the phone's address and which servers it reaches. Cloudflare, AdGuard or Quad9 see names that are looked up, from the address of that computer |
| Sign-in for the people who check it | None. Each phone has 2 GB a month |
| Buying | Nothing in the app. It takes the code of a month from another device and does not say where to buy one |
| Two films of at most 90 seconds | The VPN in use; the page before the first connection, as far as Android's own question |

**Three things are missing in the app for it:** the page before the first connection says why Android asks, but not yet which data we get
(the number, and for each connection the computer, the time and the amount); a link to the privacy page; a link to a page where somebody
has their number deleted (Google may take the number for an account; today that goes by mail).

## The privacy page

`web/src/app/legal/mobile-privacy` speaks of the iPhone. Android needs its own, or that one both names. Different are:

- The number lies in the private folder of the app, sealed by a key of the Android Keystore, and not in the keychain. It is in no backup:
  who takes the app off has another number afterwards.
- There are no trusted Wi-Fi networks, no sign-in and no GRID balance on Android.
- Our server is to tell the phone which address it comes from, so that the app can tell whether a website sees another one. Today it
  tells the address of our own entrance, which hides the callers, so the app cannot notice that yet.
- Every quarter of an hour the app asks Cloudflare, through the VPN, which address a website sees.

## What has to be tried first

So far it ran on one kind of phone only: Android 14 on a computer of ours.

- **Phones:** a real one at all. Android 10, 12, 13, 15 and the newest. A Samsung and a Xiaomi with their battery savers, and one with
  an Intel processor (`x86_64`) if the package has that part.
- **Networks:** Wi-Fi to mobile data and back, flight mode, a hotel's page before the Wi-Fi, a network with IPv6 alone, and one
  that stops VPNs (the disguise).
- **A day in a pocket:** asleep overnight, little memory, a restart with the lock not opened yet, an update while it is on, each with and
  without "Always-on VPN" and "Block connections without VPN".
- **The home network:** whether a printer can be reached while it is on. What the newest Android asks of an app for that, we do not know.
- **The Keystore:** a restart, a changed lock, an update of Android. The number has to be the same afterwards.
