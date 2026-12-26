# ADR 0012 — A Mac gets new versions from us, and we choose how firmly

Date: 2026-12-26

## Context

A new version reached a Mac only when its owner ran the install command again. We cannot ask
that of many people, and a repair that everybody needs has to arrive. Two things make it hard: a
customer may be at work on that Mac, for days with an open phone, and whoever can put a program
on every Mac could put his own there.

## Decision

**Three ways, chosen by us for each version, changeable at any time,** for a share of the Macs,
for all, or for named ones:

| Way | What the owner sees | What the Mac does |
|---|---|---|
| `offer`, the usual one | "Version X is there", a sentence or two, one button | nothing until he presses it, on "Your machines", at the icon, or with `iogridd update` |
| `self` | "updates by itself when nobody uses it" | gets it when no customer is there |
| `must`, from a time on | the same, and the time | until then as `self`. From then on it gets no new order until it has the version. With our second word `now`, for a real danger, it also ends what runs there |

An owner can choose "always update by itself" for his Mac; then every offer is `self`.

**We name a version and a way, never a command.** The program asks `providers-svc` at its start
and once a minute, with the credential of its machine: `POST /api/v1/providers/{id}/program`. It
says its version, how far a new one is, how many customers it waits for, and why something failed.
The answer says which version it should have. Nothing listens on the Mac, and nobody has to open
anything at home. A Mac that was off hears it when it is back. An older server answers 404, and
then nothing happens.

**No customer is cut off** (but with `now`). First the Mac loads and checks the new version while
its customers go on. Then it takes nothing new: no build, no phone, no traffic. When the last
customer has ended, it changes. While phones are open for days it waits for days; after 24 hours
the log of `providers-svc` says so, and `must` with `now` for that one Mac is our choice, never
automatic. With `now` an open phone is saved and closed, its customer opens it on another Mac, and
a build goes to another Mac; the program begins after three minutes at the latest. Customers of
the VPN are not counted: their connection stops for the seconds of the restart and goes on.

**The change is made by root, not by the account that runs customers' work.** `iogridd` writes one
line into its folder, `fetch 0.1.8` or `install 0.1.8`, and a service of its own,
`org.iogrid.update`, is started by launchd when that file changes. It is our program under a second
name. It takes nothing but such a line:

1. **fetch.** Is there room (1000 MB)? It builds the address itself,
   `https://releases.iogrid.org/v<version>/iogrid.pkg`, loads it into a folder that only root can
   open, and checks it. A line that breaks goes on where it was.
2. **install.** It looks for room and checks again, saves the old program, the icon and the files of
   the services, and runs the installer that the new, signed program carries. So a new version can
   bring a new service. The installer keeps every choice and switches nothing on: a service that the
   settings do not name is off.
3. **prove.** The new program has to run for a minute AND have an answer from our service, within ten
   minutes. While this Mac does not reach our service at all, the clock stands still.
4. **go back.** Otherwise the old version is put back, and the owner and we read why. That needs no
   room on the disk: nothing is copied. A version that failed on this Mac is not tried there again,
   only a newer one.

What is in the middle stands in a journal. After a power cut in the middle the old version comes
back and it is tried again; the third time it counts as failed. The old `org.iogrid.update` stays
until the new version has proved itself, so what goes back is a program that has worked.

**Whose a file is, macOS says.** Before anything is unpacked, `pkgutil --check-signature` has to say
that Apple has accepted the package (notarized) and that it is of our team. Then
`codesign --verify --strict` with one requirement (Apple's certificate for developers, our team, our
name) for the program and for the icon. Then the program itself says its version, so an older one
under a newer name is refused. The version must be higher than the one that runs; only going back
after a failure on that Mac does otherwise. Our team is built into the program. One that is built
without it refuses every update, and `installer/macos/signed.sh` makes no package of such a program.

**No second key.** It would protect only against somebody who has our signing service, and it would be
one more secret that somebody has to keep and can lose, after which no Mac could be reached.

### What somebody could do

| Who has | can | cannot |
|---|---|---|
| our download server | hold updates back; serve another file, which is refused and shown to us | run anything of his, or bring an older version |
| our API | press Macs to a genuine, newer version, let them take no orders, end what runs with `now` | name an address, a file, an older or a foreign version; switch a service on |
| the account `_iogrid` of a Mac | ask root for a genuine newer version at a bad moment; say a wrong version | become root, put another program there, or open root's folder |
| the network | hold updates back | anything else: TLS, and the signature is in the file |
| our signing service | everything, as before with every download | |

A version is what a program says of itself. Nothing proves what runs on somebody else's computer, so
`must` stops an old program and not a dishonest one. What a dishonest one could do to a customer is
limited by the rules of [ADR 0001](./0001-ios-build-isolation.md), not by this.

### What must stay the same between versions

The program that makes the change is the OLD one, so these are for ever:

- the address `https://releases.iogrid.org/v<version>/iogrid.pkg`;
- in the package: `iogrid-component.pkg` with `usr/local/iogrid/package/iogridd` (signed as
  `org.iogrid.daemon`) and `Applications/iogridd.app` (`org.iogrid.statusbar`);
- `iogridd version` begins with `iogridd <version> `;
- `iogridd installer` prints the installer, which begins with `#!/bin/sh`, and
  `install.sh update <folder>` does the change and ends with 0 only when it is done;
- the socket answers `{"cmd":"status"}` with `machine.version`, `machine.reached` and `machine.up`.

Tests hold the last three. A change of our team at Apple needs a version in between that trusts both.

## Consequences

- People run the install command once more, for the first version with this. Programs before it never
  ask, and stand in our view as "needs the command once".
- A release is not over when it is published: we give it to one Mac, to some, to all
  ([RUNBOOKS 11](../RUNBOOKS.md#11-new-versions-of-the-provider-program)).
- **Linux and Windows** ask and show the same, and the owner gets the command to run. For "by itself"
  two things are missing there: a signature that needs no second key, because there is no Apple, and a
  service of root.
- Not here: a time of day that the owner chooses, updates of macOS or of the images for builds, and
  Macs that are in no account.

## Not chosen

- **Sparkle or another framework in the icon:** it runs as the person at the screen. Many of these
  Macs have nobody there, and it does not know our customers.
- **The program changes itself:** it runs as the account that is nearest to customers' work, which
  then could change the program.
- **macOS installs the package** (`installer -pkg`): there is no way back in it, and its answer says
  nothing about whether the program works.
- **Our own manifest with our own key:** see "No second key".
