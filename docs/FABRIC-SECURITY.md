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
