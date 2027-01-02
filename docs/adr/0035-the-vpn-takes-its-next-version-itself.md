# ADR 0035 — The VPN of a Mac takes its next version by itself

Date: 2027-01-02. Refs #1218. Builds on [ADR 0012](./0012-a-mac-gets-new-versions-from-us.md) (how a Mac gets a version),
[ADR 0029](./0029-a-linux-computer-updates-itself.md) (our list and its signature) and [ADR 0032](./0032-the-vpn-for-a-computer.md) (the VPN for a computer).

## Context

Everybody can install the VPN for the Mac alone, without an account and without the rest of ioGrid. Nothing on such a Mac gets a new
version, so a repair reaches nobody there. The updater of the whole ioGrid is `iogridd` under a second name: to share it would bring the
program that works for customers onto a Mac whose owner only wants a VPN.

## Decision

1. **The VPN's own service does it, with the checks of the whole ioGrid in the same order.** No second job, no new account, no installer
   that runs. It is a small part in Go (`vpn/computer/release.go`, `update.go`, `handover.go`), and its tests have the cases of the one in Rust.
   *Pattern: two implementations of one protocol, kept equal by the same cases; the bounded contexts of ADR 0032 stay apart.*
2. **Before anything is taken over, each of these has to be right:** there is room; the version is higher than the one that runs; the list is
   signed by us and is the list of this version; macOS says that the package is as our team has signed it, byte for byte, and accepted by
   Apple; the program and the app in it have our name and our team; the program runs here and says this version. It is loaded into a folder
   that only the system can open, and its program runs for the first time when all the rest is right. *Pattern: defence in depth, fail closed.*
   macOS answers for the package only in words, and the name in a certificate, which its maker chooses, stands among them. So each of the
   three lines that count may be there once, and a second one is a no. And nothing but the program and the app is taken out of the package,
   because only for these two codesign has said yes: the script that takes the VPN away, which the menu runs as the system, comes out of the new
   program, and nobody but the system can write to what has come. *Pattern: a wrong yes at one gate opens nothing at the next.*
3. **The list is the one of the whole version, `iogridd.json` ([ADR 0029](./0029-a-linux-computer-updates-itself.md)), as it is, and nothing more
   is signed.** Our signature over it says that the version may come by itself. What is in the package the package says: the list is made with the
   tag, and the package has its last bytes only when Apple has accepted it, an hour or more later. Until both are there nothing happens. The
   newest list is asked only for a number; everything else comes from the address of that version. *Pattern: one source of truth for what is out;
   the artefact carries the proof of its own content.*
4. **Not everybody at once.** The first look is at a moment by chance within four hours, and each next one two to six hours later. What we have
   not signed, or what did not work here, is tried again after a day. *Pattern: jitter.*
5. **The process stays and becomes the next program** (`exec`), so launchd's one job goes on. The program on the disk stays the old one until
   the new one works. Whatever happens before that, a crash or a power cut, leads back to the old one without anybody doing anything.
   *Pattern: a write-ahead journal, with the rename as the commit.*
6. **The old version decides whether the new one works.** It leaves a child behind, the guard, which asks the new service for its status as
   the menu does. When that has said the right version for ten seconds, with the VPN on again if it was on, and it has run for three minutes without ending, the guard puts the program into its place:
   a version that ends sooner each time would never come to its first look, and so never to its repair.
   When it has not within a minute the guard ends it, and launchd starts the old one. *Pattern: a supervisor with a deadline.*
7. **Nothing leaves the Mac past the VPN meanwhile.** The firewall closes before the change and stays closed until the tunnel of the new version, or
   of the old one again, is there, for 90 seconds at most. Then the rules of ADR 0032 hold again: a computer whose VPN cannot be had gets its own internet back, and says so.
8. **Never in the middle of something:** not while somebody switches it on, changes the place or enters the code of a month.
9. **On a Mac with the whole ioGrid its updater leads and the VPN follows.** The VPN never looks for the newest there. It takes the version that
   `iogridd` runs, through the same checks, once that one has run for 15 minutes and reached our server: by then its updater has either kept it
   or gone back. So the app that both bring is changed once. An `iogridd` that is in no account gets no versions from our server, and then the VPN
   asks for itself. *Pattern: leader and follower.*
10. **What belongs to a version beside its program comes after it works:** the line for launchd and the script that takes the VPN away, both out of the program, and the app. An app that
    somebody has thrown away does not come back, and a file that somebody has locked in it stops nothing. When one of these fails the VPN works all the same, and the log says it.
11. **The menu says the version, and "Updated" for a minute** the first time somebody opens it afterwards. It asks nothing.

## What is measured

On macOS 15.7.7 (arm64), on a machine that is thrown away, with the live VPN, by [`updates-on-a-mac.sh`](../../vpn/test/updates-on-a-mac.sh). The
versions were made there and their lists signed with a key made for the trial. What Apple signs was tried with the package that people have:

| What | Result |
|---|---|
| The published package, asked with macOS's own tools | a program with our team takes it, one with another team does not |
| The same with one byte changed, in the table, in each page, in what is installed, in the scripts; and packed again with another script in it | macOS says "package is invalid" and unpacks nothing, so the VPN does not take it |
| The list is signed, and the package is not there yet | the VPN looks again a few hours later |
| An older package of ours under a new address, one without an end, a list signed with another key, one that is not signed yet, an older version as the newest, an older list of ours under a new address, a package of another team | each refused, and the VPN stays on |
| Nobody answers, or the line breaks in the middle | the same |
| No room, or the disk is full in the middle | the same. What had come is gone, and the VPN can be switched off |
| A new version that ends at once | the old one is back and on again within a second |
| One that runs and says nothing | the old one is back after a minute, and on four seconds later. Until then nothing leaves the Mac |
| One that works and ends after 15 seconds, each time | the old one is back and on again within a second after it has ended, and the next try is a day later. Nothing leaves the Mac. Without the three minutes it got the place, and the VPN stayed off |
| The power goes while the package comes, or while the new one shows that it works | the old one runs, the VPN is off as after every restart, and nothing of the new one is left |
| The next version, with the VPN off | it goes on, off as before, with the new app and the script that takes it away |
| The next version, with the VPN on | a website does not answer for 0.3 s, and never sees the own address. The same place as before |
| Somebody has locked a file in the app | the next versions come all the same, and the VPN can be taken away. What a link in there leads to stays locked |
| Beside the whole ioGrid | the VPN waits until that one has run for 15 minutes, goes to its version, and never asks for the newest |
| The VPN taken away afterwards | no file is left |

For the power cut both programs were ended at once and the number of the system's start was changed; nobody has pulled a plug. In the place of the
whole ioGrid stood a small program that answers as it does. Not tried: a Mac with an Intel processor, other versions of macOS, and a release that our signing service has signed.

## What somebody could do

| Who has | can | cannot |
|---|---|---|
| our download server, the releases, or the network | hold updates back; serve another file, which is refused | run anything of his, or bring an older version |
| the signing key of our lists alone | say that a version is out | run anything of his: Apple and our team are asked as well |
| our name at Apple alone | sign a package | put it where these Macs look. With the releases too he can: to the Macs with the whole ioGrid for a version that they are told to take, to these for one whose list we have signed |
| our signing service | everything, as with the whole ioGrid | |
| the account of `iogridd` on a Mac with both | keep the VPN at its version, or send it to a genuine, newer one that we have signed | name an address or a file |
| a program of the person at the screen | switch the VPN off and on while it changes hands; take the app away | reach the folder in which the next version is made ready |

## What must stay the same between versions

The version that runs decides about the next one, so these stay for ever:

- the addresses `https://releases.iogrid.org/latest/iogridd.json` and `https://releases.iogrid.org/v<version>/` with `iogridd.json`,
  `iogridd.json.sig` and `iogrid-vpn.pkg`, and in the list `version`;
- in the package the component `iogrid-vpn-component.pkg`, in it the program and the app at the places that
  `installer/macos/vpn/Makefile` gives them, and the names `io.iogrid.vpn` and `org.iogrid.statusbar` in their signatures. The script `uninstall` stays
  in it for the installer;
- `version` prints the version and nothing else, `serve` is the service, and `guard` is for the one that leaves;
- the socket `/var/run/iogrid-vpn.sock`, its question `{"do":"status"}`, and in the answer `version` and `state`;
- the names in the journal, `update/handover.json`: an old version that is back reads what it wrote itself, a new one what an older one wrote;
- what stands in `state.json`: an old version that is back reads what the new one has written there meanwhile. When it does not understand that, the
  number of this Mac is lost, and a paid month with it.

## What is not done

- **Nothing of it reaches the versions up to 0.1.23.** Whoever has one of them opens the next package once.
- **No share of the Macs first.** These Macs are in no account, and our server does not know which version they have. To take the package out of its
  release stops a version for those that do not have it yet; those that have it get a higher one.
- **A Mac with a whole ioGrid that is broken.** The VPN asks for itself only when `iogridd` says that it is in no account. One that says nothing keeps the
  VPN at its version until somebody has repaired that one, or opens the next package.
- **Nobody of us reads why a Mac has refused a version.** It stands in the log of that Mac.
- macOS goes on naming the version of the package that a person has opened last (`pkgutil --pkg-info`), because no installer runs.
- On Linux the package manager brings the versions of the VPN ([ADR 0032](./0032-the-vpn-for-a-computer.md)), and in a container its first process
  ([ADR 0037](./0037-the-vpn-as-a-container.md)): nothing of this record runs there. On Windows the order of the checks and the hand-over are there,
  the files of the system are not.

## Not chosen

- **A list of its own for the package, with its size and sum:** a second signature for each version, later than the first, to say what Apple's seal
  says already. It would stop only somebody who has our name at Apple and the releases but not the key of our lists, and the same signing service
  keeps both.
- **The package as one more entry in the one list:** the list could not be signed before Apple has answered, and Linux and Windows would wait for a Mac.
  An entry without its sum would be worse: tried with the program of 0.1.22, it does not understand such a list and takes no version any more. More
  entries that are whole do not disturb it, so what is built with the tag can stand there one day.
- **To check the signature of the package ourselves, without the words of macOS:** its table, the signature over that and the chain up to Apple are about a
  hundred lines in Go and as many again in Rust, and one mistake there would end the updates of every Mac. It would stop one more thing only: a certificate that Apple
  itself has given to somebody under a name with our number and an end of line in it. That one could bring our own program and app, and nothing of his.
- **`spctl --assess --type install`, which answers with an exit code:** it says yes to everything on a Mac whose owner has switched that check off.
- **Apple's installer:** it ends the service before the new one has shown anything, and going back would need the old package.
- **Two services, where the new one starts beside the old one:** both would want the same firewall, name servers and routes, and it needs a second job.
- **A job of its own that runs from time to time:** it would be one more thing that runs as the system, for a few minutes of work in a week.
- **Our server as the one that names the version:** for that each of these Macs would have to say regularly which one it has. ADR 0012 does it for computers
  that earn with us.

**Status:** Accepted
