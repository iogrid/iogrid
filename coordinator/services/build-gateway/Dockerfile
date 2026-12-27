# syntax=docker/dockerfile:1.7

# ---- builder ----------------------------------------------------------------
# Multi-stage build: compile a static Go binary, then drop it into a
# distroless base. Build is cross-arch (amd64 / arm64) driven by the
# $TARGETARCH and $TARGETOS BuildKit args.
#
# The container preserves the repo layout under /src so the per-service
# go.mod 'replace github.com/iogrid/iogrid/coordinator/shared => ../../shared'
# resolves against the in-tree shared module.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

# Copy the shared module first so layer caching survives service-only edits.
COPY coordinator/shared /src/coordinator/shared
# build-gateway now dispatches to workloads-svc via the generated protobuf
# client (internal/workloadclient → coordinator/internal/pb), whose go.mod
# replace directive points at ../../internal/pb — so that tree must be in
# the build context, exactly as workloads-svc's Dockerfile does it.
COPY coordinator/internal /src/coordinator/internal
# program-gateway introduces the two ends of a direct way, and is one itself (docs/adr/0016).
COPY coordinator/direct /src/coordinator/direct
COPY coordinator/services/build-gateway /src/coordinator/services/build-gateway

WORKDIR /src/coordinator/services/build-gateway
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' -o /out/ ./cmd/build-gateway ./cmd/program-gateway

# ---- the program for the machines of demos ------------------------------------
# It runs on a Mac and is the same for each platform of this image (demo-device/README.md).
# Built here, so that build-gateway and what it sends to a Mac always fit together.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS demo-kit

COPY demo-device /src/demo-device
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    mkdir -p /out && bash /src/demo-device/kit.sh /out/demo-kit.tar.gz

# The same for a phone with Android, in a Linux machine. It has a small app of our own, which
# is made here with a JDK and Google's kit; nothing of that kit gets into the file or into this
# image. That kit's programs are for Intel, so this stage is too, wherever the image is built.
FROM --platform=linux/amd64 golang:1.26-bookworm AS demo-kit-android

RUN apt-get update && \
    apt-get install -y --no-install-recommends openjdk-17-jdk-headless && \
    rm -rf /var/lib/apt/lists/*
COPY demo-device /src/demo-device
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    mkdir -p /out && bash /src/demo-device/kit-android.sh /out/demo-kit-android.tar.gz

# ---- runtime ----------------------------------------------------------------
# distroless/static-debian12:nonroot — no shell, no package manager, runs as
# uid 65532. Smallest practical attack surface for a static Go binary.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/build-gateway /usr/local/bin/build-gateway
# A program of its own, in a Deployment of its own that names it as its command (docs/adr/0015).
COPY --from=builder /out/program-gateway /usr/local/bin/program-gateway
COPY --from=demo-kit /out/demo-kit.tar.gz /usr/local/share/iogrid/demo-kit.tar.gz
COPY --from=demo-kit-android /out/demo-kit-android.tar.gz /usr/local/share/iogrid/demo-kit-android.tar.gz
ENV BUILD_GATEWAY_DEMO_KIT=/usr/local/share/iogrid/demo-kit.tar.gz \
    BUILD_GATEWAY_DEMO_KIT_ANDROID=/usr/local/share/iogrid/demo-kit-android.tar.gz

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/build-gateway"]
