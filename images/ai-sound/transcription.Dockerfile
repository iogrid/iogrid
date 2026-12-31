# syntax=mirror.gcr.io/docker/dockerfile:1.7
# Speech to text: whisper.cpp with whisper-large-v3-turbo in it, and ai-sound in front of it.
# It needs no internet and writes to /dev/shm only. How to build it: images/README.md.
FROM mirror.gcr.io/library/golang:1.26-bookworm AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ai-sound .

# v1.9.6 with ffmpeg, for cards of NVIDIA with a driver for CUDA 13 or newer.
FROM ghcr.io/ggml-org/whisper.cpp:main-cuda-96ec4d9823e9d0211944172da35f9f29134af990@sha256:7968d26c7eda38160b9e526d3b270bb4b7fb41a5dc841796e83fa6087d9e4159
ADD --checksum=sha256:1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69 --chmod=444 \
  https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/ggml-large-v3-turbo.bin /model.bin
COPY --from=build /ai-sound /ai-sound
USER 10001
EXPOSE 8080
ENTRYPOINT ["/ai-sound", "transcribe", "-at-once", "2", "--", \
  "/app/build/bin/whisper-server", "--model", "/model.bin", "--host", "127.0.0.1", "--port", "{port}"]
CMD []
