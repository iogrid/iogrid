# ADR 0001 — How iOS builds run on provider Macs

Status: accepted · 2026-06-11

## Contents
- **Decision** — Tart VM (all builds of others) vs native (the owner's own builds) vs containers (impossible for macOS)
- **Footprint and prerequisites** — see Addendum 13
- **Add. 1** — customer-source confidentiality (the other threat direction) + the truth about stranger Macs
- **Add. 2** — avoiding the "two Xcodes" double footprint (route runner to provider type)
- **Add. 3** — **DX scorecard** (native ~82 vs dev-in-Tart ~50)
- **Add. 4** — the 2-VM kernel cap + the commercial-license **risk**
- **Add. 5** — **max-security stack** (no Apple-Silicon TEE → defense-in-depth)
- **Add. 6** — **security-measure applicability scorecard** (native vs Tart, per measure)
- **Add. 7** — sealed/encrypted VM: HW memory isolation correction (strong, not attestable)
- **Add. 11** — builds are off until the owner says yes
- **Add. 12** — the VM reaches the internet, but neither the Mac nor the home network
- **Add. 13** — **our own small image**, made on the Mac; which Macs can build
- **Add. 14** — where Tart and Softnet come from, their versions and licences
- Plus the **native-vs-Tart runner scorecard** + **confidentiality scorecard** in the body.

On the Mac: `iogridd ios-image` (Addendum 13).

## Context
iogrid runs customers' iOS builds on third-party Mac owners' machines. We need
isolation (untrusted customer build commands run on a stranger's Mac),
reproducibility (a pinned Xcode per job), and the smallest possible per-provider
footprint so onboarding a Mac is easy.

## Options
1. **Native / host-direct** — run `xcodebuild` directly on the host.
   - Lightest (no VM). BUT: zero isolation (customer code runs as the host
     user), and the build is stuck on whatever Xcode the host happens to have
     (this is what surfaced the "Swift 6.2 needs Xcode 16.4, host has 16.2"
     wall). Acceptable ONLY for first-party/trusted builds.
2. **Tart VM** — a full ephemeral macOS VM per build from a pre-baked image.
   - Full isolation + a version-pinned Xcode + deleted after each build.
   - Heavy ONLY because Apple forbids containerizing macOS: the sole isolation
     primitive Apple exposes is Virtualization.framework (a full VM), Apple
     Silicon only. GitHub Actions / Cirrus do exactly this for the same reason.
3. **Containers (podman/Docker)** — impossible for macOS/iOS. Containers can't
   run macOS. (They ARE right for the Linux compute/proxy workloads.)

## Decision
- **Untrusted, multi-tenant builds → Tart VM** (option 2). Isolation is
  mandatory; the host's Xcode version becomes irrelevant because the image
  carries a pinned one — so the version mismatch can never surface again.
- **The owner's own builds → native** is acceptable as a lighter fast path
  (only when the owner says so: `ios_runner = "native"`, Addendum 11). Trust in the
  Mac is no reason for it: see the correction in Addendum 8.
- **Apple Silicon required.** Intel Macs can't virtualize macOS → not supported
  as iOS-build providers.

## Footprint and prerequisites

The first estimates of this record (an image of 35 GB, macOS 13) were wrong. Addendum 13
has the measured sizes and the Macs that can build.

## Addendum — confidentiality of the CUSTOMER's source (the other threat direction)

There are TWO opposite threats, and they need different answers:
- **Provider host ← malicious customer build.** Tart's ephemeral VM solves this well.
- **Customer source ← malicious Mac owner.** This is harder, and the honest truth:
  **neither native nor Tart gives a cryptographic guarantee on a stranger's Mac**,
  because the build runs on hardware the provider physically controls.
  - *Native:* the cloned source is plain files in the provider's home dir. The
    owner reads them trivially. Confidentiality ≈ nil.
  - *Tart:* the source lives inside the guest VM — but the VM's disk is a `.tart`
    bundle ON the host filesystem (host owner can mount it) and the host owns the
    hypervisor (can snapshot/dump guest memory). So a *determined, technical*
    owner can still extract it. Tart raises the bar from "sitting in plain sight"
    to "you must actively introspect a VM," but it is obscurity + effort, not a
    TEE. Apple Silicon has no general confidential-computing mode (the Secure
    Enclave is not a workload TEE like SGX/SEV/Nitro), so there is no hardware
    fix available on Mac.

**Therefore the protection for sensitive source is NOT the runner — it is the
trust layer:** vetted + economically-bonded (staked) providers, ToS forbidding
introspection, reputation/slashing on misbehavior, AND a **trusted-provider tier**
(iogrid-operated or bonded Macs) that customers with proprietary code opt into.
OSS / non-sensitive builds can use the open provider pool; sensitive apps use the
trusted tier. Signing identity never leaves the customer regardless (the IPA is
signed customer-side / via a secure signing step), so a provider can never steal
the signing key even if they see source.

## Can a Mac owner who uses Xcode for their own work also run Tart? Yes.
Host Xcode and Tart VMs are independent. The owner keeps using their host Xcode
normally; iogrid builds run in separate throwaway VMs that carry their own pinned
Xcode and never touch (or depend on) the host's. No conflict.

## Scorecard — native vs Tart (0-100; higher = better)

| Dimension (weight)                          | Native | Tart | Note |
|---------------------------------------------|:------:|:----:|------|
| Customer-source confidentiality (high)      |   15   |  55  | Neither is cryptographic on a stranger's Mac; Tart needs active VM introspection to steal vs plain files |
| Provider-host safety from customer code (hi)|   15   |  90  | Native runs customer code as the host user; Tart = ephemeral VM |
| Never surfaces Xcode version mismatch (high)|   10   | 100  | Only Tart pins Xcode in the image |
| Reproducibility                             |   20   |  95  | Host's Xcode vs a pinned image |
| Scales to thousands of providers            |   25   |  92  | Version chaos + no isolation vs uniform |
| Disk footprint (lighter better)             |   85   |  35  | Just host Xcode vs a 35-80 GB image |
| Build performance                           |   90   |  75  | Bare metal vs ~10-20% VM overhead + boot |
| Provider onboarding                         |   55   |  75  | Needs the right Xcode (manual) vs automated but a big one-time pull |
| Concurrency per Mac                         |   40   |  70  | ~1 shared host vs up to 2 VMs (Apple license cap) |
| **Weighted overall (untrusted network)**    | **~33**|**~80**| Tart wins decisively where providers are untrusted |
| **Weighted overall (trusted/first-party)**  | **~70**|**~72**| Roughly a tie when you already trust the host; native is lighter/faster |

**Read:** for the public untrusted network → **Tart**, plus the trust/economic
layer + a trusted tier for sensitive source. For first-party/dog-food on a Mac you
already control → native is fine and lighter. Crucially, **no runner makes a random
stranger's Mac safe for truly secret source** — that requires the trusted tier.

## Addendum 2 — avoiding the "two Xcodes" double footprint (match runner to person)

A Mac owner who is ALSO an iOS dev must not be forced to carry both a native
Xcode (~40 GB on the host) AND a Tart image (~35 GB) — those are separate
storage (~75 GB total; Tart's copy-on-write sharing only helps *between* Tart
VMs, not host↔VM). To avoid 2×, the owner picks ONE:

- **All-Tart:** do their own dev inside a persistent Tart VM; iogrid builds are
  throwaway clones of the SAME base image → one ~35 GB image + thin deltas.
  Catch: laggy GUI over screen-sharing + **no physical-device debugging** (no
  USB passthrough in macOS VMs). OK for simulator-only/casual devs, painful as a
  daily driver for serious iOS devs.
- **Reuse native:** if they already have Xcode, iogrid runs builds on it (native
  runner) → ZERO extra footprint. Lower isolation → trusted/OSS tier; the
  scheduler only routes builds whose required Xcode **matches** theirs (so the
  version mismatch still never surfaces).

**Decision — route the runner to the provider type:**
- *Already an iOS dev (has Xcode):* reuse native, one footprint, keeps device
  debugging, serves version-matched builds in the trusted/OSS pool.
- *Non-dev / wants isolation / version flexibility:* Tart (and may do light dev
  inside the same VM, still one footprint).

Net: nobody carries two Xcodes. The double only occurs if an owner insists on
*both* native-for-self and Tart-for-iogrid, which this routing makes unnecessary.

## Addendum 3 — developer-experience scorecard (a dev doing their OWN work)

For a Mac owner who is also an iOS dev deciding whether to live inside a Tart
VM vs work natively (0-100, higher = better):

| Dimension | Native | Dev-in-Tart |
|---|:--:|:--:|
| IDE/UI responsiveness | 95 | 45 |
| Physical iPhone debug (USB) | 95 | 10 |
| Simulator performance | 90 | 60 |
| Build / compile speed | 90 | 75 |
| Full macOS (Continuity/iCloud/notifications) | 95 | 40 |
| Peripherals (Touch ID/camera/displays/USB) | 95 | 25 |
| Reproducible / resettable env | 50 | 95 |
| Multiple Xcode versions side-by-side | 50 | 95 |
| Isolation (work doesn't pollute the Mac) | 40 | 90 |
| Setup effort | 70 | 60 |
| Single-env disk footprint | 65 | 70 |
| **Overall — daily interactive iOS dev** | **~82** | **~50** |
| **Overall — CI / sim-only / multi-version** | **~62** | **~80** |

Decisive for daily interactive dev: native (no physical-device debug in a VM,
laggy IDE over screen-share). Tart wins only for non-interactive/CI work. →
confirms "dev providers reuse native; non-devs run Tart."

## Addendum 4 — the 2-VM cap + commercial-license RISK
Apple enforces **max 2 macOS VMs per Mac** at the KERNEL level
(`hv_apple_isa_vm_quota`), from macOS license §2B(iii) ("up to two instances …
within virtual operating system environments … for software development,
testing, and personal **non-commercial** use").
- **Economic:** a provider Mac caps at **2 concurrent builds** — the per-Mac
  earnings ceiling, regardless of how powerful the Mac is.
- **Legal RISK (unresolved):** running macOS VMs commercially-for-hire on
  third-party *consumer* Macs is a gray area Apple polices. The legit Mac
  clouds (AWS EC2 Mac, MacStadium) use dedicated Apple hardware + special Apple
  agreements + 24h minimums to comply. Needs real legal review before scale;
  may force iOS-build providers into a vetted/contracted tier vs the open pool.

## Addendum 5 — MAXIMUM security for the customer's source (threat: malicious host)
Fundamental limit: code must be plaintext to compile; the provider owns the
hardware; **Apple Silicon has no workload TEE** (Secure Enclave guards keys, not
workloads), and FHE/MPC are too slow to compile. So **no cryptographic
confidentiality is possible on a stranger's Mac.** Max security = defense in
depth, biggest lever first:
1. **Tier providers (the only real lever):** sensitive code → trusted tier
   (iogrid-operated Apple HW, or KYC'd + bonded + NDA'd providers); open
   consumer pool only for OSS/non-sensitive.
2. **Customer keeps crown jewels:** signing keys/secrets NEVER leave the
   customer (sign customer-side / HSM). Stolen source can't ship as their app.
3. **Minimize exposure:** ephemeral VM; source decrypted only into VM
   memory/tmpfs (never plaintext on provider disk); egress locked to iogrid
   only; image-digest attestation (no silent backdoor of the build env).
4. **Economic+legal deterrence (uses the $GRID layer):** providers stake $GRID
   collateral → slashed + banned if caught snooping; KYC/NDA for the tier.
5. **Detection + accountability:** per-build canary watermarks unique to
   (customer, provider, build) → trace any leak to the provider → slash.

**Implementable now on every tier (no business decision needed):** #2
customer-side signing, #3 in-memory/no-disk source + egress lockdown +
attestation, #5 canary watermarks. #1 + #4-KYC are product/business decisions.
**Never market** cryptographic confidentiality on the open pool.

## Addendum 6 — security-measure applicability: native Xcode vs Tart (0-100)

How well each hardening measure can actually be APPLIED in each runner.

| Security measure | Native | Tart | Note |
|---|:--:|:--:|---|
| **Runner-dependent (Tart wins)** | | | |
| Ephemeral env (fresh + wiped per build) | 35 | 95 | Host persists state; clone/delete VM is ephemeral by design |
| Source never plaintext on provider disk | 25 | 70 | Host swap/Spotlight/TimeMachine capture vs VM tmpfs + ephemeral disk |
| Network egress lockdown (iogrid-only) | 30 | 90 | Firewalling the host hurts the owner; VM has its own controllable NIC |
| Build isolated from host filesystem | 20 | 85 | Native runs as host user (sees owner files + vice-versa); VM sandboxed |
| Multi-tenant safety (build A can't see B) | 30 | 95 | Shared host vs per-build VM |
| Build-env attestation (non-backdoored toolchain) | 20 | 70 | Can't attest a host's Xcode; can pin+measure a VM image digest |
| Instant kill + clean wipe of a bad build | 45 | 90 | Kill+clean vs delete the whole VM |
| **Fundamental limit (NEITHER solves)** | | | |
| Memory confidentiality (host can't dump build RAM) | 10 | 15 | No TEE on Apple Silicon; host owns the hardware/hypervisor |
| **Runner-independent (equal — the real deterrents)** | | | |
| Customer-side signing (keys never leave customer) | 90 | 90 | Applies regardless of runner |
| Per-build canary watermark (trace leaks) | 85 | 85 | Inject into source regardless of runner |
| $GRID staking / slashing deterrence | 85 | 85 | Economic layer, runner-independent |
| Provider KYC / trusted-tier routing | 85 | 85 | Business layer, runner-independent |
| **Overall — runner-dependent isolation only** | **~27** | **~85** | Tart dominates where the runner matters |
| **Overall — incl. runner-independent layers** | **~45** | **~75** | Economic/key/legal layers lift both equally |

**Three reads:**
1. Where the runner actually matters (ephemerality, egress, host-FS isolation,
   multi-tenant, attestation, kill/wipe), **Tart wins decisively (~85 vs ~27).**
2. The fundamental ceiling — **memory dump by the host — NEITHER solves** (~10-15
   both); no Apple-Silicon TEE. This is why truly secret code needs the trusted
   tier, not just a better runner.
3. The **decisive real-world protections are runner-independent** — customer-side
   signing, canary watermarks, $GRID staking/slashing, KYC/tiering. They protect
   equally under either runner, and they're where iogrid's actual security
   posture comes from given no runner can cryptographically stop a malicious host.

## Addendum 7 — CORRECTION: can we run a sealed/encrypted VM? (memory isolation revised)

Research correction to Addendum 6. I under-scored Tart's memory confidentiality.
- **Apple Silicon Virtualization.framework gives hardware-enforced guest-memory
  isolation:** a guest VM's RAM is NOT readable by ordinary host processes /
  EDR / casual scanning. Against the realistic provider threat this is strong.
  Revise the "Memory confidentiality" row: **native ~10, Tart ~50** (was 15) —
  strong isolation, not casual-readable.
- **But it is NOT formal confidential computing.** Apple does not expose
  (to third parties) memory ENCRYPTION with a host-excluded key, nor remote
  ATTESTATION — unlike AMD SEV-SNP / Intel TDX / AWS Nitro. So you cannot
  CRYPTOGRAPHICALLY PROVE to a customer/auditor that a *determined* owner
  (custom VMM on the low-level Hypervisor.framework, or kernel tooling) can't
  extract guest memory. Apple HAS attestable confidential computing on Apple
  Silicon — **Private Cloud Compute** — but it's internal-only, not a VF feature.

**A "completely sealed lockdown encrypted VM" on a stranger's Mac:** buildable
and STRONG (encrypted disk + HW memory isolation + no SSH/console + egress
lockdown + ephemeral wipe) — enough for most proprietary code against the
realistic threat. NOT cryptographically provable / attestable against a
determined expert → crown-jewel code still needs the trusted tier (iogrid HW),
until/unless Apple exposes PCC-style confidential VMs to third parties.

## Addendum 8 — DECISION: drop native for the untrusted pool (native-max vs sealed-VM)

The question: if a provider wants to use his OWN native Xcode, what's the max
customer-source security vs a sealed VM — and do we keep native?

**Structural fact:** native has **no isolation boundary** between the build and
the Mac owner (the owner is root on the machine the build runs on). A sealed VM
has a real one. You cannot harden native into having a boundary.

| Approach (max-hardened) | What you can do | Customer-source confidentiality |
|---|---|:--:|
| **Native** | dedicated restricted build user + sandbox-exec/Seatbelt (FS+net) + best-effort wipe | **~20** — owner is root → reads the build user's files + dumps its memory. Hardening protects the PROVIDER from customer code, not the customer from the provider. |
| **Sealed VM** | encrypted disk + HW guest-memory isolation + egress lockdown + ephemeral wipe + attestation | **~60** — a real boundary the owner must actively defeat. Strong, not cryptographically provable. |
| **Trusted tier (iogrid HW)** | the host IS trusted | **~95** |

**DECISION:**
- **Drop native for the untrusted / open provider pool — Tart-only there.** Native
  offers ~no protection from the very provider you don't trust, plus the Xcode
  version-mismatch trap. No reason to keep it for customer builds on strangers' Macs.
- **Keep native only as a trusted/first-party fast path** (iogrid-operated Macs, the
  dog-food, or a bonded trusted tier where the owner is already trusted) — there it's
  lighter and fine.
- A provider's own native Xcode is for HIS work; to host CUSTOMERS' builds he runs
  Tart (sealed). The two coexist with no conflict.

**Correction (2026-12-24, #861).** "Trusted tier" above mixed two things. That the owner
of a Mac is trusted protects a customer from the owner. It does not protect one customer
from another: a native build runs in the owner's account and can leave something behind
that reads the next build, its secrets and its signing key. So the mark never allows a
native build. Without a VM a Mac builds only what its own owner has submitted, also in the
trusted tier, and everybody else's builds go to Macs with Tart.

Consequence: `auto_runner()`'s native fallback (#727 warns on it) should be
gated to trusted providers only; the open pool requires a provisioned Tart
toolchain. Done for the program in Addendum 11.

## Addendum 9 — consolidated "can the Mac owner access X?" comparison

One table answering the operator's actual question per approach (max-hardened).

| Can the Mac owner access… / capability | Native (host) | Sealed VM (Tart + hardening) | Trusted tier (iogrid HW) |
|---|---|---|---|
| **Customer source code** | **YES** — plain files in the home dir, trivially | **Hard** — must mount the VM disk / dump guest RAM (HW-isolated) | **No** — you control the host |
| **Build artifacts (.ipa)** | YES — on host disk | Hard — inside the VM, wiped after | No |
| **Signing credentials / certs** | n/a — **never sent** (customer-side/HSM signing) | n/a — never sent | n/a — never sent |
| **Build process memory** | YES — root reads any process | Hard — Apple-Silicon HW guest-memory isolation | No |
| Full-disk encryption at rest | weak — owner holds the key | yes — encrypted VM disk | yes |
| Network egress control | weak — host network, owner can change rules | strong — VM's own NIC, locked to iogrid | strong |
| Filesystem sealing (build ↔ host) | none — same user/FS | strong — VM sandbox | strong |
| Attestation (prove env un-tampered) | no — can't attest a host's Xcode | partial — pin/measure image digest | yes — you run it |
| Memory encryption / TEE | no | no — Apple exposes none to 3rd parties | n/a — host is trusted |
| Ephemeral / wiped per build | no — host persists state | yes — VM deleted | yes |
| **Customer-source confidentiality (0-100)** | **~20** | **~60** | **~95** |

**The one-line answer:** on native the owner can read **everything** (source,
artifacts, memory) trivially; a sealed VM blocks casual access and forces active
introspection (strong, not provable); only the trusted tier (host you control)
is safe for crown-jewel source. → **Tart for everybody's builds; native only for the
owner's own; trusted tier, with Tart, for secret source** (Addendum 8 with its
correction).

## Addendum 10 — the host-macOS-version constraint (a third provider-eligibility axis)

Discovered live baking the dog-food Mac (2026-06-11): the bake failed with
`host macOS version is outdated to run this virtual machine`. The rule is
Apple Virtualization.framework's, not Tart's: **a macOS guest VM requires the
host macOS to be ≥ the guest macOS.** You cannot run a newer macOS guest on an
older host.

This adds a THIRD hard eligibility axis for an iOS-build provider, alongside
"Apple Silicon" and "enough disk":

| Host macOS | Max guest macOS | Max Xcode (→ max iOS SDK) |
|---|---|---|
| Sonoma (14) | Sonoma (14) | **Xcode 16.2** |
| Sequoia (15) | Sequoia (15) | Xcode 26.x |
| Tahoe (26) | Tahoe (26) | Xcode 26.x+ |

**Why it bites:** Apple has required the iOS 26 SDK (Xcode 26+) for App Store
uploads since ~2026-04. So a customer who needs an uploadable build can ONLY
be served by a provider whose host is **Sequoia or newer**. A Sonoma provider
can compile/test but cannot produce a current-SDK shippable build. The
first Mac of the project was on Sonoma 14.6.1 → it proves the pipeline with
Xcode 16.2 but needs a host OS upgrade for production parity.

**Consequences:**
- **Scheduling:** the daemon must advertise `host_macos_version` → derived
  `max_xcode`, and workloads-svc must route a job only to providers whose
  max_xcode ≥ the job's required Xcode. Without this, jobs fail at build time
  on under-versioned hosts. (New capability field; follow-up issue.)
- **Trusted tier:** iogrid-operated build Macs must be kept on a current macOS
  to serve current-SDK customers — an ongoing ops cost, not a one-time setup.
- **Open pool fragmentation:** provider macOS-version diversity partitions the
  fleet by buildable-Xcode; the effective capacity for the newest SDK is only
  the Sequoia+ subset. Onboarding should surface "upgrade macOS to earn from
  current-SDK jobs."
- **Security note:** none of this changes the isolation model (Addenda 5–9);
  it constrains WHICH providers can take WHICH jobs. The sealed-VM guarantees
  are identical across host versions.

## Addendum 11 — the runner is a setting of the owner (#859)

Until now the program took Tart if it was on PATH and otherwise built natively. A
Mac without Tart so built the code of strangers in its owner's account, and nobody
had decided that. The other way round, a Tart that somebody had installed for work of
his own switched the builds of strangers on. Addendum 8 is now in the program:
`ios_runner` in `config.toml` (`IOGRID_IOS_RUNNER` of the installer) is

- `off` (default; `auto` in older files means the same): no iOS builds;
- `tart`: each build in a VM;
- `native`: straight on the Mac, without isolation, and only for the owner's own builds.

Only the owner switches builds on: by one of these words, or by `y` to the question of the
installer. The question says that strangers' programs run on the Mac in a closed VM, and
what that takes: disk, download, memory, and administrator rights for Softnet. An update
never switches them on, and nobody is asked where nobody can answer.

What this does not solve: the coordinator does not know which runner a Mac has, so
it cannot keep the builds of strangers away from a native one. (Since #861 the Mac
tells it with every poll: [ADR 0003](./0003-ios-build-delivery.md), section 3.)

## Addendum 12 — the VM reaches the internet, but not the owner's home (#861)

A VM protects the Mac's files. It did not protect the network: by default Tart
connects a VM through Apple's shared network, and from there it reaches every
device in the owner's home and every service of the Mac itself. The build command
is the customer's, so a stranger could look around in somebody's home.

**Decision.** Every VM starts with

    tart run --net-softnet-block=@host,224.0.0.0/4[,<networks>][,out proto tcp port 25] ...

[Softnet](https://github.com/openai/softnet) is a filter between the VM and the
network, from the makers of Tart. It lets a VM reach only public addresses and
drops IPv6. What we add:

| Rule | Why |
|---|---|
| `@host` | Softnet alone lets the VM reach the Mac, through the address of its gateway. That is the Mac's file sharing, remote login and every program that listens on all addresses |
| `224.0.0.0/4` | the groups to which the devices of a home listen. Softnet counts these addresses as public |
| `<networks>`: those of the Mac's own public addresses | a Mac with a public address: the other machines in its network have public addresses too, and Softnet alone would allow them |
| `<networks>`: the /24 around the address that the home has outside | many routers answer there also from the inside, with their settings page and with whatever the owner has opened. The service tells the Mac this address (`GET /api/v1/providers/address`), or STUN servers where the service cannot see it |
| `out proto tcp port 25` | mail servers. A home that sends spam gets its line blocked |
| the VM asks `1.1.1.1` and `9.9.9.9` for names | the name server that a VM gets is the Mac, and `@host` blocks it. An exception for its port would open the Mac's name service and with it the names in the home network |

Read in the sources of Softnet 0.19 to 0.26 and Tart 2.30 and 2.32, and measured on a
Mac by hand (Addendum 15). `daemon/README.md` has the commands that show it for a build.

**What it needs.** The two tools of Addendum 14 and administrator rights for Softnet
(the owner of its file is root and the set-user-ID bit is set, the way Tart itself
does it).

**No protection, no builds.** The program looks at start, each minute and before
each build. If something is missing, it takes no build in a VM, tells the service
and shows the reason in `iogridd status`. It also refuses a Softnet that somebody else
than root could replace. If Softnet ends during a build, the VM stops.

**macOS 15.** Softnet from 0.24 on needs macOS 26, and only from 0.25 on it can refuse a
port. A Mac with macOS 15 gets 0.23: its home is protected in the same way, but port 25 is
open to a build. Most providers block it on home lines themselves. Whoever wants to be
sure updates the Mac to macOS 26.

**No build before the home's address is known.** The program has one guard for the traffic
of customers, `daemon/crates/routing/src/egress.rs`. It keeps proxy and VPN traffic away from
the home, and it asks the service for the home's address: one question and one rule for how
long an answer holds, for the builds too.

- While the address is not known, the Mac begins no build in a VM. It tells the service
  (`cannot_build`), and `iogridd status` says why.
- An address that is not public does not count: then our server sees a gateway and not the
  home. The program asks two public STUN servers instead, and each address that they tell
  counts as the home's.
- This is so on every Mac, also on one that ioGrid trusts with private code. That mark says
  what customers may expect of the Mac, not what the home may expect of them, and such a Mac
  gets builds of everybody. Only the owner of a home can do without the rule:
  `ios_without_home_address = true`, for a Mac of which he knows whose apps it builds. All
  other rules hold there too, this one as soon as the address is known, and `iogridd status`
  says that it is missing.
- When nothing comes from the service for one minute, or it answers no question for five, the
  address counts as unknown. The Mac takes no new build until it is told again. A build that
  runs goes on.
- The rules of a VM are fixed when it starts. If the home gets another address during a build
  and the rules do not cover it, the program ends the build and says why, but not where the
  owner does without the rule.
- The making of an image does not wait for the address: only what this program brings runs in
  that VM.
- A native build has no such rule, and it is the owner's own.

**Other ways.** A packet filter of macOS (`pf`) would be a second place for the same
rules, and an update of macOS may change them. A bridged network puts the VM into
the home network. No network at all stops nearly every build: packages come from the
internet.

**What stays.** The VM uses the internet with the owner's address, like every
program at home. A build can use that for the time of its limit: it can visit web sites,
load a line, and look for open ports in the internet. What bounds it:

- the time limit of the build, one or two at a time, and who may send builds at all: every
  customer has an account and pays, and each build is stored with its account;
- on macOS 26, Softnet: with a rule for a port it remembers each connection of the VM, at
  most 32,768 at once, and refuses new ones above that. A try that nobody answers holds its
  place for 60 seconds, so a scan makes about 550 tries a second at most and then cuts off
  its own build. (READ in `lib/proxy/flows` of 0.25.0.) On macOS 15 there is no such limit.

A lower limit would need a filter of our own, a second program with the rights of root on
somebody's Mac. We leave it, and say so here.

**Native** builds have no such protection, and no other: the build command can read
what the owner's account can read and reach what the Mac can reach. Therefore the
service says in each assignment whether it may run without a VM (`native_allowed`):
only the owner's own build may, whatever trust the Mac has. Otherwise the program
refuses it. A coordinator from before protocol 2 does not say it, so a native Mac takes
no build from one.
The folder of a native build is removed in every case, but Xcode and the package
managers keep caches elsewhere in the home folder.

## Addendum 13 — our own small image, made on the Mac (#861)

The images with Xcode that are ready to fetch hold everything for every platform. Counted
from their manifests, block by block without empty ones, they are downloads of 47 to 69 GB
and take 68 to 85 GB (`daemon/crates/workload-ios/src/images.rs` has each). With the space
that has to stay free, most Macs with a disk of 256 GB cannot hold one. So the normal way
is an image that the Mac makes itself, `iogridd ios-image make`:

| Part | From | Takes about |
|---|---|---|
| macOS 26 with Homebrew, Node, Ruby and the program that Tart talks to | `ghcr.io/cirruslabs/macos-tahoe-base`, pinned by digest, a download of 27 GB | 31 GB |
| Xcode | the Mac's own `/Applications/Xcode.app`. Its signature must be Apple's, before the copy and after it | 5 GB |
| the iOS platform: SDK parts and one simulator runtime | Apple, by `xcodebuild -downloadPlatform iOS` in the VM, a download of 9.4 GB. No Apple account is needed | 9 to 12 GB |
| CocoaPods | rubygems.org | less than 1 GB |
| the libraries of iOS in one file, and an iPhone that was started once | macOS itself, see "The simulator has been started" below | 5 GB: the file 3.1 GB, the iPhone up to 1.9 GB |

**Measured** on a Mac mini with an M1 processor and macOS 26.5.1, where the same steps were
done by hand: 46 GB in all with Xcode 26.5, iOS 26.5, CocoaPods and Node 24. The platform
took 15 minutes on a line of 100 Mbit/s, and a copy of the image costs neither space nor
time. An app with React Native and a VPN extension was built in such a copy with 6
processors and 8 GB of memory, started on a simulated iPhone and photographed: 9 minutes in
all.

The program then made one on the same Mac, behind the network filter: 40 GB. The platform
took about 12 minutes, CocoaPods 24 seconds and the trial in a copy about 50. It was not one
run: faults that are repaired since broke it off, and it went on with the image that was
begun. How long a making takes in one go is not measured; a download of the base alone took
39 minutes there. `pod install` of that app works in a copy of the image. The program
measures and prints each part when it makes an image. What no build needs
is removed on the way: other Ruby versions, the runners of other CI systems, caches.
Homebrew, Node and Ruby stay, because builds of React Native and Flutter apps use them, and
so do the libraries of Homebrew that Ruby is linked against.

- **In a VM of its own,** with the same network rules as a build, without a screen. Each
  finished step is noted, so a making that broke off goes on where it was.
- **It proves itself.** A copy is started and has to show Xcode, the simulator runtime and a
  device. Only then the image counts.
- **The simulator has been started,** or each build would do again what macOS does once per
  version of iOS. The programs in a simulator find the libraries of iOS in one big file, and
  macOS puts that file together at the first start of a simulator; until it is there, each
  program loads hundreds of files from the disk image of iOS. A step of the making
  runs the command that Apple names for it (`xcrun simctl runtime dyld_shared_cache update
  --all`, release notes of Xcode 26.1), which ends when the file is there: below
  `/Library/Developer/CoreSimulator/Caches/dyld`, on the disk of the image. It belongs to one
  build of macOS and one runtime, and an image has one of each. In the last step one iPhone
  starts: of the newest iOS the plain one with the highest number, today an iPhone 17.
- **That iPhone knows its programs.** iOS lists them in the first start of an iPhone, and
  never again if that start was cut. So each try of the step begins with a new one and waits
  until iOS names Safari and Settings, two minutes at most, and then until the processors
  rest, half a minute at least and five minutes at most. It says what it waited for.
  Then the iPhone is shut down like a real one. Nothing else happens to it: no app, no page,
  no account, no place. The trial starts the same iPhone in a copy, says how long that took
  and asks for the two programs again, five seconds at most. An iPhone with which a part of
  this fails gets into no image.
- **All of that only saves time, so it never costs a Mac its builds.** The first image for a
  version of Xcode comes before anything touches an iPhone, and builds use it at once. Then a
  copy of it gets the start, by the same way as an older image (below). If that fails, the
  first one stays as it is. If the command for the libraries fails, the first start of the
  iPhone puts them together. `iogridd status` and `iogridd ios-image list` say when a build
  waits longer for its simulator: the iPhone has not started yet, or less than 100 MB of the
  libraries are there.
- **Each build has an iPhone of its own,** because each build has a copy of the image, which
  is deleted after it. No build runs in the image itself, so no customer sees or changes the
  iPhone of another one or the one in the image.
- **What that saves.** Measured before this: a walk through an app took 565 seconds the first
  time in a machine and 161 the second time. Then the command alone was tried on the Mac named
  above, with Xcode 26.5 and 4 processors, each time in a fresh copy of the image: without the
  file the first start of an iPhone took 422 seconds. The command took 80 seconds, and after it
  the first start took 53, and 97 more until the processors rested. A second start in the same
  machine took 15. An image made with this step has not been measured yet.
- **An image has the number of its recipe** (`RECIPE` in `make.rs`). It goes up when images
  that are there lack something. The Mac then makes a new one beside the old one: a copy of
  the old one, which shares its blocks, gets only the steps that are new, so nothing is
  downloaded and 12 GB are enough on the way. The new one has to prove itself like the first,
  then it takes the place of the old one. Builds use the old one until then, also when the new
  one fails or there is no room for it; `iogridd ios-image list` says so. Only while the VM of
  the new one runs does the Mac take no build, because it has memory for one VM: they wait at
  the service or go to other Macs, and the customer reads that a Mac is being prepared. About
  seven minutes are expected and half an hour is the most, then the try is over and builds
  have their turn. After three failed tries it rests for a day, and then there is one try
  after each pause of 1, 2, 4 and 8 days.
- **After an update of Xcode** the Mac makes the first image for the new version from the base,
  with all downloads. Its image for the version before stays good for builds, but they wait too
  while the VM of the new one runs, and for this making there is no half hour.
- **It is written down** what it was made of: digest of the base, build of Xcode, runtime,
  macOS (`iogrid.json` beside the disk, `iogridd ios-image list`).
- **One making or download at a time,** and it belongs to the program, not to a build. A
  cancelled build does not end it. It ends only when nothing has moved for ten minutes, and
  goes on after a pause. A step that fails costs nothing that is there: the base is a big
  download for a home. The space is given back only when no new try can help, such as a
  wrong signature, or after two days without a step forward.
- **It has name servers of its own,** like every VM: the Mac would be its name server, and
  Softnet closes the Mac to it. Before a step loads something, two hosts have to answer.
- **Ready-made images** stay possible: pinned by digest, counted with their real size, and
  only where they fit. A Mac without Xcode, with one that is not in the list, or with macOS
  15 uses them. If the program only cannot see which Xcode is there, for example while the App
  Store replaces it, it looks again later and fetches nothing. And nothing is fetched while an
  image that was begun is younger than its two days, or its base would be lost for it.
- **One look into a ready-made image.** Such an image is what its maker put into it, and a
  gem in it can keep CocoaPods from working: version 3 of `json` beside the version of Ruby,
  which Active Support does not know. So the program starts a copy once, for less than a
  minute, and lets the Active Support of CocoaPods write and read JSON. If it cannot, that
  version goes, and if it can then, the copy takes the place of the image. What counts is
  whether it works, not which version is there, and an image in which it works stays as it
  was fetched. It is the image that is repaired and not each build, which would wait for it
  every time. Images that are there get the look too. Whatever it brings, builds use the
  image, as soon as a virtual machine with macOS has started on this Mac once (ADR 0003);
  if CocoaPods does not work in it, `iogridd ios-image list` and the log say why. An image
  that a Mac makes gets the same look while it is made.
- **A ready-made image gets the first start of its iPhone** after that look, with the same
  scripts as an image that a Mac makes. It happens in a copy, and the copy takes the place
  of the image only when the iPhone starts and names its programs in a copy of that one.
  Builds use the old one until then, and one that has chosen it gets the new one if the old
  one goes before its machine is copied. The copy has the place of a build, so there are
  never more machines than the owner allows. With `ios_max_builds = 2` it runs beside a
  build. A build that finds no free place ends it and waits only until its machine is gone;
  it begins anew when a place is free. So a Mac with one place does it while nobody builds.
  If the iPhone does not start, the image stays as it was, and the next try comes a day
  later, then after two days, up to eight. Each image has its own pause.
- **Which versions a Mac can build** the service learns with each poll: the images that are
  there, and why no other can come (`images`, `cannot_fetch`, ADR 0003 section 3). An image
  made here is reported under the name that the service has for this version of Xcode.

**Apple's terms.** The image stays on the Mac on which it was made: neither Xcode nor macOS
is passed on. Addendum 4 has the open question about macOS VMs for others.

**Which Macs can build.** Apple Silicon, macOS 15 or newer and at least 16 GB of memory.
From 8 GB on a Mac runs Android phones and nothing else (ADR 0007, section 4).
One build at a time, or two if the owner wants two and both fit. Two for the iPhone need
24 GB of memory and 10 processors. One for Android runs beside one for the iPhone where the
memory is left for it ([ADR 0007](./0007-android-builds-and-demos.md), section 4): with 16 GB
that is a demo. A VM with macOS gets 8 GB of memory and all processors but two; where two VMs
may run, for whichever phone, each gets half of that, and at least four. An order that names a
number gets that many, at least four and at most what one VM can have. The free space is one
for all VMs: below 15 GB every build of the Mac ends, also the one that did not fill it. Free space:
90 GB for the first image made here (50 GB stay taken, 40 GB have to stay free), 125 GB
without Xcode.

## Addendum 14 — where Tart and Softnet come from, and their licences (#861)

**Not from Homebrew.** Softnet runs with the rights of root. A folder of Homebrew belongs
to a person, and every program in that person's account can put another file in the place of
Softnet, or have Tart start it. So the installer takes both from the releases of their
maker, with version and SHA-256 fixed in `installer/install.sh`. Root copies the archives
first, checks the copies and unpacks them into `/usr/local/libexec/iogrid`, which like all
folders above it belongs to root. Softnet belongs to the group of the account in which the
program runs (`root:_iogrid`, mode 4750), and no other account can start it. The program uses
only these two; a Tart of the owner is not touched, and the program's VMs and images are in
its own folder. `iogridd uninstall` removes everything.

For the same reason the PATH of the service has only that folder and the four of macOS
(`/usr/bin`, `/bin`, `/usr/sbin`, `/sbin`), and so has the PATH of the installer, whose
commands root runs. The program starts everything by its full path. Tart looks for `softnet`
and `diskutil` in the PATH, and Softnet for `sudo`, so they get the same one. A build without
isolation (`native`) runs the owner's own code; it alone finds the programs of Homebrew.

| Tool | Version | Why this one |
|---|---|---|
| Tart | 2.32.1 | the last one whose licence clearly allows this use; works on macOS 15 and 26 |
| Softnet on macOS 26 | 0.25.0 | the first one that can refuse a port |
| Softnet on macOS 15 | 0.23.0 | the last one that runs there |

**May a network that sells builds use them?** Read on 24 December 2026 in the files
`LICENSE` of the releases and in the maker's announcement:

- *Tart 2.30.0 to 2.32.1:* Fair Source License 0.9 with a limit of 100 users, where a user
  is a processor core of a server. Devices that one single person uses do not count. A
  provider's Mac is such a device, and no provider comes near 100 cores with his own
  Macs. The licence has no rule against paid use. On 7 April 2026 the maker also announced
  that it takes no more licence fees. So **yes**.
- *Tart from 2.33.0 on* (5 June 2026): FSL-1.1-ALv2. It forbids a "competing use", a
  commercial product that does the same as the maker's own. The maker has offered builds on
  macOS as a service, and so do we. After two years each version becomes Apache-2.0. Not
  clearly allowed, so we stay with 2.32.1.
- *Softnet up to 0.19:* AGPL-3.0, with faults that are repaired later. *From 0.20 on:*
  FSL-1.1-ALv2. We use it as what it is, the network filter of a VM on the provider's own
  Mac. We do not offer it to customers, change it or sell anything that takes its place. So
  **yes**, by our reading.

This is a reading of engineers. Before Macs that ioGrid itself runs carry more than 100
cores together, and before a change to a newer Tart, a lawyer has to look at it. A fault in
Tart 2.32.1 that touches the isolation would force that decision earlier: then builds stop
until it is made.

## Addendum 15 — on a Mac the program is a service with an account of its own (#861)

Until 0.1.3 the program was a LaunchAgent in the account of the person who installed it.
Builds in VMs cannot work like that, and a program for strangers' code does not belong there.

**Measured on the first real Mac** (macOS 26.5.1, Tart 2.32.1, guest macOS 26):

| How the VM was started | Result |
|---|---|
| over ssh, or by a LaunchAgent in the session of the person | `VZErrorDomain -9`, "Failed to create new HostKey" |
| with the older machine type, which needs no key | the VM starts again every two seconds |
| by launchd in the domain of the system, as an account of a service, screen locked | works |
| the same, but `tart` is a child of the program that launchd has started | `VZErrorDomain -9` again, whatever starts it |
| by launchd for a connection to a socket, where the program becomes `tart` (`exec`) | works, one instance of the job for each connection |

A VM with macOS 15 or newer has a key in the Secure Enclave, and macOS makes it with the
key bag of the account. The one of a person can be closed although he is signed in: he does
not see it, and we cannot repair it. An account of a service has none that could be closed.

**Decision.** Two LaunchDaemons, both as `_iogrid`:

| | `org.iogrid.daemon` | `org.iogrid.vm-host` |
|---|---|---|
| Runs | always | once for each VM, while it runs |
| Program | `iogridd run` | `iogridd vm-host`, which becomes `tart run` |
| How it is asked | the coordinator, and people of this Mac through a socket | the first one, through `/Library/Application Support/iogrid/vm.sock` (600) |

- **The account** has no password, no shell, no home and no rights, and is not in the group
  `staff` of the persons, so what they keep for themselves is closed to it. A program that
  came out of a VM would be in this account and not in the one of the owner. On a Mac that
  has been updated for years a home folder can still be open to every account, so the
  installer looks at each one as `_iogrid`, and names the open ones to the person.
- **How the account is made.** With `dseditgroup` and `dscl`: the group, the record, what
  closes it, and its number, one of 450 to 499, at the end. Measured on macOS 26.7: without
  the right to administer the computer, for example over `ssh`, root can write a number that
  is not there yet, but can neither change one nor delete an account. So the installer looks
  at the number before anything belongs to the account, and where macOS keeps an account, the
  installer and the uninstall print the line for the Terminal that deletes it.
- **After a restart** the services come back with nobody signed in. FileVault is the
  exception: until somebody has typed a password at the Mac, its disk is closed and nothing
  runs. The installer says so where it is on.
- **The order for a VM** is one line of JSON with three things: a name that only our own VMs
  have, the networks and ports to block, and for the making of an image the Mac's Xcode, to
  read only. `vm-host` makes the command line itself, always with `@host` and
  `224.0.0.0/4`, and refuses everything else. So whoever reached the socket could start no
  other program and no VM without its protection.
- **The connection stays open** as long as the VM runs: `vm-host` passes it on to `tart` as
  its two outputs. So the program learns at once that a VM has ended, and why, without a
  file of logs that somebody has to delete. Tart 2.32.1 says on its standard error why a VM
  cannot start, but only on its standard output that a running one was stopped, and then it
  ends with 0.
- **A session of its own.** launchd starts each VM in a security session of its own
  (`SessionCreate`). Tart runs the loop of AppKit also without a window. On macOS 15 AppKit
  then finds the screen of the person who is signed in and asks for the window manager of that
  person, and macOS ends the process: "Attempt to look up cross UID boundaries by unprivileged
  process", signal 5, as soon as that loop begins. No option of Tart and none of the switches
  that AppKit names avoids that (measured with macOS 15.7.7 and Tart 2.32.1). In its own session the process sees no
  screen, so a program that came out of a VM has no way to the window server of the person,
  which it had before. It is the same on every version of macOS: an owner updates
  his Mac without us. The screen inside a VM has the size of its configuration now, and no longer
  twice as many points on a Mac with a sharp screen.
- **A VM that ends without a word** still has a reason. The program asks the kernel how the
  process ended (`EVFILT_PROC` with `NOTE_EXITSTATUS`: macOS tells it to whoever may end the
  process, also when it is no child) and looks for a new crash report of Tart or of macOS's own
  program for VMs. The reason that the service gets has both, and the version of macOS. From a
  crash report come only the kind of the crash and the names of some functions: there are names
  of folders in it.
- **A Mac on which no image starts** says that it cannot build, and why, also when it has only
  one image. It was "ready" before, and no order ever came. It goes on trying.
- **A VM now outlives the program** when that is killed. Therefore each start stops and
  deletes the VMs of builds that it finds, before it asks for the first build.
- **People of the Mac** ask the service through a second socket, which everybody can open.
  The kernel tells the service who asks. Everybody may see the state. Pause, resume, stop
  and the images are for administrators and for the person who installed it. The web page of
  the program on `127.0.0.1:7777` needs a password in this set-up, because every account of
  the Mac can reach it.
- **The files of the program** belong to root. A folder for it that others can change is
  refused, and so is one below such a folder.
- **Root writes no file in the state folder.** Whatever ran in the account could have put a
  link there. The installer lets the account write its files and first ends what else runs in
  it, a command with `sudo` goes on as that account, and the socket for the VMs is in a folder
  of root.
- **The log** is one file as long as the service runs, because launchd opens it once. The
  program cuts it to its last 5 MB when it has more than 20. `newsyslog` of macOS would give it
  another name, and the service would go on writing into the old file.

*Patterns:* least privilege for each process; the two services are coupled by a request with
a fixed form, and the starter keeps no state (`vm_host.rs` has one trait with launchd behind
it on a Mac, and a child process in the tests).

**What we did not take.** The LaunchAgent, with "somebody has to be signed in": it fails on a
Mac with a closed key bag, and stops with the session. A helper that runs as root and starts
VMs for the program: more rights than needed. The older machine type: macOS 26 does not run
in it.

**Softnet in this chain, measured** on the same Mac with 0.25.0, `root:_iogrid`, mode 4750,
the three rules of Addendum 12 and the name servers in the VM: web sites and port 587 answer.
The Mac does not, neither at its inner address nor at the one in the home (ports 22 and
5900), nor does the router (80, 443, 53 and ping), nor a mail server at port 25. Without the
two name servers no name is found.

**Not proven.** `native` builds in this account: Xcode was never used in it, and the account
does not see certificates of the owner; the installer says so on such a Mac. And everything of
`daemon/README.md` that needs this program itself.

## Addendum 16 — a machine sends no more than the Mac has taken (#904)

**The fault.** On a Mac with macOS 26 a file of 1.4 MB did not come out of a machine with macOS
15.7.7: `tart exec` ended after 0.4 to 0.6 MB with "Transport became inactive", or stood still.
300 KB came whole (MEASURED). The virtual socket of macOS 12 to 15 loses whole blocks of 64 KB
once some 256 KB are on the way that the Mac has not taken, and tells neither side. It is so
without Tart and without its program in the machine, and a machine with macOS 26 has none of it
(READ, https://github.com/openai/tart/issues/1347). `tart exec` can even end with the command's
own code. So a file cannot go on from where it broke off, and the log of a build can have holes.

A second fault lies in Tart's program in the machine up to 0.10 at least, which our image with
macOS 15 has: it sends standard output and standard error from two goroutines at once, and gRPC
does not allow that on one stream (READ in `internal/rpc/exec.go`; 0.14.1, in our image with macOS
26, has a lock there). A log of 3.4 MB on each of the two stood still in 7 of 10 tries, although
never more than 128 KB were on the way (MEASURED). How it stands still is only INFERRED: gRPC wakes
one of the two that wait for room, and the other one sleeps on.

**The repair.** `flow.pl` runs each command in the machine that says much: every script, and the
reading of a result. It passes on 128 KB at most, and then only as much as the Mac answers that it
has taken: one byte for each 16 KB, over standard input, which stays open for that. It is one way
for all machines, also those that lose nothing. It is Perl because each image has that already.

Both streams leave the machine as one, in pieces of 16 KB at most. The head of each says which
stream it is of, how long it is, and a sum over all until there. So only one sender is left, and the
Mac notices at once that a piece is missing or is another one: a file is read again, and a script
ends with that reason. What comes on the error stream of `tart exec` is Tart's own.
MEASURED on a Mac with macOS 26, in a copy of each of our three images: 60 MB, and 3.4 MB on each
of the two streams, came whole; in the two with macOS also 1.4 MB three times and with a Mac that
reads slowly. Without the repair the same machine with macOS 15 lost 1.4 MB in 3 of 3 tries.

The command has a process group of its own. Some builds end all that they have started with a
signal to their group, and `flow.pl` has to live on to say how they ended. The shell around the
script is in that group too: it hears such a signal and goes on.

It ends only when it has read the last answer. In a machine with macOS 26 the program of Tart
(0.14.1) took an answer that came after the end of a command for a fault, `tart exec` ended with 1
instead of the command's code (MEASURED, 1 of 7 cases), and what was not passed on yet may be lost.

**When something is lost all the same.** A piece that is missing shows as soon as the next one
comes. After the last one none comes. So when no answer has come for 10 s and the command is over,
also if something that it has left behind keeps the streams open, or when nothing more may leave,
`flow.pl` sends one more, for the sum alone and as long as a piece can be. It fills what is missing
of another one, and then the sum is wrong. A Mac that is only slow, as while it sends a file on,
takes it later and goes on; to give up after a time in the machine would have ended that upload.
For the last 16 KB the machine waits for no answer, so there the Mac looks itself: a shell that ended
well has said its code before, and a file has the size that was said.
Once the code has come it stays, whatever is lost after it. Lines that something says which the build
has left behind can then be missing, and the log does not always say so.

A loss is the fault of this Mac, also while the customer's own command runs, and he does not pay for
it. A file is read again from its beginning, also when nothing of it comes for 30 s or the connection
breaks. After three tries the order ends with a sentence that names the file and says that the build
is not at fault. Before, it stood until its time limit. The checksum of the whole file is compared
as before.

*Patterns:* flow control with a window and answers, at the level of the application; retry with a
limit; a checksum from end to end.

*Rejected:* a newer program of Tart in the image (it would repair the second fault only, for the loss
is below it, and each owner would fetch the whole image again); waiting longer; a file in
parts of 100 KB with a `tart exec` for each (it does not help the log, and each needs a new
connection); a fixed speed (a Mac whose line is slow takes less, and the rest is on the way
again); a folder of the Mac that the machine can write to (files of a customer on the disk of the
owner, and a way for the machine to his disk).

**Not known:** whether a Mac that itself has macOS 15 loses bytes too. The repair does not depend
on it. And a script whose log stands still for another reason is not told apart from one that says
nothing: it runs until its time limit, as before.
