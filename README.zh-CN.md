# MagnetBox（中文文档）

> 这是中文文档，英文默认版见 [README.md](README.md)。

一个自托管的下载器：**磁力链接 / BT 种子 / 普通 HTTP 直链**统一下载，视频**边下边看**——文件没下完就能播放。提供「单二进制内嵌前端」与「前后端分离（nginx + 纯 API 后端）」两种部署形态，适合 NAS / Docker / 家庭局域网，代码分层清晰，便于二次改造。

> 当前版本：`0.1.x` · Go 1.27 · React 19 + Vite · 后端单元测试与 31 项端到端冒烟全部通过。

---

## 特性

- **磁力 / 种子下载**：基于 `anacrolix/torrent`，支持 DHT、UPnP、自定义 Tracker、做种与分享率限制。
- **文件选择**：种子内文件按需勾选，只下载选中的部分；下载途中可追加。
- **HTTP 多连接下载**：直链自动分片（默认 8 连接）、断点续传、自定义请求头（可带 Cookie/Referer）。
- **在线预览**：`ffprobe` 探测编码后自动选择最佳播放方式：
  - `direct` — MP4/WebM 等浏览器原生格式，走 HTTP Range 直接读取 BT/HTTP 未完成的文件；
  - `hls` — MKV/AVI/TS 等容器用 `ffmpeg -c copy` 实时转封装为 fMP4/HLS；仅当音频编码浏览器不支持时才转音频（AAC）；
  - `unsupported` — 需要视频重编码时，除非显式开启 `MB_ALLOW_TRANSCODE`，否则拒绝播放以避免 CPU 打满。
- **边下边播**：HLS 会话直接读取 torrent 的 `File.NewReader()`，播放进度不受下载完成度限制。
- **实时进度**：WebSocket 推送任务快照与上下行速度，前端零轮询。
- **限速与队列**：全局/单任务上下行限速、暂停/恢复、失败重试。
- **鉴权与安全**：Cookie Session（HttpOnly）+ CSRF 防护、登录限流、安全响应头、Loopback 专用的 ffmpeg 读取端点、路径穿越校验。
- **资源库管理**：已完成资源支持新建文件夹、移动到目录、删除到回收站；回收站默认保留 7 天（`MB_TRASH_TTL_DAYS` 可配置），支持恢复、彻底删除与一键清空，后台每分钟自动清理过期项。
- **历史下载**：记录已完成任务的名称与下载链接，可复制或一键重新下载。
- **文件上传**：支持 multipart 流式上传本地影视资源（默认单文件上限 4 GiB，`MB_UPLOAD_MAX` 可配置）到指定目录。
- **本地播放器**：可为任意资源生成 `smb://` 直链、`potplayer://` 协议链接、WebDAV 地址及 `.strm` 文件；内置只读 WebDAV 服务（Basic 鉴权，`/webdav/`）供 PotPlayer / VLC 直接播放。
- **PWA**：可安装到手机桌面，manifest + Service Worker + 图标齐备。
- **两种部署形态**：单二进制内嵌，或前后端分离（nginx 发前端 + 反代 API）。详见下文。

---

## 快速开始

### 方式 A：单二进制内嵌前端（首次部署推荐）

```bash
cp .env.example .env
# 必填：把 .env 里的 MB_PASSWORD 改成你自己的密码
docker compose up -d --build
```

打开 `http://<NAS-IP>:8090`，用 `.env` 里的账号密码登录。

- 容器内的 `/data`（数据库/密钥）、`/downloads`（下载文件）、`/cache`（HLS 临时片段）通过卷映射到宿主机，默认在项目同级的 `./data`、`./downloads`、`./cache`，可用 `.env` 里的 `HOST_*_DIR` 改到你的共享目录。
- BT 需要 `51413` 的 **TCP + UDP** 两个端口都放行（DHT/peer 用 UDP）。如果 NAS 在路由器后，建议开启 `MB_UPNP=true` 或手动做端口转发。
- 想完全跳过登录（仅限可信内网），把 `.env` 里 `MB_ALLOW_NO_AUTH=true`。

### 方式 B：前后端分离（nginx + 纯 API 后端）

适合需要 nginx 前置（TLS、反代、静态前端）的场景——生产环境 Swarm 节点上跑的就是这个形态：

```
┌─ nginx（对外 8090）──────────────┐
│  前端静态文件  /frontend          │
│  /api /webdav /stream → 反代     │
└──────────────┬───────────────────┘
               ▼
┌─ magnetbox（仅 API，内部 18090）─┐
│  下载引擎 · SQLite · HLS         │
└──────────────────────────────────┘
```

1. **构建后端二进制**（目标平台）：
   ```bash
   # 前端同样嵌入二进制：
   cd web && npm ci && npm run build && cd ..
   CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
     -ldflags "-s -w -X magnetbox/internal/config.Version=0.1.23" \
     -o magnetbox-linux-arm64 ./cmd/magnetbox
   ```
2. **打成精简镜像**（`Dockerfile.min` —— 独立构建，从不 `FROM` 上一版镜像，每版镜像可独立删除）：
   ```bash
   docker build -f Dockerfile.min -t magnetbox:0.1.23 .
   ```
3. **前端静态托管** —— 用 Vite 构建前端，把 `dist/`（`index.html`、`assets/`、图标）放到 nginx 挂载为 `/frontend` 的目录，连同 `frontend/config/nginx.conf` 一起。
4. **部署栈**：
   ```bash
   ./deploy.sh start     # docker stack deploy（swarm）
   ./deploy.sh status
   ./deploy.sh restart
   ```
   `swarm.docker-compose.yml` 在 overlay 网络定义了三个服务：`magnetbox`（API + BT）、`nginx`（UI + 反代），以及可选的 `xray` SOCKS 代理（供下载引擎走代理，`MB_TORRENT_SOCKS5`）。`deploy.sh` 会把 compose 文件经 `swarm_filter.py` 过滤掉 Swarm 不接受的键。

> 只有 Swarm 部署需要 `deploy.sh`；普通 `docker compose` 用户用方式 A 即可。

### 方式 C：本地二进制（开发）

前置条件：Go 1.27+、Node 22+、系统已装 `ffmpeg` / `ffprobe`。

```bash
# 1) 构建前端（输出到 internal/webui/dist）
cd web && npm ci && npm run build && cd ..

# 2) 构建后端（前端会被 go:embed 嵌入）
go build -ldflags "-X magnetbox/internal/config.Version=0.1.0" -o magnetbox ./cmd/magnetbox

# 3) 运行
MB_PASSWORD='你的密码' ./magnetbox
```

默认监听 `0.0.0.0:8090`。

---

## 配置

所有配置通过 `MB_` 前缀的环境变量传入，启动时校验，配置错误会立即失败而不是下载到一半才崩。完整清单见 [`.env.example`](.env.example)，常用项：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MB_PASSWORD` | 无（必填） | 登录密码；`MB_ALLOW_NO_AUTH=true` 时可省略 |
| `MB_USERNAME` | `admin` | 登录用户名 |
| `MB_PORT` | `8090` | Web UI / API 端口 |
| `MB_DOWNLOAD_DIR` | `./downloads` | 下载文件根目录 |
| `MB_DATA_DIR` | `./data` | SQLite 数据库、密钥、种子缓存 |
| `MB_CACHE_DIR` | `./cache` | HLS 临时片段 |
| `MB_TORRENT_PORT` | `51413` | BT 监听端口（TCP+UDP） |
| `MB_TRACKERS` | 内置公共列表 | 逗号分隔；**显式设为空串表示禁用全部 Tracker** |
| `MB_DHT` / `MB_UPNP` | `true` / `true` | DHT 与路由器自动端口映射 |
| `MB_DISABLE_IPV6` | `true` | BT 客户端仅用 IPv4。多数 NAS 有 IPv6 默认路由但无法出网，不禁用会导致 DHT 全部失败；有真实 IPv6 时设为 `false` |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0`（不限） | 支持 `0`、`10MiB/s`、`500KB/s`、`100Mbps` 等写法 |
| `MB_SEED_RATIO` | `0` | 分享率达标后停止做种；`0` 为一直做种 |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP 直链分片并发数（1–64） |
| `MB_ALLOW_TRANSCODE` | `false` | 是否允许视频重编码（CPU 占用高，默认关） |
| `MB_STREAM_HEVC` | `true` | 是否允许 HEVC 直接封装下发给浏览器 |
| `MB_HLS_TIME` | `4` | HLS 分片时长（秒） |
| `MB_READAHEAD` | `8388608` | 播放预读字节数 |
| `MB_CACHE_MAX_GB` | `20` | HLS 缓存上限（GB） |
| `MB_TRASH_TTL_DAYS` | `7` | 回收站保留天数（1–3650），过期后后台自动物理删除 |
| `MB_UPLOAD_MAX` | `4GiB` | 单个上传文件大小上限，支持 `500MiB` 等写法 |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | 空 | Samba 服务器地址与凭据；配置后「本地播放」会生成 `smb://` 直链 |
| `MB_SAMBA_SHARES` | 空 | 逗号分隔的共享名，例如 `media,backup` |
| `MB_SECRET` | 自动生成 | Cookie 签名密钥；留空则写入 `MB_DATA_DIR/secret.key` |
| `MB_TORRENT_SOCKS5` | 空 | 下载引擎走 SOCKS 代理（例如自带的 xray 服务） |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | 日志级别与格式（`json`/`text`） |
| `MB_LOG_FILE` | 空 | 可选：同时把日志写入该文件（10 MiB 轮转，保留 3 份） |
| `MB_BT_LOG_LEVEL` | `warn` | BT 引擎自身日志级别 |
| `MB_EXIT_AFTER` | `0` | 定时优雅退出（测试/一次性任务用，`0` 禁用） |

---

## 使用

1. **添加任务**：首页点「新建任务」，粘贴 `magnet:` 链接、`.torrent` 直链、普通 `http(s)` 直链，或上传本地 `.torrent` 文件。BT 任务在元数据就绪后可选择要下载的文件。
2. **在线预览**：在任务的文件列表里点「播放」。浏览器会按探测结果自动选择直出或 HLS；HLS 会话用 `hls.js` 播放，播放面板可查看是否转码及原因。
3. **限速**：任务行操作里可单独设上下行；顶栏「系统」可设全局限速、开关 DHT/UPnP、查看版本与运行时信息。
4. **做种**：下载完成后默认继续做种；在任务详情里设置分享率上限可自动停止。
5. **资源管理**：在「已完成资源」可新建文件夹、移动到目录、删除到回收站；「回收站」可恢复或彻底删除，「历史下载」可复制或重新下载链接。
6. **本地播放**：在资源卡片点「本地播放」，复制 `smb://` / `potplayer://` 链接，或下载 `.strm` 文件用 PotPlayer 打开；播放器也可直接访问 `/webdav/`（使用与 Web UI 相同的账号密码）。
7. **上传文件**：在「文件上传」拖拽本地资源到服务器，可选择已有目录或新建目录。
8. **手机安装**：浏览器打开站点 → 菜单「添加到主屏幕」，即可作为 PWA 全屏使用。

---

## API

所有 `/api/*`（除登录与健康检查）需要登录 Cookie。JSON 错误统一为 `{"error": {...}}`。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/health` `/api/ready` | 存活 / 就绪探针 |
| `POST` | `/api/auth/login` `DELETE /api/auth/logout` | 登录 / 登出 |
| `GET` | `/api/auth/me` | 当前用户 |
| `GET` | `/api/ws` | WebSocket 实时进度 |
| `GET` `POST` | `/api/tasks` | 列出 / 新建任务 |
| `GET` `DELETE` | `/api/tasks/{id}?files=true` | 任务详情 / 删除（`files=true` 连文件一起删） |
| `POST` | `/api/tasks/{id}/pause` `/resume` | 暂停 / 恢复 |
| `PUT` | `/api/tasks/{id}/files` `/ratio` | 选择文件 / 设置分享率 |
| `GET` | `/api/tasks/{id}/files/{idx}/media` `/raw` | 媒体信息 / Range 原始字节流 |
| `POST` | `/api/tasks/{id}/files/{idx}/hls` | 开启 HLS 播放会话 |
| `POST` `DELETE` | `/api/stream/{sid}/ping` `/api/stream/{sid}` | 保活 / 关闭 HLS 会话 |
| `GET` | `/api/stream/{sid}/{name}` | HLS playlist / 分片 |
| `GET` `PUT` | `/api/system/info` `/api/system/limits` | 系统信息 / 全局限速 |
| `GET` | `/api/library` | 已完成资源列表 |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | 回收站列表 / 删除到回收站 / 彻底删除 |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | 恢复 / 清空回收站 |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | 下载历史列表 / 删除记录 / 清空 |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | 文件夹列表 / 新建 / 移动 |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | 播放链接 / `.strm` / Samba 信息 |
| `POST` | `/api/upload` | multipart 文件上传 |
| `GET` `PROPFIND` | `/webdav/` | 只读 WebDAV（Basic 鉴权） |

`/internal/stream/{id}/{idx}/raw` 仅供本机 `ffmpeg`/`ffprobe` 使用，带 token 校验且拒绝非 Loopback 来源。

---

## 架构

交互式系统结构图：**[docs/system.html](docs/system.html)** - 用浏览器打开可查看完整组件与数据流。

```
cmd/magnetbox          启动、优雅停机
internal/config        环境变量配置与校验
internal/apperr        类型化错误 → HTTP 状态映射
internal/store         SQLite 持久化（modernc.org/sqlite，纯 Go 无 CGO）
  ├─ tasks              任务 / 文件 / 选择状态
  └─ auth               Session
internal/engine        下载引擎
  ├─ manager           任务生命周期、恢复、限速、WebSocket 广播
  ├─ bt                 BitTorrent（anacrolix/torrent）、元数据、文件选择
  ├─ httpdl             HTTP 多连接分段下载
  ├─ uri                magnet / 直链 / .torrent 识别
  └─ streamable         统一的可 Range 读取文件抽象
internal/stream        播放决策与 HLS
  ├─ probe              ffprobe 探测
  ├─ decision           浏览器兼容性 → direct/hls/unsupported
  ├─ service            HLS 会话管理、保活、TTL 清理
  └─ raw                HTTP Range 直出
internal/api           chi 路由、鉴权、限流、错误响应、WebSocket
internal/webui         go:embed 内嵌前端
web/                   React + TypeScript + Vite 前端源码
tools/mktorrent        生成测试种子
tools/genicons         生成 PWA 图标
```

**播放链路**：浏览器 → `POST .../hls` → 服务用 `ffprobe` 探测编码 → 需要时启动 `ffmpeg` 从 `File.NewReader()`（边下边读）转封装为 fMP4/HLS → 浏览器 `hls.js` 拉流。`direct` 模式则完全由浏览器的 `<video>` 通过 Range 请求读取未完成文件。

**部署文件**（方式 B）：

```
Dockerfile.min                 预编译二进制的精简运行时镜像
swarm.docker-compose.yml       Swarm 栈：magnetbox + nginx + xray
swarm_filter.py                过滤 Swarm 不接受的 compose 键
deploy.sh                      栈启动/停止/重启脚本
frontend/config/nginx.conf      nginx 站点配置（静态 UI + API 反代）
```

---

## 二次开发

- **改前端**：`web/src/` 下修改，跑 `cd web && npm run dev`，Vite 会把 `/api` 与 WebSocket 代理到本机 `8090`；完成后 `npm run build` 重新生成内嵌资源，再重新编译 Go。
- **加下载协议**：实现 `internal/engine` 的 `streamable` 抽象（可 Range 读取 + 进度），在 `uri.go` 增加识别分支，在 `manager.go` 接入生命周期。
- **改播放策略**：`internal/stream/decision.go` 集中了浏览器兼容性判断；新增编码支持改这里的 map 即可。
- **改存储**：`internal/store` 是唯一与 SQLite 交互的层，替换数据库不影响上层。

### 开发验证

```bash
go test ./...                      # 单元测试
bash .run/rebuild.sh               # 构建 + vet + 测试 + 冒烟二进制
bash .run/smoke.sh                 # 31 项端到端冒烟（需本机 ffmpeg）
```

冒烟覆盖：HTTP 多连接下载与字节校验、BT 文件选择与暂停恢复、限速、WebSocket、Range 直出、HLS 端到端、鉴权/路径穿越/安全头、优雅停机。

---

## 已知限制

- 视频重编码默认关闭，冷门编码（如 VP8/WMV/RMVB 视频轨）需 `MB_ALLOW_TRANSCODE=true` 才能播放，且会占用 CPU。
- HLS 为实时转封装，首次起播有约 0.2–1 秒的探测与分片延迟。
- 单实例设计：数据库与任务状态在本机，暂不支持多节点共享。
