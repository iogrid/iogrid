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
- `cohere-transcribe-2.0` and `whisper-large-v3` are there on Macs only: they have no image.
- On a Mac there is no card: the graphics chip shares the memory of the Mac. What each model needs there stands in [`list.rs`](../../daemon/crates/workload-ai/src/list.rs). One listener and ZONOS3 run side by side: with 16 GB of memory every one of the list, with 8 GB `whisper-small.en` alone.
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

1. **The files.** They are a release of their own, `ai-mac-1`: the pack from `images/ai-mac/build.sh`, and every model file of `list.rs` under the name that it has there. `images/ai-mac/release.sh <folder> <file> ...` fetches and compares them, cuts what is too large for GitHub into pieces (`<name>.part1`, `<name>.part2`), and puts the licences and the sources beside them that have to be given on (`LICENCES.txt`, FFmpeg, LAME). Everything in the folder goes into the release. The first version of iogridd takes the pack, the five files of `zonos3-mini` and one listener: `cohere-transcribe-2.0`, or `whisper-small.en` with 8 GB of memory (`ours` in `daemon/crates/core/src/run_ai.rs`), or what point 5 says. So the release has the files of every listener. A Mac asks for each file on its own: a model whose files are not there yet costs one sentence in `iogridd status`, and the others work. `releases.iogrid.org/ai-mac-1/` leads there (`infra/k8s/traefik/`).
2. **The program.** Order it like the others, with `iogrid.org/ai/<model>` as the image: `"processor": "arm64"`, `"checked": true`, `"port": 8080`, `"ready": "/health"`, no arguments, no settings, no internet, and it stays. Only the workspaces in `BUILD_GATEWAY_PROGRAMS_OURS` can do this.
3. **The door.** One model may be several programs, for example images on Linux and copies on Macs: `PROGRAM_GATEWAY_AI_MODELS` with `zonos3-mini=<id> zonos3-mini=<other id>`.
   A customer whose words may reach only certain computers: `PROGRAM_GATEWAY_AI_ONLY_ON` with `<workspace>=<computer>,<computer>`, the ids as providers-svc has them, a space between two customers. When none of them can answer, the call gets `503` and never goes to another one. program-gateway says at its start how many computers each such workspace has: look there after a change.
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
- Its `segments` are pieces of up to 35 seconds, and `avg_logprob` and `no_speech_prob` in them are always 0: it does not say them. Its `words` have their times.

Another model of transcribe.cpp is an entry in `list.rs` and a line in `models.txt` and `models.go`; its server is the same. A new voice of ZONOS3 is one more file and one more line in `list.rs`, and the name in `models.go`. Another engine for speech is another entry with its own command: `ai-sound` works with every server that has OpenAI's call for speech and gives its sound as events.

## Switching it on

1. Build the images ([how](../../images/README.md)) and put them into a registry that everybody can read.
2. Order one program for each model from ioGrid's own workspace, with `"checked": true` and as many copies as there shall be. The fields are in [images/README.md](../../images/README.md#the-order).
3. In program-gateway: `PROGRAM_GATEWAY_AI_WORKSPACE` with that workspace, `PROGRAM_GATEWAY_AI_MODELS` with `gpt-oss-20b=<id of the program> …`, then `PROGRAM_GATEWAY_AI=on`. It needs `PROGRAM_GATEWAY_LINE=on`.

A model without a copy answers `503 model_not_ready`; when all copies are busy it is `503 model_busy`. Both say in `Retry-After` when to come back.
