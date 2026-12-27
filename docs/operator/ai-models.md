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
| `phonon-31m` | speech | Apache-2.0 | 1 GB | 0.01 GRID |
| `zonos3-mini` | speech | Apache-2.0 | 3 GB | 0.01 GRID |
| `piper` | speech | MIT; voices: public domain | none | 0.01 GRID |

- What is begun counts in full: 1,000 tokens, a minute, 1,000 characters. On a customer's own computer a call is free.
- The memory of the card is an estimate by the size of the files. Nothing here has been measured on a card yet.
- A test compares this table with the one that the door uses (`coordinator/services/build-gateway/internal/ai/models.go`).

## Where the files come from

The files under [`images/`](../../images) name each file with its version and its SHA-256, and the build fails when one is different.

| Model | Files | Program, licence |
|---|---|---|
| `gpt-oss-20b` | `ggml-org/gpt-oss-20b-GGUF` | llama.cpp, MIT |
| `qwen3.8-27b` | `ggml-org/Qwen3.8-27B-GGUF`, 4 bits | llama.cpp, MIT |
| `gemma-4-12b` | `google/gemma-4-12B-it-qat-q4_0-gguf`, 4 bits | llama.cpp, MIT |
| `whisper-large-v3-turbo` | `ggerganov/whisper.cpp` | whisper.cpp, MIT; ffmpeg, LGPL and GPL |
| `piper` | `rhasspy/piper-voices`: `ljspeech` and `norman`, both English | Piper, MIT, with espeak-ng, GPL-3.0; ffmpeg |

- **A new model** needs a licence that lets everybody sell its answers. For a voice, read its `MODEL_CARD` too: the licence of the recordings, and that of the voice it was trained on. Many voices of Piper come from recordings for research only and are not allowed here. The newer free ones, also the German ones, need Piper 1.5, which has the GPL-3.0; this image has the last one under the MIT licence.
- Whoever gives an image with espeak-ng or ffmpeg to others owes them the source of these programs.

## Switching it on

1. Build the images ([how](../../images/README.md)) and put them into a registry that everybody can read.
2. Order one program for each model from ioGrid's own workspace, with `"checked": true` and as many copies as there shall be. The fields are in [images/README.md](../../images/README.md#the-order).
3. In program-gateway: `PROGRAM_GATEWAY_AI_WORKSPACE` with that workspace, `PROGRAM_GATEWAY_AI_MODELS` with `gpt-oss-20b=<id of the program> …`, then `PROGRAM_GATEWAY_AI=on`. It needs `PROGRAM_GATEWAY_LINE=on`.

A model without a copy answers `503 model_not_ready`; when all copies are busy it is `503 model_busy`. Both say in `Retry-After` when to come back.
