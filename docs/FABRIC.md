# PierOps Fabric 架构与实施文档（P7 只读发现）

> 启动基线：`main` 提交 `d23c251`（P0–P6 Debian 13 实机验收完成后）。完整长期规划见 [Fabric 开发规划](FABRIC-ROADMAP.md)。

## 1. 当前阶段范围（P7 — Fabric Discovery）

P7 仅实现 **WireGuard 只读发现**，不包含任何接口创建、Peer 修改、路由变更、防火墙配置或密钥生成/轮换能力：

- **只读观察，不接管**：对宿主机既有 WireGuard 接口做只读采集，响应固定标明 `read_only: true`、`managed: false`。
- **绝对不采集、不保存、不回传私钥或 PSK**：`wg show all dump` 输出中的接口私钥（第 2 列）与 Peer 预共享密钥（第 3 列）在解析时立即丢弃，结构体中不设对应字段；Peer 仅返回布尔值 `preshared_key_set`。
- **零新增第三方依赖**：Agent 使用 Go 标准库直接执行固定路径查找到的 `wg show all dump`（不经 shell、5 秒超时、输出上限 256 KiB）并结合 `net.InterfaceByName` 读取接口地址。

## 2. 协议、权限与 API

### 2.1 权限动作

- 新增细粒度动作：`network.read`（`hub/internal/access`）。
- 角色映射：`owner` 始终允许；`operator` 与 `viewer` 可按节点单独授予 `network.read`；跨节点请求一律拒绝并记录审计。
- 统一总开关确认（响应 `FABRIC-ROADMAP.md` §6.1）：Agent 侧 `disable_web_ssh` 继续作为全部远程运维能力的总关闭开关；开启 `network.read` 须在节点本机显式设置 `enable_network_read: true`（或 `AGENT_ENABLE_NETWORK_READ=true` / `--enable-network-read`），并同时配置 `node_uuid` 与 `hub_public_key`。

### 2.2 v2 JSON-RPC 协议

- 下发方法：`agent.fabric`（`v2.FabricOperation`），受 Ed25519 v2 票据保护（90 秒有效期、绑定节点 UUID / 动作 / 请求 ID / 参数摘要 / 进程 epoch / 防重放 nonce）。
- 上报结果：`agent.fabric.result`（`v2.FabricResult`），Hub 校验回传 `uuid` 与待响应请求绑定一致，防止跨节点伪造回包。
- 动作白名单（`v2.FabricAction`）：P7 仅允许 `discover` / `status` → `network.read`；所有写操作或未知动作（`apply`、`set_peer`、`rotate_key`、`commit`、`rollback`、`delete` 等）在 Hub 签发前和 Agent 执行前双重 fail-closed 拒绝。

### 2.3 Hub REST 与自研 UI

- `GET /api/admin/fabric/nodes/:uuid/status`：校验 `network.read` 节点权限，签发 Ed25519 票据并等待 Agent 返回只读发现快照，记录 `network.read` 审计（含 `op` 与 `duration_ms`，不含任何密钥内容）。
  - 返回结构同时包含 `planned_state`（P7 固定为 `"unconfigured"`）、`planned_note` 与 `observed`（Agent `DiscoveryReport`），明确区分计划状态、实际观测状态与未知状态。
- `GET /api/admin/fabric/ui` & `GET /api/admin/fabric/ui.js`：自研暗色只读界面，严格 CSP、零外部依赖。
  - 独立展示 **Agent 在线状态**、**本地 `network.read` 能力**、**计划状态**、**实际观测状态** 与 **Peer 握手新鲜度**（明确提示空闲/尚未握手不代表链路故障）。

## 3. Agent 本地启用与特权边界

在节点本机配置中启用（默认 `false`）：

```json
{
  "enable_network_read": true
}
```

### 读取 WireGuard 状态的特权说明

Linux 内核通过 Generic Netlink 暴露 WireGuard 设备状态，`wg show all dump` 读取内核状态通常需要 `CAP_NET_ADMIN`（或 `root`）：

- **若 Agent 以 `root` 运行**（例如当前 Debian 13 `systemd` 示例，仅将 `command.exec`/`terminal.open` 降权到 `execution_user`），开启 `enable_network_read: true` 后可直接观测接口，无需额外授权。
- **若 Agent 以无 `CAP_NET_ADMIN` 的非特权用户运行**，P7 **不建议**为主 Agent 广泛提权；此时 `wg show all dump` 会被分类为 `permission_denied` 并在 `note` 中给出可解释说明。
- **后续演进（P8）**：所有需要 `CAP_NET_ADMIN` 的读写操作与受控只读读取将下沉至独立受限的 `net-helper` 服务，经 Unix socket + peer credentials 隔离调用。

## 4. 状态分类说明

| `observed.status` | 含义 |
| --- | --- |
| `available` | 检测到 `wg` 且存在至少 1 个活动 WireGuard 接口 |
| `no_interfaces` | `wg` 可执行且无权限报错，但当前无活动接口 |
| `not_installed` | 未找到 `wg` 命令（`kernel_module_loaded` 仍单独标示内核模块是否已加载） |
| `permission_denied` | 无权读取内核 WireGuard 状态（缺少 `CAP_NET_ADMIN`/root） |
| `unsupported` | 非 Linux 平台（如 macOS/Windows） |
| `error` | 执行超时或解析失败（已脱敏，不回传原始 stdout/stderr） |
