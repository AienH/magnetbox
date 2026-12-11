# MagnetBox

A self-hosted downloader for magnet links, BT torrents and plain HTTP direct links in a single queue, with instant streaming playback: start watching a file before it finishes downloading. One Go binary with the React UI embedded. Docker Compose deployment: single container or separated frontend/backend.

[中文](README.zh-CN.md) · Version `0.1.25` · Go 1.27 · React 19 + Vite

An interactive system diagram is available at [docs/system.html](docs/system.html). Open it in a browser for the full component and data-flow view.

## Contents

- [Features](#features)
- [Deployment](#deployment)
- [Data directories](#data-directories)
- [Everyday commands](#everyday-commands)
- [Configuration](#configuration)
- [Usage](#usage)
- [API](#api)
- [Architecture](#architecture)
- [Development](#development)
- [Troubleshooting](#troubleshooting)
- [Known limitations](#known-limitations)

## Features

- **Three input types, one queue**: `magnet:` links, `.torrent` files or direct links, and HTTP(S) direct links, all with the same controls.
- **Watch while downloading**: `ffprobe` detects the codec and picks the playback path. MP4/WebM and other browser-native formats stream directly over HTTP Range; MKV/AVI/TS and other containers are remuxed to HLS in real time with `ffmpeg -c copy`. Playback reads the unfinished file, so it is never blocked by download progress.
- **File selection**: pick individual files inside a torrent, and add more while downloading.
- **HTTP multi-connection downloads**: direct links split into ranges (default 8 connections), resumable, with custom headers (Cookie/Referer).
- **Live progress**: WebSocket pushes task snapshots and up/down speeds; the frontend never polls.
- **Speed limits and queue**: global and per-task up/down limits, pause/resume, retry on failure.
- **Auth and security**: cookie sessions (HttpOnly) plus CSRF, login rate limiting, safe response headers, loopback-only ffmpeg endpoint, path-traversal checks. Login credentials can be changed at runtime from System Settings.
- **Library management**: folders, move, recycle bin (default 7 days, auto-purged), download history, one-click re-download.
- **File upload**: chunked, resumable streaming of local media, with no per-file cap by default.
- **Local playback**: `smb://` and `potplayer://` links on desktop, MX Player / MX Player Pro / Android system-player intents on phones, `.strm` files, and a read-only WebDAV service (`/webdav/`, Basic auth) for PotPlayer and VLC.
- **Optional outbound proxy**: HTTP(S) downloads, HTTP trackers and search connect directly by default. Turn on one HTTP/HTTPS/SOCKS5 proxy in System Settings to route them; no xray dependency and no `HTTP_PROXY` environment coupling.
- **System Settings**: login account/password, proxy switch and address, and the original runtime information live on one page.
- **PWA**: installable to the phone home screen.

## Deployment

Pre-built images are available on Docker Hub: `ienah/magnetbox`, `ienah/magnetbox-frontend`. Two deployment methods:

| | Method A: single container | Method B: separated |
|---|---|---|
| Containers | 1 (app plus embedded UI) | 2 (nginx serves the UI, app is API-only) |
| Choose it when | first run, shortest path | you want a reverse proxy or nginx features |

### Requirements

- Docker with the Compose plugin (`docker compose` v2). Nothing else to install: `ffmpeg`, `ffprobe` and the frontend are all built into the image.
- Ports to open: `8090`/TCP (web UI and API); `51413`/TCP and UDP (BitTorrent peers and DHT, both are needed).

### Method A: single container (recommended)

**1. Get the code**

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox
```

**2. Configure**

```bash
cp backend/.env.example .env
```

Open `.env` and set at least your password:

```dotenv
MB_PASSWORD=change-me    # bootstrap credential
```

This is the initial password. After the first login you can change the username and password (and the optional download proxy) under **System Settings**; the database value then takes precedence over `.env` on later starts.

Everything else has a default. The ones you are most likely to change:

| Variable | Default | Description |
|---|---|---|
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | host port for the web UI |
| `HOST_DATA_DIR` | `./data` | where the database lives on the host |
| `HOST_DOWNLOAD_DIR` | `./downloads` | where finished downloads land |
| `HOST_CACHE_DIR` | `./cache` | HLS temp segments |
| `MB_ALLOW_NO_AUTH` | `false` | skip login (trusted LAN only) |

**3. Start**

```bash
docker compose pull
docker compose up -d
```

Compose picks up `docker-compose.yml` in the current directory automatically. The pre-built image contains the compiled binary, embedded frontend, and `ffmpeg`/`ffprobe`.

**4. Open it**

Browse to `http://<your-host-ip>:8090` and log in with the bootstrap credentials from `.env`. Change them any time under **System Settings**.

**5. Open the BitTorrent port**

Peers and DHT need both TCP and UDP on `51413`:

- Router or NAT in the path: forward host `51413` for both TCP and UDP;
- or set `MB_UPNP=true` in `.env` and let the app map the port itself (works on most home routers).

Without this, downloads still work over trackers and HTTP, but peer connectivity is limited.

### Method B: separated frontend and backend

Choose this when you need TLS, a reverse proxy, or other nginx features in front. Two containers: nginx serves the UI, the Go binary is API-only.

**1. Start the backend**

```bash
cd backend
cp .env.example .env   # set at least MB_USERNAME / MB_PASSWORD
docker compose pull
docker compose up -d
```

**2. Start the frontend**

```bash
cd ../frontend
docker compose pull
docker compose up -d
```

Both containers join the shared `magnetbox-net` network; the frontend reaches the backend by service name (`magnetbox:8090`).

**3. Open the BitTorrent port**

Same as Method A, step 5: forward `51413` for TCP and UDP, or set `MB_UPNP=true` in `backend/.env`.

### Optional: build from source

If you want to customize the code, build from source instead of using pre-built images:

```bash
# Method A (single container, builds frontend + backend from source)
docker compose up -d --build

# Method B (separated)
cd backend && docker compose up -d --build
cd ../frontend && docker compose up -d --build
```

The multi-stage build compiles the React UI (node stage), the Go binary (golang stage, embeds the frontend via `go:embed`), and packages a minimal alpine runtime image with `ffmpeg`/`ffprobe`.

### Optional: outbound proxy for foreign downloads

HTTP(S) downloads work without any proxy. If some hosts are unreachable from your network, enable a proxy in **System Settings** (switch on, then enter an address such as `http://127.0.0.1:7890`, `https://proxy:8443` or `socks5://proxy:1080`). The same setting is used for HTTP(S) downloads, HTTP tracker announces and search, and it applies immediately without a restart. Disabled means direct; enabled means the configured proxy is authoritative and a failure is reported instead of silently falling back.

For a first start you can also seed it from the environment:

```dotenv
MB_PROXY_ENABLED=true
MB_PROXY_URL=http://127.0.0.1:7890
```

`backend/xray/` still ships as one way to provide such a proxy (geo-split: CN direct, foreign via VLESS). It is optional; start it only if you want to use it:

```bash
cd backend/xray
docker compose up -d
```

It exposes a SOCKS5 inbound on `1080` and an HTTP inbound on `8118`, both on the shared `magnetbox-net` network. Point the download proxy at either one, for example `MB_PROXY_URL=http://xray:8118` (or configure the same address in System Settings).

BitTorrent **peer** connections are separate: set `MB_TORRENT_SOCKS5=xray:1080` if you also want peers to dial through the proxy. HTTP(S) downloads never depend on xray or on `HTTP_PROXY`/`HTTPS_PROXY`.

Mount your own `config.json` (contains your VLESS credentials); do not bake credentials into the image.

## Data directories

Identical for both methods:

| In container | On host (default) | Contents |
|---|---|---|
| `/data` | `./data` | SQLite database, session secret, torrent cache |
| `/downloads` | `./downloads` | finished downloads |
| `/cache` | `./cache` | HLS temp segments, auto-cleaned, capped by `MB_CACHE_MAX_GB` |

Change the host side with `HOST_*_DIR` in `.env`, pointing them at NAS shares if you like. Everything lives in these host directories, so the containers can be destroyed and recreated freely.

## Everyday commands

Method A, from the project root:

| Command | What it does |
|---|---|
| `docker compose ps` | check running status |
| `docker compose logs -f` | follow logs |
| `docker compose restart` | restart the app |
| `docker compose stop` | stop, data stays |
| `docker compose down` | stop and remove the container, data stays |

For Method B, run the same commands from `backend/` and `frontend/` respectively; enter the directory of the container you want to operate on.

Upgrade to a new version:

```bash
git pull
docker compose pull
docker compose up -d
```

Compose pulls the new image and recreates the container. Your `.env` and host directories are untouched.

## Configuration

All settings are `MB_`-prefixed environment variables, validated at startup: a bad config fails immediately instead of crashing mid-download. The login account and download proxy are bootstrap values that can also be edited in System Settings and are then persisted in SQLite. The full list is in [`backend/.env.example`](backend/.env.example); the common ones:

| Variable | Default | Description |
|---|---|---|
| `MB_PASSWORD` | none (required on first start) | bootstrap login password; can be changed in System Settings and is then stored in SQLite |
| `MB_USERNAME` | `admin` | bootstrap login username |
| `MB_PORT` | `8090` | web UI / API port |
| `MB_DOWNLOAD_DIR` | `/downloads` | download root (inside the container) |
| `MB_DATA_DIR` | `/data` | SQLite database, keys, torrent cache |
| `MB_CACHE_DIR` | `/cache` | HLS temp segments |
| `MB_TORRENT_PORT` | `51413` | BT listen port (TCP and UDP) |
| `MB_PROXY_ENABLED` / `MB_PROXY_URL` | `false` / empty | outbound HTTP(S)/tracker/search proxy; seeds the value managed in System Settings |
| `MB_TORRENT_SOCKS5` | empty | optional SOCKS5 proxy for BT peer connections (e.g. `xray:1080`); separate from the download proxy |
| `MB_TRACKERS` | built-in public list | comma-separated; an explicitly empty value disables all trackers |
| `MB_DHT` / `MB_UPNP` | `true` / `true` | DHT and router auto port-mapping |
| `MB_DISABLE_IPV6` | `true` | torrent client uses IPv4 only. Most NAS boxes have an IPv6 default route that cannot egress; leaving it on makes DHT fail entirely |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0` (unlimited) | accepts `0`, `10MiB/s`, `500KB/s`, `100Mbps` |
| `MB_SEED_RATIO` | `0` | stop seeding after reaching the ratio; `0` means seed forever |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP direct-link range concurrency (1–64) |
| `MB_ALLOW_TRANSCODE` | `false` | allow video re-encoding (CPU heavy, off by default) |
| `MB_STREAM_HEVC` | `true` | allow HEVC direct remux to the browser |
| `MB_HLS_TIME` | `4` | HLS segment duration (seconds) |
| `MB_READAHEAD` | `8388608` | playback read-ahead bytes |
| `MB_CACHE_MAX_GB` | `20` | HLS cache cap (GB) |
| `MB_TRASH_TTL_DAYS` | `7` | recycle-bin retention (1–3650), expired items auto-purged |
| `MB_UPLOAD_MAX` | `0` | per-file upload cap; `0` means unlimited (`500MiB` and similar are accepted) |
| `MB_UPLOAD_RATE` | `0` (unlimited) | HTTP upload throughput per client (`10MiB/s`); `0` means unlimited |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | empty | Samba server and credentials; enables `smb://` links |
| `MB_SAMBA_SHARES` | empty | comma-separated share names, e.g. `media,backup` |
| `MB_SECRET` | auto-generated | cookie signing key; written to `MB_DATA_DIR/secret.key` when empty |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | log level and format (`json`/`text`) |
| `MB_LOG_FILE` | `/var/log/magnetbox/magnetbox.log` | optional: also write logs to this file (10 MiB rotation, 3 backups) |
| `MB_BT_LOG_LEVEL` | `warn` | torrent engine's own log level |
| `MB_EXIT_AFTER` | `0` | graceful timed shutdown (tests and one-shot tasks; `0` disables) |

## Usage

1. **Add a task**: "New task" on the home page. Paste a `magnet:` link, a `.torrent` direct link, a plain `http(s)` URL, or upload a local `.torrent` file. BT tasks allow per-file selection once metadata arrives.
2. **Stream it**: press "Play" on a file; the browser picks direct or HLS from the probe result. The player panel shows whether transcoding is active and why.
3. **Throttle and configure**: per-task up/down limits in the task row; global limits from the limits dialog in the top bar. DHT/UPnP info, the login account/password and the optional download proxy are under **System Settings**.
4. **Seed**: completed tasks keep seeding by default; set a ratio cap in the task details to stop automatically.
5. **Manage the library**: folders, move, recycle bin; restore or purge; copy or re-download from history.
6. **Local playback**: on desktop copy `smb://` / `potplayer://` links or download a `.strm`; on a phone the player grid offers MX Player, MX Player Pro and the Android system player. Every player can also hit `/webdav/` with the same credentials.
7. **Upload**: drag local media onto the server, into an existing or new folder.
8. **Phone**: open the site, open the menu, and tap "Add to home screen"; it runs as a fullscreen PWA.

## API

All `/api/*` endpoints (except login and health probes) require the login cookie. JSON errors are uniform: `{"error": {...}}`.

| Method | Path | Description |
|---|---|---|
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
| `GET` `PUT` | `/api/system/settings` | runtime login credentials and download-proxy settings |
| `GET` | `/api/library` | completed resources |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | recycle bin list / delete / purge |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | restore / empty |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | history list / delete / clear |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | folder list / create / move |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | playback links / `.strm` / Samba info |
| `POST` | `/api/upload` | multipart file upload (legacy clients) |
| `POST` `HEAD` `PATCH` `DELETE` | `/api/upload/session` `/api/upload/session/{id}` | resumable upload session: create / query offset / append chunk / abort |
| `POST` | `/api/upload/session/{id}/finish` | commit a completed resumable upload |
| `GET` `PROPFIND` | `/webdav/` | read-only WebDAV (Basic auth) |

`/internal/stream/{id}/{idx}/raw` is loopback-only for local `ffmpeg`/`ffprobe`, token-checked and rejecting non-loopback sources.

## Architecture

```text
cmd/magnetbox           startup, graceful shutdown
internal/config         env config + validation
internal/apperr         typed errors → HTTP status mapping
internal/store          SQLite persistence (modernc.org/sqlite, pure Go, no CGO)
  ├─ tasks              tasks / files / selection state
  ├─ auth               sessions
  └─ settings           credentials + proxy values (key/value)
internal/settings       runtime-editable settings (account, proxy) mirrored to SQLite
internal/netx           outbound proxy transport (direct / HTTP / SOCKS5) and dialers
internal/engine         download engine
  ├─ manager            task lifecycle, resume, limits, WebSocket broadcast
  ├─ bt                 BitTorrent (anacrolix/torrent), metadata, file selection
  ├─ httpdl             HTTP multi-range downloads
  ├─ uri                magnet / direct link / .torrent detection
  └─ streamable         unified Range-readable file abstraction
internal/stream         playback decisions + HLS
  ├─ probe              ffprobe detection
  ├─ decision           browser compatibility → direct/hls/unsupported
  ├─ service            HLS sessions, keep-alive, TTL cleanup
  └─ raw                HTTP Range direct serve
internal/api            chi routing, auth, rate limiting, error responses, WebSocket
internal/webui          go:embed frontend
web/                    React + TypeScript + Vite frontend source
tools/mktorrent         test torrent generator
tools/genicons          PWA icon generator
```

Playback chain: browser → `POST .../hls` → `ffprobe` probes the codec → when needed `ffmpeg` remuxes from `File.NewReader()` (which reads the unfinished file) to fMP4/HLS → the browser pulls the stream with `hls.js`. In `direct` mode the browser's `<video>` reads the unfinished file straight through Range requests.

## Development

- **Frontend**: edit under `web/src/`, run `cd web && npm run dev`; Vite proxies `/api` and WebSocket to a local backend on `:8090`. When done, run `npm run build` to regenerate the embedded assets and rebuild the Go binary.
- **New download protocol**: implement the `streamable` abstraction in `internal/engine` (Range-readable plus progress), add a branch in `uri.go`, and wire the lifecycle in `manager.go`.
- **Playback policy**: `internal/stream/decision.go` centralizes browser-compatibility checks; add codec support by editing the map there.
- **Storage**: `internal/store` is the only layer touching SQLite; swapping the database does not affect upper layers.

Verification:

```bash
go test ./...                      # unit tests
bash .run/rebuild.sh               # build + vet + tests + smoke binary
bash .run/smoke.sh                 # 31 end-to-end smoke checks (needs local ffmpeg)
```

Smoke coverage: HTTP multi-connection download with byte verification, BT file selection and pause/resume, throttling, WebSocket, Range direct serve, end-to-end HLS, auth / path traversal / security headers, graceful shutdown.

## Troubleshooting

- **Port already in use**: something else owns `8090` or `51413`; change `MB_PORT` (web) or stop the other service.
- **Downloads stall with 0 peers**: `51413` TCP and UDP are not reachable from outside; follow step 5 and check from a device outside your LAN.
- **Login fails right after start**: use the `MB_USERNAME` / `MB_PASSWORD` bootstrap values. If you changed them under System Settings, use the new ones; the database value wins over `.env`.
- **Method B: UI loads but API calls fail**: the frontend cannot reach the backend. Check `MAGNETBOX_API` in the `frontend` service; the address must be reachable from the container, and the compose service name `magnetbox` works.
- **Foreign downloads fail**: downloads go direct by default. Open **System Settings**, enable the proxy and enter a reachable HTTP/HTTPS/SOCKS5 address (or set `MB_PROXY_ENABLED` / `MB_PROXY_URL`). The bundled `backend/xray/` is an optional way to provide that proxy; it is not required, and `HTTP_PROXY`/`HTTPS_PROXY` are not read for downloads.
- **HEVC/4K will not play**: the codec or browser cannot direct-play; the app falls back to HLS automatically, or set `MB_ALLOW_TRANSCODE=true` for exotic codecs at the cost of CPU.
- **First HLS play is slow**: a one-time `ffprobe` probe plus the first segment (about 0.2 to 1 second); later plays are instant.

## Known limitations

- Video re-encoding is off by default; exotic codecs (VP8/WMV/RMVB video tracks) need `MB_ALLOW_TRANSCODE=true` and will burn CPU.
- HLS is real-time remuxing; first play has about 0.2 to 1 second of probe and segment latency.
- Single-instance design: the database and task state live locally; multi-node sharing is not supported yet.
