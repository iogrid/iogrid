# Before people get the Android app

No package has gone out yet. What Google asks was read on its help pages on 1 January 2027.

## The keys

**Android knows an app by its key.** Who has installed a package with one key never gets an update with another one. So the key is made
once, before the first package leaves the house, and lasts as long as the app. A script makes three, on the computer that holds ioGrid's
other signing keys, and keeps them there in two places. Nobody sees their password.

| Key | What it signs | Where it lies |
|---|---|---|
| The app's | Every package that people get | There, and in the environment `android-app` of this repository, which only a tag `android-v*` reaches |
| The next one | Nothing. It takes the place of the first one when that is lost or stolen ([RUNBOOKS, section 14](../../docs/RUNBOOKS.md#14-the-key-of-the-android-app)) | There, and in the environment `android-app-next`, which only a tag `android-replace-*` reaches |
| The upload key | What we hand in at Google's store. Google can replace it | There, and in both environments |

So that computer can be lost, or GitHub, and the updates go on. Whoever may push a tag into this repository can reach both environments:
that has to stay a small circle.

`release/signer.txt` says who signs: the SHA-256 of the app's certificate, that of the next one, and the proof that the first key has
named the next one. Nothing in it is a secret. `release/signer.sh` looks with Google's own tool whether it is whole, on the pull request
that changes it and before every release: a damaged proof would come to light only on the day when it is needed. No package with another
certificate comes out of `release/sign.sh`, and the app offers a newer version only when it is signed by who signed the app itself, or by
who he has named.

**The same key in the store and on our own page.** Google makes one of its own unless we give it ours ("Change key" under app signing,
before the first open test). With ours, a phone can go from one place to the other.

**On our own machines nothing is signed.** `./gradlew assemblePageRelease` gives a package that no phone installs. `-Ptrial` signs it with the
trial key of the machine: for our own phones only. Who has such a package takes it off first, and the phone then gets another number; a
paid month comes back with its code.

## A new version: one press

`versionCode` and `versionName` stand in `app/build.gradle.kts`. The code grows by one with every package that leaves the house, also
for a test, and is never used twice. The name is what people read: 1.0, 1.1. When both are on main:

```
git tag android-v1.0 <the commit on main> && git push origin android-v1.0
```

[`android-release.yml`](../../.github/workflows/android-release.yml) does the rest, and stops before anybody gets anything when something
is not right:

1. The commit is on main, the tag says what the app says, nobody has a newer one, and `release/signer.txt` is whole.
2. It builds both apps. No key is there.
3. It signs them, and looks with Google's own tool that the certificate is the one of `release/signer.txt`.
4. The package goes into the release `android-v1.0`, and with its checksum into `provider-latest`. When our page gives exactly this package,
   **and only then**, the list `iogrid-vpn-android.json` follows. The other way round the apps would load the old package for nothing.

A job that failed or was ended half way is started again alone, as often as needed: it clears away what it has left itself.
`release/try.sh <folder with the packages>` goes the same way with keys of the moment and without GitHub.

**The first time** somebody puts `release/signer.txt` on main before it, and after it `IOGRID_ANDROID_VPN_DOWNLOAD_URL` of `web` gets
`https://releases.iogrid.org/latest/iogrid-vpn.apk` ([RUNBOOKS.md](../../docs/RUNBOOKS.md)). Until then `/vpn` says "Coming".

**The two are not the same app.** The one for our page may ask Android to put its newer version in (`REQUEST_INSTALL_PACKAGES`), and Google
takes an app out of its store that does so without being a store itself: never hand that one in there. The one for the store is the result
`android-store` of the same run. It has neither the right nor the code, and a test sees to it.

Who has the app sees "Version 1.1 is here" the next day when he opens it, taps "Install", and Android asks him. The first time it also asks
whether this app may install apps. The VPN goes on by itself after it.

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

### Five steps for somebody with a phone

For a person who has never seen us, as it is. It takes ten minutes today and two tomorrow.

> Thank you for trying ioGrid VPN. It lets your phone go online from another country. You need a phone with Android 10 or newer, and no
> account. Nothing that you do with it can break your phone, and you can remove it like any other app. When something looks wrong, take a
> picture of the screen: that is what helps us most.
>
> 1. **Get it.** Open `https://releases.iogrid.org/latest/iogrid-vpn.apk` in the browser of your phone and say yes to the download. Tap
>    the file when it is there. Your phone asks whether your browser may install apps: tap Settings, switch it on, go back, tap Install.
>    If your phone refuses, do not change anything else. Send us a picture, and you are done.
> 2. **Switch it on.** Open "ioGrid VPN", read the first page, tap Start and then Connect. Your phone asks whether the app may set up
>    a VPN: say OK. Wait until the app says "Protected".
> 3. **Look whether it is true.** Search the web for "what is my IP". The country there has to be the one that the app shows. Open two or
>    three apps that you use every day, and watch a film for a minute.
> 4. **Live with it until tomorrow.** Restart the phone once. The app is off after that: tap Connect again. Leave your Wi-Fi and come back,
>    switch flight mode on and off, and let the phone lie overnight. In the morning open the app before anything else. Does it still say
>    "Protected"?
> 5. **Take the new version.** The app says "Version 1.1 is here": tap Install, and say yes when your phone asks. Then write to
>    support@iogrid.org: the name of your phone, its Android version (Settings, About phone), and what was not as written here.

For the last step a version 1.1 goes out after the person has begun. Who wants to know it exactly looks first at "Your number" under
Protection, before and after the update: it has to be the same.
