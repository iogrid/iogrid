# 0019 - AI on a Mac's own graphics chip

Date: 2026-12-27. Refs #20. Builds on [ADR 0014](./0014-programs-on-somebodys-computer.md) (programs, places), [ADR 0015](./0015-the-line.md) (how a call reaches a computer) and [ADR 0011](./0011-a-mac-joins-without-the-terminal.md) (the account of the service). What the messages look like: [`programs-v1.md`](../contracts/programs-v1.md). The models, their files and licences: [`ai-models.md`](../operator/ai-models.md).

**Nothing of this has run at an owner yet.** What was tried ran in virtual machines, where the graphics chip is another one. Section "What is not proven" says what is open.

## Context

Customers' programs belong into a virtual machine on a Mac: they are strangers' code. For AI that is the wrong place. whisper with `small.en` took about 3 times as long on the graphics chip of a virtual machine as on its processor (5.5 s against 1.5 s, the middle of 60 answers, on an M1), and the virtual chip lacks operations that a voice needs. On the Mac itself the same chip is the fast way.

A customer of `/v1/ai` sends sound or text and never code. So what runs can be ours alone.

## Decision

1. **A place on a Mac, "ours, natively".** The one for customers' programs in virtual machines comes later and stands beside it. Both are the same trait (`Place`), so the queue, the line, the door and the bill do not change. An order for it names the image `iogrid.org/ai/<model>` and nothing else: no arguments, no settings, no internet. Only ioGrid's own workspaces can order one, and only a computer that has named the model in its poll gets it.
2. **A fixed list, compiled into iogridd** (`daemon/crates/workload-ai/src/list.rs`): programs, models and voices, each file with its size and its SHA-256, and the whole command line. An order chooses a model and a call chooses a voice, both by name. No file, path, address or argument comes from outside. A new entry is a new version of iogridd.
3. **The engines:** transcribe.cpp (Metal) and whisper.cpp (Metal, and the Neural Engine where this Mac has measured that it is faster) write down, audio.cpp speaks (ZONOS3-Mini, Metal, sound while it is made), llama.cpp answers. In front of those for sound stands our small `ai-sound`, the same program as in the images for Linux. transcribe.cpp is a library and has no server, so ours is around it (`images/ai-mac/transcribe-server`): it takes whisper-server's call and gives its answer, and hands the library samples and a language and nothing else. The library reads one file, the model of the list; it opens no network, starts no program and writes nothing. It takes only sound, words before, language, text and voice, checks their size, and writes the call to the engine itself. The engines have more calls (whisper-server's `/load` opens any file, audio.cpp's options name files), and nobody outside reaches one of them.
4. **Each program in a sandbox** (`native.sb`, `sandbox-exec`), as the account `_iogrid`, which has no password, no home and no rights. Everything is forbidden that the profile does not name: it reads its programs, its model and what Apple gives to every program; it writes only into a folder of its own that goes with it; it has no network at all, not even a port of this Mac. Its calls come over a socket that is a file in that folder.
5. **A keeper for each program** (`iogridd ai-host`), because macOS has no "end with my parent". It compares every program file with the list before each start, and iogridd compares the model, so that a hole in a file of gigabytes brings the file again and not nonsense to a customer. It sets the limits (size of a file, open files, no core dumps), looks at the memory every two seconds, and ends the whole process group when it is too much, when iogridd wants it, when somebody ends the keeper, or when iogridd is gone. It is in a process group of its own, because launchd kills the group of iogridd with it. If the keeper itself is killed, `ai-sound` sees that its parent is not the keeper any more, whose number it got from it, and ends the group. A copy that ends for memory goes on at another computer, like one that breaks off. A sound may be 15 minutes long on a Mac at most, because whisper.cpp keeps all of it in memory: an hour took 1.5 GB more. On a slow Mac it is less (point 8).
6. **One call at a time per Mac, the others wait in line**, whichever model they are for. A build or a phone comes first: AI finishes the call that it works on (60 seconds at most), leaves, and the queue gives its copies to other computers. So does the making of an image for builds, and a new version of iogridd: a model never ends by itself, so the version would wait for it for ever, as it does wait for a customer's program. The reverse holds too: AI waits until the Mac is free. Giving way often says nothing against a model or a Mac, so two rules for customers' programs do not hold for our models: their program is never given up after a number of tries, and a Mac that has handed one back gets it again after a minute and not after half an hour.
7. **Nothing stays of a call.** Sounds lie in the scratch folder only while the call takes. The programs' own logs are switched off, or say only what `ai-sound` says, which has no word of a customer in it.
8. **The Mac measures itself and tells us.** After an update of iogridd or macOS it takes about 20 seconds of our own sound and our own sentences, five times each: the middle and the slowest, the time to the first sound, how much sound or how many tokens, and of 100 words how many were wrong. Speech to text is measured with the graphics chip alone and with the Neural Engine, and the way whose slowest call is shorter is kept. The numbers go to providers-svc with the version, the chip, its cores and the memory that Metal allows. **A model that this Mac has not measured, or that wrote more than 20 of 100 words wrong, is not offered.** So nobody ever has to log in to an owner's Mac, and a chip that refuses costs a sentence and not a customer. **It also measures how long a sound it can take:** one call with a sound six times as long, and from that what fits into three quarters of the time of a call, in half minutes. A longer sound it refuses before it works on it, and says its limit; the door then asks a computer that takes it, and if there is none the customer hears at once how long a part may be. Nobody waits two minutes for a sentence that says no.
9. **A Mac that goes down is not tried again.** A fault in the driver of a graphics chip can take the whole computer with it. So a mark with the boot session of the Mac stands on the disk while a program loads, while it works on a call, and while it is measured. A mark of another session after a restart means that the Mac ended first: this version of iogridd leaves that model alone, whatever was measured before, and says so to the owner and to us. When iogridd is told to end, as at an ordinary restart, the marks go first; when iogridd alone breaks off, they do not count. The marks outlive switching off and on. A power cut looks like a fault. It costs the Mac a model only when it comes in the middle of a call, and not when the model only waits for one, and then until the next version: that is the cheaper mistake.
10. **The owner has one switch**, `IOGRID_PROGRAMS=1`. Off takes no new call, gives the one that is worked on up to 30 seconds and the programs 3 more to end, and deletes the files. There is no second switch for AI on the website: "Share this Mac" there holds all kinds of work, and pausing ends our models like off does. With it iogridd fetches from our own releases one listener and one voice, if they fit: at least 4 GB of memory and 40 GB of the disk stay his, and nothing is fetched while a build or a phone is on the Mac. For each thing that is missing `iogridd status` has one plain sentence.

11. **One listener on a Mac, and which one is a setting.** The best one that fits beside the voice is the default: `cohere-transcribe-2.0`, with 8 GB of memory `whisper-small.en`. The service can name others for one Mac or for all, by name and only from the list; the Mac asks every five minutes. What is not named any more is deleted, because the disk is the owner's, and no more comes than the installer has told him. While the service does not answer, nothing is fetched and nothing deleted.

12. **A model that breaks rests, longer each time:** a minute, 5 minutes, an hour, 6 hours, a day. After an hour without a fault the count begins anew. From the third fault on it "does not work on this Mac": the owner reads why, in one sentence with the time of the next try, and it gets customers only after this Mac has measured it again. A program that never gets ready, or that does not answer any more, counts like one that has ended. Giving way to a build, to a pause or to the owner's own need of memory is no fault.

13. **The owner of the Mac comes first.** A model stays loaded for months, so it leaves when the Mac runs on its battery, and when macOS says in two looks one after the other, 15 seconds apart, that it is short of memory. After that it stays away for 10 minutes, and twice as long each time that it was too early, up to 2 hours. That somebody works at the Mac is no reason to leave, and the terms for owners say so.

14. **Only with a yes of the owner to the terms that name it.** Whoever joined before the terms of 2026-12-28 agreed to builds and phones, not to AI that runs without a virtual machine. The website asks once, for all computers of a person, and providers-svc keeps each answer with its version and its time (`owner_terms`; nothing in it is ever changed). Without a yes workloads-svc hands that computer no programs of others and our door sends it no calls; the owner's own programs on the own computer need none. It is a question and no switch: a yes starts nothing on a Mac where point 10 is off.

macOS 15 or newer, an Apple chip, 8 GB of memory or more.

**The first version hears and speaks.** The chat models of the list, and customers' programs in virtual machines on the same switch, come after the first numbers from real Macs.

## Pattern

- **Ports and adapters** at `Place`: the second adapter for the same port. **Allow list** instead of validation: an order can only point at an entry.
- **Defence in depth**, each layer without trust in the next: our own small parser, the sandbox, an account without rights, the limits.
- **Supervisor per process**, with a pipe as the sign of life: closed means end.
- **Bulkhead of one** (a semaphore for calls) with a queue, and **pre-emption** by what comes first.
- **Capability by evidence:** a computer offers what it has shown, not what its data sheet says.
- **Content-addressed downloads** that go on where they broke off.
- **Desired state, asked for and not sent:** the service has a list of names, and each Mac brings itself there.
- **Anti-corruption layer:** `transcribe-server` gives a library the interface that `ai-sound` knows already.

## Threats (STRIDE)

| | Threat | What stands against it | What is left |
|---|---|---|---|
| Spoofing | Somebody orders `iogrid.org/ai/...` to get at owners' Macs | Only workspaces that the operator has named; a Mac takes only models that it has named | A stolen account of ours can start our own models, nothing else |
| Tampering | A changed file from the release server, or changed on the disk | SHA-256 of every file in iogridd itself, compared when it comes and before each start | Between two starts nothing is compared again |
| Tampering | A sound or a text that breaks into an engine | Our parser first, the sandbox, no rights, a new folder for each start | See "What this does not cover" |
| Repudiation | A Mac says that it has done what it has not | The ledger counts at the door, not at the Mac | An owner can send wrong answers, and a changed program can report any model and any number. No order hangs on the report, and only checked computers get these orders |
| Information disclosure | The owner or another program reads a customer's sound | Nothing is kept, no content in logs, folder with mode 700, no core dumps | The administrator of a Mac can read the memory of every program. That is so on every computer of an owner ([0014](./0014-programs-on-somebodys-computer.md), 6); only checked ones get these orders |
| Information disclosure | A broken engine reads the owner's files and sends them away | It can read none of his files, and has no network. Its only way out is the answer of the call | An answer with facts about the system that every program may read, `/etc/passwd` among them |
| Denial of service | A call that never ends, a file of a million channels, too much memory | Limits for size, time, memory and files; the keeper ends it; one call at a time. Calls that wait and answers that nobody fetches have 160 MB together in iogridd, whoever sends them | The graphics chip is shared with the owner's screen: a long call can make it less smooth |
| Elevation of privilege | Out of the engine into the account, or to root | Sandbox, account `_iogrid`, no setuid program can be started | A fault in macOS itself |

## What this does not cover

- **A fault in the kernel or in the driver of the graphics chip.** A program that may use the chip talks to a large driver. A virtual machine has a smaller one; this is the price of the speed. It is the reason why a stranger's code never gets this place.
- **`sandbox-exec` is deprecated.** Apple has said so for years and starts its own services by the same rules. When a macOS refuses it, the programs do not start, the measurement fails, and the Mac offers nothing. Then this record needs a successor.
- **What the sandbox lets through** (tried in orders, macOS 15 and macOS 26; a part of the rules is Apple's own `system.sb`, so each new macOS has to be tried again): the clock, facts about the machine (`sysctl`), the libraries of the system, `/etc/passwd`, which has no passwords, the compiler for the graphics chip, and signals among its own processes. Refused were homes, `/Applications`, other folders of iogridd, every network call, name lookups, other programs, AppleScript, and signals to its parent.
- **A sound on the disk while its call takes.** The disk of the Mac may be encrypted or not. When the power goes in the middle of a call, the sound lies there until iogridd starts again, which deletes it first. And the memory of a program can hold remains of a call until the next one.
- **Apple's own reports of a crash.** When an engine breaks, macOS may write a report with its registers and stacks into the folder for such reports, whatever the limits of the program say. A short piece of a sound or a text can stand in it, on the disk of the owner, where only an administrator reads it. We know of no setting with which one program switches that off for itself (not tried on a real chip). The terms for owners forbid looking.
- **A keeper that is killed while llama.cpp runs**, which has no `ai-sound` in front of it: it would live on. Its models are not offered yet.

## What is not proven

- The profile and the engines on a real chip and with the Neural Engine. The virtual chip lacks the operation `NORM`, so ZONOS3 was heard there only on the processor.
- Speed on any owner's Mac. The first report after a release says it.
- A sound of 15 minutes until its answer. In a virtual machine with macOS 26 the first 50 seconds of such a call took up to 1,635 MiB with `whisper-small.en` and 2,902 MiB with `cohere-transcribe-2.0`; then the trial ended the keeper. The limits are half as much again as the list says: 2,100 and 4,500 MiB.
- That a voice stays clean over many hours, and how a Mac without a fan does after an hour of calls.

## Rejected

- **In the virtual machine, like everything else:** three times slower than its own processor, see above.
- **Without a sandbox, because the programs are ours:** they are C and C++ that read strangers' files. The account alone could still reach the network of the owner's home.
- **MLX in Python:** an interpreter with hundreds of files is a long list to answer for, and all of it would read strangers' input.
- **Apple's own speech and language models:** they come and change with macOS, so our list could not name them. Whether their terms allow a service to others was not read.
- **All listeners on every Mac, so that a customer can choose:** 9 GB of somebody's disk for models that nobody asks for.
- **transcribe.cpp inside `ai-sound`:** then a fault of the library would end the program that has to say so, and the images for Linux would need the library too.
- **Letting an order name a model file with its checksum:** a model file is input for a C++ parser too. The list stays ours.
- **Logging in to a Mac to measure it:** we do not do that at owners.

## Consequences

- A new model, voice or engine needs a release of iogridd and one of the files (`ai-mac-<number>`). That is slow on purpose.
- The pack contains ffmpeg with LAME (LGPL) as a program of its own; the release has their sources, and nothing in it is under the GPL.
- **Piper is not on Macs**, though it would speak without a graphics chip: its voice was judged too far from a person. Where ZONOS3 does not work, that Mac offers no speech, and its report says why.
- The first version takes about 2 GB of an owner's disk, and up to 5 GB on a Mac with 16 GB of memory, whichever listener is named. The installer says the number that counts for his Mac before it changes anything.

**Status:** Accepted
