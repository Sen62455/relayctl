# syntax=docker/dockerfile:1.7

FROM golang:1.25-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations

ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION} -X main.revision=${COMMIT} -X main.buildTime=${BUILD_DATE}" \
      -o /out/relayctl ./cmd/server

FROM alpine:3.21

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

RUN apk add --no-cache ca-certificates postgresql17-client tzdata \
    && addgroup -S -g 10001 relayctl \
    && adduser -S -D -H -u 10001 -G relayctl relayctl \
    && install -d -o relayctl -g relayctl /var/lib/relayctl/backups

COPY --from=build /out/relayctl /usr/local/bin/relayctl

LABEL org.opencontainers.image.title="RelayCtl" \
      org.opencontainers.image.description="Unified control plane for NewAPI, CLIProxyAPI, CPAMP, and Sub2API" \
      org.opencontainers.image.source="https://github.com/Sen62455/relayctl" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.created="${BUILD_DATE}"

USER 10001:10001
WORKDIR /var/lib/relayctl
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/relayctl"]
