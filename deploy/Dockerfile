# syntax=docker/dockerfile:1

FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi
COPY web/ ./
RUN npm run build

FROM golang:1.24-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
ARG BUILD_COMMIT=dev
ARG BUILD_TIME=""
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.buildCommit=${BUILD_COMMIT} -X main.buildTime=${BUILD_TIME}" -o /out/assetroom ./cmd/assetroom

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 assetroom \
 && adduser -S -D -H -u 10001 -G assetroom assetroom \
 && mkdir -p /data /etc/assetroom /backups \
 && chown -R assetroom:assetroom /data /etc/assetroom /backups

COPY --from=go-builder /out/assetroom /usr/local/bin/assetroom

USER assetroom
WORKDIR /data
EXPOSE 8090

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8090/api/v1/health >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/assetroom"]
CMD ["server", "--config", "/etc/assetroom/config.yaml"]
