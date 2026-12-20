# PierOps Fabric 架构与实施文档（P7 只读发现）

> 启动基线：`main` 提交 `d23c251`（P0–P6 Debian 13 实机验收完成后）。完整长期规划见 [Fabric 开发规划](FABRIC-ROADMAP.md)。

2026-12-04 后续修复：换钥/成员移除接口及重新验收步骤见 [五节点修复复验指南](ACCEPTANCE-RETEST-2026-12-04.md)。下方 §9 保留的是 `940abe8` 的历史实测发现，不代表修复版已经通过实机复验。新 DELETE members 接口只改变期望成员，须重新 apply、核查全部存活 Peer；释放地址隔离，不自动复用。keygen/rotate-key 省略 network_id 时也会登记实际关联接口的公钥，Hub 登记失败明确报错。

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
  - `net-helper` 先以 `0600` 备份旧私钥至 `<iface>.key.prev`，再原子生成新 X25519 私钥（`0600`），返回新公钥（原设计会同时递增 `network.revision`；实机验收发现该递增与 Hub IPAM 公钥同步均未发生，见 §9.2）；因 WireGuard 单接口仅持一把本地私钥，轮换后须重新执行一次星型计划将新公钥分发给对端 Peer（存在短暂切换中断窗口）。
  - ⚠ 在 §9.2 的缺陷修复前，请勿只按本节流程直接 `plan + apply`：这会使轮换节点失联且旧公钥继续受信任。实测有效的恢复路径是对轮换节点重跑一次 `keygen` 后再 `plan + apply`。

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

---

## 9. 实机验收发现的运维前置条件与已知限制（2026-12-04）

2026-12-04 基于 `940abe8` 的公网五节点联合验收在真实 VPS 上复验了前述行为：三节点星型网（1 Core + 2 Spoke）的计划预览、摘要二次确认与三阶段 apply 一次成功，拓扑编译、策略路由与 ACL 语义均符合预期；另发现以下运维前置条件与缺陷，Fabric 用于生产组网前须先处理。完整证据见 [验收报告](acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-ACCEPTANCE-REPORT.pdf)、[测试矩阵](acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-TEST-MATRIX.md) 与 [发现清单](acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-FINDINGS.md)。

### 9.1 `F-FABRIC-01`（中）核心节点宿主的 FORWARD 策略会静默阻断 Fabric 转发

- **现象：** 星型网络 apply/commit 全部成功、WireGuard 握手正常、spoke↔hub 互通，但 spoke↔spoke 经核心转发 100% 丢包；核心节点抓包可见去程包进入 `pf0` 却从不发出，宿主策略丢弃计数与测试包数吻合。
- **归因：** Core 节点若跑在 Docker 宿主机上，Docker 会默认把宿主 `FORWARD` 链策略设为 `DROP`。PierOps 只管理自有 `inet pierops_fabric_<iface>` 表、设计上不改宿主防火墙，因此该阻断发生在自有表之外。
- **运维前置条件：** 管理员需按需显式放行 `pf*` 转发，例如临时插入 `-i pf0 -o pf0 -j ACCEPT`；放行后转发立即恢复，PierOps ACL 仍按规则放行/拒绝，删除该规则即恢复宿主原状。
- **当前边界：** Stage 阶段尚未检测宿主 `FORWARD` 策略，本节即为其前置条件声明；非 Docker 宿主同样应确认不会丢弃 `pf*` 间转发。

### 9.2 `F-FABRIC-02`（中高，待修）执行 `rotate-key` 后 Hub IPAM 未同步新公钥

- **已知缺陷：** 对节点执行 `rotate-key`（`confirm="ROTATE"`）后，Hub 当前计划中该节点 Peer 公钥仍为旧值，网络 `revision` 未递增（与 §7 原述不符）；按原流程重新 `plan + apply` 会返回 committed，但核心节点实际仍使用旧公钥——轮换节点离线，且旧（可能已泄露的）公钥继续受信任。
- **实测恢复路径：** 对轮换节点重跑一次 `keygen`（返回 `created:false` 并把现有公钥登记回 IPAM），再重新 `plan + apply`，连接恢复。
- **建议修复：** 在同一事务内更新该节点全部分配的公钥并递增 `revision`；或在轮换响应中明确要求随后执行 `keygen` 并同步更新本文档。密钥轮换是节点私钥泄露时的标准恢复手段，在其修复前不应把轮换当作可用的应急流程。

### 9.3 `F-FABRIC-03`（中高，待修）成员/分配无删除路径，且无公钥的分配会阻断全网计划

- **已知限制：** API 路由面无 `DELETE` 成员/分配接口。一个节点未启用、尚未生成本地公钥时产生的 IPAM 分配，会进入此后全部计划预览并成为 blocker（“尚未生成本地 WireGuard 公钥”），任何 ACL 或成员变更都无法再 apply。
- **影响：** 误分配、节点退役、失联节点撤权（`FABRIC-SECURITY.md` §6 建议的带外流程第一步即“从成员列表移除”）在当前 API 上均无对应操作；一张残留分配即可冻结全网变更。
- **处置预案：** 改动成员/ACL 前先确认全网 `plan` 可 apply；避免为未启用节点创建分配；撤权目前只能通过冻结/撤销机器身份实现。
- **建议：** 提供带二次确认的成员/分配删除接口，或允许计划显式排除未就绪成员并明确标注风险。

其余低级别发现（`F-FABRIC-04` 状态端点仍返回 P7 时代 `planned_state` 文案等）见上述发现清单。

## 受管接口核对 · 2026-12-17

在 Fabric 星型网络的成员行点击「核对 Peer」。该操作主动请求一次采样，不自动下发计划、轮换密钥、修改路由或放宽防火墙。操作审计与 Helper 防重放记录仍按原机制写入。

### 权限与启用条件

- 升级 Hub、Agent、独立 Helper。先备份数据库及 Helper 策略。Hub 自动为地址隔离表新增可空的 fingerprint 字段。旧记录不回填。
- 仅 owner 管理入口可用，同时要求节点 network.read。Agent 本地也要允许 network.read。保留原有 Unix Socket 权限、UID 白名单、Hub 验签公钥、受管接口和 CIDR 限制。
- Helper 策略显式设置 `"allow_inspection": true` 后才可读取。默认关闭。原有 status 依旧由普通 Agent 执行，不会自动转给 Helper。普通 Agent 无需获得 CAP_NET_ADMIN。按已有维护流程在隔离环境加载策略，注意 Helper 启动时原有恢复逻辑可能重放已提交配置，不要在待确认事务中重启。
- 仅对本机策略允许、已提交、拥有 PierOps 标记且 UP 的接口采样。要求当前星型计划就绪。最后一个 spoke 被移除、无有效核心、未生成密钥等场景无法按完整计划比较，需要本机独立复核。旧客户端、缺少权限、Helper 忙、未提交、隔离、超时、响应超限、时钟偏差超过一分钟或格式异常均不能判为一致。

### 证据含义

POST `/api/admin/fabric/networks/:id/members/:uuid/inspection` 仅需 JSON 字段 base_revision。接口名由 Hub 当前计划确定。版本变化返回 409，需刷新成员后再查。Helper 独立核验 inspect_managed 签名、节点与防重放。普通发现票据不允许读取 Helper。

| 页面字段 | 来源与限制 |
| --- | --- |
| Hub rev / Helper rev | 当前期望版本与本机已提交日志版本。前者取 base_revision，不能使用下一次预览的 target_revision。版本一致不能证明接口和策略一致。 |
| 本机公钥 | 比较本成员登记公钥与接口实际公钥。指纹为解码后 32 字节公钥的 SHA-256。 |
| Peer 与 AllowedIPs | 以完整指纹关联计划和内核集合，区分一致、缺失、多余、前缀不符。仅展示指纹和前缀，悬停可看完整指纹。 |
| 命中已移除公钥 | 仅多余 Peer 的指纹与同网络历史移除记录一致时标识。新移除时随地址隔离事务登记指纹。旧版本、无钥记录和单纯换钥留下的旧键可能只显示多余。重新合法加入的预期键优先按当前计划比较。 |
| 转发 | 对比接口 IPv4 forwarding。另尝试读取 nftables 的 ip filter FORWARD 链默认策略，读取失败或其他后端显示未知。DROP 可能另有放行规则，ACCEPT 也可能另有限制。 |

采样来自受管节点自报，各内核字段分次读取，不能证明节点未被篡改。只读操作不检查全部 ACL、策略路由、其他链、其他接口或离线节点，无法代替正反向实际流量验证。

## 当前网络批量核对与脱敏摘要 · 2026-12-17

在 Fabric 页面选择网络，等成员列表加载完成后，由 owner 点击「核对全网 Peer」。这里的范围是所选网络中当前分配的成员，已移除的节点本身不在队列中。各成员沿用上一节的授权和 Helper 启用条件。若使用新 Hub 搭配 bda43a0 的 Agent 与 Helper，无需为本次页面变更增加权限。

页面按列表顺序编号，最多并发请求三个成员，每个请求限时 30 秒。点击「查看」展开该次采样，不重复派发。可勾选「只看需关注项」隐藏一致行。单成员重新核对会清除本批信息并发起新的独立观测。

| 分类 | 判定 |
| --- | --- |
| 核对项一致 | 版本、公钥、Peer 与前缀及接口转发符合期望，核心转发默认策略未触发下述提示 |
| 有差异 | 版本、公钥、接口转发或 Peer 集合、AllowedIPs 与期望不符。已移除公钥命中单独计数 |
| 待核实 | 没有发现上述差异，但接口转发未知，或核心的宿主默认策略未知或为 DROP |
| 未知 | 超时、响应不完整、观测不可用等。以未知计入总数，不视为零差异 |

点击「停止核对」会停止排队和浏览器等待，已经发出的只读请求可能仍会在节点上完成并留下审计。切换网络、重载成员、在本页发起变更、出现 401/403/404/409 均清除整批。采样结束后重新读取网络列表核对 ID、版本和接口名，复核失败时禁止导出。

「导出脱敏摘要」在浏览器内生成 JSON（pierops.fabric.summary.v1），覆盖整批成员，不受筛选影响。只包含本批起止时间、期望版本、分类总数、临时序号、各项观测时间、已提交版本、差异计数和标志。排除名称、UUID、网络地址、接口名、指纹、凭据和原始错误。序号只用于对照本次页面，不能跨批关联。时间、版本和数量仍可能反映环境规模和维护窗口，分享前请复核。

不同成员的采样时间可能不同。相同版本不说明采样原子性，报告不作签名、独立证明或长期审计凭证。撤权仍须核查幸存节点和退役节点，并独立核验 ACL、路由及连通性。

## 交互式网络拓扑 · 2026-12-17

owner 选择网络后，拓扑位于成员表上方。图中使用已加载的成员分配、保存的角色和 ACL，编辑框中尚未保存的值不参与绘图。无成员时隐藏。选择节点或切换视图不发送运维请求，不修改网络。

- **星型 Peer** 以唯一核心为中心，右侧为边缘节点，蓝线表示按已保存角色推导的期望关系。缺少公钥会单独提示。没有核心或有多个核心时只列成员，不能据此推断计划就绪。
- **定向 ACL** 以选中成员为左侧节点，只显示有直接放行规则的对端。右箭头表示从左侧发出，左箭头表示从对端发起。数字统计对应方向的规则条数。选择对端可切换观察角度，详情列出协议、端口和方向。边缘之间的逻辑放行不会在 Peer 图中创建直连。
- 使用成员选择框跳转，超过六个对端时分页。窄屏将详情移到图下方。Agent 在线状态来自节点总览。它与核对标记分别展示。
- 单节点核对会清除旧批次并仅更新本次目标。全网核对在末尾复核网络版本后统一更新标记。查看采样使用内存中已有的详情，不重复派发。缺少可分类的证据时显示未知，未核对的节点不标为一致。
- 切换或刷新网络、失去 owner 角色时清除拓扑，变更请求清除旧采样。其他窗口变更后请刷新网络。节点核对不能证明双向连通、ACL 已在内核生效或数据面已完成撤权。

此功能随开发分支记录，浏览器交互与实际节点联调待验证。

## 网络诊断中心 · 2026-12-19

owner 在 Fabric 中选定有成员的网络后，诊断中心显示在拓扑图上方。页面复用已保存的成员与 ACL、节点总览快照和已有采样。展开提示可查看证据和建议，点击成员定位拓扑，点击「查看采样」打开已有的 Peer 明细。面板本身不请求节点，不改变权限、配置或网络状态。

| 分类 | 证据与解读 |
| --- | --- |
| Peer 与撤权 | 按缺失、多余、AllowedIPs 差异和命中移除记录分别归类。只有多余公钥的完整指纹与本网络历史记录匹配时，才提示已移除公钥残留。 |
| 成员与配置 | 核心数量、边缘成员、端点、公钥登记和 ACL 映射来自已保存配置。版本差异与本机公钥差异需要实际采样。 |
| 转发与宿主策略 | 接口转发开关与角色不符会显示差异。核心宿主的默认 DROP 或策略未知需要进一步核实，仍须实测允许与拒绝路径。 |
| 在线与观测 | 区分总览离线、在线信息缺失、采样未知和未核对。刷新总览可以更新在线快照。 |

顶部统计针对所选网络的全部成员。一个成员可同时出现在多个提示中，采样覆盖只计一次。输入名称、UUID 或地址时只显示匹配成员的提示，清空搜索可重新查看网络级提示。优先级表示建议排查顺序，不代表已确认事故。

单节点核对会清除上次批量结果。全网核对在最终版本复核完成后才更新诊断。切换网络、刷新或遇到版本冲突会清除旧采样。无匹配提示不能证明整个网络健康。诊断面板不保留历史，原有脱敏导出范围不变。

### 历史快照与变更对比

在 owner 编排页选择网络，展开「历史快照与变更对比」。变更前后分别保存一次，选择较早和较晚的两份快照对比。默认选中最近两份。

- 「保存当前配置」由 Hub 按当前网络版本重新读取成员、角色、分配地址、监听端口、登记公钥指纹和定向 ACL。配置快照不包含可恢复的完整网络配置。
- 「附带采样保存」使用本轮单节点或批量核对中成功返回的采样。页面显示引用数，未采样成员仍保留配置。保存不会联系 Agent、执行 apply 或更改网络版本。
- 对比按成员 UUID 和实测 Peer 公钥指纹匹配，分别显示登记指纹、接口指纹、Peer 增减、AllowedIPs、异常计数和转发状态。指纹变化本身无法确认换钥原因。实测须有同一成员的两次采样且观测时间递增。缺失、重复、倒序及未知转发信息不计作相应实测变化。异常只能定位到两次观测之间，无法确定首次出现时刻或证明流量可达。

接口沿用管理权限。对 `/api/admin/fabric/networks/:id/snapshots` 发起 GET 列出摘要，POST 提交 `base_revision` 和可选的 `sample_refs`，GET 子路径 `/:snapshot` 读取同网络详情。请求体上限 32 KiB。引用绑定操作人、网络、版本和源节点，在单个 Hub 进程内最多缓存 256 份、有效 5 分钟。重启、切换实例或缓存轮替可能使引用提前失效。保存时还检查观测时间，超过 5 分钟或超前超过 1 分钟均拒绝。版本冲突返回 409，引用失效或重复返回 422，需刷新或重新核对，整批不会自动转为仅配置保存。

单份快照内容上限 2 MiB，每网络保留最近 30 份。写入、淘汰和 `network.snapshot.create` 成功审计在同一事务完成。数据库和备份含内部地址、节点标识、指纹和访问规则，应限制访问。需要自动采样时显式启用巡检。没有历史回填或快照恢复功能。

### 快照告警中心

在 owner 编排页核对单个节点或全网 Peer，选择「附带采样保存」，再展开「快照告警中心」。可按状态、节点 UUID 和类型筛选，默认展示未关闭项。刷新只读取 Hub 记录。没有告警也可能是尚未采样。不会主动轮询 Agent、发外部通知或修改网络。

- 告警按网络、成员本次分配和类型聚合。覆盖缺少 Peer、多余 Peer、已移除公钥残留、AllowedIPs 差异、接口公钥差异、版本差异、转发开关差异和核心宿主默认 DROP。同类 Peer 可以在两次采样间更换对象，需对比快照确认具体指纹。默认 DROP 只提示复核。
- 首次与最近异常时间取自节点观测，跨度不代表连续故障时长。只接受比该次分配已记录时间更新的采样。重复、倒序和缺测不增加次数，未知转发信息不会清除对应告警。节点时钟回退可能延迟更新。
- 同类差异在新采样中消失时记为「已恢复」，可能源于期望配置变化，不证明流量可达。核心变为边缘后，原核心默认 DROP 提示在新采样时按角色变化关闭。下一份快照发现旧分配不存在时按成员退出关闭，即使仅保存配置也适用，不能据此认定内核已撤权。
- 「确认已阅」记录操作者及时间，不会关闭异常。下一次有效采样仍有同类异常时需重新确认，旧确认可查操作审计。每网络保留未关闭项和最近 200 条关闭记录，引用的快照可能先行淘汰。仅从上线后新保存的快照产生记录。

沿用管理权限。GET `/api/admin/fabric/networks/:id/alerts` 返回该网络记录。POST `/api/admin/fabric/networks/:id/alerts/:alert/ack` 提交所见的 `last_snapshot`，跨网络、已确认、已关闭或最近异常快照已变化时返回 409。确认与 `network.alert.acknowledge` 审计同事务写入。

### 定时巡检（当前页面）

owner 选择网络，在「定时巡检 · 仅当前页面」选择间隔与总轮数，点击「启动巡检并保存快照」。默认关闭，首次立即执行，可选 2、4、8、12 轮。每轮采样和保存结束后等待 5、15、30 或 60 分钟，不补跑错过的轮次。一次仅在一个标签页启动，同网络的不同浏览器或标签页没有互斥。

- 复用手动全网 Peer 核对，最多同时核对 3 个成员。每次由 Hub 按当前会话验证权限、签发操作票据，仍需 Agent 和 Helper 允许检查。没有新增后台身份或持久化登录信息。前台巡检仅允许 2 到 256 名成员。首轮先读取当前星型计划，核对网络、版本与就绪状态。未就绪或读取失败时不派发采样。
- 复核网络版本后只附带本轮成功采样，部分不可用的节点计入未知，保持既有告警规则。没有有效采样、引用缺失、权限或版本变化、快照写入或历史刷新失败时停止。自动保存与历史刷新共用 30 秒时限。结果不明时先刷新历史核实，不会自动重试。
- 快照和告警共用原有保存事务，每网络仍只保留最近 30 份快照，可能提前淘汰手动保存的记录。页面显示最近 30 条本页执行记录，包括轮次、快照编号、覆盖数和异常分类汇总。计划和执行列表不落库，切换网络或重新加载页面会清空。持久证据仍为原有采样审计、快照和告警记录。
- 停止巡检、页面隐藏、离开页面、切换网络或手动重新核对会中断后续轮次。已经发出的请求可能完成。页面重新可见时不会自动恢复。浏览器休眠可能使任务延迟。需要无人值守时可单独配置下述 Hub 后台巡检。

### Hub 后台巡检

在编排页选择网络，展开「Hub 后台巡检」，先刷新计划和记录。选择间隔与轮数，点击「授权并启用后台巡检」。默认没有计划。只允许 owner 登录会话启停，启用时按账号设置验证 2FA。动态码仅通过既有请求头传递。每网络一个计划，限定当前网络版本、2 到 256 名成员、15/30/60 分钟间隔、1 到 12 轮。启用事务内复核星型计划。版本过期返回 409，计划未就绪返回 422，不创建授权。请预览计划，检查核心端点、角色与成员公钥。计划就绪不保证节点在线。网络后来失去就绪条件时仍可停用旧计划。首次从下一个可用调度周期开始。后台计划与前台巡检相互独立，避免两者同时启动。

**关闭浏览器或退出登录不撤销计划。** 使用「停用后台计划」撤销，刷新确认剩余轮数为零。已发送的只读请求可能完成。若计划已被其他操作或本轮完成更新，先刷新再停用。停用后原任务无法再提交快照。网络变更后需按新版本重新授权。

- Hub 每 30 秒检查一次到期计划，单个进程串行处理网络和成员。每轮最多 3 分钟，慢节点较多时可能整轮超时。完成后才计算下次时间。等待中的计划可跨重启继续，迟到达到一小时则在领取事务内关闭，不向执行器返回任务。崩溃时已领取的任务在执行期限过后记为中断，不重放。还原数据库可能恢复未过期计划，恢复环境应先隔离节点并核对授权。
- 每个节点只允许当前网络的受管接口检查。Hub 复查授权人仍为 owner、轮次、计划版本、网络版本、成员和接口，复用操作审计、短期签名票据、机器身份及本地策略。无须保存会话或 API Key。后台身份没有管理角色。签名操作的 actor 由巡检网络编号和轮次记录编号组成。
- 部分采样成功可生成快照，保留未采样节点的未知状态。无有效采样、超时、版本冲突、撤权或写入失败时终止后续轮次。保存成功时，快照、告警、审计、执行结果和计划更新在同一事务提交。每网络显示最近 30 轮，刷新查看状态。执行记录与快照分别淘汰，历史快照编号可能已不可查询。
- GET `/api/admin/fabric/networks/:id/patrol` 返回计划及记录。POST 同路径需携带所读的计划 `version` 和布尔值 `enabled`，启用另需 `base_revision`、`minutes`、`rounds`。计划版本过旧返回 409，操作审计为 `network.patrol.configure`。

### 告警通知与发送记录

默认关闭。内置 Webhook 仍由 `pierops_notifications` 构建标签控制。需要时可在仓库根目录执行 `docker build -f Dockerfile.hub --build-arg PIEROPS_NOTIFICATIONS=true -t pierops-hub:notifications .`。编入渠道不会自动开启通知。

先在 Hub 配置全局通知、选择已注册渠道并核对接收方，再在目标网络「告警通知与发送记录」授权。启用需要 owner 会话和账号已配置的动态码。授权同时绑定渠道 ID 和保存版本。每次通过 Hub 保存配置都会更换版本，旧队列不会投向新配置。旧版渠道首次使用前需重新保存。修改前先停用并等待在途请求结束，修改后重新授权。直接修改数据库不属于受支持的配置流程。页面的已注册状态不能证明配置有效或消息送达。

- 保存快照时将新开和恢复的告警条数汇总为一条待发送记录，与告警同事务。重复异常、退出、角色变化和确认不触发。无历史补发，可能只看到启用前异常的恢复。
- 外发使用固定摘要，含网络及快照编号、两类计数和事件时间，不传节点详情、原始错误或登录信息。渠道决定最终显示内容。渠道返回成功记为已接受，不能证明收件人已读。
- 每网络最多 50 条待发送，页面显示最近 100 条记录。每 10 秒最多领取一条，排队超过 15 分钟过期。领取时复查授权人角色、策略版本及全局渠道。停用会取消排队项，已领取的可能继续。渠道调用超时预算 20 秒。取消、超时、Webhook 传输错误或发送中超过两分钟记为未知，不能推断未送达。HTTP 非 2xx 记为调用失败，不保存接收端的响应正文。版本变化记为渠道不可用。失败和未知均不自动重发。
- GET `/api/admin/fabric/networks/:id/notices` 查询状态及记录。POST 同路径携带所见 `version`、布尔值 `enabled`，启用需回传所见 `channel` 和 `channel_revision`。启停写入 `network.notice.configure` 审计。

### 跨网络运维总览

owner 在编排页展开「跨网络运维总览」按需刷新。GET `/api/admin/fabric/overview` 只读取 Hub 数据库，在同一事务中按网络汇总成员、未关闭与待确认告警、最近含采样的留存快照、后台计划及最近一轮、通知队列和异常记录。不会调用 Agent 或加载快照正文。

优先查看待确认告警，可按名称、网络编号、缺少当前版本完整采样、巡检需复核和通知异常筛选。跳转详情沿用网络选择流程，切换网络会停止本页定时巡检。总览时间为 Hub 读取时间，快照时间为保存时间。快照版本旧、覆盖不全或缺失均需重新核对，完整覆盖也不能证明当前在线或流量可达。通知异常只统计近 24 小时创建且仍保留的失败、未知、过期、排队超限及渠道不可用记录。

### 脱敏交接摘要

在跨网络总览点击「导出全部网络脱敏摘要」。GET `/api/admin/fabric/overview/handoff` 重新核对管理权限、读取全部网络并写入 `network.overview.export` 审计。审计失败不返回报告。导出不受页面筛选影响，下载内容为 `pierops.fabric.handoff.v1` JSON；读取时间可能晚于上次页面刷新。

输出只包含本次序号、UTC 时间、版本和成员数、留存采样覆盖、告警计数、剩余轮次、后台计划是否过期、最近执行结果枚举及通知统计。无名称、持久编号、UUID、地址、密钥指纹、渠道或自由文本。序号只在单份报告中使用。时间、数量和版本仍然可能暴露运行规律，分享前请复核。覆盖分类为 unknown（无留存证据）、stale（版本或规模不符）、partial（覆盖部分成员）、complete（该次覆盖全部成员），不表示实时健康、连通性或实机验收通过。

### 数据恢复时暂停后台任务

在还原数据库之前，为每个 Hub 实例设置 `PIEROPS_FABRIC_PAUSED=true` 并重新创建进程或容器。仓库 compose.yaml 已传入该环境变量，构建选项 `PIEROPS_NOTIFICATIONS=true` 只控制内置渠道是否编入。暂停变量未设置、设为 false 或 0 时允许执行经授权的计划，显式空值和无法识别的值均按暂停处理。

1. 先隔离节点与出站网络，再以暂停模式启动并检查总览暂停提示、各网络计划、通知开关和队列。交接摘要的 `background_paused` 反映生成报告的 Hub 进程状态。
2. 此模式不领取后台巡检或通知，不为新快照排队，拒绝新授权。已有计划和队列仍保留，owner 可查看与停用。停用会取消待发项。已经出站的请求无法撤回。
3. 逐一停用不应恢复的计划和通知，检查接收渠道。确认后移除变量并重新创建实例。未停用且未过期的计划与队列可能继续。暂停期间错过的通知不补发。

此开关只控制 Fabric 后台巡检和 Fabric 告警投递。手动核对、页面定时巡检、其他 Hub 通知与网络写操作仍各自受原权限控制。暂停不能替代网络隔离。

恢复时刷新总览和后台巡检详情。Hub 根据查询时刻计算 `pending_closure`，已领取且执行期限已到为 `interrupted`，未领取且距计划时间已满一小时为 `expired`。两者均列入巡检异常筛选。查询不领取、关闭或重放任务。暂停期间可以停用计划，最终结果以调度或停用事务提交后的记录为准。交接摘要 v1 仍只提供已存储的最近结果，`running` 仅表示已领取且没有完成记录。

通知详情也按 Hub 查询时间提供只读的 `pending_closure`。在途记录距最近更新超过两分钟显示结果未知、待关闭，排队记录距创建超过十五分钟显示排队逾期、待关闭。刚好达到阈值时仍保留原状态。总览和交接摘要按数据库中的状态计数，直到后台处理或停用事务实际提交。结果未知时应核对接收端，避免重复发送。
