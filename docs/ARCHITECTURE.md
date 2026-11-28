# PierOps 最小架构

## 核心原则

Agent 主动通过 HTTPS/WSS 连接 Hub；Hub 不向节点发起入站连接。Hub 负责人的身份、节点选择和权限决策；Agent 负责本地能力开关与操作执行。两侧均不得把“已连接”当作“已授权”。

```text
浏览器 ── HTTPS ── Hub（API、策略、审计、会话转发）
                       │
                       └── WSS / HTTPS ⇄ Agent（指标、PTY、文件、未来 Docker 适配器）
```

## 现有链路

| 业务 | Hub 入口 | Agent 入口 |
| --- | --- | --- |
| 状态 | `hub/web/api/client/report_v2.go` | `agent/server/websocket.go` 与 `agent/monitoring/` |
| 终端 | `hub/web/api/terminal/` | `agent/terminal/` |
| 文件 | `hub/web/filemanager/` 和 `hub/web/rpc/jsonrpc/admin.file.go` | `agent/server/files.go` |
| 协议 | `hub/protocol/v2/jsonrpc.go` | `agent/protocol/v2/jsonrpc.go` |

两个 `protocol/v2` 目录目前按上游方式各自维护；修改协议时必须同时更新并做双端兼容验证。第一版不急于抽共享模块，以免为简单扩展引入部署依赖。

## 第一条新增业务链路：Docker 只读

1. Agent 检测本机 Docker 是否可用，上报 `docker.read` 能力。
2. Hub 的管理员界面请求某节点容器列表；统一授权层校验 `docker.read` 和节点范围。
3. Hub 经现有 v2 事件连接下发结构化请求，含唯一 ID、过期时间和查询参数。
4. Agent 再校验本地 Docker 开关与请求类型，通过本机 Unix socket 调 Docker Engine API；返回限定字段与大小的结果。
5. Hub 记录操作者、节点、请求、结果和耗时；前端展示状态。日志采用限行数/限字节流式读取。

初期只读 UI 不是 Docker socket 的操作系统级权限隔离。Docker daemon 访问权限很高，启停等写操作须在权限和审计架构就绪后再开发。

## 需要建立的模块边界

- `hub/internal/access`：用户对节点及动作的授权，所有 REST/JSON-RPC/WebSocket 敏感入口复用。
- `hub/internal/operations`：有过期时间与去重 ID 的 Agent 请求派发和结果关联。
- `hub/internal/audit`：操作尝试、拒绝、开始、结束和错误的结构化记录。
- `agent/internal/capabilities`：本地启用能力、版本和运行时可用性。
- `agent/internal/docker`：只读 Engine API 适配器，不暴露任意 URL/方法代理。

这些目录是下一阶段的目标边界，**本次没有宣称它们已实现**。先保持已有监控功能运行，再以 Docker 只读链路验证新边界。

2026-10-03 更新：`hub/internal/access` 已实现 M1 授权核心，复用在管理 REST、RPC 与终端/文件入口。结构化权限审计暂与该模块共用 `operation_audits` 表；Agent 能力、操作票据和 Docker 适配器仍待后续实现。具体行为见 [授权说明](ACCESS.md)。

2026-10-03 M2 更新：本地能力由 Agent 启动配置决定；文件边界位于 `agent/internal/localpolicy`，终端/命令按指定非 root 用户执行。签名与防重放位于两端 `protocol/v2/ticket.go`，Hub 的准备/签发/队列入口位于 `hub/web/agent/operations.go`；这些是当前最小实现的实际路径。Agent 报告携带随机进程会话标识，票据绑定该标识与请求参数。旧 Agent 保留监控，运维操作要求 M2 支持。Docker 适配器与完整审计模块仍未实现。细节见 [Agent 策略](AGENT-POLICY.md)。

2026-11-28 P2 更新：操作票据签名由 HMAC-SHA256 升级为 Ed25519（票据版本 `2`，控制策略版本 `3`）。Hub 在数据库之外的独立文件持有 Ed25519 私钥（`hub/web/agent/signing_key.go`，默认 `./data/pierops-ticket-ed25519.key`，可用 `PIEROPS_TICKET_KEY_FILE` 指定），通过启动日志与管理员接口 `GET /api/admin/access/signing-key` 提供公钥；Agent 通过本机配置 `hub_public_key` 固定公钥并在报告中附带公钥指纹 `key_id`。节点 token 仅用于上报鉴权，旧版 v1 HMAC 票据与 `control_policy.version=2` Agent 均拒绝执行运维操作。

2026-11-28 P3 更新：Hub 默认构建通过 Go 编译标签裁剪非核心攻击面：`hub/internal/plugin`（及其依赖的 `hub/pkg/jsruntime` / `goja`）、`hub/web/oauth`（github/qq/generic 提供商）与 `hub/internal/notifications`（内置 webhook 渠道）默认不编译进主二进制，且 `/api/plugin/*`、`/api/admin/plugin/*`、`/api/oauth*` 与插件 JSON-RPC 方法默认不注册。需要时可通过 `-tags` 分别按需启用 `pierops_plugins`、`pierops_oauth`、`pierops_notifications`。

2026-11-28 P4（原 M3）更新：Docker 只读链路已实现。Agent 通过 `agent/internal/docker`（纯标准库 Unix socket `GET` 白名单适配器，不暴露任意代理、剔除 `Config.Env`、日志限 500 行 / 64 KiB）接入本机 Docker Engine，由 `enable_docker_read`（默认关闭）控制并上报 `docker.read`；Hub 经 `hub/web/docker` 校验 `access.DockerRead`、签发 Ed25519 票据并记录含操作与耗时的审计，提供只读接口 `/api/admin/client/:uuid/docker/{info,containers,containers/:id,containers/:id/logs,containers/:id/stats}` 与独立只读页面 `/api/admin/docker/ui`。Hub 容器不挂载 Docker socket。

2026-11-28 P5–P6（原 M4–M5）更新：新增结构化审计检索与终端输出录制回放（`hub/internal/audit`、`/api/admin/audit/ui`）、自研受限账户运维工作台（`/api/admin/ops/ui`），并落地受控 Docker 启停写操作（`docker.write`）：仅允许可逆的 `start`/`stop`/`restart`（显式拒绝 `rm`/`exec`/`kill`/`create`/`pull`），要求 Hub 端 `operator`/`owner` 授权 + 请求体二次确认匹配容器短 ID + Ed25519 票据 + Agent 本机显式开启 `enable_docker_write`，全程写入审计日志。
