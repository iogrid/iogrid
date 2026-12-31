# ADR 0029 — A Linux computer gets new versions as a Mac does, and our own key says whose they are

Date: 2026-12-31

## Context

[ADR 0012](./0012-a-mac-gets-new-versions-from-us.md) lets a Mac take a new version by itself: we
choose how firmly, no customer is cut off, the new program has to prove itself, and otherwise the old
one comes back. A computer with Linux asked and showed the same, and then its owner had to run the
install command. Two things were missing: a signature that a machine can check where there is no Apple,
and a service of root that makes the change.

## Decision

**All of ADR 0012 holds for Linux too:** the three ways, who is waited for, the proof, the way back,
the pauses, and what the account of `iogridd` can ask for. This says only what is different.

**The way through an update is one piece of code for every system** (`daemon/crates/update`, a
template method). A system says how it loads, checks, saves, changes and puts back. The Mac moved onto
it with its tests unchanged. Windows came to it with a service of its own
([ADR 0030](./0030-a-windows-computer-updates-itself.md)).

### Whose a file is

Each version has a small list, `iogridd.json`: the version, and for each system the name, the size and
the SHA-256 of its program. Beside it lies `iogridd.json.sig`, one Ed25519 signature over exactly its
bytes. Root loads the list, looks at the signature, and only then loads the program that the list names.

It refuses a list that is not signed by us, the list of another version, a list without this system, a
file that is larger or smaller than said or has another sum, a program that says another version of
itself, one that does not run here, one that could not take a next version, and each version that is
not higher than the one that runs. The version is in the list because a right signature stays right:
an old program under a newer address would bring a repaired fault back.

**The key.** ADR 0012 says "No second key" for Macs, and that stays: Apple's signature is there. On
Linux there is nobody else to ask, so this key exists for the other systems alone.

- It stays in our signing service, which signs and never gives it out, behind the same brake as the
  signatures for a Mac. It signs nothing but these lists.
- The public half is built into the program (`IOGRID_UPDATE_KEY`). There is a second place
  (`IOGRID_UPDATE_KEY_NEXT`): a new key is in every program before the old one goes.
- A program built without a key says "This build does not update itself", and nothing else changes.
- The release makes the list (`installer/list.sh`), and GitHub states which workflow made it, of which
  commit. The signing service asks for that before it signs. A release without a signature works as
  before with the command, and no computer takes it by itself.

### The job of root

`installer/install.sh` puts three units of the system there: `iogrid-update.service`, and what starts
it, a `.path` for the line that `iogridd` writes and a `.timer` for what a power cut has left. They
are there for both kinds of service, the one of the system and the one of a person, because the
program is root's file in both. What the job must know (whose service, which folders) stands in its
unit, where only root writes. Its own folder is `/usr/local/lib/iogrid-update/job`, for root alone.

**Root trusts nothing that `iogridd` has written, except the wish itself**, one line with a version.
In the change root does not work in the state folder of the service: what is needed there is done in
the account of the service. A person's unit is read and written in his name. So a link that somebody
puts there leads root nowhere.

**The proof** is the answer of the program itself: `iogridd` listens on `program.sock` in its state
folder and says its version, whether it has reached our service and since when. Root asks the kernel
who is at the other end, and only the program file that it has just put there counts.

**The old program is saved, not copied:** a second name for the same file, and the same for the tools
that lock in the programs of customers. So the way back needs no room.

### Where nothing comes by itself

| | Why | What the owner reads |
|---|---|---|
| installed from the .deb or the .rpm | the package manager would put its own back | "It comes with the updates of this system, from its package manager." |
| Alpine | the job is made of units of systemd | the install command |
| the program lies in a folder that others than root can change, also when that is `/usr/local/bin` | whoever can change the folder could change the program of root | the install command, which also says how to repair the folder |
| a build without our key, and every version before this one | it knows no key | the install command, once |

A computer has one such job. When two people have each their own service there, the last install
command decides whose it serves; the other one reads the command.

### What somebody could do

| Who has | can | cannot |
|---|---|---|
| our download server, or the network | hold updates back; serve another file, which is refused and shown to us | run anything of his, or bring an older version |
| our API | press computers to a genuine, newer version, as in ADR 0012 | name an address, a file, an older or a foreign version |
| the account of the service | ask root for a genuine newer version at a bad moment; keep a new version from proving itself, so the old one comes back, or make a genuine one look proved that is not | become root, or put another program there |
| a right to write into our releases | the same as our download server | sign |
| our signing service | everything, as with a Mac | |

### What must stay the same between versions

The program that makes the change is the OLD one, so these are for ever:

- the addresses `https://releases.iogrid.org/v<version>/iogridd.json`, `iogridd.json.sig` and the name
  that the list says, beside them;
- the list: `version`, and `files` with `system`, `name`, `size` and `sha256`. More may stand in it. The
  systems are called `linux-amd64`, `linux-arm64`, `linux-musl-amd64`, `linux-musl-arm64`;
- `iogridd version` begins with `iogridd <version> `, and `iogridd update-host --can` ends with 0;
- `iogridd installer` prints the installer, and `install.sh update <folder>` puts `<folder>/iogridd` in
  place, with `IOGRID_BIN_DIR`, `IOGRID_STATE_DIR` and for a person's service `SUDO_USER`. It ends
  with 0 only when it is done;
- `program.sock` answers with one line: `version`, `reached`, `up` and `away`;
- the job of root is `iogrid-update update-host`, it reads `update-wanted`, and can read what an older
  one has left in its folder.

A change that comes by itself leaves the units of the job as they are: they could not be put back while
the job runs in them. Only the install command renews them, so a later version has to work with these.

## Consequences

- People with Linux run the install command once more, for the first version with this.
- A release has one more step for these computers: the signature over its list
  ([installer/README.md](../../installer/README.md#release)).
- Whoever loses the key reaches no Linux computer any more, except with the command. The second place
  is there for that: the next key should be in the programs before it is needed.
- **Windows** has the same list and the same signature, and a service of its own that makes the change
  ([ADR 0030](./0030-a-windows-computer-updates-itself.md)).
- A customer's VPN connection stops for the seconds of the restart, as on a Mac.

## Not chosen

- **Sigstore:** the machine would have to trust, and keep up to date, a chain that is not ours, and more
  code would stand between root and a file than one signature needs.
- **The key of our .deb and .rpm:** it lies in the pipeline that builds. The one who builds must not be
  the one who signs.
- **Our repositories for apt and dnf for everybody:** they start the service again while a customer is
  at work, and there is no proof and no way back in them.
- **A job for OpenRC:** it has nothing that watches a file. Alpine is a small part, and the command works
  there.
- **An abstract socket for the proof:** every user of the computer could take its name first.
