# The images of ioGrid's own programs for AI

Each has one model in it, answers in the form of OpenAI's API on port 8080, says at `GET /health` when it is ready, needs no internet, and keeps and prints nothing of what it is asked. [The table of the models](../docs/operator/ai-models.md) has their licences and prices.

| Folder | What it is |
|---|---|
| `ai-chat/` | llama.cpp's server, one target of the Dockerfile for each model |
| `ai-mac/` | What a Mac runs itself, without a virtual machine: how its programs are built and tried |
| `ai-sound/` | A small program in Go that turns the calls of OpenAI's API into those of whisper.cpp and of Piper, and the Dockerfiles of both images |

## Building them

They are for `linux/amd64`. The three for answers have 15 to 22 GB, that for transcripts 4 GB and that for speech 1 GB; each needs about twice as much room to build.

```bash
docker build --target gpt-oss-20b -t REGISTRY/ai-gpt-oss-20b images/ai-chat     # also: qwen3.8-27b, gemma-4-12b
docker build -f images/ai-sound/transcription.Dockerfile -t REGISTRY/ai-transcription images/ai-sound
docker build -f images/ai-sound/speech.Dockerfile -t REGISTRY/ai-speech images/ai-sound
docker build -f images/ai-sound/transcription-processor.Dockerfile -t REGISTRY/ai-transcription-processor images   # no card
```

`ai-mac/build.sh` builds the same programs for the graphics chip of a Mac, in one archive that iogridd starts natively ([ADR 0019](../docs/adr/0019-ai-on-a-macs-own-chip.md)). `ai-mac/try.sh` builds it, puts its checksums into `daemon/crates/workload-ai/src/list.rs`, and tries everything with real models. Both run on a Mac with Xcode and Homebrew, in the folder of the repository, for example in an order: `iogrid build --platform ios --command "bash images/ai-mac/try.sh" --result "out/*"`.

The tests of `ai-sound` need nothing: `cd images/ai-sound && go test -race ./...`

## The order

| Image | The fields of its order, besides `image` |
|---|---|
| each of `ai-chat` | `"stays": true, "checked": true, "cpus": 4, "memory_mib": 8192, "port": 8080, "ready": "/health"`, and `card_memory_mib` from the table of the models: 16000, 24000 or 12000 |
| `ai-transcription` | the same with `"card_memory_mib": 6000` |
| `ai-speech` | `"stays": true, "checked": true, "cpus": 2, "memory_mib": 4096, "port": 8080, "ready": "/health"` |

`copies` is how many calls the model can take: `AtOnce` of `coordinator/services/build-gateway/internal/ai/models.go` for each copy. Whoever changes that number changes `--parallel` or `-at-once` in the Dockerfile as well.
