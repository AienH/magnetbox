# MagnetBox

A self-hosted downloader for magnet links, BT torrents and plain HTTP direct links in a single queue, with instant streaming playback: start watching a file before it finishes downloading. One Go binary with the React UI embedded. Deploys as four independent Docker Swarm stacks: backend, frontend, xray proxy, and samba share.

[中文](README.zh-CN.md) · Version `0.1.24` · Go 1.27 · React 19 + Vite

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

MagnetBox deploys as four independent Docker Swarm stacks on a shared overlay network (`swarm_app`):

| Stack | Service | Image | Published ports | Role |
|---|---|---|---|---|
| `magnetbox` | `magnetbox_magnetbox` | `magnetbox:0.1.24` | `51413` TCP+UDP | Go backend: API, download engine, BT, HLS |
| `magnetbox_frontend` | `magnetbox_frontend_frontend` | `magnetbox-frontend:latest` | `8090` TCP | nginx: serves UI, proxies `/api` `/webdav` `/stream` to backend |
| `xray` | `xray_xray` | `magnetbox-xray:2` | none (internal) | Outbound SOCKS5/HTTP proxy (CN direct, foreign via VLESS) |
| `samba` | `samba_samba` | `servercontainers/samba:latest` | `139` `445` | SMB share for media access and uploads |

All four stacks join the `swarm_app` network. The frontend reaches the backend as `magnetbox:8090`; the backend reaches xray as `xray:1080` / `xray:8118`.

### Requirements

- Docker Swarm initialized (`docker swarm init` if not already done).
- A shared overlay network named `swarm_app`:
  ```bash
  docker network create --driver overlay swarm_app
  ```
- Node label for placement (all stacks pin to the same node):
  ```bash
  docker node update --label-add magnetbox=1 <node-id>
  ```
- Ports to open: `8090`/TCP (web UI); `51413`/TCP and UDP (BitTorrent peers and DHT).

### 1. Get the code

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox
```

### 2. Configure

```bash
cd backend
cp .env.example .env
```

Open `.env` and set at least your password:

```dotenv
MB_PASSWORD=change-me    # required
```

Everything else has a default. The ones you are most likely to change:

| Variable | Default | Description |
|---|---|---|
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | backend internal port (not published to host) |
| `MB_SAMBA_HOST` | empty | Samba server IP; enables `smb://` links |
| `MB_SAMBA_USER` / `MB_SAMBA_PASS` | empty | Samba credentials |
| `MB_SAMBA_SHARES` | empty | comma-separated share names, e.g. `media,backup` |
| `MB_TORRENT_SOCKS5` | empty | set to `xray:1080` to route BT through the proxy |
| `MB_TORRENT_SOCKS5_ONLY` | `false` | if `true`, BT only connects via proxy (no direct) |
| `MB_ALLOW_TRANSCODE` | `false` | allow video re-encoding (CPU heavy) |
| `MB_MAX_SERVE_RATE` | `0` | global serve rate cap (`0` = unlimited) |
| `MB_TRACKERS` | built-in list | comma-separated tracker URLs |
| `MB_BT_LOG_LEVEL` | `warn` | torrent engine log level |
| `TZ` | `Asia/Shanghai` | container timezone |

### 3. Build images

The backend image is a prebuilt-binary image: compile the Go binary on your dev machine, copy it to `backend/bin/magnetbox`, then `docker build` on the server.

```bash
# On your dev machine (cross-compile for linux/arm64):
go build -trimpath -ldflags "-s -w -X magnetbox/internal/config.Version=0.1.24" \
  -o bin/magnetbox ./cmd/magnetbox

# Copy to server, then build:
scp bin/magnetbox root@<server>:/data/swarm/app/magnetbox/backend/bin/magnetbox
ssh root@<server> "cd /data/swarm/app/magnetbox/backend && docker build -t magnetbox:0.1.24 ."
```

The frontend and xray images are built similarly:

```bash
cd frontend && docker build -t magnetbox-frontend:latest .
cd backend/xray && docker build -t magnetbox-xray:2 .
```

### 4. Deploy

Each stack has its own `swarm.docker-compose.yml` and `swarm.sh`:

```bash
# Backend (magnetbox stack)
cd backend && sh swarm.sh start

# Frontend (magnetbox_frontend stack)
cd ../frontend && sh swarm.sh start

# Xray proxy (xray stack)
cd ../backend/xray && sh swarm.sh start

# Samba share (samba stack — separate repo or compose)
docker stack deploy -c samba-compose.yml samba
```

`swarm.sh` loads `.env` automatically and runs `docker stack deploy`. Verify:

```bash
docker service ls | grep -E 'magnetbox|xray|samba'
```

All services should show `1/1 Running`.

### 5. Open it

Browse to `http://<your-host-ip>:8090` and log in with the credentials from `.env`.

### 6. Open the BitTorrent port

Peers and DHT need both TCP and UDP on `51413`:

- Router or NAT in the path: forward host `51413` for both TCP and UDP;
- or set `MB_UPNP=true` in `.env` and let the app map the port itself.

Without this, downloads still work over trackers and HTTP, but peer connectivity is limited.

### Xray proxy (optional)

The xray stack provides SOCKS5 (`xray:1080`) and HTTP (`xray:8118`) outbound proxies with geo-split routing: domestic (CN) destinations go direct, foreign destinations go through VLESS. The backend uses it when `MB_TORRENT_SOCKS5=xray:1080` is set.

If xray is unavailable, the backend falls back to direct connections — xray is non-critical.

## Data directories

| In container | On host (default) | Contents |
|---|---|---|
| `/data` | `backend/data` | SQLite database, session secret, torrent cache |
| `/downloads` | `backend/data/downloads` | finished downloads |
| `/cache` | `backend/cache` | HLS temp segments, auto-cleaned |
| `/var/log/magnetbox` | `backend/logs` | application logs |

The samba stack shares `backend/data/downloads` (via `/data/swarm/app/samba/data/share/hua` on the host) so imports and uploads stay in sync with the download directory.

## Everyday commands

Each stack is managed independently:

| Command | What it does |
|---|---|
| `sh swarm.sh status` | check running status |
| `sh swarm.sh restart` | restart the stack |
| `sh swarm.sh stop` | stop, data stays |
| `sh swarm.sh start` | start again |

Upgrade to a new version:

```bash
# On dev machine: compile new binary
go build -trimpath -ldflags "-s -w -X magnetbox/internal/config.Version=0.1.25" \
  -o bin/magnetbox ./cmd/magnetbox

# Copy to server
scp bin/magnetbox root@<server>:/data/swarm/app/magnetbox/backend/bin/magnetbox

# On server: rebuild image and redeploy
cd /data/swarm/app/magnetbox/backend
docker build -t magnetbox:0.1.25 .
sed -i 's/magnetbox:0.1.24/magnetbox:0.1.25/' swarm.docker-compose.yml
sh swarm.sh restart
```

## Configuration

All settings are `MB_`-prefixed environment variables, validated at startup. The full list is in [`backend/.env.example`](backend/.env.example); the common ones:

| Variable | Default | Description |
|---|---|---|
| `MB_PASSWORD` | none (required) | login password |
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | backend listen port (inside container) |
| `MB_DOWNLOAD_DIR` | `/downloads` | download root (inside the container) |
| `MB_DATA_DIR` | `/data` | SQLite database, keys, torrent cache |
| `MB_CACHE_DIR` | `/cache` | HLS temp segments |
| `MB_TORRENT_PORT` | `51413` | BT listen port (TCP and UDP) |
| `MB_TRACKERS` | built-in public list | comma-separated |
| `MB_DHT` / `MB_UPNP` | `true` / `false` | DHT and router auto port-mapping |
| `MB_DISABLE_IPV6` | `true` | torrent client uses IPv4 only |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0` (unlimited) | accepts `0`, `10MiB/s`, `500KB/s` |
| `MB_SEED_RATIO` | `0` | stop seeding after reaching the ratio |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP direct-link range concurrency (1–64) |
| `MB_ALLOW_TRANSCODE` | `false` | allow video re-encoding (CPU heavy) |
| `MB_STREAM_HEVC` | `true` | allow HEVC direct remux to the browser |
| `MB_HLS_TIME` | `4` | HLS segment duration (seconds) |
| `MB_READAHEAD` | `8388608` | playback read-ahead bytes |
| `MB_CACHE_MAX_GB` | `20` | HLS cache cap (GB) |
| `MB_TRASH_TTL_DAYS` | `7` | recycle-bin retention (1–3650) |
| `MB_UPLOAD_MAX` | `4GiB` | per-file upload cap |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | empty | Samba server and credentials |
| `MB_SAMBA_SHARES` | empty | comma-separated share names |
| `MB_SMB_SHARE_DIR` | empty | host path for the SMB share mount |
| `MB_TORRENT_SOCKS5` | empty | SOCKS5 proxy address (e.g. `xray:1080`) |
| `MB_TORRENT_SOCKS5_ONLY` | `false` | proxy-only mode for BT |
| `MB_SECRET` | auto-generated | cookie signing key |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | log level and format |
| `MB_BT_LOG_LEVEL` | `warn` | torrent engine's own log level |
| `MB_EXIT_AFTER` | `0` | graceful timed shutdown (`0` disables) |

## Usage

1. **Add a task**: "New task" on the home page. Paste a `magnet:` link, a `.torrent` direct link, a plain `http(s)` URL, or upload a local `.torrent` file.
2. **Stream it**: press "Play" on a file; the browser picks direct or HLS from the probe result.
3. **Throttle**: per-task up/down limits in the task row; global limits under "System".
4. **Seed**: completed tasks keep seeding by default; set a ratio cap to stop automatically.
5. **Manage the library**: folders, move, recycle bin; restore or purge; re-download from history.
6. **Local playback**: copy `smb://` / `potplayer://` links or download a `.strm`; the player can also hit `/webdav/`.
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
| `GET` `DELETE` | `/api/tasks/{id}?files=true` | task detail / delete |
| `POST` | `/api/tasks/{id}/pause` `/resume` | pause / resume |
| `PUT` | `/api/tasks/{id}/files` `/ratio` | file selection / ratio cap |
| `GET` | `/api/tasks/{id}/files/{idx}/media` `/raw` | media info / raw byte range stream |
| `POST` | `/api/tasks/{id}/files/{idx}/hls` | start an HLS playback session |
| `POST` `DELETE` | `/api/stream/{sid}/ping` `/api/stream/{sid}` | keep-alive / close session |
| `GET` | `/api/stream/{sid}/{name}` | HLS playlist / segments |
| `GET` `PUT` | `/api/system/info` `/api/system/limits` | system info / global limits |
| `GET` | `/api/library` | completed resources |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | recycle bin |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | restore / empty |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | history list / delete |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | folder list / create / move |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | playback links / Samba info |
| `POST` | `/api/upload` | multipart file upload |
| `GET` `PROPFIND` | `/webdav/` | read-only WebDAV (Basic auth) |

## Architecture

```text
cmd/magnetbox           startup, graceful shutdown
internal/config         env config + validation
internal/apperr         typed errors → HTTP status mapping
internal/store          SQLite persistence (modernc.org/sqlite, pure Go)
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
- **New download protocol**: implement the `streamable` abstraction in `internal/engine`, add a branch in `uri.go`, and wire the lifecycle in `manager.go`.
- **Playback policy**: `internal/stream/decision.go` centralizes browser-compatibility checks.
- **Storage**: `internal/store` is the only layer touching SQLite.

Verification:

```bash
go test ./...                      # unit tests
bash .run/rebuild.sh               # build + vet + tests + smoke binary
bash .run/smoke.sh                 # end-to-end smoke checks (needs local ffmpeg)
```

## Troubleshooting

- **Port already in use**: something else owns `8090` or `51413`; change the port or stop the other service.
- **Downloads stall with 0 peers**: `51413` TCP and UDP are not reachable from outside; forward the port or enable `MB_UPNP=true`.
- **Login fails right after start**: check `MB_USERNAME` / `MB_PASSWORD` in `.env`; re-run `sh swarm.sh restart` after editing.
- **UI loads but API calls fail**: the frontend cannot reach the backend. Check `MAGNETBOX_API` in the frontend stack; the address must be `magnetbox:8090` on the `swarm_app` network.
- **Samba not configured**: set `MB_SAMBA_HOST`, `MB_SAMBA_USER`, `MB_SAMBA_PASS`, `MB_SAMBA_SHARES` in `.env` and restart the backend stack.
- **Foreign downloads fail**: check that the xray stack is running (`sh swarm.sh status` from `backend/xray/`); the backend falls back to direct if xray is unreachable.
- **HEVC/4K will not play**: the codec or browser cannot direct-play; the app falls back to HLS automatically, or set `MB_ALLOW_TRANSCODE=true`.
- **First HLS play is slow**: a one-time `ffprobe` probe plus the first segment (about 0.2 to 1 second); later plays are instant.

## Known limitations

- Video re-encoding is off by default; exotic codecs need `MB_ALLOW_TRANSCODE=true` and will burn CPU.
- HLS is real-time remuxing; first play has about 0.2 to 1 second of probe and segment latency.
- Single-instance design: the database and task state live locally; multi-node sharing is not supported yet.
