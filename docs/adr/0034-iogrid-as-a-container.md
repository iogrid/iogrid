# ADR 0034 — ioGrid as a container on Linux: what is offered in it, and what is not

Date: 2027-01-01. Refs #1213. Builds on [ADR 0014](./0014-programs-on-somebodys-computer.md) (the place that locks customers'
programs in), [ADR 0019](./0019-ai-on-a-macs-own-chip.md) (our own AI models), [ADR 0022](./0022-what-keeps-content-from-the-owner.md)
and [ADR 0029](./0029-a-linux-computer-updates-itself.md) (how a Linux computer updates itself).

## Context

Some people run everything on their Linux machine as a container. They do not want an installer that makes an account, a service and
files of root. Until now ioGrid came only that way. The wish was: all services as a container, where that is possible, and first the
shared internet and the graphics card.

A container is a process of the same kernel with less to see. That is enough to keep ioGrid away from the rest of the computer. It is
not enough to keep a stranger's program away from it.

## What works in a container, service by service

| Service | In a container | Why |
|---|---|---|
| Sharing the internet, as a place of the VPN | **Offered** | It needs a tunnel device, the right to set up the network **of the container** (`NET_ADMIN`) and one open UDP port. The tunnel, the rules of the firewall and the forwarding are all in the network of the container, so the network of the computer stays as it was, and all of it goes with the container |
| Sharing the internet by proxy alone | **Offered** | The program makes the connections itself. It needs no right at all |
| One's home as a place for others ("Share my internet", [ADR 0033](./0033-a-home-is-a-place-of-the-vpn.md)) | **Not offered** | It is open only in the network in which its owner has said yes, and that is known by its router. The router of a container is a bridge inside the computer, so a laptop would share every network into which it is carried |
| One's own phone through one's own home | **Works** | The line goes outwards from the program ([ADR 0020](./0020-the-vpn-through-ones-own-home.md)). No right, no port |
| Customers' programs | **Not offered** | They need a place that locks each run away: gVisor and containerd, run by root ([ADR 0014](./0014-programs-on-somebodys-computer.md)). In a container that place needs `SYS_ADMIN` and mounts of its own, so `--privileged` in all but name, or the socket of Docker, which is root on the computer. Both would give a stranger's program a shorter way to the computer than it has today. A container alone is no such place |
| AI models on a graphics card | **Not offered yet.** The card is seen and named, nothing uses it | On Linux a model comes as a program of a customer and runs only in that same place. Our own models, which need no such place because no stranger's code is in them, exist only for the chips of Macs |
| AI models without a graphics card | **Not offered** | The same, and a processor alone is too slow for what we sell |
| Android phones, builds for iPhone and Android | **Not offered** | They are virtual machines on Macs. On Linux nothing of this exists, with or without a container |

Who names something that is not offered gets a plain sentence, and the container ends. It never runs with less than it was asked for
and keeps quiet about it.

**The way to the graphics card**, when it comes: one of our own models in a second container beside this one, on a network that only
these two have. Then this one still needs neither the socket of Docker nor a right more, and the one with the card has no internet.
For this our models have to exist for such cards, and nobody has measured one yet (#864). Nothing on the website promises it before.

## Decision

1. **One image for each version, amd64 and arm64, around the program of the release.** It is the program for Linux with its C library
   inside (`iogridd-linux-musl-*`), the same bytes that our signed list names, checked by their sum and never built a second time.
   Beside it are only the tools it calls: `curl` with the certificates of the web, `ip` and `iptables`, from Alpine's signed packages.
   No shell, no package manager, no program with the rights of somebody else.
2. **A file of the release, no registry.** `iogrid-container-amd64.tar.gz` with its sum, for `docker load` and `podman load`. The name
   of the image begins with `localhost/`, so that no Docker looks for it at a stranger's when it is missing. Name and registry are one
   value (`installer/container/name`).
3. **Its own account, no rights, a root that cannot be written.** The commands that we give say `--read-only --cap-drop ALL`. What one
   service needs more stands only in the command of that service. For the VPN that is `--cap-add NET_ADMIN`, `--device /dev/net/tun`,
   the switch for forwarding in the container's network, and the port. Never `--privileged`, never the socket of Docker, and never the
   network of the computer: there our rules would stay behind when the container is gone.
   *Pattern: least privilege for each workload.*
4. **The first process is a keeper, and it is the same program** (`iogridd container`). It reads the choice, connects the computer with
   the account, starts `iogridd run`, hands on the signal to stop, and starts again what ended. It is not a shell script, because then
   the image would need a shell. *Pattern: a supervisor with one child; a level-triggered choice at each start.*
5. **The choice stands in the command that makes the container,** with the names that `iogridd configure` has
   (`IOGRID_SHARE_CONNECTION=yes`), or in a file for `--env-file`. Nothing named, nothing shared, whatever an earlier container on the same
   state had. A no by hand (`iogridd configure --share-connection false`) counts at once and holds over a restart; only a container with
   another choice changes it. A yes by hand only takes back one's own no: it never adds what the command does not name.
6. **The code of the account comes by a file or is typed, never by the environment.** `docker inspect` shows the environment to everybody
   who may use Docker, for as long as the container is there. A container with `IOGRID_PAIR_CODE` in it ends and says so. The file is
   `/run/secrets/iogrid-pair-code`, where Docker and Podman put a secret, or the code is typed into `docker exec -it iogrid iogridd pair`.
7. **All state is in one volume, `/var/lib/iogrid`:** the key, the settings, a newer program. A new container with it is the same computer.
   Without it, it is a new one.
8. **The health check is true, and not only "a process is there".** It is healthy when the computer is connected with an account, our
   service has answered the program since it started, and, where the connection is shared with the VPN, the tunnel is set up. When the
   internet of the home fails later, a container does not become ill: nothing in it is broken.

### New versions by themselves

[ADR 0029](./0029-a-linux-computer-updates-itself.md) holds: the same list, the same signature, the same three ways, the same proof and
the same way back. This is only what is different.

- **Root cannot write, and there is no systemd.** So the keeper does the job, and a new program lies in the volume, together with its list
  and its signature.
- **The program in the volume is checked at every start,** with the key in the image: signature, size, sum, version. The keeper starts
  it only when it is newer than the one of the image. Otherwise it starts the one of the image, which nobody can change.
- **It does not start, or it does not reach our service and the computer does:** back to the one before, and this version is not tried
  again, as everywhere. One that proved itself and later ends three times in a row within a minute loses its place, and the program of the
  image goes on.
- **Only the program gets new by itself.** `curl`, `iptables`, the certificates and the keeper are those of the image, until its owner
  loads a newer one. `iogridd status` says which version runs and which one the image has.

### What must stay the same between versions

The keeper of an OLD image starts newer programs, so beside what ADR 0029 lists these are for ever: `iogridd run` with
`IOGRID_STATE_DIR`, the variables `IOGRID_CONTAINER` and `IOGRID_KEEPER`, that a program with `IOGRID_KEEPER` takes the rights it was
given for itself (below), exit code 75 for "start me again at once", and the names of the files in the folder `update` of the volume.

### How a program without root gets the one right

Docker gives `--cap-add` to root alone. An account of its own gets the right only through the file of the program. So the program in the
image carries the mark that it **may** have `NET_ADMIN`, and not that it must: without `--cap-add` it starts as well, and has nothing. The
keeper takes the right, hands it on to its child, and then closes the door (`no_new_privs`): after that nothing in the container can get
more, whatever file it starts.

## What somebody could do

| Who has | can | cannot |
|---|---|---|
| a customer's connection | use the internet of the home within the same rules as on every other place: ports of his own, no address of the home, no address of Docker's own networks | reach the container or the computer |
| the program in the container | read the key of this computer and the connection's traffic, as on every other place; change the network of the container; put a genuine newer version of ours into the volume | write into the image, get a right more, start a program of his that survives the next start, reach files of the computer or Docker |
| the volume, and so mostly root on the computer | be this computer towards us | bring a program in that we have not signed |
| our download server, or the network | hold updates back | serve another program to one that runs already. Whoever loads the image for the first time trusts the address, as with the install command |
| a list of the Docker of this computer (`docker inspect`) | see what is shared | see the code or the key |

A hole in the kernel is a hole for a container too. That is why nobody's program but ours runs in it.

## Consequences

- People with Linux get a third way, beside the install command and the packages. `docker rm` takes the program, its rules and its tunnel
  away. The state is the volume's, and the computer stays on the page of the account until its owner takes it out there.
- A computer that is shared twice, by the install command and by a container, is two computers for us. The container sends no mark of the
  computer, as always in one ([`same_computer.rs`](../../daemon/crates/transport/src/same_computer.rs)).
- Where the mark on the file does not count (a storage of Docker that drops it, a volume for its images that is mounted `nosuid`,
  `--security-opt no-new-privileges`), the keeper says that it has no right to set up the network, and ends.
- A release has two files more, and its job builds them before anything is published.

## Measured

With `installer/test/container.sh` on an emulated ARM computer, in Docker 29.10.2 and in Podman 6.2.1 as root and as a person, with the
commands of the guide and our own services beside it:

- **A phone** goes through the container and comes out with the address the home is seen under. No process in it is root's, and each has
  `NET_ADMIN` alone. By proxy alone none has any right. The tunnel is not among the networks of the computer.
- **A no** stops the phone within two seconds. A yes brings it back.
- **The end:** `docker stop` takes less than ten seconds, without an error. A new container with the volume is the same computer, one with
  another volume is another one. After the line for "Away again" neither a container nor a volume nor an image is left.
- **New versions, in Docker:** one that does not start goes back to the one before, and our service reads it as failed. The next one comes by
  itself, with the same rights and the same computer, a phone goes through it, and it stays in a new container. A program in the volume that is
  not ours does not start.

The image of the release went as far as the code of an account there, because its program trusts our real services alone. From there on it
was the same code, built for the trial. Nobody has seen a container on a computer with a graphics card (#864), behind the router of a real
home, or on Intel and AMD yet. The job in `installer-ci.yml` does the last of these.

## Not chosen

- **Root in the container:** it would save the mark on the file. A hole in `curl` or `iptables` would then be root's, with one wall less.
- **A new image by itself** (a second container that watches, with the socket of Docker): whoever has that socket has the computer.
- **The program of the volume without a check, because the volume is ours:** then whoever gets into the program once stays for ever.
- **gVisor inside the container without a network and without rights** (its own rootless way): it needs user namespaces within the
  container, which the usual Docker refuses, and nobody has measured it with a customer's program.
- **The format of OCI for the file:** Podman then drops the health check. The older format of Docker loads everywhere.
- **Alpine's base image:** it brings a shell and a package manager that the program does not need.

**Status:** Accepted
