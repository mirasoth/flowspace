# flowspace-server image: multi-stage Go build.
# Build context is the server/ directory (the Go module root); the show-case
# web/ assets and repository-level docs live outside this context.
# Build stage runs on the host arch and cross-compiles with GOOS/GOARCH
# (CGO is disabled, so arm64 binaries need no QEMU emulation).
# Declare TARGET* only before the final go build so earlier layers stay shared.
# The base image MUST match the `go` directive in go.mod: with Go 1.25 +
# GOTOOLCHAIN=auto, every cold build downloaded the ~290MB go1.27.1 toolchain
# module into GOMODCACHE, which the GHA layer cache then re-imported on every
# run and mode=max re-exported at the end of every build.
FROM --platform=$BUILDPLATFORM golang:1.27.1-alpine3.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY=https://proxy.golang.org,direct
# `local` turns any future version drift into a loud build failure instead of
# silently reintroducing that toolchain download. Override GOPROXY for CN.
ENV GOTOOLCHAIN=local
RUN GOPROXY=${GOPROXY} go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
# Version stamp (mirrors the gateway image contract): the reusable docker
# workflow always passes BUILD_VERSION; it lands in /healthz output.
ARG BUILD_VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -ldflags "-X github.com/mirasoth/flowspace/internal/version.Version=${BUILD_VERSION}" \
    -o /out/flowspace-server ./cmd/flowspace-server

# Runtime stage is FROM + COPY only: no target-arch RUN, so a linux/arm64
# build needs no QEMU either. The numeric UID matches the chart's
# podSecurityContext (runAsUser / fsGroup = 1000) without creating an account.
FROM registry.cn-hangzhou.aliyuncs.com/lacogito/alpine:3.21
COPY --from=build /out/flowspace-server /flowspace-server
EXPOSE 8620
USER 1000:1000
ENTRYPOINT ["/flowspace-server"]
