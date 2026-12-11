# MagnetBox

一个自托管的下载器：磁力链接、BT 种子和 HTTP 直链共用一个队列，视频支持边下边看，文件没下载完就能播放。单个 Go 二进制内嵌 React 前端，提供两种 Docker Compose 部署方式：单容器，或 nginx 前置的前后端分离。

[English](README.md) · 版本 `0.1.25` · Go 1.27 · React 19 + Vite

交互式架构图见 [docs/system.html](docs/system.html)，用浏览器打开即可查看完整组件与数据流。

## 目录

- [功能](#功能)
- [部署](#部署)
- [数据目录](#数据目录)
- [日常命令](#日常命令)
- [配置](#配置)
- [使用](#使用)
- [API](#api)
- [架构](#架构)
- [二次开发](#二次开发)
- [常见问题](#常见问题)
- [已知限制](#已知限制)

## 功能

- **三种输入，同一个队列**：`magnet:` 链接、`.torrent` 文件或直链、HTTP(S) 直链，控制方式一致。
- **边下边看**：`ffprobe` 探测编码后自动选播放路径。MP4、WebM 等浏览器原生格式走 HTTP Range 直出；MKV、AVI、TS 等容器用 `ffmpeg -c copy` 实时转封装为 HLS。播放直接读未完成文件，不受下载进度阻挡。
- **文件选择**：种子内文件按需勾选，下载途中可追加。
- **HTTP 多连接**：直链自动分片（默认 8 连接）、断点续传、自定义请求头（可带 Cookie 和 Referer）。
- **实时进度**：WebSocket 推送任务快照和上下行速度，前端零轮询。
- **限速与队列**：全局和单任务上下行限速、暂停恢复、失败重试。
- **鉴权与安全**：Cookie Session（HttpOnly）加 CSRF、登录限流、安全响应头、Loopback 专用 ffmpeg 端点、路径穿越校验。登录账号和密码可在「系统设置」中随时修改。
- **资源库管理**：文件夹、移动、回收站（默认 7 天自动清理）、下载历史、一键重新下载。
- **文件上传**：分片流式上传本地影视资源，断网自动续传，默认不限制单个文件大小。
- **本地播放**：桌面端保留 `smb://` 与 `potplayer://` 链接；移动端新增 MX Player、MX Player Pro 和 Android 系统播放器调用；另提供 `.strm` 文件与只读 WebDAV 服务（`/webdav/`，Basic 鉴权），供 PotPlayer 和 VLC 使用。
- **可选出站代理**：HTTP(S) 下载、HTTP Tracker 和搜索默认直连。在「系统设置」中打开开关并填写一个 HTTP/HTTPS/SOCKS5 代理即可统一走代理；不依赖 xray，也不读取 `HTTP_PROXY` 环境变量。
- **系统设置**：登录账号密码、代理开关与地址，以及原有运行时信息集中在一页。
- **PWA**：可安装到手机桌面。

## 部署

预构建镜像已在 Docker Hub 发布：`ienah/magnetbox`、`ienah/magnetbox-frontend`。两种部署方式：

| | 方案 A：单容器 | 方案 B：前后端分离 |
|---|---|---|
| 容器数 | 1（应用加内嵌 UI） | 2（nginx 提供 UI，应用只做 API） |
| 适合 | 首次部署，路径最短 | 需要 TLS、反向代理等 nginx 能力 |

### 前置要求

- Docker（含 Compose 插件）：`docker compose` v2。`ffmpeg`、`ffprobe` 和前端都已打进镜像，无需额外安装。
- 需要放行的端口：`8090`/TCP（Web UI 与 API）；`51413`/TCP 与 UDP（BitTorrent 对端与 DHT，两者都要）。

### 方案 A：单容器（推荐）

**1. 获取代码**

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox
```

**2. 配置**

```bash
cp backend/.env.example .env
```

打开 `.env`，至少设置密码：

```dotenv
MB_PASSWORD=change-me    # 初始密码
```

这是首次启动的初始密码。登录后可在「系统设置」中修改用户名、密码和可选的下载代理；之后数据库中的值优先于 `.env`。

其余项都有默认值，常用的几个：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MB_USERNAME` | `admin` | 登录用户名 |
| `MB_PORT` | `8090` | Web UI 的宿主端口 |
| `HOST_DATA_DIR` | `./data` | 数据库所在的宿主目录 |
| `HOST_DOWNLOAD_DIR` | `./downloads` | 下载文件落地目录 |
| `HOST_CACHE_DIR` | `./cache` | HLS 临时片段目录 |
| `MB_ALLOW_NO_AUTH` | `false` | 跳过登录，仅限可信内网 |

**3. 启动**

```bash
docker compose pull
docker compose up -d
```

Compose 会自动读取当前目录的 `docker-compose.yml`。预构建镜像包含编译好的二进制、内嵌前端和 `ffmpeg`/`ffprobe`。

**4. 访问**

浏览器打开 `http://<你的主机IP>:8090`，用 `.env` 里的初始账号密码登录；之后可在「系统设置」中随时修改。

**5. 放行 BitTorrent 端口**

对端和 DHT 需要 `51413` 的 TCP 与 UDP 都可达：

- 路径上有路由器或 NAT：转发宿主 `51413` 的 TCP 和 UDP；
- 或在 `.env` 设 `MB_UPNP=true`，让应用自动映射端口（多数家用路由器可用）。

不放行也能用 Tracker 和 HTTP 下载，但对等连接会受限。

### 方案 B：前后端分离

需要 TLS、反向代理或 nginx 前置功能时选这个。两个容器：nginx 提供 UI，Go 二进制只做 API。

**1. 启动后端**

```bash
cd backend
cp .env.example .env   # 至少设置 MB_USERNAME / MB_PASSWORD
docker compose pull
docker compose up -d
```

**2. 启动前端**

```bash
cd ../frontend
docker compose pull
docker compose up -d
```

两个容器都接入共享的 `magnetbox-net` 网络，前端用服务名 `magnetbox:8090` 直连后端。

**3. 放行 BT 端口**

同方案 A 第 5 步：转发 `51413` 的 TCP 和 UDP，或在 `backend/.env` 设 `MB_UPNP=true`。

### 可选：从源码构建

如果想改代码，从源码构建而不是用预构建镜像：

```bash
# 方案 A（单容器，从源码编译前端和后端）
docker compose up -d --build

# 方案 B（分离）
cd backend && docker compose up -d --build
cd ../frontend && docker compose up -d --build
```

多阶段构建依次完成：React UI 编译（node 阶段）、Go 二进制编译（golang 阶段，经 `go:embed` 嵌入前端）、alpine 运行时镜像打包（含 `ffmpeg`/`ffprobe`）。

### 可选：国外资源的出站代理

HTTP(S) 下载本身不依赖任何代理。若部分站点在当前网络不可达，在「系统设置」中打开代理开关并填写地址（如 `http://127.0.0.1:7890`、`https://proxy:8443`、`socks5://proxy:1080`）即可。该设置统一作用于 HTTP(S) 下载、HTTP Tracker 通告和搜索，修改后立即生效，无需重启。关闭时直连；开启时以配置的代理为准，失败会直接报错，不会静默回退直连。

首次启动也可以用环境变量初始化：

```dotenv
MB_PROXY_ENABLED=true
MB_PROXY_URL=http://127.0.0.1:7890
```

`backend/xray/` 仍作为一种可选的代理来源保留（geo 分流：国内直连，国外走 VLESS）。需要时再启动：

```bash
cd backend/xray
docker compose up -d
```

它在共享的 `magnetbox-net` 网络上提供 `1080` 的 SOCKS5 入站和 `8118` 的 HTTP 入站。把下载代理指向其中任意一个即可，例如 `MB_PROXY_URL=http://xray:8118`（也可直接填在「系统设置」里）。

BitTorrent 的**对端连接**是另一套配置：若也希望 peer 走代理，设置 `MB_TORRENT_SOCKS5=xray:1080`。HTTP(S) 下载不依赖 xray，也不读取 `HTTP_PROXY` / `HTTPS_PROXY`。

挂载自己的 `config.json`（含 VLESS 凭据）；不要把凭据打进镜像。

## 数据目录

两种方案相同：

| 容器内 | 宿主（默认） | 内容 |
|---|---|---|
| `/data` | `./data` | SQLite 数据库、会话密钥、种子缓存 |
| `/downloads` | `./downloads` | 下载完成的文件 |
| `/cache` | `./cache` | HLS 临时片段，自动清理，上限 `MB_CACHE_MAX_GB` |

宿主路径用 `.env` 里的 `HOST_*_DIR` 修改，可以指向 NAS 共享目录。数据都在这些宿主目录里，容器可以随意销毁重建。

## 日常命令

方案 A，在项目根目录：

| 命令 | 作用 |
|---|---|
| `docker compose ps` | 查看运行状态 |
| `docker compose logs -f` | 跟随日志 |
| `docker compose restart` | 重启应用 |
| `docker compose stop` | 停止，数据保留 |
| `docker compose down` | 停止并删除容器，数据保留 |

方案 B，在 `backend/` 和 `frontend/` 分别执行；进入要操作的容器所在目录。

升级到新版本：

```bash
git pull
docker compose pull
docker compose up -d
```

Compose 拉取新镜像并重建容器。`.env` 和宿主目录不受影响。

## 配置

所有配置都是 `MB_` 前缀的环境变量，启动时校验：配置错误立即失败，而不是下载到一半才崩。登录账号和下载代理是初始值，也可在「系统设置」中修改并持久化到 SQLite。完整清单见 [`backend/.env.example`](backend/.env.example)，常用项：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MB_PASSWORD` | 无（首次启动必填） | 初始登录密码；可在「系统设置」修改，之后保存在 SQLite 中 |
| `MB_USERNAME` | `admin` | 初始登录用户名 |
| `MB_PORT` | `8090` | Web UI / API 端口 |
| `MB_DOWNLOAD_DIR` | `/downloads` | 下载根目录（容器内） |
| `MB_DATA_DIR` | `/data` | SQLite 数据库、密钥、种子缓存 |
| `MB_CACHE_DIR` | `/cache` | HLS 临时片段 |
| `MB_TORRENT_PORT` | `51413` | BT 监听端口（TCP+UDP） |
| `MB_PROXY_ENABLED` / `MB_PROXY_URL` | `false` / 空 | HTTP(S) 下载、Tracker、搜索的出站代理；用于初始化「系统设置」中的值 |
| `MB_TORRENT_SOCKS5` | 空 | BT 对端连接可选的 SOCKS5 代理（如 `xray:1080`），与下载代理相互独立 |
| `MB_TRACKERS` | 内置公共列表 | 逗号分隔；显式设为空串表示禁用全部 Tracker |
| `MB_DHT` / `MB_UPNP` | `true` / `true` | DHT 与路由器自动端口映射 |
| `MB_DISABLE_IPV6` | `true` | BT 客户端仅用 IPv4。多数 NAS 有无法出网的 IPv6 默认路由，不禁用会导致 DHT 全部失败 |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0`（不限） | 支持 `0`、`10MiB/s`、`500KB/s`、`100Mbps` 等写法 |
| `MB_SEED_RATIO` | `0` | 分享率达标后停止做种；`0` 为一直做种 |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP 直链分片并发数（1–64） |
| `MB_ALLOW_TRANSCODE` | `false` | 是否允许视频重编码（CPU 占用高，默认关） |
| `MB_STREAM_HEVC` | `true` | 是否允许 HEVC 直接封装下发给浏览器 |
| `MB_HLS_TIME` | `4` | HLS 分片时长（秒） |
| `MB_READAHEAD` | `8388608` | 播放预读字节数 |
| `MB_CACHE_MAX_GB` | `20` | HLS 缓存上限（GB） |
| `MB_TRASH_TTL_DAYS` | `7` | 回收站保留天数（1–3650），过期自动清理 |
| `MB_UPLOAD_MAX` | `0` | 单个上传文件大小上限；`0` 表示不限制（支持 `500MiB` 等写法） |
| `MB_UPLOAD_RATE` | `0`（不限） | 单客户端 HTTP 上传限速，支持 `10MiB/s` 等写法；`0` 表示不限 |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | 空 | Samba 服务器与凭据；配置后生成 `smb://` 链接 |
| `MB_SAMBA_SHARES` | 空 | 逗号分隔的共享名，如 `media,backup` |
| `MB_SECRET` | 自动生成 | Cookie 签名密钥；留空则写入 `MB_DATA_DIR/secret.key` |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | 日志级别与格式（`json`/`text`） |
| `MB_LOG_FILE` | `/var/log/magnetbox/magnetbox.log` | 可选：同时把日志写入该文件（10 MiB 轮转，保留 3 份） |
| `MB_BT_LOG_LEVEL` | `warn` | BT 引擎自身日志级别 |
| `MB_EXIT_AFTER` | `0` | 定时优雅退出（测试/一次性任务；`0` 禁用） |

## 使用

1. **添加任务**：首页「新建任务」，粘贴 `magnet:` 链接、`.torrent` 直链、HTTP(S) URL，或上传本地 `.torrent` 文件。BT 任务在元数据就绪后可选文件。
2. **在线播放**：在文件上点「播放」，浏览器按探测结果自动选直出或 HLS。播放面板显示是否转码及原因。
3. **限速与配置**：任务行内单独设上下行；全局限速在顶部限速弹窗中设置。DHT/UPnP 信息、登录账号密码和可选的下载代理在「系统设置」页。
4. **做种**：下载完成后默认继续做种；任务详情里设分享率上限可自动停止。
5. **资源管理**：文件夹、移动、回收站；恢复或清空；从历史复制或重新下载。
6. **本地播放**：桌面端复制 `smb://` / `potplayer://` 链接或下载 `.strm`；手机端播放器面板提供 MX Player、MX Player Pro 和 Android 系统播放器。所有播放器都可使用同一账号访问 `/webdav/`。
7. **上传**：把本地资源拖到服务器，选择已有或新建目录。
8. **手机**：打开站点，进入菜单，点「添加到主屏幕」，全屏 PWA 运行。

## API

所有 `/api/*`（除登录与健康探针）需要登录 Cookie。JSON 错误统一为 `{"error": {...}}`。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/health` `/api/ready` | 存活 / 就绪探针 |
| `POST` | `/api/auth/login` `DELETE /api/auth/logout` | 登录 / 登出 |
| `GET` | `/api/auth/me` | 当前用户 |
| `GET` | `/api/ws` | WebSocket 实时进度 |
| `GET` `POST` | `/api/tasks` | 列出 / 新建任务 |
| `GET` `DELETE` | `/api/tasks/{id}?files=true` | 任务详情 / 删除（`files=true` 连文件一起删） |
| `POST` | `/api/tasks/{id}/pause` `/resume` | 暂停 / 恢复 |
| `PUT` | `/api/tasks/{id}/files` `/ratio` | 选择文件 / 分享率上限 |
| `GET` | `/api/tasks/{id}/files/{idx}/media` `/raw` | 媒体信息 / Range 原始字节流 |
| `POST` | `/api/tasks/{id}/files/{idx}/hls` | 开启 HLS 播放会话 |
| `POST` `DELETE` | `/api/stream/{sid}/ping` `/api/stream/{sid}` | 保活 / 关闭会话 |
| `GET` | `/api/stream/{sid}/{name}` | HLS playlist / 分片 |
| `GET` `PUT` | `/api/system/info` `/api/system/limits` | 系统信息 / 全局限速 |
| `GET` `PUT` | `/api/system/settings` | 运行时登录凭据与下载代理设置 |
| `GET` | `/api/library` | 已完成资源 |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | 回收站列表 / 删除 / 彻底删除 |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | 恢复 / 清空 |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | 历史列表 / 删除 / 清空 |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | 文件夹列表 / 新建 / 移动 |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | 播放链接 / `.strm` / Samba 信息 |
| `POST` | `/api/upload` | multipart 文件上传（兼容旧客户端） |
| `POST` `HEAD` `PATCH` `DELETE` | `/api/upload/session` `/api/upload/session/{id}` | 分片续传会话：创建 / 查询偏移 / 追加分片 / 放弃 |
| `POST` | `/api/upload/session/{id}/finish` | 分片上传完成后落盘 |
| `GET` `PROPFIND` | `/webdav/` | 只读 WebDAV（Basic 鉴权） |

`/internal/stream/{id}/{idx}/raw` 仅供本机 `ffmpeg`/`ffprobe` 使用，带 token 校验且拒绝非 Loopback 来源。

## 架构

```text
cmd/magnetbox          启动、优雅停机
internal/config        环境变量配置与校验
internal/apperr        类型化错误 → HTTP 状态映射
internal/store         SQLite 持久化（modernc.org/sqlite，纯 Go 无 CGO）
  ├─ tasks             任务 / 文件 / 选择状态
  ├─ auth              Session
  └─ settings          账号与代理等键值设置
internal/settings      运行时可修改的设置（账号、代理），同步写入 SQLite
internal/netx          出站代理 Transport（直连 / HTTP / SOCKS5）与拨号器
internal/engine        下载引擎
  ├─ manager           任务生命周期、恢复、限速、WebSocket 广播
  ├─ bt                BitTorrent（anacrolix/torrent）、元数据、文件选择
  ├─ httpdl            HTTP 多连接分段下载
  ├─ uri               magnet / 直链 / .torrent 识别
  └─ streamable        统一的可 Range 读取文件抽象
internal/stream        播放决策与 HLS
  ├─ probe             ffprobe 探测
  ├─ decision          浏览器兼容性 → direct/hls/unsupported
  ├─ service          HLS 会话管理、保活、TTL 清理
  └─ raw               HTTP Range 直出
internal/api           chi 路由、鉴权、限流、错误响应、WebSocket
internal/webui         go:embed 内嵌前端
web/                   React + TypeScript + Vite 前端源码
tools/mktorrent        生成测试种子
tools/genicons         生成 PWA 图标
```

播放链路：浏览器 → `POST .../hls` → `ffprobe` 探测编码 → 需要时 `ffmpeg` 从 `File.NewReader()`（边下边读）转封装为 fMP4/HLS → 浏览器 `hls.js` 拉流。`direct` 模式下浏览器 `<video>` 经 Range 请求直接读未完成文件。

## 二次开发

- **改前端**：在 `web/src/` 下修改，跑 `cd web && npm run dev`，Vite 把 `/api` 和 WebSocket 代理到本机 `:8090`；完成后 `npm run build` 重新生成内嵌资源，再重新编译 Go。
- **加下载协议**：实现 `internal/engine` 的 `streamable` 抽象（可 Range 读取加进度），在 `uri.go` 增加识别分支，在 `manager.go` 接入生命周期。
- **改播放策略**：`internal/stream/decision.go` 集中了浏览器兼容性判断；新增编码支持改这里的 map。
- **改存储**：`internal/store` 是唯一与 SQLite 交互的层，替换数据库不影响上层。

开发验证：

```bash
go test ./...                      # 单元测试
bash .run/rebuild.sh               # 构建 + vet + 测试 + 冒烟二进制
bash .run/smoke.sh                 # 31 项端到端冒烟（需本机 ffmpeg）
```

冒烟覆盖：HTTP 多连接下载与字节校验、BT 文件选择与暂停恢复、限速、WebSocket、Range 直出、HLS 端到端、鉴权与路径穿越与安全头、优雅停机。

## 常见问题

- **端口被占用**：`8090` 或 `51413` 被别的服务占了；改 `MB_PORT` 或停掉那个服务。
- **下载卡在 0 对端**：`51413` TCP+UDP 从外部不可达；按部署第 5 步在局域网外的设备上验证。
- **启动后登录失败**：使用 `.env` 中的 `MB_USERNAME` / `MB_PASSWORD` 初始值。若已在「系统设置」中修改，请使用新值；数据库中的值优先于 `.env`。
- **方案 B：页面能打开但接口报错**：前端连不上后端；检查 `frontend` 服务里的 `MAGNETBOX_API`，须从容器内可达，用 compose 服务名 `magnetbox:8090` 即可。
- **国外资源下载失败**：默认是直连。打开「系统设置」，启用代理并填写可用的 HTTP/HTTPS/SOCKS5 地址（或设置 `MB_PROXY_ENABLED` / `MB_PROXY_URL`）。`backend/xray/` 只是可选的代理来源，并非必需；下载不会读取 `HTTP_PROXY` / `HTTPS_PROXY`。
- **HEVC/4K 播不了**：编码或浏览器无法直出；应用自动回退 HLS，或设 `MB_ALLOW_TRANSCODE=true` 播冷门编码（CPU 开销）。
- **首次 HLS 播放慢**：一次性 `ffprobe` 探测加首个分片（约 0.2 到 1 秒），之后的播放即时。

## 已知限制

- 视频重编码默认关闭；冷门编码（VP8/WMV/RMVB 视频轨）需 `MB_ALLOW_TRANSCODE=true`，会占用 CPU。
- HLS 为实时转封装；首次播放有约 0.2 到 1 秒的探测与分片延迟。
- 单实例设计：数据库与任务状态在本机，暂不支持多节点共享。
