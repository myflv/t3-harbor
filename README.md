# T3 Harbor

自托管的多用户 T3 Connect 服务：把位于 NAT、家庭宽带或内网后面的多台 **t3code** 主机，通过一台 Hub 统一接入。主机端 agent 主动出站建立隧道，不需要公网 IP、端口映射或第三方隧道服务；浏览器只访问一个端口，由 Hub 按子域名把流量送到对应环境。支持 HTTPS 与 HTTP 同端口访问，HTTPS 可用自签、上传或 ACME DNS-01（腾讯云、Cloudflare、阿里云、华为云、Route 53、自定义 Hook）。

- **Hub**（`t3harbor`）：单二进制。控制台面板、账号与权限、首次启动初始化向导、子域名路由、TLS 终结、隧道服务端、域名/DNS/证书管理、审计日志；前端（Vue 3）通过 `go:embed` 打进二进制。
- **主机端 Agent**（`t3harbor-agent`）：常驻守护进程。出站连接 Hub，托管启动并监管本机 t3code 进程，转发环境流量，代 Hub 执行 `t3 pair` 与设备会话管理。
- **存储**：单节点 SQLite（WAL 模式，纯 Go 驱动，无 CGO），数据目录只需备份一个 `harbor.db` 与证书状态。

架构细节见 [docs/architecture.md](docs/architecture.md)。

## 功能

| 模块 | 能力 |
|---|---|
| 初始化向导 | 首次启动且未提供管理员密码时，打开控制台即进入初始化向导：设置管理员姓名/登录名/密码，创建后自动登录；之后不再开放 `/api/setup`。也可以用 `--admin-password` 或 `T3HARBOR_ADMIN_PASSWORD` 非交互初始化 |
| 访问方式 | 单端口 + 子域名分流：`connect.<domain>` 是控制台，`<env>.<domain>` 是环境，环境名是单个 DNS 标签（如 `box1.t3.example.com`）。同一端口同时接受 HTTPS 与 HTTP 连接（按首字节自动识别），在「域名管理」选择协议后立即生效，无需重启 |
| 账号 | 仅管理员可在面板内建号，无自助注册与邀请码；角色分管理员与成员；成员只能看到自己名下的主机、环境与设备；管理员可启停、改角色、删号（资源自动转交）与重置密码 |
| 登录与会话 | Argon2id 密码哈希、HttpOnly + SameSite=Lax Cookie、30 天登录会话、DB 只存令牌哈希、单会话可撤销、改密/重置密码会踢掉其他设备；IP 级登录限流 + 账号失败锁定；未知账号使用假哈希防止时序枚举 |
| 主机接入 | 每主机一条 `t3h_...` 令牌，只在创建/轮换时显示一次，库里只存 SHA-256；可随时轮换，旧令牌立即失效并断开现有隧道 |
| 环境生命周期 | 两种模式：`managed`（agent 托管启动 `t3 serve`，自动分配 `127.0.0.1:3780+` 端口，进程组停止，崩溃指数退避重启，重启 agent 会接管已有进程）与 `attach`（附着主机上已有的 t3code，只探测端口，不启停进程）；支持启动/停止（`desiredRunning`）、移除；移除环境不会删除主机上的 t3code 数据目录 |
| 配对 | 由主机端现场执行真实 `t3 pair`，Hub 把配对地址改写为公网环境地址 `https?://<env>.<domain>:<port>/pair#token=...`；一码一用，默认 5 分钟（服务端允许 60–3600 秒），面板内二维码 + 倒计时 + 重新生成 |
| 设备会话 | 通过隧道调用 `t3 auth session list/revoke`，按环境汇总设备（标签、系统、浏览器、IP、最近活跃、到期时间），30 天会话可单独撤销；≥7 天到期在概览告警；主机离线时标注 stale |
| 隧道 | Agent 出站 WebSocket（`/tunnel`，`Authorization: Bearer t3h_...`）+ yamux 多路复用；控制流与 HTTP 数据流分离；单主机新连接会替换旧连接；Hub 不可达时 agent 指数退避重连（1s→30s），重连后自动同步期望状态；断线不影响本机 t3code |
| 反向代理 | 按 Host 分流到环境；HTTP/1.1 流式转发（`FlushInterval=-1`，SSE/流式输出即时到达），支持 WebSocket 升级；剥离客户端伪造的 `X-Forwarded-For`，设置 `X-Forwarded-Host/Proto`，重写指向 `127.0.0.1/localhost` 的绝对 `Location`；未知环境返回中文 404 页，主机离线返回带 `Retry-After: 5` 的 503 提示页 |
| 域名管理 | 「域名管理」一页集中配置：访问域名、对外端口、访问协议（HTTPS / HTTP）、服务器 IPv4/IPv6、DNS 服务商与云平台账号（如腾讯云 SecretId / SecretKey）。同一套账号用于**自动写入解析记录**（`connect.<domain>` 与 `*.<domain>` 的 A/AAAA）和 **ACME DNS-01 证书**；HTTP 模式无需云平台账号与证书；也支持手动解析 |
| HTTPS 证书 | 自签 ECDSA P-256（域名变更自动重签，覆盖 `<domain>`、`*.<domain>`、`connect.<domain>`、`localhost`、`127.0.0.1`、`::1`）；上传证书校验（PEM、未过期、必须覆盖 `connect.<domain>` 与探测域 `probe.<domain>`）；ACME 申请 `<domain>` 与 `*.<domain>` 泛域名证书；证书热加载，30 天内自动续期；访问检查（域名解析、泛域名解析、逐条记录是否生效、证书覆盖） |
| 安全 | 写 API 校验 `Origin` 与 `Host`；未知 `/api` 返回 JSON 404；控制台 HTML 带 CSP、X-Frame-Options、X-Content-Type-Options、Referrer-Policy；敏感字段（ACME 凭据、私钥、令牌）永不回显；审计日志记录初始化、登录、账号、主机、环境、配对、撤销、域名/DNS、证书等操作，保留 90 天，可导出 CSV/JSON |
| CI / 发布 | GitHub Actions：前端构建 + `gofmt` + `go vet` + `go test -race` + 二进制构建；**推送 `vX.Y.Z` 标签即发版**：服务端自动构建并推送多架构（amd64/arm64）镜像 `ghcr.io/myflv/t3-harbor`，客户端 `t3harbor-agent` 以二进制形式（linux/darwin × amd64/arm64）上传到 GitHub Release；普通分支推送不触发，PR 只做测试与构建校验，也可手动触发 |

## 快速开始

### 前置

- **Hub**：Go 1.21+、Node 22+、pnpm（仅构建前端时需要；前端产物已嵌入二进制，运行时不依赖 Node）
- **主机**：Go 1.21+、t3code CLI（`t3`）可执行文件（`--t3` 可指定路径，默认从 `PATH` 找 `t3`）
- **DNS**：把 `connect.<域名>` 与 `*.<域名>` 解析到 Hub 服务器。可以在控制台「域名管理」填写服务器 IP 与云平台账号后一键写入，也可以手动配置；`A`/`AAAA` 记录均可
- **端口**：HTTPS/HTTP 共用一个监听端口。例如希望访问 `https://connect.t3.100172.xyz:7443` 与环境 `https://box1.t3.100172.xyz:7443`，让 Hub 监听 `:7443` 即可（链接中的端口自动跟随监听端口，也可在「域名管理」写对外端口覆盖）

### Docker 部署（推荐）

镜像由 CI 自动发布到 GHCR（推送 `vX.Y.Z` 标签发版：版本标签 `X.Y.Z`、`X.Y` 与 `latest`；支持 `linux/amd64` 与 `linux/arm64`）：

```bash
# 直接使用 host 网络；用本机目录保存 SQLite、证书与 ACME 状态
mkdir -p /opt/t3harbor/data
sudo chown -R 10001:10001 /opt/t3harbor/data

docker run -d --name t3harbor --restart unless-stopped \
  --network host \
  -v /opt/t3harbor/data:/data \
  ghcr.io/myflv/t3-harbor:latest \
  --addr :7443 --domain t3.100172.xyz
```

- 打开控制台：`https://connect.t3.100172.xyz:7443`（自签证书，浏览器提示不安全属正常；也可以直接 `http://connect.t3.100172.xyz:7443`）或 `http://127.0.0.1:7443`。
- 首次打开会进入**初始化向导**，创建管理员账号后自动进入控制台；之后在「域名管理」里填写服务器 IP、DNS 服务商与账号，一键写入解析、按需申请证书。
- 忘记/想自动化初始化可加环境变量 `-e T3HARBOR_ADMIN_PASSWORD='强密码'`，启动时直接创建 `admin` 账号（不再显示向导）。
- 使用 `--network host` 后不需要 `-p` 映射；`--addr :7443` 即对外端口，链接端口自动为 7443。若用网桥模式，请 `-p 7443:18443` 并加 `--public-port 7443`。
- 数据目录必须允许容器内 uid `10001` 写入（上面已 `chown`）。备份该目录即可（`harbor.db` + `tls.json` 等设置）。
- GHCR 包首次发布后默认可能为私有：到 GitHub 仓库 → Packages → 对应包 → Package settings 把可见性改为 Public，或先 `docker login ghcr.io`。若仓库是公开的且包仍不可拉取，也在同一处检查 visibility。

也可以使用仓库里的 `docker-compose.yml`（已配置 `network_mode: host`）：

```bash
cp .env.example .env    # 按需填 T3HARBOR_PORT=7443、T3HARBOR_DOMAIN=t3.100172.xyz 等
docker compose up -d
docker compose logs -f hub
```

主机端 agent 通常直接跑在宿主机上（推荐，因为它要管理本机的 t3code 进程与数据）。客户端不提供 Docker 镜像，而是随 GitHub Release 发布二进制（`linux` / `darwin` × `amd64` / `arm64`），在主机上复制执行下面的命令即可安装（控制台「添加主机」弹窗会给出带当前 Hub 版本的同款命令）：

```bash
V=0.3.0; OS=$(uname -s | tr '[:upper:]' '[:lower:]'); ARCH=$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/'); D=$(mktemp -d); S=$(command -v sudo 2>/dev/null || :); curl -fsSL "https://github.com/myflv/t3-harbor/releases/download/v0.3.0/t3harbor-agent_0.3.0_${OS}_${ARCH}.tar.gz" | tar -xz -C "$D" && $S install -m 0755 "$D/t3harbor-agent" /usr/local/bin/t3harbor-agent && t3harbor-agent --version
```

命令会自动识别 Linux / macOS 与架构，下载当前版本的 Release 包并安装到 `/usr/local/bin`（存在 `sudo` 时自动使用）。每次发版同时上传 `t3harbor-agent_<version>_checksums.txt` 用于 SHA-256 校验。

### 从源码构建

前端产物（`internal/web/dist`）不入库，首次构建需先生成：

```bash
cd web && pnpm install && pnpm build && cd ..

go build -o bin/t3harbor ./cmd/t3harbor
go build -o bin/t3harbor-agent ./cmd/t3harbor-agent
```

也可以直接安装 agent：

```bash
go install github.com/myflv/t3-harbor/cmd/t3harbor-agent@latest
```

### 启动 Hub（二进制）

```bash
./bin/t3harbor \
  --addr :7443 \
  --data-dir ./data \
  --domain t3.100172.xyz
```

首次启动会在数据目录创建 `harbor.db`。**没有传入 `--admin-password` 时不会自动建号**，打开控制台会进入初始化向导；传入 `--admin-password`（或设置环境变量 `T3HARBOR_ADMIN_PASSWORD`）则在首次启动时直接创建管理员，适合自动化部署。

常用参数：

| 参数 | 默认 | 说明 |
|---|---|---|
| `--addr` | `:18443` | 监听地址（同一端口同时接受 HTTPS 与 HTTP）；也是默认对外端口 |
| `--data-dir` | `./data` | SQLite、证书、ACME 账户密钥等状态 |
| `--domain` | 空 | 公共域名；也可在控制台「域名管理」里配置。为空时只能访问控制台，不能暴露环境 |
| `--public-port` | 监听端口 | 生成 URL 时使用的对外端口（放在四层/七层反代后面时改成 443 等；留空则跟随监听端口） |
| `--admin-user` / `--admin-name` | `admin` / `管理员` | 配合 `--admin-password` 使用的初始管理员登录名与姓名 |
| `--admin-password` | 环境变量 `T3HARBOR_ADMIN_PASSWORD`；都为空则走初始化向导 | 首次启动直接创建管理员 |
| `--version` | | 打印版本 |

### 接入主机

控制台点「添加主机」，得到一次性令牌和两条可复制的命令：

```bash
V=0.3.0; OS=$(uname -s | tr '[:upper:]' '[:lower:]'); ARCH=$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/'); D=$(mktemp -d); S=$(command -v sudo 2>/dev/null || :); curl -fsSL "https://github.com/myflv/t3-harbor/releases/download/v0.3.0/t3harbor-agent_0.3.0_${OS}_${ARCH}.tar.gz" | tar -xz -C "$D" && $S install -m 0755 "$D/t3harbor-agent" /usr/local/bin/t3harbor-agent && t3harbor-agent --version
t3harbor-agent --hub https://connect.t3.100172.xyz:7443 --token t3h_...
```

agent 参数：

| 参数 | 默认 | 说明 |
|---|---|---|
| `--hub` | 环境变量 `T3HARBOR_HUB` | Hub 地址，如 `https://connect.example.com:18443`；Hub 使用 HTTP 模式时填 `http://...:7443` |
| `--token` | 环境变量 `T3HARBOR_TOKEN` | 主机令牌（`t3h_...`） |
| `--data-dir` | `~/.t3harbor` | agent 状态目录：`state.json`、`logs/<env>.log`、`run/<env>.pid`、`t3/<env>`（托管环境的默认 t3code 数据目录） |
| `--t3` | `t3` | t3 CLI 可执行文件路径 |
| `--ca` | 空 | 信任 Hub 证书的 PEM CA 包（推荐，Hub 用自签或私有 CA 时） |
| `--insecure` | `false` | 跳过 Hub 证书校验（仅自签且无法提供 CA 时临时使用；HTTP 模式不需要） |

主机在线后，在面板「环境」里添加环境（选择主机、名称、模式），agent 收到同步后会启动（或附着）对应的 t3code，并在几十秒内变为运行中。环境运行后即可「配对」生成二维码，或直接访问 `https?://<env>.<domain>:<port>/`。

建议用 systemd 或 launchd 让 `t3harbor-agent` 常驻。agent 退出**不会**杀掉它托管的 t3code；再次启动 agent 时若发现原进程仍在（通过 `state.json` + pid 文件 + 端口探测核对），会直接接管（adopt），不会重复启动。

## 域名管理（域名 + DNS + 证书）

管理入口：左侧「域名管理」。推荐顺序：

1. **填写域名与网络**：访问域名（如 `t3.100172.xyz`）、对外端口（如 `7443`，留空跟随监听端口）、访问协议（HTTPS / HTTP）、服务器 IPv4（必填其一）与 IPv6（可选）。
2. **选择 DNS 服务商并填写云平台账号**：例如腾讯云 DNSPod 的 `SecretId` / `SecretKey`（建议只授予 DNS 记录编辑权限的子账号）。同一套账号会同时用于自动写入解析记录和 ACME 证书申请；**HTTP 模式下可以不填**，只手动配置解析或使用 IP 直连。
3. **保存域名与 DNS 配置**。
4. **DNS 解析记录**卡片会列出需要生效的记录：`connect.<域名>` 与 `*.<域名>` 的 A（和/或 AAAA）。配置了账号可点「自动写入解析记录」由 Hub 调用云平台 API 创建/更新记录（并把重复记录合并为一条）；也可以手动在 DNS 服务商处添加。点「运行访问检查」验证解析与证书覆盖。
5. **HTTPS 证书**：HTTPS 模式下可以使用自签证书、上传自己的证书，或填写 ACME 邮箱后点「申请 / 续期证书」。HTTP 模式下无需证书与 ACME 配置，页面会自动隐藏 ACME 与证书提示；切回 HTTPS 后原有证书仍可用。

> 切换 HTTP/HTTPS 只改变生成的访问链接（`http://` ↔ `https://`）与页面提示，无需重启 Hub：同一监听端口同时接受 HTTP 与 HTTPS 连接。注意 HTTP 模式下 Cookie 与配对链接都是明文传输，仅建议内网、自用或临时调试。

### 自签证书

首次启动自动生成（ECDSA P-256），覆盖当前域名、`*.域名`、`connect.域名`、`localhost`、`127.0.0.1`、`::1`。修改访问域名后会自动重签。浏览器和 agent 需要信任它或跳过校验；适合内网与首次验证。

### 上传证书

在「域名管理」粘贴证书链与私钥（PEM）。Hub 会校验：能被解析为证书与对应私钥、未过期、且覆盖 `connect.<domain>` 与 `probe.<domain>`（泛域名 `*.<domain>` 也可）。证书热加载，无需重启。

### ACME DNS-01

填写 ACME 邮箱，确认上方已配置 DNS 服务商账号并保存，点「申请 / 续期证书」。Hub 会为 `<domain>` 与 `*.<domain>` 创建订单，写入 `_acme-challenge.<domain>` 的 TXT 记录，等待 20 秒传播后完成校验并落盘证书；之后每 10 分钟检查一次，剩余 30 天内自动续期（`autoRenew` 可关）。目录地址默认 Let's Encrypt 生产环境，调试时可切到 staging 目录。一个环境地址只需泛域名 + 根域名一张证书，不需要为每台主机单独申请。

| 服务商 | 需要填写（除邮箱外） | 说明 |
|---|---|---|
| 腾讯云 DNSPod（默认） | `SecretId`、`SecretKey` | TC3-HMAC-SHA256 签名，`dnspod.tencentcloudapi.com`；支持 TXT 与 A/AAAA 写入 |
| Cloudflare | API Token | `Bearer` 认证，要求对目标 Zone 有 DNS 编辑权限；自动写入时强制 `proxied: false` |
| 阿里云 Alidns | `AccessKey ID`、`AccessKey Secret` | RPC 风格 HMAC-SHA1 签名 |
| 华为云 DNS | `AccessKey`、`SecretKey`，可选 `Project ID` | SDK-HMAC-SHA256 签名；仅当填写了 Project ID 时才发送 `X-Project-Id` |
| AWS Route 53 | `AccessKey`、`SecretKey`、`Region`（默认 `us-east-1`） | SigV4 XML API，TXT 按值匹配，A/AAAA 用 UPSERT |
| 自定义 Hook | 一条 Shell 命令 | 以 `sh -c` 执行，环境变量：`T3HARBOR_DNS_ACTION=present\|cleanup\|upsert`、`T3HARBOR_DNS_FQDN`、`T3HARBOR_DNS_VALUE`、`T3HARBOR_DNS_TYPE`（TXT / A / AAAA）；退出码 0 表示成功。可对接未内建的 DNS 服务商或内网 DNS |

凭据保存后 API 只返回「是否已配置」，永不回显明文；更新时留空表示保持不变，输入 `__clear__` 表示清除。

> 说明：DNS 服务商的请求构造、签名头、记录增删与更新逻辑有单元测试（用假 HTTP 端点验证请求路径、签名头与请求体），但仓库内没有真实云账号凭据，**未在真实云 DNS 上端到端签发过证书或写入过解析记录**。正式上线前请用 staging 目录或测试域名实际跑一次。

## 安全说明

- 密码使用 Argon2id；登录 Cookie `t3harbor_session` 为 HttpOnly、SameSite=Lax、30 天；Cookie 中是不透明随机令牌，数据库只保存 SHA-256。
- 首次启动初始化接口只在没有任何账号时可用，创建第一个管理员后立即关闭并返回 409；同样有 IP 限流与写请求的 `Origin` 校验。
- 同一 IP 每分钟最多 30 次登录尝试；单账号连续 5 次密码错误锁定 5 分钟；停用账号立即拒绝登录。
- 所有写操作校验 `Origin`/`Host`；跨站请求返回 403。
- 主机令牌、证书私钥、DNS 凭据在 API 响应中均被脱敏；主机令牌只在创建/轮换时返回一次。
- 环境代理不会信任客户端传入的 `X-Forwarded-For`，并从上游响应中重写指向回环地址的 `Location`。
- 审计日志记录操作人、动作、对象、详情、IP 与结果；普通成员只能看到自己的记录。
- 默认监听所有网卡。若放在 CDN 或四层/七层反向代理后面，请确认 `--addr`、`--public-port` 与实际对外端口一致，并限制对监听端口的访问来源。
- HTTP 模式不加密传输（Cookie、配对码、页面内容都会明文经过网络）；对外公开使用时请切回 HTTPS。

## API 概览

除 `/api/health`、`/api/setup`、`/api/auth/login` 外均需登录 Cookie；`/api/users*`、`/api/settings*` 仅管理员。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/health` | 健康检查（服务名、版本、时间与数据库连通性） |
| GET/POST | `/api/setup` | 查询是否需要初始化向导 / 创建首个管理员并自动登录（仅无账号时可用） |
| POST | `/api/auth/login` | 登录，下发会话 Cookie |
| POST | `/api/auth/logout` | 退出当前登录会话 |
| GET | `/api/auth/me` | 当前用户与控制台元信息（含域名、协议、端口） |
| POST | `/api/auth/password` | 修改自己的密码（会撤销其他登录会话） |
| GET/POST | `/api/users` | 用户列表 / 创建用户 |
| PATCH/DELETE | `/api/users/{id}` | 改名、改角色、启用/停用 / 删除（资源转交管理员） |
| POST | `/api/users/{id}/password` | 重置密码，返回一次性新密码并撤销其会话 |
| GET/POST | `/api/hosts` | 主机列表 / 创建主机（返回一次性令牌） |
| DELETE | `/api/hosts/{id}` | 移除主机（级联移除环境，不删主机数据） |
| POST | `/api/hosts/{id}/token` | 轮换主机令牌并踢掉旧连接 |
| GET/POST | `/api/envs` | 环境列表 / 创建环境（同时下发同步） |
| PATCH/DELETE | `/api/envs/{id}` | 启动/停止（`desiredRunning`） / 移除环境 |
| POST | `/api/envs/{id}/pair` | 调用 `t3 pair` 生成一次性配对码与公网配对地址 |
| POST | `/api/envs/{id}/devices/{sessionId}/revoke` | 撤销设备会话 |
| GET | `/api/devices` | 所有环境汇总的设备会话 |
| GET | `/api/overview` | 概览统计、告警、最近配对与最近动态 |
| GET | `/api/audit?limit=200` | 审计日志 |
| GET | `/api/settings` | 控制台元信息与证书/ACME 脱敏配置 |
| PUT/POST | `/api/settings/domain` | 保存访问域名、协议（`http`/`https`）、对外端口、服务器 IPv4/IPv6 |
| POST | `/api/settings/dns/apply` | 用已配置的 DNS 服务商账号写入 `connect.<域名>` 与 `*.<域名>` 的 A/AAAA 记录 |
| PUT | `/api/settings/acme` | 保存 DNS 服务商账号与 ACME 配置（密钥支持留空保留与 `__clear__`） |
| POST | `/api/settings/tls/self-signed` | 重新生成自签证书 |
| POST | `/api/settings/tls/upload` | 上传自定义证书 |
| POST | `/api/settings/tls/issue` | 按当前 ACME 配置签发/续期证书（最长约 4 分钟） |
| POST | `/api/settings/check` | 访问检查（域名解析、逐条记录、泛域名解析与证书覆盖） |

主机端通信协议（WebSocket `/tunnel` + yamux 流首行 JSON 帧）定义在 `internal/protocol`：控制操作 `sync`、`pair`、`devices.list`、`device.revoke`，以及 `http` 数据流。

## 测试

```bash
go test ./...
go vet ./...
go test -race ./internal/hub/ ./internal/agent/ ./internal/protocol/
```

测试覆盖：

- **单元**：协议帧编解码与长度限制、密码哈希/校验、会话 ID/时间解析/退避、TLS 证书生成与握手解析、六个 DNS 适配器的请求构造/签名头/记录增删与更新（腾讯云、Cloudflare、阿里云、华为云、Route 53、Hook）。
- **Hub HTTP**：健康检查、SPA 回退与安全响应头、未知 API 404、CSRF `Origin` 校验、Host 分流与 404/503 页面、首次启动初始化向导、登录/改密/锁定/停用/限流、用户管理与多租户隔离、环境校验与生命周期、主机令牌轮换、设备撤销、自签/上传证书、ACME 配置密钥脱敏与 `__clear__`、无域名降级、域名协议/IP 校验、DNS 自动写入与失败结果、访问检查。
- **双协议监听**：同一端口分别用 HTTP 与 HTTPS 请求验证均返回 200。
- **隧道端到端**：真实 WebSocket + yamux 的假 agent 对接真实 Hub，验证同步、HTTP 代理（含 WebSocket 升级能力所依赖的流式转发）、伪造 `X-Forwarded-For` 剥离、`Location` 重写、配对 URL 重写、设备列表与撤销、离线 503、令牌轮换踢连接。
- **Agent 集成**：测试进程内起真实 Hub（启用后台循环）+ 真实 agent + 假 `t3` 可执行文件，覆盖托管启动/停止/重启同端口、配对两次令牌不同、设备列表与撤销、attach 模式不杀外部进程、agent 重启接管（adopt）、移除环境停止进程。

此外在开发过程中用真实 t3code v0.1.18 二进制 + 真实 Hub/Agent + Chromium（Playwright）做过浏览器端到端验证：登录、建主机/环境、托管启动 t3code、二维码配对与第二设备真实配对、设备撤销、启停环境、成员隔离、改密、审计导出等全链路通过。

## 发版（基于 tag）

发版只认版本标签，`main` 合并不会触发正式发布：

```bash
git tag v0.3.0
git push origin v0.3.0
```

推送 `vX.Y.Z` 标签后，GitHub Actions 会自动：

1. 运行前端构建、`gofmt`、`go vet`、`go test -race`；
2. 仅构建并推送服务端 Hub 多架构镜像到 GHCR（`linux/amd64` / `linux/arm64`）：
   - `ghcr.io/myflv/t3-harbor:0.3.0`（版本）、`:0.3`（次版本）、`:latest`、`:sha-xxxxxxx`
3. 在 GitHub Release 中自动生成变更说明，并上传客户端 `t3harbor-agent` 二进制与校验文件：
   - `t3harbor-agent_0.3.0_linux_amd64.tar.gz`
   - `t3harbor-agent_0.3.0_linux_arm64.tar.gz`
   - `t3harbor-agent_0.3.0_darwin_amd64.tar.gz`
   - `t3harbor-agent_0.3.0_darwin_arm64.tar.gz`
   - `t3harbor-agent_0.3.0_checksums.txt`（SHA-256）

说明：

- 版本号会注入二进制与镜像：`t3harbor --version`、控制台页脚、`/api/health` 以及 agent 上报的版本都显示 `0.3.0`。
- 预发布标签（如 `v0.4.0-rc.1`）只生成 `0.4.0-rc.1` 与 `sha-*`，不会移动 `latest` 和 `0.4`。
- 普通分支推送不触发 CI（只认版本标签，避免和发版重复跑）；PR 会跑测试与构建校验但不推送镜像；也可以在 Actions 页面手动触发。
- 生产部署建议锁定版本标签（如 `ghcr.io/myflv/t3-harbor:0.3.0`），升级时改标签重启即可；`latest` 始终指向最新正式版。

## 目录结构

```
cmd/t3harbor/        Hub 入口（TLS/HTTP 同端口监听、优雅退出）
cmd/t3harbor-agent/  Agent 入口
internal/protocol/   Hub↔Agent 线协议（帧、控制操作、环境规格/状态）
internal/agent/      主机端守护：隧道重连、yamux 流处理、t3code 进程监管、t3 CLI 封装
internal/hub/        Hub 核心
  server.go          组装、路由分发、Host 分流、SPA 托管、健康检查
  listener.go        同端口 HTTP/HTTPS 协议识别监听
  api*.go            控制台 API（初始化、认证、用户、主机、环境、设备、概览、审计、设置）
  store.go / schema.sql  SQLite 持久化（WAL、外键级联）
  auth.go            Argon2id、会话 Cookie、限流与锁定
  tunnel.go          隧道管理器（WebSocket+yamux 服务端、控制调用、连接替换）
  proxy.go           环境反向代理（流式、头处理、错误页）
  certs.go           CertManager（自签/上传/热加载/访问检查）
  acme.go            ACME DNS-01 订单与续期
  dns.go             六个 DNS 适配器：TXT 记录与 A/AAAA 记录管理
internal/web/        前端产物嵌入（go:embed dist）
web/                 Vue 3 + Vite 控制台
  src/pages/         概览 / 环境 / 设备 / 用户 / 域名管理 / 审计日志
  src/components/    弹窗、配对二维码、命令面板、图标
  src/store.js       真实 API 调用、轮询与视图状态
  src/style.css      设计 token 与组件样式
docs/architecture.md 架构设计文档
Dockerfile           多阶段构建（web → build → hub 镜像）
docker-compose.yml   host 网络编排示例
.github/workflows/ci.yml  CI：测试、发布 Hub 镜像与 Release 客户端二进制
```
