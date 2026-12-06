# ---------------------------------------------------------------------------
# Stage 1 — build the frontend. Vite writes straight into internal/webui/dist
# (see web/vite.config.ts), which is what the Go binary embeds.
# ---------------------------------------------------------------------------
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# ---------------------------------------------------------------------------
# Stage 2 — compile the single static binary. CGO is off: modernc.org/sqlite
# is pure Go, so the result runs on any Linux base without a C toolchain.
# GOPROXY is a build arg so users behind the GFW can pass e.g.
#   --build-arg GOPROXY=https://goproxy.cn,direct
# ---------------------------------------------------------------------------
FROM golang:1.27-alpine AS build
WORKDIR /src
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY tools/ ./tools/
COPY --from=web /src/internal/webui/dist ./internal/webui/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w -X magnetbox/internal/config.Version=${VERSION}" \
    -o /out/magnetbox ./cmd/magnetbox

# ---------------------------------------------------------------------------
# Stage 3 — minimal runtime. ffmpeg/ffprobe are required for media probing
# and HLS remuxing; ca-certificates for outbound HTTPS trackers.
# ---------------------------------------------------------------------------
FROM alpine:3.21
RUN apk add --no-cache ffmpeg ca-certificates tzdata \
    && addgroup -S magnetbox && adduser -S -G magnetbox magnetbox

COPY --from=build /out/magnetbox /usr/local/bin/magnetbox

ENV MB_HOST=0.0.0.0 \
    MB_PORT=8090 \
    MB_DATA_DIR=/data \
    MB_DOWNLOAD_DIR=/downloads \
    MB_CACHE_DIR=/cache \
    MB_TORRENT_PORT=51413

RUN mkdir -p /data /downloads /cache && chown -R magnetbox:magnetbox /data /downloads /cache
VOLUME ["/data", "/downloads", "/cache"]
USER magnetbox

# HTTP UI/API + BitTorrent (TCP and UDP use the same port).
EXPOSE 8090/tcp 51413/tcp 51413/udp

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8090/api/ready || exit 1

ENTRYPOINT ["/usr/local/bin/magnetbox"]
