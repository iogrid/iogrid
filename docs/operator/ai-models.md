# The models that ioGrid offers

They answer at `/v1/ai/…` in the form of OpenAI's API ([the contract](../contracts/programs-v1.md#6-the-door-for-ai)). Each one is a program of ioGrid itself on a checked computer of somebody who shares it. 85 % of the price goes to him.

| Model | Kind | Licence | Memory of the card | Price of a million tokens, a minute of sound, or 1,000 characters |
|---|---|---|---|---|
| `gpt-oss-20b` | chat | Apache-2.0 | 16 GB | 1 GRID in, 2 GRID out |
| `qwen3.8-27b` | chat | Apache-2.0 | 24 GB | 1 GRID in, 2 GRID out |
| `gemma-4-12b` | chat | Apache-2.0 | 12 GB | 1 GRID in, 2 GRID out |
| `gemma-4-e2b` | chat | Apache-2.0 | 4 GB | 1 GRID in, 2 GRID out |
| `whisper-small.en` | transcription | MIT | 2 GB | 0.005 GRID |
| `whisper-large-v3-turbo` | transcription | MIT | 6 GB | 0.005 GRID |
| `zonos3-mini` | speech | Apache-2.0 | 3 GB | 0.01 GRID |
| `piper` | speech | MIT; voices: public domain | none | 0.01 GRID |

- What is begun counts in full: 1,000 tokens, a minute, 1,000 characters. On a customer's own computer a call is free.
- The memory of the card is an estimate by the size of the files. Nothing here has been measured on a card yet.
- On a Mac there is no card: the graphics chip shares the memory of the Mac. What each model needs there stands in [`list.rs`](../../daemon/crates/workload-ai/src/list.rs), and a Mac of 8 GB runs speech to text and ZONOS3 side by side.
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
| `whisper-small.en` (Mac) | `ggerganov/whisper.cpp`, with the half for the Neural Engine | whisper.cpp, MIT; ffmpeg, LGPL |
| `zonos3-mini` (Mac) | `Zyphra/ZONOS3-Mini`, folder `gguf`; voices `savannah` (female) and `wyatt` (male) | audio.cpp, Apache-2.0; ffmpeg, LGPL |
| `piper` (not on a Mac) | `rhasspy/piper-voices`: `ljspeech` and `norman`, both English | Piper, MIT, with espeak-ng, GPL-3.0; ffmpeg |

- **A new model** needs a licence that lets everybody sell its answers. For a voice, read its `MODEL_CARD` too: the licence of the recordings, and that of the voice it was trained on. Many voices of Piper come from recordings for research only and are not allowed here. The newer free ones, also the German ones, need Piper 1.5, which has the GPL-3.0; this image has the last one under the MIT licence.
- Whoever gives an image with espeak-ng or ffmpeg to others owes them the source of these programs.

- The maker of ZONOS3 gives the voices away with the model and does not say who spoke them.

## On a Mac

A Mac runs the same models natively on its graphics chip, and not as images ([ADR 0019](../adr/0019-ai-on-a-macs-own-chip.md)). Its owner has said yes with `IOGRID_PROGRAMS=1` in front of the install command; iogridd fetches the rest.

1. **The files.** They are a release of their own, `ai-mac-1`: the pack from `images/ai-mac/build.sh`, and every model file of `list.rs` under the name that it has there. `images/ai-mac/release.sh <folder> <file> ...` fetches and compares them, cuts what is too large for GitHub into pieces (`<name>.part1`, `<name>.part2`), and puts the licences and the sources beside them that have to be given on (`LICENCES.txt`, FFmpeg, LAME). Everything in the folder goes into the release. The first version of iogridd takes the pack, the two files of `whisper-small.en` and the five of `zonos3-mini`, 2 GB in all, and on Macs with 16 GB of memory the two of `whisper-large-v3-turbo`, 2.8 GB more (`comes` in `daemon/crates/core/src/run_ai.rs`). A Mac asks for each file on its own: a model whose files are not there yet costs one sentence in `iogridd status`, and the others work. `releases.iogrid.org/ai-mac-1/` leads there (`infra/k8s/traefik/`).
2. **The program.** Order it like the others, with `iogrid.org/ai/<model>` as the image: `"processor": "arm64"`, `"checked": true`, `"port": 8080`, `"ready": "/health"`, no arguments, no settings, no internet, and it stays. Only the workspaces in `BUILD_GATEWAY_PROGRAMS_OURS` can do this.
3. **The door.** One model may be several programs, for example images on Linux and copies on Macs: `PROGRAM_GATEWAY_AI_MODELS` with `zonos3-mini=<id> zonos3-mini=<other id>`.
   A customer whose words may reach only certain computers: `PROGRAM_GATEWAY_AI_ONLY_ON` with `<workspace>=<computer>,<computer>`, the ids as providers-svc has them, a space between two customers. When none of them can answer, the call gets `503` and never goes to another one. program-gateway says at its start how many computers each such workspace has: look there after a change.
4. **How fast each Mac is** says `providers-svc ai` in the pod of providers-svc: the middle and the slowest call, the first sound, the memory for graphics, and one sentence for each thing that is missing. A Mac measures again after each update.

A new voice of ZONOS3 is one more file and one more line in `list.rs`, and the name in `models.go`. Another engine for speech is another entry with its own command: `ai-sound` works with every server that has OpenAI's call for speech and gives its sound as events.

## Switching it on

1. Build the images ([how](../../images/README.md)) and put them into a registry that everybody can read.
2. Order one program for each model from ioGrid's own workspace, with `"checked": true` and as many copies as there shall be. The fields are in [images/README.md](../../images/README.md#the-order).
3. In program-gateway: `PROGRAM_GATEWAY_AI_WORKSPACE` with that workspace, `PROGRAM_GATEWAY_AI_MODELS` with `gpt-oss-20b=<id of the program> …`, then `PROGRAM_GATEWAY_AI=on`. It needs `PROGRAM_GATEWAY_LINE=on`.

A model without a copy answers `503 model_not_ready`; when all copies are busy it is `503 model_busy`. Both say in `Retry-After` when to come back.
