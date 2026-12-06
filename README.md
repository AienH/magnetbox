# MagnetBox

A self-hosted downloader for **magnet links / BT torrents / plain HTTP direct links**, with **instant streaming playback** — start watching before the file finishes downloading. A single Go binary with the React UI embedded, or a separated frontend/backend setup for NAS / Docker / home LAN. Designed for clear layering and easy second-time modification.

> Current version: `0.1.x` · Go 1.27 · React 19 + Vite · unit tests + 31 end-to-end smoke checks all passing.
>
> 中文版：[README.zh-CN.md](README.zh-CN.md)

---

## Features

- **Magnet / torrent downloads** — built on `anacrolix/torrent`; DHT, UPnP, custom trackers, seeding with ratio limits.
- **File selection** — pick individual files inside a torrent; add more while downloading.
- **HTTP multi-connection downloads** — direct links are split into ranges (default 8 connections) with resume support and custom headers (Cookie/Referer).
- **Instant preview** — `ffprobe` detects the codec, then picks the best playback path:
  - `direct` — MP4/WebM and other browser-native formats stream straight from the unfinished file via HTTP Range;
  - `hls` — MKV/AVI/TS containers are remuxed to fMP4/HLS in real time with `ffmpeg -c copy`; audio is transcoded to AAC only when the browser can't decode it;
  - `unsupported` — when re-encoding would be required, playback is refused unless `MB_ALLOW_TRANSCODE=true` (to avoid melting the CPU).
- **Watch-while-downloading** — HLS sessions read the torrent's `File.NewReader()` directly, so playback is never blocked by download progress.
- **Live progress** — WebSocket pushes task snapshots and up/down speeds; the frontend never polls.
- **Speed limits & queue** — global and per-task up/down limits, pause/resume, retry on failure.
- **Auth & security** — cookie sessions (HttpOnly) + CSRF protection, login rate limiting, safe response headers, loopback-only ffmpeg endpoint, path-traversal checks.
- **Library management** — create folders, move resources, delete to a recycle bin (default 7 days, `MB_TRASH_TTL_DAYS`), restore, purge; a background job cleans expired items every minute.
- **Download history** — records completed tasks with their links; copy or re-download with one click.
- **File upload** — stream local media to the server via multipart (default 4 GiB per file, `MB_UPLOAD_MAX`).
- **Local playback** — generate `smb://` direct links, `potplayer://` protocol links, WebDAV addresses and `.strm` files for any resource; a read-only WebDAV service (Basic auth, `/webdav/`) lets PotPlayer / VLC play straight from the server.
- **PWA** — installable to the phone home screen; manifest + service worker + icons included.
- **Two deployment shapes** — one binary with everything embedded, or a separated frontend (nginx) + backend (API-only) stack. See below.

---

## Quick start

### Mode A — Single binary with embedded frontend (recommended for a first run)

```bash
cp .env.example .env
# required: set MB_PASSWORD in .env
docker compose up -d --build
```

Open `http://<host-ip>:8090` and log in with the credentials from `.env`.

- `/data` (database/keys), `/downloads` (files) and `/cache` (HLS temp segments) are bind-mounted to `./data`, `./downloads`, `./cache` by default; remap them with the `HOST_*_DIR` variables in `.env`.
- BT needs **both TCP and UDP** on port 51413 open (DHT/peers use UDP). Behind a router, enable `MB_UPNP=true` or forward the port manually.
- To skip login entirely (trusted LAN only): `MB_ALLOW_NO_AUTH=true`.

### Mode B — Separated frontend / backend (nginx + API-only backend)

Use this when you want nginx in front (TLS, reverse proxy, serving the UI as static files) — the shape used in production on a Docker Swarm node:

```
┌─ nginx (port 8090) ──────────────┐
│  static frontend  /frontend      │
│  /api /webdav /stream  → proxy   │
└──────────────┬───────────────────┘
               ▼
┌─ magnetbox (API only, internal 18090) ─┐
│  torrent engine · SQLite · HLS        │
└───────────────────────────────────────┘
```

1. **Build the backend binary** for the target platform:
   ```bash
   # frontend is embedded into the binary in this mode too:
   cd web && npm ci && npm run build && cd ..
   CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
     -ldflags "-s -w -X magnetbox/internal/config.Version=0.1.23" \
     -o magnetbox-linux-arm64 ./cmd/magnetbox
   ```
2. **Package it into a minimal image** (`Dockerfile.min` — standalone, never `FROM`s a previous release, so every version is independently deletable):
   ```bash
   docker build -f Dockerfile.min -t magnetbox:0.1.23 .
   ```
3. **Serve the frontend statically** — build the Vite app and copy `dist/` (`index.html`, `assets/`, icons) to the directory nginx mounts as `/frontend`, together with `frontend/config/nginx.conf`.
4. **Deploy the stack**:
   ```bash
   ./deploy.sh start     # docker stack deploy (swarm)
   ./deploy.sh status
   ./deploy.sh restart
   ```
   `swarm.docker-compose.yml` defines three services on an overlay network: `magnetbox` (API + BT), `nginx` (UI + proxy), and an optional `xray` SOCKS proxy for the torrent engine (`MB_TORRENT_SOCKS5`). `deploy.sh` pipes the compose file through `swarm_filter.py` to strip keys Swarm rejects.

> Only the Swarm flavor needs `deploy.sh`; plain `docker compose` users can stay with Mode A.

### Mode C — Local binary (development)

Prerequisites: Go 1.27+, Node 22+, `ffmpeg`/`ffprobe` on the host.

```bash
# 1) build the frontend (writes into internal/webui/dist)
cd web && npm ci && npm run build && cd ..

# 2) build the backend (frontend is embedded via go:embed)
go build -ldflags "-X magnetbox/internal/config.Version=0.1.0" -o magnetbox ./cmd/magnetbox

# 3) run
MB_PASSWORD='your-password' ./magnetbox
```

Listens on `0.0.0.0:8090` by default.

---

## Configuration

Everything is passed via `MB_`-prefixed environment variables, validated at startup — a bad config fails fast instead of crashing mid-download. The full list lives in [`.env.example`](.env.example); the common ones:

| Variable | Default | Description |
| --- | --- | --- |
| `MB_PASSWORD` | — (required) | login password; skippable when `MB_ALLOW_NO_AUTH=true` |
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | web UI / API port |
| `MB_DOWNLOAD_DIR` | `./downloads` | download root |
| `MB_DATA_DIR` | `./data` | SQLite DB, keys, torrent cache |
| `MB_CACHE_DIR` | `./cache` | HLS temp segments |
| `MB_TORRENT_PORT` | `51413` | BT listen port (TCP+UDP) |
| `MB_TRACKERS` | built-in public list | comma-separated; an **explicitly empty value disables all trackers** |
| `MB_DHT` / `MB_UPNP` | `true` / `true` | DHT and router auto port-mapping |
| `MB_DISABLE_IPV6` | `true` | torrent client uses IPv4 only. Most NAS boxes have a default IPv6 route that can't actually egress; leaving it on makes DHT fail entirely. Set `false` only with real IPv6 |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0` (unlimited) | accepts `0`, `10MiB/s`, `500KB/s`, `100Mbps` |
| `MB_SEED_RATIO` | `0` | stop seeding after reaching the ratio; `0` = seed forever |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP direct-link range concurrency (1–64) |
| `MB_ALLOW_TRANSCODE` | `false` | allow video re-encoding (CPU heavy, off by default) |
| `MB_STREAM_HEVC` | `true` | allow HEVC direct remux to the browser |
| `MB_HLS_TIME` | `4` | HLS segment duration (seconds) |
| `MB_READAHEAD` | `8388608` | playback read-ahead bytes |
| `MB_CACHE_MAX_GB` | `20` | HLS cache cap (GB) |
| `MB_TRASH_TTL_DAYS` | `7` | recycle-bin retention (1–3650), expired items auto-purged by a background job |
| `MB_UPLOAD_MAX` | `4GiB` | per-file upload cap (`500MiB` etc.) |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | empty | Samba server + credentials; enables `smb://` links in the player |
| `MB_SAMBA_SHARES` | empty | comma-separated share names, e.g. `media,backup` |
| `MB_SECRET` | auto-generated | cookie signing key; written to `MB_DATA_DIR/secret.key` when empty |
| `MB_TORRENT_SOCKS5` | empty | route the torrent engine through a SOCKS proxy (e.g. the bundled xray service) |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | log level and format (`json`/`text`) |
| `MB_LOG_FILE` | empty | optional: also write logs to this file (10 MiB rotation, 3 backups) |
| `MB_BT_LOG_LEVEL` | `warn` | torrent engine's own log level |
| `MB_EXIT_AFTER` | `0` | graceful timed shutdown (tests/one-shot tasks; `0` disables) |

---

## Usage

1. **Add a task** — hit "New task" on the home page and paste a `magnet:` link, a `.torrent` direct link, a plain `http(s)` URL, or upload a local `.torrent` file. BT tasks allow per-file selection once metadata arrives.
2. **Stream it** — press "Play" on a file in the task list; the browser picks direct or HLS based on the probe result. The player panel shows whether transcoding is active and why.
3. **Throttle** — per-task up/down limits in the task row; global limits, DHT/UPnP toggles and runtime info under "System".
4. **Seed** — completed tasks keep seeding by default; set a ratio cap in the task details to stop automatically.
5. **Manage the library** — create folders, move resources, delete to the recycle bin; restore or purge from the recycle bin; copy or re-download from history.
6. **Local playback** — on a resource card, copy `smb://` / `potplayer://` links or download a `.strm` file; the player can also hit `/webdav/` directly with the same credentials as the web UI.
7. **Upload** — drag local media onto the server in the upload page, into an existing or new folder.
8. **Install on your phone** — open the site in a browser → menu → "Add to home screen"; it runs as a fullscreen PWA.

---

## API

All `/api/*` (except login and health probes) require the login cookie. JSON errors are uniform: `{"error": {...}}`.

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/health` `/api/ready` | liveness / readiness probes |
| `POST` | `/api/auth/login` `DELETE /api/auth/logout` | login / logout |
| `GET` | `/api/auth/me` | current user |
| `GET` | `/api/ws` | WebSocket live progress |
| `GET` `POST` | `/api/tasks` | list / create tasks |
| `GET` `DELETE` | `/api/tasks/{id}?files=true` | task detail / delete (`files=true` removes files too) |
| `POST` | `/api/tasks/{id}/pause` `/resume` | pause / resume |
| `PUT` | `/api/tasks/{id}/files` `/ratio` | file selection / ratio cap |
| `GET` | `/api/tasks/{id}/files/{idx}/media` `/raw` | media info / raw byte range stream |
| `POST` | `/api/tasks/{id}/files/{idx}/hls` | start an HLS playback session |
| `POST` `DELETE` | `/api/stream/{sid}/ping` `/api/stream/{sid}` | keep-alive / close session |
| `GET` | `/api/stream/{sid}/{name}` | HLS playlist / segments |
| `GET` `PUT` | `/api/system/info` `/api/system/limits` | system info / global limits |
| `GET` | `/api/library` | completed resources |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | recycle bin list / delete / purge |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | restore / empty |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | history list / delete record / clear |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | folder list / create / move |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | playback links / `.strm` / Samba info |
| `POST` | `/api/upload` | multipart file upload |
| `GET` `PROPFIND` | `/webdav/` | read-only WebDAV (Basic auth) |

`/internal/stream/{id}/{idx}/raw` is loopback-only for local `ffmpeg`/`ffprobe`, token-checked and rejects non-loopback sources.

---

## Architecture

```
cmd/magnetbox          startup, graceful shutdown
internal/config        env config + validation
internal/apperr        typed errors → HTTP status mapping
internal/store          SQLite persistence (modernc.org/sqlite, pure Go, no CGO)
  ├─ tasks              tasks / files / selection state
  └─ auth               sessions
internal/engine        download engine
  ├─ manager           task lifecycle, resume, limits, WebSocket broadcast
  ├─ bt                BitTorrent (anacrolix/torrent), metadata, file selection
  ├─ httpdl            HTTP multi-range downloads
  ├─ uri               magnet / direct link / .torrent detection
  └─ streamable        unified Range-readable file abstraction
internal/stream        playback decisions + HLS
  ├─ probe             ffprobe detection
  ├─ decision          browser compatibility → direct/hls/unsupported
  ├─ service           HLS sessions, keep-alive, TTL cleanup
  └─ raw               HTTP Range direct serve
internal/api           chi routing, auth, rate limiting, error responses, WebSocket
internal/webui         go:embed frontend
web/                   React + TypeScript + Vite frontend source
tools/mktorrent        test torrent generator
tools/genicons         PWA icon generator
```

**Playback chain**: browser → `POST .../hls` → `ffprobe` probes the codec → when needed, `ffmpeg` remuxes from `File.NewReader()` (reads the unfinished file) to fMP4/HLS → the browser pulls the stream with `hls.js`. In `direct` mode the browser's `<video>` reads the unfinished file straight through Range requests.

**Deployment files** (Mode B):

```
Dockerfile.min                 minimal runtime image for a prebuilt binary
swarm.docker-compose.yml       Swarm stack: magnetbox + nginx + xray
swarm_filter.py                strips compose keys Swarm rejects
deploy.sh                      stack start/stop/restart helper
frontend/config/nginx.conf      nginx site config (static UI + API proxy)
```

---

## Development

- **Frontend**: edit under `web/src/`, run `cd web && npm run dev` — Vite proxies `/api` and WebSocket to a local backend on `:8090`; when done, `npm run build` regenerates the embedded assets and rebuild the Go binary.
- **New download protocol**: implement the `streamable` abstraction in `internal/engine` (Range-readable + progress), add a branch in `uri.go`, wire the lifecycle in `manager.go`.
- **Playback policy**: `internal/stream/decision.go` centralizes browser-compatibility checks; add codec support by editing the map there.
- **Storage**: `internal/store` is the only layer touching SQLite; swapping the database doesn't affect upper layers.

### Verification

```bash
go test ./...                      # unit tests
bash .run/rebuild.sh               # build + vet + tests + smoke binary
bash .run/smoke.sh                 # 31 end-to-end smoke checks (needs local ffmpeg)
```

Smoke coverage: HTTP multi-connection download with byte verification, BT file selection and pause/resume, throttling, WebSocket, Range direct serve, end-to-end HLS, auth / path traversal / security headers, graceful shutdown.

---

## Known limitations

- Video re-encoding is off by default; exotic codecs (VP8/WMV/RMVB video tracks) need `MB_ALLOW_TRANSCODE=true` and will burn CPU.
- HLS is real-time remuxing; first play has ~0.2–1s of probe + segment latency.
- Single-instance design: the database and task state live locally; multi-node sharing is not supported yet.
