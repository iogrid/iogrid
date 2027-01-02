# The provider program: installers, packages, downloads

People install the provider program (`iogridd`) with one command. They get it at
<https://iogrid.org/onboard>, after they signed in: the page asks the backend for a
token that works once and belongs to that person.

```bash
curl -fsSL https://iogrid.org/install/mac   | IOGRID_PAIR_CODE=<token> sh         # macOS
curl -fsSL https://iogrid.org/install/linux | IOGRID_PAIR_CODE=<token> sh         # Linux
```

```powershell
$env:IOGRID_PAIR_CODE='<token>'; iwr -useb https://iogrid.org/install/win | iex   # Windows
```

The same command without the token updates a paired machine.

Everybody runs it as themselves. The script calls `sudo` for the steps that need root
(Windows asks for permission), and the token gets on no command line and not into the
environment of root: other people on the machine can read the first, and `sudo` writes
it into its log. A Linux server without `sudo` runs the same command as root. On a Mac
the person has to be an administrator.

## What an installer does

1. It looks at the machine and at every `iogridd` that runs on it, before the token
   is used. It stops here, changes nothing and says what to do when there is neither a
   token nor an identity, when a running program has another identity than the state
   folder, when a VPN exit was started by hand and the command does not say whether it
   stays one, and when another program holds the port. On a Mac that can build iOS apps
   it asks its owner once whether it may, if somebody can answer.
2. It downloads the program and its `.sha256`. A wrong or missing checksum stops it.
3. When something runs here for a customer (a build, a phone, a program), it says what and
   since when, and waits for its end: a new program would cut it. See "Good to know".
4. It asks the server whether it would take the token (`iogridd pair --check`). This
   uses nothing up. If not, the person reads the reason of the server.
5. It stops the old service, the services of older installers and programs that were
   started by hand; then it puts the new program in place and starts the service.
6. It waits until `iogridd status` says that the program is up, and the service keeps
   the same process.
7. Only now it uses the token (`iogridd pair`): the program makes its key, only a
   certificate request leaves the machine, and the identity goes into the state folder.
   Then the service starts again with it.

If a step before the last one fails or somebody presses Ctrl-C, the old program, its
service, its settings and what was started by hand come back, and the token is unused:
no machine that never reports stays on the server. If only the last step fails, the new
program stays and the output says how to go on.

Pairing can be repeated. The key is on the disk before the server sees it, and the
server gives the same machine to the same token and key. So after a lost answer the same
command goes on, and no second machine appears.

A machine that is paired changes its account only with `IOGRID_CHANGE_ACCOUNT=1`. Without
it a token of another account is refused before anything changes. The server says only
that it is another account, not whose: a token does not entitle anybody to learn that.

An existing state folder is used as it is; the identity of a program that was started by
hand with another state folder is taken over while that program runs. It is read with the
rights of the account that has used it. If the person cannot read all of it, because the
program was once started with `sudo`, the installer changes nothing and names the command
that gives the files back. A folder that `IOGRID_STATE_DIR` names must
be new, empty or iogridd's own, on a Mac the one of the service: the service gets it for
itself, so one with other things in it is refused. For a service of the system only root
may be able to change the folders above it, and the folder itself is root's, the service's
or not there yet. The options (`IOGRID_KEEP_AWAKE`, `IOGRID_WAIT`,
`IOGRID_IOS_RUNNER`, `IOGRID_VPN` and others) and the exit codes are explained at the
top of [`install.sh`](./install.sh) and [`install.ps1`](./install.ps1).

| | macOS | Linux | Linux, `IOGRID_VPN=1` | Windows |
|---|---|---|---|---|
| Program | `/usr/local/iogrid/iogridd` | `/usr/local/bin/iogridd` | the same | `%ProgramFiles%\iogrid\iogridd.exe` |
| Service | LaunchDaemons `org.iogrid.daemon`, `org.iogrid.vm-host`, `org.iogrid.tools` and `org.iogrid.update` | systemd user unit `iogridd`, and `iogrid-update` of the system | systemd system units `iogridd` and `iogrid-update` | service `iogridd` |
| Runs as | account `_iogrid`, without a password; the last two as root | the person; `iogrid-update` as root | account `iogrid`, may manage the network; `iogrid-update` as root | LocalService |
| State folder | `/private/var/iogrid` | `~/.iogrid` | `/var/lib/iogrid` | `%ProgramData%\iogrid` |
| Log | `/private/var/log/iogrid/iogridd.log` | `journalctl --user -u iogridd` | `journalctl -u iogridd` | `iogridd.log` in the state folder |

Good to know:

- **Customers who are here now.** `iogridd status` says what runs for them and since
  when, without a name. The installer asks the program that runs with `iogridd free`: 0 means that nobody
  is here, 5 that somebody still is. Whoever asks that gets the machine for five minutes, and nothing
  new begins; when the installer asks no more, the machine works on by itself. Where somebody can
  answer it asks whether to wait, and otherwise it waits for at most 60 minutes and then changes
  nothing. `IOGRID_WAIT=<minutes>` is another time, `IOGRID_WAIT=0` does not wait and cuts what
  runs; on Windows that is `$env:IOGRID_WAIT='0';` in front of the command. The macOS package asks in
  a window, with the same words. The package for Windows does not ask, and cuts what runs. While the installer waits, a build
  goes on to its end, and a phone closes: its user reads that a good minute before, with the seconds,
  and pays for nothing from its end on. What a phone that stays has is saved first, and it opens again
  on another machine ([ADR 0008](../docs/adr/0008-phones-that-stay.md)). A cut (`IOGRID_WAIT=0`) saves
  nothing: such a phone loses what was done since its last save, which is at most some five minutes.
  A program that a customer lets run without an end may outlast every wait. A program up to 0.1.19 does
  not know the question: the installer reads its status, tells no phone, and something new may begin
  there until it stops. Those who only use the connection of the machine do not count: they lose it
  for seconds.
- **Which account does what.** Root works only in folders of root and in the state folder of
  a service of the system. What belongs to the person, the person's own account does, also
  when the installer runs with `sudo`: on Linux that is the whole of the user service. What
  the installer needs to go back to the old version (the service files, identity and
  settings) lies meanwhile in a folder of root, for a user service in one of the person. What
  ran before, it keeps in its own memory. A program counts as that of the account that has
  started it, and as one of root only if its file is an iogridd. Going back, root starts it
  again if nobody else can change that file; otherwise the installer says how it ran.
- **macOS: a service of the system.** It runs with the screen locked and with nobody signed
  in. After a restart it comes back by itself, but on a Mac with FileVault only when
  somebody has typed the password of an account at the Mac: before that the disk is closed
  and nothing runs. Its account is not in the group of the persons (`staff`), so it cannot
  read their files. If a home folder is open to every account of the Mac, the installer
  names it, with the command that closes it. The installer
  makes the account `_iogrid` like the ones of macOS itself, with a number from 450 to 499
  and a group of its own, and refuses one of that name that is something else. If it does
  not get such a number, nothing is installed. Only a service that already runs in an
  `_iogrid` with a higher number, one for a person, keeps it: the update says so and goes on,
  because the account is as closed as any other. For a number of a service: uninstall in the
  Terminal of that Mac, then install again with a new code.
  `iogridd status`, `pause` and `resume` work without `sudo`: they ask the service through a
  socket. Everybody may ask how it is; only an administrator, or the person who installed
  it, may pause it. `sudo iogridd ... configure` changes the settings.
- **A Mac with an older version** had an agent in the account of the person. The update
  moves its identity and settings out of `~/.iogrid` and removes them there when the new
  service runs. Other files in that folder stay. If the new program does not come up, the
  agent runs again and nothing has moved.
- **The log of a Mac** is cut by the program itself when it has more than 20 MB. An update
  leaves a log that an older version kept in another place, and says where it is.
- **`IOGRID_BIN_DIR` on a Mac** must be a folder that only root can change, and so must those
  above it, without a link on the way: a service of the system starts what is in there.
- **Building iOS apps for others** is off until the owner says yes: with `y` to the
  question of the installer, with `IOGRID_IOS_RUNNER=tart`, or in the browser
  (`iogridd connect`, or the icon at the top of the screen). The question names what it
  means: strangers' programs in a closed virtual machine, space, download, memory, and
  administrator rights for one tool. The numbers in it are those of this Mac: with an own
  Xcode it makes a small image, otherwise it fetches a large one. It is asked once, on a Mac
  that can build and where somebody can answer, and an update never switches builds on.
  `native` builds the owner's
  own apps straight on the Mac, without isolation
  ([ADR 0001](../docs/adr/0001-ios-build-isolation.md)). The account of the service has none of
  the certificates in the owner's keychain, and the installer says so.
- **A Mac with less than 16 GB of memory, and at least 8,** runs Android phones and nothing else.
  The installer asks for them alone, and a yes switches on `android_builds`. An update by hand does
  not ask again: it says that `iogridd connect` switches them on. That needs version 0.1.9 of the
  program; with an older one the installer says so.
- **The tools for that,** Tart and Softnet, come from the releases of their maker, after
  the token was accepted and before the old program stops. Version and SHA-256 are fixed in
  `install.sh`; root checks its own copies again and puts them into
  `/usr/local/libexec/iogrid`, which only root can change. Homebrew is not used, and a Tart
  of the owner is not touched. The installer and the service run only programs of macOS and
  these two, none from a folder that a person can change. Without them, or when a check fails, only the iOS builds
  stay off, and iogridd tries again by itself. To change a version: read its release notes, licence and source, then change
  the numbers in `install.sh` and Addendum 14 of the ADR.
- **After a yes in the browser** nobody runs the installer again. The service `org.iogrid.tools`
  is root and does nothing until iogridd asks it over its socket; then it runs the part
  `vm-tools` of the `install.sh` that is in the program. It knows three words, `put`,
  `put-with-rosetta` and `remove` ([ADR 0011](../docs/adr/0011-a-mac-joins-without-the-terminal.md)).
- **New versions on a Mac** come without the installer, too. The service `org.iogrid.update` is root,
  starts when iogridd wants one, and runs `install.sh update <folder>` of the new, signed program
  ([auto-update/](./auto-update/README.md)).
- **New versions on Linux** come in the same way, through the service `iogrid-update` of the system. It is there when
  the program was put in place by the command, only root can change its folder, and it was built with our key.
  Otherwise `iogridd status` says how the next version comes. On Alpine run the command again.
- `iogridd status` says whether the Mac builds, and if not, why: too little space or
  memory, no protection of the network, or an image that is still being made.
- **A Mac that builds stays awake while it is plugged in,** so that an order finds it. The screen
  goes dark as before. On battery it sleeps as its owner is used to, and with the lid closed it takes no
  build then. A pause ends that, too. The question about builds in the Terminal, the page /connect and
  `iogridd services` each let its owner say no: then it sleeps as before, and hears of no order while it does.
- **The icon at the top of the screen** comes with the `.pkg`. A Mac that was set up in the
  Terminal gets it with the first new version that comes by itself, out of that signed package,
  once: `/Library/Application Support/iogrid/icon` notes that it was there, and whoever throws it
  away does not get it back. The command in the Terminal brings none.
- **`iogridd uninstall`** on a Mac asks for the password and removes its services, the build
  VMs and the images and all else that iogridd has in its state folder, the two tools, the
  log, the icon at the top of the screen, the account and its group. macOS lets an account be
  deleted only by a program that may administer the computer, and asks for that in the
  Terminal; over `ssh` the account can stay with its group, without password and shell, and the
  uninstall prints the line that deletes it. If something that is not iogridd's lies in the state
  folder, that and the folder stay. It says what stays, and what it could not delete with the
  command for it. In a folder of a person it removes with the rights of that person, never
  as root; so does Linux. If `~/.iogrid` is a link to a folder of another account, the link
  goes and what is in that folder stays.
  With `--keep iphone,android,models,settings`, or some of them, those stay where they are. `kept.json` in the
  state folder says so before anything is deleted, the folder is root's from then on, and `install.sh`
  gives it to the account of the next installation ([the contract](../docs/contracts/earn-computer-v1.md#what-stays-on-a-mac)).
- **No `sudo` for your own folder.** `sudo` keeps `HOME` on a Mac, so root refuses `run`,
  `pair`, `configure` and `ios-image` when the state folder is in the folder of a person.
- **VPN exit:** where `ip` or `iptables` is missing (the Red Hat family, small images), the installer
  gets it from the system's own packages (`apt-get`, `dnf`, `zypper`, `apk`) and says so. The internet must reach UDP port 51820
  ([runbook](../docs/runbooks/vpn/operator-paired-daemon.md)).
- **Programs of customers** (`IOGRID_PROGRAMS=1`, Linux only, [ADR 0014](../docs/adr/)): a second
  system service, `iogrid-programs`, is root and locks each program in with gVisor. Its tools (gVisor
  and containerd, fixed versions and checksums) are in `/usr/local/lib/iogrid-programs`, images and what
  programs write in `/var/lib/iogrid-programs`. An installation of Docker is neither used nor touched. A
  graphics card needs a driver of NVIDIA that this version of gVisor knows; `iogridd status` says in one
  sentence when it does not. An update of the program ends what runs there.
  `IOGRID_PROGRAMS=0` and `sudo iogridd uninstall` remove all of it. With apt and dnf the tools are the package
  `iogrid-programs`, made of the same files (`install.sh place-files`), with the version of gVisor and containerd.
- **Linux needs systemd and glibc 2.34 or newer** (Ubuntu 22.04, Debian 12, Fedora 35, Red Hat 9
  and its family, Amazon Linux 2023), **or it is Alpine** (from 0.1.19). A new Alpine has no `curl`: put `wget -qO-` in the
  place of `curl -fsSL` in the command, as root. The installer then gets `curl` and `procps-ng` with `apk`. There the
  service is always one of the system (`/etc/init.d/iogridd`, in the runlevel `default`, account `iogrid`, folder
  `/var/lib/iogrid`), and OpenRC starts it again when it ends. Its log is in `/var/log/messages`. OpenRC cannot
  close the disk to the program as systemd does, so there only the rights of its account hold it. Alpine gets
  a program of its own (`iogridd-linux-musl-*`), and no programs of customers.
- **With apt and dnf.** `releases.iogrid.org/latest` is also a repository for both, so that new
  versions come with the updates of the system. Once, for Debian and Ubuntu, where a new one may not have `curl` yet:

  ```sh
  sudo apt update && sudo apt install -y curl
  sudo curl -fsSLo /etc/apt/sources.list.d/iogrid.sources https://releases.iogrid.org/latest/iogrid.sources
  sudo apt update && sudo apt install iogrid
  ```

  and for Fedora, Red Hat and its family, and Amazon Linux:

  ```sh
  sudo curl -fsSLo /etc/yum.repos.d/iogrid.repo https://releases.iogrid.org/latest/iogrid.repo
  sudo dnf install iogrid
  ```

  The command from the website then pairs the machine and starts the service, as without them. An
  update starts the services that run again, with the new program. New versions come with `apt upgrade` and
  `dnf upgrade`, and not by themselves; the updates that Ubuntu and Debian make by themselves at night take only their own packages.

  The key that dnf asks about is `5506 0335 4B25 5EAF F2C5 C3E6 A87C C39B F5A4 8365`.
- **The VPN alone, for a whole Linux computer,** is a package of its own in the same repositories: `sudo apt install iogrid-vpn` or
  `sudo dnf install iogrid-vpn`. `iogrid` is not part of it. After the installation it is off;
  `iogrid-vpn sign-in` asks for an email and the code from the mail, and `iogrid-vpn on` switches it on. On a desktop "ioGrid VPN" in the list of programs does it too, and from the next sign-in on the sign beside the clock. Removing it takes this computer out of the account that is signed in here, and says so when that did not work. Only where a month was paid before there were accounts the number of the computer stays (`/var/lib/iogrid-vpn`); `apt purge` takes
  that too. For a system without a package of ours the program itself is beside them, `iogrid-vpn-linux-amd64` and `-arm64`: `sudo ./iogrid-vpn-linux-amd64 install`. The switch for a desktop is `iogrid-vpn-app-linux-amd64` and `-arm64`: start it as yourself. These bare files have a checksum and no signature; what comes from the repositories for apt and dnf is signed.
  **It can grow,** once a part is open: "Earn with this computer" in its window, or `sudo iogrid-vpn earn programs on`, lets apt or dnf add `iogrid` and
  `iogrid-programs` from our repository and switches their services on; `sudo iogrid-vpn earn remove` takes away what it has added
  ([ADR 0036](../docs/adr/0036-the-application-grows.md)). Without that, the services in `iogrid` are off.
  More: [`vpn/README.md`](../vpn/README.md).
- **The VPN alone, for a whole Windows computer** (10 and 11, a processor of Intel or AMD), is a package of its own too:
  `iogrid-vpn-windows-x64.msi`. Open it and click "Agree and install", or in PowerShell:

  ```powershell
  iwr -useb https://iogrid.org/install/vpn-win | iex
  ```

  After the installation it is off, and its sign is beside the clock. A newer package over it is the update, and a VPN that was on goes on.
  In the settings of Windows, under "Apps", it goes again without a question, and with it the key of this computer and the sign-in of everybody here. Signing out
  in its window before that also takes the computer out of the list of the person. Only where a month was paid before there were accounts the number of the computer stays; `msiexec /x <package> FORGET=1` takes that too. Beside an ioGrid
  that is older than the VPN it installs nothing and says "Update ioGrid first": that one would have no internet while the VPN is on.
- **Windows on ARM** runs the amd64 program of ioGrid, but not the VPN.

`iogridd uninstall` stops the program and removes the service, the identity and the
settings. It finds the state folder in the service that is installed; for a VPN exit on
Linux it is `sudo iogridd uninstall`. On Linux these folders go with all that is in them,
and so does the one that the installer took the identity from. What gets new versions belongs to root also
beside the service of a person: `iogridd uninstall` then says that `sudo iogridd uninstall` removes it.

## As a container

For people who run everything on their Linux machine with Docker or Podman. A container shares the internet of the home,
as a place of the VPN and by proxy, and nothing else yet: whoever names another service in its command reads why
([ADR 0034](../docs/adr/0034-iogrid-as-a-container.md)).

The image is a file of each release from 0.1.24 on, one for Intel and AMD and one for ARM. Load it:

```bash
file=iogrid-container-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/').tar.gz
curl -fL --remote-name-all "https://releases.iogrid.org/latest/$file" "https://releases.iogrid.org/latest/$file.sha256"
sha256sum -c "$file.sha256" && docker load -i "$file"
```

Start it, and type the code of your account. The code is in the line that <https://iogrid.org/onboard> gives you, behind
`IOGRID_PAIR_CODE=`:

```bash
docker run -d --name iogrid --hostname "$(hostname)" --restart unless-stopped \
    --read-only --cap-drop ALL --cap-add NET_ADMIN --device /dev/net/tun \
    --sysctl net.ipv4.ip_forward=1 -p 51820:51820/udp -v iogrid:/var/lib/iogrid \
    -e IOGRID_SHARE_CONNECTION=yes localhost/iogrid
docker exec -it iogrid iogridd pair
```

`docker logs iogrid` and `docker exec iogrid iogridd status` say how it is.

- **The port.** Phones reach this place of the VPN on UDP 51820 of the home. The router has to forward it to this computer.
- **Shared is what the command names.** Without `IOGRID_SHARE_CONNECTION=yes` it is nothing. `docker exec iogrid iogridd
  configure --share-connection no` counts at once and after every restart, and the same with `yes` takes that back. The names can
  also stand in a file for `--env-file`.
- **By proxy alone** the container needs no right. Leave out `--cap-add`, `--device`, `--sysctl` and `-p`, and add
  `-e IOGRID_VPN_SVC_URL= --security-opt no-new-privileges`. For the VPN that last option is too much: without root, the program
  gets its one right only through its file.
- **The code as a file,** where nobody can type it: `-v "$PWD/code:/run/secrets/iogrid-pair-code:ro"`. The account 10001 has to be
  allowed to read it, and it works once. In the environment the program refuses it: `docker inspect` shows that to everybody who
  may use Docker.
- **The volume `iogrid` is the computer:** its key, its settings and a newer program. A new container with it is the same computer, and
  without it another one.
- **New versions** of the program come by themselves, as everywhere on Linux, and the one of the image stays for the day when a
  new one does not start. `curl`, `iptables` and the certificates beside it are those of the image. To renew them, load a newer
  file, take the container away (`docker rm -f iogrid`) and start it again with the same command.
- **Podman** takes the same commands with its own name, as root or as you. To start it with the computer it needs `--restart
  always`, and once `systemctl enable podman-restart` (as you: `systemctl --user`, and `loginctl enable-linger`). Where Docker
  runs on the same computer, start it as you: Docker keeps the containers of root's Podman from the internet.
- **Compose:** [`container/compose.yaml`](./container/compose.yaml).
- **A graphics card** that the container has (`--gpus all`, with NVIDIA's container tools) is named in `iogridd status`. Nothing uses it yet.
- **Away again:** `docker rm -f iogrid && docker volume rm iogrid && docker rmi localhost/iogrid`. Nothing else of it is on the
  computer. On your page you take the computer out of your account.

## The VPN as a container

For a server at home where only some of the containers go online from another country. One container has the VPN, the others use
its network, and the rest of the computer stays as it is. It needs no account
([ADR 0037](../docs/adr/0037-the-vpn-as-a-container.md)).

The image is a file of each release from 0.1.24 on. Load it:

```bash
file=iogrid-vpn-container-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/').tar.gz
curl -fL --remote-name-all "https://releases.iogrid.org/latest/$file" "https://releases.iogrid.org/latest/$file.sha256"
sha256sum -c "$file.sha256" && docker load -i "$file"
```

Start it with the country:

```bash
docker run -d --name vpn --restart unless-stopped --read-only \
    --cap-drop ALL --cap-add NET_ADMIN --device /dev/net/tun \
    -e IOGRID_VPN_PLACE=de -v iogrid-vpn:/var/lib/iogrid-vpn localhost/iogrid-vpn
```

Each container with `--network container:vpn --cap-drop NET_RAW` in its command goes out there. In a compose file these are
`network_mode: service:vpn` and `cap_drop: [NET_RAW]`: [`container/compose-vpn.yaml`](./container/compose-vpn.yaml).
`docker exec vpn iogrid-vpn status` says how it is. Below, `my-app` stands for each of these containers.

- **Without the VPN nothing gets out.** The others reach the internet through it or not at all: before it is on, when it falls, when
  its program ends, and after `off`. Your home network they always reach. IPv6 goes nowhere.
- **Another country:** `docker exec vpn iogrid-vpn on gb`, or a place, `on gb-london`. All containers stay as they are, and the others
  go out there a moment later. It holds until you choose again. `places` shows all, and there are `off` and `on`.
- **After a new start of the VPN's container** start the others again, too: `docker restart my-app`. It has a new network then, and until
  that they reach nothing.
- **Their ports** belong into the command of the VPN's container, `-p 8080:80`. They answer in your home network, and not to the
  internet. Names of other containers are not known there; their addresses work.
- **`--cap-drop NET_RAW`** because with that right, which Docker gives by itself, a program could send packets past the VPN.
- **A paid month:** `docker exec -it vpn iogrid-vpn month` asks for its code. Where nobody can type it, it is a file:
  `-v "$PWD/month:/run/secrets/iogrid-vpn-month:ro"`, which the account 10001 has to be allowed to read. In the environment the program refuses it.
- **The volume `iogrid-vpn`** has the number that the free amount and a paid month belong to, and a newer program.
- **New versions** come by themselves: once a day it asks GitHub, outside the tunnel. The one of the image stays for the day when a new
  one does not work. The others keep their network meanwhile. The certificates are renewed with a newer file, as above, and a new container.
- **A new container of the VPN** is only for such a newer file, for a port, or for a month as a file. The others need new ones then, too,
  and they go first: `docker rm -f my-app`, then `docker rm -f vpn`. Now start the VPN with its command as you want it, and the others
  with theirs. The volume keeps the number, the month, and the country unless the command has another one than before. In Docker with a
  compose file, `docker compose up -d` does all of this.
- **Podman** takes the same commands, as above.
- **Away again:** first the others, as for a new container. Then `docker rm -f vpn && docker volume rm iogrid-vpn && docker rmi localhost/iogrid-vpn`. Nothing else of it is on the computer.

## Files

| Path | What it is |
|---|---|
| `install.sh`, `install.ps1`, `install-vpn.ps1` | the installers. The website serves copies of them; `sync-web.sh` makes the copies and CI checks them |
| `macos/` | the `.pkg`, one for every Mac, with a menu bar app (`Makefile`), and the checks around Apple's signature (`signed.sh`) |
| `windows/` | the `.msi` (`build.ps1`) and the WinGet manifests; in `windows/vpn/` the one of the VPN alone, with its programs from Linux (`programs.sh`); `resources.sh`, the version that Windows shows of a program |
| `linux/` | the `.deb` and `.rpm` (`build.sh`, nfpm), in `linux/vpn/` those of the VPN alone, and in `linux/programs/` those of what locks programs in |
| `container/` | the images for Docker and Podman, of ioGrid and of the VPN alone, made without them (`build.sh`), the name (`name`), and an example for compose of each |
| `list.sh` | the list of the programs of one version, which we sign |
| `publish.sh` | puts the files of one version on GitHub |
| `test/` | `e2e.sh` and `e2e.ps1`: the real installer against a real providers-svc; with stand-ins on Linux: `linux-service.sh` and `mac-service.sh`, the ways on Linux and on a Mac and which account does what, `linux-vpn.sh`, the package of the VPN from its installation to "purge", `linux-earn.sh`, how it grows and gets small again, with the real programs, `alpine.sh`, the whole way on a new Alpine in an emulated machine, `updates.sh`, how new versions come by themselves to a Debian in such a machine, also when its power goes off in the middle, `updates.ps1`, the same on Windows, where all of ours is ended in the middle, `install-with.ps1`, how both call the installer, `own-windows.ps1`, all of the Windows jobs on one small machine of our own, `list.sh`, the list of the programs of a release, `vm-tools.sh`, what it sets up for iOS builds, and `signed.py`, the way of the signed package through Apple to everybody; `on-a-mac.sh`: all that a release needs from a Mac, on one that is thrown away; `mac-parts.sh`: how the one app of a Mac grows and goes, there too, and `mac-wrong-packages.sh`: that a wrong package is refused before Apple's installer starts, with real ones; `help-over-the-line.sh`: help with signing in with the signed program of a release, over the whole line, on such a Mac too; `container-image.py`, what is in the image for Docker and Podman and what is not, and `container.sh`, all of its life in the real ones, with what `container-kit.sh` builds; `vpn-container.sh` and `vpn-container-kit.sh`, the same for the container of the VPN, against the live one |
| `auto-update/` | how a machine gets a new version without all this |
| `install-cli.sh` | another program: the command-line tool `iogrid`, which orders builds and phones |

The packages for Windows and Linux install the program and the service and point to
<https://iogrid.org/onboard>; they do not pair. The `.pkg` runs the same `install.sh`, and then
opens the page in the browser that connects the Mac
([ADR 0011](../docs/adr/0011-a-mac-joins-without-the-terminal.md)). On a Mac that is in an account
already it opens nothing and asks nothing.

## Release

1. Raise `version` in `daemon/Cargo.toml` and merge it.
2. Push the tag `provider-v<version>`. `installer-ci.yml` refuses a tag that differs
   from that version, and one that is not on `main`. What needs a Mac runs on those of GitHub. When it has none (it cancels a job that got none
   within 15 minutes), set the variable `MAC_FILES_FROM` of the repository to `iogrid` and start all jobs again (with the failed ones alone, what was skipped stays skipped, and nothing is published):
   then all of that is one order to ioGrid (`test/on-a-mac.sh`), with the key in the secret `IOGRID_API_KEY`. A commit that is not on `main`
   is not ordered, and only results of the Macs in `.github/our-macs.pub` are taken: the program runs as root on
   everybody's Mac, so nobody else's Mac makes it. An order takes the first Mac that is free: when that is another one, the run
   is red. To see before the tag whether all of it goes well, start `installer-ci.yml` by hand on `main`: it does the same and publishes nothing.
3. When all its jobs are green, it publishes the programs, the packages, the images for Docker and Podman, the phone
   for Android orders (`iogrid-phone-linux-arm64.tar.gz`, which the program for a Mac
   names by its checksum), the list of the programs (`iogridd.json`), a
   `.sha256` for each and `SHA256SUMS` into the release of the tag and into
   `provider-latest`.
4. For WinGet, start `winget-submit.yml` by hand with the version.
5. The package for a Mac comes after that, because Apple's signature is made elsewhere. The
   release of the tag has `Mac.tar.gz`, the two programs. The signing service puts
   `Mac-signed.tar.gz` beside it, and what it says of that order as `programs.json`. Start
   `mac-release.yml` with the version and the step `package`: a Mac of GitHub makes the package, and the job after it adds `iogrid-unsigned.pkg` and,
   beside it, `iogrid-unsigned.pkg.order` with the commit and the sums of what is in it. The
   signing service puts three files beside it: `iogrid-signed.pkg`, its `result.json` as
   `iogrid-signed.json`, and the seal of that as `iogrid-signed.json.p7s`.
6. Start `mac-release.yml` again with the step `publish` and with the SHA-256 of the signed
   package. That is `archive_sha256` in the log of the signing service, of its last step before it
   hands the package out. Never take it from the release: whoever can write there could change both. The run compares the package with the order, sends it to Apple, and waits up to an hour for the word.
   Only if Apple says `Accepted` it puts Apple's ticket behind the package, installs it on a Mac,
   and publishes it as `iogrid.pkg`. Otherwise nothing goes out, and `notary-log` among the results
   of the run is Apple's answer. If Apple needs longer, start the step again: a package that Apple
   has accepted is not sent twice.
   The step `try` does the same and stops before the package is installed and published. The
   package with its ticket is then the result `mac-package` of the run, for a week.

   `try` and `publish` need a Mac of GitHub. When it has none ("The job was not acquired by Runner
   of type hosted"), press "Re-run failed jobs" at that run: what is done stays done, and a package that
   Apple has accepted is not sent again. It is the Macs with an Apple chip that run out. So when that
   does not help, start the step again with `mac` set to `macos-15-intel`.

   **Without a hand:** the signing service starts both steps itself, once it has put its files into the release. It
   needs no more than the right to write there (`contents: write`):

   ```bash
   gh api repos/iogrid/iogrid/dispatches -f event_type=mac-programs-signed -f 'client_payload[version]=0.1.13'
   gh api repos/iogrid/iogrid/dispatches -f event_type=mac-package-signed -f 'client_payload[version]=0.1.13' \
     -f 'client_payload[sha256]=<archive_sha256>'
   ```

   **The small package with the VPN alone** (`macos/vpn/`) goes the same way: its program waits in the release as `VPN.tar.gz`, with
   `VPN.tar.gz.order` beside it. Its runs are its own: choose `iogrid-vpn` as `package`,
   or send `-f 'client_payload[package]=iogrid-vpn'` along. The signing service gives back `VPN-signed.tar.gz` and `vpn.json` first, then
   `iogrid-vpn-signed.pkg`, `iogrid-vpn-signed.json` and its `.p7s`. Everybody gets `iogrid-vpn.pkg`. Its app is the one in
   `Mac-signed.tar.gz`, so the step `package` needs the signed programs of both. Its step `publish` also brings the version to the Macs that
   have only the VPN: step 8.

   Before it signs, it can ask GitHub who made a file. `Mac.tar.gz` comes from `installer-ci.yml` at the tag, and
   `iogrid-unsigned.pkg` from `mac-release.yml` on `main`:

   ```bash
   gh attestation verify Mac.tar.gz --repo iogrid/iogrid --source-ref refs/tags/provider-v0.1.13 \
     --source-digest <the commit of the tag, 40 digits> \
     --signer-workflow iogrid/iogrid/.github/workflows/installer-ci.yml
   gh attestation verify iogrid-unsigned.pkg --repo iogrid/iogrid --source-ref refs/heads/main \
     --source-digest <the commit of main, 40 digits> \
     --signer-workflow iogrid/iogrid/.github/workflows/mac-release.yml
   ```

   That proves which workflow ran, of which commit: `--source-digest` names the one whose source was read, and any other one is
   refused. Without it the answer is right for every commit. It does not prove that the Mac which built it was clean, and whoever
   can push a tag can have both. So the pause before a signature, the count, and the switch that ends it belong to the
   signing service.

   All steps are red without the variable `APPLE_TEAM_ID` of the repository, the team at Apple
   that has to have signed it. They run from `main` only, with the scripts on `main`, so a fault in
   a script needs no new tag. The tag gives the source of the release, and it has to be on `main`.
   `publish` and `try` use the secrets `APP_STORE_CONNECT_KEY_ID`, `_ISSUER_ID` and `_PRIVATE_KEY`.

7. For computers with Linux and Windows, and Macs with only the VPN, to take the version by themselves, the signing service puts `iogridd.json.sig` into the
   release of the tag, beside `iogridd.json`: the Ed25519 signature over exactly the bytes of that file, in base64
   ([ADR 0029](../docs/adr/0029-a-linux-computer-updates-itself.md)). Without the signature they stay as
   they are, and the command works. A version has one list for ever: once it is signed, no job of that tag may make another
   one. `publish.sh` refuses that, and what has to change gets a new version. It asks GitHub first who made the file, as for `Mac.tar.gz`:

   ```bash
   gh attestation verify iogridd.json --repo iogrid/iogrid --source-ref refs/tags/provider-v0.1.21 \
     --source-digest <the commit of the tag, 40 digits> \
     --signer-workflow iogrid/iogrid/.github/workflows/installer-ci.yml
   ```

   The programs know the key by the variable `UPDATE_KEY` of the repository, its public half: 32 bytes in base64. A
   second one, for the day when the key changes, is `UPDATE_KEY_NEXT`. A program that is built without them does not
   update itself. The run of a tag then goes on, and says so in a warning and in its summary.

8. A Mac that has only the VPN takes the version by itself ([ADR 0035](../docs/adr/0035-the-vpn-takes-its-next-version-itself.md)) as soon
   as `iogridd.json.sig` of step 7 and `iogrid-vpn.pkg` of step 6 are both in the release of the tag. Nothing more has to be signed for
   it, and nothing else gives it to these Macs. What has to be seen before that `publish`, in this order:
   [RUNBOOKS 11.5](../docs/RUNBOOKS.md#115-before-the-small-package-goes-out). How to stop a version: [RUNBOOKS 11](../docs/RUNBOOKS.md#11-new-versions-of-the-provider-program).

The packages for Linux are signed by the job `linux-repositories` with [`linux/repo.sh`](./linux/repo.sh). Its key
is in the environment `linux-packages` of the repository, which only a tag `provider-v*` reaches, and
[`linux/iogrid.asc`](./linux/iogrid.asc) is its public half; a second copy of the key lies outside of GitHub. A pull request
makes the same repositories with a key of its own, and `test/linux-repo.sh` installs and updates from them on ten Linux systems.
`test/linux-earn.sh` needs a whole computer with systemd. The workflow runs it on Ubuntu; for the family of Red Hat start it in a machine.
The key has no end. Before it is ever changed, a version of our packages has to bring the new one to the computers.

`https://releases.iogrid.org/latest/<file>` leads to `provider-latest`, and
`https://releases.iogrid.org/v<version>/<file>` to that version. They are redirects in
`infra/k8s/traefik/middlewares.yaml`, and `ingressroutes.yaml` names them: apply the first file before the second,
or the whole address stops. Programs are called
`iogridd-<linux|darwin|windows>-<amd64|arm64>[.exe]`.

The packages for Windows are signed only where the signing secrets exist
(`windows/wix.ps1`). Without them Windows warns about an unknown publisher; the commands from
the website do not run into that. No key that signs for a Mac is in GitHub, and an unsigned
`.pkg` is never published: the build keeps it for two weeks as `mac-package-unsigned`, for our own trials.

## Tests

`installer-ci.yml` runs `test/e2e.sh` on Ubuntu and macOS (a Mac of GitHub, or of ioGrid for a release) and `test/e2e.ps1` on Windows,
with the program built in the same run, a local download server and the real
providers-svc. It checks the first installation, a restart, an update, a wrong
checksum, a program that does not come up, a `sudo` that refuses, Ctrl-C at the moments
that matter, programs started by hand, the service of an older installer, a VPN exit,
a token of another account, a suspended machine, that the token is on no command line,
and the removal. `e2e.sh` also updates a machine from release 0.1.3, which it downloads
from GitHub: on macOS that Mac then gets the real Tart and Softnet, and the uninstall has to
remove them. What a Mac gets depends on its memory, and the Mac of a pull request has another one
than that of a release. So each of them goes both ways: `e2e.sh` serves `install.sh` with 16 GB in
the place of what the Mac says, and with 8. The scripts install and remove the program for real:
run them only on a machine that can be thrown away.

`installer-ci.yml` does not run `test/updates.sh`: it needs three programs that are built for it, and emulates
another processor for about an hour. Run it by hand after a change of what gets new versions on Linux
(`daemon/crates/update`, `update_host.rs` of `platform-linux`, the parts of `install.sh` for it).
For Windows it does all of that by itself: the job `windows-updates` builds two versions and walks `test/updates.ps1`.

The same Windows steps also run without GitHub: `test/windows_steps.py` takes them out of `installer-ci.yml`, the programs and
the test programs are compiled on Linux, and `test/own-windows.ps1` runs them on a new Windows Server 2025 that turns itself off.
A new step of these jobs comes along by itself, or `windows_steps.py` says that it does not know it. Who packs them lays two things in the
root as the workflow does: `iogridd-windows-amd64.exe` after `windows/resources.sh`, and the folder `vpn-windows` that `windows/vpn/programs.sh` fills.

`test/vpn-msi.ps1` walks the package of the VPN for Windows without switching it on. How it looks, and what happens while it is on, is in
`vpn/test/msi-on-windows.ps1`, for a Windows that is thrown away.
