# syntax=mirror.gcr.io/docker/dockerfile:1.7
# Text to speech: Piper with two voices in it, and ai-sound in front of it. It needs no graphics card and no
# internet, and writes to /dev/shm only. How to build it: images/README.md.
FROM mirror.gcr.io/library/golang:1.26-bookworm AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ai-sound .

FROM mirror.gcr.io/library/debian:bookworm-slim AS piper
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg && rm -rf /var/lib/apt/lists/*
ADD --checksum=sha256:a50cb45f355b7af1f6d758c1b360717877ba0a398cc8cbe6d2a7a3a26e225992 \
  https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_x86_64.tar.gz /piper.tar.gz
RUN tar -xzf /piper.tar.gz -C /opt && rm /piper.tar.gz

FROM piper
# Both voices are public domain, and were trained from scratch on recordings that are.
ADD --checksum=sha256:5d4f08ba6a2a48c44592eed3ce56bf85e9de3dd4e20df90541ae68a8310c029a --chmod=444 \
  https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6/en/en_US/ljspeech/high/en_US-ljspeech-high.onnx /voices/ljspeech.onnx
ADD --checksum=sha256:7e1f4634af596d83cca997fb7a931ba80b70f8a316a2655ee69c55365e0ace14 --chmod=444 \
  https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6/en/en_US/ljspeech/high/en_US-ljspeech-high.onnx.json /voices/ljspeech.onnx.json
ADD --checksum=sha256:b9739443232a80a59c7d18810dd856899bf16a7964725f5ab81ea49b1351cb71 --chmod=444 \
  https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6/en/en_US/norman/medium/en_US-norman-medium.onnx /voices/norman.onnx
ADD --checksum=sha256:6c2db7f558a4a8deb9fe822583c1c5105f6c4e834dd0f9de8ad17a888ee9fe1d --chmod=444 \
  https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6/en/en_US/norman/medium/en_US-norman-medium.onnx.json /voices/norman.onnx.json
COPY --from=build /ai-sound /ai-sound
USER 10001
EXPOSE 8080
ENTRYPOINT ["/ai-sound", "speak", "-at-once", "2", "-voice", "ljspeech=/voices/ljspeech.onnx", "-voice", "norman=/voices/norman.onnx", \
  "--", "/opt/piper/piper"]
CMD []
