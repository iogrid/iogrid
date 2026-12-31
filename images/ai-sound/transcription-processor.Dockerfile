# syntax=mirror.gcr.io/docker/dockerfile:1.7
# Speech to text without a graphics card: transcribe.cpp with cohere-transcribe-2.0 in it, and ai-sound in front.
# The same model, sources and calls as on a Mac (images/ai-mac/build.sh); keep the two commits the same.
# It needs no internet and writes to /dev/shm only: 100 MB there are enough. It answers one call at a time, so
# more calls at once are more copies. Memory: 3 GB. The processor must have AVX2, as each for servers since 2013.
#   docker build -f images/ai-sound/transcription-processor.Dockerfile -t REGISTRY/ai-transcription-processor images
FROM mirror.gcr.io/library/golang:1.26-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends cmake g++
WORKDIR /src
RUN git init -q transcribe.cpp && cd transcribe.cpp && \
  git fetch -q https://github.com/handy-computer/transcribe.cpp fcdf11ce393741db1bf7a84c9d3b6d74c6684866 && \
  git -c advice.detachedHead=false checkout -q FETCH_HEAD && \
  cmake -S . -B /b -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF -DGGML_OPENMP=OFF \
    -DTRANSCRIBE_BUILD_TESTS=OFF -DTRANSCRIBE_BUILD_EXAMPLES=OFF -DTRANSCRIBE_INSTALL=OFF && \
  cmake --build /b -j "$(nproc)"
COPY ai-sound /src/ai-sound
COPY ai-mac/transcribe-server /src/transcribe-server
RUN cd /src/ai-sound && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ai-sound .
RUN cd /src/transcribe-server && \
  CGO_CFLAGS="-O2 -I/src/transcribe.cpp/include" \
  CGO_LDFLAGS="-Wl,--start-group $(find /b -name '*.a' | sort | tr '\n' ' ') -Wl,--end-group -lstdc++ -lm" \
  go build -tags transcribe -trimpath -ldflags="-s -w" -o /transcribe-server .

FROM mirror.gcr.io/library/debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg libstdc++6 && rm -rf /var/lib/apt/lists/*
ADD --checksum=sha256:5541edf296d1c2eac72aa299d653ad750dc1161c8986e1a3df560c3f1507d9ca --chmod=444 \
  https://huggingface.co/handy-computer/cohere-transcribe-2.0-gguf/resolve/c5ee570b152bafdede71a08da15a10526d889209/cohere-transcribe-2.0-Q8_0.gguf /model.gguf
COPY --from=build /ai-sound /transcribe-server /
COPY --from=build /src/transcribe.cpp/LICENSE /licences/transcribe.cpp.txt
COPY --from=build /src/transcribe.cpp/THIRD-PARTY-LICENSES.md /licences/transcribe.cpp-contains.txt
COPY ai-mac/licences.txt /licences/all.txt
COPY ai-mac/sample.wav /sample.wav
USER 10001
EXPOSE 8080
ENTRYPOINT ["/ai-sound", "transcribe", "-longest", "15m", "-at-once", "1", "-warm", "/sample.wav", "--", \
  "/transcribe-server", "--model", "/model.gguf", "--host", "{socket}", "--processor"]
# As many as the container may use: without it the library takes what the whole machine has.
CMD ["--threads", "8"]
