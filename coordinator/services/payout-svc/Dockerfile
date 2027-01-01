# syntax=mirror.gcr.io/docker/dockerfile:1.7

# ---- builder ----------------------------------------------------------------
# A static Go binary, for amd64 and arm64. The layout of the repository is kept
# under /src, because go.mod replaces coordinator/shared with ../../shared.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

COPY coordinator/shared /src/coordinator/shared
COPY coordinator/services/payout-svc /src/coordinator/services/payout-svc

WORKDIR /src/coordinator/services/payout-svc
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' -o /out/payout-svc ./cmd/payout-svc

# ---- runtime ----------------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/payout-svc /usr/local/bin/payout-svc

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/payout-svc"]
