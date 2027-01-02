# The models that ioGrid offers

They answer at `/v1/ai/…` in the form of OpenAI's API ([the contract](../contracts/programs-v1.md#6-the-door-for-ai)). Each one is a program of ioGrid itself on a checked computer of somebody who shares it. 85 % of the price goes to him.

| Model | Kind | Licence | Memory of the card | Price of a million tokens, a minute of sound, or 1,000 characters |
|---|---|---|---|---|
| `gpt-oss-20b` | chat | Apache-2.0 | 16 GB | 1 GRID in, 2 GRID out |
| `qwen3.8-27b` | chat | Apache-2.0 | 24 GB | 1 GRID in, 2 GRID out |
| `gemma-4-12b` | chat | Apache-2.0 | 12 GB | 1 GRID in, 2 GRID out |
| `gemma-4-e2b` | chat | Apache-2.0 | 4 GB | 1 GRID in, 2 GRID out |
| `cohere-transcribe-2.0` | transcription | Apache-2.0 | 4 GB | 0.005 GRID |
| `whisper-large-v3` | transcription | MIT | 4 GB | 0.005 GRID |
| `whisper-small.en` | transcription | MIT | 2 GB | 0.005 GRID |
| `whisper-large-v3-turbo` | transcription | MIT | 6 GB | 0.005 GRID |
| `zonos3-mini` | speech | Apache-2.0 | 3 GB | 0.01 GRID |
| `piper` | speech | MIT; voices: public domain | none | 0.01 GRID |

- What is begun counts in full: 1,000 tokens, a minute, 1,000 characters. On a customer's own computer a call is free.
- The memory of the card is an estimate by the size of the files. Nothing here has been measured on a card yet.
- `whisper-large-v3` is there on Macs only: it has no image. `cohere-transcribe-2.0` has one for ordinary processors (`images/ai-sound/transcription-processor.Dockerfile`), and none for a card.
- On a Mac there is no card: the graphics chip shares the memory of the Mac. What each model needs there stands in [`list.rs`](../../daemon/crates/workload-ai/src/list.rs). One listener and ZONOS3 run side by side: with 16 GB of memory every one of the list, with 8 GB `whisper-small.en` alone. With 16 GB each of the two can run twice, so that two customers talk at the same time ([below](#two-customers-at-the-same-time)).
- A test compares this table with the one that the door uses (`coordinator/services/build-gateway/internal/ai/models.go`).

## Where the files come from

The files under [`images/`](../../images) name each file with its version and its SHA-256, and the build fails when one is different.

| Model | Files | Program, licence |
|---|---|---|
| `gpt-oss-20b` | `ggml-org/gpt-oss-20b-GGUF` | llama.cpp, MIT |
| `qwen3.8-27b` | `ggml-org/Qwen3.8-27B-GGUF`, 4 bits | llama.cpp, MIT |
| `gemma-4-12b` | `google/gemma-4-12B-it-qat-q4_0-gguf`, 4 bits | llama.cpp, MIT |
| `whisper-large-v3-turbo` | `ggerganov/whisper.cpp` | whisper.cpp, MIT; ffmpeg, LGPL and GPL |
| `gemma-4-e2b` (Mac) | `google/gemma-4-E2B-it-qat-q4_0-gguf`, 4 bits | llama.cpp, MIT |
| `cohere-transcribe-2.0` (Mac) | `handy-computer/cohere-transcribe-2.0-gguf`, 8 bits | transcribe.cpp, MIT, in our own `transcribe-server`; ffmpeg, LGPL |
| `whisper-large-v3` (Mac) | `ggerganov/whisper.cpp`, 5 bits | whisper.cpp, MIT; ffmpeg, LGPL |
| `whisper-small.en` (Mac) | `ggerganov/whisper.cpp`, with the half for the Neural Engine | whisper.cpp, MIT; ffmpeg, LGPL |
| `zonos3-mini` (Mac) | `Zyphra/ZONOS3-Mini`, folder `gguf`; voices `savannah` (female) and `wyatt` (male) | audio.cpp, Apache-2.0; ffmpeg, LGPL |
| `piper` (not on a Mac) | `rhasspy/piper-voices`: `ljspeech` and `norman`, both English | Piper, MIT, with espeak-ng, GPL-3.0; ffmpeg |

- **A new model** needs a licence that lets everybody sell its answers. For a voice, read its `MODEL_CARD` too: the licence of the recordings, and that of the voice it was trained on. Many voices of Piper come from recordings for research only and are not allowed here. The newer free ones, also the German ones, need Piper 1.5, which has the GPL-3.0; this image has the last one under the MIT licence.
- Whoever gives an image with espeak-ng or ffmpeg to others owes them the source of these programs.

- The maker of ZONOS3 gives the voices away with the model and does not say who spoke them.

## On a Mac

A Mac runs the same models natively on its graphics chip, and not as images ([ADR 0019](../adr/0019-ai-on-a-macs-own-chip.md)). Its owner has said yes with `IOGRID_PROGRAMS=1` in front of the install command; iogridd fetches the rest.

1. **The files.** They are releases of their own. `ai-mac-1` has every model file of `list.rs` under the name that it has there, and the first pack from `images/ai-mac/build.sh`. A later one has a newer pack and no models (`PACK` in `list.rs` names both): `images/ai-mac/new-sound.sh` makes it out of the last one when only `ai-sound` has changed, without a Mac. The newest is `ai-mac-4`: its `ai-sound` makes the pauses of a voice shorter, says an answer to its end, reads numbers and dates as people do, and adds no word to a recording. `images/ai-mac/release.sh <folder> <file> ...` fetches and compares them, cuts what is too large for GitHub into pieces (`<name>.part1`, `<name>.part2`), and puts the licences and the sources beside them that have to be given on (`LICENCES.txt`, FFmpeg, LAME). Everything in the folder goes into the release. The first version of iogridd takes the pack, the five files of `zonos3-mini` and one listener: `cohere-transcribe-2.0`, or `whisper-small.en` with 8 GB of memory (`ours` in `daemon/crates/core/src/run_ai.rs`), or what point 5 says. So the release has the files of every listener. A Mac asks for each file on its own: a model whose files are not there yet costs one sentence in `iogridd status`, and the others work. `releases.iogrid.org/ai-mac-1/` leads there (`infra/k8s/traefik/`).
2. **The program.** Order it like the others, with `iogrid.org/ai/<model>` as the image: `"processor": "arm64"`, `"checked": true`, `"port": 8080`, `"ready": "/health"`, no arguments, no settings, no internet, and it stays. Only the workspaces in `BUILD_GATEWAY_PROGRAMS_OURS` can do this.
3. **The door.** One model may be several programs, for example images on Linux and copies on Macs: `PROGRAM_GATEWAY_AI_MODELS` with `zonos3-mini=<id> zonos3-mini=<other id>`.
   To which computers a customer's words may go: `PROGRAM_GATEWAY_AI_ONLY_ON` with `<workspace>=<computer>,<computer>`, the ids as providers-svc has them, a space between two customers. **A customer who is not in it reaches no computer at all** and gets `503 model_not_ready`; so do ioGrid's own workspaces, and everybody while the setting is empty. When none of the named ones can answer, the call gets `503` and never goes to another one. program-gateway says at its start how many computers each such workspace has: look there after a change.
4. **How fast each Mac is** says `providers-svc ai` in the pod of providers-svc: the middle and the slowest call, the first sound, the memory for graphics, and one sentence for each thing that is missing. A Mac measures again after each update.
5. **Which listener a Mac has** an operator can say without a new release, in the same pod: `providers-svc ai listen <machine> cohere-transcribe-2.0`, or `all` for every Mac that has no list of its own; `-` takes it back. The Mac asks every five minutes. It fetches the first one of the list first, measures it, and says in one sentence what does not fit into its memory or onto its disk, where 40 GB have to stay free. **It deletes the files of a listener that is not in the list any more**, and its numbers stay in the report. So to try several on one Mac with little space, name one after the other. To change the listener of all Macs without a gap, name both, the new one first; order the program with the new one, change `PROGRAM_GATEWAY_AI_MODELS`, and then name the new one alone.

**What the listeners can.** Of 1,925 words that were said in 60 answers, half of them spoken by a machine and half read aloud by people, each wrote so many differently, a number in digits counted as wrong too (measured on a processor, through `ai-sound`):

| Model | Differ | Of 100 |
|---|---|---|
| `cohere-transcribe-2.0` | 24 | 1.2 |
| `whisper-large-v3-turbo` | 34 | 1.8 |
| `whisper-large-v3` | 39 | 2.0 |
| `whisper-small.en` | 54 | 2.8 |

The smaller forms lose nothing there: Cohere in 8 bits writes the same text as in 16, letter for letter, and `whisper-large-v3` in 5 bits has as many words wrong as in 16.

- Only Whisper takes `prompt`, the words before or the names that may come up, and `temperature`. The door takes both fields for every model; for Cohere they are left out without a word.
- Cohere knows 14 languages: `ar`, `de`, `el`, `en`, `es`, `fr`, `it`, `ja`, `ko`, `nl`, `pl`, `pt`, `vi`, `zh`. Another one is the customer's `400`. Without `language` it finds it out by itself, and `language` in the answer is empty.
- It hears 35 seconds at once. `ai-sound` cuts a longer recording, each time in the clearest pause of ten seconds, so that no piece has less than twelve (`images/ai-sound/pieces.go`): in a rest of half a second the model writes down a word that nobody has said. A piece without any sound does not come to it. The two large Whisper models get pieces of up to 30 seconds, because without `--vad` they write "Thank you." there; `whisper-small.en` has `--vad` and gets every recording as one.
- Its `segments` are these pieces, and `avg_logprob` and `no_speech_prob` in them are always 0: it does not say them. Its `words` have their times.

Another model of transcribe.cpp is an entry in `list.rs` and a line in `models.txt` and `models.go`; its server is the same. A new voice of ZONOS3 is one more file and one more line in `list.rs`, and the name in `models.go`; and a `-louder` with its number, when it is too quiet (below). Another engine for speech is another entry with its own command: `ai-sound` works with every server that has OpenAI's call for speech and gives its sound as events.

**How loud the voices are.** ZONOS3 gives its voices out quietly, and each one differently. `-louder <voice>=<decibels>` in `list.rs` makes a voice louder while it speaks, always by the same number, and holds back single peaks above 0.84 of full scale. To find the number, measure the sound of the voice without `-louder` (`"response_format": "wav"`, about a minute of speech): `ffmpeg -i raw.wav -af ebur128=peak=true -f null -` says `I: … LUFS`, and what is missing to -16 is the number.

| Voice | As the engine speaks | `-louder` | Then |
|---|---|---|---|
| `savannah` | -29.0 to -29.6 LUFS, peaks -8 to -9 dB (three sounds of a Mac) | 13 | -17.1 to -17.9 LUFS, peaks -1.5 dB |
| `wyatt` | -19.7 LUFS (the same model and voice on a processor, not on a Mac) | 3.7 | -16.0 LUFS, peaks -1.5 dB (with the same steps in ffmpeg) |

`savannah` ends a little below -16, because many of her peaks are held back; 15 would reach it and hold back more.

**Pauses.** ZONOS3 sometimes says nothing for a second or longer between two sentences, also when the text is one piece for it. `ai-sound` makes 0.5 s of every silence over 0.8 s, for each voice, and leaves at most 0.3 s after the last word. Silence is what is 40 decibels below the voice, so nothing has to be set for a new voice.

**To the end.** ZONOS3 decides by itself when a text is over, and by chance it does so too early: with a text of four sentences 3 times in 524 for `savannah` and never in 524 for `wyatt`. Twice it stopped after a sentence with one more behind it, once in the middle of a number. The engine reports a good end each time. Numbers are not the reason: the engine writes them as words itself, and with the words in the text the same seeds end at the same moments. So `ai-sound` has a text spoken sentence by sentence and compares the seconds of each one with its letters. The first sentence that a voice says when the program starts shows how long it needs for a letter. What takes less than three quarters of that is spoken again.

- The first sentence is heard while it is made, so the first sound is as early as before. If it breaks off, there is a pause of a quarter of a second, and it begins again.
- A later sentence is held back as long as the listener still has two seconds to hear. If it breaks off before that, he hears nothing of it, otherwise it is as with the first one: the beginning of the sentence comes twice. Calculated for a Mac mini and a break at any place, he hears 8 of 10 in an answer of 16 seconds, and 2 of 10 in one of 27 seconds.
- Two attempts of the same length are taken for whole: such a text is short for its letters. Below half of the usual time it takes three. Attempts that differ end in an error or in a broken stream, never in a good end.
- Not noticed is a sentence that lacks less than about a quarter.

## Switching it on

1. Build the images ([how](../../images/README.md)) and put them into a registry that everybody can read.
2. Order one program for each model from ioGrid's own workspace, with `"checked": true` and as many copies as there shall be. The fields are in [images/README.md](../../images/README.md#the-order).
3. In program-gateway: `PROGRAM_GATEWAY_AI_WORKSPACE` with that workspace, `PROGRAM_GATEWAY_AI_MODELS` with `gpt-oss-20b=<id of the program> …`, `PROGRAM_GATEWAY_AI_ONLY_ON` with each customer and the computers for it, then `PROGRAM_GATEWAY_AI=on`. It needs `PROGRAM_GATEWAY_LINE=on`.

A model without a copy answers `503 model_not_ready`; when all copies are busy it is `503 model_busy`. Both say in `Retry-After` when to come back.

**When a computer has no calls**, although it is switched on: `providers-svc ai` says that the yes of its owner to the terms is missing, or that a model breaks there again and again and rests, up to a day. That the Mac runs on its battery, or needs its memory for itself, stands only in `iogridd status` there.

## Straight to the computer

A customer's program can ask for a pass and then go to the computer itself ([ADR 0038](../adr/0038-every-service-goes-directly.md), [the contract](../contracts/direct-v1.md)).
`PROGRAM_GATEWAY_DIRECT` is off, and stays so until vpn-svc and the computers know passes, and the billing-svc runs that came with this: an older one
refuses the question for a pass, and nobody gets one. Then, in this order:

1. The key that signs the passes, made where nobody sees it. It needs no copy: when it is lost, a new one costs nobody more than 10 minutes.

   ```bash
   (umask 077; openssl genpkey -algorithm ed25519 -out /dev/shm/current.pem)
   kubectl -n iogrid create secret generic iogrid-direct-keys --from-file=current.pem=/dev/shm/current.pem
   shred -u /dev/shm/current.pem
   ```

2. `PROGRAM_GATEWAY_DIRECT=on`. Without the key, or without anything else that it needs, the new pod does not start and says what is missing, and the old one goes on.
   Proof: `curl -sS https://build.iogrid.org/v1/direct/keys` names one key.
3. **Another key:** put it into the Secret as `next.pem` beside `current.pem`. A day later, when everybody has it, make it `current.pem`, and the old one `previous.pem` for an hour. No restart.

Off again at any time: no new pass is given out, and the receipts of those from before still count. Each pass is a row of `build_gateway_direct_passes`:
`signed` is what is paid, `counted` is what the computer says, `closed_at` is when the ledger took it. Kept for 30 days.

## When the AI misses its goal

`program-gateway` counts how each call ended and how long it took, in sums for each hour and kind of call (table `ai_hours`, kept for 31 days): no customer, no computer, no model, and no word of a question or an answer. The page `How the service does` of the console, below `Network`, shows them against the goals. These stand in one place, `Goals` in `coordinator/services/build-gateway/internal/ai/tally.go`:

| Of 100 calls | Get their answer | Nine of ten begin within | Nine of ten are whole within |
|---|---|---|---|
| Answers to questions | 95 | 5 s | 60 s |
| Speech to text | 95 | | 20 s |
| Text to speech | 95 | 3 s | 30 s |

They are what we want to reach. Nobody has measured yet what a Mac does with real customers. Not counted is a call that is wrong in itself, or whose customer has no credit, no good key or no computer of his own named for him. Whoever goes away before the end counts for no goal.

The alarm looks every five minutes at this hour and the one before. It needs 20 calls of a kind, or 5 when none of them got an answer, and comes once a day for each kind. What its text says, and what to do:

- **No computer was there:** nobody has a copy of such a model ready. `providers-svc ai` says for each Mac what is missing (above).
- **All computers were at work:** more people ask than there are copies. A [second program for each model](#two-customers-at-the-same-time), or one more Mac.
- **A computer or ioGrid failed:** the log of `program-gateway` has the reason of each one, and `providers-svc ai` says whether a model breaks again and again on one Mac.
- **It took too long, or the answers came late:** compare the numbers of `providers-svc ai` for the Macs. One that is much slower than before is busy with something else.

## The first Mac, step by step

`<machine>` is its id in the owner's list, `<ours>` the workspace of ioGrid's own programs, `<customer>` the one that asks. A key stands in a file of mode 600 with the one line `Authorization: Bearer ...`, never in a command: `curl -H @<file>`. The times are expected and not measured; step 4 measures.

Before it, and with every switch below off:

- **The services** of this version: `billing-svc`, through which the door charges a call, `providers-svc`, `workloads-svc` and `build-gateway`. The tables 0025 (billing), 0015 (providers) and 00009 (workloads) come by themselves. **Where a Mac serves AI already, in this order:** `providers-svc`, `gateway-bff` and `web`; then its owner says yes to the new terms on the website; then `workloads-svc` and `program-gateway`. The last two give nothing to a Mac without that yes, and take its programs away. Then the release of the pack that `PACK` in `list.rs` names, and **iogridd last**: behind an older `program-gateway`, which does not say whose a call is, it begins a fresh program after every call.
- **program-gateway** is new and does not exist until somebody applies it, and with it the rules that let it reach the others. Its file says no pod, and both settings are off. From `main`, once the build of this version has written its image into `infra/k8s/base/program-gateway/deployment.yaml`; look with `kubectl diff` first:

  ```bash
  kubectl apply -f infra/k8s/base/data/networkpolicy-iogrid-pg.yaml \
    -f infra/k8s/base/billing-svc/networkpolicy.yaml -f infra/k8s/base/providers-svc/networkpolicy.yaml
  kubectl apply -k infra/k8s/base/program-gateway
  ```
- **The edge**, after program-gateway, to which two of its routes lead: `kubectl apply -f infra/k8s/traefik/middlewares.yaml`, and only then `ingressroutes.yaml`. The route of `releases.iogrid.org` names a new middleware, and a route whose middleware is missing answers nothing: then no download of ours works. Look at an old one afterwards: `curl -sI https://releases.iogrid.org/latest/SHA256SUMS` leads to GitHub.
- **iogridd** 0.1.10 or newer is released. A Mac that gets it changes nothing by itself: without its owner's `IOGRID_PROGRAMS=1` it fetches no model, measures nothing and offers nothing.
- **The Mac** is [checked and marked as trusted](../RUNBOOKS.md#74-check-a-mac-and-mark-it-as-trusted).

The tables only grow, so the way back from all of it is the images from before.

Nothing of this has run on a real graphics chip yet, so the first Mac is a trial: steps 1 to 4 change nothing for a customer, and step 7 is the first that one can notice. What is open stands in [ADR 0019](../adr/0019-ai-on-a-macs-own-chip.md#what-is-not-proven).

**1. The files** (as long as 8 GB take from where they lie). The folder is made by `images/ai-mac/release.sh`.

```bash
cd <folder> && shasum -a 256 -c SHA256SUMS
gh release create ai-mac-1 --repo iogrid/iogrid --target main --draft \
  --title "AI on a Mac: programs and models 1" --notes-file LICENCES.txt $(ls | grep -v KEEP)
gh api repos/iogrid/iogrid/releases --jq '.[] | select(.tag_name == "ai-mac-1") | .id'
gh api -X PATCH repos/iogrid/iogrid/releases/<id> -F draft=false -f make_latest=false
curl -sSfL https://releases.iogrid.org/ai-mac-1/SHA256SUMS | diff - SHA256SUMS && echo the same
```

If the draft is there already, begin with the third command, which gives its id. The fourth makes it public. `make_latest=false`, because "latest" of the repository is the tool for orders.

*Back:* the same line with `draft=true`. A Mac that has the files keeps on working, another one says in one sentence what it cannot fetch.

**2. Which listener, if not the usual one** (a second).

```bash
ai() { kubectl -n iogrid exec deploy/providers-svc -- /usr/local/bin/providers-svc ai "$@"; }
ai listen <machine> cohere-transcribe-2.0
```

*Back:* `ai listen <machine> -`.

**3. The Mac** (2 minutes, by its owner, in Terminal). It says first how much of the disk it will take. What the Mac does already, builds and phones, stays as it is.

Look at its free disk first. A model is fetched only when 40 GB stay free after it, and a build or a phone starts only with 40 GB free (`ios_min_free_gb` in the settings of iogridd). The voice, the usual listener and the programs take 3.5 GB: a Mac with 44 GB free has them, and then half a GB more on its disk stops its builds. More room is better; otherwise `sudo iogridd --ios-min-free-gb 36 configure` before the installer, which starts iogridd anew, lets builds begin with less. AI's own 40 GB stay.

```bash
curl -fsSL https://iogrid.org/install/mac | IOGRID_PROGRAMS=1 sh
```

As long as the website is older than the release, it answers "need a computer with Linux" and changes nothing. Then the same file comes from the release: `https://raw.githubusercontent.com/iogrid/iogrid/provider-v<version>/web/public/install/mac`.

*Back:* the same line with `IOGRID_PROGRAMS=0`. It ends the programs and deletes their files.

**The owner's yes** (a minute, by its owner, on the website): whoever joined before the terms of 2026-12-28 is asked at "My computers" whether they are all right. Without that yes the queue gives this Mac no program of others, which then waits with "no computer for programs is connected", and the door sends it no call. `ai` says so under `WHY NOT`. *Back:* there is nothing to take back, a yes starts nothing by itself.

**4. It fetches and measures itself** (3.5 GB, so 10 minutes with 50 Mbit/s, and then about 5; not while a build or a phone is on it). `iogridd status` on the Mac says how far it is. Then `ai` shows its numbers. **Go on only when each of the two models has a line with numbers and nothing under `WHY NOT`:** the listener with few words `WRONG`, the voice with its `FIRST` sound in ms. Otherwise that column says what is wrong.

**5. Orders and the line** (5 minutes). In `build-gateway-config`: `BUILD_GATEWAY_PROGRAMS: "on"` and `BUILD_GATEWAY_PROGRAMS_OURS: "<ours>"`. Restart `build-gateway`. In the Deployment of `program-gateway`: `PROGRAM_GATEWAY_LINE` to `"on"`, and then `replicas: 1`, never more: a computer has one line, and only the pod that holds it reaches the computer. Whoever applies its folder again later puts both back, so write them into the file that is applied. Only `<ours>` can order programs then. `BUILD_GATEWAY_PROGRAMS_FOR` lets others in, by the ids of their workspaces; what these order runs on checked computers alone. `everybody` there opens it to every workspace with a key, and to computers that nobody has checked.

```bash
curl -sS -o /dev/null -w '%{http_code}\n' https://build.iogrid.org/v1/programs   # 401, and not 503 programs_off
```

*Back:* stop the programs of step 6 first, then `replicas: 0` and the three settings back.

**6. The two programs** (2 minutes until they are ready). With a key of `<ours>`. One program for each Mac and model: two Macs of one owner never get two copies of the same program, but they do get two programs. A Mac with 16 GB takes two programs of each of the two models: [two customers at the same time](#two-customers-at-the-same-time).

```bash
order() { curl -sS https://build.iogrid.org/v1/programs -H @<file with our key> -H 'Content-Type: application/json' -H "Idempotency-Key: $1-1" \
  --data-raw "{\"name\":\"$1\",\"image\":\"iogrid.org/ai/$1\",\"processor\":\"arm64\",\"stays\":true,\"checked\":true,\"copies\":1,\"port\":8080,\"ready\":\"/health\"}"; }
order cohere-transcribe-2.0
order zonos3-mini
curl -sS -H @<file with our key> https://build.iogrid.org/v1/programs/<id>   # until its copy is ready
```

Nothing else may be in the order: `arguments`, `settings` and `internet` are refused, and processors and memory say nothing here.

*Back:* `curl -sS -X DELETE -H @<file with our key> https://build.iogrid.org/v1/programs/<id>`, each of the two.

**7. The door** (2 minutes). In `build-gateway-config`:

```yaml
PROGRAM_GATEWAY_AI_WORKSPACE: "<ours>"
PROGRAM_GATEWAY_AI_MODELS: "cohere-transcribe-2.0=<id> zonos3-mini=<id>"
PROGRAM_GATEWAY_AI_ONLY_ON: "<customer>=<machine>"        # with a second Mac: <machine>,<machine>
```

and only when all three stand there, in the Deployment of `program-gateway`, `PROGRAM_GATEWAY_AI` to `"on"`. A customer who is not in `PROGRAM_GATEWAY_AI_ONLY_ON` gets no answers, and the log says so for each call. At its start it says for `<customer>` to how many computers his calls go; a setting that it cannot read ends it at its start, and the pod from before stays.

*Back:* `PROGRAM_GATEWAY_AI` to `"off"`. The door then answers `503 programs_off`, and everything else goes on.

**8. The first call** (a few seconds each), with the key of `<customer>`.

```bash
curl -sS -D - https://build.iogrid.org/v1/ai/audio/transcriptions -H @<file with his key> \
  -F model=cohere-transcribe-2.0 -F language=en -F response_format=verbose_json -F 'timestamp_granularities[]=word' -F file=@answer.wav
curl -sS -D - https://build.iogrid.org/v1/ai/audio/speech -H @<file with his key> -H 'Content-Type: application/json' \
  --data-raw '{"model":"zonos3-mini","voice":"savannah","input":"Take your time. There is no wrong answer here.","response_format":"mp3"}' -o said.mp3
```

Then the same call with a sound of 15 minutes, the longest that is taken, **as a compressed file**: `ffmpeg -i long.wav -ac 1 -ar 16000 -b:a 64k long.mp3` makes 7 MB of it. The door takes 25 MB, and 15 minutes as WAV (16 kHz, one channel) are 28.8 MB: that one gets `413 too_large` from 13.6 minutes on. Tell his developers as well. Nobody has seen its answer from a Mac yet. The door waits 2 minutes for it. How long a sound the Mac takes it has measured in step 4: `LONGEST SOUND` in `ai`. It takes 15 minutes when it writes down 11 times as fast as the speaker, for a quarter of the time is kept. A slower one says no at once, `413 too_slow` with the length that it takes in `Iogrid-Longest-Sound-S`, and its customers send shorter pieces.

`Iogrid-Computed-On: graphics` and `Iogrid-Compute-Ms` or `Iogrid-First-Sound-Ms` are what the Mac says itself. A `503` has its reason in `Iogrid-Error`: `model_not_ready` (no copy, or not on one of his computers: step 6), `model_busy` (all are working: `Retry-After`). To see which models a computer serves right now, without a paid call, `GET https://build.iogrid.org/v1/ai/models` with his key (free): each model with `ready` true or false, and a speaking model with its `voices`.

**A new version of iogridd** comes to such a Mac like to any other. Our models leave for it, the Mac changes, measures them again and takes them back. For these minutes the calls that may go to this Mac only get `503 model_not_ready`.

**The next Mac:** steps 2 to 4 there, step 6 again with other names, and its ids into `PROGRAM_GATEWAY_AI_MODELS` beside the first ones and its machine into `PROGRAM_GATEWAY_AI_ONLY_ON`.

## Two customers at the same time

A running program belongs to one customer, and a fresh one begins before the first call of another ([ADR 0019](../adr/0019-ai-on-a-macs-own-chip.md), 15 to 17). So two customers who talk at the same time need two programs of each model, or every call of theirs waits for one to load. A Mac takes two of a model that hears or speaks, if its version of iogridd is newer than 0.1.15 and its memory is enough. `cohere-transcribe-2.0` needs 3,000 MiB and `zonos3-mini` 2,200 MiB, so two of each are 10,400 MiB of the 10,922 that macOS allows for graphics with 16 GB. With 8 GB there is one of each. They need no more disk: both programs read the same files. A program may take half as much again as it needs by plan, but not all of them at the same time: when together they take more than the Mac has beside 4 GB for its owner (12,288 MiB with 16 GB), those over their plan end, and their copies begin again.

Order the second ones like the first ones in step 6, with another name and another `Idempotency-Key`; the image stays the same:

```bash
second() { curl -sS https://build.iogrid.org/v1/programs -H @<file with our key> -H 'Content-Type: application/json' -H "Idempotency-Key: $1-second-1" \
  --data-raw "{\"name\":\"$1-second\",\"image\":\"iogrid.org/ai/$1\",\"processor\":\"arm64\",\"stays\":true,\"checked\":true,\"copies\":1,\"port\":8080,\"ready\":\"/health\"}"; }
second cohere-transcribe-2.0
second zonos3-mini
```

Not `"copies": 2` in the first order: two copies of one program never go to the same computer. When both are ready, their ids go into `PROGRAM_GATEWAY_AI_MODELS` beside the first ones, `zonos3-mini=<id> zonos3-mini=<second id>` and the same for the listener, and `program-gateway` is restarted. The Mac still works on one call at a time; a third customer takes turns with one of the two.

With more than one Mac the orders do not say which program goes to which: while one Mac is away, the other takes both programs of a model. That costs nothing but the turn of a customer, and the door finds them where they are.

*Back:* take the second ids out of the setting, restart `program-gateway`, and delete the two programs.
