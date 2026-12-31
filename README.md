# T3 Harbor

自托管的多用户 T3 Connect 服务：把位于 NAT、家庭宽带或内网后面的多台 **t3code** 主机，通过一台 Hub 统一接入。主机端 agent 主动出站建立隧道，不需要公网 IP、端口映射或第三方隧道服务；浏览器只访问一个端口，由 Hub 按子域名把流量送到对应环境。支持 HTTPS 与 HTTP 同端口访问；HTTPS 默认使用自签证书，配置域名与云平台 DNS 凭据后启动时自动通过 ACME DNS-01 申请受信任证书（腾讯云、Cloudflare、阿里云、华为云、Route 53、自定义 Hook）。

- **Hub**（`t3harbor`）：单二进制。控制台面板、账号与权限、首次启动初始化向导、子域名路由、TLS 终结、隧道服务端、启动时自动申请证书、审计日志；部署配置（域名、端口、协议、DNS 凭据）全部来自环境变量；前端（Vue 3）通过 `go:embed` 打进二进制。
- **主机端 Agent**（`t3harbor-agent`）：常驻守护进程。出站连接 Hub，托管启动并监管本机 t3code 进程，转发环境流量，代 Hub 执行 `t3 pair` 与设备会话管理。
- **存储**：单节点 SQLite（WAL 模式，纯 Go 驱动，无 CGO），数据目录只需备份一个 `harbor.db` 与证书状态。

架构细节见 [docs/architecture.md](docs/architecture.md)。

## 功能

| 模块 | 能力 |
|---|---|
| 初始化向导 | 首次启动打开控制台即进入初始化向导：设置管理员姓名/登录名/密码，创建后自动登录；之后不再开放 `/api/setup`。管理员账号只能通过初始化向导创建，不提供环境变量或命令行参数预置 |
| 访问方式 | 单端口 + 子域名分流：`connect.<domain>` 是控制台，`<env>.<domain>` 是环境，环境名是单个 DNS 标签（如 `box1.t3.example.com`）。同一端口同时接受 HTTPS 与 HTTP 连接（按首字节自动识别）；访问协议由环境变量 `T3HARBOR_SCHEME` 决定 |
| 账号 | 仅管理员可在面板内建号，无自助注册与邀请码；角色分管理员与成员；成员只能看到自己名下的主机、环境与设备；管理员可启停、改角色、删号（资源自动转交）与重置密码 |
| 登录与会话 | Argon2id 密码哈希、HttpOnly + SameSite=Lax Cookie、30 天登录会话、DB 只存令牌哈希、单会话可撤销、改密/重置密码会踢掉其他设备；IP 级登录限流 + 账号失败锁定；未知账号使用假哈希防止时序枚举 |
| 主机接入 | 每主机一条 `t3h_...` 令牌，只在创建/轮换时显示一次，库里只存 SHA-256；可随时轮换，旧令牌立即失效并断开现有隧道 |
| 环境生命周期 | 两种模式：`managed`（agent 托管启动 `t3 serve`，自动分配 `127.0.0.1:3780+` 端口，进程组停止，崩溃指数退避重启，重启 agent 会接管已有进程）与 `attach`（附着主机上已有的 t3code，只探测端口，不启停进程）；支持启动/停止（`desiredRunning`）、移除；移除环境不会删除主机上的 t3code 数据目录 |
| 配对 | 由主机端现场执行真实 `t3 pair`，Hub 把配对地址改写为公网环境地址 `https?://<env>.<domain>:<port>/pair#token=...`；一码一用，默认 5 分钟（服务端允许 60–3600 秒），面板内二维码 + 倒计时 + 重新生成 |
| 设备会话 | 通过隧道调用 `t3 auth session list/revoke`，按环境汇总设备（标签、系统、浏览器、IP、最近活跃、到期时间），30 天会话可单独撤销；≥7 天到期在概览告警；主机离线时标注 stale |
| 隧道 | Agent 出站 WebSocket（`/tunnel`，`Authorization: Bearer t3h_...`）+ yamux 多路复用；控制流与 HTTP 数据流分离；单主机新连接会替换旧连接；Hub 不可达时 agent 指数退避重连（1s→30s），重连后自动同步期望状态；断线不影响本机 t3code |
| 反向代理 | 按 Host 分流到环境；HTTP/1.1 流式转发（`FlushInterval=-1`，SSE/流式输出即时到达），支持 WebSocket 升级；剥离客户端伪造的 `X-Forwarded-For`，设置 `X-Forwarded-Host/Proto`，重写指向 `127.0.0.1/localhost` 的绝对 `Location`；未知环境返回中文 404 页，主机离线返回带 `Retry-After: 5` 的 503 提示页 |
| 部署配置 | 全部通过环境变量：`T3HARBOR_DOMAIN`（访问域名）、`T3HARBOR_PORT`（监听端口，同时用于访问地址）、`T3HARBOR_SCHEME`（`https` / `http`）、`T3HARBOR_DNS_PROVIDER`、`T3HARBOR_DNS_AK` / `T3HARBOR_DNS_SK`（云平台 DNS 凭据）。控制台不再提供域名管理页面 |
| HTTPS 证书 | 启动时自动处理：先生成自签 ECDSA P-256 兜底证书（覆盖 `<domain>`、`*.<domain>`、`connect.<domain>`、`localhost`、`127.0.0.1`、`::1`）；当协议为 HTTPS、已配置域名且 DNS 凭据完整时，在开始监听前自动申请 `<domain>` 与 `*.<domain>` 的 ACME DNS-01 证书，失败则记录错误并继续用自签证书提供服务，后台每 10 分钟重试；ACME 证书 30 天内自动续期，热加载无需重启 |
| 安全 | 写 API 校验 `Origin` 与 `Host`；未知 `/api` 返回 JSON 404；控制台 HTML 带 CSP、X-Frame-Options、X-Content-Type-Options、Referrer-Policy；DNS 凭据只从环境变量读取，不落库、不回显；证书私钥与主机令牌永不回显；审计日志记录初始化、登录、账号、主机、环境、配对、撤销、证书申请/续期等操作，保留 90 天，可导出 CSV/JSON |
| CI / 发布 | GitHub Actions：前端构建 + `gofmt` + `go vet` + `go test -race` + 二进制构建；**推送 `vX.Y.Z` 标签即发版**：服务端自动构建并推送多架构（amd64/arm64）镜像 `ghcr.io/myflv/t3-harbor`，客户端 `t3harbor-agent` 以二进制形式（linux/darwin × amd64/arm64）上传到 GitHub Release；普通分支推送不触发，PR 只做测试与构建校验，也可手动触发 |

## 快速开始

### 前置

- **Hub**：Go 1.21+、Node 22+、pnpm（仅构建前端时需要；前端产物已嵌入二进制，运行时不依赖 Node）
- **主机**：Go 1.21+、t3code CLI（`t3`）可执行文件（`--t3` 可指定路径，默认从 `PATH` 找 `t3`）
- **DNS**：在 DNS 服务商处把 `connect.<域名>` 与 `*.<域名>` 解析到 Hub 服务器（`A`/`AAAA` 记录均可）。如果使用 HTTPS 自动签发证书，还需要通过环境变量提供有 DNS 记录编辑权限的云平台账号，供 ACME DNS-01 写入 `_acme-challenge` TXT 记录
- **端口**：HTTPS/HTTP 共用一个监听端口，由 `T3HARBOR_PORT` 指定。例如希望访问 `https://connect.t3.100172.xyz:7443` 与环境 `https://box1.t3.100172.xyz:7443`，设置 `T3HARBOR_PORT=7443` 即可（生成的链接端口跟随该端口）

### Docker 部署（推荐）

镜像由 CI 自动发布到 GHCR（推送 `vX.Y.Z` 标签发版：版本标签 `X.Y.Z`、`X.Y` 与 `latest`；支持 `linux/amd64` 与 `linux/arm64`）：

```bash
# 直接使用 host 网络；用本机目录保存 SQLite、证书与 ACME 状态
mkdir -p /opt/t3harbor/data
sudo chown -R 10001:10001 /opt/t3harbor/data

docker run -d --name t3harbor --restart unless-stopped \
  --network host \
  -e T3HARBOR_DOMAIN=t3.100172.xyz \
  -e T3HARBOR_PORT=7443 \
  -e T3HARBOR_DNS_AK=你的SecretId \
  -e T3HARBOR_DNS_SK=你的SecretKey \
  -v /opt/t3harbor/data:/data \
  ghcr.io/myflv/t3-harbor:latest
```

- 打开控制台：`https://connect.t3.100172.xyz:7443`。首次启动会在开始监听前自动申请 ACME 证书；申请失败时回退为自签证书（浏览器提示不安全属正常）并继续启动，日志会打印原因，后台每 10 分钟重试。
- 首次打开会进入**初始化向导**，创建管理员账号后自动进入控制台。管理员账号只能通过向导创建，不提供环境变量或命令行参数。
- 如果暂时不想配置 DNS 账号，可以加 `-e T3HARBOR_SCHEME=http` 使用 `http://connect.t3.100172.xyz:7443`（不申请证书）；或保留 HTTPS 不填 AK/SK，先用自签证书访问。
- 使用 `--network host` 后不需要 `-p` 映射；`T3HARBOR_PORT=7443` 同时决定监听端口和链接里的端口。
- 数据目录必须允许容器内 uid `10001` 写入（上面已 `chown`）。备份该目录即可（`harbor.db`、证书状态与 ACME 账户密钥）。
- GHCR 包首次发布后默认可能为私有：到 GitHub 仓库 → Packages → 对应包 → Package settings 把可见性改为 Public，或先 `docker login ghcr.io`。若仓库是公开的且包仍不可拉取，也在同一处检查 visibility。

也可以使用仓库里的 `docker-compose.yml`（已配置 `network_mode: host`）：

```bash
cp .env.example .env    # 填 T3HARBOR_DOMAIN、T3HARBOR_PORT、T3HARBOR_DNS_AK / T3HARBOR_DNS_SK（或 T3HARBOR_SCHEME=http）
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

Hub 的运维配置全部通过环境变量提供，不再使用命令行参数（仅保留 `--version`）；客户端 `t3harbor-agent` 才使用命令行参数。

```bash
T3HARBOR_DOMAIN=t3.100172.xyz \
T3HARBOR_PORT=7443 \
T3HARBOR_DNS_AK=你的SecretId \
T3HARBOR_DNS_SK=你的SecretKey \
./bin/t3harbor
```

首次启动会在数据目录创建 `harbor.db`，并且**不会自动创建管理员**；打开控制台进入初始化向导创建第一个管理员账号。

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `T3HARBOR_DOMAIN` | 空 | 公共域名；为空时只能访问控制台，不能暴露环境 |
| `T3HARBOR_PORT` | `18443` | 监听端口，同时用于生成控制台与环境访问地址（填 `7443` 即 `https://connect.<域名>:7443`） |
| `T3HARBOR_SCHEME` | `https` | `https`（启用证书，配置 DNS 凭据后启动时自动申请 ACME 证书）或 `http`（不申请证书，不需要 DNS 账号） |
| `T3HARBOR_DATA_DIR` | `./data` | SQLite、证书状态与 ACME 账户密钥目录；镜像内设为 `/data` |
| `T3HARBOR_DNS_PROVIDER` | 空 | DNS 服务商：`tencentcloud`（默认）、`cloudflare`、`aliyun`、`huawei`、`route53`、`hook`。留空且填写了 AK/SK 时按 `tencentcloud` 处理 |
| `T3HARBOR_DNS_AK` | 空 | 云平台 DNS 凭据：腾讯云 SecretId、阿里云 AccessKey ID、华为云 AK、Route 53 AK；Cloudflare 可填 API Token |
| `T3HARBOR_DNS_SK` | 空 | 云平台 DNS 凭据：腾讯云 SecretKey、阿里云 AccessKey Secret、华为云 SecretKey、Route 53 SecretKey |
| `T3HARBOR_DNS_TOKEN` | 空 | 可选，Cloudflare API Token（优先于 `T3HARBOR_DNS_AK`） |
| `T3HARBOR_DNS_HOOK` | 空 | 可选，自定义 Hook 命令（`T3HARBOR_DNS_PROVIDER=hook`） |
| `T3HARBOR_ACME_EMAIL` | 空 | 可选，ACME 账户邮箱 |
| `T3HARBOR_ACME_DIRECTORY_URL` | Let's Encrypt 生产目录 | 可选，ACME 目录地址（调试时改成 staging 目录） |
| `T3HARBOR_ROUTE53_REGION` | `us-east-1` | 可选，Route 53 区域 |
| `T3HARBOR_HUAWEI_PROJECT_ID` | 空 | 可选，华为云 Project ID |

`T3HARBOR_ADMIN_PASSWORD` 等预置管理员的环境变量/参数已移除：管理员账号只能通过控制台初始化向导创建。

### 接入主机

控制台点「添加主机」，得到一次性令牌和两条可复制的命令：

```bash
V=0.3.0; OS=$(uname -s | tr '[:upper:]' '[:lower:]'); ARCH=$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/'); D=$(mktemp -d); S=$(command -v sudo 2>/dev/null || :); curl -fsSL "https://github.com/myflv/t3-harbor/releases/download/v0.3.0/t3harbor-agent_0.3.0_${OS}_${ARCH}.tar.gz" | tar -xz -C "$D" && $S install -m 0755 "$D/t3harbor-agent" /usr/local/bin/t3harbor-agent && t3harbor-agent --version
t3harbor-agent --hub https://connect.t3.100172.xyz:7443 --token t3h_...
```

agent 参数：

| 参数 | 默认 | 说明 |
|---|---|---|
| `--hub` | 必填 | Hub 地址，如 `https://connect.example.com:18443`；Hub 使用 HTTP 模式时填 `http://...:7443` |
| `--token` | 必填 | 主机令牌（`t3h_...`） |
| `--data-dir` | `~/.t3harbor` | agent 状态目录：`state.json`、`logs/<env>.log`、`run/<env>.pid`、`t3/<env>`（托管环境的默认 t3code 数据目录） |
| `--t3` | `t3` | t3 CLI 可执行文件路径 |
| `--ca` | 空 | 信任 Hub 证书的 PEM CA 包（推荐，Hub 用自签或私有 CA 时） |
| `--insecure` | `false` | 跳过 Hub 证书校验（仅自签且无法提供 CA 时临时使用；HTTP 模式不需要） |

主机在线后，在面板「环境」里添加环境（选择主机、名称、模式），agent 收到同步后会启动（或附着）对应的 t3code，并在几十秒内变为运行中。环境运行后即可「配对」生成二维码，或直接访问 `https?://<env>.<domain>:<port>/`。

建议用 systemd 或 launchd 让 `t3harbor-agent` 常驻。agent 退出**不会**杀掉它托管的 t3code；再次启动 agent 时若发现原进程仍在（通过 `state.json` + pid 文件 + 端口探测核对），会直接接管（adopt），不会重复启动。

## 域名、DNS 与 HTTPS 证书

Hub 不再提供控制台的「域名管理」页面，所有相关配置统一由环境变量提供（见上表），修改后重启容器/进程生效。

启动时的证书处理顺序：

1. 生成自签 ECDSA P-256 证书兜底（覆盖当前域名、`*.域名`、`connect.域名`、`localhost`、`127.0.0.1`、`::1`）；如果已有持久化的自签证书且域名变化会自动重签。
2. 当 `T3HARBOR_SCHEME=https`（默认）、`T3HARBOR_DOMAIN` 非空、且配置了 DNS 服务商与凭据时，在开始监听端口前向 Let's Encrypt 申请 `<domain>` 与 `*.<domain>` 的 DNS-01 证书：写入 `_acme-challenge.<domain>` 的 TXT 记录，等待 20 秒传播后完成校验并落盘，成功后立即改用正式证书。已有且剩余有效期超过 30 天的 ACME 证书会直接复用。
3. 申请失败（凭据错误、DNS 传播慢等）不会阻止启动：日志打印失败原因，继续使用自签证书服务，后台每 10 分钟重试一次；正式证书剩余 30 天内时也会自动续期。证书更新后热加载，无需重启。

需要手动在 DNS 服务商处添加 `connect.<域名>` 与 `*.<域名>` 的 A/AAAA 解析；ACME DNS-01 只需要云平台账号能编辑该域名的 TXT 记录（建议使用仅授予 DNS 编辑权限的子账号）。

### 自签证书

未配置 DNS 凭据、使用 `T3HARBOR_SCHEME=http` 或 ACME 尚未成功时，浏览器看到的是自签证书，需要信任该证书或跳过校验（Agent 可用 `--insecure` 或 `--ca`）。HTTP 模式不加密传输，Cookie 与配对链接会明文经过网络，仅建议内网、自用或临时调试。

### ACME 服务商凭据（环境变量）

| 服务商 | `T3HARBOR_DNS_PROVIDER` | 需要填写 | 说明 |
|---|---|---|---|
| 腾讯云 DNSPod（默认） | `tencentcloud` | `T3HARBOR_DNS_AK` = SecretId，`T3HARBOR_DNS_SK` = SecretKey | TC3-HMAC-SHA256 签名，`dnspod.tencentcloudapi.com` |
| Cloudflare | `cloudflare` | `T3HARBOR_DNS_TOKEN` 或 `T3HARBOR_DNS_AK` = API Token | `Bearer` 认证，要求对目标 Zone 有 DNS 编辑权限 |
| 阿里云 Alidns | `aliyun` | `T3HARBOR_DNS_AK` = AccessKey ID，`T3HARBOR_DNS_SK` = AccessKey Secret | RPC 风格 HMAC-SHA1 签名 |
| 华为云 DNS | `huawei` | `T3HARBOR_DNS_AK` / `T3HARBOR_DNS_SK`，可选 `T3HARBOR_HUAWEI_PROJECT_ID` | SDK-HMAC-SHA256 签名 |
| AWS Route 53 | `route53` | `T3HARBOR_DNS_AK` / `T3HARBOR_DNS_SK`，可选 `T3HARBOR_ROUTE53_REGION` | SigV4 XML API，默认 `us-east-1` |
| 自定义 Hook | `hook` | `T3HARBOR_DNS_HOOK` = 一条 Shell 命令 | 以 `sh -c` 执行，环境变量：`T3HARBOR_DNS_ACTION=present\|cleanup`、`T3HARBOR_DNS_FQDN`、`T3HARBOR_DNS_VALUE`、`T3HARBOR_DNS_TYPE=TXT`；退出码 0 表示成功 |

- `T3HARBOR_ACME_EMAIL` 可选；为空时注册不带联系邮箱的 ACME 账户。
- `T3HARBOR_ACME_DIRECTORY_URL` 可指向 Let's Encrypt staging 目录做调试。
- 凭据只从环境变量读取，不落库、不通过 API 返回；日志不会打印凭据或私钥。

> 说明：DNS 服务商的请求构造、签名头、记录增删与更新逻辑有单元测试（用假 HTTP 端点验证请求路径、签名头与请求体），但仓库内没有真实云账号凭据，**未在真实云 DNS 上端到端签发过证书**。正式上线前请用 staging 目录或测试域名实际跑一次，并观察 `docker compose logs -f hub` 中的 `acme:` 日志。

## 安全说明

- 密码使用 Argon2id；登录 Cookie `t3harbor_session` 为 HttpOnly、SameSite=Lax、30 天；Cookie 中是不透明随机令牌，数据库只保存 SHA-256。
- 首次启动初始化接口只在没有任何账号时可用，创建第一个管理员后立即关闭并返回 409；同样有 IP 限流与写请求的 `Origin` 校验。
- 同一 IP 每分钟最多 30 次登录尝试；单账号连续 5 次密码错误锁定 5 分钟；停用账号立即拒绝登录。
- 所有写操作校验 `Origin`/`Host`；跨站请求返回 403。
- 主机令牌、证书私钥永不回显，主机令牌只在创建/轮换时返回一次；DNS 凭据仅存在于环境变量中，不落库、不打印。
- 环境代理不会信任客户端传入的 `X-Forwarded-For`，并从上游响应中重写指向回环地址的 `Location`。
- 审计日志记录操作人、动作、对象、详情、IP 与结果；普通成员只能看到自己的记录。
- 默认监听所有网卡（`:<T3HARBOR_PORT>`）。若放在 CDN 或四层/七层反向代理后面，请确认 `T3HARBOR_PORT` 与实际对外端口一致，并限制对监听端口的访问来源。
- HTTP 模式不加密传输（Cookie、配对码、页面内容都会明文经过网络）；对外公开使用时请切回 HTTPS。

## API 概览

除 `/api/health`、`/api/setup`、`/api/auth/login` 外均需登录 Cookie；`/api/users*` 仅管理员。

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

主机端通信协议（WebSocket `/tunnel` + yamux 流首行 JSON 帧）定义在 `internal/protocol`：控制操作 `sync`、`pair`、`devices.list`、`device.revoke`，以及 `http` 数据流。

## 测试

```bash
go test ./...
go vet ./...
go test -race ./internal/hub/ ./internal/agent/ ./internal/protocol/
```

测试覆盖：

- **单元**：协议帧编解码与长度限制、密码哈希/校验、会话 ID/时间解析/退避、TLS 证书生成与握手解析、六个 DNS 适配器的请求构造/签名头/记录增删与更新（腾讯云、Cloudflare、阿里云、华为云、Route 53、Hook）。
- **Hub HTTP**：健康检查、SPA 回退与安全响应头、未知 API 404、CSRF `Origin` 校验、Host 分流与 404/503 页面、首次启动初始化向导、登录/改密/锁定/停用/限流、用户管理与多租户隔离、环境校验与生命周期、主机令牌轮换、设备撤销、自签证书与域名/协议配置、环境变量解析与校验、启动证书申请前置检查、无域名降级。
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
cmd/t3harbor/        Hub 入口（环境变量装配、启动申请证书、TLS/HTTP 同端口监听、优雅退出）
cmd/t3harbor-agent/  Agent 入口
internal/protocol/   Hub↔Agent 线协议（帧、控制操作、环境规格/状态）
internal/agent/      主机端守护：隧道重连、yamux 流处理、t3code 进程监管、t3 CLI 封装
internal/hub/        Hub 核心
  server.go          组装、路由分发、Host 分流、SPA 托管、健康检查
  listener.go        同端口 HTTP/HTTPS 协议识别监听
  api*.go            控制台 API（初始化、认证、用户、主机、环境、设备、概览、审计）
  config_env.go      环境变量配置（域名、端口、协议、DNS 凭据）
  store.go / schema.sql  SQLite 持久化（WAL、外键级联）
  auth.go            Argon2id、会话 Cookie、限流与锁定
  tunnel.go          隧道管理器（WebSocket+yamux 服务端、控制调用、连接替换）
  proxy.go           环境反向代理（流式、头处理、错误页）
  certs.go           CertManager（自签/热加载/域名变化重签）
  acme.go            ACME DNS-01 订单、启动申请与自动续期
  dns.go             六个 DNS 适配器：TXT 记录与 A/AAAA 记录管理
internal/web/        前端产物嵌入（go:embed dist）
web/                 Vue 3 + Vite 控制台
  src/pages/         概览 / 环境 / 设备 / 用户 / 审计日志
  src/components/    弹窗、配对二维码、命令面板、图标
  src/store.js       真实 API 调用、轮询与视图状态
  src/style.css      设计 token 与组件样式
docs/architecture.md 架构设计文档
Dockerfile           多阶段构建（web → build → hub 镜像）
docker-compose.yml   host 网络编排示例
.github/workflows/ci.yml  CI：测试、发布 Hub 镜像与 Release 客户端二进制
```
