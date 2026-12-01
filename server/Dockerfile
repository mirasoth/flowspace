# flowspace-server image: multi-stage Go build.
# Build context is the server/ directory (the Go module root); the show-case
# web/ assets and repository-level docs live outside this context.
# Build stage runs on the host arch and cross-compiles with GOOS/GOARCH
# (CGO is disabled, so arm64 binaries need no QEMU emulation).
# Declare TARGET* only before the final go build so earlier layers stay shared.
FROM --platform=$BUILDPLATFORM registry.cn-hangzhou.aliyuncs.com/lacogito/golang:1.25-alpine3.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY=https://goproxy.cn,direct
# go.mod requires >= 1.27.1; GOTOOLCHAIN=auto lets Go 1.25 download the
# matching toolchain automatically (needs git for toolchain bootstrap).
RUN apk add --no-cache git
ENV GOTOOLCHAIN=auto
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

# Runtime stage is COPY-only per-arch — no RUN, so no emulation needed either.
FROM registry.cn-hangzhou.aliyuncs.com/lacogito/alpine:3.21
RUN addgroup -S nonroot && adduser -S nonroot -G nonroot
COPY --from=build /out/flowspace-server /flowspace-server
EXPOSE 8620
USER nonroot
ENTRYPOINT ["/flowspace-server"]
