# PierOps Fabric 安全模型与威胁审查（P7 基线）

> 本文对应 P7（只读发现）已落地代码的安全边界；P8–P12 的写操作、密钥生成与回滚威胁模型将在各阶段设计评审时追加。

## 1. 私钥与敏感信息脱敏边界

- **无私钥字段设计**：`agent/internal/wireguard` 中的 `DiscoveryReport`、`InterfaceInfo`、`PeerInfo` 结构体不包含任何私钥（`private_key`）或预共享密钥（`preshared_key`）字段。
- **解析即丢弃**：`ParseShowAllDump` 读取 `wg show all dump` 时，立即丢弃接口行第 2 列（私钥）与 Peer 行第 3 列（PSK），仅将 PSK 是否非 `(none)` 折叠为布尔值 `preshared_key_set`。
- **错误与日志不回显**：`wg` 命令执行失败时，仅根据关键字在本地分类为 `permission_denied` / `timeout` / `error`，不把原始 stdout/stderr 透传至 JSON 响应、Hub 日志或审计表。
- **单测回归**：`TestParseShowAllDumpRedactsSecretsAndParsesPeers` 与 `TestDiscoverStatusClassification/available_redacts_secrets_in_full_report` 断言测试私钥与 PSK 绝不出现在序列化 JSON 中。

## 2. 授权、票据与防伪造边界

- **节点级最小授权**：`GET /api/admin/fabric/nodes/:uuid/status` 必须通过 `api.AuthorizeOperation(c, access.NetworkRead, uuid)`；`viewer`/`operator` 未获授该节点 `network.read` 时返回 `403` 并写入 `denied` 审计。
- **写操作 fail-closed**：`v2.FabricAction` 仅允许 `discover`/`status`，所有写操作名称在 Hub 签发、Hub Relay 与 Agent 执行三处均被拒绝。
- **Ed25519 票据绑定**：复用 `ControlPolicyVersion=3` 与 Ed25519 v2 票据，校验目标节点 UUID、动作、参数摘要、进程 epoch、90 秒有效期与一次性 nonce。
- **回包节点校验**：Hub `fabric.Resolve` 强制要求回传结果的 `UUID` 与 `RequestID` 对应的目标节点一致，防止被攻陷节点伪造其他节点的发现结果。

## 3. 最小特权与拒绝服务防护

- **不扩大主 Agent 权限**：P7 不要求将无特权 Agent 提升为 `root` 或赋予全局 `CAP_NET_ADMIN`；无权限时返回清晰的 `permission_denied` 状态，待 P8 引入独立 `net-helper`。
- **无 shell 执行与有界负载**：`execWGDump` 直接调用固定查找到的 `wg` 二进制（无 `sh -c`），设置 5 秒命令超时、256 KiB 输出上限、最多 64 个接口、每接口最多 512 个 Peer，防止恶意或超大输出导致内存耗尽。
- **零写入副作用**：P7 仅调用只读子命令 `wg show all dump` 与 Go 标准库 `net.InterfaceByName`，不创建/修改任何网卡、路由或防火墙规则。

## 4. 当前剩余风险与下一阶段关口

- **已暴露的元数据**：公钥、监听端口、公网端点 IP:Port 与 AllowedIPs 属于网络拓扑元数据，仍需依赖 `network.read` 节点授权与 HTTPS/Basic Auth 网关保护，不得向未登录或未授权账户公开。
- **进入 P8 前的强制关口**：须在 Debian 13 真机完成 P7 验收（含无 WireGuard、有接口、无权限、跨节点拒绝、旧 Agent 监控回归），再开展 P8（`net-helper` 独立特权进程、IPAM、本地回滚与最小防火墙保护）设计评审。

---

## 5. P8 扩展威胁模型与防御边界（`pierops-net-helper`）

| 威胁场景 | P8 防御措施 | 剩余风险与后续阶段 |
| --- | --- | --- |
| 本机其他非授权用户访问 helper socket | Unix socket 权限 `0660` + Linux `SO_PEERCRED` 校验调用方 UID 白名单（`allowed_uids`），解析 JSON 前即拒绝 | 同 UID 进程仍可发起连接，需继续依赖 Hub Ed25519 票据 |
| Agent 被攻陷后伪造网络写入 | `net-helper` 独立验证 Hub 固定 Ed25519 公钥、节点 UUID、动作、参数摘要、有效期及独立防重放 nonce 缓存 | 若 Hub 本身失陷，仍需本机 `allowed_interfaces` / `allowed_cidrs` 与 P10 审批/带外撤权约束 |
| 误改现有 WireGuard（如 `wg0`）、默认路由或清空宿主防火墙 | 强制接口白名单 `pf0..pf99`、专用路由表 `51800..51899`、仅允许本机 `allowed_cidrs` 内私网路由、拒绝 `0.0.0.0/0`、仅操作独立 `inet pierops_fabric` 表 | 具备 `CAP_NET_ADMIN` 的进程在内核层面并不受单一接口隔离，依赖 helper 无通用命令/脚本入口与代码审查 |
| WireGuard 私钥泄露 | 纯 Go `crypto/ecdh.X25519()` 本地生成，`0600` 原子写入 `<state_dir>/keys/`，结构体与 API 永不包含私钥字段 | 本机 root / 备份介质仍须由节点管理员妥善保护 |
| 变更中途断线、确认超时或 helper 崩溃导致网络自锁 | 变更前先落盘 `pending_confirm` 与截止时间；先装最小拒绝防火墙再配接口；超时/重启自动回滚至上一 `committed` 状态；回滚失败进入 `quarantined` 拒绝无界重试 | P8 尚未包含跨多节点编排与完整细粒度 ACL（分别在 P9 / P10 补齐），P10 完成前不得宣称通用生产级网络写能力 |

### P9 星型编排补充边界

- **Peer `AllowedIPs` 强校验**：`pierops-net-helper` 独立校验每个 Peer 的 32 字节 Base64 公钥、去重、`persistent_keepalive_sec`（`0..300`）、端点格式，以及所有 `AllowedIPs` 必须严格落在本机 `allowed_cidrs` 私网范围内（拒绝 `0.0.0.0/0` 与未授权子网通告）。
- **多节点全量授权预检与并发互斥**：`HandleApplyPlan` 在触碰任何节点前校验全部目标节点的 `network.interface.write` + `network.peer.write` 权限，结合 `base_revision` + `confirm_digest` CAS 与 Hub 级互斥锁防止并发过期计划覆盖。
- **P10 前的生产边界声明**：当前 `inet pierops_fabric` 保持受管接口转发默认拒绝，尚未交付完整跨节点端口/协议细粒度 ACL 与密钥轮换（将在 P10 补齐），因此 P9 仅面向隔离测试环境与明确允许的受控验证，P10 完成前不宣称通用生产级网络写能力。

---

## 6. P10 安全策略复核与生产上线门槛

- **默认拒绝与按接口隔离表**：每个受管接口独占 `inet pierops_fabric_<iface>`，多网络互不覆盖且不触碰宿主现有防火墙；未命中明确 `(src_ip, dst_ip, proto, dport)` 白名单的入站与转发流量一律 `drop`。
- **跨网络隔离与反源地址欺骗**：Hub 在创建 ACL 时拒绝引用跨网络节点；`net-helper` 在本地再次拒绝 `0.0.0.0/0`、越界 `allowed_cidrs`、Peer 冒充本机 IP 及 Peer 间 `AllowedIPs` 重叠。
- **密钥轮换与失联节点带外撤权**：
  - 在线节点轮换后立即更新 IPAM 公钥并递增 `revision`，要求人工确认重新下发星型计划以同步所有对端 Peer。
  - 若某节点失联导致无法在线轮换，操作者应立即从对应网络的成员列表中移除该节点并执行一次新的星型计划，将其旧公钥从 `hub` 与其他节点清除；若 Hub 本身怀疑受损，须通过节点带外管理通道（SSH/控制台）停止 `pierops-net-helper` 并清理 `pf*` 接口与 `inet pierops_fabric_*` 表。
- **生产上线前强制实机门槛**：P10 代码与单测在本地通过不代表已完成生产验证；启用生产级网络写能力前，必须在隔离 Linux 环境中完成真实抓包验证（默认拒绝、放行端口、跨网络拒绝、错误 `AllowedIPs`/伪造源地址拒绝、不覆盖宿主防火墙、密钥轮换窗口、Hub 签名密钥轮换与备份恢复演练）。
- **已建立连接在 ACL 撤权后的语义说明**：`inet pierops_fabric_<iface>` 在 `input`/`forward` 链保留 `ct state established,related accept` 以保障正常双向回包；因此删除一条 ACL 规则后，**新连接会立即被拒绝，但已处于 `ESTABLISHED` 状态的既有长连接在内核 conntrack 超时或 Peer 撤权前可能继续存活**。需立即阻断某节点既有会话时，应同步撤销该节点 Peer 公钥或轮换密钥。
- **既有内核资源防误接管与防误删边界**：`pf0..pf99` 命名与 `wireguard` 类型不足以证明资源归属 PierOps。首次纳管前若内核已存在同名网卡、专用表路由、同优先级/同表 `ip rule` 或同名 nftables 表，`Stage`、`Apply` 与 `Rollback` 均直接拒绝且不执行任何删除；受管网卡与 nftables 表均携带 `pierops-fabric:<iface>` 标记，缺失标记的资源在更新与回滚时一律拒绝修改或清理。
