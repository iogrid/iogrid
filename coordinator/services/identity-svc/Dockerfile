# syntax=mirror.gcr.io/docker/dockerfile:1.7

# ---- builder ----------------------------------------------------------------
# Multi-stage build: compile a static Go binary, then drop it into a
# distroless base. Build is cross-arch (amd64 / arm64) driven by the
# $TARGETARCH and $TARGETOS BuildKit args.
#
# The container preserves the repo layout under /src so the per-service
# go.mod 'replace github.com/iogrid/iogrid/coordinator/shared => ../../shared'
# (and ../../internal/pb for the generated Connect-RPC stubs) resolves
# against the in-tree modules.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

# Copy the shared + generated-pb modules first so layer caching survives
# service-only edits. identity-svc's go.mod has relative `replace`
# directives pointing at ../../shared and ../../internal/pb for the
# WorkspaceService Connect-RPC stubs (#146).
COPY coordinator/shared /src/coordinator/shared
COPY coordinator/internal /src/coordinator/internal
COPY coordinator/services/identity-svc /src/coordinator/services/identity-svc

WORKDIR /src/coordinator/services/identity-svc
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' \
        -o /out/identity-svc ./cmd/identity-svc

# ---- runtime ----------------------------------------------------------------
# distroless/static-debian12:nonroot — no shell, no package manager, runs as
# uid 65532. Smallest practical attack surface for a static Go binary.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/identity-svc /usr/local/bin/identity-svc

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/identity-svc"]
