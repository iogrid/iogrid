# syntax=mirror.gcr.io/docker/dockerfile:1.7

# ---- builder ----------------------------------------------------------------
# A static Go binary, for amd64 and arm64.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

COPY coordinator/services/image-roller /src/coordinator/services/image-roller

WORKDIR /src/coordinator/services/image-roller
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' -o /out/image-roller ./cmd/image-roller

# ---- runtime ----------------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/image-roller /usr/local/bin/image-roller

USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/image-roller"]
