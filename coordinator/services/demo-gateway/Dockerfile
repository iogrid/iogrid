# syntax=mirror.gcr.io/docker/dockerfile:1.7

# ---- builder ----------------------------------------------------------------
# A static Go binary, for amd64 and arm64. The layout of the repository is kept
# under /src, because go.mod replaces coordinator/shared with ../../shared.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

COPY coordinator/shared /src/coordinator/shared
COPY coordinator/services/demo-gateway /src/coordinator/services/demo-gateway

WORKDIR /src/coordinator/services/demo-gateway
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' \
        -o /out/demo-gateway ./cmd/demo-gateway

# ---- runtime ----------------------------------------------------------------
# No shell, no package manager, uid 65532.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/demo-gateway /usr/local/bin/demo-gateway

USER nonroot:nonroot
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/demo-gateway"]
