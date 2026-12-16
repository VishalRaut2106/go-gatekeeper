# syntax=docker/dockerfile:1.7

# Stage 1: Native cross-compilation builder (no QEMU overhead on multi-arch)
FROM --platform=$BUILDPLATFORM golang:1.22-alpine AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=2.2.0

WORKDIR /src

# Download dependencies first for cache efficiency
COPY go.mod go.sum ./
RUN go mod download

# Copy Go server sources and static web terminal UI
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/ ./web/

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
    -ldflags="-s -w -X go-gatekeeper/internal/config.DefaultVersion=${VERSION}" \
    -o /out/gatekeeper-server ./cmd/server

# Stage 2: Minimal distroless non-root runtime (<25 MB, zero shell/package manager)
FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="gatekeeper-relay" \
      org.opencontainers.image.description="End-to-End Encrypted Go WebSocket Terminal Relay Server" \
      org.opencontainers.image.source="https://github.com/VishalRaut2106/go-gatekeeper" \
      org.opencontainers.image.licenses="MIT"

WORKDIR /app

COPY --from=builder /out/gatekeeper-server /app/gatekeeper-server
COPY --from=builder /src/web /app/web

USER 65532:65532

ENV PORT=8080 \
    LOG_FORMAT=json

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD ["/app/gatekeeper-server", "-healthcheck"]

ENTRYPOINT ["/app/gatekeeper-server"]
