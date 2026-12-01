# syntax=docker/dockerfile:1
# SPDX-License-Identifier: Apache-2.0
#
# Two ways to build the coordinator image:
#   - from source (default, used by deploy/docker-compose.yml):
#       docker build -f server/Dockerfile .
#   - from binaries GoReleaser already built (.goreleaser.yaml, --target=release).
#     GoReleaser puts each binary at $TARGETPLATFORM/zentri-server in the context.
#
# The image runs `zentri-server serve` unless given other arguments, for
# example `migrate up` or `audit verify`.
#
# distroless has no shell, so a HEALTHCHECK cannot run inside the image.
# Probe /readyz from outside, for example from a load balancer or with curl.
# deploy/docker-compose.yml has no health check on the server.

ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot

FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X zentri.dev/zentri/pkg/version.Version=${VERSION} -X zentri.dev/zentri/pkg/version.Commit=${COMMIT} -X zentri.dev/zentri/pkg/version.Date=${DATE}" \
      -o /out/zentri-server ./server/cmd/zentri-server

FROM ${RUNTIME_IMAGE} AS release
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/zentri-server /zentri-server
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/zentri-server"]
CMD ["serve"]

FROM ${RUNTIME_IMAGE}
COPY --from=build /out/zentri-server /zentri-server
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/zentri-server"]
CMD ["serve"]
