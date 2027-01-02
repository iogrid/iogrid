# How a machine gets a new version

Why it is so, and what somebody could do: [ADR 0012](../../docs/adr/0012-a-mac-gets-new-versions-from-us.md), and
what is different on Linux and on Windows: [ADR 0029](../../docs/adr/0029-a-linux-computer-updates-itself.md),
[ADR 0030](../../docs/adr/0030-a-windows-computer-updates-itself.md).
How we give a version to one Mac, to some and to all: [RUNBOOKS 11](../../docs/RUNBOOKS.md#11-new-versions-of-the-provider-program).

| | Mac | Linux | Windows |
|---|---|---|---|
| Asks us once a minute which version it should have | yes | yes | yes |
| The owner reads that there is one | "Your machines", the icon, `iogridd status` | "Your machines", `iogridd status` | "Your machines", `iogridd status` |
| "Update now" there, or `iogridd update`, gets it | yes | yes | yes |
| By itself, when nobody uses it | yes, when we say so or its owner has chosen that | the same | the same |

On Linux and Windows that is so where the install command has put the program. The .deb and the .rpm get new versions
from the package manager. On Alpine, on a Windows where only the .msi was run, and where others than root or administrators
can change the folder of the program, the owner runs the install command again.

```
iogridd (its account)                          the job of root
  asks our service: "0.1.8, by itself"
  update-wanted: "fetch 0.1.8"         --->     loads, checks, unpacks
                                       <---     update.json: ready
  takes no new orders, waits for the last customer
  update-wanted: "install 0.1.8"       --->     checks again, saves the old version,
                                                runs the installer in the new one,
                                                waits until it has reached our service
                                       <---     update.json: done, or failed and why
```

| File | What it is |
|---|---|
| `daemon/crates/core/src/program.rs` | asks our service, and decides what comes next |
| `daemon/crates/core/src/renewal.rs` | takes no new orders, and knows when the last customer has ended |
| `daemon/crates/update/src/lib.rs` | the two files between the account and root |
| `daemon/crates/update/src/job.rs` | the way of the job of root on every system: load, check, change, prove, go back |
| `daemon/crates/update/src/signed.rs` | our own signature, where there is none of Apple |
| `update_host.rs` in `daemon/crates/platform-mac/src`, `platform-linux/src` and `platform-windows/src` | what that job does on a Mac, on Linux and on Windows |
| `answer.rs` in `daemon/crates/platform-linux/src` and `platform-windows/src` | how that job asks the program that runs how it is, and on Windows what it wants |
| `installer/install.sh update <folder>`, `installer/install.ps1 -Update <folder>` | the change itself, the same as with the command |

On the Mac: `iogridd status` says the version and what it waits for. What root did stands in
`/private/var/log/iogrid/iogridd.log`, and `/usr/local/iogrid/update`, which only root can open,
has the package, the old version, and why one failed. launchd starts the job of root when `iogridd`
writes a line, with the Mac, and every ten minutes for what is left to do; mostly nothing is.

On Linux: `iogridd status` says the same. `journalctl -u iogrid-update` has what root did, and
`/usr/local/lib/iogrid-update/job`, which only root can open, the new version, the old one, and why one failed.
`iogrid-update.path` starts the job when `iogridd` writes a line, and `iogrid-update.timer` every ten minutes.

On Windows: `iogridd status` says the same. The job is the service `iogrid-update`, which stays there and asks `iogridd`
every five seconds what it wants, so there is no `update-wanted`. What it did stands in
`C:\Program Files\iogrid\update\update.log`, and the folder `job` beside it has the new version, the old one, and why one failed.

**For a version to arrive** on a Mac its package has to be signed by us and accepted by Apple, and the program
in it built with `IOGRID_APPLE_TEAM`; `installer/macos/signed.sh` makes no other. On Linux and Windows our signature has to lie
beside the list of the version, as `iogridd.json.sig`, and the program that is there has to be built with
`IOGRID_UPDATE_KEY`. A Mac that has only the VPN needs both ([ADR 0035](../../docs/adr/0035-the-vpn-takes-its-next-version-itself.md)).
