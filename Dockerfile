# syntax=docker/dockerfile:1

# ---- build ----
# Runs on the build host's platform and cross-compiles for the target
# (TARGETOS/TARGETARCH are set by BuildKit), so multi-arch builds need no
# emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -ldflags "-s -w -X lightbot/internal/config.Version=${VERSION}" -o /out/lightbot ./cmd/lightbot \
 && mkdir -p /out/data

# ---- runtime ----
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/lightbot /usr/local/bin/lightbot
# /data must exist and be owned by the nonroot user (uid/gid 65532) so a
# fresh named volume inherits writable ownership.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DATA_DIR=/data
VOLUME /data
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/lightbot"]
