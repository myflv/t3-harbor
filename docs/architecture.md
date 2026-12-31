# T3 Harbor 架构设计

本文档说明 T3 Harbor 的模块边界、关键数据流、状态与安全模型、失败恢复策略，以及从单节点走向多副本的演进路径。目标读者是维护者与部署者。

## 1. 目标与约束

**要做的事**

- 让 NAT / 内网里的多台主机上的 t3code 环境，通过一台 Hub 以 `https://<env>.<domain>:<port>` 暴露；主机不需要公网 IP、端口映射或第三方隧道。
- 一个控制台管理账号、主机、环境、配对设备、证书与审计；多用户与租户隔离。
- 单二进制、单端口、零外部依赖（不需要 Redis、消息队列、外部数据库、Nginx），部署与备份尽可能简单。

**明确不做的事**

- 不是为百万并发连接设计的网关。典型部署规模是几十台主机、几百个环境、少量并发用户；单节点 SQLite 与单进程足够。
- 不重写 t3code 的认证与协议。配对码签发、会话校验、设备列表与撤销都以真实 `t3` CLI / t3code 为真相源，Hub 只做协调、转发与展示。
- 不持久化配对码本身，不代理 t3code 的密码学材料。

**设计原则**

1. **控制面与数据面分离**：控制面走“一请求一响应”的 yamux 控制流；数据面走独立 HTTP 流，互不阻塞。
2. **Hub 持有期望状态，Agent 持有观察状态与执行权**：Hub 数据库是 `desiredRunning` 与环境配置的唯一真相源；域名、端口、协议与 DNS 凭据来自启动时的环境变量；Agent 只根据同步下来的规格对账本机进程。
3. **进程退出不破坏现场**：agent 重启/退出不杀 t3code；Hub 重启后 agent 自动重连并全量同步；移除配置不删主机上的 t3code 数据目录。
4. **失败要可解释**：每一种失败（主机离线、环境未运行、证书不匹配、配对失败）都有明确的 HTTP 状态码或中文提示，而不是静默挂起。
5. **模块化单体**：一个进程内按领域分包，边界用包和类型隔离；需要横向扩展时再按边界拆分，而不是提前引入分布式组件。

## 2. 系统上下文

```
                       ┌──────────────────────── 浏览器 ────────────────────────┐
                       │  https://connect.<domain>:<port>   控制台（Vue 3 SPA）  │
                       │  https://<env>.<domain>:<port>     环境（t3code Web）   │
                       └───────────────┬─────────────────────────────────────────┘
                                       │ 单端口 TLS（18443 或反代后的 443）
                                       ▼
┌──────────────────────────────────────── Hub 进程 (t3harbor) ────────────────────────────────────────┐
│  TLS 终结（CertManager 热加载）                                                                      │
│  Host 分流：/tunnel → 隧道服务端；connect.<d> → 控制台 API + 嵌入式 SPA；<env>.<d> → 环境反向代理    │
│                                                                                                       │
│  ┌───────────┐  ┌───────────┐  ┌──────────────┐  ┌─────────────┐  ┌──────────────┐  ┌─────────────┐  │
│  │  auth     │  │  api      │  │  TunnelMgr   │  │  EnvProxy   │  │  CertManager │  │  ACME/DNS   │  │
│  │ 会话/限流 │  │ 账号/主机 │  │ 控制流+路由  │  │ 流式代理    │  │ 自签/热加载  │  │ 启动签发/续期│  │
│  └─────┬─────┘  └─────┬─────┘  └──────┬───────┘  └──────┬──────┘  └──────┬───────┘  └──────┬──────┘  │
│        └──────────────┴───────────────┴─────────────────┴────────────────┴─────────────────┘         │
│                                    Store（SQLite WAL，单写连接）                                     │
└───────────────────────────────────────────────┬─────────────────────────────────────────────────────┘
                                                │ WebSocket /tunnel（agent 出站，Bearer t3h_...）
                                                │ 之上 yamux：控制流 + HTTP 数据流
                    ┌───────────────────────────┼───────────────────────────┐
                    ▼                           ▼                           ▼
          ┌──────────────────┐        ┌──────────────────┐        ┌──────────────────┐
          │ Agent（主机 A）  │        │ Agent（主机 B）  │        │ Agent（主机 C）  │
          │ supervisor 对账  │        │ 托管/附着 t3code │        │ 127.0.0.1:3780+  │
          │ 127.0.0.1:3780   │        │ 本地 CLI 代理    │        │ ...              │
          └──────────────────┘        └──────────────────┘        └──────────────────┘
```

## 3. 模块边界与职责

| 位置 | 职责 | 不负责 |
|---|---|---|
| `cmd/t3harbor` | 组合根：`hub.ConfigFromEnv` 读取 `T3HARBOR_*` 环境变量、注入 `web.Assets()`、启动前 `EnsureCertificate` 申请 ACME 证书、用 `Server.WrapListener` 包装监听器（HTTP/HTTPS 同端口）、信号优雅退出；仅保留 `--version` 参数 | 业务逻辑 |
| `cmd/t3harbor-agent` | 组合根：解析参数、构造 `agent.Config`、信号处理 | 业务逻辑 |
| `internal/protocol` | Hub↔Agent 线协议：帧类型、控制操作常量、`EnvSpec`/`EnvStatus`、同步/配对/设备结构、大小上限（4 MiB）。纯数据结构，无 IO | 传输与重试 |
| `internal/agent` | 出站隧道客户端（重连、yamux 流处理）、t3code 进程监管（对账、启动探测、退避、进程组停止、接管）、HTTP 桥接、`t3` CLI 适配（`pair`/`session list`/`session revoke`） | 用户与权限、域名 |
| `internal/hub/server.go` | 组装依赖（Store→TunnelManager→EnvProxy→CertManager）、根 Handler、Host 分类与分发、SPA 托管（CSP 等安全头、immutable 静态资源、SPA 回退）、健康检查、后台循环启动 | 具体业务路由 |
| `internal/hub/auth.go` + `api.go` | 首次启动初始化（`/api/setup`，仅在零账号时开放）、Argon2id 哈希、登录 Cookie（`t3harbor_session`）、会话创建/校验/撤销、IP 限流与账号锁定、`requireAuth`/`requireAdmin` 中间件、用户与主机 CRUD、租户隔离判定 | 隧道与代理 |
| `internal/hub/api_envs.go` | 环境 CRUD 与校验、配对（调 `OpPair` 并改写为公网地址）、设备列表缓存与撤销、概览聚合、审计查询 | 证书与 ACME |
| `internal/hub/config_env.go` | `ConfigFromEnv`：解析 `T3HARBOR_DOMAIN`、`T3HARBOR_PORT`、`T3HARBOR_SCHEME`、`T3HARBOR_DATA_DIR` 与 DNS 服务商/凭据环境变量，映射到 `ACMEConfig`；不读取管理员账号 | 证书内部实现 |
| `internal/hub/store.go` + `schema.sql` | 数据模型与 SQL；WAL、外键级联、单连接串行写；会话与审计清理；`VACUUM INTO` 备份 | HTTP 语义 |
| `internal/hub/listener.go` | 同端口 HTTP/HTTPS 识别：Accept 时读首字节，`0x16` 走 `tls.Server`，其余按明文 HTTP 交给 `http.Server`；切换访问协议无需重启 | 业务逻辑 |
| `internal/hub/tunnel.go` | 隧道鉴权（token hash）、WebSocket 升级、yamux 服务端、单主机连接表与“新连接替换旧连接”、控制流 `Call`（带截止时间）、`CloseHost`/`CloseAll` | 业务语义（配对/设备在 agent） |
| `internal/hub/proxy.go` | 虚拟主机反向代理：按环境名合成地址 `<env>:80`，`DialContext` 打开 yamux 数据流；流式刷新；`X-Forwarded-*` 处理；`Location` 重写；404/503 错误页（JSON/HTML 协商） | 会话鉴权（由 t3code 负责） |
| `internal/hub/certs.go` | `CertManager`：当前证书的原子状态、`GetCertificate` 热加载、自签生成与域名变更重签、后台循环（同步/续期/清理） | DNS API 细节 |
| `internal/hub/acme.go` + `dns.go` | ACME 账户密钥、订单（`<d>` + `*.<d>`）、DNS-01 挑战、传播等待、证书链落盘；`EnsureCertificate` 启动签发、后台每 10 分钟续期/重试；六个 DNS 适配器（TXT 挑战与 A/AAAA 记录写入辅助） | 前端交互 |
| `internal/web` + `web/` | `go:embed` 嵌入前端构建产物；Vue 3 SPA：真实 API 调用、6 秒轮询核心视图、按角色裁剪导航、配对二维码、命令面板、审计导出 | 业务判定（全部由后端判定） |

前端是纯展示层：所有权限、租户隔离、校验都在后端完成；前端隐藏入口只是体验优化。

## 4. 关键数据流

### 4.1 控制面：配对与设备（一请求一响应）

```
面板点“配对”
  → POST /api/envs/{id}/pair  {label, ttlSeconds}
  → 校验：环境归属、已配置域名、主机在线、环境未停止
  → TunnelManager.Call(hostID, op=pair, env, PairRequest)
      → 从该主机的 yamux.Session.OpenStream() 开一条新流
      → 首行写入 {"type":"ctl","op":"pair","env":"box1","data":{...}}\n
  → Agent.handleCtl：定位 env，执行 `t3 pair --base-dir <dir> --ttl <N>s --label <label>`
      → 取回 Pairing URL / Token / Expires
      → 在同一流写回 {"ok":true,"data":{...}}\n
  → Hub：把 URL 重写为 https://<env>.<domain>:<port>/pair#token=<token>
      → 记 PairGrant（不存 token）与审计
      → 返回面板渲染二维码与倒计时
```

- 每个操作独占一条流，流关闭即释放；`Call` 默认 30 秒超时，配对接口上下文放宽到 40 秒（`t3 pair` 冷启动可能较慢）。
- 设备列表 `devices.list` 与撤销 `device.revoke` 走同样的路径，分别对应 `t3 auth session list --json` 与 `t3 auth session revoke <id>`；Hub 侧有 5 秒设备缓存以抑制频繁轮询对主机的压力。
- 配对码与设备会话的真实性由 t3code 判定：Hub 不能伪造一个可用会话，也不保存配对 token。

### 4.2 数据面：环境访问（反向代理 + yamux 数据流）

```
浏览器 https://box1.<domain>:18443/...
  → TLS（CertManager）→ dispatch：Host 命中 <env>.<domain> → EnvProxy.ServeEnv("box1")
  → 校验环境存在（否则中文 404 HTML/JSON，不带 Retry-After）
  → httputil.ReverseProxy：
      Director：保留原始方法/路径/正文；剥离客户端 X-Forwarded-For；设置 X-Forwarded-Host/Proto
      Transport：连接池以合成地址 "box1:80" 为键（每环境独立池）
        → DialContext 查 box1 所属主机 → OpenStream() → 写首行 {"type":"http","env":"box1"}\n
        → 返回该 yamux 流作为 net.Conn
      FlushInterval = -1：SSE / 流式 token 立即下发，不攒缓冲
  → Agent.bridgeHTTP：读掉首行，拨号 127.0.0.1:<port>，双向 io.Copy
  → 本机 t3code 的 HTTP 响应沿流返回
  → ModifyResponse：把指向 127.0.0.1/localhost 的绝对 Location 改写为公网环境地址
  → 错误路径：主机离线/流打开失败 → 503（带 Retry-After: 5 与 5 秒刷新提示页，JSON 请求返回 JSON）
```

设计要点：

- 让 `net/http` 的 `Transport` 在自定义 `DialContext` 上工作，keep-alive、分块传输、`101 Switching Protocols`（WebSocket 升级）等标准语义全部复用，不需要自己解析 HTTP。
- 数据面用 yamux 流承载原始 HTTP/1.1，而不是在 WebSocket 上另造 RPC；Agent 侧只是 `io.Copy` 到回环端口，足够薄。
- 一个环境的请求共享一个连接池；主机断线时 `onDisconnect` 调用 `CloseIdleConnections()`，避免复用已死隧道上的连接。
- 客户端伪造的 `X-Forwarded-For` 被显式清除，上游只能看到 Hub 的视角，防止绕过上游基于 IP 的限流/审计。

### 4.3 期望状态同步与环境生命周期

```
Hub DB（唯一真相源）                      Agent（执行器，本地 state.json 仅作恢复缓存）
  envs.desired_running  ──sync（全量）──▶  applySpecs：新增/更新/删除本地配置
  envs.port / running / last_error ◀──返回 EnvStatus[]──  supervisorLoop（2 秒对账）
```

- **触发时机**：主机隧道建立后立即 `onConnect → syncHost`；创建/修改/删除环境后 `requestSync`；后台每 5 秒对在线主机做一次带并发上限（16）的全量同步，把观察状态写回数据库。
- **全量替换语义**：`SyncRequest` 携带该主机全部环境规格；Agent 收到后以它替换本地配置。不在列表里的环境被停止并遗忘（数据目录保留）。
- **托管模式（managed）**：Agent 分配回环端口（3780–3999 中第一个可用且未占用），`t3 serve --host 127.0.0.1 --port <p> --base-dir <dataDir>/t3/<env> --no-browser`，进程放入独立进程组（`Setpgid`）；启动后轮询 `/.well-known/t3/environment`（最长 45 秒）判定就绪；进程退出后指数退避重启（2s→30s）；停止时先 SIGTERM 进程组，8 秒后 SIGKILL，并确认端口释放。
- **附着模式（attach）**：不启动、不停止进程，只探测 `127.0.0.1:<port>` 是否可达来报告 running；环境被停止或移除后直接报告空闲，不再探测。
- **接管（adopt）**：Agent 重启时读取 `state.json` 中的 pid 与端口，核对 pid 仍存活且探测目标确实是 t3code，则接管而不重复启动。端口分配在首次同步时落盘，避免重启后换端口起第二个实例。
- **移除主机**：Hub 关闭隧道并通过外键级联删除其环境与配对记录；Agent 收到空列表后停止托管进程，但保留 `t3/<env>` 数据目录。

### 4.4 首次启动初始化与环境变量配置

```
部署时提供环境变量 T3HARBOR_* → ConfigFromEnv() → Config
  T3HARBOR_DOMAIN / T3HARBOR_PORT / T3HARBOR_SCHEME / T3HARBOR_DATA_DIR
  T3HARBOR_DNS_PROVIDER + T3HARBOR_DNS_AK / T3HARBOR_DNS_SK（云平台 DNS 凭据）
  → 不提供任何管理员账号环境变量/命令行参数

启动顺序
  → NewServer：打开 SQLite → 构造 TunnelManager/EnvProxy → newCertManager
      → 读取持久化 TLS 状态，否则生成自签证书（域名变化时自动重签）
  → SetupRequired() 为真时日志提示打开控制台完成初始化向导
  → EnsureCertificate(ctx)（HTTPS + 域名 + DNS 凭据就绪时）
      → 复用未临期（>30 天）且覆盖域名的 ACME 证书，否则发起 DNS-01 订单
      → 成功：证书热替换并落库；失败：记录 lastError，继续用自签证书启动
  → 监听 T3HARBOR_PORT（HTTP/HTTPS 同端口）并开始服务
  → 后台每 10 分钟检查续期（30 天内）或重试失败的签发

首次启动（无账号）
  → GET /api/auth/me 401 → GET /api/setup {required:true} → SPA 显示初始化向导
  → POST /api/setup {name, username, password}
      → setupMu 串行化 → CountUsers()==0 校验 → Argon2id 落库（admin）
      → 创建登录会话 Cookie → 返回 user + meta → 进入控制台
  → 之后 /api/setup POST 返回 409
```

- `DomainSettings` 只由 `Config` 派生（域名、端口、协议），不再读写数据库；控制台没有域名管理页与 `/api/settings*` 接口，修改配置需改环境变量并重启。
- `T3HARBOR_SCHEME` 为 `https`（默认）或 `http`，影响生成的 `consoleUrl`/`envUrl`/配对链接与日志；同端口 `sniffListener` 仍按首字节区分 TLS 与明文 HTTP。
- HTTP 模式跳过证书申请，不需要云平台账号；HTTPS 未配置 DNS 凭据或申请失败时使用自签证书，需要手动配置 `connect.<domain>` 与 `*.<domain>` 解析。
- 管理员只能通过初始化向导创建；`/api/setup` 仅在零账号时开放。

### 4.5 TLS 与证书

- `CertManager` 持有当前 `TLSState`（模式、PEM、覆盖域名、签发者、有效期、最近错误）。TLS Listener 的 `GetCertificate` 每次握手读取最新状态，**热加载**不需要重启；`NextProtos` 固定为 `http/1.1`，避免 HTTP/2 与流式代理的额外复杂度。
- **自签**：ECDSA P-256，SAN 覆盖 `<domain>`、`*.<domain>`、`connect.<domain>`、`localhost`、`127.0.0.1`、`::1`；启动时若持久化的自签证书不覆盖当前域名则自动重签。
- **ACME DNS-01**：账户密钥（ECDSA P-256）存于 settings 表；订单包含 `<domain>` 与 `*.<domain>`；每个授权写入 `_acme-challenge.<domain>` 的 TXT 记录，等待 20 秒传播后应答挑战；成功后把证书链与私钥写入 `TLSState` 并清理 TXT 记录。启动前 `EnsureCertificate` 在 HTTPS + 域名 + DNS 凭据齐全时自动申请；后台每 10 分钟检查，剩余 30 天内续签，签发失败也由后台重试；失败写入 `lastError`，旧证书（默认自签）继续服务。
- **DNS 适配器接口**：`Present(ctx, fqdn, value)` / `Cleanup(ctx, fqdn, value)`；腾讯云 TC3-HMAC-SHA256、Cloudflare Bearer、阿里云 RPC HMAC-SHA1、华为云 SDK-HMAC-SHA256（`X-Project-Id` 仅在配置 Project ID 时发送）、Route 53 SigV4 XML、自定义 Hook（`sh -c` + `T3HARBOR_DNS_ACTION|FQDN|VALUE`）。

## 5. 状态模型与一致性

**持久化表（SQLite，时间戳为 Unix 毫秒 UTC）**：`users`、`sessions`（登录会话，存 token SHA-256）、`hosts`（存主机令牌 SHA-256 与前缀）、`envs`、`pair_grants`、`audit`、`settings`（仅存 TLS 状态与 ACME 账户密钥；域名与 DNS 凭据来自环境变量，不落库）。

- **外键级联**：删用户会把其主机与环境转交给执行删除的管理员（避免误删整棵资源树）；删主机级联删环境与配对记录；删环境级联删配对记录。删主机/环境从不删除主机上的数据目录。
- **SQLite WAL + 单写连接**：`SetMaxOpenConns(1)` 串行化写入，规避 `SQLITE_BUSY`；查询都很小，单连接在目标规模下不是瓶颈；`busy_timeout=5000`、`foreign_keys=1`、`synchronous=NORMAL`。数据库文件权限 `0600`，数据目录 `0700`。
- **缓存与派生状态**：`hosts.online`、`envs.running/last_error` 在读取时与实时隧道表/数据库状态合并；设备会话有 5 秒 TTL 缓存，主机离线时标注 `stale` 并保留上次快照。这些都不是新的真相源。
- **后台整理**：每小时清理 7 天前已结束的登录会话与 90 天前的审计日志；审计日志保留 90 天。
- **备份**：`Store.BackupTo` 使用 `VACUUM INTO` 生成一致快照；运维上也可以停进程后连同 `data/` 目录一起拷贝。

## 6. 安全边界与威胁模型

| 边界 | 攻击面 | 控制 |
|---|---|---|
| 公网 → 控制台 | 密码爆破、会话劫持、CSRF、XSS、枚举、抢注初始管理员 | Argon2id；IP 级 30 次/分限流；单账号 5 次失败锁 5 分钟；未知账号走假哈希；Cookie HttpOnly + SameSite=Lax（30 天，库中仅存哈希）；写请求校验 `Origin` 与 `Host`；SPA 带 CSP、X-Frame-Options、nosniff、Referrer-Policy；未知账号/资源统一 404 或 401，不泄露存在性；`/api/setup` 仅在零账号时可用，用互斥锁串行化创建，创建后永久 409 |
| 传输层 | 明文窃听（HTTP 模式） | 默认 HTTPS；HTTP 为显式可选项，界面明确提示仅适合内网/调试，切换无需重启；Cookie 不设 `Secure` 以兼容 HTTP 与自签 HTTPS |
| 控制台 → 资源 | 水平越权 | 所有查询按 `owner_id` 过滤（管理员可见全部）；`canAccessOwner` 在单资源入口再次校验；越权返回 404 而非 403 |
| 主机 → Hub | 伪造令牌、旧令牌重放、连接劫持 | TLS；`Authorization: Bearer t3h_...`，库中仅存 SHA-256；令牌只在创建/轮换时返回一次；轮换后立即 `CloseHost` 踢掉旧连接并拒绝旧令牌；单主机新连接替换旧连接 |
| 主机 → Hub 消息 | 恶意/异常 agent 耗尽资源 | 控制帧上限 4 MiB；流级超时；控制调用 30/40 秒截止；协议解析失败即关流 |
| 公网 → 环境 | 未授权访问 t3code | Hub 不做旁路认证：访问控制由 t3code 自己的配对会话（设备级 Cookie）负责；Hub 只保证 Host 路由正确、未知环境 404、主机离线 503；换环境子域名不能带走另一个环境的 Cookie（Cookie 作用域为各子域名） |
| 环境 → 浏览器 | 上游注入响应头/重定向到回环 | 重写指向 `127.0.0.1`/`localhost` 的绝对 `Location`；清除入站 `X-Forwarded-For` 并重设 `X-Forwarded-Host/Proto`；`DisableCompression` 保持编码透传 |
| 控制台 → 敏感配置 | 密钥回显、日志泄漏 | DNS 凭据只从环境变量读取，不落库、不返回 API；证书私钥永不返回；日志不打印 token/密码/私钥/凭据 |
| 主机本地 | 权限提升、进程残留 | Agent 数据目录 `0700`；只监听 `127.0.0.1` 随机可用端口；子进程独立进程组，停止时整组终止；agent 崩溃不会杀死 t3code |

审计：登录成功/失败、账号不存在、用户增删改/改密/重置/启停、主机创建/移除/令牌轮换、环境创建/启停/移除、配对签发、设备撤销、初始化管理员、ACME 证书申请/续期与失败等都会落审计表（操作人、动作、对象、详情、IP、结果）。普通成员只能看到自己的审计记录。

## 7. 失败与恢复模型

| 故障 | 检测方式 | 系统行为 | 恢复 |
|---|---|---|---|
| Hub 不可达 / 重启 | Agent WebSocket 断开 | Agent 指数退避重连（1s→30s），本机 t3code 继续运行；Hub 侧隧道关闭、`onDisconnect` 清理空闲上游连接；进行中的代理请求失败并返回 503 | Hub 恢复后 Agent 重连 → `onConnect` 立即全量同步 → 面板状态自动更新；无需人工操作 |
| 主机离线（Agent 停止/断网） | yamux keepalive（10s）失败或连接关闭 | 主机标记离线；配对接口返回 409；代理返回 503 + `Retry-After: 5` 刷新页；设备列表沿用缓存并标注 stale | 重连后自动同步；t3code 若仍在本机运行会被 adopt |
| t3code 崩溃 | 进程 Wait 返回 / 端口探测失败 | 记录 `lastError`；托管模式按 2s→30s 退避重启；面板环境行显示错误 | 下次成功启动后清空错误 |
| t3code 启动失败（配置/端口/二进制缺失） | 启动探测 45 秒超时或进程提前退出 | 同上，`lastError` 带原因；不影响其他环境 | 修复后重试或触发重新同步 |
| Agent 崩溃 | Hub 侧 keepalive 超时/断开 | 本机 t3code 继续运行（独立进程组、不随 agent 退出） | 重新启动 agent，读取 `state.json` 并 adopt 存活进程，端口不变 |
| 配对失败（t3 报错、超时、环境未运行） | 控制流错误响应 / 上下文超时 | 返回 409/502 与具体原因；不生成无效二维码 | 启动环境或重试；配对码过期可重新生成 |
| 环境未运行 / 已停止 | `running=false` | 代理请求打不到后端 → 503 提示；配对返回 409 | 在面板启动环境 |
| ACME 签发失败 | 启动前 `EnsureCertificate` 或后台续期的订单/挑战/清理错误 | 日志记录原因并写入 TLS `lastError`；继续使用自签/旧证书服务；后台每 10 分钟重试 | 修正 DNS 凭据/解析/传播后重启或等待自动重试 |

## 8. 关键设计决策（ADR 摘要）

| 决策 | 理由 | 代价 / 权衡 |
|---|---|---|
| 单端口 + Host 分流（`connect.<d>` / `<env>.<d>`） | 只需要一个 18443 端口与一张泛域名证书；无路径前缀，t3code 前端不需要改 base path | 依赖 DNS 泛解析；非浏览器客户端需正确设置 Host/SNI |
| Agent 主动出站 + WebSocket + yamux | NAT 后零入站端口；yamux 天然多路复用，控制与数据隔离，一个 TCP 连接承载全部环境 | 需要长连接保活与重连；所有流量经 Hub 中转 |
| 数据面复用 `httputil.ReverseProxy` + 合成地址 DialContext | keep-alive、分块、WebSocket 升级等由标准库保证；代理层代码不到 200 行 | 每环境一个连接池；主机断线需主动清理空闲连接 |
| 配对/设备交给真实 `t3` CLI | 不复制 t3code 的认证状态机，版本升级跟随 CLI | 每次配对/列表/撤销有一次子进程开销；依赖主机已安装 `t3` |
| SQLite WAL + 单写连接 | 零外部依赖、单文件备份、事务与外键足够；自托管单节点场景最省心 | 不能多副本共享写；超大规模需替换为 Postgres |
| 全量同步而非增量下发 | 协议简单、幂等，重连/丢消息后状态天然收敛 | 每次同步携带全部环境规格（规模小，代价可忽略） |
| 前端嵌入二进制 | 部署只有一个文件 + 一个数据目录；无版本错配 | 前端改动需要重新构建与发版 |
| 自签兜底 + 启动时 ACME 自动申请 | 首次启动即可用；内网可完全离线；公网配置环境变量后自动获得受信任证书，无需控制台操作 | 自签需要客户端信任或 `--insecure`；ACME 依赖 DNS API 权限与传播时间；修改域名/凭据需重启 |
| 同一主机新隧道替换旧隧道 | 主机重装/换网络后不会出现幽灵连接 | 抖动期间的重复连接可能短暂互踢（由 1s→30s 退避收敛） |

## 9. 演进路径（从单节点到多副本）

当前实现是单进程 + SQLite。模块边界已经按“可拆分”的方式划定，需要时按以下顺序演进，不需要重写业务：

1. **存储层替换**：`Store` 是唯一数据访问入口（SQL 都封装在其方法内），先提取接口并用 PostgreSQL 实现，去掉单写连接限制；`schema.sql` 作为迁移基线。
2. **隧道状态外置**：`TunnelManager` 的在线表移入共享存储（如 Redis 记录 host→副本 路由，或按 host 做一致性哈希 + 专门隧道网关），控制调用改为按主机路由到持有隧道连接的副本；数据面同理。`internal/protocol` 不变，Agent 无需改动。
3. **会话与限流共享**：登录会话已验证存库，天然可共享；IP 限流器与设备缓存替换为 Redis。
4. **后台任务选主**：同步循环、ACME 续期、清理任务在副本间用数据库 advisory lock 选主执行，避免重复签发与重复同步。
5. **可观测性**：把 `logf` 替换为结构化日志（slog），增加 `/metrics`（Prometheus）暴露同步延迟、隧道数、代理错误率、证书剩余天数；再考虑 OpenTelemetry 链路。
6. **拆分时机**：只有当单机 CPU/带宽或隧道连接数成为瓶颈时才拆出独立的 tunnel gateway / proxy 角色；控制台与 API 保持为无状态副本即可。

**明确不做的前置优化**：Redis、消息队列、gRPC、微服务、Kubernetes Operator、多区域。它们在目标规模下只会增加部署复杂度与故障面。

## 10. 测试策略与已知边界

**分层测试**

- **纯单元**：`internal/protocol`（编解码、超长拒绝、错误结构）、`internal/agent`（配置校验、会话 ID、时间解析、退避边界、attach 探测）、`internal/hub`（Argon2id、证书生成/握手解析、DNS 各服务商签名与清理逻辑）。
- **HTTP 处理器测试**：`httptest` + 临时目录 + `DisableBackground` 起完整 Server，覆盖路由、认证、CSRF、限流锁定、租户隔离、环境生命周期、自签证书与域名/协议配置、环境变量解析与校验、启动证书申请前置检查、无域名降级等；不依赖网络与时钟睡眠。
- **隧道协议端到端**：用真实 WebSocket + yamux 写一个 `fakeAgent` 对接真实 Hub 的隧道服务端，验证同步、代理与头处理、Location 重写、配对 URL 重写、设备列表/撤销、离线 503、令牌轮换踢连接、同主机连接替换。
- **Agent 集成**：测试进程内启动真实 Hub（开启后台循环）+ 真实 `agent.Run` + 假 `t3` 可执行文件（`TestMain` 通过 `os.Args[0]` 重执行实现），覆盖托管启停/重启同端口、两次配对 token 不同、设备列表与撤销、attach 不杀外部进程、agent 重启 adopt、移除环境停止进程。
- **并发检查**：`go test -race ./internal/hub/ ./internal/agent/ ./internal/protocol/` 全过；`go vet ./...` 无告警。
- **浏览器手工/E2E 验证**：开发期用真实 t3code v0.1.18 二进制 + 真实 Hub/Agent + Playwright Chromium 走通登录、建主机/环境、托管启动 t3code、二维码配对与第二设备真实配对、设备撤销、启停、成员隔离、改密、审计导出；该脚本依赖本地真实二进制，不作为仓库内自动化测试的一部分。

**已知边界**

- **ACME 真实云验证**：六个 DNS 适配器的签名、记录增删与清理均有基于假 HTTP 端点的单元测试，但仓库内没有真实云凭据，未在真实 DNS 服务商上完成端到端签发。上线前请用 ACME staging 或测试域名验证一次。
- **单节点**：SQLite 与内存隧道表决定了当前版本只支持单 Hub 实例；多副本方案见第 9 节。
- **构建与发布**：`Dockerfile` 多阶段构建（`web` → `build` → `hub`）；推送 `vX.Y.Z` 标签触发 CI 测试通过后，服务端构建并推送 GHCR 多架构 Hub 镜像（`X.Y.Z`、`X.Y`、`latest`），客户端 `t3harbor-agent` 交叉编译为 linux/darwin × amd64/arm64 二进制随 GitHub Release 发布（含 SHA-256 校验，控制台提供可直接复制的下载安装命令）；版本号经 `-ldflags -X` 注入 `hub.Version`/`agent.Version`；普通分支推送不触发 CI，PR 仅做测试与构建校验；镜像以非 root（uid 10001）运行，`/data` 为持久化目录。
- **t3code 依赖**：主机必须安装 t3 CLI；不同版本的 `t3 pair` / `t3 auth session` 输出格式变化由 `internal/agent` 的解析层隔离，需要跟随适配。
- **环境访问控制**：Hub 不拦截环境子树请求，由 t3code 自身的会话校验保证安全；如果未来需要在 Hub 侧加统一门禁，可在 `EnvProxy.ServeEnv` 前加一层校验中间件。
