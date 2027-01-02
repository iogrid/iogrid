# Programs, version 1

A customer's own program, packed as a container image, on other people's computers. Why it is so: [ADR 0014](../adr/0014-programs-on-somebodys-computer.md).
How requests get there: [the line](./line-v1.md). Tests on all sides read [`programs-v1/vectors.json`](./programs-v1/vectors.json). A message changes there first.

**State:** the words, the tables, the routes and the refusals are there. Everything behind them is off and cannot be switched on yet. Section 9 says who writes what.

## 1. The words

- A **program** is what a customer orders. It has 1 to 10 **copies**, each in another home.
- A **run** is one copy on one computer: one order in the queue, one hold in the ledger. When its computer goes away the run is over, and the copy gets a new one.
- A **place** is what locks a run away on a computer. The order never says which one it is.

| State | Of | Meaning | Charged |
|---|---|---|---|
| `waiting` | both | for a computer; `reason` says for which | no |
| `fetching` | both | the computer fetches the image | no |
| `starting` | both | it runs and is not ready yet | no |
| `ready` | both | it is ready: its computer says so | yes; with a `port` from its first answer on (section 5) |
| `stopping` | both | it has 10 s to end by itself | yes |
| `ended` | both | by itself, with an exit code: one that ends, or one that stays and was never ready | |
| `stopped` | both | by its customer, because its time was up, or for want of credit | |
| `gone` | run | its computer did not go on with it; the copy looks for another one | |
| `failed` | both | `reason` says why | |

A program has the state of its best copy. A copy whose run is `gone` is `waiting` again.

## 2. The routes for customers

At the host for builds, with the same API key or with one from the website that is good for `programs` ([how a program gets it](./device-v1.md)), in `Authorization: Bearer` or `X-Iogrid-Api-Key`. **A key that ends stops no program:** what runs goes on, and costs, until it is stopped here or on the website. A key sees the programs of its workspace and no other; anything else is `404`.

| Route | Does |
|---|---|
| `POST /v1/programs` | Takes an order: `201` and the program. With `Idempotency-Key` the same order twice is one program, and the second answer is `200`. It counts for the whole workspace: whoever has several programs of his own that order puts something of each into it |
| `GET /v1/programs` | `{"programs": […]}`, the newest first, those that are over for 30 days |
| `GET /v1/programs/{id}` | One |
| `DELETE /v1/programs/{id}` | Stops it: `202` and the program. Again: the same |
| `GET /v1/programs/{id}/logs?copy=1&from=0` | `text/plain`: what the newest run of the copy has written, from this byte on. `Iogrid-Next` is the `from` of the next call, `Iogrid-Run` the run: with another one it begins at 0. `wait=20` waits up to 20 s for something new. We keep the last MiB, for 7 days |
| any method on `/v1/programs/{id}/http/…` | Goes to the program. Section 5 |

**A program** in an answer (`programs.Program`, in `coordinator/services/build-gateway/internal/programs/programs.go`) has the name of the `key` that ordered it, never the key: for a key from the website its id, as the list of keys has it. An order from the website has none.

**The order** (`programs.Order`, with its limits, in `coordinator/services/build-gateway/internal/programs/order.go`):

| Field | Without it | |
|---|---|---|
| `image` | needed | in a registry that everybody can read. Its tag becomes a digest when the order is taken. The folders that it names for its data (`VOLUME`, at most 100) are made where it does not have them, for root and with the rights 0755; what is in them goes with the run, like all that it writes |
| `stays` or `ends_after_secs` | one is needed | it runs until it is stopped, or for 6 hours at most |
| `processor` | whatever the image is for | `amd64` or `arm64` keeps every other computer out. The answer has none where the image is for both |
| `cpus`, `memory_mib` | 1; 2048 for each | up to 32 and 131072 |
| `card_memory_mib` | 0: no card | what the graphics card must have at least |
| `port`, `ready` | no requests; ready as soon as the port is open | `ready` is a path that answers with 2xx, without a `?` |
| `internet` | `false`: no network at all | `true` only runs at owners who have said yes to the use of their line |
| `checked` | `false` | only on computers that ioGrid has checked. **With `settings` or `arguments` it is always so,** and with every order as long as only invited workspaces may order. Without a `port` nobody but its computer sees that a program runs: who does not want to pay on that computer's word alone takes `checked` |
| `copies`, `country` | 1, any | more than one only with `stays`. The country is where the computer's address is |
| `arguments`, `settings` | those of the image | `settings` are environment variables |
| `name` | none | |

**The `settings` with their names and the `arguments`** are encrypted in the tables of build-gateway until the program is over, then they are deleted. They go only to the computer that runs the program. The queue and our own logs hear only that there are some; an answer has their names as long as the program is not over. **What a program writes** is encrypted in the tables as well.

**A refusal** is `{"error": code, "message": one sentence, "field": …}`: `400 bad_order` with its field, `401 invalid_api_key`, `402 insufficient_credit`, `404 not_found`, `409 idempotency_conflict`, `410 workspace_closed` (its owner is deleting the account; from then on its keys are `401` as unknown ones are), `429 too_many`, `503 programs_off` (also for a workspace that may not order yet); and `503 registry_unavailable` or `billing_unavailable`: the image could not be looked up, or the credit not be held, so try again; `503 unavailable`: nobody could check the key just now, and it may well be good. An `Idempotency-Key` makes that safe.

**For our pages** gateway-bff has checked who asks, and then uses the same routes at `/internal/v1/workspaces/{workspace}/programs…` with the service token. Bodies and answers are the same.

## 3. The queue

A run is a workload of the type `WORKLOAD_TYPE_PROGRAM` (6) with the payload `ProgramRequest`, platform `program`, and the label `build_id` = the id of the run.

A computer gets a run only if all of this is so:

1. It has named `program` in this poll, with protocol 2. **An old program of an owner never does, and never gets one.** For a customer's image it also says `program_guard=1` or more: no way from an image into the home of its owner, no words of the customer in its log, no swap and no crash dump ([ADR 0022](../adr/0022-what-keeps-content-from-the-owner.md)). One that does not say so gets our own models only.
2. It can give the processor, processors, memory, memory of the card and disk (image times 3, plus 2 GB). Images that nobody uses any more count as free space: they go when it is needed. To one that says `program_stays=false` goes only a program that ends within an hour.
3. `internet`: its owner has said yes. `checked`: ioGrid has marked it. `country`: providers-svc says so, by its address, not the computer itself.
4. No other copy of the program is at the same owner or in the same home. A home is known by its address: that of IPv4, or the /48 of IPv6. An owner or an address that is not known counts as the same, and so does an address of IPv4 beside one of IPv6, for a home may have both. When providers-svc does not answer, the last known owner, country and mark stay for this comparison; nobody counts as checked by them.
5. For a program that stays: it was there in most hours of the last 14 days. Is there none, the best one gets it.
6. It has not handed back this program in the last 30 minutes: ended it before it was ready, or less than 10 minutes after that (but not with `owner`, which is no reason once it was ready). One that could not run the programs of three customers in 30 minutes, which others could, gets for so long only what no other computer has taken for a minute. An order that no computer can take says nothing about a computer. For ioGrid's own models on a Mac (`iogrid.org/ai/…`, ADR 0019) the 30 minutes are one: a Mac hands them back for each build and phone.

At most one program for each answer. Our own programs and those of the owner himself come first.

## 4. The computer

**The poll** is the present one, `GET /v1/providers/{id}/assigned-workloads`. A computer may have two that ask: one for builds and phones, and one with `platforms=program` alone. **Each answer is only about what its question names:** `active` and the assignments of one say nothing about what the other one has. What a computer can give to *one more* program now, with what it needs itself and what runs already taken off:

```
protocol=2&platforms=program&processor=amd64&program_cpus=6&program_memory_mib=12288
&program_card_memory_mib=12282&program_disk_mib=40000&program_internet=true&program_guard=1&runs=<attempt>,<attempt>
```

A card is given to one run at a time: while one has it, `program_card_memory_mib=0`.

`&program_stays=false`: it can run a program that ends by itself within an hour (`ends_after_secs` 1 to 3600), and no other. Something else of its owner waits for the end of all programs, builds and phones on a Mac above all. Without this word it takes both. A computer gives an order that does not fit back (`owner`, `retry`). Our own models have no end and come all the same: they leave their place to a build.

`runs` are the attempts that have not ended there. Only those have a sign of life by the poll: one that has ended, and whose report the service could not take yet, has none any more. Without `runs`, from a program of before, all have one.

**Our own models without an image** ([ADR 0019](../adr/0019-ai-on-a-macs-own-chip.md)): a Mac names those that it could begin with now, `&ai=whisper-small.en,zonos3-mini`. Then `image` is `iogrid.org/ai/<model>`, which is in no registry and has no digest, and only ioGrid's own workspaces may order it. Such an order is for `arm64` with port 8080 and ready path `/health`, without arguments, settings and internet; its processors, memory and disk say nothing. A computer that names models and gives 0 of everything else gets nothing but those.

**The assignment** has `platform`, `attempt_id`, `run_id`, `program_id`, `copy`, `image` (with a digest), `image_mib`, `processor`, `cpus`, `memory_mib`, `card_memory_mib`, `ends_after_secs` (0: it stays), `port`, `ready`, `internet`, and from build-gateway `arguments` and `settings`. **Nothing of `arguments` and `settings` is ever written to a log or a disk outside the place** (in Rust: `Hidden`).

**Reports** go to the present address for an attempt:

| When | Body |
|---|---|
| the image is being fetched, it starts, it is ready | `{"status":"running","stage":"fetching"}`, `"starting"`, `"ready"` |
| it ended by itself | `{"status":"succeeded","exit_code":0}`, or `{"status":"failed","exit_code":3,"failure":"program"}` |
| it could not | `{"status":"failed","exit_code":-1,"failure":…}`: `image`, `start`, `ready` (not within 10 minutes), `memory`, `owner` |
| the time was up | `{"status":"timed_out","exit_code":-1,"failure":"time"}` |
| its customer stopped it | `{"status":"cancelled","exit_code":-1}` |

`"retry": true` beside a `failed` before `ready` means: the fault is here, give it to another computer. The ioGrid program sends it with `owner`.

`"ended_secs_ago": 3420` stands in each last report: so long ago the run has ended there, counted anew for each try. The time that is charged ends then, never before `ready` and never after the report was heard. It can only make that time shorter, so it is believed. With `owner` the time ends at the last sign of life before the report, if that is earlier: the ioGrid program says it also about a run that was interrupted while the computer was off.

**What an end makes of the copy** stands word for word in `ends` of the vectors, for all sides: `ready` = it was ready on this computer, `before` = on another one before that, `counts` = this computer is one of the three, `again` = it may have the program again at once.

- **Only its customer, the want of credit and, for a program that ends, its own end or its time end a copy.** `cancelled` that nobody asked for, `timed_out` of one that stays, and every other end of one that stays and was ready on some computer send it to another one.
- A program that was never ready is over with `image`, `start`, `ready`, `memory` or an exit code: that is most likely its own fault. With `owner` it goes to another computer.
- **After three different computers it is `failed`**, also when they say `owner`, if it was never ready. One with a `port` was ready where it has answered a request (section 5). A run that was ready for 10 minutes begins the count anew. Computers that go silent, or are taken back after `ready`, do not count as one of the three, but after 10 runs in a row without those 10 minutes it is `failed` as well. One that stays and was ready before has these 10 runs in each case, for its registry may be away for a while: from the fourth on there is a pause before the next one, of one minute, two, four and so on, an hour in all. One that ends is also `failed` when it was `ready` three times and did not get to its end. None of these counts holds for ioGrid's own models on a Mac: their program waits until a Mac is free.

- **Stop:** an attempt that is missing in `active` of an answer to the poll is stopped, with 10 s to end. A poll that fails means nothing.
- **The owner takes his computer back:** the program gets 30 s, then `failure: owner`; the copy goes on elsewhere.
- **The log** goes to the present address for logs, in parts, at the latest every 2 s when there is something new: `{"stream":"stdout","from":1234,"text":…}`. `from` is how many bytes of text of this run went before, so a part that comes twice is kept once.
- **When a computer is silent** for 2 minutes in its poll the queue takes the run away: `gone`. Requests get their `503` after 6 s already, because the line is gone.
- **When most computers fall silent at the same moment** the fault is ours: the computers of two owners or more were heard for the last time within the same 30 seconds, and more owners are silent so than are heard. Then no program is taken away, for 10 minutes. While nobody at all is heard, two computers that fell silent together are enough, whoever they belong to, and it lasts until somebody is heard again: no other computer could take a program. After that the silence of each computer counts from the beginning. Nothing after its last sign of life is charged, as always.
- After a start of the ioGrid program everything that is left of old runs is cleaned away before the first poll.

**Two switches of the owner:** one for all work, and the use of his internet line. A yes from before, to builds for the iPhone or Android, is no yes to programs.

## 5. Requests to a program

`/v1/programs/{id}/http/a/b?c=d` reaches the program as `/a/b?c=d`, with the same method, headers and body.

- **The ioGrid key never reaches the program.** Whose program wants an `Authorization` of its own puts our key into `X-Iogrid-Api-Key`; then `Authorization` goes through.
- Limits: 8 MB each way, 60 s until the answer has ended, 16 at a time for each program (`429`).
- With several copies each request goes to the one with the fewest open requests. A copy whose computer is gone gets none.
- **We see for ourselves that it answers.** program-gateway sends each run a `GET` down its line, from `ready` on until the first good answer and then once a minute, with `User-Agent: ioGrid (asks whether the program answers)`: to its path for `ready`, where only 2xx is good, or without one to `/`, where every answer is good. An answer below 500 to a request of its customer counts as well, and while there are such, we send none.
- **Only the time with answers is charged:** from the first good one until the end. When the last one is more than 3 minutes old, nothing after it is charged until the next one. Whether the program, its computer or program-gateway is at fault makes no difference.
- **After 5 minutes in which it is asked and gives no good answer, the copy goes to another computer.** It counts as one of the three that could not run it. A computer without a line is one that gives none, but only when another computer has a line: is there none at all, the fault is ours, and nobody is sent away.
- `503 computer_gone` or `503 not_ready` (nothing is ready now, with `Retry-After`), `502 program_failed`, `504 too_slow`, `413 too_large`, `409 no_port`, `405 bad_method` (`CONNECT`), `503 unavailable` (it is our own fault). **None of them is repeated by us.** All have the header `Iogrid-Error`, so that nobody takes them for an answer of the program.
- The path, the query, headers and bodies are in no log of ours.

## 6. The door for AI

The form of OpenAI's API, so that their libraries work with another address and our key. A key that is made on the website is good here too, when ioGrid knows who has made it, as of every key since 29 December 2026: an older one gets `401`, so make a new one; one that is made for AI alone (scope `ai`) is good for nothing else.

| Route | Answers |
|---|---|
| `POST /v1/ai/chat/completions` | as there, also with `"stream": true` |
| `POST /v1/ai/audio/transcriptions` | multipart, `file` up to 25 MB (15 minutes as WAV with 16 kHz have 28.8 MB: send mp3 or opus), and five minutes to arrive; `json`, `text`, `verbose_json` |
| `POST /v1/ai/audio/speech` | sound: `mp3`, `wav`, `opus` |
| `GET /v1/ai/models` | the models this installation offers, each with `ready` (a checked computer serves it right now) and, for one that speaks, its `voices`. Needs a key; never charged. So a caller sees what a call would reach without paying for a word |

- **Your calls go only to the computers that ioGrid has named for your workspace.** Without such a list each call is `503 model_not_ready`, free, and goes nowhere.
- Behind each model stands one of **our own** programs, which stays, on checked computers only. Which model is which program is a list in the settings of program-gateway: name, kind, id of the program.
- Refusals here have OpenAI's form: `{"error": {"message", "type", "code"}}`, and the code again in the header `Iogrid-Error`. An unknown model is `404 model_not_found`.
- **When a computer goes away or is full before it has answered, the door asks one other copy**, once: a question changes nothing anywhere. It is one call and one price. After the first byte of an answer nothing is asked again.
- **A sound that is too long for the computers that are there** is `413 too_slow`, at once and free: "The computers with this model that are there now write down at most 5 minutes of sound in one call. Please send it in parts." `Iogrid-Longest-Sound-S` says the same as a number of seconds. How long that is each Mac has measured itself, up to 15 minutes. The door first asks a computer that takes more. A computer that is slower than it has measured gives `504 too_slow`, and no second one is asked: the time is over.
- **A refusal can be read while you still send**: the door takes the rest of a call that it refuses, for 5 seconds at most, so a client that sends first and reads afterwards gets the answer and not a broken connection.
- **A workspace has a limit for a day**, so that a loop does not use up all of its credit: its calls may cost at most 500 GRID in 24 hours (`IOGRID_CREDIT_AI_PER_DAY` of billing-svc), whichever key and model they have. Open calls count with the most that they may cost, and a hold until a day after its end. Beyond that it is `429 daily_limit_reached`.
- Fields that a model does not know, `prompt` and `temperature` with a model that takes no hint, are left out ([which model takes what](../operator/ai-models.md#on-a-mac)). A `language` that it does not know is `400`.
- Texts and sounds are in no log and in no table, and on no disk of a Mac.
- **A program on a Mac belongs to one customer at a time.** It ends, with all that its memory has of your calls, before the first call of another customer, and when you have sent nothing for 60 seconds. While you go on, nobody waits for that. The first call at a Mac that another customer has just used waits until a fresh program is loaded, some seconds; two who come at the same time have it for 30 seconds in turns. In the header `Iogrid-For` the door tells the Mac only which calls are of the same customer, with a word that is made out of the workspace and the run and says to nobody who that is. Without it iogridd takes each call for one of another customer.
- **What is not protected:** the computer and our door work on your words, so both have them in their memory for that time. Whoever has the rights of an administrator on a Mac could read them there, up to 60 seconds after your last call. So these calls go only to computers that ioGrid has checked, and never to others.
- **How long the computer itself took** says a Mac in the headers of an answer, without the way and without the calls before it: `Iogrid-Compute-Ms` for a transcription, `Iogrid-First-Sound-Ms` for speech (the headers leave with the first sound). `Iogrid-Computed-On` is `graphics` or `neural-engine` (its first half there, the rest on the graphics chip): how the program was started. An answer without them comes from a computer that does not say it.

## 7. What it costs

Rows of the table `price`, so another price is no new version. In nanoGRID:

| Row | Amount | For |
|---|---|---|
| `program_minute` | 20,000,000 (0.02 GRID) | a size and minute of a program that ends |
| `program_stay_minute` | 2,000,000 (0.002 GRID) | a size and minute of a program that stays, without a card |
| `program_card_minute` | 30,000,000 (0.03 GRID) | a minute for each 16 GB of card memory that are begun; 4 processors and 8 GB of memory are in it |
| `ai_unit` | 1,000,000 (0.001 GRID) | see below |

- **A size** is one processor or 2 GB of memory, whichever gives more (`Order.Size`). What a program with a card wants beyond 4 processors and 8 GB is counted in sizes at `program_minute`.
- **Units:** a chat 1 for each 1,000 tokens in and 2 for each 1,000 out; a transcription 5 for each minute of sound; speech 10 for each 1,000 characters. What is begun counts in full, and a call is at least 1.
- **From `ready` until the end**, or until the last sign of life if the computer went away: its last poll or report that the queue has had, not that of its line. Of one with a `port` only the time in which it answers (section 5). Each minute that is begun counts. Each copy is charged by itself. Nothing after its customer has stopped it is charged, also when the computer hears of that later. A slice, too, charges only until that sign of life, and while there is none, nothing more is held.
- **In slices, as phones are:** when a run is ready, 10 minutes are held; 5 minutes before they are used up, the next 10. Is there no credit for a slice, the run ends with it: `stopped`, "Your GRID are used up." One day before that the customer hears of it.
- **When other orders of its workspace hold the credit**, a copy that needs it to go on waits for what they give back, with its `reason`, and asks every 30 seconds. It is `stopped` only when also they have none. A new order gets its `402` at once.
- A program that ends holds the whole of its time at the order, as a build does, and gets back what it did not use.
- **85 % go to the owner** of the computer, for each slice that is closed. **On your own computer it is free.**
- **AI:** a key and a run have one open hold while there are calls; each slice of it is charged by its units. It closes after 10 minutes without a call, and after 24 hours. What the ended calls cost is off the customer's balance at once. Our own programs behind the door cost us nothing by the minute; their owners earn from the units. A call that goes directly is held for 6 hours instead of 30 minutes at most (`hold_minutes`), and only while so much stays free beside it (`leave_units`): [`direct-v1`](direct-v1.md) section 6.
- A hold says what it is for (`kind`). Open programs and AI do not count as open builds, and builds do not count as open programs.

## 8. The place, on the computer

One Rust trait for all systems, `Place` in `daemon/crates/workload-program/src/place.rs`: `offer`, `prepare`, `start`, `connect`, `ended`, `log`, `stop`, `clean`, `leftovers`, and `tidy` for what no run has needed for long. `is_ready` and `request` are written once, on top of `connect`. `made_up::MadeUp` is one for tests (feature `made-up`).

Behind it, one after the other: gVisor on Linux, with a card if there is one; WSL containers on Windows; Tart on a Mac; KVM on Linux without a card. Every place has to pass the same list, on a real computer, before an owner gets it:

1. An own kernel, or one that answers the program's calls itself. No rights of root outside, no way to the owner's files.
2. Without `internet`: no network at all. With it: never the computer, its home network, or an address inside it.
3. No more processors, memory, disk and processes than ordered.
4. Nothing of a run is left after `clean`, also not in the memory of the card.
5. A program that eats all of its memory, writes its disk full or ignores the end harms nobody but itself. What it writes and the disk has not taken yet is no memory of its own: it is slowed down for that and not ended.
6. An image that comes slowly holds nobody else's up. Several come side by side. Each has five minutes, and one second more for each 4 MB of it that has come. After that it is late: it comes on, but what its order holds is on offer again, and when another program needs that, the run ends with `owner` and `retry`. To be unpacked it has five minutes of its own, and one second more for each 32 MB. Of all files that the disk can have 5 % stay free: an image that has more than that is refused, and with fewer nothing is on offer until images have gone.
7. No registry leads to this computer, to its home network, to the address that the home has outside, or into a VPN of its owner.
8. A fault of ours in the work for one program ends that program's work and no other program.

`daemon/crates/workload-program/tests/real-linux.sh` tries 1 to 5 on a fresh Linux computer, with one command, and `real-mac.sh` beside it 1 to 7 on a Mac.

## 9. Who writes what

Five people at once. **Each file has one owner; nobody edits another's.** Frozen, and changed only by the architect: `proto/` and what is generated from it, `docs/contracts/{line,programs}-v1*`, `daemon/Cargo.toml`, `cmd/*/main.go` of build-gateway, `internal/line/line.go`, `internal/programs/{programs,order,answers}.go`, `workload-program/src/{lib,order,place,made_up}.rs`, and the lists of routes, manifests and connections of `program-gateway`. Who needs something there says so instead of changing it. `Cargo.lock` and `go.sum` are made anew at a merge, not merged by hand.

### A. The line and the door

| | |
|---|---|
| His files | `daemon/crates/line/`, but the words in it; in build-gateway `internal/line/` (new files beside `line.go` and `store.go`), `internal/door/` (new), `cmd/program-gateway/line.go`, `go.mod` |
| Gives | `line.Lines` for E: `Do` sends one request to one run, `Alive` says whether a computer is there. For B, in Rust: `pub async fn keep_open(base_url: String, authorization: HeaderValue, door: Arc<dyn Door>, up: watch::Sender<bool>, end: watch::Receiver<bool>)`, which returns only when `end` is true or the line was `replaced`; `up` says whether the line stands |
| Takes | `programs.Directory` (there), `workload_program::Door` (there) |
| Is ready when | a Rust end talks to a Go end in a test through both real programs with a made-up place: 16 requests at once, 8 MB, a break in the middle, `move` with a request open, a spent key, `replaced` |
| Libraries | Go `github.com/coder/websocket` and `golang.org/x/net/http2`; Rust `tokio-tungstenite` with rustls, and `hyper` with `http2` |

### B. The place on Linux, the card, the installer

| | |
|---|---|
| His files | `daemon/crates/workload-program/src/{gvisor,worker,poll}.rs` (new), `daemon/crates/core/src/{run_programs.rs (new),host.rs,capability_report.rs,lib.rs,main.rs}` and its `Cargo.toml`, `installer/linux/`; all of providers-svc with migration 0012 |
| Gives | the worker: poll, prepare, start, ready, reports, log, stop, clean. The report of the computer: its processor and `cards` in `HardwareInventory`, `program_enabled` and `internet_enabled` beside them (`registration.proto`, stored by providers-svc) |
| Takes | the assignment and the poll of section 4 (there), A's `keep_open`. Until that is there he uses `OpenDoor` in his tests. Who of A and B is merged second writes the one call in `run_programs.rs` |
| Is ready when | on a real Linux computer an image runs with and without a card, the list of section 8 is green, and `programs` is `false` in the settings until the owner has said yes |

### C. Order, queue, copies, country, charge

| | |
|---|---|
| His files | in build-gateway `internal/programs/` (new files), `cmd/build-gateway/programs.go`, `internal/credit/`, `internal/workloadclient/`; all of workloads-svc with migration 00008; billing-svc with migration 0024, but `0025` and what belongs to it |
| Gives | the routes of section 2 but `http`, and `/internal/v1/programs/runs/{run}/{job,status,logs}` for the queue, which picks the address by the type of the work; the same routes at `/internal/v1/workspaces/{workspace}/programs…` for D; the ledger's `kind` for a hold and the three rows for programs |
| Takes | `programs.Order`, `Tables` (there), the queue for the last sign of life |
| Is ready when | with a real PostgreSQL: a program of two copies goes to two homes of different owners and addresses, one goes away and comes again elsewhere, the charge ends with the last sign of life, a slice without credit stops it. **A test shows that a poll of today's programs of owners never gets one**; it is there and stays |
| First | the reports: workloads-svc has to pass on `stage`, which it leaves out today |
| Mind | asking a registry for the digest is a call from our network to an address that a customer has written: only to public addresses, checked after the name is resolved, and again at each redirect |

### D. The tool and the pages

| | |
|---|---|
| Its files | `cmd/iogrid/`, `web/`, in gateway-bff `internal/handlers/programs.go` (new) and its routes, `docs/operator/public-api.md` for them |
| Gives | `iogrid up <image> --port 8080 [--card 4G] [--copies 2] [--country DE] [--internet] [--checked] [--set NAME]` (it stays), `iogrid run <image> --for 1h -- <arguments>` (it ends; its output is shown live, its exit code is the tool's own), `iogrid ls`, `iogrid logs <id> [-f]`, `iogrid stop <id>`; the pages for the same, and those for owners of a computer that is no Mac |
| Takes | the routes of section 2 (their words are there; until C is merged against a server in the test) |
| Mind | a value of a setting is never an argument of the tool: `--set NAME` takes it from the environment or asks. A progress bar while the image is fetched. No page offers a program before it is switched on |

### E. The door for AI

| | |
|---|---|
| His files | in build-gateway `internal/ai/` (new) and `cmd/program-gateway/ai.go`; `images/ai-*/` (new) with their builds; billing-svc's migration `0025` (the row `ai_unit` and the use of a call) with its own files |
| Gives | section 6, and one image each for chat, transcription and speech, each with its model in it, a `/health` and no need of the internet |
| Takes | `line.Lines`, `programs.Directory` (both there; until A is merged a made-up one) |
| Also his | program-gateway then calls billing-svc: a row in `infra/k8s/connections.yaml`, the two NetworkPolicies, the chart, and `scripts/test-check-public-routes.sh`, which names who may |
| Is ready when | OpenAI's own library for Python gets an answer from all three, also as a stream, and each call is charged once |
