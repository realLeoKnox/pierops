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

---

## 5. P8 — Fabric Foundation（独立 `net-helper`、IPAM 与本地回滚）

P8 建立隔离执行与地址基础，默认关闭写能力（`enable_network_write: false`），不开启全网自动编排（留待 P9）：

### 5.1 Hub IPAM 与 Revision CAS（`hub/internal/fabric`）

- **数据库模型**：`fabric_networks`（唯一网络名、私有 IPv4 CIDR `/16`–`/29`、专属接口名 `pf0..pf99`、专属路由表 `51800..51899`、单调递增 `revision`）与 `fabric_allocations`（`(network_id, node_uuid)` 与 `(network_id, address)` 双唯一索引，记录节点 IP 与可选公钥，绝不存私钥）。
- **并发与冲突保护**：`Store` 通过互斥锁 + SQLite 事务 + 唯一约束串行化分配；自动拒绝 `0.0.0.0/0`、回环/公网段及跨网络 CIDR 重叠；同节点重复分配幂等；`BumpRevision` 采用乐观 CAS 拒绝过期计划。
- **REST 接口**：
  - `GET /api/admin/fabric/networks`、`POST /api/admin/fabric/networks`（仅 `owner` / `hub.manage`）
  - `GET /api/admin/fabric/networks/:id/allocations`、`POST /api/admin/fabric/networks/:id/allocate`（仅 `owner` / `hub.manage`）
  - `POST /api/admin/fabric/nodes/:uuid/keygen`（需 `network.interface.write` 节点授权，仅返回节点本地生成的公钥并可选登记至 IPAM）

### 5.2 独立特权进程 `pierops-net-helper`（`agent/cmd/net-helper`）

- **构建与部署**：`make net-helper` 生成 `bin/pierops-net-helper`；参考配置与 systemd 单元见 `packaging/agent/net-helper.example.json` 与 `packaging/agent/pierops-net-helper.service.example`（仅授予 `CAP_NET_ADMIN`，开启 `NoNewPrivileges=yes`、`ProtectSystem=strict`）。
- **通信与双重校验**：`pierops-agent` 开启 `enable_network_write: true` 后，将 Hub 签发的 `v2.FabricOperation` 原样转发至本地 Unix socket（`/run/pierops/net-helper.sock`，权限 `0660`）；`net-helper` 独立校验：
  1. Linux `SO_PEERCRED` 调用方 UID 白名单（`allowed_uids`）；
  2. Hub Ed25519 操作票据签名、节点 UUID、`network.interface.write` 动作、参数摘要、有效期及一次性防重放 nonce；
  3. 本机策略白名单（仅允许 `pf0..pf99` 接口、本机 `allowed_cidrs` 内的私网地址与路由、专用路由表 `51800..51899`，拒绝默认路由 `0.0.0.0/0` 与现有 `wg0`/宿主网卡）。
- **本地密钥生成**：使用 Go 标准库 `crypto/ecdh.X25519()` 生成私钥，以 `0600` 权限原子写入 `<state_dir>/keys/<iface>.key`，对外仅返回 Base64 公钥与指纹。
- **最小防火墙保护与事务回滚**：
  - `apply` 前先落盘 `<state_dir>/state/<iface>.json`（`pending_confirm` + `deadline_unix` + 上一 `committed` 快照）；
  - 执行顺序强制**先布置独立 nftables 表 `inet pierops_fabric`（仅针对受管 `pf*` 接口默认丢弃转发，绝不清空宿主防火墙）**，再配置 WireGuard 接口与专用路由表；
  - 未在期限内收到签名 `commit`，或 helper 崩溃/重启后超过期限，启动恢复与后台 watchdog 自动回滚至上一 `committed` 状态（或清理未提交接口）；若回滚本身失败，则进入 `quarantined` 人工介入状态，禁止无界重试。

---

## 6. P9 — Fabric Orchestration（声明式 IPv4 星型自动组网）

P9 在 P8 基础上交付声明式 IPv4 星型（`hub-spoke`）自动组网、双向 Peer 编译、计划预览与分阶段协调：

### 6.1 星型拓扑规划器（`hub/internal/fabric/planner.go`）

- 每个星型网络指定 1 个核心节点（`role=hub`，必须配置公网可达端点 `host:port`）与若干边缘节点（`role=spoke`）。
- 双向 Peer 编译规则：
  - **核心节点（`hub`）**：每个 `spoke` Peer 仅授予 `<spoke_ip>/32` 的 `AllowedIPs`，不自动开启未授权子网转发。
  - **边缘节点（`spoke`）**：指向核心节点公钥与公网端点，`AllowedIPs` 为网络私有 CIDR，默认开启 `persistent_keepalive_sec=25`。
- 规范化计划预览（`GET /api/admin/fabric/networks/:id/plan`）：检测缺失核心节点、缺失公网端点、缺失公钥、重复公钥等阻塞项，生成确定性 SHA-256 `plan_digest`（相同状态重复预览摘要一致，保证幂等）。

### 6.2 分阶段协调与补偿（`hub/web/fabric/orchestrator.go`）

- **执行入口**：`POST /api/admin/fabric/networks/:id/apply`，要求同时提交 `base_revision` 与匹配的 `confirm_digest`（二次确认）。
- **权限预检**：派发前对**全部受影响节点**预检 `network.interface.write` 与 `network.peer.write`，任一节点无权即整体拒绝。
- **三阶段执行**：
  1. `Stage`：对所有目标节点做本地白名单与版本预检，任一节点失败即中止、零写入副作用。
  2. `Apply`：先核心节点后边缘节点；`pierops-net-helper` 幂等同步 `Peers`（清理已移除旧 Peer 并更新目标 Peer）。若任一节点失败，协调器逆序对所有已 apply 节点发送签名 `rollback` 补偿。
  3. `Commit`：全部 apply 成功后逐节点提交并通过乐观 CAS 递增 `network.revision`；若部分节点 commit 失败或超时，明确持久化为 `partial_committed` 与节点级 `unknown` / `failed` 状态，绝不以超时断言未执行。
- **执行记录与界面**：`GET /api/admin/fabric/networks/:id/runs`、`GET /api/admin/fabric/runs/:plan_id` 及 `/api/admin/fabric/ui` 提供完整的星型网络管理、成员配置、本机公钥生成、计划预览、摘要二次确认执行与历史执行状态展示。

---

## 7. P10 — Fabric Security（细粒度 ACL、跨网络隔离与密钥轮换）

- **细粒度 ACL（默认拒绝）**：
  - Hub 接口：`GET/POST /api/admin/fabric/networks/:id/acls`、`DELETE /api/admin/fabric/networks/:id/acls/:rule_id`；规则强校验源/目标节点必须同属当前网络（拒绝跨网络引用），协议仅允许 `tcp`/`udp`/`icmp`，端口 `1..65535`。
  - 规划器按最小权限编译：`hub` 获得本网全部 ACL 规则，`spoke` 仅获得目标指向本节点的规则；变更 ACL 会递增 `network.revision` 并改变 `plan_digest`。
  - `pierops-net-helper` 为每个受管接口生成独立 nftables 表 `inet pierops_fabric_<iface>`（绝不清空宿主防火墙），在 `input` 与 `forward` 链均按 `established,related` → 明确白名单 → 默认 `drop` 执行。
- **反欺骗校验**：`net-helper` 拒绝任何 Peer 的 `/32` `AllowedIPs` 冒充本接口 IP，并拒绝同一接口上不同 Peer 的 `AllowedIPs` 重叠。
- **本地密钥轮换（`network.key.rotate`）**：
  - 需本机独立开启 `enable_network_key_rotate: true`，Hub 接口 `POST /api/admin/fabric/nodes/:uuid/rotate-key` 要求显式 `confirm: "ROTATE"`。
  - `net-helper` 先以 `0600` 备份旧私钥至 `<iface>.key.prev`，再原子生成新 X25519 私钥（`0600`），返回新公钥并递增 `network.revision`；因 WireGuard 单接口仅持一把本地私钥，轮换后须重新执行一次星型计划将新公钥分发给对端 Peer（存在短暂切换中断窗口）。

---

## 8. P10.1 — 集成验收与安全加固

- **策略路由与主表零污染**：`ip address replace <cidr> dev <iface> noprefixroute` 禁止向宿主 `main` 路由表注入 Fabric 网段；同步创建固定优先级 `ip rule`（`10000..10099`）指向专属路由表 `51800..51899`，确保 Fabric 流量真正由专用表选路。
- **核心节点按接口转发与三链隔离**：星型规划器仅对 `hub` 节点下发 `enable_forwarding: true`，Linux 后端仅配置 `/proc/sys/net/ipv4/conf/<iface>/forwarding=1`（不修改全局 `ip_forward`）；nftables `inet pierops_fabric_<iface>` 同时覆盖 `input`、`forward`（仅 `EnableForwarding=true` 且强制 `iifname == oifname == <iface>`）与 `output`（仅允许 `AllowedRoutes` 出站），阻断跨网络与宿主网卡转发。
- **显式所有权证明与内核态全量收敛校验**：
  - 仅凭 `pf*` 接口名或 `wireguard` 类型不构成 PierOps 接管依据。首次纳管前 `CheckPreexistingResources` 检查内核中是否已存在同名接口、非空路由表、冲突 `ip rule` 或同名 nftables 表，任一存在即拒绝接管且绝不触发清理删除。
  - 受管资源写入显式所有权标记（网卡 `alias pierops-fabric:<iface>`、nftables 规则 `comment "pierops-fabric:<iface>"` 及持久化 `InterfaceState.Managed`），更新与回滚删除前均核对标记，拒绝覆盖或删除外部手工资源。
  - 每次 `ApplyFirewall`/`ApplyInterface` 完成后重读内核实际状态，逐项核验：网卡 `UP` 状态与所有权 `alias`、监听端口、Peer 集合及精确 `AllowedIPs` 前缀、接口 IPv4 地址/掩码长度与 `noprefixroute`（以及 `main` 表零残留）、专用路由表条目、策略路由 `ip rule` 优先级与目标、按接口 `forwarding` sysctl 值，以及 nftables 三链规则与默认 `drop`。
  - `pierops-net-helper` 启动时先回滚过期 `pending_confirm` 事务，再自动恢复已 `committed` 接口配置；防重放 nonce 缓存原子持久化至 `<state_dir>/replay.json`（`0600`）。
- **自动化 3 节点 Linux Network Namespace 集成测试**：[scripts/test-fabric-netns.sh](file:///Users/leoknox/Documents/Antigravity/Project/PierOps/scripts/test-fabric-netns.sh) 与 `agent/internal/nethelper/linux_netns_integration_test.go`（`//go:build linux && integration`）在 3 个隔离 netns（1 `hub` + 2 `spoke`）中实测既有未纳管 `pf1` 接口拒绝接管保护、WireGuard 真握手、策略路由、ICMP/TCP/UDP ACL 放行、真实监听端口（TCP `18082`）下 ACL 拒绝→放行→撤权→重授权完整闭环、边缘节点经核心转发、Peer 撤权、密钥轮换及 helper 崩溃+确认超时本地自动回滚，并纳入 GitHub Actions `fabric-linux-integration` CI 任务。
