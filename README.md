# T3 Harbor

自托管的多用户连接服务：让位于 NAT 后面的多台 t3code 主机，通过一台 Hub 统一接入，不依赖公网 IP、端口映射或第三方隧道。

## 当前状态

这是一个可运行的**工程骨架 + 控制台前端**，后端能力还在实现中：

- `cmd/t3harbor`：Go HTTP 服务，默认监听 `:18443`，提供 `/api/health` 与嵌入的前端静态文件（带 SPA 回退）
- `web/`：Vue 3 + Vite 控制台，采用 Stripe Dashboard 视觉风格，覆盖登录、概览、环境、设备、用户、域名与 HTTPS、审计日志；配对二维码（5 分钟倒计时、重新生成）、添加主机、添加用户、撤销设备、移除环境、命令面板等交互均可操作
- 控制台当前使用**演示数据**。认证、隧道、配对签发、ACME 证书、多租户隔离等后端能力尚未实现

## 本地运行

需要 Go 1.21+、Node 22+、pnpm。

```bash
# 1. 构建前端（产物输出到 internal/web/dist，由 Go 嵌入）
cd web && pnpm install && pnpm build
cd ..

# 2. 运行 Hub
go run ./cmd/t3harbor --addr 127.0.0.1:18443
# 打开 http://127.0.0.1:18443
```

开发前端时可单独启动 Vite，`/api` 会代理到本地 18443 端口：

```bash
cd web && pnpm dev
```

运行测试与检查：

```bash
go test ./...
go vet ./...
```

## 目录结构

```
cmd/t3harbor/        Hub 入口（监听地址、优雅退出）
internal/hub/        HTTP 路由、API（目前仅 /api/health）、SPA 托管
internal/web/        前端产物嵌入（go:embed dist）
web/                 Vue 3 + Vite 控制台
  src/pages/         概览 / 环境 / 设备 / 用户 / 域名与 HTTPS / 审计日志
  src/components/    弹窗、配对二维码、命令面板等
  src/store.js       演示数据与视图状态
  src/style.css      设计 token 与组件样式
```

## 已确认的设计约定

| 主题 | 约定 |
|---|---|
| 两端角色 | **Hub**：面板、账号与权限、按域名路由、TLS 终结、配对协调、隧道服务端。**主机端 agent**：常驻守护、主动出站建隧道、托管启动并管理 t3code |
| 访问方式 | 单端口 + 子域名分流：`connect.<domain>` 是控制台，`<env>.<domain>` 是环境；环境名是单个 DNS 标签（如 `box1.t3.example.com`） |
| HTTPS | Hub 自己在非标准端口终结 TLS（默认 18443）；证书可来自 ACME DNS-01（首选腾讯云 DNSPod，同时支持 Cloudflare、阿里云、华为云、Route 53、自定义 Hook）、上传证书文件或自签 |
| 账号 | 管理员在面板内部添加，没有自助注册与邀请码；角色分为管理员与成员；成员只能看到自己名下的环境 |
| 设备配对 | 每台设备各自扫码配对；配对码由主机端现场执行 `t3 pair` 签发，一码一用、默认 5 分钟有效；会话为设备级、默认 30 天，可单独撤销 |
| t3code 生命周期 | 常驻；主机端默认托管启动，也支持附着模式；断连不影响本机 t3code、工作区与 Git 数据 |

## 待办

- [ ] 账号与会话：Argon2id 密码、登录、可撤销会话、角色与租户隔离
- [ ] 主机与环境：主机接入令牌、agent 注册、子域名分配、环境生命周期（常驻托管 / 重启 / 移除）
- [ ] 配对：通过隧道控制流调用 `t3 pair` 签发一次性码，生成二维码与链接
- [ ] 隧道：agent 出站 WebSocket + yamux 多路复用，数据流交给反向代理
- [ ] 域名与 HTTPS：ACME DNS-01 多服务商、证书热加载、访问检查
- [ ] 设备与审计：会话汇总、撤销、审计日志
- [ ] 将控制台的演示数据替换为真实 API
