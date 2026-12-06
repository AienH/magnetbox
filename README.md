# MagnetBox

A self-hosted downloader for **magnet links, BT torrents and plain HTTP direct links**, with **instant streaming playback** — start watching a file before it finishes downloading. One Go binary with the React UI embedded. Two Docker Compose deployment methods: a single container (simplest), or nginx in front serving the UI separately.

> Current version: `0.1.x` · Go 1.27 · React 19 + Vite · unit tests + 31 end-to-end smoke checks passing.
>
> 中文版：[README.zh-CN.md](README.zh-CN.md)

---

## What it does

- **Three input types, one queue** — `magnet:` links, `.torrent` files/links and plain `http(s)` direct links all land in the same task list with the same controls.
- **Watch while downloading** — `ffprobe` detects the codec and picks the best playback path: direct HTTP Range streaming for browser-native formats (MP4/WebM), real-time `ffmpeg -c copy` remuxing to HLS for MKV/AVI/TS. Playback reads the unfinished file, so it is never blocked by download progress.
- **File selection** — pick individual files inside a torrent; add more while downloading.
- **HTTP multi-connection downloads** — direct links split into ranges (default 8 connections), resumable, custom headers (Cookie/Referer).
- **Live progress** — WebSocket pushes task snapshots and up/down speeds; the frontend never polls.
- **Speed limits & queue** — global and per-task up/down limits, pause/resume, retry on failure.
- **Auth & security** — cookie sessions (HttpOnly) + CSRF, login rate limiting, safe response headers, loopback-only ffmpeg endpoint, path-traversal checks.
- **Library management** — folders, move, recycle bin (default 7 days, auto-purged), download history, one-click re-download.
- **File upload** — stream local media to the server (default 4 GiB per file).
- **Local playback** — `smb://` / `potplayer://` links, `.strm` files, and a read-only WebDAV service (`/webdav/`, Basic auth) for PotPlayer / VLC.
- **PWA** — installable to the phone home screen.

---

## Requirements

- **Docker with the Compose plugin** (Docker Desktop, or `docker-compose` v2). Nothing else to install: `ffmpeg`, `ffprobe` and the frontend are all built into the image.
- Reachable ports:
  - `8090` TCP — web UI / API
  - `51413` TCP **and** UDP — BitTorrent (peers + DHT need both; see step 5)

---

## Deployment

Both methods are plain `docker compose`; pick by whether you want nginx in front:

| | Method A — single container | Method B — separated |
|---|---|---|
| Containers | 1 (app + embedded UI) | 2 (nginx serves the UI, app is API-only) |
| Choose it when… | first run, simplest path | you want TLS / reverse proxy / nginx features in front |

### Method A — single container (recommended for a first run)

#### 1. Get the code

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox/backend
```

The compose file and Dockerfile live in `backend/`; everything else is source.

#### 2. Configure

```bash
cp .env.example .env
```

Open `.env` and set at least your password:

```
MB_PASSWORD=change-me     # required
```

That's the only required change; everything else has sane defaults. The ones you'll likely touch:

| Variable | Default | Why |
| --- | --- | --- |
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | host port for the web UI |
| `HOST_DATA_DIR` | `./data` | where the database lives on the host |
| `HOST_DOWNLOAD_DIR` | `./downloads` | where finished downloads land |
| `HOST_CACHE_DIR` | `./cache` | HLS temp segments |
| `MB_ALLOW_NO_AUTH` | `false` | skip login (trusted LAN only) |

#### 3. Build and start

```bash
docker compose -f docker-compose.yml up -d --build
```

(You are already in `backend/`, so plain `docker compose up -d --build` works too — Compose picks up `docker-compose.yml` automatically.)

`docker-compose.yml` is the single file that builds, starts and wires everything:

```yaml
services:
  magnetbox:
    build: .                                    # multi-stage build via Dockerfile
    image: magnetbox
    ports:                                      # host ports → container
      - "${MB_PORT:-8090}:8090/tcp"             # web UI / API
      - "${MB_TORRENT_PORT:-51413}:51413/tcp"   # BitTorrent TCP
      - "${MB_TORRENT_PORT:-51413}:51413/udp"  # BitTorrent UDP (DHT / peers)
    volumes:                                   # host dirs (from .env) → container paths
      - "${HOST_DATA_DIR:-./data}:/data"                    # database / keys / cache
      - "${HOST_DOWNLOAD_DIR:-./downloads}:/downloads"     # finished downloads
      - "${HOST_CACHE_DIR:-./cache}:/cache"                # HLS temp segments
```

Running the command does, in order:

1. **Frontend build** — installs the React/Vite deps and compiles the UI.
2. **Backend build** — compiles the static Go binary (CGO off) with the frontend embedded via `go:embed`.
3. **Runtime image** — minimal `alpine` + `ffmpeg`/`ffprobe` + the binary.
4. **Start** — creates the container with the ports and volumes above, waits for `/api/ready`.

The first build pulls base images and npm/Go modules, so expect a few minutes; later builds only rebuild changed layers. To run again later without rebuilding: `docker compose up -d`.

#### 4. Open it

Browse to `http://<your-host-ip>:8090` and log in with the username/password from `.env`.

#### 5. Open the BitTorrent port

Peers and DHT need **both TCP and UDP on 51413**:

- Router/NAT in the path → forward host `51413` TCP+UDP, **or**
- set `MB_UPNP=true` in `.env` and let the app map the port itself (works on most home routers).

Without this, downloads still work via trackers/HTTP, but peer connectivity is limited.

### Method B — separated frontend / backend (one frontend image + one API image)

Two images, both built by Compose — no Node.js needed on the host:

- **frontend image** (`Dockerfile.frontend`) — multi-stage: a `node` stage compiles the React UI, an `nginx` stage packages it into one image. nginx serves the UI as static files and proxies `/api`, `/webdav/` and `/stream/` to the backend. The backend address is **not baked into the image**: the nginx config is a template, rendered at container start from `BACKEND_HOST` / `BACKEND_PORT`, so the same image can front any backend — the one in this compose file, or one running elsewhere.
- **backend image** (`Dockerfile`) — the Go binary (API + download engine), internal port `18090`.

```
browser ──:8090──▶ frontend image (nginx + built UI)
                    ├─ static files
                    └─ proxy /api /webdav /stream ──▶ ${BACKEND_HOST}:${BACKEND_PORT}   (default magnetbox:18090)
```

#### 1. Get the code & configure

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox/backend
cp .env.example .env
# edit .env: at least MB_PASSWORD=...
```

#### 2. Build the two images (each separately), then start

Backend image — the Go binary (API + download engine):

```bash
docker compose -f docker-compose.separated.yml build magnetbox
```

Frontend image — nginx + the built UI:

```bash
docker compose -f docker-compose.separated.yml build frontend
```

Then start both:

```bash
docker compose -f docker-compose.separated.yml up -d
```

What each build produces:

1. **`magnetbox` image** — the multi-stage Dockerfile compiles the Go binary (the embedded UI copy is unused in this mode; Docker layer cache skips it when unchanged).
2. **`frontend` image** — the `node` stage installs the React/Vite deps and compiles the UI; the `nginx` stage packs it into the final image.

`up -d` then starts `magnetbox` (internal port `18090`, not published to the host, volumes mounted) and `frontend` (host port `8090`; renders its nginx config with `BACKEND_HOST=magnetbox`, `BACKEND_PORT=18090` and starts serving + proxying).

The first build pulls base images and npm/Go modules, so expect a few minutes; later builds only rebuild the changed image.

#### 3. Open it

Browse to `http://<your-host-ip>:8090` and log in — same credentials as Method A.

#### 4. Open the BitTorrent port

Same as Method A step 5: forward host `51413` TCP+UDP, or set `MB_UPNP=true`. In this mode the backend container publishes the port directly.

**Pointing the frontend at a different backend** — set `BACKEND_HOST` / `BACKEND_PORT` in the `frontend` service's environment (e.g. `192.168.1.50` / `18090` for a backend on another machine). The nginx config is re-rendered at every start, so changes apply on `docker compose up -d`.

---

## Where your data lives

Identical for both methods:

| In container | On host (default) | Contents |
| --- | --- | --- |
| `/data` | `./data` | SQLite DB, session secret, torrent cache |
| `/downloads` | `./downloads` | finished downloads |
| `/cache` | `./cache` | HLS temp segments (auto-cleaned, cap `MB_CACHE_MAX_GB`) |

Change the host side with `HOST_*_DIR` in `.env` — point them at NAS shares if you like. The containers are disposable: everything lives in these host directories, so you can upgrade or re-deploy freely.

## Everyday commands

Method A:

| Command | What it does |
| --- | --- |
| `docker compose ps` | is it running? |
| `docker compose logs -f` | follow logs |
| `docker compose restart` | restart the app |
| `docker compose stop` | stop (data stays) |
| `docker compose down` | stop and remove the container (data stays) |

Method B: add `-f docker-compose.separated.yml` to the same commands, e.g. `docker compose -f docker-compose.separated.yml logs -f`.

**Upgrade to a new version:**

```bash
git pull
docker compose up -d --build            # Method A
docker compose -f docker-compose.separated.yml up -d --build   # Method B
```

Compose rebuilds the image(s) and recreates the container(s); your `.env` and host directories are untouched.

---

## Configuration

All settings are `MB_`-prefixed environment variables, validated at startup — a bad config fails fast instead of crashing mid-download. The full list lives in [`.env.example`](.env.example); the common ones:

| Variable | Default | Description |
| --- | --- | --- |
| `MB_PASSWORD` | — (required) | login password; skippable when `MB_ALLOW_NO_AUTH=true` |
| `MB_USERNAME` | `admin` | login username |
| `MB_PORT` | `8090` | web UI / API port |
| `MB_DOWNLOAD_DIR` | `/downloads` | download root (inside the container) |
| `MB_DATA_DIR` | `/data` | SQLite DB, keys, torrent cache |
| `MB_CACHE_DIR` | `/cache` | HLS temp segments |
| `MB_TORRENT_PORT` | `51413` | BT listen port (TCP+UDP) |
| `MB_TRACKERS` | built-in public list | comma-separated; an **explicitly empty value disables all trackers** |
| `MB_DHT` / `MB_UPNP` | `true` / `true` | DHT and router auto port-mapping |
| `MB_DISABLE_IPV6` | `true` | torrent client uses IPv4 only. Most NAS boxes have an IPv6 default route that can't actually egress; leaving it on makes DHT fail entirely |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0` (unlimited) | accepts `0`, `10MiB/s`, `500KB/s`, `100Mbps` |
| `MB_SEED_RATIO` | `0` | stop seeding after reaching the ratio; `0` = seed forever |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP direct-link range concurrency (1–64) |
| `MB_ALLOW_TRANSCODE` | `false` | allow video re-encoding (CPU heavy, off by default) |
| `MB_STREAM_HEVC` | `true` | allow HEVC direct remux to the browser |
| `MB_HLS_TIME` | `4` | HLS segment duration (seconds) |
| `MB_READAHEAD` | `8388608` | playback read-ahead bytes |
| `MB_CACHE_MAX_GB` | `20` | HLS cache cap (GB) |
| `MB_TRASH_TTL_DAYS` | `7` | recycle-bin retention (1–3650), expired items auto-purged |
| `MB_UPLOAD_MAX` | `4GiB` | per-file upload cap (`500MiB` etc.) |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | empty | Samba server + credentials; enables `smb://` links |
| `MB_SAMBA_SHARES` | empty | comma-separated share names, e.g. `media,backup` |
| `MB_SECRET` | auto-generated | cookie signing key; written to `MB_DATA_DIR/secret.key` when empty |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | log level and format (`json`/`text`) |
| `MB_LOG_FILE` | empty | optional: also write logs to this file (10 MiB rotation, 3 backups) |
| `MB_BT_LOG_LEVEL` | `warn` | torrent engine's own log level |
| `MB_EXIT_AFTER` | `0` | graceful timed shutdown (tests/one-shot; `0` disables) |

---

## Usage

1. **Add a task** — "New task" on the home page: paste a `magnet:` link, a `.torrent` direct link, a plain `http(s)` URL, or upload a local `.torrent` file. BT tasks allow per-file selection once metadata arrives.
2. **Stream it** — press "Play" on a file; the browser picks direct or HLS from the probe result. The player panel shows whether transcoding is active and why.
3. **Throttle** — per-task up/down limits in the task row; global limits, DHT/UPnP toggles and runtime info under "System".
4. **Seed** — completed tasks keep seeding by default; set a ratio cap in the task details to stop automatically.
5. **Manage the library** — folders, move, recycle bin; restore or purge; copy or re-download from history.
6. **Local playback** — copy `smb://` / `potplayer://` links or download a `.strm`; the player can also hit `/webdav/` with the same credentials.
7. **Upload** — drag local media onto the server, into an existing or new folder.
8. **Phone** — open the site → menu → "Add to home screen"; runs as a fullscreen PWA.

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
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | history list / delete / clear |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | folder list / create / move |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | playback links / `.strm` / Samba info |
| `POST` | `/api/upload` | multipart file upload |
| `GET` `PROPFIND` | `/webdav/` | read-only WebDAV (Basic auth) |

`/internal/stream/{id}/{idx}/raw` is loopback-only for local `ffmpeg`/`ffprobe`, token-checked and rejects non-loopback sources.

---

## Architecture

Interactive system diagram: **[docs/system.html](docs/system.html)** - open it in your browser for the full component and data-flow view.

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

## Troubleshooting

- **Port already in use** — something else owns 8090/51413; change `MB_PORT` (web) or stop the other service.
- **Downloads stall with 0 peers** — 51413 TCP+UDP not reachable from outside; do step 5 (or check from a device outside your LAN).
- **Login fails right after start** — check `MB_USERNAME`/`MB_PASSWORD` in `.env`; the file is read at `up`, so re-run `docker compose up -d` after editing it.
- **Method B: UI loads but API calls fail** — the frontend can't reach the backend; check `BACKEND_HOST` / `BACKEND_PORT` in the `frontend` service (must be reachable from the frontend container — the compose service name `magnetbox` works).
- **HEVC/4K won't play** — the codec or browser can't direct-play; the app falls back to HLS automatically, or set `MB_ALLOW_TRANSCODE=true` for exotic codecs (CPU cost).
- **First HLS play is slow** — one-time `ffprobe` probe + first segment (~0.2–1s); subsequent plays are instant.

---

## Known limitations

- Video re-encoding is off by default; exotic codecs (VP8/WMV/RMVB video tracks) need `MB_ALLOW_TRANSCODE=true` and will burn CPU.
- HLS is real-time remuxing; first play has ~0.2–1s of probe + segment latency.
- Single-instance design: the database and task state live locally; multi-node sharing is not supported yet.
