# syntax=mirror.gcr.io/docker/dockerfile:1.7

# ---- builder ----------------------------------------------------------------
# Multi-stage build: compile a static Go binary, then drop it into a
# distroless base. Build is cross-arch (amd64 / arm64) driven by the
# $TARGETARCH and $TARGETOS BuildKit args.
#
# The container preserves the repo layout under /src so the per-service
# go.mod 'replace github.com/iogrid/iogrid/coordinator/shared => ../../shared'
# and 'replace ...coordinator/internal/pb => ../../internal/pb' resolve
# against the in-tree shared + pb modules.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

# Copy the shared + pb modules first so layer caching survives
# service-only edits.
COPY coordinator/shared /src/coordinator/shared
COPY coordinator/internal/pb /src/coordinator/internal/pb
COPY coordinator/services/gateway-bff /src/coordinator/services/gateway-bff

WORKDIR /src/coordinator/services/gateway-bff
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' \
        -o /out/gateway-bff ./cmd/gateway-bff

# ---- runtime ----------------------------------------------------------------
# distroless/static-debian12:nonroot — no shell, no package manager, runs as
# uid 65532. Smallest practical attack surface for a static Go binary.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/gateway-bff /usr/local/bin/gateway-bff

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/gateway-bff"]
