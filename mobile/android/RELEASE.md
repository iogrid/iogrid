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
- **Here nothing is signed.** `./gradlew assemblePageRelease` gives a package that no phone installs. `-Ptrial` signs it with the trial key of
  the machine: for our own phones only. Who has such a package takes it off first, and the phone then gets another number; a paid
  month comes back with its code.

## The numbers

`versionCode` and `versionName` stand in `app/build.gradle.kts`. The code grows by one with every package that leaves the house, also
for a test, and is never used twice. The name is what people read: 1.0, 1.1.

```
./gradlew bundleStoreRelease                             # for the store: jarsigner with the upload key
./gradlew assemblePageRelease -Pprocessors=arm64-v8a     # for our page: apksigner sign, then apksigner verify --print-certs
```

They are two apps with one name. The one for our page may ask Android to put its newer version in (`REQUEST_INSTALL_PACKAGES`), and Google
takes an app out of its store that does so without being a store itself: **never hand that one in there.** The other one has neither the
right nor the code, and a test sees to it.

## Our own page, without a store

`assemblePageRelease` leaves two files: the package, `app/build/outputs/apk/page/release/app-page-release-unsigned.apk`, and the list that
the app reads, `app/build/outputs/iogrid-vpn-android.json`. The list has the code of the version and the oldest Android it runs on.

1. Sign the package with the app's key, and look at it: `apksigner verify --print-certs` names our certificate.
2. Put it into the release `provider-latest` as `iogrid-vpn.apk`. Then it answers at `https://releases.iogrid.org/latest/iogrid-vpn.apk`.
3. **Only then the list**, as `iogrid-vpn-android.json`. The other way round the apps would load the old package for nothing until tomorrow.
4. The first time only: `IOGRID_ANDROID_VPN_DOWNLOAD_URL` of `web` gets that address ([RUNBOOKS.md](../../docs/RUNBOOKS.md)). Until then
   `/vpn` says "Coming".

Who has the app sees "Version 1.1 is here" the next day when he opens it, taps "Install", and Android asks him. The first time it also asks
whether this app may install apps. The VPN goes on by itself after it. A package with another key is never offered, whoever puts it there.

## What Google asks, and what is true

| Question | Answer |
|---|---|
| The account | VPN apps need one of an organisation, with a D-U-N-S number. Packages from our own page need a developer whom Google has checked too: in some countries since 30 September 2026, in all during 2027 |
| Is a VPN what the app is for? (`VpnService`) | Yes, and nothing else. The listing has to say it too, and that the computers belong to people of the network |
| Encrypted as far as the end of the tunnel? | Yes, WireGuard, from the phone to the computer it goes out at. With "Extra privacy" through two |
| Is the traffic of other apps used to earn money? | No advertisement, nothing read, changed or sold. But the owner of a computer is paid for what it carries. Say so there, before somebody asks |
| The service that goes on (`systemExempted`) | It holds the tunnel. The person switches it on, and the notification has "Disconnect" |
| Data safety: collected | The number that the app makes up (an identifier), and for each connection the computer, the time and the amount. For the app to work, encrypted on the way. The phone's address is seen and not written down; the server counts in its memory how many new numbers come from one, and forgets it about a day after the last one. The page before the first connection says the same |
| Data safety: deletion | `https://iogrid.org/vpn/delete`. It asks for the number that the app shows, needs no account, and says what goes, what stays and how long |
| The privacy page | `https://iogrid.org/legal/mobile-privacy`, for both phones. Every sentence on it has to hold for what runs: who changes what the app keeps or sends changes it too |
| Data safety: shared | Nothing with advertisers or anybody who measures. The computer sees the phone's address and which servers it reaches. Cloudflare, AdGuard or Quad9 see names that are looked up, from the address of that computer |
| Sign-in for the people who check it | None. Each phone has 2 GB a month |
| Buying | Nothing in the app. It takes the code of a month from another device and does not say where to buy one |
| Two films of at most 90 seconds | The VPN in use; the page before the first connection, as far as Android's own question |

The first page of the app and "Protection" lead to both addresses. They have to answer before the app goes to anybody: the deletion needs
the new billing and VPN services and the new way in at the edge, and then the website.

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
