# MagnetBox

一个自托管的下载器：磁力链接、BT 种子和 HTTP 直链共用一个队列，视频支持边下边看，文件没下载完就能播放。单个 Go 二进制内嵌 React 前端，以四个独立的 Docker Swarm 栈部署：后端、前端、xray 代理和 samba 共享。

[English](README.md) · 版本 `0.1.24` · Go 1.27 · React 19 + Vite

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
- **鉴权与安全**：Cookie Session（HttpOnly）加 CSRF、登录限流、安全响应头、Loopback 专用 ffmpeg 端点、路径穿越校验。
- **资源库管理**：文件夹、移动、回收站（默认 7 天自动清理）、下载历史、一键重新下载。
- **文件上传**：流式上传本地影视资源到服务器，默认单文件上限 4 GiB。
- **本地播放**：`smb://` 与 `potplayer://` 链接、`.strm` 文件、只读 WebDAV 服务（`/webdav/`，Basic 鉴权），供 PotPlayer 和 VLC 使用。
- **PWA**：可安装到手机桌面。

## 部署

MagnetBox 以四个独立的 Docker Swarm 栈部署，共享 `magnetbox_net` 覆盖网络：

| 栈 | 服务 | 镜像 | 发布端口 | 角色 |
|---|---|---|---|---|
| `magnetbox` | `magnetbox_magnetbox` | `magnetbox:0.1.24` | `51413` TCP+UDP | Go 后端：API、下载引擎、BT、HLS |
| `magnetbox_frontend` | `magnetbox_frontend_frontend` | `magnetbox-frontend:latest` | `8090` TCP | nginx：提供 UI，反代 `/api` `/webdav` `/stream` 到后端 |
| `xray` | `xray_xray` | `magnetbox-xray:2` | 无（内部） | 出口 SOCKS5/HTTP 代理（国内直连，国外走 VLESS） |
| `samba` | `samba_samba` | `servercontainers/samba:latest` | `139` `445` | SMB 共享，用于媒体访问和上传 |

四个栈都接入 `magnetbox_net` 网络。前端通过 `magnetbox:8090` 访问后端；后端通过 `xray:1080` / `xray:8118` 访问代理。

### 前置要求

- Docker Swarm 已初始化（未初始化则 `docker swarm init`）。
- 共享覆盖网络 `magnetbox_net`：
  ```bash
  docker network create --driver overlay magnetbox_net
  ```
- 节点标签（所有栈固定到同一节点）：
  ```bash
  docker node update --label-add magnetbox=1 <node-id>
  ```
- 需要放行的端口：`8090`/TCP（Web UI）；`51413`/TCP 与 UDP（BT 对端与 DHT）。

### 1. 获取代码

```bash
git clone https://github.com/AienH/magnetbox.git
cd magnetbox
```

### 2. 配置

```bash
cd backend
cp .env.example .env
```

打开 `.env`，至少设置密码：

```dotenv
MB_PASSWORD=change-me    # 必填
```

其余项都有默认值，常用的几个：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MB_USERNAME` | `admin` | 登录用户名 |
| `MB_PORT` | `8090` | 后端内部端口（不发布到宿主） |
| `MB_SAMBA_HOST` | 空 | Samba 服务器 IP；配置后生成 `smb://` 链接 |
| `MB_SAMBA_USER` / `MB_SAMBA_PASS` | 空 | Samba 凭据 |
| `MB_SAMBA_SHARES` | 空 | 逗号分隔的共享名，如 `media,backup` |
| `MB_TORRENT_SOCKS5` | 空 | 设为 `xray:1080` 让 BT 走代理 |
| `MB_TORRENT_SOCKS5_ONLY` | `false` | 为 `true` 时 BT 仅通过代理连接 |
| `MB_ALLOW_TRANSCODE` | `false` | 是否允许视频重编码（CPU 占用高） |
| `MB_MAX_SERVE_RATE` | `0` | 全局限速（`0` = 不限） |
| `MB_TRACKERS` | 内置列表 | 逗号分隔的 Tracker URL |
| `MB_BT_LOG_LEVEL` | `warn` | BT 引擎日志级别 |
| `TZ` | `Asia/Shanghai` | 容器时区 |

### 3. 构建镜像

后端镜像是预编译二进制镜像：在开发机上编译 Go 二进制，拷贝到 `backend/bin/magnetbox`，然后在服务器上 `docker build`。

```bash
# 在开发机上交叉编译（linux/arm64）：
go build -trimpath -ldflags "-s -w -X magnetbox/internal/config.Version=0.1.24" \
  -o bin/magnetbox ./cmd/magnetbox

# 拷贝到服务器，然后构建：
scp bin/magnetbox root@<服务器>:/data/swarm/app/magnetbox/backend/bin/magnetbox
ssh root@<服务器> "cd /data/swarm/app/magnetbox/backend && docker build -t magnetbox:0.1.24 ."
```

前端和 xray 镜像类似：

```bash
cd frontend && docker build -t magnetbox-frontend:latest .
cd backend/xray && docker build -t magnetbox-xray:2 .
```

### 4. 部署

每个栈有自己的 `swarm.docker-compose.yml` 和 `swarm.sh`：

```bash
# 后端（magnetbox 栈）
cd backend && sh swarm.sh start

# 前端（magnetbox_frontend 栈）
cd ../frontend && sh swarm.sh start

# Xray 代理（xray 栈）
cd ../backend/xray && sh swarm.sh start

# Samba 共享（samba 栈）
docker stack deploy -c samba-compose.yml samba
```

`swarm.sh` 自动加载 `.env` 并执行 `docker stack deploy`。验证：

```bash
docker service ls | grep -E 'magnetbox|xray|samba'
```

所有服务应显示 `1/1 Running`。

### 5. 访问

浏览器打开 `http://<你的主机IP>:8090`，用 `.env` 里的账号密码登录。

### 6. 放行 BT 端口

对端和 DHT 需要 `51413` 的 TCP 与 UDP 都可达：

- 路径上有路由器或 NAT：转发宿主 `51413` 的 TCP 和 UDP；
- 或在 `.env` 设 `MB_UPNP=true`，让应用自动映射端口。

不放行也能用 Tracker 和 HTTP 下载，但对等连接会受限。

### Xray 代理（可选）

xray 栈提供 SOCKS5（`xray:1080`）和 HTTP（`xray:8118`）出口代理，按地理分流：国内目标直连，国外目标走 VLESS。后端在设置 `MB_TORRENT_SOCKS5=xray:1080` 时使用。

xray 不可用时，后端回退直连——xray 非关键组件。

## 数据目录

| 容器内 | 宿主（默认） | 内容 |
|---|---|---|
| `/data` | `backend/data` | SQLite 数据库、会话密钥、种子缓存 |
| `/downloads` | `backend/data/downloads` | 下载完成的文件 |
| `/cache` | `backend/cache` | HLS 临时片段，自动清理 |
| `/var/log/magnetbox` | `backend/logs` | 应用日志 |

samba 栈通过宿主路径共享 `backend/data/downloads`，使导入和上传与下载目录保持同步。

## 日常命令

每个栈独立管理：

| 命令 | 作用 |
|---|---|
| `sh swarm.sh status` | 查看运行状态 |
| `sh swarm.sh restart` | 重启栈 |
| `sh swarm.sh stop` | 停止，数据保留 |
| `sh swarm.sh start` | 重新启动 |

升级到新版本：

```bash
# 在开发机上编译新二进制
go build -trimpath -ldflags "-s -w -X magnetbox/internal/config.Version=0.1.25" \
  -o bin/magnetbox ./cmd/magnetbox

# 拷贝到服务器
scp bin/magnetbox root@<服务器>:/data/swarm/app/magnetbox/backend/bin/magnetbox

# 在服务器上重建镜像并重新部署
cd /data/swarm/app/magnetbox/backend
docker build -t magnetbox:0.1.25 .
sed -i 's/magnetbox:0.1.24/magnetbox:0.1.25/' swarm.docker-compose.yml
sh swarm.sh restart
```

## 配置

所有配置都是 `MB_` 前缀的环境变量，启动时校验。完整清单见 [`backend/.env.example`](backend/.env.example)，常用项：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MB_PASSWORD` | 无（必填） | 登录密码 |
| `MB_USERNAME` | `admin` | 登录用户名 |
| `MB_PORT` | `8090` | 后端监听端口（容器内） |
| `MB_DOWNLOAD_DIR` | `/downloads` | 下载根目录（容器内） |
| `MB_DATA_DIR` | `/data` | SQLite 数据库、密钥、种子缓存 |
| `MB_CACHE_DIR` | `/cache` | HLS 临时片段 |
| `MB_TORRENT_PORT` | `51413` | BT 监听端口（TCP+UDP） |
| `MB_TRACKERS` | 内置公共列表 | 逗号分隔 |
| `MB_DHT` / `MB_UPNP` | `true` / `false` | DHT 与路由器自动端口映射 |
| `MB_DISABLE_IPV6` | `true` | BT 客户端仅用 IPv4 |
| `MB_DOWNLOAD_LIMIT` / `MB_UPLOAD_LIMIT` | `0`（不限） | 支持 `0`、`10MiB/s`、`500KB/s` |
| `MB_SEED_RATIO` | `0` | 分享率达标后停止做种 |
| `MB_HTTP_CONNECTIONS` | `8` | HTTP 直链分片并发数（1–64） |
| `MB_ALLOW_TRANSCODE` | `false` | 是否允许视频重编码（CPU 占用高） |
| `MB_STREAM_HEVC` | `true` | 是否允许 HEVC 直接封装下发 |
| `MB_HLS_TIME` | `4` | HLS 分片时长（秒） |
| `MB_READAHEAD` | `8388608` | 播放预读字节数 |
| `MB_CACHE_MAX_GB` | `20` | HLS 缓存上限（GB） |
| `MB_TRASH_TTL_DAYS` | `7` | 回收站保留天数（1–3650） |
| `MB_UPLOAD_MAX` | `4GiB` | 单个上传文件大小上限 |
| `MB_SAMBA_HOST` / `MB_SAMBA_USER` / `MB_SAMBA_PASS` | 空 | Samba 服务器与凭据 |
| `MB_SAMBA_SHARES` | 空 | 逗号分隔的共享名 |
| `MB_SMB_SHARE_DIR` | 空 | SMB 共享挂载的宿主路径 |
| `MB_TORRENT_SOCKS5` | 空 | SOCKS5 代理地址（如 `xray:1080`） |
| `MB_TORRENT_SOCKS5_ONLY` | `false` | BT 仅走代理模式 |
| `MB_SECRET` | 自动生成 | Cookie 签名密钥 |
| `MB_LOG_LEVEL` / `MB_LOG_FORMAT` | `info` / `json` | 日志级别与格式 |
| `MB_BT_LOG_LEVEL` | `warn` | BT 引擎自身日志级别 |
| `MB_EXIT_AFTER` | `0` | 定时优雅退出（`0` 禁用） |

## 使用

1. **添加任务**：首页「新建任务」，粘贴 `magnet:` 链接、`.torrent` 直链、HTTP(S) URL，或上传本地 `.torrent` 文件。
2. **在线播放**：在文件上点「播放」，浏览器按探测结果自动选直出或 HLS。
3. **限速**：任务行内单独设上下行；「系统」页设全局限速。
4. **做种**：下载完成后默认继续做种；任务详情里设分享率上限可自动停止。
5. **资源管理**：文件夹、移动、回收站；恢复或清空；从历史重新下载。
6. **本地播放**：复制 `smb://` / `potplayer://` 链接或下载 `.strm`；播放器也可用相同账号访问 `/webdav/`。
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
| `GET` `DELETE` | `/api/tasks/{id}?files=true` | 任务详情 / 删除 |
| `POST` | `/api/tasks/{id}/pause` `/resume` | 暂停 / 恢复 |
| `PUT` | `/api/tasks/{id}/files` `/ratio` | 选择文件 / 分享率上限 |
| `GET` | `/api/tasks/{id}/files/{idx}/media` `/raw` | 媒体信息 / Range 原始字节流 |
| `POST` | `/api/tasks/{id}/files/{idx}/hls` | 开启 HLS 播放会话 |
| `POST` `DELETE` | `/api/stream/{sid}/ping` `/api/stream/{sid}` | 保活 / 关闭会话 |
| `GET` | `/api/stream/{sid}/{name}` | HLS playlist / 分片 |
| `GET` `PUT` | `/api/system/info` `/api/system/limits` | 系统信息 / 全局限速 |
| `GET` | `/api/library` | 已完成资源 |
| `GET` `DELETE` | `/api/trash` `/api/trash/entry?path=` `/api/trash/{id}` | 回收站 |
| `POST` | `/api/trash/{id}/restore` `/api/trash/empty` | 恢复 / 清空 |
| `GET` `DELETE` | `/api/history` `/api/history/{id}` | 历史列表 / 删除 |
| `GET` `POST` | `/api/fs/folders` `/api/fs/mkdir` `/api/fs/move` | 文件夹列表 / 新建 / 移动 |
| `GET` | `/api/fs/links` `/api/fs/strm` `/api/samba/shares` `/api/samba/link` | 播放链接 / Samba 信息 |
| `POST` | `/api/upload` | multipart 文件上传 |
| `GET` `PROPFIND` | `/webdav/` | 只读 WebDAV（Basic 鉴权） |

## 架构

```text
cmd/magnetbox           启动、优雅停机
internal/config         环境变量配置与校验
internal/apperr         类型化错误 → HTTP 状态映射
internal/store          SQLite 持久化（modernc.org/sqlite，纯 Go 无 CGO）
  ├─ tasks              任务 / 文件 / 选择状态
  └─ auth               Session
internal/engine        下载引擎
  ├─ manager            任务生命周期、恢复、限速、WebSocket 广播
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
bash .run/smoke.sh                 # 端到端冒烟（需本机 ffmpeg）
```

## 常见问题

- **端口被占用**：`8090` 或 `51413` 被别的服务占了；改端口或停掉那个服务。
- **下载卡在 0 对端**：`51413` TCP+UDP 从外部不可达；转发端口或设 `MB_UPNP=true`。
- **启动后登录失败**：检查 `.env` 的 `MB_USERNAME` / `MB_PASSWORD`；改完重跑 `sh swarm.sh restart`。
- **页面能打开但接口报错**：前端连不上后端；检查前端栈里的 `MAGNETBOX_API`，须为 `magnetbox:8090`。
- **Samba 未配置**：在 `.env` 设置 `MB_SAMBA_HOST`、`MB_SAMBA_USER`、`MB_SAMBA_PASS`、`MB_SAMBA_SHARES` 后重启后端栈。
- **国外资源下载失败**：检查 xray 栈是否在运行（`backend/xray/` 下 `sh swarm.sh status`）；后端在 xray 不可达时回退直连。
- **HEVC/4K 播不了**：编码或浏览器无法直出；应用自动回退 HLS，或设 `MB_ALLOW_TRANSCODE=true`。
- **首次 HLS 播放慢**：一次性 `ffprobe` 探测加首个分片（约 0.2 到 1 秒），之后的播放即时。

## 已知限制

- 视频重编码默认关闭；冷门编码需 `MB_ALLOW_TRANSCODE=true`，会占用 CPU。
- HLS 为实时转封装；首次播放有约 0.2 到 1 秒的探测与分片延迟。
- 单实例设计：数据库与任务状态在本机，暂不支持多节点共享。
