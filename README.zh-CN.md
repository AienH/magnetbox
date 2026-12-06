# MagnetBox（中文文档）

> 这是中文文档，英文默认版见 [README.md](README.md)。

一个自托管的下载器：**磁力链接 / BT 种子 / 普通 HTTP 直链**统一下载，视频**边下边看**——文件没下完就能播放。一个 Go 二进制内嵌 React 前端，两种 Docker Compose 部署方式：单容器（最简单），或 nginx 前置分离前后端。

> 当前版本：`0.1.x` · Go 1.27 · React 19 + Vite · 后端单元测试与 31 项端到端冒烟全部通过。

---

## 功能

- **三种输入，一个队列** —— `magnet:` 链接、`.torrent` 文件/直链、普通 `http(s)` 直链进入同一个任务列表，控制方式完全一致。
- **边下边播** —— `ffprobe` 探测编码后自动选择播放路径：MP4/WebM 等浏览器原生格式走 HTTP Range 直出；MKV/AVI/TS 等容器用 `ffmpeg -c copy` 实时转封装为 HLS。播放直接读未完成文件，永远不会被下载进度卡住。
- **文件选择** —— 种子内文件按需勾选，下载途中可追加。
- **HTTP 多连接下载** —— 直链自动分片（默认 8 连接）、断点续传、自定义请求头（可带 Cookie/Referer）。
- **实时进度** —— WebSocket 推送任务快照与上下行速度，前端零轮询。
- **限速与队列** —— 全局/单任务上下行限速、暂停/恢复、失败重试。
- **鉴权与安全** —— Cookie Session（HttpOnly）+ CSRF、登录限流、安全响应头、Loopback 专用 ffmpeg 端点、路径穿越校验。
- **资源库管理** —— 文件夹、移动、回收站（默认 7 天自动清理）、下载历史、一键重新下载。
- **文件上传** —— 流式上传本地影视资源到服务器（默认单文件 4 GiB）。
- **本地播放** —— `smb://` / `potplayer://` 链接、`.strm` 文件、只读 WebDAV 服务（`/webdav/`，Basic 鉴权）供 PotPlayer / VLC 使用。
- **PWA** —— 可安装到手机桌面。

---

## 前置要求

- **Docker（含 Compose 插件）**（Docker Desktop，或 `docker-compose` v2）。无需其它安装：`ffmpeg`、`ffprobe` 与前端全部打进镜像。
- 需要放行的端口：
  - `8090` TCP —— Web UI / API
  - `51413` TCP **和** UDP —— BitTorrent（对端 + DHT 两个都要，见第 5 步）

---

## 部署

两种方式都是普通 `docker compose`，按是否需要 nginx 前置来选：

| | 方法 A —— 单容器 | 方法 B —— 分离部署 |
|---|---|---|
| 容器数 | 1（应用 + 内嵌 UI） | 2（nginx 发 UI，应用纯 API） |
| 适合… | 首次部署，走最简单的路 | 需要 TLS / 反向代理 / nginx 前置功能 |

### 方法 A —— 单容器（首次部署推荐）

#### 1. 获取代码

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox/backend
```

compose 文件和 Dockerfile 都在 `backend/` 下，其余是源码。

#### 2. 配置

```bash
cp .env.example .env
```

打开 `.env`，至少设置密码：

```
MB_PASSWORD=change-me     # 必填
```

这是唯一必改项，其余都有合理默认值。你大概率会改的：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MB_USERNAME` | `admin` | 登录用户名 |
| `MB_PORT` | `8090` | Web UI 的宿主端口 |
| `HOST_DATA_DIR` | `./data` | 数据库所在的宿主目录 |
| `HOST_DOWNLOAD_DIR` | `./downloads` | 下载完成文件落地目录 |
| `HOST_CACHE_DIR` | `./cache` | HLS 临时片段目录 |
| `MB_ALLOW_NO_AUTH` | `false` | 跳过登录（仅可信内网） |

#### 3. 构建并启动

```bash
docker compose -f docker-compose.yml up -d --build
```

（当前已在 `backend/` 下，直接 `docker compose up -d --build` 也可以——Compose 会自动找到 `docker-compose.yml`。）

`docker-compose.yml` 这一个文件就完成了构建、启动和接线：

```yaml
services:
  magnetbox:
    build: .                                    # 经 Dockerfile 多阶段构建
    image: magnetbox
    ports:                                      # 宿主端口 → 容器
      - "${MB_PORT:-8090}:8090/tcp"             # Web UI / API
      - "${MB_TORRENT_PORT:-51413}:51413/tcp"   # BitTorrent TCP
      - "${MB_TORRENT_PORT:-51413}:51413/udp"   # BitTorrent UDP（DHT / 对端）
    volumes:                                    # 宿主目录（取自 .env）→ 容器路径
      - "${HOST_DATA_DIR:-./data}:/data"                    # 数据库 / 密钥 / 缓存
      - "${HOST_DOWNLOAD_DIR:-./downloads}:/downloads"     # 下载完成的文件
      - "${HOST_CACHE_DIR:-./cache}:/cache"                # HLS 临时片段
```

执行该命令依次完成：

1. **前端构建** —— 安装 React/Vite 依赖并编译 UI。
2. **后端构建** —— 编译静态 Go 二进制（CGO 关闭），前端经 `go:embed` 嵌入。
3. **运行时镜像** —— 精简 `alpine` + `ffmpeg`/`ffprobe` + 二进制。
4. **启动** —— 按上面的端口和挂载创建容器，等待 `/api/ready`。

首次构建要拉取基础镜像和 npm/Go 依赖，耗时几分钟；之后构建只重建变化的层。以后不想重建直接跑：`docker compose up -d`。

#### 4. 打开

浏览器访问 `http://<你的主机IP>:8090`，用 `.env` 里的账号密码登录。

#### 5. 放行 BitTorrent 端口

对端和 DHT 需要 **51413 的 TCP + UDP 都可达**：

- 路径上有路由器/NAT → 转发宿主 `51413` TCP+UDP，**或**
- 在 `.env` 设 `MB_UPNP=true`，让应用自动映射端口（多数家用路由器可用）。

不放行也能用 Tracker/HTTP 下载，但对等连接会受限。

### 方法 B —— 前后端分离（一个前端镜像 + 一个 API 镜像）

两个镜像都由 Compose 构建——宿主机不需要装 Node.js：

- **前端镜像**（`Dockerfile.frontend`）—— 多阶段：一个 `node` 阶段编译 React UI，一个 `nginx` 阶段打包成一个镜像。nginx 把 UI 作为静态文件提供，并把 `/api`、`/webdav/`、`/stream/` 反代到后端。后端地址**不写死在镜像里**：nginx 配置是模板，容器启动时用 `BACKEND_HOST` / `BACKEND_PORT` 渲染生成，所以同一个镜像可以接任何后端——本 compose 里的，或别处运行的。
- **后端镜像**（`Dockerfile`）—— Go 二进制（API + 下载引擎），内部端口 `18090`。

```
浏览器 ──:8090──▶ 前端镜像（nginx + 构建好的 UI）
                    ├─ 静态文件
                    └─ 反代 /api /webdav /stream ──▶ ${BACKEND_HOST}:${BACKEND_PORT}   （默认 magnetbox:18090）
```

#### 1. 获取代码与配置

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox/backend
cp .env.example .env
# 编辑 .env：至少设置 MB_PASSWORD=...
```

#### 2. 分别构建两个镜像，再启动

后端镜像 —— Go 二进制（API + 下载引擎）：

```bash
docker compose -f docker-compose.separated.yml build magnetbox
```

前端镜像 —— nginx + 构建好的 UI：

```bash
docker compose -f docker-compose.separated.yml build frontend
```

然后启动两个容器：

```bash
docker compose -f docker-compose.separated.yml up -d
```

两个构建各自产出：

1. **`magnetbox` 镜像** —— Dockerfile 多阶段编译 Go 二进制（内嵌的那份 UI 本模式不用；UI 没变时 Docker 层缓存会跳过）。
2. **`frontend` 镜像** —— `node` 阶段安装 React/Vite 依赖并编译 UI；`nginx` 阶段把它打包成最终镜像。

`up -d` 随后启动 `magnetbox`（内部端口 `18090`，不发布到宿主，挂载数据卷）和 `frontend`（宿主端口 `8090`；用 `BACKEND_HOST=magnetbox`、`BACKEND_PORT=18090` 渲染 nginx 配置，开始提供 UI 并反代）。

首次构建要拉取基础镜像和 npm/Go 依赖，耗时几分钟；之后构建只重建有变化的那个镜像。

#### 3. 打开

浏览器访问 `http://<你的主机IP>:8090` 登录——账号密码与方法 A 相同。

#### 4. 放行 BitTorrent 端口

同方法 A 第 5 步：转发宿主 `51413` TCP+UDP，或设 `MB_UPNP=true`。本模式下端口由后端容器直接发布。

**前端接别的后端** —— 在 `frontend` 服务的 environment 里设 `BACKEND_HOST` / `BACKEND_PORT`（比如另一台机器上的 `192.168.1.50` / `18090`）。nginx 配置每次启动都会重新渲染，改完执行 `docker compose up -d` 即生效。

---

## 数据存放位置

两种方式相同：

| 容器内 | 宿主（默认） | 内容 |
| --- | --- | --- |
| `/data` | `./data` | SQLite 数据库、会话密钥、种子缓存 |
| `/downloads` | `./downloads` | 下载完成的文件 |
| `/cache` | `./cache` | HLS 临时片段（自动清理，上限 `MB_CACHE_MAX_GB`） |

宿主侧用 `.env` 里的 `HOST_*_DIR` 修改——可以指向 NAS 共享目录。容器可随意销毁：数据全在这些宿主目录里，随意升级重部署。

## 日常命令

方法 A：

| 命令 | 作用 |
| --- | --- |
| `docker compose ps` | 是否在运行？ |
| `docker compose logs -f` | 跟踪日志 |
| `docker compose restart` | 重启应用 |
| `docker compose stop` | 停止（数据保留） |
| `docker compose down` | 停止并删除容器（数据保留） |

方法 B：同样的命令加 `-f docker-compose.separated.yml`，如 `docker compose -f docker-compose.separated.yml logs -f`。

**升级到新版本：**

```bash
git pull
docker compose up -d --build                                  # 方法 A
docker compose -f docker-compose.separated.yml up -d --build  # 方法 B
```

Compose 重建镜像并重建容器；`.env` 和宿主目录不受影响。

---

## 配置

所有配置都是 `MB_` 前缀的环境变量，启动时校验——配置错误立即失败，而不是下载到一半才崩。完整清单见 [`.env.example`](.env.example)，常用项：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MB_PASSWORD` | 无（必填） | 登录密码；`MB_ALLOW_NO_AUTH=true` 时可省略 |
| `MB_USERNAME` | `admin` | 登录用户名 |
| `MB_PORT` | `8090` | Web UI / API 端口 |
| `MB_DOWNLOAD_DIR` | `/downloads` | 下载根目录（容器内） |
| `MB_DATA_DIR` | `/data` | SQLite 数据库、密钥、种子缓存 |
| `MB_CACHE_DIR` | `/cache` | HLS 临时片段 |
| `MB_TORRENT_PORT` | `51413` | BT 监听端口（TCP+UDP） |
| `MB_TRACKERS` | 内置公共列表 | 逗号分隔；**显式设为空串表示禁用全部 Tracker** |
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
| `MB_UPLOAD_MAX` | `4GiB` | 单个上传文件大小上限（支持 `500MiB` 等写法） |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | 空 | Samba 服务器与凭据；配置后生成 `smb://` 链接 |
| `MB_SAMBA_SHARES` | 空 | 逗号分隔的共享名，如 `media,backup` |
| `MB_SECRET` | 自动生成 | Cookie 签名密钥；留空则写入 `MB_DATA_DIR/secret.key` |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | 日志级别与格式（`json`/`text`） |
| `MB_LOG_FILE` | 空 | 可选：同时把日志写入该文件（10 MiB 轮转，保留 3 份） |
| `MB_BT_LOG_LEVEL` | `warn` | BT 引擎自身日志级别 |
| `MB_EXIT_AFTER` | `0` | 定时优雅退出（测试/一次性任务；`0` 禁用） |

---

## 使用

1. **添加任务** —— 首页「新建任务」：粘贴 `magnet:` 链接、`.torrent` 直链、普通 `http(s)` URL，或上传本地 `.torrent` 文件。BT 任务在元数据就绪后可选择文件。
2. **在线播放** —— 在文件上点「播放」；浏览器按探测结果自动选直出或 HLS。播放面板显示是否转码及原因。
3. **限速** —— 任务行内单独设上下行；「系统」页设全局限速、DHT/UPnP 开关和运行时信息。
4. **做种** —— 下载完成后默认继续做种；任务详情里设分享率上限可自动停止。
5. **资源管理** —— 文件夹、移动、回收站；恢复或清空；从历史复制或重新下载。
6. **本地播放** —— 复制 `smb://` / `potplayer://` 链接或下载 `.strm`；播放器也可用相同账号访问 `/webdav/`。
7. **上传** —— 把本地资源拖到服务器，选择已有或新建目录。
8. **手机** —— 打开站点 → 菜单 →「添加到主屏幕」，全屏 PWA 运行。

---

## API

所有 `/api/*`（除登录与健康探针）需要登录 Cookie。JSON 错误统一为 `{"error": {...}}`。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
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
| `GET` | `/api/library` | 已完成资源 |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | 回收站列表 / 删除 / 彻底删除 |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | 恢复 / 清空 |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | 历史列表 / 删除 / 清空 |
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
  ├─ tasks             任务 / 文件 / 选择状态
  └─ auth              Session
internal/engine        下载引擎
  ├─ manager           任务生命周期、恢复、限速、WebSocket 广播
  ├─ bt                BitTorrent（anacrolix/torrent）、元数据、文件选择
  ├─ httpdl            HTTP 多连接分段下载
  ├─ uri               magnet / 直链 / .torrent 识别
  └─ streamable        统一的可 Range 读取文件抽象
internal/stream        播放决策与 HLS
  ├─ probe             ffprobe 探测
  ├─ decision          浏览器兼容性 → direct/hls/unsupported
  ├─ service           HLS 会话管理、保活、TTL 清理
  └─ raw               HTTP Range 直出
internal/api           chi 路由、鉴权、限流、错误响应、WebSocket
internal/webui         go:embed 内嵌前端
web/                   React + TypeScript + Vite 前端源码
tools/mktorrent        生成测试种子
tools/genicons         生成 PWA 图标
```

**播放链路**：浏览器 → `POST .../hls` → `ffprobe` 探测编码 → 需要时 `ffmpeg` 从 `File.NewReader()`（边下边读）转封装为 fMP4/HLS → 浏览器 `hls.js` 拉流。`direct` 模式则由浏览器 `<video>` 经 Range 请求直接读未完成文件。

---

## 二次开发

- **改前端**：`web/src/` 下修改，跑 `cd web && npm run dev`——Vite 把 `/api` 与 WebSocket 代理到本机 `:8090`；完成后 `npm run build` 重新生成内嵌资源，再重新编译 Go。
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

## 常见问题

- **端口被占用** —— 8090/51413 被别的服务占了；改 `MB_PORT`（Web 端口）或停掉那个服务。
- **下载卡在 0 对端** —— 51413 TCP+UDP 从外部不可达；做第 5 步（在局域网外的设备上验证）。
- **启动后登录失败** —— 检查 `.env` 的 `MB_USERNAME`/`MB_PASSWORD`；文件在 `up` 时读取，改完要重跑 `docker compose up -d`。
- **方法 B：页面能打开但接口报错** —— 前端连不上后端；检查 `frontend` 服务里的 `BACKEND_HOST` / `BACKEND_PORT`（须从容器内可达——compose 服务名 `magnetbox` 即可）。
- **HEVC/4K 播不了** —— 编码或浏览器无法直出；应用自动回退 HLS，或设 `MB_ALLOW_TRANSCODE=true` 播冷门编码（CPU 开销）。
- **首次 HLS 播放慢** —— 一次性 `ffprobe` 探测 + 首个分片（约 0.2–1 秒）；之后的播放即时。

---

## 已知限制

- 视频重编码默认关闭；冷门编码（VP8/WMV/RMVB 视频轨）需 `MB_ALLOW_TRANSCODE=true`，且会占用 CPU。
- HLS 为实时转封装；首次播放有约 0.2–1 秒的探测与分片延迟。
- 单实例设计：数据库与任务状态在本机；暂不支持多节点共享。
