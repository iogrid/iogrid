# How a machine gets a new version

Why it is so, and what somebody could do: [ADR 0012](../../docs/adr/0012-a-mac-gets-new-versions-from-us.md).
How we give a version to one Mac, to some and to all: [RUNBOOKS 11](../../docs/RUNBOOKS.md#11-new-versions-of-the-provider-program).

| | Mac | Linux, Windows |
|---|---|---|
| Asks us once a minute which version it should have | yes | yes |
| The owner reads that there is one | "Your machines", the icon, `iogridd status` | "Your machines", `iogridd status` |
| "Update now" there, or `iogridd update`, gets it | yes | no: he runs the install command again |
| By itself, when nobody uses it | yes, when we say so or its owner has chosen that | no |

```
iogridd (account _iogrid)                      org.iogrid.update (root)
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
| `daemon/crates/platform-mac/src/update.rs` | the two files between the account and root |
| `daemon/crates/platform-mac/src/update_host.rs` | the job of root: load, check, change, prove, go back |
| `installer/install.sh update <folder>` | the change itself, the same as with the command |

On the Mac: `iogridd status` says the version and what it waits for. What root did stands in
`/private/var/log/iogrid/iogridd.log`, and `/usr/local/iogrid/update`, which only root can open,
has the package, the old version, and why one failed. launchd starts the job of root when `iogridd`
writes a line, with the Mac, and every ten minutes for what is left to do; mostly nothing is.

**For a version to arrive** its package has to be signed by us and accepted by Apple, and the program
in it built with `IOGRID_APPLE_TEAM`; `installer/macos/signed.sh` makes no other.

**What is missing for Linux and Windows:** a signature that a machine can check without a second key
that we would have to keep (on a Mac, Apple's does that), and a job of root that makes the change.
