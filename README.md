# MagnetBox

A self-hosted downloader for magnet links, BT torrents and plain HTTP direct links in a single queue, with instant streaming playback: start watching a file before it finishes downloading. One Go binary with the React UI embedded. Two Docker Compose deployment methods: a single container, or nginx in front serving the UI separately.

[中文](README.zh-CN.md) · Version `0.1.x` · Go 1.27 · React 19 + Vite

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
- **Auth and security**: cookie sessions (HttpOnly) plus CSRF, login rate limiting, safe response headers, loopback-only ffmpeg endpoint, path-traversal checks.
- **Library management**: folders, move, recycle bin (default 7 days, auto-purged), download history, one-click re-download.
- **File upload**: stream local media to the server, 4 GiB per file by default.
- **Local playback**: `smb://` and `potplayer://` links, `.strm` files, and a read-only WebDAV service (`/webdav/`, Basic auth) for PotPlayer and VLC.
- **PWA**: installable to the phone home screen.

## Deployment

Start with this table to pick a method:

| | Method A: single container | Method B: separated |
|---|---|---|
| Containers | 1 (app plus embedded UI) | 2 (nginx serves the UI, app is API-only) |
| Choose it when | first run, shortest path | you want TLS, reverse proxy, or other nginx features |

### Requirements

- Docker with the Compose plugin (Docker Desktop, or `docker-compose` v2). Nothing else to install: `ffmpeg`, `ffprobe` and the frontend are all built into the image.
- Ports to open: `8090`/TCP (web UI and API); `51413`/TCP and UDP (BitTorrent peers and DHT, both are needed).

### Method A: single container (recommended)

**1. Get the code**

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox/backend
```

The compose file and Dockerfile live in `backend/`; everything else is source.

**2. Configure**

```bash
cp .env.example .env
```

Open `.env` and set at least your password:

```dotenv
MB_PASSWORD=change-me    # required
```

Everything else has a default. The ones you are most likely to change:

| Variable | Default | Description |
| --- | --- | --- |
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | host port for the web UI |
| `HOST_DATA_DIR` | `./data` | where the database lives on the host |
| `HOST_DOWNLOAD_DIR` | `./downloads` | where finished downloads land |
| `HOST_CACHE_DIR` | `./cache` | HLS temp segments |
| `MB_ALLOW_NO_AUTH` | `false` | skip login (trusted LAN only) |

**3. Start**

```bash
docker compose up -d --build
```

Compose picks up `docker-compose.yml` in the current directory automatically. The build runs in four steps: install and compile the React/Vite frontend, compile the static Go binary with CGO off and embed the frontend via `go:embed`, package a minimal alpine runtime image with `ffmpeg`/`ffprobe`, then create the container with the ports and volumes from `.env` and wait for `/api/ready`.

The first build pulls base images and dependencies, so expect a few minutes. Later builds only rebuild the changed layers. To run again without rebuilding: `docker compose up -d`.

The port mappings and volumes are defined in `docker-compose.yml`. The key lines:

```yaml
ports:
  - "${MB_PORT:-8090}:8090/tcp"             # web UI / API
  - "${MB_TORRENT_PORT:-51413}:51413/tcp"   # BitTorrent TCP
  - "${MB_TORRENT_PORT:-51413}:51413/udp"   # BitTorrent UDP (DHT / peers)
volumes:
  - "${HOST_DATA_DIR:-./data}:/data"
  - "${HOST_DOWNLOAD_DIR:-./downloads}:/downloads"
  - "${HOST_CACHE_DIR:-./cache}:/cache"
```

**4. Open it**

Browse to `http://<your-host-ip>:8090` and log in with the credentials from `.env`.

**5. Open the BitTorrent port**

Peers and DHT need both TCP and UDP on `51413`:

- Router or NAT in the path: forward host `51413` for both TCP and UDP;
- or set `MB_UPNP=true` in `.env` and let the app map the port itself (works on most home routers).

Without this, downloads still work over trackers and HTTP, but peer connectivity is limited.

### Method B: separated frontend and backend

Choose this when you need TLS, a reverse proxy, or other nginx features in front. The repo is split into two self-contained stacks:

- `backend/`: the Go binary for the API and download engine, internal port `18090`, never published to the host.
- `frontend/`: multi-stage build, `node` stage compiles the React UI, `nginx` stage packages it into one image. Serves the UI on `:8090` and proxies `/api`, `/webdav/` and `/stream/` to the backend.

Both stacks join the shared `magnetbox-net` network, so the frontend reaches the backend by service name (`magnetbox:18090`). The nginx config is a template rendered at container start from `MAGNETBOX_API`, so the same frontend image can front any backend on that network.

**1. Start the backend**

```bash
cd backend
cp .env.example .env   # set at least MB_USERNAME / MB_PASSWORD
docker compose up -d --build
```

**2. Start the frontend**

```bash
cd ../frontend
docker compose up -d --build
```

**3. Open the BitTorrent port**

Same as Method A, step 5: forward `51413` for TCP and UDP, or set `MB_UPNP=true` in `backend/.env`.

**4. Backend on another host**

Edit `MAGNETBOX_API` in `frontend/docker-compose.yml` (for example `192.168.1.50:18090`). The nginx config is re-rendered at every start, so `docker compose up -d` applies it.

### Optional: Xray outbound proxy

`backend/xray/` is an optional Xray proxy. Build it only when you need it:

```bash
cd backend/xray && docker compose up -d --build
```

It runs a SOCKS5 inbound on `1080`. To route the download engine's connections through it, set this in `backend/.env`:

```dotenv
MB_TORRENT_SOCKS5=xray:1080
```

That stack also joins `magnetbox-net`, so the service name resolves from the app container. Restart the backend afterwards:

```bash
cd backend && docker compose up -d
```

## Data directories

Identical for both methods:

| In container | On host (default) | Contents |
| --- | --- | --- |
| `/data` | `./data` | SQLite database, session secret, torrent cache |
| `/downloads` | `./downloads` | finished downloads |
| `/cache` | `./cache` | HLS temp segments, auto-cleaned, capped by `MB_CACHE_MAX_GB` |

Change the host side with `HOST_*_DIR` in `.env`, pointing them at NAS shares if you like. Everything lives in these host directories, so the containers can be destroyed and recreated freely.

## Everyday commands

Method A, from `backend/`:

| Command | What it does |
| --- | --- |
| `docker compose ps` | check running status |
| `docker compose logs -f` | follow logs |
| `docker compose restart` | restart the app |
| `docker compose stop` | stop, data stays |
| `docker compose down` | stop and remove the container, data stays |

For Method B, run the same commands from `backend/` and `frontend/` respectively; enter the directory of the stack you want to operate on.

Upgrade to a new version:

```bash
git pull

# Method A
cd backend && docker compose up -d --build

# Method B
cd backend && docker compose up -d --build
cd ../frontend && docker compose up -d --build
```

Compose rebuilds the images and recreates the containers. Your `.env` and host directories are untouched.

## Configuration

All settings are `MB_`-prefixed environment variables, validated at startup: a bad config fails immediately instead of crashing mid-download. The full list is in [`backend/.env.example`](backend/.env.example); the common ones:

| Variable | Default | Description |
| --- | --- | --- |
| `MB_PASSWORD` | none (required) | login password; skippable when `MB_ALLOW_NO_AUTH=true` |
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | web UI / API port |
| `MB_DOWNLOAD_DIR` | `/downloads` | download root (inside the container) |
| `MB_DATA_DIR` | `/data` | SQLite database, keys, torrent cache |
| `MB_CACHE_DIR` | `/cache` | HLS temp segments |
| `MB_TORRENT_PORT` | `51413` | BT listen port (TCP and UDP) |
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
| `MB_UPLOAD_MAX` | `4GiB` | per-file upload cap (`500MiB` and similar are accepted) |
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
3. **Throttle**: per-task up/down limits in the task row; global limits, DHT/UPnP toggles and runtime info under "System".
4. **Seed**: completed tasks keep seeding by default; set a ratio cap in the task details to stop automatically.
5. **Manage the library**: folders, move, recycle bin; restore or purge; copy or re-download from history.
6. **Local playback**: copy `smb://` / `potplayer://` links or download a `.strm`; the player can also hit `/webdav/` with the same credentials.
7. **Upload**: drag local media onto the server, into an existing or new folder.
8. **Phone**: open the site, open the menu, and tap "Add to home screen"; it runs as a fullscreen PWA.

## API

All `/api/*` endpoints (except login and health probes) require the login cookie. JSON errors are uniform: `{"error": {...}}`.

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
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | history list / delete / clear |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | folder list / create / move |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | playback links / `.strm` / Samba info |
| `POST` | `/api/upload` | multipart file upload |
| `GET` `PROPFIND` | `/webdav/` | read-only WebDAV (Basic auth) |

`/internal/stream/{id}/{idx}/raw` is loopback-only for local `ffmpeg`/`ffprobe`, token-checked and rejecting non-loopback sources.

## Architecture

```text
cmd/magnetbox           startup, graceful shutdown
internal/config         env config + validation
internal/apperr         typed errors → HTTP status mapping
internal/store          SQLite persistence (modernc.org/sqlite, pure Go, no CGO)
  ├─ tasks              tasks / files / selection state
  └─ auth               sessions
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
- **Login fails right after start**: check `MB_USERNAME` / `MB_PASSWORD` in `.env`; the file is read at `up`, so re-run `docker compose up -d` after editing it.
- **Method B: UI loads but API calls fail**: the frontend cannot reach the backend. Check `MAGNETBOX_API` in the `frontend` service; the address must be reachable from the container, and the compose service name `magnetbox` works.
- **HEVC/4K will not play**: the codec or browser cannot direct-play; the app falls back to HLS automatically, or set `MB_ALLOW_TRANSCODE=true` for exotic codecs at the cost of CPU.
- **First HLS play is slow**: a one-time `ffprobe` probe plus the first segment (about 0.2 to 1 second); later plays are instant.

## Known limitations

- Video re-encoding is off by default; exotic codecs (VP8/WMV/RMVB video tracks) need `MB_ALLOW_TRANSCODE=true` and will burn CPU.
- HLS is real-time remuxing; first play has about 0.2 to 1 second of probe and segment latency.
- Single-instance design: the database and task state live locally; multi-node sharing is not supported yet.
