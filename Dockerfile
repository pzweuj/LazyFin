# syntax=docker/dockerfile:1

# Stage 1: Build TypeScript / Vite frontend
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# Stage 2: Build static pure-Go binary with embedded frontend
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH
ARG APP_VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/web/dist/ ./cmd/lazyfin/webdist/
RUN mkdir -p /data && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -X lazyfin/internal/httpapi.AppVersion=${APP_VERSION}" -o /out/lazyfin ./cmd/lazyfin

# Stage 3: Minimal non-root runtime with CA certificates
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /
COPY --from=go-builder /out/lazyfin /lazyfin
COPY --from=go-builder --chown=65532:65532 /data /data

ENV LAZYFIN_ADDR=:8787
ENV LAZYFIN_DATA_DIR=/data

EXPOSE 8787
VOLUME ["/data"]

HEALTHCHECK --interval=10s --timeout=3s --start-period=2s --retries=3 \
  CMD ["/lazyfin", "--healthcheck"]

USER 65532:65532
ENTRYPOINT ["/lazyfin"]
