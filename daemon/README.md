# iogridd — Rust provider daemon workspace

This is the Cargo workspace for **iogridd**, the iogrid provider-side daemon. The daemon runs on every supply-side PC / Mac and is responsible for:

- maintaining a persistent bidirectional gRPC stream to the iogrid coordinator,
- accepting and isolating workloads (bandwidth, Docker, GPU, macOS / iOS builds),
- enforcing local pre-flight anti-abuse filters that mirror the server-side rules,
- gating activity on caps + calendar + idle-detection,
- exposing a localhost HTTP+SSE bridge so the web management plane can read state and mutate config.

The architecture lives in `../docs/ARCHITECTURE.md`. This README is the operator surface for the codebase.

## Layout

```
daemon/
├── Cargo.toml                 [workspace manifest]
├── rust-toolchain.toml        [pinned stable 1.95]
├── .cargo/config.toml         [release lto=fat, strip, codegen-units=1]
├── Makefile                   [fmt / lint / test / build / per-target release]
└── crates/
    ├── core/                  supervisor — tokio runtime + state machine, daemon binary `iogridd`
    ├── transport/             bidi gRPC stream to coordinator (tonic, rustls mTLS)
    ├── routing/               WireGuard tunnel + SOCKS5 acceptor (boringtun + socks5-server, feature-gated)
    ├── workload-docker/       bollard-driven Docker runner (gVisor / Kata / Hyper-V isolation)
    ├── workload-gpu/          NVML on Linux/Windows, MLX/Metal on macOS (feature-gated)
    ├── workload-ios/          iOS builds, each in its own Tart VM; used on macOS only
    ├── anti-abuse/            local pre-flight filters mirroring antiabuse-svc
    ├── scheduler/             caps + calendar + idle state machine
    ├── ui-bridge/             axum HTTP+SSE on 127.0.0.1:7777 (`/state`, `/audit`, `/config`; `/connect`, the way back from the browser)
    ├── platform-mac/          IOKit idle, the service of macOS and its account
    ├── platform-linux/        systemd user unit paths, XScreenSaver idle (cfg-gated)
    └── platform-windows/      Windows Service paths, GetLastInputInfo idle (cfg-gated)
```

Each crate exposes only its trait + value types and a scaffold no-op / in-memory implementation. Concrete platform / vendor backends are added behind explicit Cargo features so contributor `cargo check` finishes in seconds.

## Quickstart

```bash
make fmt-check    # rustfmt --check
make lint         # clippy -D warnings (workspace-wide, all targets)
make test         # cargo test --workspace --all-targets
make build        # debug build
make build-release
```

Run the program from source:

```bash
cargo run -p iogrid-core --bin iogridd -- run
```

| Command | What it does |
|---|---|
| `iogridd run` | runs in the foreground; launchd, systemd and the Windows service manager start this |
| `iogridd pair` | gets this machine its identity, with a token from <https://iogrid.org/onboard>. It asks for the token, or reads it from `IOGRID_PAIR_CODE` or the standard input: other people can read a command line. The same token again is the same machine. `--check` only asks whether the server would accept it. Exit code 5: the machine is in another account, `--change-account` moves it |
| `iogridd status` | says whether it is up and paired, and on a Mac whether it builds iOS apps. Exit code 0: both, 3: not running, 4: running but not paired |
| `iogridd connect` | opens the page in the browser that connects this Mac with an account, or changes what a connected one does for others ([ADR 0011](../docs/adr/0011-a-mac-joins-without-the-terminal.md)). The icon at the top of the screen does the same. `--print` only says the address, which has a secret for 30 minutes in it |
| `iogridd pause`, `iogridd resume` | takes no new work until `resume`, also after a restart |
| `iogridd [options] configure` | keeps the options in `config.toml`. On a Mac with `sudo` |
| `iogridd signing-key` | prints the public key with which this Mac signs what builds return, and its fingerprint |
| `iogridd uninstall` | removes the service, the identity and the settings, from the state folder that the service uses. A Linux system service: with `sudo`. On a Mac it asks for the password, and removes the VMs, the images, the tools and the account too |

The state folder is `~/.iogrid`, on Windows `%ProgramData%\iogrid`; `--state-dir` or
`IOGRID_STATE_DIR` names another one. On a Mac the service has `/private/var/iogrid`, and the
commands that only ask or pause reach it through a socket (`crates/core/src/control.rs`). How people install it:
[`../installer/README.md`](../installer/README.md).

## Target matrix

| Target triple                 | Runner OS (CI)  | Artifact       |
|-------------------------------|-----------------|----------------|
| `aarch64-apple-darwin`        | `macos-latest`  | `iogridd-aarch64-apple-darwin` |
| `x86_64-apple-darwin`         | `macos-latest`  | `iogridd-x86_64-apple-darwin`  |
| `x86_64-unknown-linux-gnu`    | `ubuntu-latest` | `iogridd-x86_64-unknown-linux-gnu` |
| `aarch64-unknown-linux-gnu`   | `ubuntu-latest` | `iogridd-aarch64-unknown-linux-gnu` (cross via `aarch64-linux-gnu-gcc`) |
| `x86_64-pc-windows-msvc`      | `windows-latest`| `iogridd-x86_64-pc-windows-msvc.exe` |

The full matrix runs in `.github/workflows/daemon-ci.yml` on every pull request and every push to `main` that touches `daemon/`, and on every `v*` tag.

## Feature flags

| Crate                  | Feature       | What it pulls in |
|------------------------|---------------|------------------|
| `iogrid-routing`       | `routing-real`| boringtun + socks5-server (real WG + SOCKS5) |
| `iogrid-workload-docker` | `docker-real` | bollard (real Docker daemon client) |
| `iogrid-workload-docker` | `integration-docker` | bollard + the live-host integration test under `tests/integration_docker.rs`. Requires a reachable Docker daemon. |
| `iogrid-workload-gpu`  | `gpu-real`    | bollard with NVIDIA Container Toolkit runtime (Linux/Windows). Refer to `iogrid_workload_gpu::NvidiaContainerRunner`. |
| `iogrid-workload-gpu`  | `gpu-mlx`     | Apple-Silicon MLX runner (`MlxRunner`). Pulls a pre-built `ghcr.io/iogrid/mlx-runtime` image via Docker Desktop, passes the customer `MlxSpec` (`model_name` / `vram_gb_required` / `batch_size` / `prompt`) as env vars, captures inference stdout. Requires macOS 14+ on `aarch64-apple-darwin`; off-target builds keep the stub. |
| `iogrid-workload-gpu`  | `integration-mlx` | Live-host MLX integration test (off by default; flips on `gpu-mlx`). Only meaningful on a self-hosted Apple-Silicon runner with Docker Desktop + the `mlx-runtime` image pre-pulled. |

Default builds do NOT enable these — the scaffold compiles and passes tests on every supported target with zero vendor dependencies. CI exercises the default profile across all five targets, plus a sanity-check job that flips `routing-real` + `docker-real` on Linux.

> **Local-test gotcha:** modules gated behind `routing-real` (e.g. `boringtun_impl` — the real WireGuard data plane) **and their unit tests** are compiled *out* of a bare `cargo test -p iogrid-routing`, which then reports green **without ever running them**. To actually exercise them locally, run `cargo test -p iogrid-routing --features routing-real` (or `cargo test --workspace --all-targets`, what CI runs — `crates/core` pulls in `routing-real` via feature unification). A green `-p iogrid-routing` on its own does **not** mean the boringtun code was tested.

## Workload runners

The daemon ships three workload-execution engines (PRs #12, #13, #14):

* **`iogrid-workload-docker`** — bollard-backed Docker runner. Pulls only from images on the anti-abuse registry allowlist (`docker.io`, `ghcr.io`, `registry.iogrid.org`, `public.ecr.aws` by default), creates a container with cgroup CPU/memory caps, read-only rootfs, `no-new-privileges`, all caps dropped, attached to the iogrid-managed `iogrid-egress` bridge so customer outbound traffic flows through the same SOCKS5 / anti-abuse pipeline as the bandwidth workload. Wall-clock time-boxed by `timeout_secs`; logs captured + capped at 1 MiB; container + image cleanup on exit.
  * Requirement: **Docker Engine / Docker Desktop** on the provider machine. Mac users: install Docker Desktop and ensure the `docker` CLI is on `$PATH` (see issue #81). Linux: any recent Docker Engine works; for hardened isolation pin the container runtime to `runsc` (gVisor) or `kata`.
  * To use the live bollard runtime, build the daemon with `--features docker-real` (pulls bollard into the workspace) and call `BollardDockerRunner::connect_local`.
* **`iogrid-workload-gpu`** — GPU container runner. Two backends, picked by `cfg`:
  * Linux/Windows with `gpu-real`: bollard + `host_config.runtime = "nvidia"` (NVIDIA Container Toolkit). Requires the NVIDIA driver + container toolkit pre-installed on the host.
  * macOS aarch64 with `gpu-mlx`: real `MlxRunner` (issue #13). Strategy is to run a pre-built `ghcr.io/iogrid/mlx-runtime` container via Docker Desktop — the image ships Apple's MLX wheels (`mlx`, `mlx-lm`, `mlx-vlm`); the runner passes the customer assignment (`MlxSpec { model_name, vram_gb_required, batch_size, prompt }`) as `MLX_MODEL` / `MLX_VRAM_GB` / `MLX_BATCH_SIZE` / `MLX_PROMPT` env vars, waits for the container to exit, and streams inference stdout (capped at 1 MiB) back to the coordinator. The container has no host networking, `readonly_rootfs`, `no-new-privileges`, all caps dropped — same anti-abuse posture as the CUDA path. A lower-level objc2 → MLX C API binding is the planned faster follow-up.
    * **Requirement: macOS 14 (Sonoma) or newer + Apple Silicon.** Apple's MLX framework is Sonoma+. `MlxRunner::connect_local` runs `sw_vers -productVersion` at startup and returns `GpuError::HostTooOld` on older versions; the supervisor must NOT advertise `GPU_MLX` workloads on older hosts.
    * **Requirement: Docker Desktop** running locally (the runner reuses bollard's default unix-socket transport).
    * Off-target builds (Linux, Windows, x86_64-apple-darwin) compile the `MlxStubGpuRunner` instead — every assignment returns `BackendUnimplemented`. The same stub is selected on `aarch64-apple-darwin` when the crate is built without `--features gpu-mlx`.
  * The supervisor must therefore filter eligible workload types it advertises based on the runner's `backend()` slug (`"nvidia"`, `"mlx"`, `"mlx-stub"`, `"noop"`).
* **`iogrid-workload-ios`** — iOS and Android builds. See [below](#ios-builds).

The supervisor (`iogrid_core::WorkloadRouter`) decodes `DispatchFrame::NewAssignment` envelopes and routes them to the right runner. It tracks active assignments in `ActiveRegistry`, surfaces `running` → `succeeded` / `failed` / `timed_out` / `cancelled` `Update` frames back to the coordinator, and revokes every in-flight runner when the scheduler flips to `Paused` or when the daemon shuts down.

## iOS builds

The program asks the coordinator for builds every ten seconds and runs each one in a
fresh Tart VM (`crates/workload-ios`). The contract with the coordinator is
[ADR 0003](../docs/adr/0003-ios-build-delivery.md), the reasons for the isolation are in
[ADR 0001](../docs/adr/0001-ios-build-isolation.md).

- The source, settings and secrets go into the VM over standard input, the results come
  out as a stream. On the Mac they are in no file and in no command line. The source is
  fetched while the VM starts: up to 64 MB of it wait in the memory of the program.
- The VM is deleted after success, failure, time limit and cancellation, and when the
  program ends. After a crash or a restart of the Mac, the next start does it. Only VMs
  and folders named `iogridd-ios-<attempt id>` or `iogridd-android-<attempt id>` are ever
  deleted.
- It needs macOS 15 or newer, 16 GB of memory (24 GB for two iPhone builds at a time), and
  Tart and Softnet in `/usr/local/libexec/iogrid`, where `installer/install.sh` puts them. A
  Tart of the owner is not used and not touched. Nobody has to be signed in.
- launchd starts each VM, by the service `org.iogrid.vm-host`: macOS gives the keys of its
  hardware only to a VM that launchd itself has started (`crates/workload-ios/src/vm_host.rs`,
  ADR 0001, Addendum 15).
- When the owner says yes in his browser and the tools are not here, the service
  `org.iogrid.tools` gets them as root (`crates/workload-ios/src/tools_job.rs`, ADR 0011).
- The VMs, the images and their downloads are in the folder `tart` below the state folder.
- With `ios_runner = "native"` a build runs in a folder below `ios-builds` in the state
  folder instead. The Mac then gets only builds that its owner has submitted, also when it
  is trusted, and none with a signing certificate.
- While a build runs the program looks at the free space every second. Below 15 GB
  it stops the build and deletes the VM; the customer does not pay. The same when three
  looks in a row bring no answer, each within five seconds.
- After a VM that did not start the Mac takes no build until a trial start works. The
  first trial comes after one minute, the next ones later and later, at least every half
  hour. Each takes another image that is on the Mac.
  When one starts, only builds with the images that failed go to other Macs, and those
  images get trials of their own, later and later, up to every eight hours.

| Setting in `config.toml` | Option of `iogridd ... configure` | Normally |
|---|---|---|
| `share_connection`: customers use the internet through this machine's connection, by proxy and VPN. A missing line means no. `no` counts at once and ends what is open, `true` with the next start | `iogridd configure --share-connection yes`, behind the word `configure` | `false` |
| `ios_runner`: `off` until the owner says yes; `auto` in older files means `off` | `--ios-runner off\|tart\|native` | `off` |
| `android_builds`: Android apps too, see [below](#android-builds) | `--android-builds true` | `false` |
| `web_url`: the website of another iogrid server, for `iogridd connect` | `--web-url` | `https://iogrid.org` |
| `ios_max_builds`: how many run at the same time. Two for the iPhone only with 24 GB of memory and 10 processors; one for Android beside one for the iPhone where [the memory is left](#android-builds) | `--ios-max-builds 1\|2` | 1 |
| `ios_keep_images`: how many VM images to keep for iOS. For Android there is always one | `--ios-keep-images` | 2 |
| `ios_without_home_address`: build also while the home's address is not known; a build could then reach what the router has opened to the internet | `--ios-without-home-address true` | `false` |
| `ios_min_free_gb`: below this no build starts. The first image needs its own size on top | `--ios-min-free-gb` | 40 |

**The home's address comes first.** No build in a VM begins before the program knows which
address the home has on the internet, because the VM must not reach it. The coordinator tells
it, or public STUN servers where the coordinator cannot see it. `iogridd status` says when the
Mac waits for that. When the coordinator is silent for a minute, the Mac takes no
new build until it is back; a running one goes on.

**A pause is for builds too.** While the owner has paused the program, or ioGrid has paused
the Mac, it takes no new build and fetches no image. A build that runs already goes on to
its end. The other rules do *not* hold builds back: the hours, `idle_only`, and the limits
for processors, memory and traffic. A build takes more than those limits by itself and would
stop itself. Whoever wants no builds while he works at the Mac pauses the program or sets
`ios_runner = "off"`.

**Its owner can switch it off from anywhere, and on only at the Mac.** What he switches off
under "Your machines" on the website comes with the answer to the next poll (`switch_off`). The
program writes it into `config.toml` with its number (`last_switch_off`), takes nothing new, lets
builds end, and starts again. Then it deletes the images and downloads of what is off
(`give_space_back`), and Tart and Softnet when both are off. `ios_runner = "native"` is never
changed that way ([ADR 0011](../docs/adr/0011-a-mac-joins-without-the-terminal.md)).

**What the owner of a Mac could still see.** While a build runs, the code, the secrets
and a signing key are in a VM on the owner's machine. The program does not show them, but
a determined owner can copy the VM's disk or memory and read them. Nothing on Apple
Silicon prevents that. Therefore such builds go only to Macs that ioGrid trusts, and
whoever cannot accept it lets the build return an unsigned archive of public code and
signs it at home.

### The images

A build needs an image with macOS, Xcode and the iOS platform. The program brings it by
itself when it is needed: made on this Mac from a small base and the Mac's own Xcode where
that is possible, otherwise ready-made. Into a ready-made one it looks once, in a copy: if
CocoaPods does not work there because of version 3 of the gem `json`, that version goes.
Then it starts the iPhone in a copy for the first time, which takes minutes and which each
build would wait for otherwise. That runs in the place of a build: with two places beside
another build, with one only while there is none, and a build that needs the place or its
memory ends it.
The owner can do it himself:

| Command | What it does |
|---|---|
| `iogridd ios-image list` | the images that are here, what each was made of and what it takes, whether CocoaPods works in it and its iPhone has started, and what is going on |
| `iogridd ios-image make [--xcode <app>]` | makes the image, or goes on with one that was begun. It says what each step did, how long it took and what it takes |
| `iogridd ios-image make --android` | the same for the image with Linux for Android builds |
| `iogridd ios-image get <version>` | fetches the ready-made image for this version of Xcode |
| `iogridd ios-image delete <version>\|android\|--all` | deletes images |

`iogridd image` is another name of the same command.

Sizes, reasons and the contents are in [ADR 0001](../docs/adr/0001-ios-build-isolation.md),
Addendum 13.

### Android builds

With `android_builds = true` the same Mac takes orders for Android too, beside
`ios_runner = "tart"` or with `ios_runner = "off"` only those. The contract is
[builds-v1](../docs/contracts/builds-v1/README.md), the reasons are in
[ADR 0007](../docs/adr/0007-android-builds-and-demos.md). All that is said above holds: one VM per
order, Softnet, the home's address first, the pause, the limits, the results, the log, and
nothing of it is left afterwards. What differs is in `crates/workload-ios/src/platform.rs`:

- The VM has Debian 13. This Mac makes its image itself and hands it on to nobody
  (`src/android.rs`): the base, Java 17, Node 22 and Android 14 from its open sources by their
  checksums, the rest from Debian's signed packages. It takes about 8 GB, and `ios_keep_images`
  does not count it.
- Orders and the list of images call it `iogrid-android:1`, whatever its recipe. When an update of
  this program has another recipe (`RECIPE` in `src/android.rs`), the Mac makes the image anew once
  no build runs. It takes no build for those minutes, and deletes the older image afterwards. If the
  new one fails or has no space, builds go on in the older one, and `iogridd status` says why.
- For npm packages with a part in C or C++ it has `make`, `g++` and Python. For React Native each VM
  gets `android/iogrid.gradle` and `android/iogrid-hermesc` at its start: they give its Gradle plugin
  Hermes' compiler, which it does not find on Linux for arm64 by itself.
- Google's programs for Linux are made for Intel. Apple's Rosetta runs them in the VM, so it
  has to be on the Mac: `softwareupdate --install-rosetta`. Without it the Mac takes no order
  for Android, and `iogridd status` says so.
- Google's kit is in no image. Each VM fetches it from Google for its one order (140 MB,
  `android/iogrid-kit`), before the customer begins to pay, and only while the licence and each
  file are those that iogrid knows. Should Google change one, the Mac takes no more orders for
  Android until it has a newer iogridd. A VM that shows a demo gets no kit.
- An order says how much memory it needs, and it gets no more than is left beside the builds
  that run and 4 GB for the owner. With `ios_max_builds = 2` a demo (4 GB) runs beside an
  iPhone build (8 GB) on a Mac with 16 GB. An Android build (12 GB) has such a Mac to itself.
- Where two VMs may run at the same time, each gets half of the processors that the owner
  leaves (all but two), and at least four: 4 and 4 of 8. So with `ios_max_builds = 2` an iPhone
  build on such a Mac has 4 instead of 6, also when nothing runs beside it.
- The phone is a container in the VM. The VM is the border for a stranger's app, the container
  is none; nobody can sign in to the VM over ssh. The program `iogrid-phone` comes from
  `demo-device/kit-android.sh --phone` as an archive beside the release, and the build of the
  release has its address and checksum in `IOGRID_PHONE_URL` and `IOGRID_PHONE_SHA256`. Without
  them, and when a phone does not start, the image still builds, and `iogridd status` says why
  there is no phone.

### The signature under the results

The program signs what a build in a VM returns, for the iPhone and for Android, so that the
customer need not believe the service. It is a signature under the list of the files, not one in
an app, which its owner makes himself. The key is made at the first need and stays in the state folder as `signing.key`.
**Give the public key to your customers yourself**: `iogridd signing-key` prints it with
its fingerprint and the time when it was made. Tell them on the same way before you build
with a new key. You get one after `iogridd uninstall` and after `iogridd pair
--change-account` into another account; an update keeps the old one. If the file is gone,
the program makes a new key too. Its log says so, and `iogridd status` shows which key it has
and since when: is that later than you told your customers? If the Mac is lost, or others have read its disk or a backup of
it, tell them at once. Content and limits:
[ADR 0003](../docs/adr/0003-ios-build-delivery.md), addendum on signed results.

A build without a VM (`ios_runner = "native"`) gets no signature, because its commands can
read the key. So a Mac that goes from there to VMs needs a new one: delete `signing.key` as
an administrator, and `iogridd signing-key` makes and prints the next.

### What only a real Mac can show

The tests of the crate run whole builds and the making of an image on Linux, with a
stand-in for `tart` and the commands of macOS (`crates/workload-ios/stand-in`).
`coordinator/tests/builds` runs the whole program on the same stand-in, with the real
services. The stand-in proves what the program asks Tart to do, not that Tart and macOS do
it. Check that on a Mac with Apple Silicon before others build on it. `T` in the table is
Tart as the service calls it, in a terminal of an administrator:

    alias T='sudo -u _iogrid env HOME=/private/var/iogrid TART_HOME=/private/var/iogrid/tart PATH=/usr/local/libexec/iogrid:/usr/bin:/bin:/usr/sbin:/sbin /usr/local/libexec/iogrid/tart.app/Contents/MacOS/tart'

A VM that is started like this gets no key from macOS and ends at once, so the steps on the
network look into the VM of a build. It is one of a public app with the command
`sleep 1800`; `V` is its name in `T list`.

| # | Do | Expect |
|---|---|---|
| 1 | Run the install command with `IOGRID_IOS_RUNNER=tart` | one question for the password at most |
| 2 | `id _iogrid`, `dscl . -read /Users/_iogrid UserShell`, `sudo -u _iogrid ls ~` | a number from 450 to 499, the group `_iogrid` with the same number, neither `staff` nor `admin` (macOS adds the groups of every account, such as `everyone`); `/usr/bin/false`; `Permission denied` |
| 3 | `ls -l /usr/local/libexec/iogrid/softnet`, `ls -ld /usr/local/libexec/iogrid /private/var/iogrid` | `-rwsr-x--- root _iogrid`; `drwxr-xr-x root wheel`; `drwx------ _iogrid _iogrid` |
| 4 | `sudo launchctl print system/org.iogrid.daemon`, `sudo launchctl print system/org.iogrid.vm-host` | the first runs, `username = _iogrid`; the second waits, `/Library/Application Support/iogrid/vm.sock` is its socket |
| 5 | `iogridd ios-image list` every few minutes | first what is going on, then an image that builds use until this Mac has made a newer one, and some minutes later that newer one, whose iPhone has started once |
| 6 | `iogridd status` | `iOS builds: ready, each build in its own virtual machine`. If it says that the server has not told the home's address, `curl -4 https://api.iogrid.org/api/v1/providers/address` shows what the server says |
| 7 | Send a build of a public app with `artifact_paths` | it succeeds, the `.ipa` opens, `T list` shows no `iogridd-ios-` |
| 8 | Send the build with `sleep 1800`. `ps -axo user,pid,ppid,command \| grep "[t]art run"` | it runs as `_iogrid`, its parent is process 1, `--net-softnet-block=` has `@host,224.0.0.0/4`, the home's own address outside with `/24` and `out proto tcp port 25`; no secret and no setting of the build |
| 9 | `ps -axo user,command \| grep "[s]oftnet"` | one for each VM. It runs as `_iogrid`: it needs the rights of root only for its start |
| 10 | `T exec V curl -sI https://github.com` | `HTTP/2 200` |
| 11 | Turn on Remote Login on the Mac. `T exec V route -n get default` shows the gateway, which is the Mac; `T exec V nc -z -G 5 <gateway> 22` | exit code 1 |
| 12 | The same with the Mac's address at home (`ipconfig getifaddr en0`), port 22, and with the router's address (`route -n get default` on the Mac), port 80 | exit code 1 both times |
| 13 | `T exec V nc -z -G 5 gmail-smtp-in.l.google.com 25` | exit code 1 (on macOS 15 it may be 0, see ADR 0001) |
| 14 | Send a build with an uploaded source of about 1 GB and look at `tart` in Activity Monitor | it stays far below 1 GB |
| 15 | During the build with `sleep 1800`: `sudo kill -9 $(pgrep -x iogridd)`, and one minute later `T list` | no `iogridd-ios-`, and `ps` shows no `tart run` |
| 16 | The same with a restart of the Mac, and nobody signs in; over ssh `iogridd status`. With FileVault nothing runs, not even ssh, until somebody types the password at the Mac | it runs, `iOS builds: ready`, and no `iogridd-ios-` is there |
| 17 | During such a build: `sudo launchctl kill SIGTERM system/org.iogrid.daemon`. When `pgrep -x iogridd` finds nothing any more: `T list`. Start it again with `sudo launchctl kickstart system/org.iogrid.daemon` | it ends within 45 seconds, and no `iogridd-ios-` is left before it starts again |
| 18 | Cancel such a build at the service. Then `iogridd pause` during another one, and send a third | the VM of the first is gone within 30 seconds; the second one ends as it should; the third waits, and `iogridd status` says that the machine is paused. `iogridd resume` lets it go on |
| 19 | Send a build with a certificate and a profile made for this test, and the command `security find-identity -v -p codesigning && xcodebuild ... archive` | the identity is listed, the archive is signed |
| 20 | `sudo chmod u-s /usr/local/libexec/iogrid/softnet`, `iogridd status` one minute later, then the install command again | first `cannot build: Softnet ... has no administrator rights`, then `ready` |
| 21 | Send a build with the command `mkfile -n 200g big; dd if=/dev/zero of=fill bs=1m`, on a Mac with about 60 GB free, and watch `df -g ~` | near 15 GB free the build ends with exit code -1 and a note about the space, the VM is gone, and the space is back a minute later |
| 22 | Send a build with the command `pkill -9 -f tart-guest-agent; sleep 60`, and one with `kill -9 $PPID` | what ends each of them: exit code 137 if the VM still answers, -1 if macOS does not start the agent again |
| 23 | With one image there and less than 125 GB free, send a build with an older Xcode version | it waits because no Mac has the image, and builds with the first version still run |
| 24 | Send a build with the command `time xcrun simctl bootstatus "iPhone 17" -b`, once with an image that an older version has made and once with the new one | the new one is minutes faster, and as fast as the making said for its copy. If `iogridd status` says that a build waits longer for its simulator, it names the reason |
| 25 | On a Mac whose image an older version has made: the install command, then `iogridd ios-image list` every few minutes, and a build with `sleep 60` while it says that the image is an older one | the build runs in the older image. Nothing is downloaded. The new image takes the place of the old one, and `T list` shows one image |
| 26 | On a Mac without Rosetta: `iogridd --android-builds true configure` and a restart of the service, `iogridd status`; then `softwareupdate --install-rosetta`, and `iogridd ios-image list` every few minutes | first `no Android builds: Apple's Rosetta is not on this Mac`, builds for the iPhone go on; then the image is made, and the list names `iogrid-android:1`. If it says that its phone does not start, it says why |
| 27 | Send an Android build with `./gradlew assembleDebug` of a public app, and one with `uname -m; ls $ANDROID_HOME; adb version; sleep 1800`. During the second: steps 8 to 12 | the `.apk` opens on a phone; `aarch64`, the three parts of the kit; steps 8 to 12 as for the iPhone, and `--rosetta=rosetta` in step 8 |
| 28 | On a Mac whose image for Android 0.1.5 has made: the install command, `iogridd ios-image list` every few minutes, and an Android build with `sleep 60` while the list says "until this Mac has made a newer one" | the build runs in the older image, and nothing is made beside it. Then the new image takes its place, and the list shows one with "recipe 2" |
| 29 | Send an Android build with `npm ci && cd android && ./gradlew assembleRelease` of a public app with React Native, and one with `npm install bufferutil && ls node_modules/bufferutil/build/Release/*.node` | the first ends with an `.apk`, and the log has no "OS not recognized"; the second names `bufferutil.node`, which was compiled there |
| 30 | `iogridd uninstall`, then `id _iogrid` | it names what it removed and what stays; `no such user`, or over `ssh` the line that deletes the account in the Terminal; `/usr/local/libexec/iogrid` and `/private/var/iogrid` are gone, a Tart of the owner is untouched |

## Auto-update (issue #59)

Not working yet and off by default: the program trusts only a placeholder key, and no
signed manifest is published. `installer/auto-update/README.md` says what is missing.
People update with the install command.

CLI:

```bash
iogridd update --check     # poll once, print JSON outcome
iogridd update --apply     # rename .new over current binary
iogridd update --rollback  # restore .old binary
```

Config (in `config.toml` in the state folder):

```toml
[updater]
manifest_url       = "https://updates.iogrid.org/manifest.json"
channel            = "stable"   # or beta / edge
disabled           = true       # default: opt-in
poll_interval_secs = 21600      # 6h, override for tests
```

Module layout:

```
daemon/crates/core/src/updater/
├── mod.rs        — public re-exports
├── types.rs      — UpdateConfig + manifest wire types
├── manifest.rs   — JSON parse + schema validation
├── verify.rs     — Ed25519 manifest sig + SHA-256 / per-binary Ed25519 sig
├── binary.rs     — atomic-replace + rollback on disk
└── worker.rs     — polling loop + Fetcher trait + UpdateHandle
```

## Adding a new crate

1. `mkdir crates/<name> && cd crates/<name>`
2. Add `Cargo.toml` (copy the boilerplate from an existing crate — the `[package]` block inherits from the workspace).
3. Add the crate path to the workspace `members` list in `daemon/Cargo.toml`.
4. Add a `[workspace.dependencies]` entry if other crates will depend on yours, then reference it as `<name> = { workspace = true }` from the consumer.
5. Write at least one `#[test]` proving the public API surface compiles. `cargo check --workspace --all-targets` must remain clean.
